// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alohasocial/cli/internal/api/mocktest"
)

func TestCandidates(t *testing.T) {
	cases := []struct {
		in        string
		allowHTTP bool
		want      []string
		err       bool
	}{
		{"cloud.example.com", false, []string{"https://cloud.example.com/", "https://cloud.example.com/index.php/apps/social/", "https://cloud.example.com/apps/social/"}, false},
		{"https://cloud.example.com/nc/index.php/apps/social/", false, []string{"https://cloud.example.com/nc/", "https://cloud.example.com/nc/index.php/apps/social/", "https://cloud.example.com/nc/apps/social/"}, false},
		{"maya@cloud.example.com", false, []string{"https://cloud.example.com/", "https://cloud.example.com/index.php/apps/social/", "https://cloud.example.com/apps/social/"}, false},
		{"http://cloud.example.com", false, nil, true},
		{"http://cloud.example.com", true, []string{"http://cloud.example.com/", "http://cloud.example.com/index.php/apps/social/", "http://cloud.example.com/apps/social/"}, false},
		{"http://127.0.0.1:8080", false, []string{"http://127.0.0.1:8080/", "http://127.0.0.1:8080/index.php/apps/social/", "http://127.0.0.1:8080/apps/social/"}, false},
		{"", false, nil, true},
	}
	for _, c := range cases {
		got, err := Candidates(c.in, c.allowHTTP)
		if (err != nil) != c.err {
			t.Errorf("Candidates(%q): err = %v, want error %v", c.in, err, c.err)
			continue
		}
		if c.err {
			continue
		}
		if strings.Join(got, " ") != strings.Join(c.want, " ") {
			t.Errorf("Candidates(%q) =\n %v\nwant\n %v", c.in, got, c.want)
		}
	}
	// a bare loopback address also tries plain http
	got, _ := Candidates("localhost:8130", false)
	if len(got) != 6 || !strings.HasPrefix(got[3], "http://localhost:8130/") {
		t.Errorf("loopback without scheme: %v", got)
	}
}

func TestIsLoopbackHost(t *testing.T) {
	for h, want := range map[string]bool{"localhost": true, "localhost:8130": true, "127.0.0.1": true, "[::1]:80": true, "cloud.example": false, "10.0.0.1": false} {
		if IsLoopbackHost(h) != want {
			t.Errorf("IsLoopbackHost(%q) != %v", h, want)
		}
	}
}

func TestLinkRel(t *testing.T) {
	h := `<https://a.example/api/v1/timelines/home?max_id=9>; rel="next", <https://a.example/api/v1/timelines/home?min_id=20>; rel="prev"`
	if got := LinkRel(h, "next"); got != "https://a.example/api/v1/timelines/home?max_id=9" {
		t.Errorf("next = %q", got)
	}
	if got := LinkRel(h, "prev"); !strings.Contains(got, "min_id=20") {
		t.Errorf("prev = %q", got)
	}
	if LinkRel(h, "last") != "" || LinkRel("", "next") != "" || LinkRel("garbage", "next") != "" {
		t.Error("missing relation should be empty")
	}
}

func TestErrorMapping(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/setup":
			w.WriteHeader(403)
			w.Write([]byte(`{"error":"account-not-set-up","setup_url":"https://x/setup"}`))
		case "/plain":
			w.WriteHeader(422)
			w.Write([]byte(`Validation failed`))
		case "/html":
			w.WriteHeader(500)
			w.Write([]byte(`<html>oops</html>`))
		}
	}))
	defer srv.Close()
	c, _ := New(srv.URL)
	_, err := c.Get(context.Background(), "/setup", nil, nil)
	var e *Error
	if !errors.As(err, &e) || e.Status != 403 || e.Code != "account-not-set-up" || e.SetupURL != "https://x/setup" {
		t.Fatalf("setup error = %#v", err)
	}
	_, err = c.Get(context.Background(), "/plain", nil, nil)
	if !errors.As(err, &e) || e.Message != "Validation failed" || !IsStatus(err, 422) {
		t.Fatalf("plain error = %#v", err)
	}
	_, err = c.Get(context.Background(), "/html", nil, nil)
	if !errors.As(err, &e) || e.Message != "" || e.Status != 500 {
		t.Fatalf("html error = %#v", err)
	}
	if !strings.Contains(err.Error(), "HTTP 500") {
		t.Errorf("message %q", err.Error())
	}
}

type refresher struct {
	token     atomic.Value
	refreshes int32
	newToken  string
}

func (r *refresher) Authorization(context.Context) (string, error) {
	return "Bearer " + r.token.Load().(string), nil
}

func (r *refresher) Refresh(context.Context, string) (bool, error) {
	atomic.AddInt32(&r.refreshes, 1)
	if r.newToken == "" {
		return false, nil
	}
	r.token.Store(r.newToken)
	return true, nil
}

func TestRefreshOn401(t *testing.T) {
	srv := mocktest.New(t, mocktest.Options{})
	old, _ := srv.IssueToken()
	srv.ExpireAll()
	fresh, _ := srv.IssueToken()
	c, _ := New(srv.URL)
	r := &refresher{newToken: fresh}
	r.token.Store(old)
	c.Auth = r
	var me Account
	if _, err := c.Get(context.Background(), "/api/v1/accounts/verify_credentials", nil, &me); err != nil {
		t.Fatal(err)
	}
	if me.Username != "maya" || r.refreshes != 1 {
		t.Fatalf("username %q, refreshes %d", me.Username, r.refreshes)
	}
	// nothing to refresh with: the 401 is passed on, after one attempt
	srv.ExpireAll()
	r2 := &refresher{}
	r2.token.Store(fresh)
	c.Auth = r2
	_, err := c.Get(context.Background(), "/api/v1/accounts/verify_credentials", nil, nil)
	if !IsStatus(err, 401) || r2.refreshes != 1 {
		t.Fatalf("err %v, refreshes %d", err, r2.refreshes)
	}
}

func TestRateLimitWaitsOnce(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		if r.URL.Path == "/long" || n == 1 {
			w.Header().Set("Retry-After", map[bool]string{true: "120", false: "2"}[r.URL.Path == "/long"])
			w.WriteHeader(429)
			w.Write([]byte(`{"error":"Too many requests"}`))
			return
		}
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	c, _ := New(srv.URL)
	var slept []time.Duration
	c.Sleep = func(d time.Duration) { slept = append(slept, d) }
	var out map[string]bool
	if _, err := c.Get(context.Background(), "/short", nil, &out); err != nil || !out["ok"] {
		t.Fatalf("err %v out %v", err, out)
	}
	if len(slept) != 1 || slept[0] != 2*time.Second {
		t.Fatalf("slept %v", slept)
	}
	// a long wait is not taken: the error is returned with RetryAfter
	_, err := c.Get(context.Background(), "/long", nil, nil)
	var e *Error
	if !errors.As(err, &e) || e.RetryAfter != 120*time.Second || len(slept) != 1 {
		t.Fatalf("err %v slept %v", err, slept)
	}
}

func TestNoCredentialsToOtherHost(t *testing.T) {
	srv := mocktest.New(t, mocktest.Options{})
	tok, _ := srv.IssueToken()
	c, _ := New(srv.URL)
	r := &refresher{}
	r.token.Store(tok)
	c.Auth = r
	_, err := c.Get(context.Background(), "https://elsewhere.example/api/v1/x", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "another host") {
		t.Fatalf("err = %v", err)
	}
}

func TestPaginationAndIDs(t *testing.T) {
	srv := mocktest.New(t, mocktest.Options{})
	tok, _ := srv.IssueToken()
	c, _ := New(srv.URL)
	r := &refresher{}
	r.token.Store(tok)
	c.Auth = r
	var page []Status
	resp, err := c.Get(context.Background(), "/api/v1/timelines/home", map[string][]string{"limit": {"2"}}, &page)
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 2 || resp.Next() == "" {
		t.Fatalf("len %d next %q", len(page), resp.Next())
	}
	var page2 []Status
	resp2, err := c.Get(context.Background(), resp.Next(), nil, &page2)
	if err != nil {
		t.Fatal(err)
	}
	if len(page2) != 2 || page2[0].ID != "102" || resp2.Next() != "" {
		t.Fatalf("page2 %v next %q", page2, resp2.Next())
	}
	if page[1].Reblog == nil || page[1].Shown().ID != "104" {
		t.Error("boost not decoded")
	}
}

func TestIDAndInt64Decoding(t *testing.T) {
	var v struct {
		A ID    `json:"a"`
		B ID    `json:"b"`
		C Int64 `json:"c"`
		D Int64 `json:"d"`
	}
	if err := json.Unmarshal([]byte(`{"a":"12","b":34,"c":"56","d":7.0}`), &v); err != nil {
		t.Fatal(err)
	}
	if v.A != "12" || v.B != "34" || v.C != 56 || v.D != 7 {
		t.Fatalf("%+v", v)
	}
}

func TestProbe(t *testing.T) {
	aloha := mocktest.New(t, mocktest.Options{})
	info, err := Probe(context.Background(), aloha.URL, false)
	if err != nil {
		t.Fatal(err)
	}
	if !info.IsAloha || info.OAuth.Device == "" || !info.OAuth.PKCE || info.MaxCharacters != 500 || !info.ForYou {
		t.Fatalf("aloha info %+v", info)
	}
	masto := mocktest.New(t, mocktest.Options{Mastodon: true})
	info, err = Probe(context.Background(), masto.URL, false)
	if err != nil {
		t.Fatal(err)
	}
	if info.IsAloha || info.Software != "mastodon" || info.OAuth.Device != "" {
		t.Fatalf("mastodon info %+v", info)
	}
}
