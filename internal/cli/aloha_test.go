// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alohasocial/cli/internal/api/mocktest"
)

// TestAlohaOnlyCommandsOnMastodon checks that every Aloha-only command stops
// with exit 7 on a plain Mastodon server, before it calls the server.
func TestAlohaOnlyCommandsOnMastodon(t *testing.T) {
	e := newEnv(t, mocktest.Options{Mastodon: true})
	for _, args := range [][]string{
		{"collections", "list"},
		{"collections", "create", "Winter"},
		{"statistics"},
		{"memories"},
		{"backup", "status"},
		{"backup", "run"},
		{"backup", "set", "on"},
		{"export", "following"},
		{"settings", "set", "break-reminder", "30"},
		{"feed", "foryou"},
	} {
		before := len(e.srv.Calls)
		_, stderr, code := e.run("", args...)
		if code != ExitUnsupported || !strings.Contains(stderr, "is an Aloha Social feature") {
			t.Errorf("%v: exit %d %s", args, code, stderr)
		}
		for _, c := range e.srv.Calls[before:] {
			if c.Method != "GET" || !strings.HasPrefix(c.Path, "/api/v1/accounts/verify_credentials") {
				t.Errorf("%v reached the server: %s %s", args, c.Method, c.Path)
			}
		}
	}
}

func collectionsFixture() []any {
	return []any{
		map[string]any{"id": "c5", "title": "Winter light", "description": "Frost and snow", "visibility": "followers", "items_count": 3},
		map[string]any{"id": "c6", "title": "Lakes", "visibility": "public", "post_count": 1},
	}
}

func TestCollectionsList(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/collections", 200, collectionsFixture())
	out, _, code := e.run("", "collections", "list")
	if code != 0 {
		t.Fatal(code)
	}
	for _, want := range []string{"Winter light", "id c5 · 3 posts · followers only", "Frost and snow", "Lakes", "id c6 · 1 post"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	e.srv.Stub("GET", "/api/v1/collections", 200, []any{})
	if out, stderr, code := e.run("", "collections", "list"); code != 0 || out != "" || !strings.Contains(stderr, "No collections yet.") {
		t.Errorf("empty: exit %d out %q err %q", code, out, stderr)
	}
}

func TestCollectionsShowAddRemove(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/collections", 200, collectionsFixture())
	e.srv.Stub("GET", "/api/v1/collections/c5/items", 200, []any{
		mocktest.Status("104", mocktest.Maya, "<p>First frost this morning.</p>", "2026-12-15T07:30:00Z"),
	})
	out, stderr, code := e.run("", "collections", "show", "winter", "light")
	if code != 0 || !strings.Contains(out, "First frost this morning.") {
		t.Fatalf("show: exit %d out %q err %s", code, out, stderr)
	}
	if q := e.srv.Last("GET", "/api/v1/collections/c5/items").Query; q.Get("offset") != "0" || q.Get("limit") != "40" {
		t.Errorf("show query %v", q)
	}

	e.srv.Stub("POST", "/api/v1/collections/c5/items", 200, map[string]any{})
	if out, _, code := e.run("", "collections", "add", "c5", "105", "@1"); code != 0 || out != "Added to Winter light.\n" {
		t.Fatalf("add: exit %d %q", code, out)
	}
	if n := e.srv.CallsTo("POST", "/api/v1/collections/c5/items"); n != 2 {
		t.Fatalf("%d posts added", n)
	}
	// @1 is the first post of the collection just shown
	if c := e.srv.Last("POST", "/api/v1/collections/c5/items"); c.JSON["status_id"] != "104" {
		t.Errorf("add body %v", c.JSON)
	}
	e.srv.Stub("DELETE", "/api/v1/collections/c5/items/105", 200, map[string]any{})
	if out, _, code := e.run("", "collections", "remove", "Winter light", "105"); code != 0 || out != "Removed from Winter light.\n" {
		t.Fatalf("remove: exit %d %q", code, out)
	}
	if _, stderr, code := e.run("", "collections", "add", "Summer", "105"); code != ExitNotFound || !strings.Contains(stderr, `no collection "Summer"`) {
		t.Errorf("unknown collection: exit %d %s", code, stderr)
	}
}

func TestCollectionsCreateAndDelete(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("POST", "/api/v1/collections", 200, map[string]any{"id": "c7", "title": "Autumn"})
	out, _, code := e.run("", "collections", "create", "Autumn", "--description", "Leaves", "--followers-only")
	if code != 0 || !strings.Contains(out, "Made the collection Autumn (id c7)") {
		t.Fatalf("create: exit %d %q", code, out)
	}
	c := e.srv.Last("POST", "/api/v1/collections")
	if c.JSON["title"] != "Autumn" || c.JSON["description"] != "Leaves" || c.JSON["visibility"] != "followers" {
		t.Errorf("create body %v", c.JSON)
	}
	e.srv.Stub("GET", "/api/v1/collections", 200, collectionsFixture())
	e.srv.Stub("DELETE", "/api/v1/collections/c6", 200, map[string]any{})
	if _, _, code := e.run("", "collections", "delete", "Lakes"); code != ExitUsage || e.srv.CallsTo("DELETE", "/api/v1/collections/c6") != 0 {
		t.Fatalf("delete without --yes: exit %d", code)
	}
	if out, _, code := e.run("", "collections", "delete", "Lakes", "--yes"); code != 0 || out != "Deleted.\n" {
		t.Fatalf("delete: exit %d %q", code, out)
	}
}

func TestProfileCollectionsOfAnotherAccount(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/accounts/lookup", 200, mocktest.Aiko)
	e.srv.Stub("GET", "/api/v1/accounts/2/collections", 200, collectionsFixture()[1:])
	out, stderr, code := e.run("", "profile", "@aiko", "--collections")
	if code != 0 || !strings.Contains(out, "Lakes") {
		t.Fatalf("exit %d out %q err %s", code, out, stderr)
	}
	if e.srv.CallsTo("GET", "/api/v1/collections") != 0 {
		t.Error("listed your own collections instead of Aiko's")
	}
}

func TestStatistics(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/statistics", 200, map[string]any{
		"posts":      map[string]any{"total": 42, "originals": 30, "replies": 10, "boosts": 2},
		"engagement": map[string]any{"likes": 1200, "boosts": 80, "replies": 55, "quotes": 0},
		"rates":      map[string]any{"per_post": 31.2},
		"periods":    map[string]any{"change": map[string]any{"interactions": -12.0}, "current": map[string]any{"reach": 5400}},
		"best_hour":  map[string]any{"hour": 7, "average": 4.5},
		"media":      map[string]any{"images": 20, "described": 15, "described_share": 75},
		"hashtags":   []any{map[string]any{"name": "hiking"}, "#frost"},
		"best":       []any{map[string]any{"excerpt": "First frost this morning", "likes": 40, "boosts": 3, "replies": 9}},
		"window":     map[string]any{"cached": true},
	})
	out, stderr, code := e.run("", "statistics", "--days", "90", "--fresh")
	if code != 0 {
		t.Fatalf("exit %d %s", code, stderr)
	}
	for _, want := range []string{"the last 90 days", "42", "30 originals · 10 replies · 2 boosts", "31.2 interactions", "12%",
		"Best time to post", "07:00", "75%", "(15 of 20)", "#hiking #frost", "1. First frost this morning"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Quotes") {
		t.Error("shows Quotes when there are none")
	}
	if q := e.srv.Last("GET", "/api/v1/statistics").Query; q.Get("days") != "90" || q.Get("fresh") != "true" {
		t.Errorf("query %v", q)
	}
	if !strings.Contains(stderr, "--fresh counts again") {
		t.Errorf("cached note missing: %q", stderr)
	}
	if _, _, code := e.run("", "statistics", "--days", "7"); code != ExitUsage {
		t.Errorf("--days 7: exit %d", code)
	}
}

func TestStatisticsExport(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/statistics/export", 200, []any{map[string]any{"date": "2026-12-01", "likes": 4}})
	path := filepath.Join(t.TempDir(), "stats.json")
	_, stderr, code := e.run("", "statistics", "--export", "json", "--days", "0", "-o", path)
	if code != 0 || !strings.Contains(stderr, "Wrote "+path) {
		t.Fatalf("exit %d %s", code, stderr)
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), `"likes":4`) {
		t.Fatalf("file %q %v", data, err)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 && os.PathSeparator == '/' {
		t.Errorf("export is %v, want 0600", fi.Mode().Perm())
	}
	if q := e.srv.Last("GET", "/api/v1/statistics/export").Query; q.Get("format") != "json" || q.Get("days") != "0" {
		t.Errorf("query %v", q)
	}
	if _, _, code := e.run("", "statistics", "--export", "xml"); code != ExitUsage {
		t.Errorf("--export xml: exit %d", code)
	}
}

func TestMemories(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/memories/on_this_day", 200, []any{})
	if out, stderr, code := e.run("", "memories"); code != 0 || out != "" || !strings.Contains(stderr, "Nothing from this day") {
		t.Fatalf("empty: exit %d out %q err %q", code, out, stderr)
	}
	e.srv.Stub("GET", "/api/v1/memories/on_this_day", 200, []any{
		mocktest.Status("50", mocktest.Maya, "<p>A year ago: the first snow.</p>", "2025-12-16T08:00:00Z"),
	})
	if out, _, code := e.run("", "memories"); code != 0 || !strings.Contains(out, "A year ago: the first snow.") {
		t.Fatalf("exit %d %q", code, out)
	}
}

func TestBackup(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	state := map[string]any{"enabled": true, "frequency": "weekly", "folder": "Aloha Social backups", "keep": 4,
		"last_backup_at": nil, "last_error": "Not enough free space", "next_backup_at": nil, "running": false}
	e.srv.Stub("GET", "/api/v1/social/backup", 200, state)
	out, stderr, code := e.run("", "backup", "status")
	if code != 0 {
		t.Fatalf("exit %d %s", code, stderr)
	}
	for _, want := range []string{"Automatic backup: on, weekly", "Aloha Social backups", "keeps 4", "Last backup:      never", "Last error: Not enough free space"} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}

	running := map[string]any{"enabled": false, "frequency": "weekly", "folder": "Aloha Social backups", "keep": 4, "running": true}
	e.srv.Stub("POST", "/api/v1/social/backup/run", 200, running)
	out, _, code = e.run("", "backup", "run")
	if code != 0 || !strings.HasPrefix(out, "Backup started.") || !strings.Contains(out, "A backup is running now.") || !strings.Contains(out, "Automatic backup: off") {
		t.Fatalf("run: exit %d\n%s", code, out)
	}

	e.srv.Stub("PATCH", "/api/v1/social/backup", 200, state)
	if _, _, code := e.run("", "backup", "set", "on", "--frequency", "daily"); code != 0 {
		t.Fatal(code)
	}
	if c := e.srv.Last("PATCH", "/api/v1/social/backup"); c.JSON["enabled"] != true || c.JSON["frequency"] != "daily" {
		t.Errorf("set on body %v", c.JSON)
	}
	if _, _, code := e.run("", "backup", "set", "off"); code != 0 {
		t.Fatal(code)
	}
	if c := e.srv.Last("PATCH", "/api/v1/social/backup"); c.JSON["enabled"] != false || len(c.JSON) != 1 {
		t.Errorf("set off body %v", c.JSON)
	}
	if _, _, code := e.run("", "backup", "set", "sometimes"); code != ExitUsage {
		t.Errorf("set sometimes: exit %d", code)
	}
}

func TestExport(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/migration/export/domain_blocks", 200, "spam.example\n")
	out, stderr, code := e.run("", "export", "domain-blocks")
	if code != 0 || !strings.Contains(out, "spam.example") {
		t.Fatalf("exit %d out %q err %s", code, out, stderr)
	}
	path := filepath.Join(t.TempDir(), "following.csv")
	e.srv.Stub("GET", "/api/v1/migration/export/following", 200, "Account address\naiko@cloud.example\n")
	if _, _, code := e.run("", "export", "following", "-o", path); code != 0 {
		t.Fatal(code)
	}
	if data, err := os.ReadFile(path); err != nil || !strings.Contains(string(data), "aiko@cloud.example") {
		t.Errorf("file %q %v", data, err)
	}
	if _, stderr, code := e.run("", "export", "everything"); code != ExitUsage || !strings.Contains(stderr, "following, followers") {
		t.Errorf("unknown kind: exit %d %s", code, stderr)
	}
}

func TestApps(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/authorized_apps", 200, []any{
		map[string]any{"id": "a2", "name": "Old app", "scopes": []any{"read"}, "last_used_at": nil},
		map[string]any{"id": "a1", "name": "Aloha Social CLI", "scopes": []any{"read", "write"}, "last_used_at": "2026-12-16T11:00:00Z"},
	})
	out, stderr, code := e.run("", "apps", "list")
	if code != 0 {
		t.Fatalf("exit %d %s", code, stderr)
	}
	cli, old := strings.Index(out, "Aloha Social CLI"), strings.Index(out, "Old app")
	if cli < 0 || old < 0 || cli > old {
		t.Errorf("most recently used first:\n%s", out)
	}
	for _, want := range []string{"id a2 · never used", "read write"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}

	if _, _, code := e.run("", "apps", "revoke", "a2"); code != ExitUsage || e.srv.CallsTo("DELETE", "/api/v1/authorized_apps/a2") != 0 {
		t.Fatalf("revoke without --yes: exit %d", code)
	}
	e.srv.Stub("DELETE", "/api/v1/authorized_apps/a2", 403, map[string]any{"error": "forbidden"})
	if _, stderr, code := e.run("", "apps", "revoke", "a2", "--yes"); code != ExitRefused || !strings.Contains(stderr, "web settings") {
		t.Errorf("revoke another app: exit %d %s", code, stderr)
	}
	e.srv.Stub("DELETE", "/api/v1/authorized_apps/a1", 200, map[string]any{})
	if out, _, code := e.run("", "apps", "revoke", "a1", "--yes"); code != 0 || out != "Signed out.\n" {
		t.Errorf("revoke: exit %d %q", code, out)
	}
}
