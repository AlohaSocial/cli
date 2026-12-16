// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

// Package stream delivers new posts and notifications as they arrive.
//
// Open connects to the server's Mastodon streaming WebSocket (the address in
// ServerInfo.Streaming, path /api/v1/streaming). When the server advertises no
// streaming address, or the connection cannot be made, it falls back to
// polling the matching REST timeline every 30 seconds (with backoff on
// errors), and reports that once through Options.Info. Either way the caller
// gets one channel of Events, closed when ctx ends:
//
//	events, err := stream.Open(ctx, client, acct.Info, stream.Source{Kind: stream.Home}, stream.Options{})
//	for ev := range events {
//		switch ev.Event {
//		case "update":       // ev.Status
//		case "notification": // ev.Notification
//		case "delete":       // ev.ID
//		case "error":        // ev.Err (polling continues)
//		}
//	}
//
// Polling emits only what is newer than the moment it started, oldest first.
package stream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/alohasocial/cli/internal/api"
)

// Stream kinds, as Mastodon names them.
const (
	Home          = "user"
	Notifications = "user:notification"
	Local         = "public:local"
	Public        = "public"
	Hashtag       = "hashtag"
	List          = "list"
)

// Source is what to follow.
type Source struct {
	Kind string // one of the constants above
	Tag  string // for Hashtag
	List string // for List
}

// Event is one thing that happened.
type Event struct {
	Event   string          `json:"event"` // update, notification, delete, status.update, error
	Payload json.RawMessage `json:"payload,omitempty"`

	Status       *api.Status       `json:"-"`
	Notification *api.Notification `json:"-"`
	ID           string            `json:"-"` // for delete
	Err          error             `json:"-"`
}

// NDJSON is the event as one line of JSON (without the newline).
func (e Event) NDJSON() []byte {
	out := struct {
		Event   string          `json:"event"`
		Payload json.RawMessage `json:"payload,omitempty"`
		Error   string          `json:"error,omitempty"`
	}{Event: e.Event, Payload: e.Payload}
	if e.Err != nil {
		out.Error = e.Err.Error()
	}
	b, _ := json.Marshal(out)
	return b
}

// Options tune Open.
type Options struct {
	// PollInterval is the polling period (default 30 s).
	PollInterval time.Duration
	// MaxBackoff caps the wait after errors (default 5 min).
	MaxBackoff time.Duration
	// NoStreaming skips the WebSocket and polls at once.
	NoStreaming bool
	// Info receives one-line notes ("live updates unavailable; polling").
	Info func(string)
	// DialTimeout for the WebSocket handshake (default 5 s).
	DialTimeout time.Duration
}

func (o *Options) defaults() {
	if o.PollInterval <= 0 {
		o.PollInterval = 30 * time.Second
	}
	if o.MaxBackoff <= 0 {
		o.MaxBackoff = 5 * time.Minute
	}
	if o.DialTimeout <= 0 {
		o.DialTimeout = 5 * time.Second
	}
	if o.Info == nil {
		o.Info = func(string) {}
	}
}

// Open starts following src. The channel closes when ctx is done.
func Open(ctx context.Context, c *api.Client, info api.ServerInfo, src Source, opt Options) (<-chan Event, error) {
	opt.defaults()
	if _, _, err := restPath(src); err != nil {
		return nil, err
	}
	ch := make(chan Event, 16)
	go func() {
		defer close(ch)
		if !opt.NoStreaming && info.Streaming != "" {
			err := runWebSocket(ctx, c, info.Streaming, src, opt, ch)
			if ctx.Err() != nil {
				return
			}
			opt.Info("Live updates are not available (" + shortErr(err) + "); checking every " + opt.PollInterval.String() + " instead.")
		} else if !opt.NoStreaming {
			opt.Info("This server offers no live updates; checking every " + opt.PollInterval.String() + ".")
		}
		poll(ctx, c, src, opt, ch)
	}()
	return ch, nil
}

func shortErr(err error) string {
	if err == nil {
		return "connection closed"
	}
	s := err.Error()
	if i := strings.LastIndex(s, ": "); i >= 0 && len(s)-i < 80 {
		s = s[i+2:]
	}
	return s
}

// StreamURL builds the WebSocket address for src.
func StreamURL(base string, src Source) (string, error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	case "ws", "wss":
	default:
		return "", fmt.Errorf("unusable streaming address %q", base)
	}
	if !strings.HasSuffix(u.Path, "/api/v1/streaming") {
		u.Path = strings.TrimRight(u.Path, "/") + "/api/v1/streaming"
	}
	q := u.Query()
	q.Set("stream", src.Kind)
	if src.Kind == Hashtag {
		q.Set("tag", src.Tag)
	}
	if src.Kind == List {
		q.Set("list", src.List)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// runWebSocket reads the stream until it fails. It returns the error that
// made it give up; reconnects once after a connection that had worked.
func runWebSocket(ctx context.Context, c *api.Client, base string, src Source, opt Options, ch chan<- Event) error {
	worked := false
	for attempt := 0; ; attempt++ {
		err := dialAndRead(ctx, c, base, src, opt, ch, &worked)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !worked || attempt >= 5 {
			return err
		}
		// it had worked: try again after a short pause
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(attempt+1) * 2 * time.Second):
		}
	}
}

func dialAndRead(ctx context.Context, c *api.Client, base string, src Source, opt Options, ch chan<- Event, worked *bool) error {
	su, err := StreamURL(base, src)
	if err != nil {
		return err
	}
	hdr := http.Header{}
	if c.Auth != nil {
		h, err := c.Auth.Authorization(ctx)
		if err != nil {
			return err
		}
		if h != "" {
			hdr.Set("Authorization", h)
			// Mastodon also takes the token in the query and as the subprotocol;
			// the header is enough for every server we know, and keeps the
			// token out of access logs.
		}
	}
	dctx, cancel := context.WithTimeout(ctx, opt.DialTimeout)
	conn, _, err := websocket.Dial(dctx, su, &websocket.DialOptions{HTTPHeader: hdr, HTTPClient: c.HTTP})
	cancel()
	if err != nil {
		return err
	}
	defer conn.CloseNow()
	conn.SetReadLimit(4 << 20)
	*worked = true
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		ev, ok := decodeStreamMessage(data)
		if !ok {
			continue
		}
		select {
		case ch <- ev:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// decodeStreamMessage reads Mastodon's {"stream":[…],"event":"update","payload":"<json string>"}.
func decodeStreamMessage(data []byte) (Event, bool) {
	var msg struct {
		Event   string          `json:"event"`
		Payload json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(data, &msg); err != nil || msg.Event == "" {
		return Event{}, false
	}
	payload := msg.Payload
	var s string
	if len(payload) > 0 && payload[0] == '"' && json.Unmarshal(payload, &s) == nil {
		if msg.Event == "delete" {
			b, _ := json.Marshal(s)
			return Event{Event: "delete", Payload: b, ID: s}, true
		}
		payload = json.RawMessage(s)
	}
	return makeEvent(msg.Event, payload)
}

func makeEvent(event string, payload json.RawMessage) (Event, bool) {
	ev := Event{Event: event, Payload: payload}
	switch event {
	case "update", "status.update":
		var st api.Status
		if json.Unmarshal(payload, &st) != nil {
			return Event{}, false
		}
		ev.Status = &st
	case "notification":
		var n api.Notification
		if json.Unmarshal(payload, &n) != nil {
			return Event{}, false
		}
		ev.Notification = &n
	case "delete":
		var id string
		_ = json.Unmarshal(payload, &id)
		ev.ID = id
	default:
		// filters_changed, announcement, conversation …: passed on as they are
	}
	return ev, true
}

// restPath is the REST route polling uses for src.
func restPath(src Source) (string, url.Values, error) {
	switch src.Kind {
	case Home:
		return "/api/v1/timelines/home", url.Values{}, nil
	case Notifications:
		return "/api/v1/notifications", url.Values{}, nil
	case Local:
		return "/api/v1/timelines/public", url.Values{"local": {"true"}}, nil
	case Public:
		return "/api/v1/timelines/public", url.Values{}, nil
	case Hashtag:
		if src.Tag == "" {
			return "", nil, errors.New("no tag given")
		}
		return "/api/v1/timelines/tag/" + url.PathEscape(strings.TrimPrefix(src.Tag, "#")), url.Values{}, nil
	case List:
		if src.List == "" {
			return "", nil, errors.New("no list given")
		}
		return "/api/v1/timelines/list/" + url.PathEscape(src.List), url.Values{}, nil
	}
	return "", nil, fmt.Errorf("unknown stream %q", src.Kind)
}

// poll asks the REST route for anything newer than the last seen id.
func poll(ctx context.Context, c *api.Client, src Source, opt Options, ch chan<- Event) {
	path, base, _ := restPath(src)
	event := "update"
	if src.Kind == Notifications {
		event = "notification"
	}
	since := ""
	primed := false
	// Every id already delivered (or present when polling started). Some
	// servers paginate boosts by another key than the id they return, so
	// since_id alone can hand old entries back.
	seen := map[string]bool{}
	var order []string
	remember := func(id string) {
		if seen[id] {
			return
		}
		seen[id] = true
		order = append(order, id)
		if len(order) > 2000 {
			delete(seen, order[0])
			order = order[1:]
		}
	}
	wait := time.Duration(0)
	backoff := opt.PollInterval
	for {
		if wait > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
		q := url.Values{}
		for k, v := range base {
			q[k] = v
		}
		q.Set("limit", "40")
		if since != "" {
			q.Set("since_id", since)
		}
		var raws []json.RawMessage
		_, err := c.Get(ctx, path, q, &raws)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			select {
			case ch <- Event{Event: "error", Err: err}:
			case <-ctx.Done():
				return
			}
			if api.IsStatus(err, http.StatusUnauthorized) || api.IsStatus(err, http.StatusNotFound) {
				return
			}
			backoff *= 2
			if backoff > opt.MaxBackoff {
				backoff = opt.MaxBackoff
			}
			wait = backoff
			continue
		}
		backoff = opt.PollInterval
		wait = opt.PollInterval
		type item struct {
			id  string
			raw json.RawMessage
		}
		var items []item
		for _, r := range raws {
			var probe struct {
				ID api.ID `json:"id"`
			}
			if json.Unmarshal(r, &probe) == nil && probe.ID != "" {
				items = append(items, item{string(probe.ID), r})
			}
		}
		// newest id first in the answer; emit oldest first
		sort.SliceStable(items, func(i, j int) bool { return idLess(items[i].id, items[j].id) })
		if len(items) > 0 {
			newest := items[len(items)-1].id
			if since == "" || idLess(since, newest) {
				since = newest
			}
		}
		if !primed {
			primed = true
			for _, it := range items {
				remember(it.id)
			}
			continue
		}
		for _, it := range items {
			if seen[it.id] {
				continue
			}
			remember(it.id)
			ev, ok := makeEvent(event, it.raw)
			if !ok {
				continue
			}
			select {
			case ch <- ev:
			case <-ctx.Done():
				return
			}
		}
	}
}

// idLess compares Mastodon ids: numeric strings by length, then lexically.
func idLess(a, b string) bool {
	if len(a) != len(b) {
		return len(a) < len(b)
	}
	return a < b
}
