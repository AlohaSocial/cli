// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/alohasocial/cli/internal/api/mocktest"
	"github.com/alohasocial/cli/internal/directory"
	"github.com/alohasocial/cli/internal/directory/directorytest"
)

var listed = map[string]any{
	"domain": "social.example.org", "name": "Example Social",
	"description": "A friendly server for people in Hamburg.\x1b[2J",
	"languages":   []string{"de", "en"},
	"region":      map[string]any{"hosting": "DE", "operator_seat": "NL"},
	"operator":    map[string]any{"name": "Example e.V.", "website": "https://example.org/"},
	"moderation":  map[string]any{"moderators": 4, "response_hours": 24},
	"terms_url":   "https://social.example.org/terms", "rules": []string{"Be kind.", "No spam."}, "min_age": 16,
	"signup":  map[string]any{"mode": "approval", "email_required": true, "state": "open", "capacity": "plenty"},
	"atproto": map[string]any{"enabled": true},
	"state":   "listed",
}

// atTerminal runs a command as somebody typing at a terminal.
func (e *env) atTerminal(stdin string, args ...string) (string, string, int) {
	e.t.Setenv("ALOHA_FORCE_TTY", "1")
	app, out, errb := newTestApp(stdin)
	app.inTTY = true
	root := NewRoot(app)
	root.SetArgs(append([]string{}, args...)) // nil would mean the test binary's own
	err := root.ExecuteContext(context.Background())
	if err != nil {
		errb.WriteString(Explain(err))
	}
	return out.String(), errb.String(), ExitCode(err)
}

// withDirectory lists entries in the directory, all of them reached at the mock server.
func (e *env) withDirectory(entries ...any) *directorytest.Directory {
	d := directorytest.New(e.t, entries...)
	oldDir, oldAddr := newDirectory, serverAddress
	newDirectory = func(*App) *directory.Client { return d.Client() }
	serverAddress = func(string) string { return e.srv.URL }
	e.t.Cleanup(func() { newDirectory, serverAddress = oldDir, oldAddr })
	return d
}

func opened(t *testing.T) *[]string {
	t.Helper()
	t.Setenv("SSH_CONNECTION", "")
	var urls []string
	old := openURL
	openURL = func(u string) error { urls = append(urls, u); return nil }
	t.Cleanup(func() { openURL = old })
	return &urls
}

func TestWelcomeOffersThreeWays(t *testing.T) {
	e := newBareEnv(t, mocktest.Options{})
	_, stderr, code := e.atTerminal("q\n")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	golden(t, "welcome.golden", stderr)
	// `aloha login` without a server starts there as well
	if _, stderr, _ := e.atTerminal("q\n", "login"); !strings.Contains(stderr, "Run your own server") {
		t.Errorf("login: %s", stderr)
	}
}

func TestWelcomeSignsIn(t *testing.T) {
	e := newBareEnv(t, mocktest.Options{})
	out, stderr, code := e.atTerminal("nonsense\n1\n\n1\n" + e.srv.URL + "\n")
	if code != 0 || !strings.Contains(out, "Signed in as "+e.accountName()) {
		t.Fatalf("exit %d: %s\n%s", code, out, stderr)
	}
	// from now on `aloha` is the help again
	if out, _, _ := e.atTerminal(""); !strings.Contains(out, "Usage:") {
		t.Errorf("signed in, `aloha` printed %q", out)
	}
}

func TestWelcomeFindsAServer(t *testing.T) {
	e := newBareEnv(t, mocktest.Options{Signup: "/apps/social/signup"})
	e.withDirectory(listed)
	urls := opened(t)
	out, stderr, code := e.atTerminal("2\n1\ny\n\n")
	if code != 0 || !strings.Contains(out, "Signed in as "+e.accountName()) {
		t.Fatalf("exit %d: %s\n%s", code, out, stderr)
	}
	if len(*urls) != 1 || (*urls)[0] != e.srv.URL+"/apps/social/signup" {
		t.Errorf("opened %v", *urls)
	}
	for _, want := range []string{"Germany", "German, English", "run by Example e.V.", "Plenty of places", "hello@example.org", "1. Be kind."} {
		if !strings.Contains(stderr, want) {
			t.Errorf("lacks %q:\n%s", want, stderr)
		}
	}
	if strings.Contains(stderr, "\x1b[2J") {
		t.Error("an escape sequence from the list reached the terminal")
	}
}

func TestWelcomeServerClosedMeanwhile(t *testing.T) {
	e := newBareEnv(t, mocktest.Options{})
	e.withDirectory(listed)
	if _, stderr, code := e.atTerminal("2\n1\n\n\nq\n"); code != 0 || !strings.Contains(stderr, "is not taking new people right now") {
		t.Errorf("exit %d: %s", code, stderr)
	}
}

func TestWelcomeEmptyOrUnreachableDirectory(t *testing.T) {
	e := newBareEnv(t, mocktest.Options{})
	d := e.withDirectory()
	if _, stderr, code := e.atTerminal("2\nq\n"); code != 0 || !strings.Contains(stderr, "lists no server with free accounts right now") {
		t.Errorf("exit %d: %s", code, stderr)
	}
	d.Set("servers.json", []byte("{}"))
	d.Set("keys.json", []byte("{}"))
	e2 := newBareEnv(t, mocktest.Options{})
	if _, stderr, code := e2.atTerminal("2\nq\n"); code != 0 || !strings.Contains(stderr, "could not be read") {
		t.Errorf("exit %d: %s", code, stderr)
	}
}

func TestWelcomeRunYourOwn(t *testing.T) {
	e := newBareEnv(t, mocktest.Options{})
	urls := opened(t)
	_, stderr, code := e.atTerminal("3\n")
	if code != 0 || len(*urls) != 1 || (*urls)[0] != hostingGuide || !strings.Contains(stderr, hostingGuide) {
		t.Errorf("exit %d, opened %v: %s", code, *urls, stderr)
	}
}

func TestNoWelcomeForScripts(t *testing.T) {
	e := newBareEnv(t, mocktest.Options{})
	if out, stderr, code := e.run(""); code != 0 || !strings.Contains(out, "Usage:") || strings.Contains(stderr, "Choose") {
		t.Errorf("exit %d: %s %s", code, out, stderr)
	}
	if _, _, code := e.run("", "login"); code != ExitUsage {
		t.Errorf("login without a server: exit %d", code)
	}
	if _, _, code := e.run("", "nosuchcommand"); code == 0 {
		t.Error("an unknown command passed for success")
	}
}

func TestServers(t *testing.T) {
	e := newBareEnv(t, mocktest.Options{Signup: "/signup"})
	full := map[string]any{"domain": "full.example.org", "signup": map[string]any{"state": "open", "capacity": "full"}}
	noBluesky := map[string]any{
		"domain": "reef.example.net", "name": "The Reef", "languages": []string{"fr"},
		"signup": map[string]any{"mode": "open", "state": "open", "capacity": "few"},
	}
	e.withDirectory(listed, full, noBluesky)
	out, stderr, code := e.run("", "servers")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	golden(t, "servers.golden", out)
	out, stderr, code = e.run("", "servers", "Social.Example.org")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	golden(t, "servers_one.golden", out)
	if out, _, code := e.run("", "servers", "--json"); code != 0 || !strings.Contains(out, `"operator_seat": "NL"`) || strings.Contains(out, "full.example.org") {
		t.Errorf("exit %d: %s", code, out)
	}
	if _, _, code := e.run("", "servers", "nowhere.example"); code != ExitNotFound {
		t.Errorf("unknown server: exit %d", code)
	}
}

func TestSignupPageOfAnotherHostIsRefused(t *testing.T) {
	l := &liveServer{host: "social.example.org"}
	l.Registrations.Enabled = true
	for u, ok := range map[string]bool{
		"https://social.example.org/signup": true,
		"https://evil.example/signup":       false,
		"http://social.example.org/signup":  false,
		"javascript:alert(1)":               false,
		"":                                  false,
	} {
		l.Registrations.URL = u
		if got := l.signupURL() != ""; got != ok {
			t.Errorf("%q: %v", u, got)
		}
	}
}
