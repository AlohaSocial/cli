// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

// Package directorytest is a fake Aloha Directory with its own root key, and
// the servers it lists, for tests. Every host name leads to it.
package directorytest

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alohasocial/cli/internal/directory"
)

// Host is where the lists are served.
const Host = "directory.aloha.social"

// Server is a running fake.
type Server struct {
	srv *httptest.Server

	mu sync.Mutex
	// files are the lists by name ("keys.json"); one that is missing is a 500.
	files map[string][]byte
	// instances are the answers of the listed servers, by host name.
	instances map[string]any
	requests  []*http.Request
	// then runs after the file of that name was served once.
	then map[string]func()
}

// New starts a fake without any list.
func New(t testing.TB) *Server {
	s := &Server{files: map[string][]byte{}, instances: map[string]any{}, then: map[string]func(){}}
	s.srv = httptest.NewTLSServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.srv.Close)
	return s
}

// SetFile sets what keys.json or servers.json answers; nil makes it a 500.
func (s *Server) SetFile(name string, b []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files[name] = b
}

// SetInstance sets what a host answers at /api/v2/instance.
func (s *Server) SetInstance(host string, v any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.instances[host] = v
}

// After runs f once, after the named file was served.
func (s *Server) After(name string, f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.then[name] = f
}

// Requests returns what was asked for since the last call.
func (s *Server) Requests() []*http.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.requests
	s.requests = nil
	return r
}

// HTTP is a client that reaches the fake under every host name.
func (s *Server) HTTP() *http.Client {
	addr := s.srv.Listener.Addr().String()
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		},
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // the fake's certificate has none of the names
	}}
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.requests = append(s.requests, r)
	var body []byte
	if name, ok := strings.CutPrefix(r.URL.Path, "/lists/v1/"); ok && r.Host == Host {
		body = s.files[name]
		if f := s.then[name]; f != nil {
			delete(s.then, name)
			defer f()
		}
	} else if v, ok := s.instances[r.Host]; ok && r.URL.Path == "/api/v2/instance" {
		body, _ = json.Marshal(v)
	}
	s.mu.Unlock()
	if body == nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "visitor", Value: "1", Path: "/"})
	w.Header().Set("ETag", `"tag"`)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

// Key is a signing key with its id.
type Key struct {
	KID  string
	priv ed25519.PrivateKey
}

// NewKey makes a key; the same id gives the same key.
func NewKey(kid string) Key {
	seed := make([]byte, ed25519.SeedSize)
	copy(seed, kid)
	return Key{KID: kid, priv: ed25519.NewKeyFromSeed(seed)}
}

// Public is the public key as the directory writes it.
func (k Key) Public() string {
	return base64.RawURLEncoding.EncodeToString(k.priv.Public().(ed25519.PublicKey))
}

// Sign makes the envelope of a payload.
func Sign(payload map[string]any, keys ...Key) []byte {
	b, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	sigs := []map[string]string{}
	for _, k := range keys {
		sigs = append(sigs, map[string]string{"kid": k.KID, "alg": "Ed25519", "sig": base64.RawURLEncoding.EncodeToString(ed25519.Sign(k.priv, b))})
	}
	env, err := json.Marshal(map[string]any{"payload": base64.RawURLEncoding.EncodeToString(b), "signatures": sigs})
	if err != nil {
		panic(err)
	}
	return env
}

// Payload is a list with everything it needs, plus more.
func Payload(list string, serial int, issued time.Time, more map[string]any) map[string]any {
	p := map[string]any{"list": list, "version": 1, "serial": serial,
		"issued_at": issued.UTC().Format(time.RFC3339), "expires_at": issued.AddDate(0, 0, 30).UTC().Format(time.RFC3339)}
	for k, v := range more {
		p[k] = v
	}
	return p
}

// Publish serves a list of entries, signed by a list key that root vouches for.
func (s *Server) Publish(root Key, serial int, issued time.Time, entries ...map[string]any) {
	list := NewKey("list")
	s.SetFile("keys.json", Sign(Payload("keys", serial, issued, map[string]any{"keys": []any{
		map[string]any{"alg": "Ed25519", "kid": list.KID, "public_key": list.Public(), "status": "active"}}}), root))
	if entries == nil {
		entries = []map[string]any{}
	}
	s.SetFile("servers.json", Sign(Payload("servers", serial, issued, map[string]any{"entries": entries}), list))
}

// Client reads the fake and trusts root.
func (s *Server) Client(stateDir string, root Key) *directory.Client {
	c := directory.NewWithRoot(stateDir, root.KID, root.Public())
	c.HTTP = s.HTTP()
	return c
}
