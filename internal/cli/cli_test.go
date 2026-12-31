// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/api/mocktest"
	"github.com/alohasocial/cli/internal/render"
	"github.com/alohasocial/cli/internal/store"
)

var update = flag.Bool("update", false, "rewrite golden files")

// env is a temporary config dir with one signed-in account on a mock server.
type env struct {
	t    *testing.T
	srv  *mocktest.Server
	dir  string
	name string
}

func newEnv(t *testing.T, opts mocktest.Options) *env {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("ALOHA_CONFIG_DIR", dir)
	t.Setenv("ALOHA_KEYRING", "file")
	t.Setenv("ALOHA_TOKEN", "")
	t.Setenv("ALOHA_ACCOUNT", "")
	t.Setenv("NO_COLOR", "1")
	t.Setenv("COLUMNS", "80")
	srv := mocktest.New(t, opts)
	info, err := api.Probe(context.Background(), srv.URL, false)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := store.LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	name := "maya@" + info.Domain
	cfg.Accounts[name] = &store.Account{Name: name, Server: srv.URL, Username: "maya", Acct: "maya", ClientID: "cid", Info: *info}
	cfg.Default = name
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	access, refresh := srv.IssueToken()
	sec := store.NewSecrets(dir)
	sec.Warn = nil
	if err := sec.Put(name, &store.Secret{AccessToken: access, RefreshToken: refresh, ClientSecret: "csecret", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	render.Now = func() time.Time { return time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { render.Now = time.Now })
	return &env{t: t, srv: srv, dir: dir, name: name}
}

func newTestApp(stdin string) (*App, *bytes.Buffer, *bytes.Buffer) {
	app := NewApp()
	out, errb := &bytes.Buffer{}, &bytes.Buffer{}
	app.Out, app.Err, app.In = out, errb, strings.NewReader(stdin)
	app.Secrets.Warn = nil
	return app, out, errb
}

// run executes `aloha args…` and returns stdout, stderr and the exit code.
func (e *env) run(stdin string, args ...string) (string, string, int) {
	app, out, errb := newTestApp(stdin)
	root := NewRoot(app)
	root.SetArgs(append([]string{}, args...)) // nil would mean the test binary's own
	err := root.ExecuteContext(context.Background())
	if err != nil {
		fmt.Fprintln(errb, "aloha: "+Explain(err))
	}
	return out.String(), errb.String(), ExitCode(err)
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		_ = os.MkdirAll("testdata", 0o755)
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test -update)", err)
	}
	if got != string(want) {
		t.Errorf("%s differs:\n--- got\n%s\n--- want\n%s", name, got, want)
	}
}

func TestFeedPlainGolden(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	out, stderr, code := e.run("", "feed", "--plain", "-n", "4")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	golden(t, "feed_plain.txt", out)
	// @N refers to the listing just printed
	if _, stderr, code := e.run("", "like", "@1"); code != 0 {
		t.Fatalf("like @1: exit %d %s", code, stderr)
	}
	if !e.srv.Favourited["105"] {
		t.Error("like @1 did not reach post 105")
	}
	// the boost at @2 acts on the boosted post
	if _, _, code := e.run("", "like", "@2"); code != 0 || !e.srv.Favourited["104"] {
		t.Errorf("like @2: code %d favourited %v", code, e.srv.Favourited)
	}
}

func TestFeedPagination(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	out, _, code := e.run("", "feed", "--json", "-n", "3")
	if code != 0 {
		t.Fatal(code)
	}
	var items []map[string]any
	if err := json.Unmarshal([]byte(out), &items); err != nil || len(items) != 3 {
		t.Fatalf("items %d err %v", len(items), err)
	}
	out, _, _ = e.run("", "feed", "--json", "--all")
	_ = json.Unmarshal([]byte(out), &items)
	if len(items) != 4 {
		t.Fatalf("--all gave %d items", len(items))
	}
	// --json passes the server's fields through untouched
	if _, ok := items[0]["favourites_count"]; !ok {
		t.Error("raw JSON fields missing")
	}
}

func TestAlohaOnlyOnMastodon(t *testing.T) {
	e := newEnv(t, mocktest.Options{Mastodon: true})
	_, stderr, code := e.run("", "feed", "foryou")
	if code != ExitUnsupported || !strings.Contains(stderr, "Aloha Social feature") {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	// Photos fall back to filtering on the client
	out, _, code := e.run("", "feed", "photos", "--json")
	if code != 0 {
		t.Fatal(code)
	}
	var items []map[string]any
	_ = json.Unmarshal([]byte(out), &items)
	if len(items) != 1 || items[0]["id"] != "105" {
		t.Fatalf("photos filter: %v", items)
	}
}

func TestExpiredTokenIsRefreshed(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.ExpireAll()
	_, stderr, code := e.run("", "account", "whoami")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if e.srv.RefreshCalls != 1 {
		t.Fatalf("refresh calls %d", e.srv.RefreshCalls)
	}
	sec := store.NewSecrets(e.dir)
	got, err := sec.Get(e.name)
	if err != nil || got.AccessToken == "access-1" || got.RefreshToken == "refresh-1" {
		t.Fatalf("stored token not rotated: %+v %v", got, err)
	}
}

// TestConcurrentRefreshUsesOneRefreshToken simulates two aloha processes
// whose token expired at the same time: only one may spend the refresh
// token, or the server revokes the whole authorization.
func TestConcurrentRefreshUsesOneRefreshToken(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	var sources []*tokenSource
	for i := 0; i < 4; i++ {
		app, _, _ := newTestApp("")
		c, _, err := app.Client(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		ts := c.Auth.(*tokenSource)
		if _, err := ts.Authorization(context.Background()); err != nil { // loads the old token
			t.Fatal(err)
		}
		sources = append(sources, ts)
	}
	e.srv.ExpireAll()
	var wg sync.WaitGroup
	errs := make([]error, len(sources))
	for i, ts := range sources {
		wg.Add(1)
		go func(i int, ts *tokenSource) {
			defer wg.Done()
			_, errs[i] = ts.Refresh(context.Background(), "Bearer access-1")
		}(i, ts)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if e.srv.RefreshCalls != 1 {
		t.Fatalf("%d refreshes; the refresh token was spent more than once", e.srv.RefreshCalls)
	}
	// every process now works with the new token
	for _, ts := range sources {
		h, _ := ts.Authorization(context.Background())
		c, _ := api.New(e.srv.URL)
		c.Auth = staticAuth(h)
		if _, err := c.Get(context.Background(), "/api/v1/accounts/verify_credentials", nil, nil); err != nil {
			t.Fatalf("after refresh: %v", err)
		}
	}
}

func TestPostFromStdin(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	out, stderr, code := e.run("Hello from a pipe\n", "post", "-", "--cw", "test", "--visibility", "followers")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if !strings.Contains(out, "Posted:") || len(e.srv.Posts) != 1 {
		t.Fatalf("out %q posts %v", out, e.srv.Posts)
	}
	p := e.srv.Posts[0]
	if p["status"] != "Hello from a pipe" || p["spoiler_text"] != "test" || p["visibility"] != "private" {
		t.Errorf("post body %v", p)
	}
	// too long for the server's 500 characters
	_, _, code = e.run("", "post", strings.Repeat("x", 501))
	if code != ExitRefused {
		t.Errorf("long post exit %d", code)
	}
	_, _, code = e.run("", "post", "--poll", "only-one", "x")
	if code != ExitUsage {
		t.Errorf("bad poll exit %d", code)
	}
}

func TestNotSignedIn(t *testing.T) {
	t.Setenv("ALOHA_CONFIG_DIR", t.TempDir())
	t.Setenv("ALOHA_KEYRING", "file")
	t.Setenv("ALOHA_TOKEN", "")
	app, _, _ := newTestApp("")
	root := NewRoot(app)
	root.SetArgs([]string{"feed"})
	err := root.ExecuteContext(context.Background())
	if ExitCode(err) != ExitAuth {
		t.Fatalf("exit %d (%v)", ExitCode(err), err)
	}
}

func TestDestructiveNeedsYesWithoutTTY(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	_, stderr, code := e.run("", "delete", "105")
	if code != ExitUsage || !strings.Contains(stderr, "--yes") {
		t.Fatalf("exit %d %s", code, stderr)
	}
}

func TestExitCodes(t *testing.T) {
	cases := []struct {
		err  error
		want int
	}{
		{nil, ExitOK},
		{errors.New("x"), ExitGeneral},
		{usageErr("bad"), ExitUsage},
		{store.ErrNotSignedIn, ExitAuth},
		{api.ErrNoNextcloud, ExitAuth},
		{&api.Error{Status: http.StatusUnauthorized}, ExitAuth},
		{&api.Error{Status: http.StatusForbidden, Code: "account-not-set-up"}, ExitAuth},
		{&api.Error{Status: http.StatusNotFound}, ExitNotFound},
		{&api.Error{Status: http.StatusForbidden}, ExitRefused},
		{&api.Error{Status: http.StatusUnprocessableEntity}, ExitRefused},
		{&api.Error{Status: http.StatusTooManyRequests}, ExitRateLimited},
		{&api.Error{Status: http.StatusNotImplemented}, ExitUnsupported},
		{&api.Error{Status: http.StatusBadGateway}, ExitNetwork},
		{&api.NetworkError{Err: errors.New("dial")}, ExitNetwork},
		{context.DeadlineExceeded, ExitNetwork},
		{errUnsupported("x"), ExitUnsupported},
		{fmt.Errorf("wrapped: %w", &api.Error{Status: 404}), ExitNotFound},
	}
	for _, c := range cases {
		if got := ExitCode(c.err); got != c.want {
			t.Errorf("ExitCode(%v) = %d, want %d", c.err, got, c.want)
		}
	}
	msg := Explain(&api.Error{Status: 403, Code: "account-not-set-up", SetupURL: "https://x/setup"})
	if !strings.Contains(msg, "https://x/setup") {
		t.Errorf("explain: %s", msg)
	}
}

func TestEnvTokenForCI(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	tok, _ := e.srv.IssueToken()
	t.Setenv("ALOHA_CONFIG_DIR", t.TempDir()) // no config at all
	t.Setenv("ALOHA_SERVER", e.srv.URL)
	t.Setenv("ALOHA_TOKEN", tok)
	out, stderr, code := e.run("", "account", "whoami", "--json")
	if code != 0 || !strings.Contains(out, `"username": "maya"`) {
		t.Fatalf("exit %d out %s err %s", code, out, stderr)
	}
}
