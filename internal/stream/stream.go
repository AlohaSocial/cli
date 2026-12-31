// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

// Package stream delivers new posts and notifications as they arrive.
//
// Open connects to the server's Mastodon streaming WebSocket (the address in
// ServerInfo.Streaming, path /api/v1/streaming). Without a streaming address,
// and for as long as the connection cannot be made, it polls the matching REST
// timeline every 30 seconds (with backoff on errors), and says so through
// Options.Info. A lost connection is always tried again, and what was posted
// while it was down is fetched over REST, so nothing is missed or shown twice.
// Either way the caller gets one channel of Events, closed when ctx ends:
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
	// Feed is a narrowed timeline (Photos, Videos, Shorts). There is no
	// stream for one, so it is always polled.
	Feed = "feed"
)

// Source is what to follow.
type Source struct {
	Kind string // one of the constants above
	Tag  string // for Hashtag
	List string // for List

	// For Feed: the timeline's route and parameters, and what to keep of it
	// (nil: everything).
	Path   string
	Query  url.Values
	Filter func(*api.Status) bool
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
	// Redial is the wait before the first new attempt after the WebSocket is
	// lost (default 2 s); it doubles up to MaxBackoff.
	Redial time.Duration
	// PingInterval is how often to check that the other end is still there
	// (default 30 s). A connection can die without anyone being told, for
	// example while a laptop sleeps.
	PingInterval time.Duration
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
	if o.Redial <= 0 {
		o.Redial = 2 * time.Second
	}
	if o.PingInterval <= 0 {
		o.PingInterval = 30 * time.Second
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
	f := &follower{c: c, src: src, opt: opt, ch: make(chan Event, 16), seen: map[string]bool{}}
	go func() {
		defer close(f.ch)
		if opt.NoStreaming || info.Streaming == "" || src.Kind == Feed {
			if src.Kind == Feed {
				opt.Info("There are no live updates for this feed; checking every " + opt.PollInterval.String() + ".")
			} else if !opt.NoStreaming {
				opt.Info("This server offers no live updates; checking every " + opt.PollInterval.String() + ".")
			}
			f.poll(ctx, time.Time{})
			return
		}
		f.follow(ctx, info.Streaming)
	}()
	return f.ch, nil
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

// secureBase keeps the token off unencrypted lines: a server behind a TLS
// proxy that does not know about it advertises ws:// for its own address.
func secureBase(base string, server *url.URL) (string, error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	if server == nil || server.Scheme != "https" || (u.Scheme != "ws" && u.Scheme != "http") {
		return base, nil
	}
	if u.Hostname() != server.Hostname() {
		return "", errors.New("the streaming address is not encrypted")
	}
	u.Scheme, u.Host = "wss", server.Host
	return u.String(), nil
}

// follower follows one source. Both ways of getting news go through it, so
// that it knows what was delivered whichever way it came.
type follower struct {
	c   *api.Client
	src Source
	opt Options
	ch  chan Event

	// primed is set once what was there at the start is known.
	primed bool
	since  string
	// seen has every id already delivered (or present at the start). Some
	// servers paginate boosts by another key than the id they return, so
	// since_id alone can hand old entries back.
	seen  map[string]bool
	order []string

	nextPoll time.Time
	backoff  time.Duration
}

// remember notes an id and says whether it was new.
func (f *follower) remember(id string) bool {
	if id == "" {
		return true
	}
	if f.since == "" || idLess(f.since, id) {
		f.since = id
	}
	if f.seen[id] {
		return false
	}
	f.seen[id] = true
	f.order = append(f.order, id)
	if len(f.order) > 2000 {
		delete(f.seen, f.order[0])
		f.order = f.order[1:]
	}
	return true
}

func (f *follower) send(ctx context.Context, ev Event) bool {
	select {
	case f.ch <- ev:
		return true
	case <-ctx.Done():
		return false
	}
}

// follow keeps the WebSocket open, and polls while there is none.
func (f *follower) follow(ctx context.Context, base string) {
	// From here on nothing is missed, however long the first connection takes.
	_ = f.catchUp(ctx)
	f.nextPoll = time.Now().Add(f.opt.PollInterval)
	wait := f.opt.Redial
	polling := false // and the person was told so
	for {
		start := time.Now()
		worked, err := f.session(ctx, base, func() {
			if polling {
				f.opt.Info("Live updates are back.")
				polling = false
			}
		})
		if ctx.Err() != nil {
			return
		}
		if !worked && !polling {
			f.opt.Info("Live updates are not available (" + shortErr(err) + "); checking every " + f.opt.PollInterval.String() + " until they are.")
			polling = true
		}
		// A server that hangs up at once is not asked every two seconds.
		if worked && time.Since(start) > 30*time.Second {
			wait = f.opt.Redial
		}
		if !f.poll(ctx, time.Now().Add(wait)) {
			return
		}
		if wait *= 2; wait > f.opt.MaxBackoff {
			wait = f.opt.MaxBackoff
		}
	}
}

// session is one WebSocket connection, from dialling until it fails. worked
// says whether it was up; up is called at that moment.
func (f *follower) session(ctx context.Context, base string, up func()) (worked bool, err error) {
	if base, err = secureBase(base, f.c.Base); err != nil {
		return false, err
	}
	su, err := StreamURL(base, f.src)
	if err != nil {
		return false, err
	}
	hdr := http.Header{}
	if f.c.Auth != nil {
		h, err := f.c.Auth.Authorization(ctx)
		if err != nil {
			return false, err
		}
		if h != "" {
			hdr.Set("Authorization", h)
			// Mastodon also takes the token in the query and as the subprotocol;
			// the header is enough for every server we know, and keeps the
			// token out of access logs.
		}
	}
	dctx, cancel := context.WithTimeout(ctx, f.opt.DialTimeout)
	conn, _, err := websocket.Dial(dctx, su, &websocket.DialOptions{HTTPHeader: hdr, HTTPClient: f.c.HTTP})
	cancel()
	if err != nil {
		return false, err
	}
	defer conn.CloseNow()
	conn.SetReadLimit(4 << 20)
	// Whatever came between the last look and now. The connection is open
	// already, so nothing falls between the two; what comes both ways is
	// delivered once.
	known := f.primed
	if err := f.catchUp(ctx); err != nil && known {
		return false, err
	}
	up()

	ctx, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		tick := time.NewTicker(f.opt.PingInterval)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			pctx, cancel := context.WithTimeout(ctx, f.opt.PingInterval)
			err := conn.Ping(pctx)
			cancel()
			if err != nil {
				_ = conn.CloseNow() // ends the Read below
				return
			}
		}
	}()
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return true, err
		}
		ev, ok := decodeStreamMessage(data)
		if !ok {
			continue
		}
		// Only what the REST route also returns counts as delivered: the home
		// stream carries notifications too, which have ids of their own.
		if ev.Event == f.event() && !f.remember(ev.id()) {
			continue
		}
		if !f.send(ctx, ev) {
			return true, ctx.Err()
		}
	}
}

// event is the kind of event the REST route of the source stands for.
func (f *follower) event() string {
	if f.src.Kind == Notifications {
		return "notification"
	}
	return "update"
}

// id is the id of the post or notification of an event.
func (e Event) id() string {
	switch {
	case e.Status != nil:
		return string(e.Status.ID)
	case e.Notification != nil:
		return string(e.Notification.ID)
	}
	return e.ID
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
		if api.Unmarshal(payload, &st) != nil {
			return Event{}, false
		}
		ev.Status = &st
	case "notification":
		var n api.Notification
		if api.Unmarshal(payload, &n) != nil {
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
	case Feed:
		if src.Path == "" {
			return "", nil, errors.New("no feed given")
		}
		q := url.Values{}
		for k, v := range src.Query {
			q[k] = append([]string(nil), v...)
		}
		return src.Path, q, nil
	}
	return "", nil, fmt.Errorf("unknown stream %q", src.Kind)
}

// poll checks the REST route every PollInterval until the given time (forever
// when it is zero). It returns false when following is over: ctx has ended or
// the server refuses for good.
func (f *follower) poll(ctx context.Context, until time.Time) bool {
	if f.backoff == 0 {
		f.backoff = f.opt.PollInterval
	}
	for {
		next := f.nextPoll
		last := !until.IsZero() && until.Before(next)
		if last {
			next = until
		}
		if wait := time.Until(next); wait > 0 {
			select {
			case <-ctx.Done():
				return false
			case <-time.After(wait):
			}
		}
		if last {
			return ctx.Err() == nil
		}
		err := f.catchUp(ctx)
		if ctx.Err() != nil {
			return false
		}
		if err == nil {
			f.backoff = f.opt.PollInterval
		} else {
			if !f.send(ctx, Event{Event: "error", Err: err}) {
				return false
			}
			if api.IsStatus(err, http.StatusUnauthorized) || api.IsStatus(err, http.StatusNotFound) {
				return false
			}
			if f.backoff *= 2; f.backoff > f.opt.MaxBackoff {
				f.backoff = f.opt.MaxBackoff
			}
		}
		f.nextPoll = time.Now().Add(f.backoff)
	}
}

// catchUpPages bounds how far back one look goes: 40 entries a page.
const catchUpPages = 10

// catchUp fetches everything newer than what is known and delivers it, oldest
// first. The first time it only notes what is there. After an error nothing
// has been delivered, and the next call covers the same stretch again.
func (f *follower) catchUp(ctx context.Context) error {
	path, q, _ := restPath(f.src)
	q.Set("limit", "40")
	if f.since != "" {
		q.Set("since_id", f.since)
	}
	type item struct {
		id  string
		raw json.RawMessage
	}
	var items []item
	have := map[string]bool{}
	for page := 0; page < catchUpPages; page++ {
		var raws []json.RawMessage
		res, err := f.c.Get(ctx, path, q, &raws)
		if err != nil {
			return err
		}
		fresh := false
		for _, r := range raws {
			var probe struct {
				ID api.ID `json:"id"`
			}
			if json.Unmarshal(r, &probe) != nil || probe.ID == "" || have[string(probe.ID)] {
				continue
			}
			have[string(probe.ID)] = true
			items = append(items, item{string(probe.ID), r})
			fresh = fresh || !f.seen[string(probe.ID)]
		}
		// The answer has the newest entries. When more were posted than fit on
		// a page, the older ones are on the next.
		older := maxID(res.Next())
		if !f.primed || !fresh || older == "" {
			break
		}
		q.Set("max_id", older)
	}
	sort.SliceStable(items, func(i, j int) bool { return idLess(items[i].id, items[j].id) })
	primed := f.primed
	f.primed = true
	for _, it := range items {
		if !f.remember(it.id) || !primed {
			continue
		}
		ev, ok := makeEvent(f.event(), it.raw)
		if !ok || f.src.Filter != nil && ev.Status != nil && !f.src.Filter(ev.Status) {
			continue
		}
		if !f.send(ctx, ev) {
			return ctx.Err()
		}
	}
	return nil
}

// maxID takes the max_id out of a "next page" link.
func maxID(next string) string {
	u, err := url.Parse(next)
	if err != nil {
		return ""
	}
	return u.Query().Get("max_id")
}

// idLess compares Mastodon ids: numeric strings by length, then lexically.
func idLess(a, b string) bool {
	if len(a) != len(b) {
		return len(a) < len(b)
	}
	return a < b
}
