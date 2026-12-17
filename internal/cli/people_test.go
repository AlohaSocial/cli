// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/alohasocial/cli/internal/api/mocktest"
)

func TestFollowByHandle(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/accounts/lookup", 200, mocktest.Aiko)
	e.srv.Stub("POST", "/api/v1/accounts/2/follow", 200, map[string]any{"id": "2", "following": true})
	out, stderr, code := e.run("", "follow", "@aiko")
	if code != 0 || out != "Following @aiko\n" {
		t.Fatalf("exit %d out %q err %s", code, out, stderr)
	}
	if c := e.srv.Last("POST", "/api/v1/accounts/2/follow"); c.JSON != nil {
		t.Errorf("plain follow sent a body: %v", c.JSON)
	}
	// a locked account answers with a request, and --boosts=false is passed on
	e.srv.Stub("POST", "/api/v1/accounts/2/follow", 200, map[string]any{"id": "2", "following": false, "requested": true})
	out, _, code = e.run("", "follow", "@aiko", "--boosts=false")
	if code != 0 || out != "Follow request sent to @aiko\n" {
		t.Fatalf("locked: exit %d out %q", code, out)
	}
	if c := e.srv.Last("POST", "/api/v1/accounts/2/follow"); c.JSON["reblogs"] != false {
		t.Errorf("body %v", c.JSON)
	}
}

func TestFollowUnknownAccount(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/accounts/lookup", 404, map[string]any{"error": "Record not found"})
	e.srv.Stub("GET", "/api/v2/search", 200, map[string]any{"accounts": []any{}, "statuses": []any{}, "hashtags": []any{}})
	_, stderr, code := e.run("", "follow", "@nobody@nowhere.example")
	if code != ExitNotFound || !strings.Contains(stderr, "no account @nobody@nowhere.example") {
		t.Fatalf("exit %d %s", code, stderr)
	}
	if c := e.srv.Last("GET", "/api/v2/search"); c.Query.Get("resolve") != "true" {
		t.Errorf("search did not resolve remote accounts: %v", c.Query)
	}
}

func TestUnfollowRefused(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/accounts/2", 200, mocktest.Aiko)
	e.srv.Stub("POST", "/api/v1/accounts/2/unfollow", 403, map[string]any{"error": "This action is not allowed"})
	_, stderr, code := e.run("", "unfollow", "2")
	if code != ExitRefused || !strings.Contains(stderr, "2:") {
		t.Fatalf("exit %d %s", code, stderr)
	}
}

func TestBlockNeedsConfirmation(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/accounts/3", 200, mocktest.Tomas)
	e.srv.Stub("POST", "/api/v1/accounts/3/block", 200, map[string]any{"id": "3", "blocking": true})
	_, stderr, code := e.run("", "block", "3")
	if code != ExitUsage || !strings.Contains(stderr, "--yes") {
		t.Fatalf("exit %d %s", code, stderr)
	}
	if e.srv.CallsTo("POST", "/api/v1/accounts/3/block") != 0 {
		t.Fatal("blocked without confirmation")
	}
	out, _, code := e.run("", "block", "3", "--yes")
	if code != 0 || out != "Blocked @tomas@social.example\n" {
		t.Fatalf("exit %d out %q", code, out)
	}
	e.srv.Stub("POST", "/api/v1/accounts/3/unblock", 200, map[string]any{"id": "3"})
	if out, _, code := e.run("", "unblock", "3"); code != 0 || out != "Unblocked @tomas@social.example\n" {
		t.Errorf("unblock: exit %d out %q", code, out)
	}
}

func TestMuteWithDuration(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/accounts/*", 200, mocktest.Tomas)
	e.srv.Stub("POST", "/api/v1/accounts/3/mute", 200, map[string]any{"id": "3", "muting": true})
	out, _, code := e.run("", "mute", "3", "--duration", "6h", "--notifications=false")
	if code != 0 || out != "Muted @tomas@social.example for 6h\n" {
		t.Fatalf("exit %d out %q", code, out)
	}
	c := e.srv.Last("POST", "/api/v1/accounts/3/mute")
	if c.JSON["duration"] != float64(21600) || c.JSON["notifications"] != false {
		t.Errorf("body %v", c.JSON)
	}
	// without a duration the mute lasts until lifted
	if _, _, code := e.run("", "mute", "3"); code != 0 {
		t.Fatal(code)
	}
	if c := e.srv.Last("POST", "/api/v1/accounts/3/mute"); c.JSON["duration"] != float64(0) || c.JSON["notifications"] != true {
		t.Errorf("default body %v", c.JSON)
	}
	n := e.srv.CallsTo("POST", "/api/v1/accounts/3/mute")
	if _, _, code := e.run("", "mute", "3", "--duration", "5s"); code != ExitUsage {
		t.Errorf("too short: exit %d", code)
	}
	if e.srv.CallsTo("POST", "/api/v1/accounts/3/mute") != n {
		t.Error("muted with a refused duration")
	}
	e.srv.Stub("POST", "/api/v1/accounts/3/unmute", 200, map[string]any{"id": "3"})
	if out, _, code := e.run("", "unmute", "3"); code != 0 || out != "Unmuted @tomas@social.example\n" {
		t.Errorf("unmute: exit %d out %q", code, out)
	}
}

func TestRelationJSONForSeveralAccounts(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/accounts/2", 200, mocktest.Aiko)
	e.srv.Stub("GET", "/api/v1/accounts/3", 200, mocktest.Tomas)
	e.srv.Stub("POST", "/api/v1/accounts/2/follow", 200, map[string]any{"id": "2", "following": true})
	e.srv.Stub("POST", "/api/v1/accounts/3/follow", 200, map[string]any{"id": "3", "following": true})
	out, _, code := e.run("", "follow", "2", "3", "--json")
	var rels []map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &rels) != nil || len(rels) != 2 || rels[1]["id"] != "3" {
		t.Fatalf("exit %d out %s", code, out)
	}
	out, _, _ = e.run("", "follow", "2", "--json")
	var one map[string]any
	if json.Unmarshal([]byte(out), &one) != nil || one["id"] != "2" {
		t.Fatalf("one account should give one object: %s", out)
	}
}

func TestFollowersAndFollowing(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/accounts/1/followers", 200, []any{mocktest.Aiko, mocktest.Tomas})
	out, stderr, code := e.run("", "followers")
	if code != 0 || !strings.Contains(out, "@aiko") || !strings.Contains(out, "@tomas@social.example") {
		t.Fatalf("exit %d out %q err %s", code, out, stderr)
	}
	// @2 now names the second follower
	e.srv.Stub("GET", "/api/v1/accounts/3", 200, mocktest.Tomas)
	e.srv.Stub("POST", "/api/v1/accounts/3/follow", 200, map[string]any{"id": "3", "following": true})
	if out, _, code := e.run("", "follow", "@2"); code != 0 || !strings.Contains(out, "@tomas@social.example") {
		t.Errorf("follow @2: exit %d %q", code, out)
	}
	e.srv.Stub("GET", "/api/v1/accounts/lookup", 200, mocktest.Aiko)
	e.srv.Stub("GET", "/api/v1/accounts/2/following", 200, []any{})
	_, stderr, code = e.run("", "following", "@aiko")
	if code != 0 || !strings.Contains(stderr, "Nobody here yet.") {
		t.Errorf("following: exit %d %s", code, stderr)
	}
}

func listsFixture() []any {
	return []any{map[string]any{"id": "7", "title": "Close friends", "replies_policy": "list"}}
}

func TestListsLifecycle(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/lists", 200, listsFixture())
	out, _, code := e.run("", "lists", "list")
	if code != 0 || !strings.Contains(out, "Close friends") || !strings.Contains(out, "id 7") {
		t.Fatalf("list: exit %d %q", code, out)
	}

	e.srv.Stub("POST", "/api/v1/lists", 200, map[string]any{"id": "8", "title": "Hikers"})
	out, _, code = e.run("", "lists", "create", "Hikers", "--exclusive", "--replies", "none")
	if code != 0 || !strings.Contains(out, "Made the list Hikers (id 8)") {
		t.Fatalf("create: exit %d %q", code, out)
	}
	if c := e.srv.Last("POST", "/api/v1/lists"); c.JSON["title"] != "Hikers" || c.JSON["exclusive"] != true || c.JSON["replies_policy"] != "none" {
		t.Errorf("create body %v", c.JSON)
	}

	// lists are found by title, case-insensitively
	e.srv.Stub("PUT", "/api/v1/lists/7", 200, map[string]any{"id": "7", "title": "Besties"})
	if out, _, code := e.run("", "lists", "rename", "close friends", "Besties"); code != 0 || out != "Renamed to Besties.\n" {
		t.Fatalf("rename: exit %d %q", code, out)
	}
	if c := e.srv.Last("PUT", "/api/v1/lists/7"); c.JSON["title"] != "Besties" {
		t.Errorf("rename body %v", c.JSON)
	}

	e.srv.Stub("GET", "/api/v1/accounts/2", 200, mocktest.Aiko)
	e.srv.Stub("GET", "/api/v1/accounts/3", 200, mocktest.Tomas)
	e.srv.Stub("POST", "/api/v1/lists/7/accounts", 200, map[string]any{})
	out, _, code = e.run("", "lists", "add", "7", "2", "3")
	if code != 0 || out != "Added @aiko, @tomas@social.example to Close friends.\n" {
		t.Fatalf("add: exit %d %q", code, out)
	}
	if c := e.srv.Last("POST", "/api/v1/lists/7/accounts"); !reflect.DeepEqual(c.JSON["account_ids"], []any{"2", "3"}) {
		t.Errorf("add body %v", c.JSON)
	}
	e.srv.Stub("DELETE", "/api/v1/lists/7/accounts", 200, map[string]any{})
	if out, _, code := e.run("", "lists", "remove", "Close friends", "3"); code != 0 || out != "Removed @tomas@social.example from Close friends.\n" {
		t.Fatalf("remove: exit %d %q", code, out)
	}
	if c := e.srv.Last("DELETE", "/api/v1/lists/7/accounts"); !reflect.DeepEqual(c.JSON["account_ids"], []any{"3"}) {
		t.Errorf("remove body %v", c.JSON)
	}

	e.srv.Stub("GET", "/api/v1/lists/7/accounts", 200, []any{mocktest.Aiko})
	if out, _, code := e.run("", "lists", "show", "Close", "friends"); code != 0 || !strings.Contains(out, "@aiko") {
		t.Fatalf("show: exit %d %q", code, out)
	}

	e.srv.Stub("DELETE", "/api/v1/lists/7", 200, map[string]any{})
	if _, _, code := e.run("", "lists", "delete", "Close friends"); code != ExitUsage {
		t.Fatalf("delete without --yes: exit %d", code)
	}
	if e.srv.CallsTo("DELETE", "/api/v1/lists/7") != 0 {
		t.Fatal("deleted without confirmation")
	}
	if out, _, code := e.run("", "lists", "delete", "Close friends", "--yes"); code != 0 || out != "Deleted the list Close friends.\n" {
		t.Fatalf("delete: exit %d %q", code, out)
	}
	if _, stderr, code := e.run("", "lists", "show", "Strangers"); code != ExitNotFound || !strings.Contains(stderr, `no list "Strangers"`) {
		t.Errorf("unknown list: exit %d %s", code, stderr)
	}
}

func TestListsEmpty(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/lists", 200, []any{})
	if out, stderr, code := e.run("", "lists", "list"); code != 0 || out != "" || !strings.Contains(stderr, "No lists yet") {
		t.Fatalf("exit %d out %q err %q", code, out, stderr)
	}
}

func filterFixture() map[string]any {
	return map[string]any{"id": "3", "title": "No spoilers", "context": []any{"home", "public"}, "filter_action": "warn",
		"keywords": []any{map[string]any{"id": "k1", "keyword": "spoiler", "whole_word": true}, map[string]any{"id": "k2", "keyword": "finale", "whole_word": false}}}
}

func TestFiltersList(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v2/filters", 200, []any{filterFixture()})
	out, _, code := e.run("", "filters", "list")
	if code != 0 {
		t.Fatal(code)
	}
	for _, want := range []string{"No spoilers", "id 3", "warn", "home,public", `"spoiler", finale`} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestFiltersAdd(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("POST", "/api/v2/filters", 200, map[string]any{"id": "4", "title": "Football"})
	out, stderr, code := e.run("", "filters", "add", "Football", "-k", "score", "--keyword", "match day", "--partial",
		"--action", "hide", "--context", "feed, Activities", "--expires", "7d")
	if code != 0 || out != "Added the filter Football (id 4).\n" {
		t.Fatalf("exit %d out %q err %s", code, out, stderr)
	}
	c := e.srv.Last("POST", "/api/v2/filters")
	want := map[string]any{
		"title": "Football", "context": []any{"home", "notifications"}, "filter_action": "hide", "expires_in": float64(604800),
		"keywords_attributes": []any{map[string]any{"keyword": "score", "whole_word": false}, map[string]any{"keyword": "match day", "whole_word": false}},
	}
	if !reflect.DeepEqual(c.JSON, want) {
		t.Errorf("body\n got %v\nwant %v", c.JSON, want)
	}
	// defaults: every context, warn, whole words, no end
	if _, _, code := e.run("", "filters", "add", "Spoilers", "-k", "spoiler"); code != 0 {
		t.Fatal(code)
	}
	c = e.srv.Last("POST", "/api/v2/filters")
	if len(c.JSON["context"].([]any)) != len(filterContexts) || c.JSON["filter_action"] != "warn" || c.JSON["expires_in"] != nil {
		t.Errorf("default body %v", c.JSON)
	}
	n := e.srv.CallsTo("POST", "/api/v2/filters")
	for _, bad := range [][]string{
		{"filters", "add", "Nothing"},
		{"filters", "add", "X", "-k", "x", "--action", "shout"},
		{"filters", "add", "X", "-k", "x", "--context", "everywhere"},
		{"filters", "add", "X", "-k", "x", "--expires", "soon"},
	} {
		if _, _, code := e.run("", bad...); code != ExitUsage {
			t.Errorf("%v: exit %d", bad, code)
		}
	}
	if e.srv.CallsTo("POST", "/api/v2/filters") != n {
		t.Error("a refused filter was sent")
	}
}

func TestFiltersEditAndDelete(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v2/filters/3", 200, filterFixture())
	e.srv.Stub("PUT", "/api/v2/filters/3", 200, filterFixture())
	out, stderr, code := e.run("", "filters", "edit", "3", "-k", "season", "--remove-keyword", "SPOILER")
	if code != 0 || out != "Updated the filter No spoilers.\n" {
		t.Fatalf("exit %d out %q err %s", code, out, stderr)
	}
	c := e.srv.Last("PUT", "/api/v2/filters/3")
	want := map[string]any{"keywords_attributes": []any{
		map[string]any{"keyword": "season", "whole_word": true},
		map[string]any{"id": "k1", "_destroy": true},
	}}
	if !reflect.DeepEqual(c.JSON, want) {
		t.Errorf("edit only sends what changed\n got %v\nwant %v", c.JSON, want)
	}
	if _, _, code := e.run("", "filters", "edit", "3", "--expires", "never", "--title", "Spoilers"); code != 0 {
		t.Fatal(code)
	}
	if c := e.srv.Last("PUT", "/api/v2/filters/3"); c.JSON["expires_in"] != "" || c.JSON["title"] != "Spoilers" || len(c.JSON) != 2 {
		t.Errorf("body %v", c.JSON)
	}
	if _, stderr, code := e.run("", "filters", "edit", "3", "--remove-keyword", "nope"); code != ExitUsage || !strings.Contains(stderr, `no keyword "nope"`) {
		t.Errorf("unknown keyword: exit %d %s", code, stderr)
	}
	if _, _, code := e.run("", "filters", "edit", "3"); code != ExitUsage {
		t.Errorf("nothing to change: exit %d", code)
	}
	e.srv.Stub("GET", "/api/v2/filters/9", 404, map[string]any{"error": "Record not found"})
	if _, _, code := e.run("", "filters", "edit", "9", "--title", "x"); code != ExitNotFound {
		t.Errorf("unknown filter: exit %d", code)
	}

	e.srv.Stub("DELETE", "/api/v2/filters/3", 200, map[string]any{})
	if _, _, code := e.run("", "filters", "delete", "3"); code != ExitUsage || e.srv.CallsTo("DELETE", "/api/v2/filters/3") != 0 {
		t.Fatalf("delete without --yes: exit %d", code)
	}
	if out, _, code := e.run("", "filters", "delete", "3", "--yes"); code != 0 || out != "Deleted.\n" {
		t.Fatalf("delete: exit %d %q", code, out)
	}
}

func TestProfileShow(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/accounts/1", 200, mocktest.Maya)
	e.srv.Stub("GET", "/api/v1/accounts/relationships", 200, []any{})
	out, stderr, code := e.run("", "profile")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	for _, want := range []string{"Maya Lindqvist", "@maya", "Photographer. Mountains, lakes, first light.", "128"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	out, _, _ = e.run("", "profile", "--json")
	var m map[string]any
	if json.Unmarshal([]byte(out), &m) != nil || m["username"] != "maya" {
		t.Errorf("--json: %s", out)
	}
}

func TestProfilePhotosAndVideos(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/accounts/lookup", 200, mocktest.Aiko)
	e.srv.Stub("GET", "/api/v1/accounts/2/statuses", 200, []any{})
	if _, stderr, code := e.run("", "profile", "@aiko", "--photos"); code != 0 {
		t.Fatalf("exit %d %s", code, stderr)
	}
	q := e.srv.Last("GET", "/api/v1/accounts/2/statuses").Query
	if q.Get("only_media") != "true" || q.Get("media_type") != "image" || q.Get("exclude_replies") != "true" {
		t.Errorf("photos query %v", q)
	}
	if _, _, code := e.run("", "profile", "@aiko", "--videos"); code != 0 {
		t.Fatal(code)
	}
	if q := e.srv.Last("GET", "/api/v1/accounts/2/statuses").Query; q.Get("only_video") != "true" {
		t.Errorf("videos query on Aloha %v", q)
	}
	if _, _, code := e.run("", "profile", "@aiko", "--replies"); code != 0 {
		t.Fatal(code)
	}
	if q := e.srv.Last("GET", "/api/v1/accounts/2/statuses").Query; q.Has("exclude_replies") {
		t.Errorf("--replies still excludes replies: %v", q)
	}
}

func TestProfileOnMastodon(t *testing.T) {
	e := newEnv(t, mocktest.Options{Mastodon: true})
	e.srv.Stub("GET", "/api/v1/accounts/lookup", 200, mocktest.Aiko)
	e.srv.Stub("GET", "/api/v1/accounts/2/statuses", 200, []any{})
	if _, _, code := e.run("", "profile", "@aiko", "--videos"); code != 0 {
		t.Fatal(code)
	}
	if q := e.srv.Last("GET", "/api/v1/accounts/2/statuses").Query; q.Get("media_type") != "video" || q.Has("only_video") {
		t.Errorf("videos query on Mastodon %v", q)
	}
	for _, flag := range []string{"--tagged", "--collections"} {
		if _, stderr, code := e.run("", "profile", "@aiko", flag); code != ExitUnsupported || !strings.Contains(stderr, "Aloha Social feature") {
			t.Errorf("%s: exit %d %s", flag, code, stderr)
		}
	}
	if _, _, code := e.run("", "profile", "edit", "--remove-avatar"); code != ExitUnsupported {
		t.Errorf("--remove-avatar: exit %d", code)
	}
}

func TestProfileEdit(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	avatar := filepath.Join(t.TempDir(), "me.png")
	if err := os.WriteFile(avatar, []byte("\x89PNG\r\n\x1a\nfake"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.srv.Stub("PATCH", "/api/v1/accounts/update_credentials", 200, mocktest.Maya)
	out, stderr, code := e.run("", "profile", "edit", "--name", "Maya L.", "--bio", "Photos from the north",
		"--field", "Website=https://maya.example", "--field", "Pronouns=she/her", "--locked", "--avatar", avatar)
	if code != 0 || !strings.HasPrefix(out, "Profile updated.") || !strings.Contains(out, "Maya Lindqvist") {
		t.Fatalf("exit %d out %q err %s", code, out, stderr)
	}
	c := e.srv.Last("PATCH", "/api/v1/accounts/update_credentials")
	for k, v := range map[string]string{
		"display_name": "Maya L.", "note": "Photos from the north", "locked": "true",
		"fields_attributes[0][name]": "Website", "fields_attributes[0][value]": "https://maya.example",
		"fields_attributes[1][name]": "Pronouns", "fields_attributes[1][value]": "she/her",
	} {
		if got := c.Form.Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	if c.Form.Has("bot") || c.Form.Has("header") {
		t.Errorf("sent fields that were not given: %v", c.Form)
	}
	if !reflect.DeepEqual(c.Files, []string{"me.png"}) {
		t.Errorf("files %v", c.Files)
	}

	if _, _, code := e.run("", "profile", "edit", "--clear-fields"); code != 0 {
		t.Fatal(code)
	}
	if c := e.srv.Last("PATCH", "/api/v1/accounts/update_credentials"); !c.Form.Has("fields_attributes") || c.Form.Get("fields_attributes") != "" {
		t.Errorf("--clear-fields sent %v", c.Form)
	}

	e.srv.Stub("DELETE", "/api/v1/profile/avatar", 200, mocktest.Maya)
	if out, _, code := e.run("", "profile", "edit", "--remove-avatar"); code != 0 || !strings.HasPrefix(out, "Profile updated.") {
		t.Fatalf("--remove-avatar: exit %d %q", code, out)
	}

	n := e.srv.CallsTo("PATCH", "/api/v1/accounts/update_credentials")
	for _, bad := range [][]string{
		{"profile", "edit"},
		{"profile", "edit", "--field", "Website"},
		{"profile", "edit", "--field", "a=1", "--field", "b=2", "--field", "c=3", "--field", "d=4", "--field", "e=5"},
	} {
		if _, _, code := e.run("", bad...); code != ExitUsage {
			t.Errorf("%v: exit %d", bad, code)
		}
	}
	if _, _, code := e.run("", "profile", "edit", "--avatar", filepath.Join(t.TempDir(), "missing.png")); code == 0 {
		t.Error("a missing picture was accepted")
	}
	if e.srv.CallsTo("PATCH", "/api/v1/accounts/update_credentials") != n {
		t.Error("a refused edit was sent")
	}
}

func TestSettingsShow(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/preferences", 200, map[string]any{"posting:default:visibility": "private", "posting:default:language": "de", "reading:expand:media": "default"})
	e.srv.Stub("GET", "/api/v1/social/break_reminder", 200, map[string]any{"minutes": 45})
	out, stderr, code := e.run("", "settings", "show")
	if code != 0 {
		t.Fatalf("exit %d %s", code, stderr)
	}
	for _, want := range []string{"visibility       followers", "language         de", "sensitive        not set", "locked           false", "45 minutes"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	e.srv.Stub("GET", "/api/v1/social/break_reminder", 200, map[string]any{"minutes": 0})
	if out, _, _ := e.run("", "settings", "show"); !strings.Contains(out, "break-reminder   off") {
		t.Errorf("break reminder off:\n%s", out)
	}
}

func TestSettingsShowOnMastodon(t *testing.T) {
	e := newEnv(t, mocktest.Options{Mastodon: true})
	e.srv.Stub("GET", "/api/v1/preferences", 200, map[string]any{})
	out, _, code := e.run("", "settings", "show")
	if code != 0 || strings.Contains(out, "break-reminder") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if e.srv.CallsTo("GET", "/api/v1/social/break_reminder") != 0 {
		t.Error("asked a Mastodon server for the break reminder")
	}
	if _, _, code := e.run("", "settings", "break-reminder", "30"); code != ExitUnsupported {
		t.Errorf("break-reminder on Mastodon: exit %d", code)
	}
}

func TestSettingsSet(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("PATCH", "/api/v1/accounts/update_credentials", 200, mocktest.Maya)
	e.srv.Stub("PUT", "/api/v1/preferences", 200, map[string]any{})
	e.srv.Stub("PATCH", "/api/v1/social/break_reminder", 200, map[string]any{"minutes": 45})
	cases := []struct {
		args       []string
		method     string
		path, k, v string
	}{
		{[]string{"visibility", "followers"}, "PATCH", "/api/v1/accounts/update_credentials", "source[privacy]", "private"},
		{[]string{"sensitive", "yes"}, "PATCH", "/api/v1/accounts/update_credentials", "source[sensitive]", "true"},
		{[]string{"language", "de"}, "PATCH", "/api/v1/accounts/update_credentials", "source[language]", "de"},
		{[]string{"discoverable", "off"}, "PATCH", "/api/v1/accounts/update_credentials", "discoverable", "false"},
		{[]string{"expand-media", "hide_all"}, "PUT", "/api/v1/preferences", "expand_media", "hide_all"},
		{[]string{"break-reminder", "45"}, "PATCH", "/api/v1/social/break_reminder", "minutes", "45"},
		{[]string{"break-reminder", "off"}, "PATCH", "/api/v1/social/break_reminder", "minutes", "0"},
	}
	for _, c := range cases {
		out, stderr, code := e.run("", append([]string{"settings", "set"}, c.args...)...)
		if code != 0 || out != "Set "+c.args[0]+" to "+c.args[1]+".\n" {
			t.Errorf("%v: exit %d out %q err %s", c.args, code, out, stderr)
			continue
		}
		call := e.srv.Last(c.method, c.path)
		got := call.Form.Get(c.k)
		if call.JSON != nil {
			got = fmt.Sprint(call.JSON[c.k])
		}
		if got != c.v {
			t.Errorf("%v: %s = %q, want %q", c.args, c.k, got, c.v)
		}
	}
	// the shortcut command does the same
	if out, _, code := e.run("", "settings", "break-reminder", "90m"); code != 0 || out != "Set break-reminder to 90m.\n" {
		t.Errorf("break-reminder shortcut: exit %d %q", code, out)
	}
	if c := e.srv.Last("PATCH", "/api/v1/social/break_reminder"); c.JSON["minutes"] != float64(90) {
		t.Errorf("shortcut body %v", c.JSON)
	}
	before := len(e.srv.Calls)
	for _, bad := range [][]string{
		{"visibility", "everyone"}, {"locked", "maybe"}, {"expand-media", "sometimes"}, {"break-reminder", "2000"}, {"colour", "blue"},
	} {
		if _, _, code := e.run("", append([]string{"settings", "set"}, bad...)...); code != ExitUsage {
			t.Errorf("%v: exit %d", bad, code)
		}
	}
	for _, c := range e.srv.Calls[before:] {
		if c.Method != "GET" {
			t.Errorf("a refused setting was sent: %s %s", c.Method, c.Path)
		}
	}
}
