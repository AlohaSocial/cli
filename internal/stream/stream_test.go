// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package stream

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/alohasocial/cli/internal/api"
)

// fakeTimeline answers /api/v1/timelines/home with ids above since_id.
type fakeTimeline struct {
	mu    sync.Mutex
	ids   []int
	seen  []string
	fails int
}

func (f *fakeTimeline) add(id int) {
	f.mu.Lock()
	f.ids = append(f.ids, id)
	f.mu.Unlock()
}

func (f *fakeTimeline) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seen = append(f.seen, r.URL.RawQuery)
	if f.fails > 0 {
		f.fails--
		http.Error(w, `{"error":"busy"}`, http.StatusServiceUnavailable)
		return
	}
	since, _ := strconv.Atoi(r.URL.Query().Get("since_id"))
	var out []string
	for i := len(f.ids) - 1; i >= 0; i-- { // newest first
		if f.ids[i] > since {
			out = append(out, fmt.Sprintf(`{"id":"%d","content":"post %d","account":{"id":"1","acct":"a"}}`, f.ids[i], f.ids[i]))
		}
	}
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprint(w, "["+strings.Join(out, ",")+"]")
}

func collect(t *testing.T, ch <-chan Event, n int) []Event {
	t.Helper()
	var out []Event
	deadline := time.After(3 * time.Second)
	for len(out) < n {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatalf("channel closed after %d events", len(out))
			}
			out = append(out, ev)
		case <-deadline:
			t.Fatalf("got %d events, want %d", len(out), n)
		}
	}
	return out
}

func TestPollingEmitsOnlyNewPostsOldestFirst(t *testing.T) {
	ft := &fakeTimeline{ids: []int{1, 2, 3}}
	srv := httptest.NewServer(ft)
	defer srv.Close()
	c, _ := api.New(srv.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var infos []string
	ch, err := Open(ctx, c, api.ServerInfo{}, Source{Kind: Home}, Options{
		PollInterval: 20 * time.Millisecond, Info: func(s string) { infos = append(infos, s) },
	})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	ft.add(4)
	ft.add(5)
	evs := collect(t, ch, 2)
	if evs[0].Status == nil || evs[0].Status.ID != "4" || evs[1].Status.ID != "5" {
		t.Fatalf("got %+v", evs)
	}
	if evs[0].Event != "update" {
		t.Fatalf("event %q", evs[0].Event)
	}
	if len(infos) != 1 || !strings.Contains(infos[0], "no live updates") {
		t.Fatalf("info lines: %q", infos)
	}
}

func TestPollingFallbackWhenStreamingUnreachable(t *testing.T) {
	ft := &fakeTimeline{ids: []int{10}}
	srv := httptest.NewServer(ft)
	defer srv.Close()
	c, _ := api.New(srv.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	var infos []string
	start := time.Now()
	ch, err := Open(ctx, c, api.ServerInfo{Streaming: "wss://127.0.0.1:1"}, Source{Kind: Home}, Options{
		PollInterval: 20 * time.Millisecond,
		Info:         func(s string) { mu.Lock(); infos = append(infos, s); mu.Unlock() },
	})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond)
	ft.add(11)
	evs := collect(t, ch, 1)
	if evs[0].Status.ID != "11" {
		t.Fatalf("got %+v", evs[0])
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("fallback too slow: %s", time.Since(start))
	}
	mu.Lock()
	defer mu.Unlock()
	if len(infos) != 1 || !strings.Contains(infos[0], "not available") {
		t.Fatalf("info lines: %q", infos)
	}
}

func TestPollingBacksOffAndReportsErrors(t *testing.T) {
	ft := &fakeTimeline{ids: []int{1}, fails: 1}
	srv := httptest.NewServer(ft)
	defer srv.Close()
	c, _ := api.New(srv.URL)
	c.Sleep = func(time.Duration) {}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, _ := Open(ctx, c, api.ServerInfo{}, Source{Kind: Home}, Options{PollInterval: 10 * time.Millisecond, NoStreaming: true})
	evs := collect(t, ch, 1)
	if evs[0].Event != "error" || evs[0].Err == nil {
		t.Fatalf("want an error event, got %+v", evs[0])
	}
	if line := string(evs[0].NDJSON()); !strings.Contains(line, `"event":"error"`) || !strings.Contains(line, `"error":`) {
		t.Fatalf("NDJSON: %s", line)
	}
	time.Sleep(80 * time.Millisecond)
	ft.add(2)
	evs = collect(t, ch, 1)
	if evs[0].Status == nil || evs[0].Status.ID != "2" {
		t.Fatalf("after recovery got %+v", evs[0])
	}
}

func TestWebSocketEventsAndNDJSON(t *testing.T) {
	var gotAuth, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/streaming") {
			fmt.Fprint(w, "[]")
			return
		}
		gotAuth = r.Header.Get("Authorization")
		gotQuery = r.URL.RawQuery
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		inner, _ := json.Marshal(`{"id":"77","content":"<p>hi</p>","account":{"id":"1","acct":"maya"}}`)
		msgs := []string{
			`{"stream":["user"],"event":"update","payload":` + string(inner) + `}`,
			`{"stream":["user"],"event":"delete","payload":"77"}`,
			`not json`,
		}
		for _, m := range msgs {
			_ = conn.Write(r.Context(), websocket.MessageText, []byte(m))
		}
		<-r.Context().Done()
	}))
	defer srv.Close()
	c, _ := api.New(srv.URL)
	c.Auth = staticAuth("Bearer secret")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := Open(ctx, c, api.ServerInfo{Streaming: srv.URL}, Source{Kind: Hashtag, Tag: "aloha"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	evs := collect(t, ch, 2)
	if evs[0].Event != "update" || evs[0].Status == nil || evs[0].Status.ID != "77" {
		t.Fatalf("update: %+v", evs[0])
	}
	var line map[string]any
	if err := json.Unmarshal(evs[0].NDJSON(), &line); err != nil {
		t.Fatal(err)
	}
	payload, _ := line["payload"].(map[string]any)
	if line["event"] != "update" || payload["id"] != "77" {
		t.Fatalf("NDJSON payload should be the decoded object: %s", evs[0].NDJSON())
	}
	if evs[1].Event != "delete" || evs[1].ID != "77" {
		t.Fatalf("delete: %+v", evs[1])
	}
	if gotAuth != "Bearer secret" {
		t.Fatalf("auth header %q", gotAuth)
	}
	if !strings.Contains(gotQuery, "stream=hashtag") || !strings.Contains(gotQuery, "tag=aloha") {
		t.Fatalf("query %q", gotQuery)
	}
}

func TestStreamURL(t *testing.T) {
	cases := map[string]string{
		"wss://social.example":                   "wss://social.example/api/v1/streaming?stream=user",
		"https://social.example/":                "wss://social.example/api/v1/streaming?stream=user",
		"http://localhost:8130/api/v1/streaming": "ws://localhost:8130/api/v1/streaming?stream=user",
	}
	for in, want := range cases {
		got, err := StreamURL(in, Source{Kind: Home})
		if err != nil || got != want {
			t.Errorf("StreamURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := StreamURL("ftp://x", Source{Kind: Home}); err == nil {
		t.Error("ftp should be refused")
	}
}

type staticAuth string

func (s staticAuth) Authorization(context.Context) (string, error) { return string(s), nil }
func (s staticAuth) Refresh(context.Context, string) (bool, error) { return false, nil }

// A server that answers since_id with old entries (as boosts can come back)
// must not make them reappear.
func TestPollingSkipsEntriesSeenBefore(t *testing.T) {
	var mu sync.Mutex
	extra := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		old := `{"id":"5","content":"old boost","account":{"id":"1","acct":"a"}}`
		if r.URL.Query().Get("since_id") == "" {
			fmt.Fprint(w, `[{"id":"9","content":"x","account":{"id":"1","acct":"a"}},`+old+`]`)
			return
		}
		fmt.Fprint(w, "["+extra+old+"]")
	}))
	defer srv.Close()
	c, _ := api.New(srv.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, _ := Open(ctx, c, api.ServerInfo{}, Source{Kind: Home}, Options{PollInterval: 10 * time.Millisecond, NoStreaming: true})
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	extra = `{"id":"10","content":"new","account":{"id":"1","acct":"a"}},`
	mu.Unlock()
	evs := collect(t, ch, 1)
	if evs[0].Status.ID != "10" {
		t.Fatalf("got %s, want only the new post", evs[0].Status.ID)
	}
	select {
	case ev := <-ch:
		t.Fatalf("unexpected second event %+v", ev.Status)
	case <-time.After(60 * time.Millisecond):
	}
}

func TestPollingNotifications(t *testing.T) {
	var mu sync.Mutex
	items := `{"id":"1","type":"follow","account":{"id":"2","acct":"jonas"}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/notifications" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		fmt.Fprint(w, "["+items+"]")
	}))
	defer srv.Close()
	c, _ := api.New(srv.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, _ := Open(ctx, c, api.ServerInfo{}, Source{Kind: Notifications}, Options{PollInterval: 10 * time.Millisecond, NoStreaming: true})
	time.Sleep(40 * time.Millisecond)
	mu.Lock()
	items = `{"id":"2","type":"favourite","account":{"id":"3","acct":"aiko"},"status":{"id":"9","content":"x","account":{"id":"1","acct":"me"}}},` + items
	mu.Unlock()
	evs := collect(t, ch, 1)
	if evs[0].Event != "notification" || evs[0].Notification == nil || evs[0].Notification.Type != "favourite" {
		t.Fatalf("got %+v", evs[0])
	}
	if !strings.Contains(string(evs[0].NDJSON()), `"event":"notification"`) {
		t.Fatalf("NDJSON %s", evs[0].NDJSON())
	}
}

// livePlace is a server with a timeline, page by page, and a WebSocket that
// can be cut.
type livePlace struct {
	mu     sync.Mutex
	ids    []int
	conns  []*websocket.Conn
	refuse bool
	deaf   bool // accept the connection, then never read or answer
	dials  int
}

func (l *livePlace) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/streaming") {
		l.mu.Lock()
		l.dials++
		refuse, deaf := l.refuse, l.deaf
		l.mu.Unlock()
		if refuse {
			http.Error(w, "no", http.StatusBadGateway)
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		l.mu.Lock()
		l.conns = append(l.conns, conn)
		l.mu.Unlock()
		if deaf {
			time.Sleep(3 * time.Second)
			return
		}
		for {
			if _, _, err := conn.Read(context.Background()); err != nil {
				return
			}
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	q := r.URL.Query()
	since, _ := strconv.Atoi(q.Get("since_id"))
	max, _ := strconv.Atoi(q.Get("max_id"))
	var out []string
	last := 0
	for i := len(l.ids) - 1; i >= 0 && len(out) < 40; i-- {
		if id := l.ids[i]; id > since && (max == 0 || id < max) {
			out = append(out, fmt.Sprintf(`{"id":"%d","content":"x","account":{"id":"1","acct":"a"}}`, id))
			last = id
		}
	}
	if len(out) == 40 {
		w.Header().Set("Link", fmt.Sprintf(`<http://%s%s?max_id=%d>; rel="next"`, r.Host, r.URL.Path, last))
	}
	fmt.Fprint(w, "["+strings.Join(out, ",")+"]")
}

// post adds a post to the timeline, and says it on the live connection if told to.
func (l *livePlace) post(id int, live bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ids = append(l.ids, id)
	if live {
		inner, _ := json.Marshal(fmt.Sprintf(`{"id":"%d","content":"x","account":{"id":"1","acct":"a"}}`, id))
		_ = l.conns[len(l.conns)-1].Write(context.Background(), websocket.MessageText, []byte(`{"event":"update","payload":`+string(inner)+`}`))
	}
}

func (l *livePlace) set(f func()) { l.mu.Lock(); f(); l.mu.Unlock() }

func (l *livePlace) waitFor(t *testing.T, conns int) {
	t.Helper()
	for i := 0; i < 300; i++ {
		l.mu.Lock()
		n := len(l.conns)
		l.mu.Unlock()
		if n >= conns {
			time.Sleep(30 * time.Millisecond)
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no connection %d", conns)
}

func openLive(t *testing.T, l *livePlace, opt Options) <-chan Event {
	t.Helper()
	srv := httptest.NewServer(l)
	c, _ := api.New(srv.URL)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		l.set(func() {
			for _, c := range l.conns {
				_ = c.CloseNow()
			}
		})
		srv.Close()
	})
	ch, err := Open(ctx, c, api.ServerInfo{Streaming: srv.URL}, Source{Kind: Home}, opt)
	if err != nil {
		t.Fatal(err)
	}
	return ch
}

func wantIDs(t *testing.T, ch <-chan Event, from, to int) {
	t.Helper()
	for i, ev := range collect(t, ch, to-from+1) {
		if ev.Status == nil || string(ev.Status.ID) != strconv.Itoa(from+i) {
			t.Fatalf("event %d: %+v, want post %d", i, ev, from+i)
		}
	}
	select {
	case ev := <-ch:
		t.Fatalf("one too many: %+v", ev)
	case <-time.After(40 * time.Millisecond):
	}
}

func TestReconnectFetchesWhatWasMissed(t *testing.T) {
	l := &livePlace{ids: []int{100}}
	ch := openLive(t, l, Options{Redial: 10 * time.Millisecond, MaxBackoff: 20 * time.Millisecond})
	next := 101
	// more often than the five times it used to try
	for round := 1; round <= 8; round++ {
		l.waitFor(t, round)
		l.post(next, true)
		wantIDs(t, ch, next, next)
		l.post(next+1, false) // posted while the line is down
		l.set(func() { _ = l.conns[len(l.conns)-1].CloseNow() })
		wantIDs(t, ch, next+1, next+1)
		next += 2
	}
}

func TestMissedPostsBeyondOnePage(t *testing.T) {
	l := &livePlace{ids: []int{100}}
	ch := openLive(t, l, Options{Redial: 10 * time.Millisecond})
	l.waitFor(t, 1)
	for id := 101; id <= 200; id++ {
		l.post(id, false)
	}
	l.set(func() { _ = l.conns[0].CloseNow() })
	wantIDs(t, ch, 101, 200)
}

func TestLiveUpdatesComeBackAfterPolling(t *testing.T) {
	l := &livePlace{ids: []int{1}, refuse: true}
	var mu sync.Mutex
	var infos []string
	ch := openLive(t, l, Options{Redial: 20 * time.Millisecond, MaxBackoff: 40 * time.Millisecond, PollInterval: 15 * time.Millisecond,
		Info: func(s string) { mu.Lock(); infos = append(infos, s); mu.Unlock() }})
	time.Sleep(60 * time.Millisecond)
	l.post(2, false)
	wantIDs(t, ch, 2, 2) // by polling
	l.set(func() { l.refuse = false })
	l.waitFor(t, 1)
	l.post(3, true)
	wantIDs(t, ch, 3, 3)
	mu.Lock()
	defer mu.Unlock()
	if len(infos) != 2 || !strings.Contains(infos[0], "not available") || !strings.Contains(infos[1], "back") {
		t.Fatalf("info lines: %q", infos)
	}
}

// TestDeadConnectionIsNoticed: the other end is gone without a word.
func TestDeadConnectionIsNoticed(t *testing.T) {
	l := &livePlace{ids: []int{1}, deaf: true}
	ch := openLive(t, l, Options{Redial: 10 * time.Millisecond, PingInterval: 40 * time.Millisecond})
	l.waitFor(t, 1)
	l.set(func() { l.deaf = false })
	l.post(2, false)
	wantIDs(t, ch, 2, 2)
	l.waitFor(t, 2)
}

func TestStreamStaysEncrypted(t *testing.T) {
	server, _ := url.Parse("https://social.example:8443")
	for in, want := range map[string]string{
		"ws://social.example/x":       "wss://social.example:8443/x",
		"wss://stream.example":        "wss://stream.example",
		"ws://stream.example":         "",
		"http://social.example/s?a=1": "wss://social.example:8443/s?a=1",
	} {
		got, err := secureBase(in, server)
		if got != want || (err != nil) != (want == "") {
			t.Errorf("secureBase(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	plain, _ := url.Parse("http://localhost:8130")
	if got, err := secureBase("ws://localhost:8130", plain); err != nil || got != "ws://localhost:8130" {
		t.Errorf("a local test server: %q %v", got, err)
	}
}
