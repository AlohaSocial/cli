// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"
)

// Edit is a change to a post. A nil field stays as it is.
type Edit struct {
	Text        *string
	SpoilerText *string
	// KeepsRest says that the server leaves fields alone that an edit does not
	// name (Aloha Social does). Mastodon removes them: attachments and the
	// poll with its votes have to be sent again to survive.
	KeepsRest bool
	// ReopenPoll allows editing a post whose poll has ended on a server where
	// that opens the poll again.
	ReopenPoll bool
}

// ErrPollReopens is returned when an edit would open a finished poll again.
var ErrPollReopens = errors.New("this server opens a finished poll again when its post is edited")

// minPoll is the shortest time Mastodon lets a poll run.
const minPoll = 5 * time.Minute

// EditStatus changes one of the viewer's posts and keeps everything the edit
// does not name.
func (c *Client) EditStatus(ctx context.Context, id string, e Edit) (*Response, *Status, error) {
	path := "/api/v1/statuses/" + url.PathEscape(id)
	var st Status
	if _, err := c.Get(ctx, path, nil, &st); err != nil {
		return nil, nil, err
	}
	text := ""
	if e.Text != nil {
		text = *e.Text
	} else {
		var src struct {
			Text string `json:"text"`
		}
		if _, err := c.Get(ctx, path+"/source", nil, &src); err != nil {
			return nil, nil, err
		}
		text = src.Text
	}
	cw := st.SpoilerText
	if e.SpoilerText != nil {
		cw = *e.SpoilerText
	}
	body := map[string]any{"status": text, "spoiler_text": cw, "sensitive": st.Sensitive}
	if st.Language != "" {
		body["language"] = st.Language
	}
	if !e.KeepsRest {
		if len(st.MediaAttachments) > 0 {
			ids := make([]string, len(st.MediaAttachments))
			for i, m := range st.MediaAttachments {
				ids[i] = string(m.ID)
			}
			body["media_ids"] = ids
		}
		if st.Poll != nil {
			left := time.Duration(0)
			if st.Poll.ExpiresAt != nil && !st.Poll.Expired {
				left = time.Until(*st.Poll.ExpiresAt)
			}
			if left <= 0 && !e.ReopenPoll {
				return nil, nil, ErrPollReopens
			}
			if left < minPoll {
				left = minPoll
			}
			body["poll"] = st.Poll.Resend(left)
		}
	}
	var out Status
	r, err := c.Send(ctx, http.MethodPut, path, body, &out)
	if err != nil {
		return nil, nil, err
	}
	return r, &out, nil
}

// Resend is the poll as a post request carries it, running for d. The same
// choices in the same order keep the votes on an edit.
func (p *Poll) Resend(d time.Duration) map[string]any {
	options := make([]string, len(p.Options))
	hidden := !p.Expired && len(p.Options) > 0
	for i, o := range p.Options {
		options[i] = o.Title
		hidden = hidden && o.VotesCount == nil
	}
	return map[string]any{"options": options, "multiple": p.Multiple, "expires_in": int(d.Seconds()), "hide_totals": hidden}
}

// StricterVisibility is the audience of a reply: the smaller of the one of the
// post it answers and the writer's own default.
func StricterVisibility(a, b string) string {
	rank := map[string]int{"public": 1, "unlisted": 2, "private": 3, "direct": 4}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

// DefaultVisibility is the viewer's default audience, or "" when the server
// does not say.
func (c *Client) DefaultVisibility(ctx context.Context) string {
	var prefs map[string]any
	if _, err := c.Get(ctx, "/api/v1/preferences", nil, &prefs); err != nil {
		return ""
	}
	v, _ := prefs["posting:default:visibility"].(string)
	return v
}
