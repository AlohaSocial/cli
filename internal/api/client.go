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
	// Refresh renews the credentials after the server refused used, the
	// Authorization header of the failed request. When they have been renewed
	// since, by a request beside it, it renews nothing and returns true. It
	// returns false when nothing could be renewed (no refresh token), so the
	// 401 is passed on.
	Refresh(ctx context.Context, used string) (bool, error)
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
	// Idle ends a request on which nothing has moved in either direction for
	// this long (default DefaultIdle). There is no limit on the whole request:
	// a large video on a slow line may take its time.
	Idle time.Duration
	// Sleep is replaced in tests.
	Sleep func(time.Duration)
}

// DefaultIdle is how long a request may stand still.
const DefaultIdle = 90 * time.Second

// uploadIdle is the same for uploads: once everything is sent, some servers
// process the file before they answer.
const uploadIdle = 5 * time.Minute

// New makes a client for an API base.
func New(base string) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	if !strings.HasSuffix(u.Path, "/") {
		u.Path += "/"
	}
	return &Client{Base: u, HTTP: &http.Client{}}, nil
}

// FilePart is one file of a multipart body.
type FilePart struct {
	Field       string
	Name        string
	ContentType string
	Data        []byte
	// Open and Size replace Data for a file that is read while it is sent, so
	// that a video does not have to fit into memory.
	Open func() (io.ReadCloser, error)
	Size int64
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
	Body         []byte // sent as it is, with ContentType
	ContentType  string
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
	if err := Unmarshal(r.Body, v); err != nil {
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
		u, err := url.Parse(path)
		if err == nil && u.Scheme == "http" && c.Base.Scheme == "https" && u.Hostname() == c.Base.Hostname() {
			// A server behind a TLS proxy that does not know about it writes
			// http:// into its links. Following one would send the token in
			// clear text.
			u.Scheme, u.Host = "https", c.Base.Host
		}
		return u, err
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

// RootURL is the address of the Nextcloud the API belongs to.
func (c *Client) RootURL() string { return c.root().String() }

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
	body, err := encodeBody(req)
	if err != nil {
		return nil, err
	}
	refreshed, waited := false, false
	for {
		used := ""
		if !req.NoAuth && !req.UseNextcloud && c.Auth != nil {
			if used, err = c.Auth.Authorization(ctx); err != nil {
				return nil, err
			}
		}
		resp, err := c.once(ctx, req, body, used)
		if err == nil {
			return resp, nil
		}
		var apiErr *Error
		if !errors.As(err, &apiErr) {
			return nil, err
		}
		if apiErr.Status == http.StatusUnauthorized && !refreshed && !req.NoAuth && !req.UseNextcloud && c.Auth != nil {
			refreshed = true
			ok, rerr := c.Auth.Refresh(ctx, used)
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

func (c *Client) once(ctx context.Context, req Request, body *payload, auth string) (*Response, error) {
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
	idle := c.Idle
	if idle <= 0 {
		idle = DefaultIdle
		if req.Multipart != nil {
			idle = uploadIdle
		}
	}
	rctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stalled := time.AfterFunc(idle, func() { cancel(errStalled) })
	defer stalled.Stop()
	moved := func() { stalled.Reset(idle) }
	hr, err := http.NewRequestWithContext(rctx, method, u.String(), nil)
	if err != nil {
		return nil, err
	}
	hr.Header.Set("User-Agent", version.UserAgent())
	hr.Header.Set("Accept", "application/json")
	if body != nil {
		hr.Header.Set("Content-Type", body.contentType)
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
	case auth != "":
		hr.Header.Set("Authorization", auth)
	}
	if body != nil {
		hr.ContentLength = body.size
		hr.GetBody = func() (io.ReadCloser, error) {
			src, err := body.open()
			if err != nil {
				return nil, err
			}
			return &watchedReader{src, moved}, nil
		}
		if hr.Body, err = hr.GetBody(); err != nil {
			return nil, err
		}
	}
	httpc := c.HTTP
	if httpc == nil {
		httpc = http.DefaultClient
	}
	if httpc.CheckRedirect == nil {
		cp := *httpc
		cp.CheckRedirect = keepTLS
		httpc = &cp
	}
	failed := func(err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if context.Cause(rctx) == errStalled {
			err = errStalled
		}
		return &NetworkError{Err: err}
	}
	start := time.Now()
	res, err := httpc.Do(hr)
	if err != nil {
		return nil, failed(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(&watchedReader{res.Body, moved}, 64<<20))
	if err != nil {
		return nil, failed(err)
	}
	c.debugf("%s %s → %d (%s, %d bytes)", method, redactURL(u), res.StatusCode, time.Since(start).Round(time.Millisecond), len(data))
	resp := &Response{Status: res.StatusCode, Header: res.Header, Body: data, URL: u.String()}
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		return resp, nil
	}
	return nil, makeError(resp)
}

// errStalled is why a request on which nothing moves any more is given up.
var errStalled = errors.New("the connection stood still for too long")

// watchedReader reports every piece of data that passes.
type watchedReader struct {
	io.ReadCloser
	moved func()
}

func (r *watchedReader) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	if n > 0 {
		r.moved()
	}
	return n, err
}

// keepTLS refuses a redirect from https to http: the same host would get the
// token in clear text.
func keepTLS(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if req.URL.Scheme != "https" && via[len(via)-1].URL.Scheme == "https" {
		return errors.New("refusing a redirect from https to " + req.URL.Scheme)
	}
	return nil
}

// ErrNoNextcloud means a route needs the Nextcloud app password and there is none.
var ErrNoNextcloud = errors.New("this needs the Nextcloud sign-in: run `aloha login --nextcloud`")

func makeError(r *Response) *Error {
	e := &Error{Status: r.Status, URL: r.URL, Body: r.Body}
	var obj map[string]any
	if Unmarshal(r.Body, &obj) == nil {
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
		e.Message = strings.TrimSpace(StripControls(string(r.Body)))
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

// payload is a request body that can be sent more than once.
type payload struct {
	contentType string
	size        int64
	open        func() (io.ReadCloser, error)
}

func bytesPayload(b []byte, contentType string) *payload {
	return &payload{contentType: contentType, size: int64(len(b)),
		open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(b)), nil }}
}

// encodeBody prepares the body of a request; nil means there is none.
func encodeBody(req Request) (*payload, error) {
	switch {
	case req.Body != nil:
		return bytesPayload(req.Body, req.ContentType), nil
	case req.Multipart != nil:
		return encodeMultipart(req.Multipart)
	case req.Form != nil:
		return bytesPayload([]byte(req.Form.Encode()), "application/x-www-form-urlencoded"), nil
	case req.JSON != nil:
		b, err := json.Marshal(req.JSON)
		if err != nil {
			return nil, err
		}
		return bytesPayload(b, "application/json"), nil
	}
	return nil, nil
}

// encodeMultipart writes everything but the files into memory and puts the
// files between those pieces only while the body is sent.
func encodeMultipart(m *Multipart) (*payload, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for _, f := range m.Fields {
		if err := w.WriteField(f[0], f[1]); err != nil {
			return nil, err
		}
	}
	type piece struct {
		head []byte
		file FilePart
	}
	var pieces []piece
	take := func() []byte {
		b := append([]byte(nil), buf.Bytes()...)
		buf.Reset()
		return b
	}
	size := int64(0)
	for _, f := range m.Files {
		h := make(textproto.MIMEHeader)
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename=%q`, f.Field, f.Name))
		ct := f.ContentType
		if ct == "" {
			ct = "application/octet-stream"
		}
		h.Set("Content-Type", ct)
		if _, err := w.CreatePart(h); err != nil {
			return nil, err
		}
		if f.Open == nil {
			data := f.Data
			f.Size = int64(len(data))
			f.Open = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil }
		}
		p := piece{take(), f}
		size += int64(len(p.head)) + f.Size
		pieces = append(pieces, p)
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	tail := take()
	size += int64(len(tail))
	return &payload{contentType: w.FormDataContentType(), size: size, open: func() (io.ReadCloser, error) {
		body := &filesReader{}
		var rs []io.Reader
		for _, p := range pieces {
			f, err := p.file.Open()
			if err != nil {
				body.Close()
				return nil, err
			}
			body.files = append(body.files, f)
			// never more than announced, should the file grow meanwhile
			rs = append(rs, bytes.NewReader(p.head), io.LimitReader(f, p.file.Size))
		}
		body.Reader = io.MultiReader(append(rs, bytes.NewReader(tail))...)
		return body, nil
	}}, nil
}

// filesReader is a body with the files it reads from.
type filesReader struct {
	io.Reader
	files []io.Closer
}

func (r *filesReader) Close() error {
	for _, f := range r.files {
		_ = f.Close()
	}
	return nil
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
