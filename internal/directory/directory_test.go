// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package directory_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alohasocial/cli/internal/directory"
	"github.com/alohasocial/cli/internal/directory/directorytest"
)

// now is when the lists in testdata were signed.
var now = time.Date(2026, 11, 14, 2, 2, 4, 0, time.UTC)

func file(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// setup is a fake directory with files from testdata, and a client that trusts
// the key they are signed with.
func setup(t *testing.T, keys, servers string) (*directorytest.Server, *directory.Client) {
	t.Helper()
	s := directorytest.New(t)
	s.SetFile("keys.json", file(t, keys))
	s.SetFile("servers.json", file(t, servers))
	var facts struct {
		KID string `json:"root_kid"`
		Key string `json:"root_public_key"`
	}
	if err := json.Unmarshal(file(t, "facts.json"), &facts); err != nil {
		t.Fatal(err)
	}
	c := directory.NewWithRoot(t.TempDir(), facts.KID, facts.Key)
	c.HTTP, c.Now = s.HTTP(), func() time.Time { return now }
	return s, c
}

func domains(servers []directory.Server) string {
	var d []string
	for _, s := range servers {
		d = append(d, s.Domain)
	}
	return strings.Join(d, " ")
}

func mustList(t *testing.T, c *directory.Client) *directory.List {
	t.Helper()
	l, err := c.Servers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func mustFail(t *testing.T, c *directory.Client) {
	t.Helper()
	if l, err := c.Servers(context.Background()); !errors.Is(err, directory.ErrNoList) || l != nil {
		t.Fatalf("list %v, error %v; want none", l, err)
	}
}

// at sets the client's clock.
func at(c *directory.Client, t time.Time) { c.Now = func() time.Time { return t } }

func TestValidList(t *testing.T) {
	s, c := setup(t, "keys.json", "servers.json")
	l := mustList(t, c)
	if got := domains(l.Servers); got != "atelier.example.com full.example.org hallo.example.org reef.example.net" {
		t.Errorf("servers %s", got)
	}
	if l.Stale != nil || l.Expired || !l.Issued.Equal(now) {
		t.Errorf("%+v", l)
	}
	h := l.Servers[2]
	if h.Name != "Hallo Hamburg" || !h.Bluesky || !h.Joinable || h.Operator.Name != "Example e.V." || h.MinAge != 16 ||
		h.TermsURL != "https://hallo.example.org/terms" || h.Region.Hosting != "DE" || h.Signup.Mode != "approval" {
		t.Errorf("%+v", h)
	}

	// The requests say nothing about who asks.
	reqs := s.Requests()
	if len(reqs) != 2 || reqs[0].URL.String() != "/lists/v1/keys.json" || reqs[1].URL.String() != "/lists/v1/servers.json" {
		t.Fatalf("requests %v", reqs)
	}
	for _, r := range reqs {
		for h, v := range r.Header {
			switch h + ": " + strings.Join(v, ",") {
			case "Accept: application/json", "User-Agent: AlohaCLI", "Accept-Encoding: gzip":
			default:
				t.Errorf("header %s: %v", h, v)
			}
		}
	}

	// Just fetched: no second request. Later: another one, still without cookie or ETag.
	mustList(t, c)
	if r := s.Requests(); len(r) != 0 {
		t.Errorf("fetched again at once: %v", r)
	}
	at(c, now.Add(6*time.Minute))
	if l := mustList(t, c); l.Stale != nil {
		t.Errorf("the same list again is a replay: %v", l.Stale)
	}
	reqs = s.Requests()
	if len(reqs) != 2 || reqs[1].Header.Get("Cookie") != "" || reqs[1].Header.Get("If-None-Match") != "" {
		t.Errorf("second round %v", reqs)
	}
}

func TestLiveFilesVerifyWithThePinnedKey(t *testing.T) {
	s := directorytest.New(t)
	s.SetFile("keys.json", file(t, "live-keys.json"))
	s.SetFile("servers.json", file(t, "live-servers.json"))
	c := directory.New(t.TempDir())
	c.HTTP = s.HTTP()
	at(c, time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC))
	if l := mustList(t, c); l.Servers == nil || len(l.Servers) != 0 {
		t.Errorf("servers %v", l.Servers)
	}
}

func TestWrongRootIsRefused(t *testing.T) {
	_, c := setup(t, "keys.json", "servers.json")
	pinned := directory.New(t.TempDir())
	pinned.HTTP, pinned.Now = c.HTTP, c.Now
	mustFail(t, pinned)
	// the right id with another key
	other := directory.NewWithRoot(t.TempDir(), "test-root", directorytest.NewKey("other").Public())
	other.HTTP, other.Now = c.HTTP, c.Now
	mustFail(t, other)
}

func TestTamperedIsRefused(t *testing.T) {
	s, c := setup(t, "keys.json", "servers-tampered.json")
	mustFail(t, c)
	// step 7: the keys were asked for again, once
	if r := s.Requests(); len(r) != 4 {
		t.Errorf("%d requests", len(r))
	}
	// With a good copy from before, that one stays.
	s.SetFile("servers.json", file(t, "servers.json"))
	mustList(t, c)
	at(c, now.Add(time.Hour))
	s.SetFile("servers.json", file(t, "servers-tampered.json"))
	l := mustList(t, c)
	if l.Stale == nil || len(l.Servers) != 4 {
		t.Errorf("%+v", l)
	}
}

func TestLowerSerialIsRefused(t *testing.T) {
	s, c := setup(t, "keys.json", "servers-older.json")
	first := mustList(t, c)
	s.SetFile("servers.json", file(t, "servers.json"))
	at(c, now.Add(time.Hour))
	if l := mustList(t, c); l.Stale != nil || !l.Issued.After(first.Issued) {
		t.Fatalf("the newer list was not taken: %+v", l)
	}
	s.SetFile("servers.json", file(t, "servers-older.json"))
	at(c, now.Add(2*time.Hour))
	if l := mustList(t, c); l.Stale == nil || !l.Issued.Equal(now) {
		t.Errorf("a replayed list was taken: %+v", l)
	}
}

func TestSameSerialWithOtherContentIsRefused(t *testing.T) {
	root := directorytest.NewKey("root")
	s := directorytest.New(t)
	c := s.Client(t.TempDir(), root)
	at(c, now)
	s.Publish(root, 5, now, map[string]any{"domain": "a.example"})
	mustList(t, c)
	s.Publish(root, 5, now, map[string]any{"domain": "b.example"})
	at(c, now.Add(time.Hour))
	if l := mustList(t, c); l.Stale == nil || domains(l.Servers) != "a.example" {
		t.Errorf("%+v", l)
	}
}

func TestRevokedKeyDropsTheKeptList(t *testing.T) {
	s, c := setup(t, "keys.json", "servers.json")
	mustList(t, c)
	s.SetFile("keys.json", file(t, "keys-revoked.json"))
	at(c, now.Add(time.Hour))
	mustFail(t, c)
	// gone for good, also when the directory cannot be reached
	s.SetFile("keys.json", nil)
	mustFail(t, c)
	// and the old key set does not bring it back
	s.SetFile("keys.json", file(t, "keys.json"))
	mustFail(t, c)
}

// keySet is a keys.json payload with these keys active.
func keySet(serial int, issued time.Time, more map[string]any, keys ...directorytest.Key) map[string]any {
	var list []any
	for _, k := range keys {
		e := map[string]any{"alg": "Ed25519", "kid": k.KID, "public_key": k.Public(), "status": "active"}
		for f, v := range more {
			e[f] = v
		}
		list = append(list, e)
	}
	return directorytest.Payload("keys", serial, issued, map[string]any{"keys": list})
}

// A stolen key signs a list with a huge serial. Once the key is revoked, the
// genuine list counts again although its serial is lower.
func TestForgedSerialDoesNotOutliveItsKey(t *testing.T) {
	root, stolen, good := directorytest.NewKey("root"), directorytest.NewKey("stolen"), directorytest.NewKey("good")
	s := directorytest.New(t)
	c := s.Client(t.TempDir(), root)
	at(c, now)
	entries := func(d string) map[string]any { return map[string]any{"entries": []any{map[string]any{"domain": d}}} }
	s.SetFile("keys.json", directorytest.Sign(keySet(1, now, nil, stolen), root))
	s.SetFile("servers.json", directorytest.Sign(directorytest.Payload("servers", 1<<40, now, entries("evil.example")), stolen))
	if l := mustList(t, c); domains(l.Servers) != "evil.example" {
		t.Fatal(domains(l.Servers))
	}
	s.SetFile("keys.json", directorytest.Sign(keySet(2, now, nil, good), root))
	s.SetFile("servers.json", directorytest.Sign(directorytest.Payload("servers", 7, now, entries("good.example")), good))
	at(c, now.Add(time.Hour))
	if l := mustList(t, c); l.Stale != nil || domains(l.Servers) != "good.example" {
		t.Errorf("%+v", l)
	}
}

func TestNotAfter(t *testing.T) {
	root, key := directorytest.NewKey("root"), directorytest.NewKey("list")
	s := directorytest.New(t)
	c := s.Client(t.TempDir(), root)
	at(c, now)
	s.SetFile("keys.json", directorytest.Sign(keySet(1, now, map[string]any{"not_after": now.Add(time.Hour).Format(time.RFC3339)}, key), root))
	s.SetFile("servers.json", directorytest.Sign(directorytest.Payload("servers", 1, now, map[string]any{"entries": []any{}}), key))
	mustList(t, c)
	at(c, now.Add(2*time.Hour))
	mustFail(t, c)
	s.SetFile("keys.json", directorytest.Sign(keySet(2, now, map[string]any{"not_after": "soon"}, key), root))
	mustFail(t, c)
}

func TestTwoSignaturesDuringARotation(t *testing.T) {
	root, old, next := directorytest.NewKey("root"), directorytest.NewKey("old"), directorytest.NewKey("next")
	s := directorytest.New(t)
	c := s.Client(t.TempDir(), root)
	at(c, now)
	s.SetFile("keys.json", directorytest.Sign(keySet(1, now, nil, next), root))
	s.SetFile("servers.json", directorytest.Sign(directorytest.Payload("servers", 1, now, map[string]any{"entries": []any{}}), old, next))
	mustList(t, c)
}

// The list key changes between the two requests: the keys are read again.
func TestKeysAreReadAgain(t *testing.T) {
	root, old, next := directorytest.NewKey("root"), directorytest.NewKey("old"), directorytest.NewKey("next")
	s := directorytest.New(t)
	c := s.Client(t.TempDir(), root)
	at(c, now)
	s.SetFile("keys.json", directorytest.Sign(keySet(1, now, nil, old), root))
	s.SetFile("servers.json", directorytest.Sign(directorytest.Payload("servers", 1, now, map[string]any{"entries": []any{}}), next))
	s.After("keys.json", func() { s.SetFile("keys.json", directorytest.Sign(keySet(2, now, nil, next), root)) })
	mustList(t, c)
}

func TestAge(t *testing.T) {
	s, c := setup(t, "keys.json", "servers.json")
	mustList(t, c)
	at(c, now.AddDate(0, 0, 31))
	if l := mustList(t, c); !l.Expired || len(l.Servers) != 4 {
		t.Errorf("after 31 days: %+v", l)
	}
	at(c, now.AddDate(0, 0, 89))
	mustList(t, c)
	at(c, now.AddDate(0, 0, 91))
	mustFail(t, c)
	s.SetFile("servers.json", nil)
	mustFail(t, c)
	// from the future: a few minutes are the clock, more is not
	_, c = setup(t, "keys.json", "servers.json")
	at(c, now.Add(-4*time.Minute))
	mustList(t, c)
	_, c = setup(t, "keys.json", "servers.json")
	at(c, now.Add(-6*time.Minute))
	mustFail(t, c)
}

func TestOffline(t *testing.T) {
	s, c := setup(t, "keys.json", "servers.json")
	s.SetFile("keys.json", nil)
	mustFail(t, c)
	s.SetFile("keys.json", file(t, "keys.json"))
	mustList(t, c)
	s.SetFile("keys.json", nil)
	at(c, now.Add(time.Hour))
	if l := mustList(t, c); l.Stale == nil || len(l.Servers) != 4 {
		t.Errorf("%+v", l)
	}
}

func TestWrongEnvelopes(t *testing.T) {
	root, key := directorytest.NewKey("root"), directorytest.NewKey("list")
	servers := func(more map[string]any) []byte {
		p := directorytest.Payload("servers", 1, now, map[string]any{"entries": []any{}})
		for k, v := range more {
			p[k] = v
		}
		return directorytest.Sign(p, key)
	}
	for name, b := range map[string][]byte{
		"not JSON":       []byte("<html>"),
		"null":           []byte("null"),
		"empty":          []byte("{}"),
		"no signature":   directorytest.Sign(directorytest.Payload("servers", 1, now, nil)),
		"nine of them":   directorytest.Sign(directorytest.Payload("servers", 1, now, nil), slices.Repeat([]directorytest.Key{key}, 9)...),
		"another list":   servers(map[string]any{"list": "search"}),
		"version 2":      servers(map[string]any{"version": 2}),
		"no serial":      servers(map[string]any{"serial": 0}),
		"serial as text": servers(map[string]any{"serial": "9"}),
		"no date":        servers(map[string]any{"issued_at": ""}),
		"root signed it": directorytest.Sign(directorytest.Payload("servers", 1, now, map[string]any{"entries": []any{}}), root),
		"too large":      append(servers(nil), bytes.Repeat([]byte(" "), 8_000_001)...),
	} {
		t.Run(name, func(t *testing.T) {
			s := directorytest.New(t)
			c := s.Client(t.TempDir(), root)
			at(c, now)
			s.SetFile("keys.json", directorytest.Sign(keySet(1, now, nil, key), root))
			s.SetFile("servers.json", b)
			mustFail(t, c)
			s.SetFile("servers.json", append(servers(nil), bytes.Repeat([]byte(" "), 7_000_000)...))
			mustList(t, c)
		})
	}
}

// What is on disk is verified again: editing it gains nothing.
func TestTheCopyOnDiskIsNotTrusted(t *testing.T) {
	s, c := setup(t, "keys.json", "servers.json")
	mustList(t, c)
	path := filepath.Join(c.StateDir, "directory.json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f map[string]any
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	var env map[string]any
	_ = json.Unmarshal([]byte(f["servers"].(string)), &env)
	payload, _ := base64.RawURLEncoding.DecodeString(env["payload"].(string))
	env["payload"] = base64.RawURLEncoding.EncodeToString(bytes.ReplaceAll(payload, []byte("hallo.example.org"), []byte("evil1.example.org")))
	changed, _ := json.Marshal(env)
	f["servers"] = string(changed)
	b, _ = json.Marshal(f)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	s.SetFile("servers.json", nil)
	mustFail(t, c)
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustFail(t, c)
}

func TestListWithoutAStateDirectory(t *testing.T) {
	_, c := setup(t, "keys.json", "servers.json")
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	c.StateDir = filepath.Join(blocked, "state")
	mustList(t, c)
}

func TestChoose(t *testing.T) {
	_, c := setup(t, "keys.json", "servers.json")
	all := mustList(t, c).Servers
	for _, tc := range []struct {
		choice    directory.Choice
		want      string
		suggested bool
	}{
		// hallo is the featured one; full is full and stays at the end
		{directory.Choice{Prefer: "en"}, "hallo.example.org atelier.example.com reef.example.net full.example.org", true},
		{directory.Choice{Prefer: "fr-CA"}, "atelier.example.com hallo.example.org reef.example.net full.example.org", true},
		{directory.Choice{}, "hallo.example.org atelier.example.com reef.example.net full.example.org", true},
		{directory.Choice{Prefer: "en", Bluesky: true}, "hallo.example.org atelier.example.com", true},
		{directory.Choice{Prefer: "en", Language: "FR"}, "atelier.example.com", true},
		{directory.Choice{Language: "ja"}, "", false},
	} {
		got := directory.Choose(all, tc.choice)
		if domains(got) != tc.want {
			t.Errorf("%+v: %s, want %s", tc.choice, domains(got), tc.want)
		}
		for i, s := range got {
			if s.Suggested != (i == 0 && tc.suggested) {
				t.Errorf("%+v: %s suggested %v", tc.choice, s.Domain, s.Suggested)
			}
		}
	}
	for _, s := range all {
		if s.Suggested {
			t.Error("Choose changed its input")
		}
	}
	// nothing that can be joined: nothing is suggested
	if got := directory.Choose(all[1:2], directory.Choice{}); len(got) != 1 || got[0].Suggested {
		t.Errorf("%+v", got)
	}
}

func TestEntries(t *testing.T) {
	root := directorytest.NewKey("root")
	s := directorytest.New(t)
	c := s.Client(t.TempDir(), root)
	at(c, now)
	open := map[string]any{"mode": "open", "state": "open", "capacity": "some"}
	s.Publish(root, 1, now,
		map[string]any{"domain": "heavy.example", "name": "zz", "signup": open, "weight": 2, "balance": 0.6, "atproto": map[string]any{"enabled": true}},
		map[string]any{"domain": "light.example", "name": "aa", "signup": open, "weight": 2, "balance": 0.4, "atproto": map[string]any{"enabled": false}},
		map[string]any{"domain": "plain.example", "name": "mm", "signup": open, "bluesky": true, "suggested": true, "joinable": false},
		map[string]any{"domain": "Upper.Example", "name": "  ", "signup": map[string]any{"state": "open", "capacity": "full"}, "atproto": map[string]any{"enabled": "true"},
			"min_age": "16", "terms_url": "http://upper.example/terms", "privacy_url": "https://user@upper.example/privacy",
			"languages": []string{"de", "\x1b[2J", "deutsch", "pt-BR"}, "region": map[string]any{"hosting": "Germany"}},
		map[string]any{"domain": "long.example", "name": strings.Repeat("x", 500), "description": "a\x1b]0;owned\x07b\u202ec\nd",
			"terms_url": "https://long.example/terms", "privacy_url": "javascript:alert(1)", "rules": []string{"one\ntwo"}, "new_field": []int{1}},
		map[string]any{"domain": "long.example", "name": "again"},
		map[string]any{"domain": "http://bad.example"}, map[string]any{"domain": "bad.example/path"}, map[string]any{"domain": "bad.example:8080"},
		map[string]any{"domain": "user@bad.example"}, map[string]any{"domain": "localhost"}, map[string]any{"domain": "127.0.0.1"},
		map[string]any{"domain": "bäd.example"}, map[string]any{"domain": "-bad.example"}, map[string]any{"domain": "bad..example"},
		map[string]any{"domain": "bad\x1b[2J.example"}, map[string]any{"domain": 7}, map[string]any{"name": "no domain"}, map[string]any{"domain": "bad.example "},
	)
	got := directory.Choose(mustList(t, c).Servers, directory.Choice{})
	if domains(got) != "heavy.example plain.example light.example upper.example long.example" {
		t.Fatalf("%s", domains(got))
	}
	if !got[0].Bluesky || got[1].Bluesky || got[2].Bluesky || got[3].Bluesky {
		t.Error("Bluesky is supported where atproto.enabled is true, and nowhere else")
	}
	if !got[1].Joinable || got[1].Suggested {
		t.Error("the list's own idea of joinable or suggested was used")
	}
	upper := got[3]
	if upper.Name != "upper.example" || upper.TermsURL != "" || upper.PrivacyURL != "" || upper.MinAge != 0 || upper.Region.Hosting != "" ||
		strings.Join(upper.Languages, " ") != "de pt-BR" {
		t.Errorf("%+v", upper)
	}
	long := got[4]
	if len([]rune(long.Name)) != 80 || long.Description != "a]0;ownedbc d" || long.TermsURL != "https://long.example/terms" || long.PrivacyURL != "" || long.Rules[0] != "one two" {
		t.Errorf("%+v", long)
	}
}

func TestRegistration(t *testing.T) {
	s := directorytest.New(t)
	c := s.Client(t.TempDir(), directorytest.NewKey("root"))
	reg := func(enabled bool, url any) map[string]any {
		return map[string]any{"domain": "x", "registrations": map[string]any{"enabled": enabled, "approval_required": true, "url": url}}
	}
	for host, tc := range map[string]struct {
		answer  any
		enabled bool
		url     string
	}{
		"open.example":   {reg(true, "https://open.example/join?a=b"), true, "https://open.example/join?a=b"},
		"closed.example": {reg(false, nil), false, ""},
		"http.example":   {reg(true, "http://http.example/join"), true, ""},
		"other.example":  {reg(true, "https://evil.example/join"), true, ""},
		"port.example":   {reg(true, "https://port.example:8443/join"), true, ""},
		"tricky.example": {reg(true, "https://tricky.example@evil.example/"), true, ""},
		"null.example":   {reg(true, nil), true, ""},
	} {
		s.SetInstance(host, tc.answer)
		r, err := c.Registration(context.Background(), host)
		if err != nil || r.Enabled != tc.enabled || r.URL != tc.url || !r.Approval {
			t.Errorf("%s: %+v %v", host, r, err)
		}
	}
	s.SetInstance("v1.example", map[string]any{"registrations": true})
	s.SetInstance("mute.example", map[string]any{"title": "x"})
	for _, host := range []string{"v1.example", "mute.example", "down.example", "127.0.0.1", "x.example/path"} {
		if r, err := c.Registration(context.Background(), host); err == nil {
			t.Errorf("%s: %+v", host, r)
		}
	}
}

func TestNames(t *testing.T) {
	for tag, want := range map[string]string{"de": "German", "pt-BR": "Portuguese (Brazil)", "zh-Hant": "Chinese (Traditional)", "nds": "Low German", "qqq": "qqq"} {
		if got := directory.LanguageName(tag); got != want {
			t.Errorf("%s: %s", tag, got)
		}
	}
	if directory.CountryName("DE") != "Germany" || directory.CountryName("QQ") != "QQ" {
		t.Error("country names")
	}
}
