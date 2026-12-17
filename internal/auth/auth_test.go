// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/api/mocktest"
)

func init() { PollUnit = time.Millisecond }

func setup(t *testing.T, opts mocktest.Options) (*mocktest.Server, *api.Client, *api.ServerInfo) {
	t.Helper()
	srv := mocktest.New(t, opts)
	info, err := api.Probe(context.Background(), srv.URL, false)
	if err != nil {
		t.Fatal(err)
	}
	c, err := api.New(info.APIBase)
	if err != nil {
		t.Fatal(err)
	}
	return srv, c, info
}

func TestDeviceFlow(t *testing.T) {
	srv, c, info := setup(t, mocktest.Options{PendingPolls: 3, SlowDown: true})
	ctx := context.Background()
	app, err := Register(ctx, c, info, []string{OOB}, "read write")
	if err != nil || app.ClientID != "cid" || app.ClientSecret != "csecret" {
		t.Fatalf("register: %+v %v", app, err)
	}
	dc, err := StartDevice(ctx, c, info, app, "read write")
	if err != nil || dc.UserCode != "ABCD-EFGH" || dc.Interval != 1 {
		t.Fatalf("start: %+v %v", dc, err)
	}
	start := time.Now()
	tok, err := PollDevice(ctx, c, info, app, dc)
	if err != nil {
		t.Fatal(err)
	}
	if tok.AccessToken == "" || tok.RefreshToken == "" || tok.ExpiresAt().IsZero() {
		t.Fatalf("token %+v", tok)
	}
	// slow_down added 5 units on top of 4 polls of 1 unit
	if time.Since(start) < 8*time.Millisecond {
		t.Errorf("slow_down not honoured (%s)", time.Since(start))
	}
	_ = srv
}

func TestDeviceDenied(t *testing.T) {
	_, c, info := setup(t, mocktest.Options{Deny: true})
	app := &App{ClientID: "cid", ClientSecret: "csecret"}
	dc, err := StartDevice(context.Background(), c, info, app, "read")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PollDevice(context.Background(), c, info, app, dc); !errors.Is(err, ErrDenied) {
		t.Fatalf("err = %v", err)
	}
}

func TestDeviceExpired(t *testing.T) {
	_, c, info := setup(t, mocktest.Options{PendingPolls: 1000})
	app := &App{ClientID: "cid", ClientSecret: "csecret"}
	dc := &DeviceCode{DeviceCode: "dev-code", UserCode: "X", Interval: 1, ExpiresIn: 0}
	if _, err := PollDevice(context.Background(), c, info, app, dc); !errors.Is(err, ErrExpired) {
		t.Fatalf("err = %v", err)
	}
}

func TestNoDeviceFlowOnMastodon(t *testing.T) {
	_, c, info := setup(t, mocktest.Options{Mastodon: true})
	if _, err := StartDevice(context.Background(), c, info, &App{ClientID: "cid"}, "read"); !errors.Is(err, ErrNoDeviceFlow) {
		t.Fatalf("err = %v", err)
	}
}

// TestBrowserFlow plays the browser: it follows the authorize URL, which the
// mock answers with a redirect to the loopback listener.
func TestBrowserFlow(t *testing.T) {
	_, c, info := setup(t, mocktest.Options{Mastodon: true})
	var shown string
	b := &Browser{
		Open: func(u string) error {
			go func() {
				res, err := http.Get(u)
				if err == nil {
					res.Body.Close()
				}
			}()
			return nil
		},
		Show: func(u string, opened bool) { shown = u },
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	app, tok, err := b.SignIn(ctx, c, info, "read write")
	if err != nil {
		t.Fatal(err)
	}
	if app.ClientID != "cid" || tok.AccessToken == "" {
		t.Fatalf("app %+v tok %+v", app, tok)
	}
	u, _ := url.Parse(shown)
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || len(q.Get("state")) < 16 {
		t.Errorf("authorize URL lacks PKCE/state: %s", shown)
	}
	if !strings.HasPrefix(q.Get("redirect_uri"), "http://127.0.0.1:") {
		t.Errorf("redirect_uri %s", q.Get("redirect_uri"))
	}
}

func TestBrowserFlowStateMismatch(t *testing.T) {
	_, c, info := setup(t, mocktest.Options{Mastodon: true})
	b := &Browser{
		Open: func(u string) error {
			pu, _ := url.Parse(u)
			redirect := pu.Query().Get("redirect_uri")
			go func() {
				res, err := http.Get(redirect + "?code=forged&state=wrong")
				if err == nil {
					res.Body.Close()
				}
			}()
			return nil
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, _, err := b.SignIn(ctx, c, info, "read"); err == nil || !strings.Contains(err.Error(), "state") {
		t.Fatalf("err = %v", err)
	}
}

func TestRefreshRotation(t *testing.T) {
	srv, c, info := setup(t, mocktest.Options{})
	_, r1 := srv.IssueToken()
	ctx := context.Background()
	t1, err := Refresh(ctx, c, info, "cid", "csecret", r1)
	if err != nil || t1.RefreshToken == r1 {
		t.Fatalf("refresh: %+v %v", t1, err)
	}
	// presenting the spent refresh token again is refused and revokes the new one too
	if _, err := Refresh(ctx, c, info, "cid", "csecret", r1); !api.IsStatus(err, 400) {
		t.Fatalf("reuse: %v", err)
	}
	if _, err := Refresh(ctx, c, info, "cid", "csecret", t1.RefreshToken); !api.IsStatus(err, 400) {
		t.Fatalf("after reuse the whole authorization should be gone: %v", err)
	}
	if err := Revoke(ctx, c, info, "cid", "csecret", t1.AccessToken); err != nil {
		t.Fatal(err)
	}
	if len(srv.Revoked) != 1 {
		t.Errorf("revoked %v", srv.Revoked)
	}
}

func TestNextcloudLoginFlow(t *testing.T) {
	var polls int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.php/login/v2":
			w.Write([]byte(`{"poll":{"token":"pt","endpoint":"` + srv.URL + `/index.php/login/v2/poll"},"login":"` + srv.URL + `/login/v2/flow/x"}`))
		case "/index.php/login/v2/poll":
			_ = r.ParseForm()
			if r.Form.Get("token") != "pt" || atomic.AddInt32(&polls, 1) < 2 {
				w.WriteHeader(404)
				return
			}
			w.Write([]byte(`{"server":"` + srv.URL + `","loginName":"maya","appPassword":"secret-app-pw"}`))
		case "/ocs/v2.php/core/apppassword":
			if u, p, ok := r.BasicAuth(); !ok || u != "maya" || p != "secret-app-pw" || r.Header.Get("OCS-APIRequest") != "true" {
				w.WriteHeader(401)
				return
			}
			w.Write([]byte(`{}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	c, _ := api.New(srv.URL + "/index.php/apps/social/")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	lf, err := StartNextcloud(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	ap, err := PollNextcloud(ctx, c, lf)
	if err != nil || ap.AppPassword != "secret-app-pw" || ap.LoginName != "maya" {
		t.Fatalf("%+v %v", ap, err)
	}
	c.Nextcloud = &api.BasicAuth{User: ap.LoginName, Password: ap.AppPassword}
	if err := DeleteAppPassword(ctx, c); err != nil {
		t.Fatal(err)
	}
}
