// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"errors"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/muesli/termenv"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/render"
	"github.com/alohasocial/cli/internal/store"
)

var update = flag.Bool("update", false, "rewrite golden files")

const statusJSON = `{"id":"%ID%","created_at":"2026-12-16T10:00:00Z","visibility":"public","content":"<p>%TEXT%</p>",
 "account":{"id":"%AID%","username":"%USER%","acct":"%USER%","display_name":"%NAME%"},
 "favourited":%FAV%,"favourites_count":%FAVN%,"reblogs_count":0,"replies_count":0,"media_attachments":[],"mentions":[]}`

func status(id, aid, user, name, text string, fav bool) string {
	r := strings.NewReplacer("%ID%", id, "%AID%", aid, "%USER%", user, "%NAME%", name, "%TEXT%", text)
	s := r.Replace(statusJSON)
	if fav {
		return strings.NewReplacer("%FAV%", "true", "%FAVN%", "1").Replace(s)
	}
	return strings.NewReplacer("%FAV%", "false", "%FAVN%", "0").Replace(s)
}

func fakeServer(t *testing.T) *httptest.Server {
	t.Helper()
	s1 := status("1", "10", "maya", "Maya Lindqvist", "First frost this morning #autumn", false)
	s2 := status("2", "11", "aiko", "Aiko Tanaka", "Morning mist on the lake", false)
	routes := map[string]string{
		"GET /api/v1/timelines/home":             "[" + s1 + "," + s2 + "]",
		"GET /api/v1/timelines/public":           "[" + s2 + "]",
		"GET /api/v1/lists":                      `[{"id":"5","title":"Friends"}]`,
		"GET /api/v1/followed_tags":              `[{"name":"hiking"}]`,
		"GET /api/v1/notifications/unread_count": `{"count":3}`,
		"GET /api/v1/notifications":              `[{"id":"90","type":"favourite","created_at":"2026-12-16T11:00:00Z","account":{"id":"11","username":"aiko","acct":"aiko","display_name":"Aiko Tanaka"},"status":` + s1 + `}]`,
		"POST /api/v1/markers":                   `{}`,
		"POST /api/v1/statuses/1/favourite":      status("1", "10", "maya", "Maya Lindqvist", "First frost this morning #autumn", true),
		"GET /api/v1/statuses/1":                 s1,
		"GET /api/v1/admin/reports":              `[{"id":"77","action_taken":false,"category":"spam","comment":"buy now","created_at":"2026-12-16T09:00:00Z","account":{"id":"1","account":{"id":"11","acct":"aiko","username":"aiko"}},"target_account":{"id":"2","account":{"id":"14","acct":"spammer@bad.example","username":"spammer"}},"statuses":[` + s2 + `]}]`,
		"POST /api/v1/admin/reports/77/resolve":  `{"id":"77","action_taken":true,"category":"spam","comment":"buy now","created_at":"2026-12-16T09:00:00Z","account":{"id":"1","account":{"id":"11","acct":"aiko","username":"aiko"}},"target_account":{"id":"2","account":{"id":"14","acct":"spammer@bad.example","username":"spammer"}},"statuses":[]}`,
		"GET /api/v1/statuses/1/context":         `{"ancestors":[],"descendants":[` + status("3", "12", "kenji", "Kenji Sato", "Beautiful!", false) + `]}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := routes[r.Method+" "+r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

type noLive struct{}

func (noLive) Watch(context.Context, *api.Client, Place, string) tea.Cmd { return nil }

func newTestModel(t *testing.T, w, h int, plain bool) *Model {
	t.Helper()
	return newTestModelScopes(t, w, h, plain, "read write follow push")
}

func newTestModelScopes(t *testing.T, w, h int, plain bool, scopes string) *Model {
	t.Helper()
	srv := fakeServer(t)
	c, err := api.New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	acct := &store.Account{Name: "kenji@example.org", Acct: "kenji", UserID: "12", Scopes: scopes, Info: api.ServerInfo{MaxCharacters: 500}}
	m := New(Options{Client: c, Account: acct, Accounts: []string{"kenji@example.org"}, Live: noLive{}, UnreadEvery: time.Hour, Plain: plain})
	m.SetColor(termenv.Ascii, true)
	drive(t, m, m.Init())
	send(t, m, tea.WindowSizeMsg{Width: w, Height: h})
	return m
}

// drive runs a command and feeds what it returns back into the model, the way
// the Bubble Tea runtime would. Commands that wait (ticks) are dropped.
func drive(t *testing.T, m *Model, cmd tea.Cmd) {
	t.Helper()
	var run func(cmd tea.Cmd, depth int)
	run = func(cmd tea.Cmd, depth int) {
		if cmd == nil || depth > 8 {
			return
		}
		ch := make(chan tea.Msg, 1)
		go func() { ch <- cmd() }()
		var msg tea.Msg
		select {
		case msg = <-ch:
		case <-time.After(300 * time.Millisecond):
			return
		}
		switch msg := msg.(type) {
		case nil:
		case tea.BatchMsg:
			for _, c := range msg {
				run(c, depth+1)
			}
		default:
			_, next := m.Update(msg)
			run(next, depth+1)
		}
	}
	run(cmd, 0)
}

func send(t *testing.T, m *Model, msg tea.Msg) {
	t.Helper()
	_, cmd := m.Update(msg)
	drive(t, m, cmd)
}

func key(s string) tea.KeyMsg {
	switch s {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

func press(t *testing.T, m *Model, keys ...string) {
	t.Helper()
	for _, k := range keys {
		send(t, m, key(k))
	}
}

func placeIndex(m *Model, title string) int {
	for i, p := range m.places {
		if p.Title == title {
			return i
		}
	}
	return -1
}

func TestInitLoadsFeedAndSidebar(t *testing.T) {
	m := newTestModel(t, 150, 40, false)
	if got := len(m.placeView().entries); got != 2 {
		t.Fatalf("My Feed has %d entries, want 2", got)
	}
	if placeIndex(m, "Friends") < 0 || placeIndex(m, "#hiking") < 0 {
		t.Fatalf("lists and tags missing from the sidebar: %+v", m.places)
	}
	if placeIndex(m, "For you") >= 0 {
		t.Fatal("For you must not show on a server that is not Aloha Social")
	}
	if placeIndex(m, "Moderation") >= 0 {
		t.Fatal("Moderation must not show without admin scopes")
	}
	if m.unread != 3 {
		t.Fatalf("unread = %d, want 3", m.unread)
	}
}

// The sidebar has the web app's order.
func TestPlacesOrder(t *testing.T) {
	order := func(ps []Place) string {
		var out []string
		for _, p := range ps {
			out = append(out, p.Title)
		}
		return strings.Join(out, ", ")
	}
	aloha := basePlaces(&store.Account{Info: api.ServerInfo{IsAloha: true, ForYou: true}})
	if got := order(aloha); got != "My Feed, For you, Local, Global, Photos, Videos, Shorts, Activities, Direct messages, Discover" {
		t.Errorf("Aloha Social: %s", got)
	}
	other := basePlaces(&store.Account{})
	if got := order(other); got != "My Feed, Local, Global, Photos, Videos, Shorts, Activities, Direct messages, Discover" {
		t.Errorf("other server: %s", got)
	}
	if q := aloha[6].Query; q.Get("only_short") != "true" || q.Get("only_media") != "true" {
		t.Errorf("Shorts ask with %v", q)
	}
	if q := other[5].Query; q.Has("only_short") || other[5].Filter == nil {
		t.Errorf("Shorts on another server: %v, filter set %v", q, other[5].Filter != nil)
	}
}

func TestMoveAndLike(t *testing.T) {
	m := newTestModel(t, 150, 40, false)
	press(t, m, "j")
	if m.current().cursor != 1 {
		t.Fatalf("cursor = %d after j", m.current().cursor)
	}
	press(t, m, "j") // stays on the last entry
	press(t, m, "k")
	if m.current().cursor != 0 {
		t.Fatalf("cursor = %d after k", m.current().cursor)
	}
	press(t, m, "l")
	if !m.placeView().entries[0].status.Favourited {
		t.Fatal("l did not update the post")
	}
	if m.toast != "Favorited." {
		t.Fatalf("toast = %q", m.toast)
	}
}

func TestNumberKeysSwitchPlaces(t *testing.T) {
	m := newTestModel(t, 150, 40, false)
	i := placeIndex(m, "Activities")
	press(t, m, string(rune('1'+i)))
	if m.places[m.placeIdx].Title != "Activities" {
		t.Fatalf("place = %s", m.places[m.placeIdx].Title)
	}
	if n := len(m.placeView().entries); n != 1 || m.placeView().entries[0].notif == nil {
		t.Fatalf("Activities entries = %d", n)
	}
	if m.unread != 0 {
		t.Fatalf("opening Activities should clear the count, got %d", m.unread)
	}
	press(t, m, "g")
	if m.placeIdx != 0 {
		t.Fatal("g should go back to My Feed")
	}
}

func TestSidebarFocus(t *testing.T) {
	m := newTestModel(t, 150, 40, false)
	press(t, m, "h")
	if m.focus != focusSidebar {
		t.Fatal("h at the root should focus the sidebar")
	}
	press(t, m, "j", "j", "enter")
	if m.focus != focusMain || m.places[m.placeIdx].Title != "Global" {
		t.Fatalf("sidebar selection opened %s", m.places[m.placeIdx].Title)
	}
}

func TestThreadWideAndNarrow(t *testing.T) {
	m := newTestModel(t, 150, 40, false)
	press(t, m, "enter")
	if m.thread == nil || m.focus != focusThread {
		t.Fatal("Enter on a wide terminal should open the thread pane")
	}
	if n := len(m.thread.entries); n != 2 {
		t.Fatalf("thread has %d entries, want 2", n)
	}
	if !m.thread.entries[0].focus || m.thread.entries[1].depth != 1 {
		t.Fatal("thread entries not marked")
	}
	press(t, m, "esc")
	if m.thread != nil {
		t.Fatal("Esc should close the thread")
	}

	n := newTestModel(t, 90, 30, false)
	press(t, n, "o")
	if len(n.stack) != 2 || !n.stack[1].isThread {
		t.Fatal("on a narrow terminal the thread replaces the timeline")
	}
	if !strings.Contains(n.View(), "My Feed › Thread") {
		t.Fatal("breadcrumb missing")
	}
	press(t, n, "h")
	if len(n.stack) != 1 {
		t.Fatal("h should go back")
	}
}

func TestHelpComposerQuit(t *testing.T) {
	m := newTestModel(t, 120, 40, false)
	press(t, m, "?")
	if m.mode != modeHelp || !strings.Contains(m.View(), "show / hide content behind a warning") {
		t.Fatal("? should show the help")
	}
	press(t, m, "x")
	if m.mode != modeNormal {
		t.Fatal("any key should close the help")
	}
	press(t, m, "r")
	if m.mode != modeCompose || m.composer.replyTo != "1" || !strings.HasPrefix(m.composer.text.Value(), "@maya ") {
		t.Fatalf("reply composer: mode %v %+v", m.mode, m.composer)
	}
	press(t, m, "esc")
	if m.mode != modeNormal || m.composer != nil {
		t.Fatal("Esc should cancel the composer")
	}
	_, cmd := m.Update(key("Q"))
	if cmd == nil {
		t.Fatal("Q should quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("Q should return tea.Quit")
	}
}

func TestComposerCountAndAudience(t *testing.T) {
	m := newTestModel(t, 120, 40, false)
	press(t, m, "n")
	m.composer.text.SetValue("see https://example.org/a/very/long/path/that/is/long " + "@anna@other.example")
	if got := m.composer.length(); got != len("see ")+23+1+len("@anna") {
		t.Fatalf("length = %d", got)
	}
	send(t, m, tea.KeyMsg{Type: tea.KeyCtrlO})
	if m.composer.visibility != "public" {
		t.Fatalf("audience = %q", m.composer.visibility)
	}
	m.composer.text.SetValue("")
	send(t, m, tea.KeyMsg{Type: tea.KeyCtrlS})
	if m.composer.err == "" {
		t.Fatal("an empty post must not be sent")
	}
}

func TestLiveQueuesNewPosts(t *testing.T) {
	m := newTestModel(t, 120, 40, false)
	pv := m.placeView()
	newPost := api.Status{ID: "9", Content: "<p>fresh</p>", Account: api.Account{ID: "13", Acct: "lena", Username: "lena"}}
	send(t, m, LiveMsg{gen: m.liveGen, PlaceKey: pv.place.Key(), Statuses: []api.Status{newPost}})
	if len(pv.pending) != 1 || len(pv.entries) != 2 {
		t.Fatalf("pending %d entries %d", len(pv.pending), len(pv.entries))
	}
	if !strings.Contains(m.View(), "1 new posts") {
		t.Fatal("the new-posts line is missing")
	}
	// a stale generation is ignored
	send(t, m, LiveMsg{gen: m.liveGen - 1, PlaceKey: pv.place.Key(), Statuses: []api.Status{{ID: "10"}}})
	if len(pv.pending) != 1 {
		t.Fatal("stale live message was not ignored")
	}
	press(t, m, ".")
	if len(pv.entries) != 3 || pv.entries[0].status.ID != "9" || len(pv.pending) != 0 {
		t.Fatal(". should show the new posts on top")
	}
}

func TestPlainMode(t *testing.T) {
	m := newTestModel(t, 120, 30, true)
	press(t, m, "j")
	v := m.View()
	if strings.Contains(v, "│") || strings.Contains(v, "▎") {
		t.Fatal("plain mode must not draw box characters")
	}
	if !strings.Contains(v, "> ") {
		t.Fatal("plain mode marks the focused post with >")
	}
	if m.current().offset != m.current().cursor {
		t.Fatal("plain mode keeps the focused post at the top")
	}
}

func TestMouseClickSelects(t *testing.T) {
	m := newTestModel(t, 150, 40, false)
	_ = m.View()
	var y int
	found := false
	for yy, i := range m.hits.main {
		if i == 1 {
			y, found = yy, true
			break
		}
	}
	if !found {
		t.Fatal("second post not drawn")
	}
	send(t, m, tea.MouseMsg{X: m.hits.mainX0 + 5, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if m.current().cursor != 1 {
		t.Fatal("click should select the post")
	}
	for yy, i := range m.hits.side {
		if m.places[i].Title == "Local" {
			send(t, m, tea.MouseMsg{X: 3, Y: yy, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
		}
	}
	if m.places[m.placeIdx].Title != "Local" {
		t.Fatal("click in the sidebar should open the place")
	}
}

func TestSplitArgs(t *testing.T) {
	got, err := splitArgs(`post "hello world" --cw 'a b' x`)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"post", "hello world", "--cw", "a b", "x"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("%q", got)
	}
	if _, err := splitArgs(`"open`); err == nil {
		t.Fatal("unterminated quote accepted")
	}
}

func TestGoldenFeed(t *testing.T) {
	old := render.Now
	render.Now = func() time.Time { return time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC) }
	defer func() { render.Now = old }()
	m := newTestModel(t, 110, 22, false)
	m.cache = map[string][]string{}
	got := m.View()
	path := filepath.Join("testdata", "feed.golden")
	if *update {
		_ = os.MkdirAll("testdata", 0o755)
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test -update)", err)
	}
	if got != string(want) {
		t.Fatalf("view differs from %s:\n%s", path, got)
	}
}

func TestModerationPlace(t *testing.T) {
	m := newTestModelScopes(t, 150, 40, false, "read write admin:read admin:write")
	i := placeIndex(m, "Moderation")
	if i < 0 {
		t.Fatal("Moderation place missing for an admin token")
	}
	send(t, m, m.openPlace(i)())
	v := m.placeView()
	if len(v.entries) != 1 || v.entries[0].report == nil {
		t.Fatalf("reports not loaded: %d", len(v.entries))
	}
	if !strings.Contains(m.View(), "Report #77") {
		t.Fatal("report not drawn")
	}
	press(t, m, "R")
	if !m.placeView().entries[0].report.ActionTaken {
		t.Fatal("R should resolve the report")
	}
	press(t, m, "enter")
	if m.thread == nil || len(m.thread.entries) != 1 {
		t.Fatal("Enter should open the report")
	}
}

// TestComposerAsksBeforeThrowingTextAway: one stray Esc or ctrl+c must not
// lose a post.
func TestComposerAsksBeforeThrowingTextAway(t *testing.T) {
	m := newTestModel(t, 100, 30, false)
	send(t, m, key("n"))
	send(t, m, key("esc"))
	if m.composer != nil {
		t.Fatal("an empty composer should close at once")
	}
	for _, leave := range []tea.KeyMsg{key("esc"), {Type: tea.KeyCtrlC}} {
		send(t, m, key("n"))
		send(t, m, key("H"))
		_, cmd := m.Update(leave)
		if m.composer == nil || cmd != nil || !strings.Contains(m.composer.err, "not sent yet") {
			t.Fatalf("%s closed the composer with unsent text", leave)
		}
		send(t, m, key("i")) // goes on writing: the next Esc asks again
		send(t, m, leave)
		if m.composer == nil {
			t.Fatalf("%s: should ask again after more typing", leave)
		}
		send(t, m, key("esc"))
		if m.composer != nil {
			t.Fatal("the second time should close it")
		}
	}
}

func TestReplyInheritsTheStricterAudience(t *testing.T) {
	m := newTestModel(t, 100, 30, false)
	m.visibility = "private"
	send(t, m, key("r"))
	if m.composer == nil || m.composer.visibility != "private" {
		t.Fatalf("composer %+v", m.composer)
	}
}

func TestComposerKeepsADraft(t *testing.T) {
	m := newTestModel(t, 100, 30, false)
	ctrlD := tea.KeyMsg{Type: tea.KeyCtrlD}
	send(t, m, key("n"))
	if strings.Contains(m.View(), "ctrl+d") {
		t.Error("offers drafts although there are none here")
	}
	send(t, m, key("esc"))

	var kept []PostRequest
	saveErr, syncErr := errors.New("disk full"), error(nil)
	synced := 0
	m.opts.SaveDraft = func(acct *store.Account, r PostRequest) (string, error) {
		if acct.Name != "kenji@example.org" {
			t.Errorf("account %q", acct.Name)
		}
		if saveErr != nil {
			return "", saveErr
		}
		kept = append(kept, r)
		return "6f9619ff", nil
	}
	m.opts.SyncDrafts = func(context.Context, *api.Client, *store.Account) error { synced++; return syncErr }

	send(t, m, key("n"))
	send(t, m, ctrlD)
	if m.composer == nil || !strings.Contains(m.View(), "nothing to keep") {
		t.Fatal("kept an empty draft")
	}
	send(t, m, key("Later"))
	send(t, m, key("esc"))
	if !strings.Contains(m.composer.err, "ctrl+d keeps it as a draft") {
		t.Errorf("hint %q", m.composer.err)
	}
	send(t, m, ctrlD)
	if m.composer == nil || m.composer.text.Value() != "Later" || !strings.Contains(m.composer.err, "disk full") {
		t.Fatal("the text went although it could not be kept")
	}
	saveErr = nil
	_, cmd := m.Update(ctrlD)
	// on the disk and out of the way before anything goes over the network
	if m.composer != nil || len(kept) != 1 || kept[0].Text != "Later" || synced != 0 || !strings.Contains(m.View(), "Kept as draft 6f9619ff") {
		t.Fatalf("kept %+v, synced %d", kept, synced)
	}
	drive(t, m, cmd)
	if synced != 1 {
		t.Errorf("synced %d times", synced)
	}

	syncErr = errors.New("the server takes too long")
	send(t, m, key("n"))
	send(t, m, key("x"))
	send(t, m, ctrlD)
	if !strings.Contains(m.View(), "not synced: the server takes too long") {
		t.Errorf("no word about the sync that failed:\n%s", m.View())
	}
}
