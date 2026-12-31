// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

// Package directory reads the Aloha Directory's signed list of servers.
//
// Trust comes from the signature, never from where a list was fetched: a root
// key pinned here signs keys.json, and a key named there signs servers.json.
// The rules are in docs/lists.md of the aloha-directory repository.
package directory

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/alohasocial/cli/internal/version"
)

const (
	// Website is where the same servers can be browsed.
	Website = "https://directory.aloha.social/"

	listsURL = Website + "lists/v1/"

	// maxBytes is the size the directory asks clients to accept at least.
	maxBytes = 8_000_000
	// tooOld is when a list is no longer good enough to recommend servers from.
	tooOld = 90 * 24 * time.Hour
	// clockSkew is how far in the future a list may have been issued.
	clockSkew = 5 * time.Minute
)

// rootKeys are the directory's offline keys, by key id.
var rootKeys = map[string]string{
	"aloha-root-2026": "ZO7uwcJAyHOrjodIZ3YkovSB5XbcX4num7El5qkBe0o",
}

// Server is one entry of the list. Fields the directory leaves out are zero.
type Server struct {
	Domain          string   `json:"domain"`
	Name            string   `json:"name"`
	Description     string   `json:"description"`
	LongDescription string   `json:"long_description"`
	Languages       []string `json:"languages"`
	Region          struct {
		Hosting      string `json:"hosting"`
		OperatorSeat string `json:"operator_seat"`
	} `json:"region"`
	Operator struct {
		Name    string `json:"name"`
		Website string `json:"website"`
	} `json:"operator"`
	Moderation struct {
		Moderators    int `json:"moderators"`
		ResponseHours int `json:"response_hours"`
	} `json:"moderation"`
	TermsURL   string   `json:"terms_url"`
	PrivacyURL string   `json:"privacy_url"`
	Rules      []string `json:"rules"`
	MinAge     int      `json:"min_age"`
	Signup     struct {
		Mode          string `json:"mode"`
		EmailRequired bool   `json:"email_required"`
		State         string `json:"state"`
		Capacity      string `json:"capacity"`
	} `json:"signup"`
	Account struct {
		StorageMB int `json:"storage_mb"`
	} `json:"account"`
	Atproto struct {
		// Enabled says whether the server supports Bluesky; without it, it does not.
		Enabled bool `json:"enabled"`
	} `json:"atproto"`
	State   string   `json:"state"`
	Weight  *float64 `json:"weight"`
	Balance *float64 `json:"balance"`

	// Raw is the entry as the directory signed it.
	Raw json.RawMessage `json:"-"`
}

// Open says whether a newcomer can get a free account there.
func (s *Server) Open() bool {
	return s.Signup.State == "open" && s.Signup.Capacity != "full" && s.State != "full"
}

// Speaks says whether the server names lang (a two-letter code) among its languages.
func (s *Server) Speaks(lang string) bool {
	return slices.ContainsFunc(s.Languages, func(l string) bool {
		l, _, _ = strings.Cut(strings.ToLower(l), "-")
		return l == lang
	})
}

// List is a verified server list.
type List struct {
	IssuedAt time.Time
	Servers  []Server

	serial int64
}

// State is what is kept between runs: the lists as they were signed. They are
// verified again each time, so a list whose key has been revoked since is dropped.
type State struct {
	Keys        json.RawMessage `json:"keys,omitempty"`
	KeysETag    string          `json:"keys_etag,omitempty"`
	Servers     json.RawMessage `json:"servers,omitempty"`
	ServersETag string          `json:"servers_etag,omitempty"`
}

// Client fetches the list. The zero value reads the real directory.
type Client struct {
	HTTP *http.Client
	URL  string            // of the lists, with a trailing slash
	Root map[string]string // pinned root keys: key id to base64url
	Now  func() time.Time
}

type envelope struct {
	Payload    string `json:"payload"`
	Signatures []struct {
		KID string `json:"kid"`
		Alg string `json:"alg"`
		Sig string `json:"sig"`
	} `json:"signatures"`
}

type header struct {
	List     string    `json:"list"`
	Version  int       `json:"version"`
	Serial   int64     `json:"serial"`
	IssuedAt time.Time `json:"issued_at"`
}

type keySet struct {
	serial int64
	keys   map[string]ed25519.PublicKey
}

// Fetch returns the newest trustworthy list and brings st up to date. When
// the directory cannot be reached, the list kept in st is used as long as it
// is not too old.
func (c *Client) Fetch(ctx context.Context, st *State) (*List, error) {
	keys, keysErr := c.verifyKeys(st.Keys, true)
	if keysErr != nil {
		st.Keys, st.KeysETag = nil, ""
	}
	body, tag, err := c.get(ctx, "keys.json", st.KeysETag)
	if err != nil {
		keysErr = err
	} else if body != nil {
		fresh, err := c.verifyKeys(body, false)
		switch {
		case err != nil:
			keysErr = err
		case keys == nil || fresh.serial > keys.serial:
			keys, st.Keys, st.KeysETag = fresh, body, tag
		}
	}
	if keys == nil {
		return nil, keysErr
	}

	kept, err := c.verifyServers(st.Servers, keys, true)
	if err != nil {
		st.Servers, st.ServersETag = nil, ""
	}
	body, tag, err = c.get(ctx, "servers.json", st.ServersETag)
	if err == nil && body != nil {
		var fresh *List
		if fresh, err = c.verifyServers(body, keys, false); err == nil {
			switch {
			case kept == nil || fresh.serial > kept.serial:
				kept, st.Servers, st.ServersETag = fresh, body, tag
			case fresh.serial < kept.serial:
				err = errors.New("the directory sent an older list than before")
			}
		}
	}
	if kept == nil {
		if err == nil {
			err = errors.New("the directory sent no list")
		}
		return nil, err
	}
	if c.now().Sub(kept.IssuedAt) > tooOld {
		if err == nil {
			err = errors.New("the directory's list is out of date")
		}
		return nil, err
	}
	return kept, nil
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// get returns nil when the file has not changed since tag.
func (c *Client) get(ctx context.Context, name, tag string) ([]byte, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	base := c.URL
	if base == "" {
		base = listsURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+name, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", version.UserAgent())
	if tag != "" {
		req.Header.Set("If-None-Match", tag)
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified && tag != "" {
		return nil, tag, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("the directory answered %s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, "", err
	}
	if len(b) > maxBytes {
		return nil, "", errors.New("the directory's list is too large")
	}
	return b, resp.Header.Get("ETag"), nil
}

// open checks an envelope's signature against keys and only then reads the payload.
// A kept file's date was judged when it was accepted: a clock set back since must
// not drop it, and with it the serial that keeps older files out.
func (c *Client) open(raw []byte, keys map[string]ed25519.PublicKey, list string, kept bool, into any) (*header, error) {
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("the directory's %s list cannot be read: %w", list, err)
	}
	payload, err := decode(env.Payload)
	if err != nil {
		return nil, fmt.Errorf("the directory's %s list cannot be read: %w", list, err)
	}
	signed := false
	for _, s := range env.Signatures {
		key, known := keys[s.KID]
		sig, err := decode(s.Sig)
		if known && err == nil && s.Alg == "Ed25519" && ed25519.Verify(key, payload, sig) {
			signed = true
			break
		}
	}
	if !signed {
		return nil, fmt.Errorf("the directory's %s list has no valid signature", list)
	}
	var h header
	if err := json.Unmarshal(payload, &h); err != nil {
		return nil, fmt.Errorf("the directory's %s list cannot be read: %w", list, err)
	}
	if h.List != list || h.Version != 1 {
		return nil, fmt.Errorf("the directory's %s list has an unknown format", list)
	}
	if !kept && h.IssuedAt.After(c.now().Add(clockSkew)) {
		return nil, fmt.Errorf("the directory's %s list is dated in the future; is this machine's clock right?", list)
	}
	if err := json.Unmarshal(payload, into); err != nil {
		return nil, fmt.Errorf("the directory's %s list cannot be read: %w", list, err)
	}
	return &h, nil
}

func (c *Client) verifyKeys(raw []byte, kept bool) (*keySet, error) {
	if len(raw) == 0 {
		return nil, errors.New("no directory keys yet")
	}
	pinned := c.Root
	if pinned == nil {
		pinned = rootKeys
	}
	roots := map[string]ed25519.PublicKey{}
	for kid, k := range pinned {
		if b, err := decode(k); err == nil && len(b) == ed25519.PublicKeySize {
			roots[kid] = b
		}
	}
	var p struct {
		Keys []struct {
			KID       string     `json:"kid"`
			Alg       string     `json:"alg"`
			PublicKey string     `json:"public_key"`
			Status    string     `json:"status"`
			NotAfter  *time.Time `json:"not_after"`
		} `json:"keys"`
	}
	h, err := c.open(raw, roots, "keys", kept, &p)
	if err != nil {
		return nil, err
	}
	set := &keySet{serial: h.Serial, keys: map[string]ed25519.PublicKey{}}
	for _, k := range p.Keys {
		if k.Alg != "Ed25519" || k.Status != "active" || (k.NotAfter != nil && !k.NotAfter.After(c.now())) {
			continue
		}
		if b, err := decode(k.PublicKey); err == nil && len(b) == ed25519.PublicKeySize {
			set.keys[k.KID] = b
		}
	}
	return set, nil
}

// hostname is a plain host name: what may follow https:// without surprises.
// An IP address is none; its last part is a number.
var hostname = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z]([a-z0-9-]*[a-z0-9])?$`)

func (c *Client) verifyServers(raw []byte, keys *keySet, kept bool) (*List, error) {
	if len(raw) == 0 {
		return nil, errors.New("no server list yet")
	}
	var p struct {
		Entries []json.RawMessage `json:"entries"`
	}
	h, err := c.open(raw, keys.keys, "servers", kept, &p)
	if err != nil {
		return nil, err
	}
	l := &List{IssuedAt: h.IssuedAt, serial: h.Serial}
	for _, e := range p.Entries {
		s := Server{Raw: e}
		// One entry this version cannot read must not hide the others.
		if json.Unmarshal(e, &s) != nil || !hostname.MatchString(strings.ToLower(s.Domain)) {
			continue
		}
		s.Domain = strings.ToLower(s.Domain)
		for _, link := range []*string{&s.TermsURL, &s.PrivacyURL, &s.Operator.Website} {
			*link = webPage(*link)
		}
		if s.Name == "" {
			s.Name = s.Domain
		}
		l.Servers = append(l.Servers, s)
	}
	return l, nil
}

// webPage is link when it leads to a host over https, and "" otherwise.
func webPage(link string) string {
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return ""
	}
	return link
}

func decode(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
}

// Offer returns the servers with free accounts in the order to show them:
// those that speak lang first, featured ones before the rest, and by chance
// within that, so that newcomers spread over the servers. The chance follows
// the directory's weights and favours servers in region (a country code).
func (l *List) Offer(lang, region string) []Server {
	type ranked struct {
		Server
		group int
		draw  float64
	}
	var rs []ranked
	for _, s := range l.Servers {
		if !s.Open() {
			continue
		}
		r := ranked{Server: s}
		if !s.Speaks(lang) {
			r.group += 2
		}
		if s.State != "featured" {
			r.group++
		}
		w := 1.0
		for _, f := range []*float64{s.Weight, s.Balance} {
			if f != nil && *f > 0 {
				w *= *f
			}
		}
		if region != "" && strings.EqualFold(s.Region.Hosting, region) {
			w *= 2
		}
		r.draw = math.Pow(rand.Float64(), 1/w)
		rs = append(rs, r)
	}
	slices.SortFunc(rs, func(a, b ranked) int {
		if a.group != b.group {
			return a.group - b.group
		}
		if a.draw != b.draw {
			if a.draw > b.draw {
				return -1
			}
			return 1
		}
		return bytes.Compare([]byte(a.Domain), []byte(b.Domain))
	})
	out := make([]Server, len(rs))
	for i, r := range rs {
		out[i] = r.Server
	}
	return out
}
