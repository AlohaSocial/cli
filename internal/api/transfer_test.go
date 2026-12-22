// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type fixedAuth struct{}

func (fixedAuth) Authorization(context.Context) (string, error) { return "Bearer secret", nil }
func (fixedAuth) Refresh(context.Context, string) (bool, error) { return false, nil }

// TestLinksOfAProxiedServerStayOnTLS: a server that does not know about its
// TLS proxy links to http://. The token must not follow there.
func TestLinksOfAProxiedServerStayOnTLS(t *testing.T) {
	c, _ := New("https://cloud.example.com")
	c.Auth = fixedAuth{}
	var seen []string
	c.HTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		seen = append(seen, r.URL.String())
		h := http.Header{"Link": {`<http://cloud.example.com/api/v1/timelines/home?max_id=1>; rel="next"`}}
		return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader("[]")), Request: r}, nil
	})}
	r, err := c.Get(context.Background(), "/api/v1/timelines/home", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Get(context.Background(), r.Next(), nil, nil); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 || seen[1] != "https://cloud.example.com/api/v1/timelines/home?max_id=1" {
		t.Fatalf("requests %q", seen)
	}
	// a redirect cannot do it either
	c.HTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Scheme == "http" {
			t.Errorf("sent to %s with %q", r.URL, r.Header.Get("Authorization"))
		}
		return &http.Response{StatusCode: 302, Header: http.Header{"Location": {"http://cloud.example.com/x"}}, Body: http.NoBody, Request: r}, nil
	})}
	if _, err := c.Get(context.Background(), "/api/v1/timelines/home", nil, nil); err == nil || !strings.Contains(err.Error(), "refusing a redirect") {
		t.Fatalf("err %v", err)
	}
}

// TestSlowUploadIsNotCutOff: an upload may take any time as long as it moves.
func TestSlowUploadIsNotCutOff(t *testing.T) {
	const size = 24 << 20
	got := make(chan int64, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength < size {
			t.Errorf("Content-Length %d", r.ContentLength)
		}
		mr, err := r.MultipartReader()
		if err != nil {
			t.Error(err)
			return
		}
		var n int64
		for {
			p, err := mr.NextPart()
			if err != nil {
				break
			}
			if p.FormName() != "file" {
				continue
			}
			buf := make([]byte, 1<<20)
			for {
				k, err := io.ReadFull(p, buf)
				n += int64(k)
				if err != nil {
					break
				}
				time.Sleep(30 * time.Millisecond)
			}
		}
		got <- n
		_, _ = w.Write([]byte(`{"id":"1"}`))
	}))
	defer srv.Close()
	c, _ := New(srv.URL)
	c.Idle = 350 * time.Millisecond
	opened := 0
	part := FilePart{Field: "file", Name: "v.mp4", Size: size, Open: func() (io.ReadCloser, error) {
		opened++
		return io.NopCloser(io.LimitReader(zeros{}, size)), nil
	}}
	start := time.Now()
	_, err := c.Post(context.Background(), "/api/v2/media", &Multipart{Fields: [][2]string{{"description", "x"}}, Files: []FilePart{part}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if n := <-got; n != size || opened != 1 {
		t.Errorf("%d bytes arrived, opened %d times", n, opened)
	}
	if time.Since(start) < c.Idle {
		t.Skip("too fast to say anything")
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestStalledRequestEnds(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-release }))
	defer srv.Close()
	defer close(release)
	c, _ := New(srv.URL)
	c.Idle = 80 * time.Millisecond
	_, err := c.Get(context.Background(), "/api/v1/instance", nil, nil)
	var ne *NetworkError
	if !errors.As(err, &ne) || !strings.Contains(err.Error(), "stood still") {
		t.Fatalf("err %v", err)
	}
}

// TestMultipartIsSentAgain: the second try after a renewed token has the file too.
func TestMultipartIsSentAgain(t *testing.T) {
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, _, err := r.FormFile("file")
		if err != nil {
			t.Error(err)
			return
		}
		b, _ := io.ReadAll(f)
		bodies = append(bodies, string(b)+"|"+r.FormValue("description"))
		if len(bodies) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c, _ := New(srv.URL)
	c.HTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		res, err := http.DefaultTransport.RoundTrip(r)
		if err == nil {
			res.Header.Set("Retry-After", "1")
		}
		return res, err
	})}
	c.Sleep = func(time.Duration) {}
	mp := &Multipart{Fields: [][2]string{{"description", "alt"}}, Files: []FilePart{{Field: "file", Name: `odd "name".jpg`, Size: 5,
		Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader([]byte("hello"))), nil }}}}
	if _, err := c.Post(context.Background(), "/api/v2/media", mp, nil); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 2 || bodies[0] != "hello|alt" || bodies[1] != "hello|alt" {
		t.Fatalf("bodies %q", bodies)
	}
}
