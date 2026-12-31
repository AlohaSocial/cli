// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alohasocial/cli/internal/api/mocktest"
	"github.com/alohasocial/cli/internal/directory"
	"github.com/alohasocial/cli/internal/directory/directorytest"
)

// withDirectory puts a fake Aloha Directory with the lists of package
// directory's testdata in place of the real one.
func withDirectory(t *testing.T) *directorytest.Server {
	t.Helper()
	t.Setenv("LC_ALL", "en_US.UTF-8")
	s := directorytest.New(t)
	read := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join("..", "directory", "testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	s.SetFile("keys.json", read("keys.json"))
	s.SetFile("servers.json", read("servers.json"))
	var facts struct {
		Now time.Time `json:"now"`
		KID string    `json:"root_kid"`
		Key string    `json:"root_public_key"`
	}
	if err := json.Unmarshal(read("facts.json"), &facts); err != nil {
		t.Fatal(err)
	}
	useDirectory(t, func(stateDir string) *directory.Client {
		c := directory.NewWithRoot(stateDir, facts.KID, facts.Key)
		c.HTTP, c.Now = s.HTTP(), func() time.Time { return facts.Now }
		return c
	})
	return s
}

func useDirectory(t *testing.T, f func(stateDir string) *directory.Client) {
	old := newDirectory
	newDirectory = f
	t.Cleanup(func() { newDirectory = old })
}

func signupAnswer(enabled bool, url string) map[string]any {
	return map[string]any{"registrations": map[string]any{"enabled": enabled, "approval_required": true, "url": url}}
}

func TestServersGolden(t *testing.T) {
	e := newBareEnv(t, mocktest.Options{})
	withDirectory(t)
	out, stderr, code := e.run("", "servers")
	if code != 0 || !strings.Contains(stderr, "aloha servers join SERVER") {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	golden(t, "servers.txt", out)
	out, _, _ = e.run("", "servers", "--plain")
	golden(t, "servers_plain.txt", out)
	out, _, _ = e.run("", "servers", "show", "Hallo.example.org")
	golden(t, "servers_show.txt", out)
}

func TestServersOnATerminal(t *testing.T) {
	e := newBareEnv(t, mocktest.Options{})
	withDirectory(t)
	t.Setenv("ALOHA_FORCE_TTY", "1")
	// names and languages are cut to fit; below that, a few lines per server
	out, _, _ := e.run("", "servers")
	if !strings.Contains(out, "SERVER") || !strings.Contains(out, "German, Eng…") {
		t.Errorf("80 columns:\n%s", out)
	}
	for _, l := range strings.Split(out, "\n") {
		if n := len([]rune(l)); n > 80 {
			t.Errorf("%d columns: %s", n, l)
		}
	}
	t.Setenv("COLUMNS", "60")
	out, _, _ = e.run("", "servers")
	if strings.Contains(out, "SERVER") || !strings.Contains(out, "● Suggested") || !strings.Contains(out, "Works with Bluesky") || !strings.Contains(out, "No Bluesky") {
		t.Errorf("60 columns:\n%s", out)
	}
}

func TestServersFilters(t *testing.T) {
	e := newBareEnv(t, mocktest.Options{})
	withDirectory(t)
	list := func(args ...string) string {
		t.Helper()
		out, stderr, code := e.run("", append([]string{"servers", "--json"}, args...)...)
		var rows []map[string]any
		if err := json.Unmarshal([]byte(out), &rows); err != nil || code != 0 || rows == nil {
			t.Fatalf("%v: exit %d %v\n%s%s", args, code, err, out, stderr)
		}
		var got []string
		for _, r := range rows {
			s := strings.SplitN(r["domain"].(string), ".", 2)[0]
			if b, ok := r["bluesky"].(bool); !ok {
				t.Errorf("%s: bluesky is %v", s, r["bluesky"])
			} else if b {
				s += "+bsky"
			}
			if r["suggested"].(bool) {
				s += "+suggested"
			}
			got = append(got, s)
		}
		return strings.Join(got, " ")
	}
	for args, want := range map[string]string{
		"":                 "hallo+bsky+suggested atelier+bsky reef full",
		"--bluesky":        "hallo+bsky+suggested atelier+bsky",
		"--language fr":    "atelier+bsky+suggested",
		"--language de-AT": "hallo+bsky+suggested",
		"--language ja":    "",
		"-n 1":             "hallo+bsky+suggested",
		"-n 1 --all":       "hallo+bsky+suggested atelier+bsky reef full",
	} {
		if got := list(strings.Fields(args)...); got != want {
			t.Errorf("%q: %s, want %s", args, got, want)
		}
	}
	for _, args := range []string{"--language e", "--language=", "-n 0"} {
		if _, _, code := e.run("", strings.Fields("servers "+args)...); code != ExitUsage {
			t.Errorf("%s: exit %d", args, code)
		}
	}
	// the language of the system comes first
	t.Setenv("LC_ALL", "fr_FR.UTF-8")
	if got := list(); !strings.HasPrefix(got, "atelier+bsky+suggested") {
		t.Error(got)
	}
	t.Setenv("LC_ALL", "C")
	if got := list("list"); !strings.HasPrefix(got, "hallo") {
		t.Error(got)
	}
	if out, stderr, code := e.run("", "servers", "--language", "ja"); code != 0 || out != "" || !strings.Contains(stderr, "No listed server matches") {
		t.Errorf("%d %q %q", code, out, stderr)
	}
	if _, stderr, _ := e.run("", "servers", "-n", "2"); !strings.Contains(stderr, "2 of 4 servers shown") {
		t.Errorf("%q", stderr)
	}
}

func TestServersEmptyAndFailing(t *testing.T) {
	e := newBareEnv(t, mocktest.Options{})
	s := directorytest.New(t)
	root := directorytest.NewKey("root")
	useDirectory(t, func(stateDir string) *directory.Client { return s.Client(stateDir, root) })

	// nothing there: one sentence, the website and the way on
	out, stderr, code := e.run("", "servers")
	if code != ExitNetwork || out != "" || !strings.Contains(stderr, "could not be loaded") || !strings.Contains(stderr, directory.Website) || !strings.Contains(stderr, "aloha login SERVER") {
		t.Errorf("%d %q %q", code, out, stderr)
	}
	s.Publish(root, 1, time.Now())
	out, stderr, code = e.run("", "servers")
	if code != 0 || out != "" || !strings.Contains(stderr, "No servers are listed yet.") || !strings.Contains(stderr, directory.Website) || strings.Contains(stderr, "warning") {
		t.Errorf("%d %q %q", code, out, stderr)
	}
	if out, _, code := e.run("", "servers", "--json"); code != 0 || out != "[]\n" {
		t.Errorf("%d %q", code, out)
	}
	if _, stderr, code := e.run("", "servers", "show", "x.example"); code != ExitNotFound || !strings.Contains(stderr, "x.example is not listed") {
		t.Errorf("%d %q", code, stderr)
	}
}

func TestServersOldList(t *testing.T) {
	e := newBareEnv(t, mocktest.Options{})
	s := directorytest.New(t)
	root := directorytest.NewKey("root")
	now := time.Now()
	useDirectory(t, func(stateDir string) *directory.Client {
		c := s.Client(stateDir, root)
		c.Now = func() time.Time { return now }
		return c
	})
	s.Publish(root, 1, now, map[string]any{"domain": "a.example"})
	e.run("", "servers")
	now = now.AddDate(0, 0, 40)
	if out, stderr, code := e.run("", "servers"); code != 0 || !strings.Contains(out, "a.example") || !strings.Contains(stderr, "may be out of date") {
		t.Errorf("%d %q %q", code, out, stderr)
	}
	s.SetFile("keys.json", nil)
	now = now.AddDate(0, 0, 1)
	if out, stderr, code := e.run("", "servers"); code != 0 || !strings.Contains(out, "a.example") || !strings.Contains(stderr, "could not be renewed") {
		t.Errorf("%d %q %q", code, out, stderr)
	}
}

func TestServersJoin(t *testing.T) {
	e := newBareEnv(t, mocktest.Options{})
	s := withDirectory(t)
	var opened []string
	old := openURL
	openURL = func(u string) error { opened = append(opened, u); return nil }
	t.Cleanup(func() { openURL = old })
	const page = "https://hallo.example.org/apps/social/signup"

	s.SetInstance("hallo.example.org", signupAnswer(true, page))
	_, stderr, code := e.run("", "servers", "join", "hallo.example.org")
	if code != 0 || strings.Join(opened, " ") != page || !strings.Contains(stderr, "aloha login hallo.example.org") || !strings.Contains(stderr, "approved") {
		t.Errorf("%d %v %q", code, opened, stderr)
	}
	// without a browser the address is the result
	openURL = func(string) error { return errors.New("no browser") }
	if out, _, code := e.run("", "servers", "join", "https://hallo.example.org/"); code != 0 || out != page+"\n" {
		t.Errorf("%d %q", code, out)
	}
	openURL = func(u string) error { t.Errorf("opened %s", u); return nil }
	if out, _, code := e.run("", "servers", "join", "hallo.example.org", "--json"); code != 0 || !strings.Contains(out, `"url": "`+page+`"`) {
		t.Errorf("%d %q", code, out)
	}

	for name, tc := range map[string]struct {
		host   string
		answer any
		code   int
		want   string
	}{
		"closed by now":     {"hallo.example.org", signupAnswer(false, page), ExitRefused, "no longer takes new accounts"},
		"page elsewhere":    {"hallo.example.org", signupAnswer(true, "https://evil.example/"), ExitNetwork, "nothing was opened"},
		"page without TLS":  {"hallo.example.org", signupAnswer(true, "http://hallo.example.org/"), ExitNetwork, "nothing was opened"},
		"says nothing":      {"hallo.example.org", map[string]any{}, ExitNetwork, "could not be asked"},
		"full in the list":  {"full.example.org", signupAnswer(true, "https://full.example.org/"), ExitRefused, "is full"},
		"not listed at all": {"other.example", signupAnswer(true, "https://other.example/"), ExitNotFound, "is not listed"},
	} {
		s.SetInstance(tc.host, tc.answer)
		if out, stderr, code := e.run("", "servers", "join", tc.host); code != tc.code || out != "" || !strings.Contains(stderr, tc.want) {
			t.Errorf("%s: %d %q %q", name, code, out, stderr)
		}
	}
}

// Nobody but these commands asks the directory.
func TestDirectoryIsAskedOnlyByServers(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	useDirectory(t, func(string) *directory.Client { t.Error("asked"); return directory.New(t.TempDir()) })
	for _, args := range []string{"feed", "account list", "version", "servers --help", "login"} {
		e.run("", strings.Fields(args)...)
	}
}

func TestLoginPointsToServers(t *testing.T) {
	e := newBareEnv(t, mocktest.Options{})
	if _, stderr, code := e.run("", "login"); code != ExitUsage || !strings.Contains(stderr, "`aloha servers`") {
		t.Errorf("%d %q", code, stderr)
	}
	app, _, errb := newTestApp("\n")
	app.inTTY = true
	root := NewRoot(app)
	root.SetArgs([]string{"login"})
	if err := root.Execute(); ExitCode(err) != ExitUsage || !strings.Contains(errb.String(), "`aloha servers`") {
		t.Errorf("%v %q", err, errb.String())
	}
}

// Escape sequences in the list, and in what a listed server answers, do not
// reach the terminal.
func TestHostileListCannotReachTheTerminal(t *testing.T) {
	e := newBareEnv(t, mocktest.Options{})
	s := directorytest.New(t)
	root := directorytest.NewKey("root")
	useDirectory(t, func(stateDir string) *directory.Client { return s.Client(stateDir, root) })
	x := "x" + evil
	entry := map[string]any{"domain": "a.example", "name": x, "description": x, "long_description": x + "\n" + x, "languages": []string{x, "de" + evil, "de"},
		"region": map[string]any{"hosting": "DE" + evil}, "operator": map[string]any{"name": x, "website": "https://a.example/" + evil},
		"terms_url": "https://a.example/?q=" + "\u009b31m\u202e", "privacy_url": "https://a.example/#" + "\u009b31m\u202e", "rules": []string{x},
		"signup": map[string]any{"mode": "open" + evil, "state": "open", "capacity": "some" + evil}, "state": x}
	s.Publish(root, 1, time.Now(), entry, map[string]any{"domain": "b.example" + evil, "name": "b"})
	s.SetInstance("a.example", signupAnswer(true, "https://a.example/?"+"\u009b31m\u202e"))
	t.Setenv("ALOHA_FORCE_TTY", "1")
	for _, args := range []string{"servers", "servers --plain", "servers --json", "servers show a.example", "servers show a.example --json",
		"servers join a.example", "servers join a.example --json", "servers show b.example" + evil} {
		out, stderr, _ := e.run("", strings.Split(args, " ")...)
		if hasControls(out) || hasControls(stderr) {
			t.Errorf("aloha %s:\n%q\n%q", args, out, stderr)
		}
		if out+stderr == "" {
			t.Errorf("aloha %s printed nothing", args)
		}
	}
}
