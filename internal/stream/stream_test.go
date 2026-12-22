// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package stream

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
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
