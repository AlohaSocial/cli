// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"
)

// ServerInfo is what sign-in learns about a server.
type ServerInfo struct {
	APIBase         string         `json:"api_base" toml:"api_base"`
	Domain          string         `json:"domain" toml:"domain"`
	Title           string         `json:"title" toml:"title"`
	Software        string         `json:"software" toml:"software"`
	SoftwareVersion string         `json:"software_version" toml:"software_version"`
	IsAloha         bool           `json:"is_aloha" toml:"is_aloha"`
	Streaming       string         `json:"streaming" toml:"streaming"`
	MaxCharacters   int            `json:"max_characters" toml:"max_characters"`
	MaxMedia        int            `json:"max_media" toml:"max_media"`
	ForYou          bool           `json:"for_you" toml:"for_you"`
	OAuth           OAuthEndpoints `json:"oauth" toml:"oauth"`
	CheckedAt       time.Time      `json:"checked_at" toml:"checked_at"`
}

// OAuthEndpoints are absolute URLs from RFC 8414 discovery (or Mastodon's defaults).
type OAuthEndpoints struct {
	Authorize    string `json:"authorize" toml:"authorize"`
	Device       string `json:"device" toml:"device"`
	Token        string `json:"token" toml:"token"`
	Revoke       string `json:"revoke" toml:"revoke"`
	Registration string `json:"registration" toml:"registration"`
	PKCE         bool   `json:"pkce" toml:"pkce"`
}

// IsLoopbackHost says whether host (with or without port) is this machine.
func IsLoopbackHost(host string) bool {
	h := host
	if hh, _, err := net.SplitHostPort(host); err == nil {
		h = hh
	}
	h = strings.Trim(h, "[]")
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// Candidates lists the API bases to try for what a person typed, best first.
func Candidates(typed string, allowHTTP bool) ([]string, error) {
	s := strings.TrimSpace(typed)
	if s == "" {
		return nil, errors.New("no server given")
	}
	scheme := "https"
	switch {
	case strings.HasPrefix(s, "https://"):
		s = strings.TrimPrefix(s, "https://")
	case strings.HasPrefix(s, "http://"):
		s = strings.TrimPrefix(s, "http://")
		host := s
		if i := strings.IndexByte(host, '/'); i >= 0 {
			host = host[:i]
		}
		if !allowHTTP && !IsLoopbackHost(host) {
			return nil, errors.New("plain http is only used for this machine; pass --insecure for a test server")
		}
		scheme = "http"
	}
	if i := strings.IndexByte(s, '@'); i >= 0 && !strings.Contains(s[:i], "/") {
		// user@server
		s = s[i+1:]
	}
	host, path := s, ""
	if i := strings.IndexByte(s, '/'); i >= 0 {
		host, path = s[:i], strings.TrimRight(s[i:], "/")
	}
	for _, suffix := range []string{"/index.php/apps/social", "/apps/social", "/index.php"} {
		path = strings.TrimSuffix(path, suffix)
	}
	if host == "" {
		return nil, errors.New("that doesn't look like a server address")
	}
	schemes := []string{scheme}
	if !strings.Contains(typed, "://") && IsLoopbackHost(host) {
		// a test server on this machine usually speaks plain http
		schemes = append(schemes, "http")
	}
	var out []string
	for _, sch := range schemes {
		root := sch + "://" + host
		out = append(out,
			root+path+"/",
			root+path+"/index.php/apps/social/",
			root+path+"/apps/social/",
		)
	}
	return out, nil
}

// Probe finds the API base for what a person typed and learns about the server.
func Probe(ctx context.Context, typed string, allowHTTP bool) (*ServerInfo, error) {
	cands, err := Candidates(typed, allowHTTP)
	if err != nil {
		return nil, err
	}
	type result struct {
		inst *Instance
		raw  map[string]any
		err  error
	}
	results := make([]result, len(cands))
	var wg sync.WaitGroup
	pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for i, base := range cands {
		wg.Add(1)
		go func(i int, base string) {
			defer wg.Done()
			c, err := New(base)
			if err != nil {
				results[i].err = err
				return
			}
			var inst Instance
			_, err = c.Get(pctx, "/api/v2/instance", nil, &inst)
			if err != nil || (inst.Domain == "" && inst.Title == "") {
				var v1 Instance
				if _, err1 := c.Get(pctx, "/api/v1/instance", nil, &v1); err1 == nil && (v1.URI != "" || v1.Title != "") {
					inst = v1
					inst.Domain = v1.URI
					err = nil
				}
			}
			if err == nil && inst.Domain == "" && inst.Title == "" {
				err = errors.New("no Mastodon API here")
			}
			results[i] = result{inst: &inst, err: err}
		}(i, base)
	}
	wg.Wait()
	var firstErr error
	for i, r := range results {
		if r.err != nil {
			if firstErr == nil {
				firstErr = r.err
			}
			continue
		}
		info := &ServerInfo{APIBase: cands[i]}
		fill(info, r.inst)
		learn(ctx, info)
		info.CheckedAt = time.Now().UTC()
		return info, nil
	}
	var ne *NetworkError
	if errors.As(firstErr, &ne) {
		return nil, firstErr
	}
	return nil, fmt.Errorf("no Mastodon-compatible API answered at %s", strings.TrimSpace(typed))
}

func fill(info *ServerInfo, inst *Instance) {
	info.Domain = inst.Domain
	info.Title = inst.Title
	info.SoftwareVersion = inst.Version
	info.Streaming = inst.Configuration.URLs.Streaming
	if info.Streaming == "" {
		info.Streaming = inst.URLsV1.StreamingAPI
	}
	info.MaxCharacters = inst.Configuration.Statuses.MaxCharacters
	if info.MaxCharacters == 0 {
		info.MaxCharacters = inst.MaxTootChars
	}
	if info.MaxCharacters == 0 {
		info.MaxCharacters = 500
	}
	info.MaxMedia = inst.Configuration.Statuses.MaxMediaAttachments
	if info.MaxMedia == 0 {
		info.MaxMedia = 4
	}
	if inst.APIVersions["aloha_social"] > 0 || strings.Contains(inst.Version, "Aloha Social") {
		info.IsAloha = true
		info.Software = "aloha social"
	}
	if inst.Configuration.Interests != nil {
		info.ForYou = inst.Configuration.Interests.Enabled
	}
}

// learn reads NodeInfo and the OAuth metadata. Failures leave defaults.
func learn(ctx context.Context, info *ServerInfo) {
	c, err := New(info.APIBase)
	if err != nil {
		return
	}
	base := strings.TrimRight(info.APIBase, "/")
	info.OAuth = OAuthEndpoints{
		Authorize:    base + "/oauth/authorize",
		Token:        base + "/oauth/token",
		Revoke:       base + "/oauth/revoke",
		Registration: base + "/api/v1/apps",
	}
	var meta struct {
		Authorization string   `json:"authorization_endpoint"`
		Device        string   `json:"device_authorization_endpoint"`
		Token         string   `json:"token_endpoint"`
		Revoke        string   `json:"revocation_endpoint"`
		Registration  string   `json:"app_registration_endpoint"`
		PKCE          []string `json:"code_challenge_methods_supported"`
	}
	if _, err := c.Get(ctx, "/.well-known/oauth-authorization-server", nil, &meta); err == nil {
		set := func(dst *string, v string) {
			if v != "" && sameHost(v, info.APIBase) {
				*dst = v
			}
		}
		set(&info.OAuth.Authorize, meta.Authorization)
		set(&info.OAuth.Token, meta.Token)
		set(&info.OAuth.Revoke, meta.Revoke)
		set(&info.OAuth.Registration, meta.Registration)
		set(&info.OAuth.Device, meta.Device)
		for _, m := range meta.PKCE {
			if m == "S256" {
				info.OAuth.PKCE = true
			}
		}
	}
	if info.OAuth.Device == "" && info.IsAloha {
		info.OAuth.Device = base + "/oauth/device_authorization"
	}
	var links struct {
		Links []struct {
			Rel  string `json:"rel"`
			Href string `json:"href"`
		} `json:"links"`
	}
	if _, err := c.Get(ctx, "/.well-known/nodeinfo", nil, &links); err == nil {
		href := ""
		for _, l := range links.Links {
			if strings.Contains(l.Rel, "nodeinfo") && sameHost(l.Href, info.APIBase) {
				href = l.Href
			}
		}
		if href != "" {
			var ni struct {
				Software struct {
					Name    string `json:"name"`
					Version string `json:"version"`
				} `json:"software"`
			}
			if _, err := c.Get(ctx, href, nil, &ni); err == nil && ni.Software.Name != "" {
				name := strings.ToLower(ni.Software.Name)
				if !info.IsAloha {
					info.Software = name
				}
				if name == "nextcloud social" || name == "aloha social" || name == "social" {
					info.IsAloha = true
					info.Software = "aloha social"
				}
				if ni.Software.Version != "" {
					info.SoftwareVersion = ni.Software.Version
				}
			}
		}
	}
	if info.Software == "" {
		info.Software = "mastodon-compatible"
	}
}

func sameHost(a, b string) bool {
	ua, err1 := url.Parse(a)
	ub, err2 := url.Parse(b)
	return err1 == nil && err2 == nil && ua.Host == ub.Host
}

// MarshalJSON keeps the zero time out.
func (s ServerInfo) String() string {
	b, _ := json.Marshal(s)
	return string(b)
}
