// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

// Package mocktest is a fake Aloha Social / Mastodon server for tests. It
// answers the routes the CLI uses with recorded-shape responses and keeps
// enough state to test sign-in, token refresh and pagination.
package mocktest

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// Options shape the fake server.
type Options struct {
	// Mastodon makes it a plain Mastodon server (no Aloha routes, no device flow).
	Mastodon bool
	// PendingPolls is how many device polls answer authorization_pending first.
	PendingPolls int
	// SlowDown makes the first pending poll answer slow_down instead.
	SlowDown bool
	// Deny makes the device flow end with access_denied.
	Deny bool
	// Signup is the sign-up page to offer, relative to the server.
	Signup string
}

// Server is a running fake.
type Server struct {
	*httptest.Server
	Opts Options

	mu           sync.Mutex
	valid        map[string]bool   // access tokens that work
	refresh      map[string]string // refresh token -> access token it belongs to
	spent        map[string]bool   // refresh tokens already used
	challenges   map[string]string // auth code -> PKCE challenge
	codes        map[string]string // auth code -> redirect uri
	polls        int
	serial       int
	RefreshCalls int
	Requests     []string
	Posts        []map[string]any
	Favourited   map[string]bool
	Revoked      []string
	// Calls holds every request with its decoded parameters, oldest first.
	Calls []Call
	// Nextcloud is the Nextcloud around Aloha Social.
	Nextcloud *Nextcloud

	stubs map[string]stub
}

// Call is one request the fake received.
type Call struct {
	Method string
	Path   string
	Query  url.Values
	Form   url.Values     // urlencoded or multipart form fields
	JSON   map[string]any // a JSON object body
	Files  []string       // names of uploaded multipart files
	Header http.Header
}

type stub struct {
	status int
	body   any
}

// Stub makes the fake answer method and path with status and body (encoded
// as JSON), after checking the access token for /api/ paths. A path ending
// in "*" matches every path with that prefix. A later stub for the same
// route replaces the earlier one.
func (s *Server) Stub(method, path string, status int, body any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stubs[method+" "+path] = stub{status, body}
}

func (s *Server) stubFor(method, path string) (stub, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st, ok := s.stubs[method+" "+path]; ok {
		return st, true
	}
	best, found := "", stub{}
	for k, st := range s.stubs {
		if strings.HasSuffix(k, "*") && strings.HasPrefix(method+" "+path, strings.TrimSuffix(k, "*")) && len(k) > len(best) {
			best, found = k, st
		}
	}
	return found, best != ""
}

// Last is the most recent call to method and path, or nil.
func (s *Server) Last(method, path string) *Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.Calls) - 1; i >= 0; i-- {
		if s.Calls[i].Method == method && s.Calls[i].Path == path {
			c := s.Calls[i]
			return &c
		}
	}
	return nil
}

// CallsTo counts the calls to method and path.
func (s *Server) CallsTo(method, path string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, c := range s.Calls {
		if c.Method == method && c.Path == path {
			n++
		}
	}
	return n
}

// record decodes the request's parameters and leaves the body readable.
func (s *Server) record(r *http.Request) {
	c := Call{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query(), Header: r.Header.Clone()}
	raw, _ := io.ReadAll(r.Body)
	_ = r.Body.Close()
	ct := r.Header.Get("Content-Type")
	switch {
	case strings.HasPrefix(ct, "application/json"):
		_ = json.Unmarshal(raw, &c.JSON)
	case strings.HasPrefix(ct, "multipart/form-data"):
		r.Body = io.NopCloser(bytes.NewReader(raw))
		if err := r.ParseMultipartForm(32 << 20); err == nil {
			c.Form = url.Values(r.MultipartForm.Value)
			for _, fhs := range r.MultipartForm.File {
				for _, fh := range fhs {
					c.Files = append(c.Files, fh.Filename)
				}
			}
		}
	case strings.HasPrefix(ct, "application/x-www-form-urlencoded"):
		c.Form, _ = url.ParseQuery(string(raw))
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	s.mu.Lock()
	s.Calls = append(s.Calls, c)
	s.mu.Unlock()
}

// New starts a fake server; it is closed when the test ends.
func New(t testing.TB, opts Options) *Server {
	s := &Server{
		Opts:       opts,
		valid:      map[string]bool{},
		refresh:    map[string]string{},
		spent:      map[string]bool{},
		challenges: map[string]string{},
		codes:      map[string]string{},
		Favourited: map[string]bool{},
		stubs:      map[string]stub{},
	}
	s.Nextcloud = &Nextcloud{srv: s, users: map[string]ncUser{}, files: map[string]ncFile{}, fail: map[string]int{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.handle))
	t.Cleanup(s.Close)
	return s
}

// IssueToken makes an access token (and its refresh token) valid and returns both.
func (s *Server) IssueToken() (access, refresh string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.issueLocked()
}

func (s *Server) issueLocked() (string, string) {
	s.serial++
	a := fmt.Sprintf("access-%d", s.serial)
	r := fmt.Sprintf("refresh-%d", s.serial)
	s.valid[a] = true
	s.refresh[r] = a
	return a, r
}

// ExpireAll makes every access token answer 401 "expired".
func (s *Server) ExpireAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k := range s.valid {
		s.valid[k] = false
	}
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.Requests = append(s.Requests, r.Method+" "+r.URL.Path)
	s.mu.Unlock()
	s.record(r)
	p := r.URL.Path
	if st, ok := s.stubFor(r.Method, p); ok {
		if strings.HasPrefix(p, "/api/") && !s.authorized(w, r) {
			return
		}
		writeJSON(w, st.status, st.body)
		return
	}
	if !s.Opts.Mastodon && s.Nextcloud.handle(w, r) {
		return
	}
	switch {
	case p == "/api/v2/instance":
		s.instance(w)
	case p == "/api/v1/instance":
		writeJSON(w, 200, map[string]any{"uri": s.host(), "title": s.title(), "version": s.version(), "urls": map[string]any{"streaming_api": ""}, "max_toot_chars": 500})
	case p == "/.well-known/oauth-authorization-server":
		s.oauthMeta(w)
	case p == "/.well-known/nodeinfo":
		writeJSON(w, 200, map[string]any{"links": []any{map[string]any{"rel": "http://nodeinfo.diaspora.software/ns/schema/2.0", "href": s.URL + "/nodeinfo/2.0"}}})
	case p == "/nodeinfo/2.0":
		name := "nextcloud social"
		if s.Opts.Mastodon {
			name = "mastodon"
		}
		writeJSON(w, 200, map[string]any{"software": map[string]any{"name": name, "version": "1.0.0"}})
	case p == "/api/v1/apps" && r.Method == http.MethodPost:
		_ = r.ParseForm()
		writeJSON(w, 200, map[string]any{"id": "1", "name": r.Form.Get("client_name"), "client_id": "cid", "client_secret": "csecret",
			"redirect_uri": strings.Split(r.Form.Get("redirect_uris"), "\n")[0], "scopes": strings.Fields(r.Form.Get("scopes"))})
	case p == "/oauth/device_authorization" && !s.Opts.Mastodon:
		writeJSON(w, 200, map[string]any{"device_code": "dev-code", "user_code": "ABCD-EFGH", "verification_uri": s.URL + "/oauth/device",
			"verification_uri_complete": s.URL + "/oauth/device?user_code=ABCD-EFGH", "expires_in": 600, "interval": 1})
	case p == "/oauth/authorize":
		s.authorize(w, r)
	case p == "/oauth/token":
		s.token(w, r)
	case p == "/oauth/revoke":
		_ = r.ParseForm()
		s.mu.Lock()
		s.Revoked = append(s.Revoked, r.Form.Get("token"))
		delete(s.valid, r.Form.Get("token"))
		s.mu.Unlock()
		writeJSON(w, 200, map[string]any{})
	default:
		if !strings.HasPrefix(p, "/api/") {
			writeJSON(w, 404, map[string]any{"error": "Not found"})
			return
		}
		if !s.authorized(w, r) {
			return
		}
		s.api(w, r)
	}
}

func (s *Server) host() string { u, _ := url.Parse(s.URL); return u.Host }

func (s *Server) title() string {
	if s.Opts.Mastodon {
		return "Mastodon Test"
	}
	return "Aloha Social"
}

func (s *Server) version() string {
	if s.Opts.Mastodon {
		return "4.3.0"
	}
	return "4.3.0 (compatible; Aloha Social 0.26.302)"
}

func (s *Server) instance(w http.ResponseWriter) {
	inst := map[string]any{
		"domain": s.host(), "title": s.title(), "version": s.version(),
		"configuration": map[string]any{
			"urls":     map[string]any{"streaming": ""},
			"statuses": map[string]any{"max_characters": 500, "max_media_attachments": 4},
		},
	}
	if s.Opts.Signup != "" {
		inst["contact"] = map[string]any{"email": "hello@example.org"}
		inst["registrations"] = map[string]any{"enabled": true, "url": s.URL + s.Opts.Signup}
	}
	if !s.Opts.Mastodon {
		inst["api_versions"] = map[string]any{"mastodon": 3, "aloha_social": 1}
		inst["configuration"].(map[string]any)["interests"] = map[string]any{"enabled": true}
	}
	writeJSON(w, 200, inst)
}

func (s *Server) oauthMeta(w http.ResponseWriter) {
	m := map[string]any{
		"issuer": s.URL + "/", "authorization_endpoint": s.URL + "/oauth/authorize", "token_endpoint": s.URL + "/oauth/token",
		"revocation_endpoint": s.URL + "/oauth/revoke", "app_registration_endpoint": s.URL + "/api/v1/apps",
		"code_challenge_methods_supported": []string{"S256"},
	}
	if !s.Opts.Mastodon {
		m["device_authorization_endpoint"] = s.URL + "/oauth/device_authorization"
	}
	writeJSON(w, 200, m)
}

// authorize plays the consent page that a person has already approved: it
// redirects straight back with a code.
func (s *Server) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	redirect := q.Get("redirect_uri")
	if redirect == "" {
		writeJSON(w, 400, map[string]any{"error": "invalid_request"})
		return
	}
	s.mu.Lock()
	s.serial++
	code := fmt.Sprintf("code-%d", s.serial)
	s.challenges[code] = q.Get("code_challenge")
	s.codes[code] = redirect
	s.mu.Unlock()
	u, _ := url.Parse(redirect)
	rq := u.Query()
	rq.Set("code", code)
	rq.Set("state", q.Get("state"))
	u.RawQuery = rq.Encode()
	http.Redirect(w, r, u.String(), http.StatusSeeOther)
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	f := r.Form
	if f.Get("client_id") != "cid" {
		writeJSON(w, 401, map[string]any{"error": "invalid_client"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	issue := func() {
		a, rt := s.issueLocked()
		writeJSON(w, 200, map[string]any{"access_token": a, "token_type": "Bearer", "scope": "read write follow push", "created_at": 1797000000, "expires_in": 86400, "refresh_token": rt})
	}
	switch f.Get("grant_type") {
	case "urn:ietf:params:oauth:grant-type:device_code":
		if f.Get("device_code") != "dev-code" {
			writeJSON(w, 400, map[string]any{"error": "invalid_grant"})
			return
		}
		s.polls++
		if s.Opts.Deny {
			writeJSON(w, 400, map[string]any{"error": "access_denied"})
			return
		}
		if s.polls <= s.Opts.PendingPolls {
			e := "authorization_pending"
			if s.Opts.SlowDown && s.polls == 1 {
				e = "slow_down"
			}
			writeJSON(w, 400, map[string]any{"error": e})
			return
		}
		issue()
	case "authorization_code":
		code := f.Get("code")
		ch, ok := s.challenges[code]
		if !ok || s.codes[code] != f.Get("redirect_uri") {
			writeJSON(w, 400, map[string]any{"error": "invalid_grant"})
			return
		}
		sum := sha256.Sum256([]byte(f.Get("code_verifier")))
		if ch != "" && base64.RawURLEncoding.EncodeToString(sum[:]) != ch {
			writeJSON(w, 400, map[string]any{"error": "invalid_grant", "error_description": "PKCE verification failed"})
			return
		}
		delete(s.challenges, code)
		issue()
	case "refresh_token":
		rt := f.Get("refresh_token")
		s.RefreshCalls++
		if s.spent[rt] {
			// reuse of a spent refresh token revokes everything
			for k := range s.valid {
				s.valid[k] = false
			}
			s.refresh = map[string]string{}
			writeJSON(w, 400, map[string]any{"error": "invalid_grant"})
			return
		}
		old, ok := s.refresh[rt]
		if !ok {
			writeJSON(w, 400, map[string]any{"error": "invalid_grant"})
			return
		}
		s.spent[rt] = true
		delete(s.refresh, rt)
		delete(s.valid, old)
		issue()
	default:
		writeJSON(w, 400, map[string]any{"error": "unsupported_grant_type"})
	}
}

func (s *Server) authorized(w http.ResponseWriter, r *http.Request) bool {
	h := r.Header.Get("Authorization")
	tok := strings.TrimPrefix(h, "Bearer ")
	s.mu.Lock()
	ok, known := s.valid[tok]
	s.mu.Unlock()
	switch {
	case known && ok:
		return true
	case known:
		writeJSON(w, 401, map[string]any{"error": "the access_token has expired"})
	default:
		writeJSON(w, 401, map[string]any{"error": "The access token is invalid"})
	}
	return false
}

func (s *Server) api(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	switch {
	case p == "/api/v1/accounts/verify_credentials":
		writeJSON(w, 200, Maya)
	case p == "/api/v1/timelines/home" || p == "/api/v1/timelines/public" || (p == "/api/v1/timelines/interests" && !s.Opts.Mastodon):
		s.timeline(w, r)
	case p == "/api/v1/notifications":
		writeJSON(w, 200, Notifications())
	case p == "/api/v1/statuses" && r.Method == http.MethodPost:
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		s.mu.Lock()
		s.Posts = append(s.Posts, body)
		s.mu.Unlock()
		st := Status("900", Maya, fmt.Sprint(body["status"]), "2026-12-16T10:00:00Z")
		writeJSON(w, 200, st)
	case strings.HasPrefix(p, "/api/v1/statuses/"):
		rest := strings.TrimPrefix(p, "/api/v1/statuses/")
		parts := strings.Split(rest, "/")
		st := findStatus(parts[0])
		if st == nil {
			writeJSON(w, 404, map[string]any{"error": "Record not found"})
			return
		}
		if len(parts) == 1 {
			writeJSON(w, 200, st)
			return
		}
		switch parts[1] {
		case "context":
			writeJSON(w, 200, map[string]any{"ancestors": []any{}, "descendants": []any{}})
		case "favourite", "unfavourite":
			s.mu.Lock()
			s.Favourited[parts[0]] = parts[1] == "favourite"
			s.mu.Unlock()
			st["favourited"] = parts[1] == "favourite"
			writeJSON(w, 200, st)
		default:
			writeJSON(w, 200, st)
		}
	default:
		writeJSON(w, 404, map[string]any{"error": "Not found"})
	}
}

// timeline serves Timeline() in pages of limit, with Link headers.
func (s *Server) timeline(w http.ResponseWriter, r *http.Request) {
	all := Timeline()
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 20
	}
	start := 0
	if max := r.URL.Query().Get("max_id"); max != "" {
		for i, st := range all {
			if st["id"] == max {
				start = i + 1
			}
		}
	}
	end := start + limit
	if end > len(all) {
		end = len(all)
	}
	page := all[start:end]
	if end < len(all) && len(page) > 0 {
		next := fmt.Sprintf("%s%s?limit=%d&max_id=%s", s.URL, r.URL.Path, limit, page[len(page)-1]["id"])
		w.Header().Set("Link", fmt.Sprintf(`<%s>; rel="next", <%s%s?min_id=%s>; rel="prev"`, next, s.URL, r.URL.Path, page[0]["id"]))
	}
	if page == nil {
		page = []map[string]any{}
	}
	writeJSON(w, 200, page)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
