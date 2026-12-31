// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/alohasocial/cli/internal/api/mocktest"
)

func TestActivitiesListAndActOnEntries(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	out, stderr, code := e.run("", "activities")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	for _, want := range []string{"@1", "@2", "Aiko Tanaka", "Tomás Herrera"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	// @1 is the liked post (104), @2 the new follower (Tomas, id 3)
	e.srv.Stub("GET", "/api/v1/accounts/3", 200, mocktest.Tomas)
	e.srv.Stub("POST", "/api/v1/accounts/3/follow", 200, map[string]any{"id": "3", "following": true})
	out, stderr, code = e.run("", "follow", "@2")
	if code != 0 || !strings.Contains(out, "Following @tomas@social.example") {
		t.Fatalf("follow @2: exit %d out %q err %s", code, out, stderr)
	}
	if _, _, code := e.run("", "like", "@1"); code != 0 || !e.srv.Favourited["104"] {
		t.Errorf("like @1: exit %d, favourited %v", code, e.srv.Favourited)
	}
}

func TestActivitiesTypesAreTranslated(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	if _, stderr, code := e.run("", "activities", "--types", "likes,Follows", "-t", "mention", "-n", "1"); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	c := e.srv.Last("GET", "/api/v1/notifications")
	got := strings.Join(c.Query["types[]"], ",")
	if got != "favourite,follow,mention" {
		t.Errorf("types[] = %q", got)
	}
	// a filtered small page asks for a full page and trims locally
	if c.Query.Get("limit") != "40" {
		t.Errorf("limit = %q", c.Query.Get("limit"))
	}
}

func TestActivitiesJSONIsTrimmedToLimit(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	out, _, code := e.run("", "activities", "--json", "-n", "1")
	if code != 0 {
		t.Fatal(code)
	}
	var items []map[string]any
	if err := json.Unmarshal([]byte(out), &items); err != nil || len(items) != 1 || items[0]["id"] != "n2" {
		t.Fatalf("items %v err %v", items, err)
	}
}

func TestActivitiesUnreadAndMarkRead(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/markers", 200, map[string]any{"notifications": map[string]any{"last_read_id": "n1"}})
	e.srv.Stub("POST", "/api/v1/markers", 200, map[string]any{})
	_, stderr, code := e.run("", "activities", "--unread", "--mark-read")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if got := e.srv.Last("GET", "/api/v1/notifications").Query.Get("since_id"); got != "n1" {
		t.Errorf("since_id = %q", got)
	}
	m := e.srv.Last("POST", "/api/v1/markers")
	if m == nil {
		t.Fatal("no marker was set")
	}
	n, _ := m.JSON["notifications"].(map[string]any)
	if n["last_read_id"] != "n2" {
		t.Errorf("marker body %v", m.JSON)
	}
	if !strings.Contains(stderr, "Marked as read.") {
		t.Errorf("stderr %q", stderr)
	}

	// nothing newer: no marker is moved backwards, and the message says so
	e.srv.Stub("GET", "/api/v1/notifications", 200, []any{})
	before := e.srv.CallsTo("POST", "/api/v1/markers")
	_, stderr, code = e.run("", "activities", "--unread", "--mark-read")
	if code != 0 || !strings.Contains(stderr, "Nothing new since you last looked.") {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if e.srv.CallsTo("POST", "/api/v1/markers") != before {
		t.Error("marked an empty page as read")
	}
}

func TestActivitiesUnreadFailsWithoutMarker(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/markers", 500, map[string]any{"error": "boom"})
	_, stderr, code := e.run("", "activities", "--unread")
	if code == 0 || !strings.Contains(stderr, "where you stopped reading") {
		t.Fatalf("exit %d: %s", code, stderr)
	}
}

func TestRequestsListAcceptReject(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/follow_requests", 200, []any{mocktest.Tomas})
	out, stderr, code := e.run("", "requests")
	if code != 0 || !strings.Contains(out, "@tomas@social.example") || !strings.Contains(stderr, "aloha requests accept @1") {
		t.Fatalf("exit %d out %q err %q", code, out, stderr)
	}
	e.srv.Stub("GET", "/api/v1/accounts/3", 200, mocktest.Tomas)
	e.srv.Stub("POST", "/api/v1/follow_requests/3/authorize", 200, map[string]any{"id": "3", "followed_by": true})
	out, stderr, code = e.run("", "requests", "accept", "@1")
	if code != 0 || out != "@tomas@social.example can now follow you.\n" {
		t.Fatalf("accept: exit %d out %q err %s", code, out, stderr)
	}
	// no pending request: not found, named
	e.srv.Stub("POST", "/api/v1/follow_requests/3/reject", 404, map[string]any{"error": "Record not found"})
	_, stderr, code = e.run("", "requests", "reject", "3")
	if code != ExitNotFound || !strings.Contains(stderr, "@tomas@social.example has no pending follow request") {
		t.Fatalf("reject: exit %d %s", code, stderr)
	}
	e.srv.Stub("POST", "/api/v1/follow_requests/3/reject", 200, map[string]any{"id": "3"})
	if out, _, code := e.run("", "requests", "deny", "3"); code != 0 || !strings.Contains(out, "Rejected the request from @tomas@social.example") {
		t.Fatalf("deny: exit %d %q", code, out)
	}
	if _, _, code := e.run("", "requests", "ignore", "3"); code != ExitUsage {
		t.Errorf("unknown action: exit %d", code)
	}
	if _, _, code := e.run("", "requests", "accept"); code != ExitUsage {
		t.Errorf("accept without an account: exit %d", code)
	}
}

func TestRequestsEmpty(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/follow_requests", 200, []any{})
	out, stderr, code := e.run("", "requests")
	if code != 0 || out != "" || !strings.Contains(stderr, "No one is waiting") {
		t.Fatalf("exit %d out %q err %q", code, out, stderr)
	}
}

func conversations() []any {
	dm := mocktest.Status("201", mocktest.Aiko, `<p><span class="h-card"><a href="https://cloud.example/@maya" class="u-url mention">@<span>maya</span></a></span> Lunch tomorrow?</p>`, "2026-12-16T11:00:00Z")
	dm["visibility"] = "direct"
	mine := mocktest.Status("202", mocktest.Maya, `<p>@tomas See you there.</p>`, "2026-12-15T11:00:00Z")
	mine["visibility"] = "direct"
	return []any{
		map[string]any{"id": "c1", "unread": true, "accounts": []any{mocktest.Aiko}, "last_status": dm},
		map[string]any{"id": "c2", "unread": false, "accounts": []any{mocktest.Tomas}, "last_status": mine},
	}
}

func TestMessagesList(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/conversations", 200, conversations())
	out, stderr, code := e.run("", "messages")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	for _, want := range []string{"Aiko Tanaka", "Lunch tomorrow?", "new", "You: See you there."} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "@maya Lunch") {
		t.Errorf("leading mentions not dropped:\n%s", out)
	}
	out, _, _ = e.run("", "messages", "list", "--unread", "--json")
	var items []map[string]any
	if err := json.Unmarshal([]byte(out), &items); err != nil || len(items) != 1 || items[0]["id"] != "c1" {
		t.Fatalf("--unread: %v %v", items, err)
	}
}

func TestMessagesShowMarksRead(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	convs := conversations()
	e.srv.Stub("GET", "/api/v1/conversations", 200, convs)
	e.srv.Stub("GET", "/api/v1/statuses/201", 200, convs[0].(map[string]any)["last_status"])
	e.srv.Stub("GET", "/api/v1/statuses/201/context", 200, map[string]any{"ancestors": []any{}, "descendants": []any{}})
	e.srv.Stub("POST", "/api/v1/conversations/c1/read", 200, map[string]any{"id": "c1", "unread": false})
	if _, _, code := e.run("", "messages"); code != 0 {
		t.Fatal(code)
	}
	out, stderr, code := e.run("", "messages", "show", "@1")
	if code != 0 || !strings.Contains(out, "Lunch tomorrow?") {
		t.Fatalf("exit %d out %q err %s", code, out, stderr)
	}
	if e.srv.CallsTo("POST", "/api/v1/conversations/c1/read") != 1 {
		t.Error("conversation not marked as read")
	}
	// by conversation id; c2 is read already, so nothing is marked
	e.srv.Stub("GET", "/api/v1/statuses/202", 200, convs[1].(map[string]any)["last_status"])
	e.srv.Stub("GET", "/api/v1/statuses/202/context", 200, map[string]any{"ancestors": []any{}, "descendants": []any{}})
	if _, stderr, code := e.run("", "messages", "show", "c2"); code != 0 {
		t.Fatalf("show c2: exit %d %s", code, stderr)
	}
	if e.srv.CallsTo("POST", "/api/v1/conversations/c2/read") != 0 {
		t.Error("marked a read conversation again")
	}
	if _, stderr, code := e.run("", "messages", "show", "c9"); code != ExitNotFound || !strings.Contains(stderr, "no conversation c9") {
		t.Errorf("unknown conversation: exit %d %s", code, stderr)
	}
}

func TestMessagesSend(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/accounts/lookup", 200, mocktest.Aiko)
	out, stderr, code := e.run("", "messages", "send", "@aiko", "Lunch", "tomorrow?")
	if code != 0 || !strings.Contains(out, "Posted") {
		t.Fatalf("exit %d out %q err %s", code, out, stderr)
	}
	p := e.srv.Posts[len(e.srv.Posts)-1]
	if p["status"] != "@aiko Lunch tomorrow?" || p["visibility"] != "direct" {
		t.Errorf("sent %v", p)
	}
	if got := e.srv.Last("GET", "/api/v1/accounts/lookup").Query.Get("acct"); got != "aiko" {
		t.Errorf("lookup acct=%q", got)
	}
	// from stdin
	if _, stderr, code := e.run("Shall we hike?\n", "messages", "send", "@aiko", "-"); code != 0 {
		t.Fatalf("stdin: exit %d %s", code, stderr)
	}
	if p := e.srv.Posts[len(e.srv.Posts)-1]; p["status"] != "@aiko Shall we hike?" {
		t.Errorf("stdin sent %v", p)
	}
	n := len(e.srv.Posts)
	if _, _, code := e.run("", "messages", "send", "hello"); code != ExitUsage {
		t.Errorf("no recipient: exit %d", code)
	}
	if _, _, code := e.run("", "messages", "send", "@aiko"); code != ExitUsage {
		t.Errorf("no text and no terminal: exit %d", code)
	}
	if len(e.srv.Posts) != n {
		t.Error("a refused message was sent")
	}
}

// TestWatchActivitiesPolls follows Activities on a server without a live
// stream and prints only what arrived after watching started, as NDJSON.
func TestWatchActivitiesPolls(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	first := mocktest.Notifications()
	e.srv.Stub("GET", "/api/v1/notifications", 200, first)

	app, out, errb := newTestApp("")
	root := NewRoot(app)
	root.SetArgs([]string{"watch", "activities", "--json", "--poll", "--interval", "20ms"})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- root.ExecuteContext(ctx) }()

	waitFor := func(n int) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for e.srv.CallsTo("GET", "/api/v1/notifications") < n {
			if time.Now().After(deadline) {
				t.Fatalf("only %d polls", e.srv.CallsTo("GET", "/api/v1/notifications"))
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	waitFor(1)
	fresh := map[string]any{"id": "n3", "type": "mention", "created_at": "2026-12-16T10:00:00Z", "account": mocktest.Aiko,
		"status": mocktest.Status("106", mocktest.Aiko, "<p>@maya hello</p>", "2026-12-16T10:00:00Z")}
	e.srv.Stub("GET", "/api/v1/notifications", 200, append([]map[string]any{fresh}, first...))
	waitFor(e.srv.CallsTo("GET", "/api/v1/notifications") + 2)
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("watch: %v (%s)", err, errb.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("want one event, got %d:\n%s", len(lines), out.String())
	}
	var ev struct {
		Event   string         `json:"event"`
		Payload map[string]any `json:"payload"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &ev); err != nil || ev.Event != "notification" || ev.Payload["id"] != "n3" {
		t.Fatalf("event %s (%v)", lines[0], err)
	}
}

// TestWatchShorts follows the Shorts: the narrowed timeline is polled, and a
// post that is no short is not reported even if the server sends it.
func TestWatchShorts(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	const path = "/api/v1/timelines/public"
	e.srv.Stub("GET", path, 200, []any{videoPost("5", 1080, 1920, 20)})
	app, out, errb := newTestApp("")
	root := NewRoot(app)
	root.SetArgs([]string{"watch", "shorts", "--scope", "local", "--json", "--interval", "20ms"})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- root.ExecuteContext(ctx) }()
	calls := func(n int) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); e.srv.CallsTo("GET", path) < n; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("only %d polls", e.srv.CallsTo("GET", path))
			}
		}
	}
	calls(1)
	e.srv.Stub("GET", path, 200, []any{videoPost("7", 1920, 1080, 20), videoPost("6", 1080, 1920, 20), videoPost("5", 1080, 1920, 20)})
	calls(e.srv.CallsTo("GET", path) + 2)
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("watch: %v (%s)", err, errb.String())
	}
	if n := strings.Count(out.String(), "\n"); n != 1 || !strings.Contains(out.String(), "video 6") {
		t.Errorf("want only the new short, got\n%s", out.String())
	}
	if q := e.srv.Last("GET", path).Query; q.Get("only_short") != "true" || q.Get("local") != "true" {
		t.Errorf("asked with %v", q)
	}
	if !strings.Contains(errb.String(), "no live updates for this feed") {
		t.Errorf("stderr %q", errb.String())
	}
}

func TestWatchSourceErrors(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	if _, stderr, code := e.run("", "watch", "everything"); code != ExitUsage || !strings.Contains(stderr, "unknown feed") {
		t.Errorf("unknown feed: exit %d %s", code, stderr)
	}
	if _, _, code := e.run("", "watch", "tag"); code != ExitUsage {
		t.Errorf("tag without a name: exit %d", code)
	}
	e.srv.Stub("GET", "/api/v1/lists", 200, []any{})
	if _, _, code := e.run("", "watch", "list", "Nope"); code != ExitNotFound {
		t.Errorf("unknown list: exit %d", code)
	}
}
