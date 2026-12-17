// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/alohasocial/cli/internal/api/mocktest"
	"github.com/alohasocial/cli/internal/auth"
	"github.com/alohasocial/cli/internal/store"
)

// newBareEnv is a mock server and an empty config dir: nobody is signed in.
func newBareEnv(t *testing.T, opts mocktest.Options) *env {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("ALOHA_CONFIG_DIR", dir)
	t.Setenv("ALOHA_KEYRING", "file")
	t.Setenv("ALOHA_TOKEN", "")
	t.Setenv("ALOHA_SERVER", "")
	t.Setenv("ALOHA_ACCOUNT", "")
	t.Setenv("ALOHA_NO_BROWSER", "1")
	t.Setenv("NO_COLOR", "1")
	t.Setenv("COLUMNS", "80")
	old := auth.PollUnit
	auth.PollUnit = time.Millisecond
	t.Cleanup(func() { auth.PollUnit = old })
	return &env{t: t, srv: mocktest.New(t, opts), dir: dir}
}

// fakeBrowser replaces the system browser with one that approves at once:
// it follows the authorize URL, whose redirect lands on the CLI's loopback.
func fakeBrowser(t *testing.T) *[]string {
	t.Helper()
	var opened []string
	old := openURL
	openURL = func(u string) error {
		opened = append(opened, u)
		resp, err := http.Get(u)
		if err != nil {
			return err
		}
		return resp.Body.Close()
	}
	t.Cleanup(func() { openURL = old })
	return &opened
}

func (e *env) config() *store.Config {
	e.t.Helper()
	cfg, err := store.LoadConfig(e.dir)
	if err != nil {
		e.t.Fatal(err)
	}
	return cfg
}

func (e *env) accountName() string { return "maya@" + strings.TrimPrefix(e.srv.URL, "http://") }

func TestLoginDeviceFlow(t *testing.T) {
	e := newBareEnv(t, mocktest.Options{PendingPolls: 2, SlowDown: true})
	out, stderr, code := e.run("", "login", e.srv.URL)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	name := e.accountName()
	if !strings.Contains(out, "Signed in as "+name) {
		t.Errorf("stdout %q", out)
	}
	for _, want := range []string{"ABCD-EFGH", "/oauth/device?user_code=ABCD-EFGH", "Found Aloha Social."} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr)
		}
	}
	// two pending answers (the first a slow_down), then the token
	if n := e.srv.CallsTo("POST", "/oauth/token"); n != 3 {
		t.Errorf("%d token polls, want 3", n)
	}
	reg := e.srv.Last("POST", "/api/v1/apps")
	if reg == nil || reg.Form.Get("client_name") != auth.ClientName || reg.Form.Get("redirect_uris") != auth.OOB || reg.Form.Get("scopes") != defaultScopes {
		t.Errorf("app registration %+v", reg)
	}
	if da := e.srv.Last("POST", "/oauth/device_authorization"); da == nil || da.Form.Get("scope") != defaultScopes {
		t.Errorf("device authorization %+v", da)
	}
	cfg := e.config()
	acct, ok := cfg.Accounts[name]
	if !ok || cfg.Default != name {
		t.Fatalf("config %+v", cfg)
	}
	if acct.ClientID != "cid" || acct.Username != "maya" || acct.Admin || !acct.Info.IsAloha || acct.Scopes == "" {
		t.Errorf("account %+v", acct)
	}
	sec, err := store.NewSecrets(e.dir).Get(name)
	if err != nil || !strings.HasPrefix(sec.AccessToken, "access-") || !strings.HasPrefix(sec.RefreshToken, "refresh-") || sec.ClientSecret != "csecret" {
		t.Fatalf("secret %+v %v", sec, err)
	}
	if sec.ExpiresAt.Before(time.Now().Add(23 * time.Hour)) {
		t.Errorf("expiry %v", sec.ExpiresAt)
	}
	// the stored sign-in works
	if out, stderr, code := e.run("", "account", "whoami"); code != 0 || !strings.Contains(out, "Maya Lindqvist") {
		t.Errorf("whoami exit %d %q %s", code, out, stderr)
	}
}

func TestLoginDeviceDenied(t *testing.T) {
	e := newBareEnv(t, mocktest.Options{Deny: true})
	_, stderr, code := e.run("", "login", e.srv.URL)
	if code != ExitAuth || !strings.Contains(stderr, "denied") {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if len(e.config().Accounts) != 0 {
		t.Error("a denied sign-in stored an account")
	}
}

func TestLoginBrowserPKCE(t *testing.T) {
	e := newBareEnv(t, mocktest.Options{})
	opened := fakeBrowser(t)
	out, stderr, code := e.run("", "login", e.srv.URL, "--browser")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if len(*opened) != 1 {
		t.Fatalf("browser opened %v", *opened)
	}
	u, _ := url.Parse((*opened)[0])
	q := u.Query()
	if u.Path != "/oauth/authorize" || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("state") == "" {
		t.Errorf("authorize URL %s", u)
	}
	if !strings.HasPrefix(q.Get("redirect_uri"), "http://127.0.0.1:") {
		t.Errorf("redirect %q", q.Get("redirect_uri"))
	}
	if e.srv.CallsTo("POST", "/oauth/device_authorization") != 0 {
		t.Error("--browser still asked for a device code")
	}
	tok := e.srv.Last("POST", "/oauth/token")
	if tok == nil || tok.Form.Get("grant_type") != "authorization_code" || tok.Form.Get("code_verifier") == "" {
		t.Errorf("token request %+v", tok)
	}
	if !strings.Contains(out, "Signed in as") {
		t.Errorf("stdout %q", out)
	}
}

func TestLoginAdminUsesBrowserAndAdminScopes(t *testing.T) {
	e := newBareEnv(t, mocktest.Options{})
	fakeBrowser(t)
	if _, stderr, code := e.run("", "login", e.srv.URL, "--admin"); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if e.srv.CallsTo("POST", "/oauth/device_authorization") != 0 {
		t.Error("--admin used the device flow")
	}
	reg := e.srv.Last("POST", "/api/v1/apps")
	if reg == nil || !strings.Contains(reg.Form.Get("scopes"), adminScopes) {
		t.Errorf("registration %+v", reg)
	}
	if acct := e.config().Accounts[e.accountName()]; acct == nil || !acct.Admin {
		t.Errorf("account %+v", acct)
	}
	// and never over plain http, even to a test server
	_, stderr, code := e.run("", "login", e.srv.URL, "--admin", "--insecure")
	if code != ExitUsage || !strings.Contains(stderr, "--insecure") {
		t.Errorf("--admin --insecure: exit %d %s", code, stderr)
	}
}

func TestLoginMastodonFallsBackToBrowser(t *testing.T) {
	e := newBareEnv(t, mocktest.Options{Mastodon: true})
	opened := fakeBrowser(t)
	_, stderr, code := e.run("", "login", e.srv.URL)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if !strings.Contains(stderr, "no sign-in with a code") || len(*opened) != 1 {
		t.Errorf("stderr %s opened %v", stderr, *opened)
	}
	if acct := e.config().Accounts[e.accountName()]; acct == nil || acct.Info.IsAloha {
		t.Errorf("account %+v", acct)
	}
}

func TestLoginBrowserNotOpenedPrintsAddress(t *testing.T) {
	e := newBareEnv(t, mocktest.Options{})
	// a browser that cannot be started: the address is printed instead and
	// the person approves it elsewhere (here: a goroutine following it)
	old := openURL
	openURL = func(u string) error {
		go func() {
			if resp, err := http.Get(u); err == nil {
				resp.Body.Close()
			}
		}()
		return errOpen
	}
	t.Cleanup(func() { openURL = old })
	_, stderr, code := e.run("", "login", e.srv.URL, "--browser")
	if code != 0 || !strings.Contains(stderr, "Open this address") || !strings.Contains(stderr, "/oauth/authorize?") {
		t.Fatalf("exit %d: %s", code, stderr)
	}
}

var errOpen = &ExitError{Code: ExitGeneral, Err: http.ErrNotSupported}

func TestSecondLoginKeepsTheDefault(t *testing.T) {
	a := newBareEnv(t, mocktest.Options{})
	if _, stderr, code := a.run("", "login", a.srv.URL); code != 0 {
		t.Fatalf("first: %d %s", code, stderr)
	}
	// a second server, same config dir
	b := &env{t: t, srv: mocktest.New(t, mocktest.Options{}), dir: a.dir}
	_, stderr, code := b.run("", "login", b.srv.URL)
	if code != 0 {
		t.Fatalf("second: %d %s", code, stderr)
	}
	cfg := a.config()
	if len(cfg.Accounts) != 2 || cfg.Default != a.accountName() {
		t.Fatalf("accounts %v default %s", cfg.Names(), cfg.Default)
	}
	if !strings.Contains(stderr, "default account is still "+a.accountName()) {
		t.Errorf("stderr %s", stderr)
	}
}

func TestLoginNeedsServerWithoutTTY(t *testing.T) {
	e := newBareEnv(t, mocktest.Options{})
	if _, _, code := e.run("", "login"); code != ExitUsage {
		t.Errorf("exit %d", code)
	}
}
