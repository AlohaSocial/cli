// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/alohasocial/cli/internal/api/mocktest"
	"github.com/alohasocial/cli/internal/store"
)

// twoAccounts signs in to two mock servers in one config dir; the first is
// the default.
func twoAccounts(t *testing.T) (a, b *env) {
	t.Helper()
	a = newBareEnv(t, mocktest.Options{})
	if _, stderr, code := a.run("", "login", a.srv.URL); code != 0 {
		t.Fatalf("login a: %d %s", code, stderr)
	}
	b = &env{t: t, srv: mocktest.New(t, mocktest.Options{Mastodon: true}), dir: a.dir}
	fakeBrowser(t)
	if _, stderr, code := b.run("", "login", b.srv.URL); code != 0 {
		t.Fatalf("login b: %d %s", code, stderr)
	}
	return a, b
}

func TestAccountListAndUse(t *testing.T) {
	a, b := twoAccounts(t)
	out, stderr, code := a.run("", "account", "list")
	if code != 0 {
		t.Fatalf("exit %d %s", code, stderr)
	}
	if !strings.Contains(out, "● "+a.accountName()) || !strings.Contains(out, "  "+b.accountName()) || strings.Contains(out, "● "+b.accountName()) {
		t.Errorf("list:\n%s", out)
	}
	if plain, _, _ := a.run("", "account", "list", "--plain"); !strings.Contains(plain, "* "+a.accountName()) {
		t.Errorf("--plain list:\n%s", plain)
	}
	if !strings.Contains(out, "Aloha Social") || !strings.Contains(stderr, "Credentials are kept in") {
		t.Errorf("list details:\n%s\n%s", out, stderr)
	}

	out, _, code = a.run("", "account", "list", "--json")
	var rows []struct {
		Name    string `json:"name"`
		Default bool   `json:"default"`
		Server  string `json:"server"`
	}
	if err := json.Unmarshal([]byte(out), &rows); err != nil || code != 0 || len(rows) != 2 {
		t.Fatalf("json %q %v", out, err)
	}
	for _, r := range rows {
		if r.Default != (r.Name == a.accountName()) || r.Server == "" {
			t.Errorf("row %+v", r)
		}
	}

	if out, _, code := a.run("", "account", "use", b.accountName()); code != 0 || !strings.Contains(out, "Now using "+b.accountName()) {
		t.Fatalf("use: %d %q", code, out)
	}
	if a.config().Default != b.accountName() {
		t.Fatal("default not switched")
	}
	before := b.srv.CallsTo("GET", "/api/v1/accounts/verify_credentials")
	if _, stderr, code := a.run("", "account", "whoami"); code != 0 {
		t.Fatalf("whoami %d %s", code, stderr)
	}
	if b.srv.CallsTo("GET", "/api/v1/accounts/verify_credentials") != before+1 {
		t.Error("whoami did not use the new default")
	}
}

func TestAccountSelection(t *testing.T) {
	a, b := twoAccounts(t)
	count := func(e *env) int { return e.srv.CallsTo("GET", "/api/v1/accounts/verify_credentials") }
	na, nb := count(a), count(b)

	// --account by full name
	if _, stderr, code := a.run("", "account", "whoami", "--account", b.accountName()); code != 0 {
		t.Fatalf("--account: %d %s", code, stderr)
	}
	if count(b) != nb+1 || count(a) != na {
		t.Errorf("--account went to the wrong server")
	}
	// ALOHA_ACCOUNT, with a unique prefix
	t.Setenv("ALOHA_ACCOUNT", b.accountName())
	if _, _, code := a.run("", "account", "whoami"); code != 0 || count(b) != nb+2 {
		t.Errorf("ALOHA_ACCOUNT: code %d", code)
	}
	// --account wins over ALOHA_ACCOUNT
	if _, _, code := a.run("", "account", "whoami", "-a", a.accountName()); code != 0 || count(a) != na+1 {
		t.Errorf("-a over env: code %d", code)
	}
	t.Setenv("ALOHA_ACCOUNT", "")

	// both are maya: the bare username is ambiguous
	_, stderr, code := a.run("", "account", "whoami", "--account", "maya")
	if code == 0 || !strings.Contains(stderr, "matches several accounts") {
		t.Errorf("ambiguous: %d %s", code, stderr)
	}
	_, stderr, code = a.run("", "account", "whoami", "--account", "nobody@nowhere")
	if code == 0 || !strings.Contains(stderr, `no account "nobody@nowhere"`) {
		t.Errorf("unknown: %d %s", code, stderr)
	}
	if _, _, code := a.run("", "account", "use", "nobody@nowhere"); code == 0 {
		t.Error("use of an unknown account succeeded")
	}
}

func TestAccountRemoveKeepsServerToken(t *testing.T) {
	a, b := twoAccounts(t)
	out, stderr, code := a.run("", "account", "remove", a.accountName())
	if code != 0 || !strings.Contains(out, "Removed "+a.accountName()) {
		t.Fatalf("remove: %d %q %s", code, out, stderr)
	}
	if len(a.srv.Revoked) != 0 {
		t.Error("remove revoked the token on the server")
	}
	cfg := a.config()
	if _, ok := cfg.Accounts[a.accountName()]; ok || cfg.Default != "" {
		t.Errorf("config after remove: %v default %q", cfg.Names(), cfg.Default)
	}
	if _, err := store.NewSecrets(a.dir).Get(a.accountName()); err == nil {
		t.Error("credentials still stored")
	}
	// the only account left is used without a default
	if _, stderr, code := a.run("", "account", "whoami"); code != 0 {
		t.Errorf("whoami with one account: %d %s", code, stderr)
	}
	_ = b
}

func TestLogoutRevokes(t *testing.T) {
	a, b := twoAccounts(t)
	sec, err := store.NewSecrets(a.dir).Get(a.accountName())
	if err != nil {
		t.Fatal(err)
	}
	out, stderr, code := a.run("", "logout")
	if code != 0 || !strings.Contains(out, "Signed out of "+a.accountName()) {
		t.Fatalf("logout: %d %q %s", code, out, stderr)
	}
	if len(a.srv.Revoked) != 1 || a.srv.Revoked[0] != sec.AccessToken {
		t.Errorf("revoked %v, want %s", a.srv.Revoked, sec.AccessToken)
	}
	if rv := a.srv.Last("POST", "/oauth/revoke"); rv == nil || rv.Form.Get("client_id") != "cid" || rv.Form.Get("client_secret") != "csecret" {
		t.Errorf("revoke request %+v", rv)
	}
	if _, err := store.NewSecrets(a.dir).Get(a.accountName()); err == nil {
		t.Error("credentials still stored")
	}
	// the other account becomes the default
	if cfg := a.config(); len(cfg.Accounts) != 1 || cfg.Default != b.accountName() {
		t.Errorf("after logout: %v default %q", cfg.Names(), cfg.Default)
	}
	if len(b.srv.Revoked) != 0 {
		t.Error("the other account was signed out too")
	}
}

func TestLogoutAll(t *testing.T) {
	a, b := twoAccounts(t)
	if _, stderr, code := a.run("", "logout", "--all"); code != ExitUsage || !strings.Contains(stderr, "--yes") {
		t.Fatalf("--all without --yes: %d %s", code, stderr)
	}
	if _, stderr, code := a.run("", "logout", "--all", "--yes"); code != 0 {
		t.Fatalf("--all --yes: %d %s", code, stderr)
	}
	if len(a.srv.Revoked) != 1 || len(b.srv.Revoked) != 1 {
		t.Errorf("revoked %v / %v", a.srv.Revoked, b.srv.Revoked)
	}
	if cfg := a.config(); len(cfg.Accounts) != 0 || cfg.Default != "" {
		t.Errorf("left %v default %q", cfg.Names(), cfg.Default)
	}
	if _, _, code := a.run("", "logout", "--all", "--yes"); code != ExitAuth {
		t.Errorf("nothing to sign out of: exit %d", code)
	}
	if _, _, code := a.run("", "account", "whoami"); code != ExitAuth {
		t.Errorf("whoami after logout: exit %d", code)
	}
}

func TestLogoutStillForgetsWhenServerFails(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("POST", "/oauth/revoke", 500, map[string]any{"error": "boom"})
	out, stderr, code := e.run("", "logout")
	if code != 0 || !strings.Contains(out, "Signed out of") || !strings.Contains(stderr, "did not confirm the sign-out") {
		t.Fatalf("exit %d %q %s", code, out, stderr)
	}
	if len(e.config().Accounts) != 0 {
		t.Error("account kept after a failed revoke")
	}
}
