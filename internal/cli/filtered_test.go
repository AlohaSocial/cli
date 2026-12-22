// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"strings"
	"testing"

	"github.com/alohasocial/cli/internal/api/mocktest"
)

// filteredBy marks a post as matching one of the viewer's filters.
func filteredBy(st map[string]any, action string, contexts ...string) map[string]any {
	st["filtered"] = []any{map[string]any{
		"filter":          map[string]any{"id": "1", "title": "Spoilers", "filter_action": action, "context": contexts},
		"keyword_matches": []string{"frost"},
	}}
	return st
}

func TestFeedAppliesFilters(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	post := func(id, text string) map[string]any {
		return mocktest.Status(id, mocktest.Aiko, "<p>"+text+"</p>", "2026-12-16T09:00:00Z")
	}
	blurred := filteredBy(post("4", "blurred words"), "blur", "home")
	blurred["media_attachments"] = []any{map[string]any{"id": "m", "type": "image", "url": "https://x.example/a.jpg", "description": "the secret picture"}}
	list := []any{
		filteredBy(post("6", "hidden words"), "hide", "home", "thread"),
		filteredBy(post("5", "warned words"), "warn", "home"),
		blurred,
		filteredBy(post("3", "other context words"), "hide", "public"),
		post("2", "plain words"),
	}
	e.srv.Stub("GET", "/api/v1/timelines/home", 200, list)
	e.srv.Stub("GET", "/api/v1/timelines/public", 200, list)

	out, stderr, code := e.run("", "feed")
	if code != 0 {
		t.Fatal(stderr)
	}
	for _, gone := range []string{"hidden words", "warned words", "secret picture"} {
		if strings.Contains(out, gone) {
			t.Errorf("%q is shown in spite of the filter:\n%s", gone, out)
		}
	}
	for _, want := range []string{"(filtered: Spoilers; --expand shows it)", "blurred words", "other context words", "plain words"} {
		if !strings.Contains(out, want) {
			t.Errorf("%q is missing:\n%s", want, out)
		}
	}
	if !strings.Contains(stderr, "1 post hidden by your filters") {
		t.Errorf("stderr %q", stderr)
	}
	// @1 is the first post on screen, not the hidden one
	e.srv.Stub("POST", "/api/v1/statuses/5/favourite", 200, post("5", "x"))
	if _, stderr, code := e.run("", "like", "@1"); code != 0 {
		t.Errorf("like @1: %s", stderr)
	}

	if out, _, _ = e.run("", "feed", "--expand"); !strings.Contains(out, "hidden words") || !strings.Contains(out, "warned words") {
		t.Errorf("--expand should show everything:\n%s", out)
	}
	if out, _, _ = e.run("", "feed", "--json"); !strings.Contains(out, "hidden words") {
		t.Errorf("--json should print what the server sent:\n%s", out)
	}
	// Local is a public feed: only the filter for public feeds applies there
	if out, _, _ = e.run("", "feed", "local"); !strings.Contains(out, "hidden words") || strings.Contains(out, "other context words") {
		t.Errorf("local feed:\n%s", out)
	}
}

func TestThreadAndActivitiesApplyFilters(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	root := filteredBy(mocktest.Status("10", mocktest.Aiko, "<p>the opened post</p>", "2026-12-16T09:00:00Z"), "hide", "thread")
	reply := filteredBy(mocktest.Status("11", mocktest.Tomas, "<p>a hidden reply</p>", "2026-12-16T09:10:00Z"), "hide", "thread")
	reply["in_reply_to_id"] = "10"
	answer := mocktest.Status("12", mocktest.Aiko, "<p>an answer</p>", "2026-12-16T09:20:00Z")
	answer["in_reply_to_id"] = "11"
	e.srv.Stub("GET", "/api/v1/statuses/10", 200, root)
	e.srv.Stub("GET", "/api/v1/statuses/10/context", 200, map[string]any{"ancestors": []any{}, "descendants": []any{reply, answer}})
	out, stderr, _ := e.run("", "show", "10")
	if !strings.Contains(out, "the opened post") || strings.Contains(out, "a hidden reply") || !strings.Contains(out, "an answer") {
		t.Errorf("thread:\n%s", out)
	}
	if !strings.Contains(stderr, "1 post hidden") {
		t.Errorf("stderr %q", stderr)
	}

	e.srv.Stub("GET", "/api/v1/notifications", 200, []any{
		map[string]any{"id": "n9", "type": "mention", "created_at": "2026-12-16T09:30:00Z", "account": mocktest.Tomas,
			"status": filteredBy(mocktest.Status("20", mocktest.Tomas, "<p>unwanted mention</p>", "2026-12-16T09:30:00Z"), "hide", "notifications")},
		map[string]any{"id": "n8", "type": "favourite", "created_at": "2026-12-16T09:29:00Z", "account": mocktest.Tomas,
			"status": filteredBy(mocktest.Status("21", mocktest.Maya, "<p>warned summary</p>", "2026-12-16T09:30:00Z"), "warn", "notifications")},
	})
	out, _, _ = e.run("", "activities")
	if strings.Contains(out, "unwanted mention") || strings.Contains(out, "warned summary") || !strings.Contains(out, "(filtered: Spoilers") {
		t.Errorf("activities:\n%s", out)
	}
}
