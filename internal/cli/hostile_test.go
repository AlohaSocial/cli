// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/alohasocial/cli/internal/api/mocktest"
	"github.com/alohasocial/cli/internal/store"
)

// evil retitles the window, writes to the clipboard, moves the cursor and
// turns the reading direction around.
const evil = "\x1b]0;owned\x07\x1b]52;c;eA==\x1b\\\x1b[2J\u009b31m\u202e"

// poison adds evil to every text in a JSON value. Dates, ids, links and the
// words the client decides by stay, so that everything is still shown.
func poison(v any, key string) any {
	switch x := v.(type) {
	case map[string]any:
		for k := range x {
			x[k] = poison(x[k], k)
		}
	case []any:
		for i := range x {
			x[i] = poison(x[i], key)
		}
	case string:
		switch {
		case x == "", key == "id", key == "type", key == "visibility", key == "context", key == "filter_action", key == "severity", key == "version",
			strings.HasSuffix(key, "_at"), strings.HasSuffix(key, "_id"), strings.Contains(x, "://"):
			return x
		}
		if _, err := strconv.Atoi(x); err == nil {
			return x
		}
		return x + evil
	}
	return v
}

func hasControls(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		return r < 0x20 && r != '\n' && r != '\t' || r >= 0x7f && r <= 0x9f || r == '\u202e'
	})
}

// TestHostileServerCannotReachTheTerminal runs commands against a server that
// puts escape sequences into every text it sends, errors included.
func TestHostileServerCannotReachTheTerminal(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	target, _ := url.Parse(e.srv.URL)
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.ModifyResponse = func(r *http.Response) error {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			return err
		}
		var v any
		if json.Unmarshal(b, &v) == nil {
			b, _ = json.Marshal(poison(v, ""))
		}
		r.Body = io.NopCloser(strings.NewReader(string(b)))
		r.ContentLength = int64(len(b))
		r.Header.Set("Content-Length", strconv.Itoa(len(b)))
		return nil
	}
	hostile := httptest.NewServer(proxy)
	defer hostile.Close()
	cfg, err := store.LoadConfig(e.dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range cfg.Accounts {
		a.Server = hostile.URL
		a.Info.APIBase = hostile.URL
	}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}

	maya := map[string]any{"id": "1", "acct": "maya", "username": "maya", "display_name": "Maya", "note": "<p>hi</p>", "url": "https://x.example/@maya"}
	post := mocktest.Status("901", mocktest.Maya, "<p>hello</p>", "2026-12-16T10:00:00Z")
	list := map[string]any{"id": "5", "title": "Friends"}
	filter := map[string]any{"id": "6", "title": "Spoilers", "context": []string{"home"}, "filter_action": "warn", "keywords": []any{map[string]any{"id": "1", "keyword": "x"}}}
	col := map[string]any{"id": "8", "title": "Best of", "description": "d", "visibility": "public"}
	for path, body := range map[string]any{
		"/api/v1/lists":                       []any{list},
		"/api/v1/lists/5":                     list,
		"/api/v2/filters":                     []any{filter},
		"/api/v1/followed_tags":               []any{map[string]any{"name": "tag", "url": "https://x.example/t"}},
		"/api/v1/follow_requests":             []any{maya},
		"/api/v1/accounts/verify_credentials": maya,
		"/api/v1/accounts/lookup":             maya,
		"/api/v1/accounts/1":                  maya,
		"/api/v1/accounts/1/statuses":         []any{post},
		"/api/v1/accounts/1/followers":        []any{maya},
		"/api/v1/accounts/1/following":        []any{maya},
		"/api/v1/accounts/relationships":      []any{map[string]any{"id": "1", "following": true}},
		"/api/v1/statuses/901":                post,
		"/api/v1/statuses/901/context":        map[string]any{"ancestors": []any{}, "descendants": []any{post}},
		"/api/v1/conversations":               []any{map[string]any{"id": "3", "accounts": []any{maya}, "last_status": post}},
		"/api/v1/notifications":               []any{map[string]any{"id": "4", "type": "mention", "created_at": "2026-12-16T10:00:00Z", "account": maya, "status": post}},
		"/api/v1/bookmarks":                   []any{post},
		"/api/v2/search":                      map[string]any{"accounts": []any{maya}, "statuses": []any{post}, "hashtags": []any{map[string]any{"name": "tag"}}},
		"/api/v1/accounts/1/collections":      []any{col},
		"/api/v1/scheduled_statuses":          []any{map[string]any{"id": "9", "scheduled_at": "2027-01-01T10:00:00Z", "params": map[string]any{"text": "later"}}},
		"/api/v1/admin/accounts":              []any{map[string]any{"id": "1", "username": "maya", "account": maya}},
		"/api/v1/admin/trends/tags":           []any{map[string]any{"id": "2", "name": "tag"}},
		"/api/v1/admin/domain_blocks":         []any{map[string]any{"id": "2", "domain": "bad.example", "severity": "suspend", "public_comment": "c"}},
	} {
		e.srv.Stub("GET", path, 200, body)
	}
	e.srv.Stub("POST", "/api/v1/lists", 200, list)
	e.srv.Stub("GET", "/api/v1/authorized_apps", 200, []any{map[string]any{"id": "3", "name": "Phone", "scopes": []string{"read"}}})
	e.srv.Stub("GET", "/api/v1/trends/tags", 200, []any{map[string]any{"name": "tag"}})
	e.srv.Stub("DELETE", "/api/v1/lists/5", 200, map[string]any{})
	e.srv.Stub("GET", "/api/v1/lists/5/accounts", 200, []any{maya})
	report := map[string]any{"id": "7", "category": "spam", "comment": "c", "created_at": "2026-12-16T10:00:00Z", "statuses": []any{post}}
	for _, k := range []string{"account", "target_account", "assigned_account"} {
		report[k] = map[string]any{"id": "1", "username": "maya", "account": maya}
	}
	e.srv.Stub("GET", "/api/v1/admin/reports", 200, []any{report})
	e.srv.Stub("GET", "/api/v1/admin/reports/7", 200, report)
	e.srv.Stub("GET", "/api/v1/admin/accounts/1", 200, report["account"])
	e.srv.Stub("POST", "/api/v1/accounts/1/block", 200, map[string]any{"id": "1", "blocking": true})
	e.srv.Stub("POST", "/api/v1/accounts/1/follow", 200, map[string]any{"id": "1", "following": true})
	e.srv.Stub("POST", "/api/v1/statuses/901/favourite", 200, post)
	e.srv.Stub("POST", "/api/v1/statuses/901/reblog", 422, map[string]any{"error": "no"})
	e.srv.Stub("GET", "/api/v1/broken", 500, map[string]any{"error": "it broke"})

	shown := 0
	for _, args := range []string{
		"feed", "feed local", "activities", "requests", "requests accept @maya", "show 901", "thread 901", "profile @maya",
		"followers @maya", "following @maya", "messages", "messages show 3", "saved", "search hello", "discover",
		"lists list", "lists show 5", "lists create Friends", "lists delete 5 --yes", "filters list", "tags followed", "scheduled",
		"follow @maya", "block @maya --yes", "like 901", "boost 901", "account whoami", "statistics",
		"mod account list", "mod account @maya", "mod reports", "mod reports show 7", "mod trends tags", "mod domain-blocks list",
		"collections list", "apps list",
	} {
		stdout, stderr, _ := e.run("", strings.Fields(args)...)
		if hasControls(stdout) || hasControls(stderr) {
			t.Errorf("aloha %s let control characters through:\n%q\n%q", args, stdout, stderr)
		}
		if strings.Contains(stdout+stderr, "owned") {
			shown++
		} else {
			t.Logf("aloha %s shows no poisoned text: %.120q %.120q", args, stdout, stderr)
		}
	}
	if shown < 28 {
		t.Errorf("only %d commands showed any server text; the test has gone blind", shown)
	}
}

// TestRawJSON: `api` and --json give a pipe exactly what the server sent; on a
// terminal the control characters JSON does not escape are written out.
func TestRawJSON(t *testing.T) {
	in := []byte("{\"a\":\"x\u009b31m\x7fÄ\"}")
	if got := (&App{Out: io.Discard}).termJSON(in); string(got) != string(in) {
		t.Errorf("a pipe got %q", got)
	}
	if got := string(escapeControls(in)); got != `{"a":"x\u009b31m\u007fÄ"}` {
		t.Errorf("a terminal got %q", got)
	}
}
