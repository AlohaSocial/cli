// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

// Package tui is the full-screen terminal client (`aloha tui`).
package tui

import (
	"context"
	"net/url"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/store"
)

// PostRequest is what the composer sends.
type PostRequest struct {
	Text        string
	SpoilerText string
	Visibility  string
	InReplyTo   string
	Quote       string
	Media       []string
}

// Options wires the TUI to the rest of the CLI. The tui package does not
// import the cli package; the cli package fills these in.
type Options struct {
	Client  *api.Client
	Account *store.Account
	// Accounts are the names of all signed-in accounts, for the switcher.
	Accounts []string
	// Switch signs into another account (by name).
	Switch func(ctx context.Context, name string) (*api.Client, *store.Account, error)
	// Post publishes a new post (uploading local media first).
	Post func(ctx context.Context, c *api.Client, r PostRequest) (*api.Status, error)
	// SaveDraft keeps an unsent post on this machine and returns a short name
	// for it. nil means that there are no drafts here.
	SaveDraft func(acct *store.Account, r PostRequest) (string, error)
	// SyncDrafts passes kept drafts on to the other devices of the account,
	// when it is set up for that. It runs in the background.
	SyncDrafts func(ctx context.Context, c *api.Client, acct *store.Account) error
	// Open hands a URL to the system browser or viewer.
	Open func(url string) error
	// RunCLI runs `aloha ARGS…` for the account and returns its output.
	RunCLI func(ctx context.Context, account string, args []string) (string, error)
	// Editor is the editor command ("" = $VISUAL, $EDITOR, vi).
	Editor string
	Plain  bool
	Mouse  bool
	// Live delivers new posts for the open feed. nil means polling every minute.
	Live Live
	// UnreadEvery is how often the Activities count is refreshed (default 60 s).
	UnreadEvery time.Duration
}

// LiveMsg carries new posts for the open feed, newest first.
type LiveMsg struct {
	PlaceKey string
	Statuses []api.Status
	Err      error

	gen int
}

// Live supplies new posts for the open feed. The default polls; a streaming
// source can implement it instead.
//
// Watch returns a command that waits for the next batch of posts newer than
// newestID in place and returns it as a LiveMsg (or nil when ctx ends). The
// model calls Watch again after each message, so a streaming implementation
// returns as soon as an event arrives, and a polling one after its interval.
type Live interface {
	Watch(ctx context.Context, c *api.Client, p Place, newestID string) tea.Cmd
}

// PollLive is the default Live: it asks the server every Interval.
type PollLive struct{ Interval time.Duration }

// Watch implements Live.
func (p PollLive) Watch(ctx context.Context, c *api.Client, pl Place, newestID string) tea.Cmd {
	interval := p.Interval
	if interval <= 0 {
		interval = time.Minute
	}
	return func() tea.Msg {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(interval):
		}
		if newestID == "" {
			return LiveMsg{PlaceKey: pl.Key()}
		}
		q := url.Values{}
		for k, v := range pl.Query {
			q[k] = v
		}
		q.Set("since_id", newestID)
		q.Set("limit", "40")
		rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		var sts []api.Status
		_, err := c.Get(rctx, pl.Path, q, &sts)
		if pl.Filter != nil {
			var keep []api.Status
			for i := range sts {
				if pl.Filter(&sts[i]) {
					keep = append(keep, sts[i])
				}
			}
			sts = keep
		}
		shown := sts[:0]
		for i := range sts {
			if !sts[i].HiddenIn(pl.FilterContext()) {
				shown = append(shown, sts[i])
			}
		}
		return LiveMsg{PlaceKey: pl.Key(), Statuses: shown, Err: err}
	}
}
