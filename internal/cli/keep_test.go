// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alohasocial/cli/internal/api/mocktest"
	"github.com/alohasocial/cli/internal/store"
)

// runTTY is run with a person at the keyboard: the editor opens, and stdin
// answers questions.
func (e *env) runTTY(stdin string, args ...string) (string, string, int) {
	app, out, errb := newTestApp(stdin)
	app.inTTY = true
	root := NewRoot(app)
	root.SetArgs(args)
	err := root.ExecuteContext(context.Background())
	if err != nil {
		fmt.Fprintln(errb, "aloha: "+Explain(err))
	}
	return out.String(), errb.String(), ExitCode(err)
}

func (e *env) drafts() []*store.Draft {
	e.t.Helper()
	ds, err := store.Drafts(filepath.Join(e.dir, "state"), "")
	if err != nil {
		e.t.Fatal(err)
	}
	return ds
}

func same(t *testing.T, what string, got any, want string) {
	t.Helper()
	if b, _ := json.Marshal(got); string(b) != want {
		t.Errorf("%s: got %s, want %s", what, b, want)
	}
}

// richPost has everything an edit or a redraft can lose.
func richPost() map[string]any {
	st := mocktest.Status("104", mocktest.Maya, "<p>First frost</p>", "2026-12-15T07:30:00Z")
	st["spoiler_text"], st["sensitive"], st["language"] = "Cold", true, "en"
	st["media_attachments"] = []any{map[string]any{"id": "m1", "type": "image", "url": "https://x.example/1.jpg"}, map[string]any{"id": "m2", "type": "image", "url": "https://x.example/2.jpg"}}
	st["poll"] = map[string]any{"id": "p1", "multiple": true, "expired": false, "expires_at": time.Now().Add(2 * time.Hour).UTC().Format(time.RFC3339),
		"options": []any{map[string]any{"title": "Tea", "votes_count": 3}, map[string]any{"title": "Coffee", "votes_count": 1}}}
	return st
}

func TestEditKeepsTheRestOfThePost(t *testing.T) {
	for _, mastodon := range []bool{true, false} {
		e := newEnv(t, mocktest.Options{Mastodon: mastodon})
		e.srv.Stub("GET", "/api/v1/statuses/104", 200, richPost())
		e.srv.Stub("GET", "/api/v1/statuses/104/source", 200, map[string]any{"text": "First frost"})
		e.rwOK("", "edit", "104", "--text", "First frost!")
		put := e.srv.Last("PUT", "/api/v1/statuses/104").JSON
		same(t, "text", put["status"], `"First frost!"`)
		same(t, "warning", put["spoiler_text"], `"Cold"`)
		same(t, "sensitive", put["sensitive"], `true`)
		same(t, "language", put["language"], `"en"`)
		if !mastodon { // Aloha Social keeps what an edit does not name
			same(t, "media", put["media_ids"], `null`)
			same(t, "poll", put["poll"], `null`)
			continue
		}
		same(t, "media", put["media_ids"], `["m1","m2"]`)
		poll, _ := put["poll"].(map[string]any)
		same(t, "choices", poll["options"], `["Tea","Coffee"]`)
		same(t, "several choices", poll["multiple"], `true`)
		if s, _ := poll["expires_in"].(float64); s < 7000 || s > 7200 {
			t.Errorf("the poll should keep its end, got %v seconds", s)
		}
	}
}

func TestEditAsksBeforeOpeningAFinishedPollAgain(t *testing.T) {
	e := newEnv(t, mocktest.Options{Mastodon: true})
	st := richPost()
	st["poll"].(map[string]any)["expired"] = true
	e.srv.Stub("GET", "/api/v1/statuses/104", 200, st)
	e.srv.Stub("GET", "/api/v1/statuses/104/source", 200, map[string]any{"text": "First frost"})
	e.rwFail(ExitUsage, "edit", "104", "--text", "x")
	if e.srv.CallsTo("PUT", "/api/v1/statuses/104") != 0 {
		t.Fatal("edited without asking")
	}
	e.rwOK("", "edit", "104", "--text", "x", "--yes")
	if e.srv.Last("PUT", "/api/v1/statuses/104").JSON["poll"] == nil {
		t.Error("the poll was dropped")
	}
}

func TestTextFromTheEditorSurvivesAFailure(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("POST", "/api/v1/statuses", 503, map[string]any{"error": "down"})
	rwEditor(t, "A long and careful text\n")
	_, stderr, code := e.runTTY("", "post", "--poll", "Tea|Coffee", "--cw", "Drinks")
	if code != ExitNetwork || !strings.Contains(stderr, "kept as draft") {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	ds := e.drafts()
	if len(ds) != 1 || ds[0].Text != "A long and careful text" || ds[0].SpoilerText != "Drinks" || len(ds[0].PollOptions) != 2 {
		t.Fatalf("drafts %+v", ds)
	}
	e.srv.Stub("POST", "/api/v1/statuses", 200, mocktest.Status("900", mocktest.Maya, "x", "2026-12-16T10:00:00Z"))
	e.rwOK("", "drafts", "post", ds[0].ID)
	p := e.rwLastPost()
	same(t, "text", p["status"], `"A long and careful text"`)
	same(t, "poll", p["poll"].(map[string]any)["options"], `["Tea","Coffee"]`)

	// an edit that is refused keeps the new text too
	e.srv.Stub("PUT", "/api/v1/statuses/104", 500, map[string]any{"error": "down"})
	rwEditor(t, "Changed words\n")
	if _, stderr, _ := e.run("", "edit", "104"); !strings.Contains(stderr, "is unchanged") {
		t.Errorf("stderr %s", stderr)
	}
	if ds = e.drafts(); len(ds) != 1 || ds[0].Text != "Changed words" {
		t.Errorf("drafts %+v", ds)
	}
}

func TestRedraftDeletesOnlyAfterWriting(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	st := richPost()
	e.srv.Stub("GET", "/api/v1/statuses/104", 200, st)
	e.srv.Stub("GET", "/api/v1/statuses/104/source", 200, map[string]any{"text": "First frost"})
	for _, text := range []string{"First frost\n", ""} {
		rwEditor(t, text)
		_, stderr, code := e.runTTY("y\n", "delete", "104", "--redraft")
		if code != 0 || !strings.Contains(stderr, "still there") {
			t.Errorf("exit %d: %s", code, stderr)
		}
	}
	if e.srv.CallsTo("DELETE", "/api/v1/statuses/104") != 0 {
		t.Fatal("the post was deleted although nothing was written")
	}
	rwEditor(t, "Second frost\n")
	if _, stderr, code := e.runTTY("y\n", "delete", "104", "--redraft"); code != 0 {
		t.Fatal(stderr)
	}
	p := e.rwLastPost()
	same(t, "text", p["status"], `"Second frost"`)
	same(t, "media", p["media_ids"], `["m1","m2"]`)
	same(t, "sensitive", p["sensitive"], `true`)
	same(t, "language", p["language"], `"en"`)
	same(t, "choices", p["poll"].(map[string]any)["options"], `["Tea","Coffee"]`)

	// deleted, and then the new post fails: the text is not lost
	e.srv.Stub("POST", "/api/v1/statuses", 503, map[string]any{"error": "down"})
	if _, _, code := e.run("Third frost", "delete", "104", "--redraft", "--yes"); code != ExitNetwork {
		t.Errorf("exit %d", code)
	}
	if ds := e.drafts(); len(ds) != 1 || ds[0].Text != "Third frost" || len(ds[0].MediaIDs) != 2 {
		t.Errorf("drafts %+v", ds)
	}
}

func TestReplyAudienceIsNeverLargerThanTheDefault(t *testing.T) {
	cases := []struct{ post, def, flag, want string }{
		{"public", "private", "", "private"},
		{"direct", "public", "", "direct"},
		{"public", "", "", "public"},
		{"public", "private", "public", "public"},
	}
	for _, c := range cases {
		e := newEnv(t, mocktest.Options{})
		st := mocktest.Status("105", mocktest.Aiko, "<p>hi</p>", "2026-12-16T09:00:00Z")
		st["visibility"] = c.post
		e.srv.Stub("GET", "/api/v1/statuses/105", 200, st)
		if c.def != "" {
			e.srv.Stub("GET", "/api/v1/preferences", 200, map[string]any{"posting:default:visibility": c.def})
		}
		args := []string{"reply", "105", "hello"}
		if c.flag != "" {
			args = append(args, "-v", c.flag)
		}
		e.rwOK("", args...)
		if got := e.rwLastPost()["visibility"]; got != c.want {
			t.Errorf("%+v: got %v", c, got)
		}
	}
}

func TestDraftKeepsPollAndTime(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.rwOK("", "post", "--draft", "--poll", "A|B", "--poll-expires", "6h", "--schedule", "3h", "Which?")
	d := e.drafts()[0]
	if len(d.PollOptions) != 2 || d.PollSeconds != 6*3600 || d.ScheduleAt.IsZero() {
		t.Fatalf("draft %+v", d)
	}
	d.ScheduleAt = time.Now().Add(-time.Hour)
	if err := store.SaveDraft(filepath.Join(e.dir, "state"), d); err != nil {
		t.Fatal(err)
	}
	e.rwFail(ExitUsage, "drafts", "post", d.ID)
	e.rwOK("", "drafts", "post", d.ID, "--now")
	if p := e.rwLastPost(); p["scheduled_at"] != nil || p["poll"] == nil {
		t.Errorf("post %v", p)
	}
}
