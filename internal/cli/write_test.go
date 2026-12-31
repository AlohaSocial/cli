// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/alohasocial/cli/internal/api/mocktest"
	"github.com/alohasocial/cli/internal/store"
)

// rwEditor makes $VISUAL a script that replaces the edited file with text.
func rwEditor(t *testing.T, text string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake editor is a shell script")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "new.txt"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "editor.sh")
	body := "#!/bin/sh\ncat '" + filepath.Join(dir, "new.txt") + "' > \"$1\"\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VISUAL", "sh "+script)
}

// rwLastPost is the JSON body of the last post sent.
func (e *env) rwLastPost() map[string]any {
	e.t.Helper()
	c := e.srv.Last("POST", "/api/v1/statuses")
	if c == nil {
		e.t.Fatal("nothing was posted")
	}
	return c.JSON
}

func TestRWPostOptions(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.rwOK("", "post", "--lang", "de", "--sensitive", "--visibility", "quiet", "Guten", "Morgen")
	p := e.rwLastPost()
	if p["status"] != "Guten Morgen" || p["language"] != "de" || p["sensitive"] != true || p["visibility"] != "unlisted" {
		t.Errorf("body %v", p)
	}
	for in, want := range map[string]string{"public": "public", "unlisted": "unlisted", "followers": "private", "private": "private", "direct": "direct"} {
		e.rwOK("", "post", "-v", in, "x")
		if got := e.rwLastPost()["visibility"]; got != want {
			t.Errorf("--visibility %s sent %v", in, got)
		}
	}
	e.rwOK("", "post", "plain")
	if _, ok := e.rwLastPost()["visibility"]; ok {
		t.Error("no --visibility should leave the server's default")
	}
	e.rwFail(ExitUsage, "post", "-v", "friends", "x")

	e.rwOK("", "post", "--poll", "Tea | Coffee|", "--poll-expires", "6h", "--poll-multiple", "Morning question")
	poll, _ := e.rwLastPost()["poll"].(map[string]any)
	if opts, _ := json.Marshal(poll["options"]); string(opts) != `["Tea","Coffee"]` || poll["expires_in"] != float64(21600) || poll["multiple"] != true {
		t.Errorf("poll %v", poll)
	}
	e.rwFail(ExitUsage, "post", "--poll", "A|B", "--poll-expires", "soon", "x")

	e.rwOK("", "feed", "-n", "2")
	e.rwOK("", "post", "--reply-to", "@2", "--quote", "105", "Agreed")
	p = e.rwLastPost()
	if p["in_reply_to_id"] != "104" || p["quoted_status_id"] != "105" || p["quote_id"] != "105" {
		t.Errorf("reply/quote ids %v", p)
	}
	if msg := e.rwFail(ExitUsage, "post", "", ""); !strings.Contains(msg, "empty") {
		t.Errorf("empty post: %s", msg)
	}

	var st map[string]any
	if err := json.Unmarshal([]byte(e.rwOK("", "post", "--json", "hi")), &st); err != nil || st["id"] != "900" {
		t.Errorf("--json %v %v", st, err)
	}
	// the new post becomes @1
	if got := e.rwListing().IDs; len(got) != 1 || got[0] != "900" {
		t.Errorf("listing %v", got)
	}
}

func TestRWPostRefusedByTheServer(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("POST", "/api/v1/statuses", 422, map[string]any{"error": "Validation failed: Text can't be blank"})
	if msg := e.rwFail(ExitRefused, "post", "x"); !strings.Contains(msg, "Validation failed") {
		t.Errorf("message %s", msg)
	}
}

func TestRWPostWithMedia(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	dir := t.TempDir()
	pic := filepath.Join(dir, "lake.png")
	doc := filepath.Join(dir, "notes.txt")
	_ = os.WriteFile(pic, []byte("\x89PNG\r\n\x1a\nfake"), 0o600)
	_ = os.WriteFile(doc, []byte("plain text"), 0o600)
	e.srv.Stub("POST", "/api/v2/media", 200, map[string]any{"id": "m9", "type": "image", "url": "https://cloud.example/media/m9.png"})
	_, stderr, code := e.run("", "post", "--media", pic, "--alt", "A misty lake", "--media", doc, "Two files")
	if code != 0 {
		t.Fatalf("exit %d %s", code, stderr)
	}
	if n := e.srv.CallsTo("POST", "/api/v2/media"); n != 2 {
		t.Fatalf("%d uploads", n)
	}
	var uploads []mocktest.Call
	for _, c := range e.srv.Calls {
		if c.Method == "POST" && c.Path == "/api/v2/media" {
			uploads = append(uploads, c)
		}
	}
	if len(uploads[0].Files) != 1 || uploads[0].Files[0] != "lake.png" || uploads[0].Form.Get("description") != "A misty lake" {
		t.Errorf("first upload %+v", uploads[0])
	}
	if uploads[1].Files[0] != "notes.txt" || uploads[1].Form.Has("description") {
		t.Errorf("second upload without --alt %+v", uploads[1])
	}
	if ids, _ := json.Marshal(e.rwLastPost()["media_ids"]); string(ids) != `["m9","m9"]` {
		t.Errorf("media_ids %s", ids)
	}
	if !strings.Contains(stderr, "Uploading lake.png") {
		t.Errorf("progress: %s", stderr)
	}

	e.rwFail(ExitUsage, "post", "--media", pic, "--alt", "one", "--alt", "two", "x")
	if msg := e.rwFail(ExitGeneral, "post", "--media", filepath.Join(dir, "missing.jpg"), "x"); !strings.Contains(msg, "missing.jpg") {
		t.Errorf("missing file: %s", msg)
	}
}

func TestRWMediaUploadFallsBackAndWaitsForProcessing(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	pic := filepath.Join(t.TempDir(), "a.jpg")
	_ = os.WriteFile(pic, []byte{0xff, 0xd8, 0xff}, 0o600)
	// No /api/v2/media (404): the v1 route is used. It answers before the
	// file is processed, without a URL, so the CLI asks again.
	e.srv.Stub("POST", "/api/v1/media", 202, map[string]any{"id": "m5", "type": "image", "url": nil})
	e.srv.Stub("GET", "/api/v1/media/m5", 200, map[string]any{"id": "m5", "type": "image", "url": "https://cloud.example/media/m5.jpg"})
	e.rwOK("", "post", "-m", pic, "x")
	if e.srv.CallsTo("POST", "/api/v1/media") != 1 || e.srv.CallsTo("GET", "/api/v1/media/m5") != 1 {
		t.Errorf("calls %v", e.srv.Requests)
	}
	if ids, _ := json.Marshal(e.rwLastPost()["media_ids"]); string(ids) != `["m5"]` {
		t.Errorf("media_ids %s", ids)
	}
}

func TestRWPostSchedule(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("POST", "/api/v1/statuses", 200, map[string]any{"id": "s1", "scheduled_at": "2030-01-01T09:00:00Z", "params": map[string]any{"text": "Later"}})
	start := time.Now()
	out := e.rwOK("", "post", "--schedule", "2h", "Later")
	if !strings.Contains(out, "Scheduled for") || !strings.Contains(out, "id s1") {
		t.Errorf("out %q", out)
	}
	at, err := time.Parse(time.RFC3339, e.rwLastPost()["scheduled_at"].(string))
	if err != nil || at.Before(start.Add(2*time.Hour-time.Minute)) || at.After(start.Add(2*time.Hour+time.Minute)) {
		t.Errorf("scheduled_at %v %v", at, err)
	}
	e.rwOK("", "post", "--schedule", time.Now().Add(48*time.Hour).Format("2006-01-02 15:04"), "Local time")
	e.rwFail(ExitUsage, "post", "--schedule", "1m", "too soon")
	e.rwFail(ExitUsage, "post", "--schedule", "next tuesday", "x")
}

func TestRWReply(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.rwOK("", "reply", "105", "Beautiful!")
	p := e.rwLastPost()
	if p["status"] != "@aiko Beautiful!" || p["in_reply_to_id"] != "105" || p["visibility"] != "public" {
		t.Errorf("reply %v", p)
	}
	// a reply keeps the content warning and mentions the remote author in full
	e.rwOK("", "reply", "102", "Thanks for the warning")
	p = e.rwLastPost()
	if p["status"] != "@tomas@social.example Thanks for the warning" || p["spoiler_text"] != "Phishing example" {
		t.Errorf("reply to CW %v", p)
	}
	// text that starts with a mention is sent as written
	e.rwOK("", "reply", "105", "@tomas@social.example look")
	if s := e.rwLastPost()["status"]; s != "@tomas@social.example look" {
		t.Errorf("own mention %v", s)
	}
	// stdin, a narrower audience, and @N on a boost replies to the boosted post (Maya's own: no mention)
	e.rwOK("", "feed", "-n", "2")
	e.rwOK("Piped reply\n", "reply", "@2", "-", "-v", "direct")
	p = e.rwLastPost()
	if p["status"] != "Piped reply" || p["in_reply_to_id"] != "104" || p["visibility"] != "direct" {
		t.Errorf("piped reply %v", p)
	}
	e.rwFail(ExitNotFound, "reply", "999", "hello?")
}

func TestRWReplyMentionsTheConversation(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	st := mocktest.Status("300", mocktest.Aiko, "<p>@maya @tomas look</p>", "2026-12-16T10:00:00Z")
	st["mentions"] = []any{
		map[string]any{"id": "1", "username": "maya", "acct": "maya"},
		map[string]any{"id": "3", "username": "tomas", "acct": "tomas@social.example"},
	}
	e.srv.Stub("GET", "/api/v1/statuses/300", 200, st)
	e.rwOK("", "reply", "300", "Yes")
	if s := e.rwLastPost()["status"]; s != "@aiko @tomas@social.example Yes" {
		t.Errorf("everyone but me: %v", s)
	}
	e.rwOK("", "reply", "--all=false", "300", "Only you")
	if s := e.rwLastPost()["status"]; s != "@aiko Only you" {
		t.Errorf("--all=false: %v", s)
	}
}

func TestRWEdit(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/statuses/104/source", 200, map[string]any{"id": "104", "text": "First frost", "spoiler_text": ""})
	if out := e.rwOK("", "edit", "104", "--text", "First frost!"); strings.TrimSpace(out) != "Updated." {
		t.Errorf("out %q", out)
	}
	put := e.srv.Last("PUT", "/api/v1/statuses/104")
	if put == nil || put.JSON["status"] != "First frost!" {
		t.Fatalf("PUT %+v", put)
	}
	if v := put.JSON["spoiler_text"]; v != "" {
		t.Errorf("spoiler_text %v without --cw; it should stay as it was", v)
	}
	e.rwOK("", "edit", "104", "--text", "x", "--cw", "")
	if v, ok := e.srv.Last("PUT", "/api/v1/statuses/104").JSON["spoiler_text"]; !ok || v != "" {
		t.Errorf("--cw \"\" should remove the warning: %v %v", v, ok)
	}
	e.srv.Stub("PUT", "/api/v1/statuses/104", 403, map[string]any{"error": "This action is not allowed"})
	e.rwFail(ExitRefused, "edit", "104", "--text", "x")
	e.rwFail(ExitNotFound, "edit", "999", "--text", "x")
}

func TestRWEditInTheEditor(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/statuses/104/source", 200, map[string]any{"id": "104", "text": "First frost"})
	rwEditor(t, "First frost\n")
	if _, stderr, code := e.run("", "edit", "104"); code != 0 || !strings.Contains(stderr, "No change.") {
		t.Errorf("unchanged: exit %d %s", code, stderr)
	}
	if e.srv.CallsTo("PUT", "/api/v1/statuses/104") != 0 {
		t.Error("an unchanged post was sent")
	}
	rwEditor(t, "First frost, edited\n\n"+scissors+"\n# ignored\n")
	e.rwOK("", "edit", "104")
	if s := e.srv.Last("PUT", "/api/v1/statuses/104").JSON["status"]; s != "First frost, edited" {
		t.Errorf("status %q", s)
	}
}

func TestRWDelete(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	if out := e.rwOK("", "delete", "--yes", "104"); strings.TrimSpace(out) != "Deleted." {
		t.Errorf("out %q", out)
	}
	if e.srv.CallsTo("DELETE", "/api/v1/statuses/104") != 1 {
		t.Error("no DELETE")
	}
	e.rwFail(ExitNotFound, "rm", "-y", "999")
	e.srv.Stub("DELETE", "/api/v1/statuses/105", 403, map[string]any{"error": "This action is not allowed"})
	e.rwFail(ExitRefused, "delete", "-y", "105")
}

// TestRWRedraftWithoutATerminalKeepsTheText: with no editor to open, a
// redraft must not lose the deleted post's text.
func TestRWRedraftWithoutATerminalKeepsTheText(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	gone := mocktest.Status("104", mocktest.Maya, "<p>First frost</p>", "2026-12-15T07:30:00Z")
	gone["text"] = "First frost, as written"
	gone["media_attachments"] = []any{map[string]any{"id": "m1", "type": "image", "url": "https://cloud.example/media/m1.jpg"}}
	e.srv.Stub("DELETE", "/api/v1/statuses/104", 200, gone)
	e.rwOK("", "delete", "--redraft", "--yes", "104")
	p := e.rwLastPost()
	if p["status"] != "First frost, as written" {
		t.Errorf("redraft text %v", p["status"])
	}
	if ids, _ := json.Marshal(p["media_ids"]); string(ids) != `["m1"]` {
		t.Errorf("redraft media %s", ids)
	}
	// text on stdin replaces it
	e.rwOK("New words\n", "delete", "--redraft", "--yes", "104")
	if s := e.rwLastPost()["status"]; s != "New words" {
		t.Errorf("piped redraft %v", s)
	}
}

func TestRWPostActions(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.rwOK("", "feed", "-n", "4")
	cases := []struct {
		args []string
		path string
		said string
	}{
		{[]string{"favorite", "@1"}, "/api/v1/statuses/105/favourite", "Favorited"},
		{[]string{"unfavorite", "@1"}, "/api/v1/statuses/105/unfavourite", "Removed from favorites:"},
		{[]string{"favorite", "--undo", "@1"}, "/api/v1/statuses/105/unfavourite", "Removed from favorites:"},
		{[]string{"favourite", "@1"}, "/api/v1/statuses/105/favourite", "Favorited"},
		{[]string{"unfavourite", "@1"}, "/api/v1/statuses/105/unfavourite", "Removed from favorites:"},
		{[]string{"fav", "@1"}, "/api/v1/statuses/105/favourite", "Favorited"},
		{[]string{"unfav", "@1"}, "/api/v1/statuses/105/unfavourite", "Removed from favorites:"},
		{[]string{"like", "@1"}, "/api/v1/statuses/105/favourite", "Favorited"},
		{[]string{"unlike", "@1"}, "/api/v1/statuses/105/unfavourite", "Removed from favorites:"},
		{[]string{"like", "--undo", "@1"}, "/api/v1/statuses/105/unfavourite", "Removed from favorites:"},
		{[]string{"boost", "@4"}, "/api/v1/statuses/101/reblog", "Boosted"},
		{[]string{"unboost", "@4"}, "/api/v1/statuses/101/unreblog", "Boost removed from"},
		{[]string{"save", "@3"}, "/api/v1/statuses/102/bookmark", "Saved"},
		{[]string{"unsave", "@3"}, "/api/v1/statuses/102/unbookmark", "Removed from Saved:"},
		{[]string{"bookmark", "104"}, "/api/v1/statuses/104/bookmark", "Saved"},
		{[]string{"pin", "@2"}, "/api/v1/statuses/104/pin", "Pinned"},
		{[]string{"unpin", "104"}, "/api/v1/statuses/104/unpin", "Unpinned"},
	}
	for _, c := range cases {
		before := e.srv.CallsTo("POST", c.path)
		out := e.rwOK("", c.args...)
		if e.srv.CallsTo("POST", c.path) != before+1 {
			t.Errorf("%v: no POST %s", c.args, c.path)
		}
		if !strings.HasPrefix(out, c.said+" ") {
			t.Errorf("%v said %q, want %q…", c.args, out, c.said)
		}
	}
	if out := e.rwOK("", "like", "@1"); !strings.Contains(out, `@aiko: "Morning mist on the lake`) {
		t.Errorf("names the post: %q", out)
	}

	var one map[string]any
	if err := json.Unmarshal([]byte(e.rwOK("", "like", "--json", "105")), &one); err != nil || one["id"] != "105" {
		t.Errorf("one --json %v %v", one, err)
	}
	var many []map[string]any
	if err := json.Unmarshal([]byte(e.rwOK("", "save", "--json", "105", "101")), &many); err != nil || len(many) != 2 {
		t.Errorf("two --json %v %v", many, err)
	}

	if msg := e.rwFail(ExitNotFound, "like", "105", "999"); !strings.Contains(msg, "999") {
		t.Errorf("error names the post: %s", msg)
	}
	e.srv.Stub("POST", "/api/v1/statuses/105/pin", 422, map[string]any{"error": "Validation failed: Status can only be pinned by its author"})
	e.rwFail(ExitRefused, "pin", "105")
}

func TestRWVote(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("POST", "/api/v1/polls/p1/votes", 200, map[string]any{"id": "p1", "expired": false, "multiple": false, "votes_count": 11, "voted": true,
		"own_votes": []int{1}, "options": []any{map[string]any{"title": "Tea", "votes_count": 7}, map[string]any{"title": "Coffee", "votes_count": 4}}})
	out := e.rwOK("", "vote", "101", "2")
	if !strings.HasPrefix(out, "Voted.") || !strings.Contains(out, "Coffee") {
		t.Errorf("out %q", out)
	}
	if ch, _ := json.Marshal(e.srv.Last("POST", "/api/v1/polls/p1/votes").JSON["choices"]); string(ch) != "[1]" {
		t.Errorf("choices %s (choice 2 is index 1)", ch)
	}
	e.rwFail(ExitUsage, "vote", "101", "3")
	e.rwFail(ExitUsage, "vote", "101", "tea")
	if msg := e.rwFail(ExitNotFound, "vote", "105", "1"); !strings.Contains(msg, "no poll") {
		t.Errorf("no poll: %s", msg)
	}
}

func TestRWScheduled(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/scheduled_statuses", 200, []any{map[string]any{"id": "s1", "scheduled_at": "2026-12-24T08:00:00Z",
		"params": map[string]any{"text": "Merry Christmas!", "visibility": "unlisted"}, "media_attachments": []any{}}})
	out := e.rwOK("", "scheduled", "list", "--plain")
	mustContainInOrder(t, out, "@1", "id s1", "unlisted", "Merry Christmas!")
	if out2 := e.rwOK("", "scheduled", "--plain"); out2 != out {
		t.Errorf("`scheduled` alone differs from `scheduled list`:\n%s", out2)
	}

	e.srv.Stub("PUT", "/api/v1/scheduled_statuses/s1", 200, map[string]any{"id": "s1", "scheduled_at": "2030-12-24T17:00:00Z", "params": map[string]any{}})
	if out := e.rwOK("", "scheduled", "edit", "@1", "--at", "3d"); !strings.HasPrefix(out, "Moved to ") {
		t.Errorf("edit: %q", out)
	}
	if at := e.srv.Last("PUT", "/api/v1/scheduled_statuses/s1").JSON["scheduled_at"]; at == nil {
		t.Error("no scheduled_at sent")
	}
	e.rwFail(ExitUsage, "scheduled", "edit", "@1")
	e.rwFail(ExitUsage, "scheduled", "edit", "@1", "--at", "1m")

	if msg := e.rwFail(ExitUsage, "scheduled", "cancel", "@1"); !strings.Contains(msg, "--yes") {
		t.Errorf("cancel without --yes: %s", msg)
	}
	e.srv.Stub("DELETE", "/api/v1/scheduled_statuses/s1", 200, map[string]any{})
	if out := e.rwOK("", "scheduled", "cancel", "-y", "@1"); strings.TrimSpace(out) != "Cancelled s1." {
		t.Errorf("cancel: %q", out)
	}
	if e.srv.CallsTo("DELETE", "/api/v1/scheduled_statuses/s1") != 1 {
		t.Error("no DELETE")
	}
	// @N of a feed is not a scheduled post
	e.rwOK("", "feed", "-n", "1")
	if msg := e.rwFail(ExitUsage, "scheduled", "cancel", "-y", "@1"); !strings.Contains(msg, "not a scheduled post") {
		t.Errorf("wrong kind: %s", msg)
	}

	e.srv.Stub("GET", "/api/v1/scheduled_statuses", 200, []any{})
	if _, stderr, code := e.run("", "scheduled"); code != 0 || !strings.Contains(stderr, "Nothing scheduled") {
		t.Errorf("empty: %d %s", code, stderr)
	}
}

func TestRWDrafts(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	out := e.rwOK("", "post", "--draft", "--cw", "soup", "-v", "followers", "Recipe later")
	if e.srv.CallsTo("POST", "/api/v1/statuses") != 0 {
		t.Fatal("a draft was posted")
	}
	ds, err := store.Drafts(filepath.Join(e.dir, "state"), e.name)
	if err != nil || len(ds) != 1 {
		t.Fatalf("drafts %v %v", ds, err)
	}
	d := ds[0]
	if !strings.Contains(out, "Draft "+d.ID) || d.Text != "Recipe later" || d.SpoilerText != "soup" || d.Visibility != "private" {
		t.Errorf("out %q draft %+v", out, d)
	}

	list := e.rwOK("", "drafts", "--plain")
	mustContainInOrder(t, list, d.ID, "CW: soup", "Recipe later")
	var js []map[string]any
	if err := json.Unmarshal([]byte(e.rwOK("", "drafts", "list", "--json")), &js); err != nil || len(js) != 1 || js[0]["id"] != d.ID {
		t.Errorf("--json %v %v", js, err)
	}

	e.rwFail(ExitNotFound, "drafts", "post", "nonexistent")
	if out := e.rwOK("", "drafts", "post", "--keep", d.ID); !strings.HasPrefix(out, "Posted: ") {
		t.Errorf("post: %q", out)
	}
	p := e.rwLastPost()
	if p["status"] != "Recipe later" || p["spoiler_text"] != "soup" || p["visibility"] != "private" {
		t.Errorf("posted %v", p)
	}
	if ds, _ := store.Drafts(filepath.Join(e.dir, "state"), e.name); len(ds) != 1 {
		t.Error("--keep deleted the draft")
	}

	e.rwFail(ExitUsage, "drafts", "delete", d.ID)
	if out := e.rwOK("", "drafts", "rm", "-y", d.ID); !strings.Contains(out, "Deleted draft "+d.ID) {
		t.Errorf("delete: %q", out)
	}
	if _, stderr, _ := e.run("", "drafts"); !strings.Contains(stderr, "No drafts") {
		t.Errorf("empty: %s", stderr)
	}
	if out := e.rwOK("", "drafts", "--json"); strings.TrimSpace(out) != "[]" {
		t.Errorf("empty --json %q", out)
	}
}

func TestRWDraftPostedOnceIsGone(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.rwOK("", "post", "--draft", "Hello later")
	ds, _ := store.Drafts(filepath.Join(e.dir, "state"), e.name)
	e.rwOK("", "drafts", "post", ds[0].ID[:4])
	if ds, _ := store.Drafts(filepath.Join(e.dir, "state"), e.name); len(ds) != 0 {
		t.Errorf("draft still there: %v", ds)
	}
	// a draft of another account is not posted from this one
	d := &store.Draft{Account: "aiko@elsewhere", Text: "not mine"}
	if err := store.SaveDraft(filepath.Join(e.dir, "state"), d); err != nil {
		t.Fatal(err)
	}
	if msg := e.rwFail(ExitUsage, "drafts", "post", d.ID); !strings.Contains(msg, "--account aiko@elsewhere") {
		t.Errorf("other account: %s", msg)
	}
	if out := e.rwOK("", "drafts", "list", "--all"); !strings.Contains(out, "aiko@elsewhere") {
		t.Errorf("--all: %q", out)
	}
}

func TestRWDraftEdit(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.rwOK("", "post", "--draft", "Fist draft")
	ds, _ := store.Drafts(filepath.Join(e.dir, "state"), e.name)
	rwEditor(t, "First draft\n")
	if out := e.rwOK("", "drafts", "edit", ds[0].ID); !strings.Contains(out, "saved") {
		t.Errorf("out %q", out)
	}
	d, err := store.LoadDraft(filepath.Join(e.dir, "state"), ds[0].ID)
	if err != nil || d.Text != "First draft" {
		t.Errorf("draft %+v %v", d, err)
	}
}
