// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alohasocial/cli/internal/api/mocktest"
	"github.com/alohasocial/cli/internal/store"
)

// rwOK runs a command that must succeed and returns its stdout.
func (e *env) rwOK(stdin string, args ...string) string {
	e.t.Helper()
	out, stderr, code := e.run(stdin, args...)
	if code != 0 {
		e.t.Fatalf("aloha %s: exit %d\n%s", strings.Join(args, " "), code, stderr)
	}
	return out
}

// rwFail runs a command that must end with exit code want and returns its stderr.
func (e *env) rwFail(want int, args ...string) string {
	e.t.Helper()
	_, stderr, code := e.run("", args...)
	if code != want {
		e.t.Fatalf("aloha %s: exit %d, want %d\n%s", strings.Join(args, " "), code, want, stderr)
	}
	return stderr
}

// rwListing is the @N listing saved for the test account.
func (e *env) rwListing() *store.Listing {
	e.t.Helper()
	l, err := store.LoadListing(filepath.Join(e.dir, "state"), e.name)
	if err != nil {
		e.t.Fatal(err)
	}
	return l
}

func rwReply(id, to string, acct map[string]any, html string) map[string]any {
	st := mocktest.Status(id, acct, html, "2026-12-16T10:00:00Z")
	st["in_reply_to_id"] = to
	return st
}

func mustContainInOrder(t *testing.T, out string, parts ...string) {
	t.Helper()
	rest := out
	for _, p := range parts {
		i := strings.Index(rest, p)
		if i < 0 {
			t.Fatalf("%q missing (or out of order) in:\n%s", p, out)
		}
		rest = rest[i+len(p):]
	}
}

func TestRWShowPrintsTheThreadAsATree(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	ancestor := mocktest.Status("100", mocktest.Maya, "<p>Where should we hike?</p>", "2026-12-15T08:00:00Z")
	e.srv.Stub("GET", "/api/v1/statuses/105/context", 200, map[string]any{
		"ancestors": []any{ancestor},
		"descendants": []any{
			rwReply("201", "105", mocktest.Tomas, "<p>Stunning light</p>"),
			rwReply("202", "201", mocktest.Maya, "<p>Thank you!</p>"),
		},
	})
	out := e.rwOK("", "show", "105", "--plain")
	mustContainInOrder(t, out, "Where should we hike?", "Morning mist on the lake", "Stunning light", "Thank you!")

	// a reply to a reply is indented further than the reply
	indent := func(text string) int {
		for _, line := range strings.Split(out, "\n") {
			if strings.Contains(line, text) {
				return len(line) - len(strings.TrimLeft(line, " "))
			}
		}
		t.Fatalf("%q not printed", text)
		return 0
	}
	if a, b := indent("Stunning light"), indent("Thank you!"); b <= a {
		t.Errorf("nested reply indented %d, its parent %d", b, a)
	}
	// @N follows the order on screen: ancestor, post, replies
	if got := e.rwListing().IDs; strings.Join(got, ",") != "100,105,201,202" {
		t.Errorf("listing %v", got)
	}
}

func TestRWThreadLeavesOutAncestorsAndSaysWhenThereAreNoReplies(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	out, stderr, code := e.run("", "thread", "104", "--plain")
	if code != 0 {
		t.Fatalf("exit %d %s", code, stderr)
	}
	if !strings.Contains(out, "First frost") || !strings.Contains(stderr, "No replies yet.") {
		t.Errorf("out %q stderr %q", out, stderr)
	}
}

func TestRWShowJSON(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	var both map[string]json.RawMessage
	if err := json.Unmarshal([]byte(e.rwOK("", "show", "105", "--json")), &both); err != nil {
		t.Fatal(err)
	}
	if both["status"] == nil || both["context"] == nil {
		t.Fatalf("keys %v", both)
	}
	var st map[string]any
	if err := json.Unmarshal([]byte(e.rwOK("", "show", "105", "--no-thread", "--json")), &st); err != nil || st["id"] != "105" {
		t.Fatalf("--no-thread: %v %v", st, err)
	}
	if n := e.srv.CallsTo("GET", "/api/v1/statuses/105/context"); n != 1 {
		t.Errorf("context fetched %d times; --no-thread should skip it", n)
	}
}

func TestRWShowErrors(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.rwFail(ExitNotFound, "show", "999")
	e.rwFail(ExitUsage, "show", "not/an id")
	if msg := e.rwFail(ExitUsage, "show", "@1"); !strings.Contains(msg, "no earlier listing") {
		t.Errorf("@1 without a listing: %s", msg)
	}
	e.rwOK("", "feed", "-n", "4")
	if msg := e.rwFail(ExitUsage, "show", "@9"); !strings.Contains(msg, "had 4 items") {
		t.Errorf("@9: %s", msg)
	}
}

func TestRWShowByURL(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v2/search", 200, map[string]any{"accounts": []any{}, "hashtags": []any{}, "statuses": []any{mocktest.Timeline()[0]}})
	out := e.rwOK("", "show", "https://cloud.example/@aiko/105", "--no-thread", "--plain")
	if !strings.Contains(out, "Morning mist") {
		t.Errorf("out %s", out)
	}
	q := e.srv.Last("GET", "/api/v2/search").Query
	if q.Get("q") != "https://cloud.example/@aiko/105" || q.Get("resolve") != "true" || q.Get("type") != "statuses" {
		t.Errorf("search query %v", q)
	}
	e.srv.Stub("GET", "/api/v2/search", 200, map[string]any{"accounts": []any{}, "hashtags": []any{}, "statuses": []any{}})
	if msg := e.rwFail(ExitNotFound, "show", "https://elsewhere.example/@x/1"); !strings.Contains(msg, "no post found") {
		t.Errorf("unknown URL: %s", msg)
	}
}

func TestRWFeedSources(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/lists", 200, []any{map[string]any{"id": "7", "title": "Close friends"}})
	for _, path := range []string{"/api/v1/timelines/tag/hiking", "/api/v1/timelines/list/7", "/api/v1/bookmarks", "/api/v1/favourites"} {
		e.srv.Stub("GET", path, 200, []any{mocktest.Timeline()[0]})
	}
	cases := []struct {
		args  []string
		path  string
		query map[string]string
	}{
		{[]string{"feed", "local"}, "/api/v1/timelines/public", map[string]string{"local": "true"}},
		{[]string{"feed", "global"}, "/api/v1/timelines/public", map[string]string{"local": ""}},
		{[]string{"feed", "foryou"}, "/api/v1/timelines/interests", nil},
		{[]string{"feed", "tag", "#hiking"}, "/api/v1/timelines/tag/hiking", nil},
		{[]string{"feed", "#hiking"}, "/api/v1/timelines/tag/hiking", nil},
		{[]string{"feed", "list", "close", "FRIENDS"}, "/api/v1/timelines/list/7", nil},
		{[]string{"feed", "photos"}, "/api/v1/timelines/home", map[string]string{"only_media": "true", "media_type": "visual"}},
		{[]string{"feed", "videos", "--scope", "local"}, "/api/v1/timelines/public", map[string]string{"only_media": "true", "only_video": "true", "local": "true"}},
		{[]string{"feed", "shorts"}, "/api/v1/timelines/home", map[string]string{"only_media": "true", "only_short": "true", "only_video": ""}},
		{[]string{"feed", "shorts", "--scope", "global", "--max", "104"}, "/api/v1/timelines/public", map[string]string{"only_short": "true", "local": "", "max_id": "104"}},
		{[]string{"feed", "--max", "104", "--since", "100"}, "/api/v1/timelines/home", map[string]string{"max_id": "104", "since_id": "100"}},
		{[]string{"saved"}, "/api/v1/bookmarks", nil},
		{[]string{"favorites"}, "/api/v1/favourites", nil},
		{[]string{"favourites"}, "/api/v1/favourites", nil},
		{[]string{"liked"}, "/api/v1/favourites", nil},
		{[]string{"likes"}, "/api/v1/favourites", nil},
	}
	for _, c := range cases {
		before := e.srv.CallsTo("GET", c.path)
		e.rwOK("", append(c.args, "-n", "1")...)
		if e.srv.CallsTo("GET", c.path) != before+1 {
			t.Errorf("%v: no GET %s", c.args, c.path)
			continue
		}
		q := e.srv.Last("GET", c.path).Query
		for k, v := range c.query {
			if q.Get(k) != v {
				t.Errorf("%v: %s=%q, want %q", c.args, k, q.Get(k), v)
			}
		}
	}
}

// videoPost is a post with one video of the given size and length.
func videoPost(id string, w, h int, seconds float64) map[string]any {
	st := mocktest.Status(id, mocktest.Aiko, "<p>video "+id+"</p>", "2026-12-16T09:00:00Z")
	st["media_attachments"] = []any{map[string]any{"id": "m" + id, "type": "video", "url": "https://cloud.example/media/" + id + ".mp4",
		"meta": map[string]any{"original": map[string]any{"width": w, "height": h, "duration": seconds}}}}
	return st
}

// Another server knows no only_short, and an Aloha Social from before 1.0
// ignores it: both answer with every kind of post, and only shorts are shown.
func TestRWShortsWithoutServerSupport(t *testing.T) {
	unmeasured := videoPost("4", 0, 0, 0)
	posts := []any{videoPost("6", 1080, 1920, 30), videoPost("5", 1920, 1080, 30), unmeasured,
		mocktest.Timeline()[0], videoPost("3", 1080, 1920, 600), videoPost("2", 720, 720, 180)}
	for _, c := range []struct {
		opts mocktest.Options
		want string
	}{{mocktest.Options{Mastodon: true}, "6,2"}, {mocktest.Options{}, "6,4,2"}} {
		e := newEnv(t, c.opts)
		e.srv.Stub("GET", "/api/v1/timelines/home", 200, posts)
		var got []struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(e.rwOK("", "feed", "shorts", "--json")), &got); err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, g := range got {
			ids = append(ids, g.ID)
		}
		if strings.Join(ids, ",") != c.want {
			t.Errorf("%+v: got %v, want %s", c.opts, ids, c.want)
		}
	}
}

func TestRWFeedCompletion(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	for args, want := range map[string]string{"feed ": "shorts", "watch ": "shorts", "feed shorts --scope ": "local"} {
		out := e.rwOK("", append([]string{"__complete"}, strings.Split(args, " ")...)...)
		if !strings.Contains("\n"+out, "\n"+want+"\n") {
			t.Errorf("completing %q offers\n%s", args, out)
		}
	}
}

func TestRWFeedErrors(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/lists", 200, []any{})
	e.rwFail(ExitUsage, "feed", "tag")
	e.rwFail(ExitUsage, "feed", "sideways")
	if msg := e.rwFail(ExitNotFound, "feed", "list", "Nobody"); !strings.Contains(msg, "no list") {
		t.Errorf("unknown list: %s", msg)
	}
	// an empty feed says so and still succeeds; @N then refers to nothing
	e.srv.Stub("GET", "/api/v1/timelines/tag/quiet", 200, []any{})
	out, stderr, code := e.run("", "feed", "tag", "quiet")
	if code != 0 || out != "" || !strings.Contains(stderr, "Nothing here yet.") {
		t.Errorf("empty feed: exit %d out %q err %q", code, out, stderr)
	}
	e.rwFail(ExitUsage, "like", "@1")
	// a server error reaches the exit code
	e.srv.Stub("GET", "/api/v1/timelines/home", 503, map[string]any{"error": "maintenance"})
	e.rwFail(ExitNetwork, "feed")
}

func TestRWOpenPrintsTheAddressWithoutABrowser(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	t.Setenv("ALOHA_NO_BROWSER", "1")
	if out := e.rwOK("", "open", "105"); strings.TrimSpace(out) != "https://cloud.example/@aiko/105" {
		t.Errorf("open post: %q", out)
	}
	if out := e.rwOK("", "open", "--media", "105"); strings.TrimSpace(out) != "https://cloud.example/media/m1.jpg" {
		t.Errorf("open --media: %q", out)
	}
	if msg := e.rwFail(ExitNotFound, "open", "--media", "104"); !strings.Contains(msg, "no pictures") {
		t.Errorf("no media: %s", msg)
	}
	e.srv.Stub("GET", "/api/v1/accounts/lookup", 200, mocktest.Aiko)
	if out := e.rwOK("", "open", "@aiko"); strings.TrimSpace(out) != "https://cloud.example/@aiko" {
		t.Errorf("open account: %q", out)
	}
	if q := e.srv.Last("GET", "/api/v1/accounts/lookup").Query; q.Get("acct") != "aiko" {
		t.Errorf("lookup %v", q)
	}
	if out := e.rwOK("", "open", "https://example.org/x"); strings.TrimSpace(out) != "https://example.org/x" {
		t.Errorf("open link: %q", out)
	}
	// @N is a listing reference, not a handle
	e.rwOK("", "feed", "-n", "2")
	if out := e.rwOK("", "open", "@2"); strings.TrimSpace(out) != "https://cloud.example/@maya/104" {
		t.Errorf("open @2 (a boost) should open the boosted post: %q", out)
	}
}

func rwSearchResults() map[string]any {
	return map[string]any{
		"accounts": []any{mocktest.Aiko},
		"hashtags": []any{map[string]any{"name": "hiking", "url": "https://cloud.example/tags/hiking",
			"history": []any{map[string]any{"day": "1797000000", "uses": "5", "accounts": "2"}}}},
		"statuses": []any{mocktest.Timeline()[0]},
	}
}

func TestRWSearch(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v2/search", 200, rwSearchResults())
	out := e.rwOK("", "search", "lake", "hiking", "--plain")
	mustContainInOrder(t, out, "People", "aiko", "Hashtags", "#hiking · 5 posts by 2 people recently", "Posts", "Morning mist")
	q := e.srv.Last("GET", "/api/v2/search").Query
	if q.Get("q") != "lake hiking" || q.Get("type") != "" || q.Get("resolve") != "" || q.Get("limit") != "10" {
		t.Errorf("query %v", q)
	}
	// the listing mixes people and posts: @1 is Aiko, @2 the post
	if msg := e.rwFail(ExitUsage, "like", "@1"); !strings.Contains(msg, "refers to an account") {
		t.Errorf("like @1: %s", msg)
	}
	e.rwOK("", "like", "@2")
	if !e.srv.Favourited["105"] {
		t.Error("like @2 did not reach post 105")
	}

	for flag, typ := range map[string]string{"--people": "accounts", "--tags": "hashtags", "--posts": "statuses"} {
		e.rwOK("", "search", flag, "--resolve", "-n", "3", "x")
		q := e.srv.Last("GET", "/api/v2/search").Query
		if q.Get("type") != typ || q.Get("resolve") != "true" || q.Get("limit") != "3" {
			t.Errorf("%s: %v", flag, q)
		}
	}
	e.rwFail(ExitUsage, "search", "--people", "--posts", "x")

	var raw map[string]any
	if err := json.Unmarshal([]byte(e.rwOK("", "search", "x", "--json")), &raw); err != nil || raw["hashtags"] == nil {
		t.Errorf("--json: %v %v", raw, err)
	}
}

func TestRWSearchNothingFoundSuggestsResolve(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v2/search", 200, map[string]any{"accounts": []any{}, "hashtags": []any{}, "statuses": []any{}})
	_, stderr, code := e.run("", "search", "@someone@far.example")
	if code != 0 || !strings.Contains(stderr, "Nothing found") || !strings.Contains(stderr, "--resolve") {
		t.Errorf("exit %d: %s", code, stderr)
	}
	_, stderr, _ = e.run("", "search", "--resolve", "@someone@far.example")
	if strings.Contains(stderr, "add --resolve") {
		t.Errorf("hint repeated with --resolve: %s", stderr)
	}
}

func TestRWDiscover(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/trends/tags", 200, []any{map[string]any{"name": "frost", "history": []any{map[string]any{"uses": "9", "accounts": "4"}}}})
	e.srv.Stub("GET", "/api/v1/trends/statuses", 200, []any{mocktest.Timeline()[3]})
	// no /api/v2/suggestions: the older route is used
	e.srv.Stub("GET", "/api/v1/suggestions", 200, []any{mocktest.Tomas})
	out, stderr, code := e.run("", "discover", "--plain")
	if code != 0 {
		t.Fatalf("exit %d %s", code, stderr)
	}
	mustContainInOrder(t, out, "Trending now", "#frost", "People to follow", "tomas@social.example", "Popular posts", "Tea or coffee?")
	if !strings.Contains(stderr, "aloha follow @1") {
		t.Errorf("hint: %s", stderr)
	}
	l := e.rwListing()
	if strings.Join(l.IDs, ",") != "3,101" || strings.Join(l.Kinds, ",") != "account,status" {
		t.Errorf("listing %+v", l)
	}

	before := e.srv.CallsTo("GET", "/api/v1/trends/statuses")
	e.rwOK("", "discover", "--tags")
	if e.srv.CallsTo("GET", "/api/v1/trends/statuses") != before {
		t.Error("--tags also fetched posts")
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(e.rwOK("", "discover", "--json")), &raw); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"tags", "posts", "people"} {
		if raw[k] == nil {
			t.Errorf("--json lacks %s: %v", k, raw)
		}
	}
}

func TestRWDiscoverWithNothingTrending(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	_, stderr, code := e.run("", "discover")
	if code != 0 || !strings.Contains(stderr, "Nothing trending") {
		t.Errorf("exit %d %s", code, stderr)
	}
}

func TestRWMemories(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/memories/on_this_day", 200, []any{mocktest.Status("50", mocktest.Maya, "<p>A year ago today</p>", "2025-12-16T10:00:00Z")})
	if out := e.rwOK("", "memories", "--plain"); !strings.Contains(out, "A year ago today") {
		t.Errorf("out %s", out)
	}
	if got := e.rwListing().IDs; len(got) != 1 || got[0] != "50" {
		t.Errorf("listing %v", got)
	}
	e.srv.Stub("GET", "/api/v1/memories/on_this_day", 200, []any{})
	if _, stderr, code := e.run("", "memories"); code != 0 || !strings.Contains(stderr, "Nothing from this day") {
		t.Errorf("empty: %d %s", code, stderr)
	}
	if out := e.rwOK("", "memories", "--json"); strings.TrimSpace(out) != "[]" {
		t.Errorf("empty --json: %q", out)
	}

	m := newEnv(t, mocktest.Options{Mastodon: true})
	m.rwFail(ExitUnsupported, "memories")
}

func TestRWExport(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/migration/export/domain_blocks", 200, "spam.example\n")
	if out := e.rwOK("", "export", "domain-blocks"); !strings.Contains(out, "spam.example") {
		t.Errorf("stdout: %q", out)
	}
	file := filepath.Join(t.TempDir(), "blocks.csv")
	_, stderr, code := e.run("", "export", "domain_blocks", "-o", file)
	if code != 0 || !strings.Contains(stderr, "Wrote "+file) {
		t.Fatalf("exit %d %s", code, stderr)
	}
	b, err := os.ReadFile(file)
	if err != nil || !strings.Contains(string(b), "spam.example") {
		t.Errorf("file %q %v", b, err)
	}
	e.rwFail(ExitUsage, "export", "everything")
	newEnv(t, mocktest.Options{Mastodon: true}).rwFail(ExitUnsupported, "export", "following")
}

func TestRWTags(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("POST", "/api/v1/tags/*", 200, map[string]any{"name": "x", "following": true})
	out := e.rwOK("", "tags", "follow", "#hiking", "frost")
	if !strings.Contains(out, "Following #hiking") || !strings.Contains(out, "Following #frost") {
		t.Errorf("out %q", out)
	}
	if e.srv.CallsTo("POST", "/api/v1/tags/hiking/follow") != 1 || e.srv.CallsTo("POST", "/api/v1/tags/frost/follow") != 1 {
		t.Errorf("calls %v", e.srv.Requests)
	}
	if out := e.rwOK("", "tags", "unfollow", "hiking"); !strings.Contains(out, "No longer following #hiking") {
		t.Errorf("unfollow: %q", out)
	}
	if e.srv.CallsTo("POST", "/api/v1/tags/hiking/unfollow") != 1 {
		t.Error("unfollow not sent")
	}
	var raws []any
	if err := json.Unmarshal([]byte(e.rwOK("", "tags", "follow", "a", "b", "--json")), &raws); err != nil || len(raws) != 2 {
		t.Errorf("--json: %v %v", raws, err)
	}
	e.srv.Stub("POST", "/api/v1/tags/*", 404, map[string]any{"error": "Record not found"})
	if msg := e.rwFail(ExitNotFound, "tags", "follow", "gone"); !strings.Contains(msg, "#gone") {
		t.Errorf("error does not name the tag: %s", msg)
	}

	e.srv.Stub("GET", "/api/v1/followed_tags", 200, []any{map[string]any{"name": "hiking"}, map[string]any{"name": "frost"}})
	if out := e.rwOK("", "tags", "followed"); !strings.Contains(out, "#hiking") || !strings.Contains(out, "#frost") {
		t.Errorf("followed: %q", out)
	}
	e.srv.Stub("GET", "/api/v1/followed_tags", 200, []any{})
	if _, stderr, _ := e.run("", "tags", "followed"); !strings.Contains(stderr, "You follow no hashtags") {
		t.Errorf("none followed: %s", stderr)
	}
}
