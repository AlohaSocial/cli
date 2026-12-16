// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

// Package api is a small client for the Mastodon-compatible API that Aloha
// Social serves, with Aloha's own routes on top.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/alohasocial/cli/internal/version"
)

// Authorizer supplies the Authorization header and can renew it once when the
// server says the token expired.
type Authorizer interface {
	Authorization(ctx context.Context) (string, error)
	// Refresh renews the credentials. It returns false when nothing could be
	// renewed (no refresh token), so the 401 is passed on.
	Refresh(ctx context.Context) (bool, error)
}

// BasicAuth is a Nextcloud app password, sent only to the routes that take one.
type BasicAuth struct {
	User     string
	Password string
}

// Client talks to one server. Base is the API base: the address under which
// /api/v1/… lives (the domain root, or …/index.php/apps/social/ on a
// Nextcloud without rewrite rules). It always ends with a slash.
type Client struct {
	Base      *url.URL
	HTTP      *http.Client
	Auth      Authorizer
	Nextcloud *BasicAuth
	// Root is the Nextcloud root (for /index.php/login/v2, WebDAV, OCS). Empty
	// means the host root.
	Root  *url.URL
	Debug io.Writer
	// Sleep is replaced in tests.
	Sleep func(time.Duration)
}

// New makes a client for an API base.
func New(base string) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	if !strings.HasSuffix(u.Path, "/") {
		u.Path += "/"
	}
	return &Client{Base: u, HTTP: &http.Client{Timeout: 60 * time.Second}}, nil
}

// FilePart is one file of a multipart body.
type FilePart struct {
	Field       string
	Name        string
	ContentType string
	Data        []byte
}

// Multipart is a multipart/form-data body.
type Multipart struct {
	Fields [][2]string
	Files  []FilePart
}

// Request describes one call.
type Request struct {
	Method string
	// Path is relative to the API base ("/api/v1/…"), or an absolute URL on
	// the same server (pagination links).
	Path         string
	Query        url.Values
	JSON         any
	Form         url.Values
	Multipart    *Multipart
	Header       http.Header
	NoAuth       bool
	UseNextcloud bool // HTTP Basic with the Nextcloud app password + OCS-APIRequest
	FromRoot     bool // Path is relative to the Nextcloud root, not the API base
}

// Response is a finished call.
type Response struct {
	Status int
	Header http.Header
	Body   []byte
	URL    string
}

// Next is the "next" (older) page from the Link header, or "".
func (r *Response) Next() string { return LinkRel(r.Header.Get("Link"), "next") }

// Prev is the "prev" (newer) page from the Link header, or "".
func (r *Response) Prev() string { return LinkRel(r.Header.Get("Link"), "prev") }

// Decode reads the body as JSON into v.
func (r *Response) Decode(v any) error {
	if v == nil || len(r.Body) == 0 {
		return nil
	}
	if raw, ok := v.(*json.RawMessage); ok {
		*raw = append((*raw)[:0], r.Body...)
		return nil
	}
	if err := json.Unmarshal(r.Body, v); err != nil {
		return fmt.Errorf("the server's answer could not be read: %w", err)
	}
	return nil
}

// Error is a refused or failed call.
type Error struct {
	Status     int
	Message    string
	Code       string
	URL        string
	Body       []byte
	RetryAfter time.Duration
	// SetupURL is set for 403 account-not-set-up.
	SetupURL string
}

func (e *Error) Error() string {
	msg := e.Message
	if msg == "" {
		msg = http.StatusText(e.Status)
	}
	if e.Status == 0 {
		return msg
	}
	return fmt.Sprintf("%s (HTTP %d)", msg, e.Status)
}

// IsStatus says whether err is an API error with this HTTP status.
func IsStatus(err error, status int) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == status
}

// NetworkError wraps a transport failure.
type NetworkError struct{ Err error }

func (e *NetworkError) Error() string { return "could not reach the server: " + e.Err.Error() }
func (e *NetworkError) Unwrap() error { return e.Err }

// Resolve turns a request path into an absolute URL.
func (c *Client) Resolve(path string, fromRoot bool) (*url.URL, error) {
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		return url.Parse(path)
	}
	base := c.Base
	if fromRoot {
		base = c.root()
	}
	rel, err := url.Parse(strings.TrimPrefix(path, "/"))
	if err != nil {
		return nil, err
	}
	return base.ResolveReference(rel), nil
}

func (c *Client) root() *url.URL {
	if c.Root != nil {
		return c.Root
	}
	u := *c.Base
	p := u.Path
	if i := strings.Index(p, "/index.php/"); i >= 0 {
		p = p[:i+1]
	} else if i := strings.Index(p, "/apps/social/"); i >= 0 {
		p = p[:i+1]
	}
	u.Path = p
	u.RawQuery = ""
	return &u
}

// Do performs a request, renewing an expired token once and waiting out a
// short rate limit once.
func (c *Client) Do(ctx context.Context, req Request) (*Response, error) {
	body, contentType, err := encodeBody(req)
	if err != nil {
		return nil, err
	}
	refreshed, waited := false, false
	for {
		resp, err := c.once(ctx, req, body, contentType)
		if err == nil {
			return resp, nil
		}
		var apiErr *Error
		if !errors.As(err, &apiErr) {
			return nil, err
		}
		if apiErr.Status == http.StatusUnauthorized && !refreshed && !req.NoAuth && !req.UseNextcloud && c.Auth != nil {
			refreshed = true
			ok, rerr := c.Auth.Refresh(ctx)
			if rerr != nil {
				return nil, rerr
			}
			if ok {
				continue
			}
		}
		if apiErr.Status == http.StatusTooManyRequests && !waited && apiErr.RetryAfter > 0 && apiErr.RetryAfter <= 60*time.Second {
			waited = true
			c.debugf("rate-limited; waiting %s", apiErr.RetryAfter)
			sleep := c.Sleep
			if sleep == nil {
				sleep = time.Sleep
			}
			sleep(apiErr.RetryAfter)
			continue
		}
		return nil, err
	}
}

func (c *Client) once(ctx context.Context, req Request, body []byte, contentType string) (*Response, error) {
	u, err := c.Resolve(req.Path, req.FromRoot)
	if err != nil {
		return nil, err
	}
	if len(req.Query) > 0 {
		q := u.Query()
		for k, vs := range req.Query {
			for _, v := range vs {
				q.Add(k, v)
			}
		}
		u.RawQuery = q.Encode()
	}
	method := req.Method
	if method == "" {
		method = http.MethodGet
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	hr, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return nil, err
	}
	hr.Header.Set("User-Agent", version.UserAgent())
	hr.Header.Set("Accept", "application/json")
	if contentType != "" {
		hr.Header.Set("Content-Type", contentType)
	}
	for k, vs := range req.Header {
		for _, v := range vs {
			hr.Header.Add(k, v)
		}
	}
	if (req.UseNextcloud || (!req.NoAuth && c.Auth != nil)) && u.Host != c.Base.Host && u.Host != c.root().Host {
		return nil, fmt.Errorf("refusing to send credentials to another host (%s)", u.Host)
	}
	switch {
	case req.UseNextcloud:
		if c.Nextcloud == nil {
			return nil, ErrNoNextcloud
		}
		hr.SetBasicAuth(c.Nextcloud.User, c.Nextcloud.Password)
		hr.Header.Set("OCS-APIRequest", "true")
	case !req.NoAuth && c.Auth != nil:
		h, err := c.Auth.Authorization(ctx)
		if err != nil {
			return nil, err
		}
		if h != "" {
			hr.Header.Set("Authorization", h)
		}
	}
	httpc := c.HTTP
	if httpc == nil {
		httpc = http.DefaultClient
	}
	start := time.Now()
	res, err := httpc.Do(hr)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &NetworkError{Err: err}
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if err != nil {
		return nil, &NetworkError{Err: err}
	}
	c.debugf("%s %s → %d (%s, %d bytes)", method, redactURL(u), res.StatusCode, time.Since(start).Round(time.Millisecond), len(data))
	resp := &Response{Status: res.StatusCode, Header: res.Header, Body: data, URL: u.String()}
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		return resp, nil
	}
	return nil, makeError(resp)
}

// ErrNoNextcloud means a route needs the Nextcloud app password and there is none.
var ErrNoNextcloud = errors.New("this needs the Nextcloud sign-in: run `aloha login --nextcloud`")

func makeError(r *Response) *Error {
	e := &Error{Status: r.Status, URL: r.URL, Body: r.Body}
	var obj map[string]any
	if json.Unmarshal(r.Body, &obj) == nil {
		for _, k := range []string{"error_description", "error", "message"} {
			if s, ok := obj[k].(string); ok && s != "" {
				if e.Message == "" {
					e.Message = s
				}
				if k == "error" {
					e.Code = s
				}
			}
		}
		if s, ok := obj["code"].(string); ok {
			e.Code = s
		}
		if s, ok := obj["setup_url"].(string); ok {
			e.SetupURL = s
		}
	} else if len(r.Body) > 0 && len(r.Body) < 300 && !bytes.Contains(r.Body, []byte("<")) {
		e.Message = strings.TrimSpace(string(r.Body))
	}
	if r.Status == http.StatusTooManyRequests {
		if s := r.Header.Get("Retry-After"); s != "" {
			if n, err := strconv.Atoi(s); err == nil {
				e.RetryAfter = time.Duration(n) * time.Second
			}
		}
		if e.RetryAfter == 0 {
			if t, err := time.Parse(time.RFC3339, r.Header.Get("X-RateLimit-Reset")); err == nil {
				e.RetryAfter = time.Until(t)
				if e.RetryAfter < time.Second {
					e.RetryAfter = time.Second
				}
			}
		}
	}
	return e
}

func encodeBody(req Request) ([]byte, string, error) {
	switch {
	case req.Multipart != nil:
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		for _, f := range req.Multipart.Fields {
			if err := w.WriteField(f[0], f[1]); err != nil {
				return nil, "", err
			}
		}
		for _, f := range req.Multipart.Files {
			h := make(textproto.MIMEHeader)
			h.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename=%q`, f.Field, f.Name))
			ct := f.ContentType
			if ct == "" {
				ct = "application/octet-stream"
			}
			h.Set("Content-Type", ct)
			pw, err := w.CreatePart(h)
			if err != nil {
				return nil, "", err
			}
			if _, err := pw.Write(f.Data); err != nil {
				return nil, "", err
			}
		}
		if err := w.Close(); err != nil {
			return nil, "", err
		}
		return buf.Bytes(), w.FormDataContentType(), nil
	case req.Form != nil:
		return []byte(req.Form.Encode()), "application/x-www-form-urlencoded", nil
	case req.JSON != nil:
		b, err := json.Marshal(req.JSON)
		if err != nil {
			return nil, "", err
		}
		return b, "application/json", nil
	}
	return nil, "", nil
}

func (c *Client) debugf(format string, args ...any) {
	if c.Debug != nil {
		fmt.Fprintf(c.Debug, "debug: "+format+"\n", args...)
	}
}

func redactURL(u *url.URL) string {
	cp := *u
	q := cp.Query()
	for _, k := range []string{"access_token", "token", "code", "device_code", "refresh_token", "client_secret"} {
		if q.Has(k) {
			q.Set(k, "REDACTED")
		}
	}
	cp.RawQuery = q.Encode()
	cp.User = nil
	return cp.String()
}

// Get fetches path and decodes the JSON answer into out.
func (c *Client) Get(ctx context.Context, path string, q url.Values, out any) (*Response, error) {
	r, err := c.Do(ctx, Request{Method: http.MethodGet, Path: path, Query: q})
	if err != nil {
		return nil, err
	}
	return r, r.Decode(out)
}

// Send performs a write with a JSON or form body (form when body is url.Values).
func (c *Client) Send(ctx context.Context, method, path string, body any, out any) (*Response, error) {
	req := Request{Method: method, Path: path}
	switch b := body.(type) {
	case nil:
	case url.Values:
		req.Form = b
	case *Multipart:
		req.Multipart = b
	default:
		req.JSON = b
	}
	r, err := c.Do(ctx, req)
	if err != nil {
		return nil, err
	}
	return r, r.Decode(out)
}

// Post is Send with POST.
func (c *Client) Post(ctx context.Context, path string, body, out any) (*Response, error) {
	return c.Send(ctx, http.MethodPost, path, body, out)
}

// LinkRel returns the URL of one relation in an RFC 8288 Link header.
func LinkRel(header, rel string) string {
	for _, part := range strings.Split(header, ",") {
		segs := strings.Split(part, ";")
		if len(segs) < 2 {
			continue
		}
		target := strings.TrimSpace(segs[0])
		if !strings.HasPrefix(target, "<") || !strings.HasSuffix(target, ">") {
			continue
		}
		for _, p := range segs[1:] {
			p = strings.TrimSpace(p)
			if !strings.HasPrefix(p, "rel=") {
				continue
			}
			for _, r := range strings.Fields(strings.Trim(strings.TrimPrefix(p, "rel="), `"`)) {
				if r == rel {
					return target[1 : len(target)-1]
				}
			}
		}
	}
	return ""
}
