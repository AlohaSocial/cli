// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/alohasocial/cli/internal/api"
)

// entry is one selectable row of a list view.
type entry struct {
	status  *api.Status
	notif   *api.Notification
	conv    *api.Conversation
	tag     *api.Tag
	account *api.Account
	report  *api.AdminReport
	depth   int    // indentation in a thread
	focus   bool   // the post a thread was opened on
	filter  string // the context the viewer's filters apply in
}

// post is the post an entry is about, if any.
func (e entry) post() *api.Status {
	switch {
	case e.status != nil:
		return e.status
	case e.notif != nil:
		return e.notif.Status
	case e.conv != nil:
		return e.conv.LastStatus
	}
	return nil
}

func (e entry) key() string {
	switch {
	case e.status != nil:
		return "s" + string(e.status.ID)
	case e.notif != nil:
		return "n" + string(e.notif.ID)
	case e.conv != nil:
		return "c" + string(e.conv.ID)
	case e.tag != nil:
		return "t" + e.tag.Name
	case e.account != nil:
		return "a" + string(e.account.ID)
	case e.report != nil:
		return "r" + string(e.report.ID)
	}
	return ""
}

// Messages produced by commands.
type (
	loadedMsg struct {
		viewID   int
		entries  []entry
		next     string
		appendTo bool
		err      error
	}
	extrasMsg struct {
		visibility string // the viewer's default audience
		lists      []api.List
		tags       []api.Tag
		moderation bool
	}
	unreadMsg struct {
		count int
		err   error
	}
	unreadTickMsg struct{}
	statusMsg     struct {
		st    *api.Status
		toast string
		err   error
	}
	reportMsg struct {
		r     *api.AdminReport
		toast string
		err   error
	}
	toastMsg struct {
		text string
		err  error
	}
	outputMsg struct {
		title string
		text  string
		err   error
	}
	sourceMsg struct {
		id, text, cw string
		err          error
	}
	editorDoneMsg struct {
		text string
		err  error
	}
	draftsSyncedMsg struct{ err error }
	postedMsg       struct {
		st  *api.Status
		err error
	}
	clearToastMsg struct{ seq int }
)

const pageSize = "20"

func reqCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 45*time.Second)
}

// getPage fetches one page; path may be a full "next" URL.
func getPage(c *api.Client, path string, q url.Values, out any) (string, error) {
	ctx, cancel := reqCtx()
	defer cancel()
	var raw json.RawMessage
	r, err := c.Get(ctx, path, q, &raw)
	if err != nil {
		return "", err
	}
	if err := api.Unmarshal(raw, out); err != nil {
		return "", err
	}
	return r.Next(), nil
}

// loadPlace loads the first page (or the page at next) of a place.
func loadPlace(c *api.Client, viewID int, p Place, next string) tea.Cmd {
	return func() tea.Msg {
		path, q := p.Path, url.Values{}
		for k, v := range p.Query {
			q[k] = append([]string(nil), v...)
		}
		if next != "" {
			path, q = next, nil
		} else {
			q.Set("limit", pageSize)
		}
		msg := loadedMsg{viewID: viewID, appendTo: next != ""}
		switch p.Kind {
		case PlaceFeed:
			// a page can be filtered away completely: look a little further
			for page := 0; page < 5; page++ {
				var sts []api.Status
				msg.next, msg.err = getPage(c, path, q, &sts)
				for i := range sts {
					if (p.Filter == nil || p.Filter(&sts[i])) && !sts[i].HiddenIn(p.FilterContext()) {
						msg.entries = append(msg.entries, entry{status: &sts[i], filter: p.FilterContext()})
					}
				}
				if msg.err != nil || len(msg.entries) > 0 || len(sts) == 0 || msg.next == "" {
					break
				}
				path, q = msg.next, nil
			}
		case PlaceActivities:
			var ns []api.Notification
			msg.next, msg.err = getPage(c, path, q, &ns)
			for i := range ns {
				if ns[i].Status.HiddenIn(p.FilterContext()) {
					continue
				}
				msg.entries = append(msg.entries, entry{notif: &ns[i], filter: p.FilterContext()})
			}
		case PlaceMessages:
			var cs []api.Conversation
			msg.next, msg.err = getPage(c, path, q, &cs)
			for i := range cs {
				msg.entries = append(msg.entries, entry{conv: &cs[i]})
			}
		case PlaceModeration:
			var rs []api.AdminReport
			msg.next, msg.err = getPage(c, path, q, &rs)
			for i := range rs {
				msg.entries = append(msg.entries, entry{report: &rs[i]})
			}
		case PlaceDiscover:
			var tags []api.Tag
			if _, err := getPage(c, "/api/v1/trends/tags", url.Values{"limit": {"8"}}, &tags); err == nil {
				for i := range tags {
					msg.entries = append(msg.entries, entry{tag: &tags[i]})
				}
			}
			var sts []api.Status
			_, msg.err = getPage(c, "/api/v1/trends/statuses", url.Values{"limit": {pageSize}}, &sts)
			for i := range sts {
				msg.entries = append(msg.entries, entry{status: &sts[i]})
			}
			if msg.err != nil && len(msg.entries) > 0 {
				msg.err = nil
			}
		case PlaceSearch:
			var res api.SearchResults
			qq := url.Values{"q": {p.Query.Get("q")}, "resolve": {"true"}, "limit": {"10"}}
			_, msg.err = getPage(c, "/api/v2/search", qq, &res)
			for i := range res.Accounts {
				msg.entries = append(msg.entries, entry{account: &res.Accounts[i]})
			}
			for i := range res.Hashtags {
				msg.entries = append(msg.entries, entry{tag: &res.Hashtags[i]})
			}
			for i := range res.Statuses {
				msg.entries = append(msg.entries, entry{status: &res.Statuses[i]})
			}
		}
		return msg
	}
}

// loadThread loads a post and its context as thread entries.
func loadThread(c *api.Client, viewID int, id string) tea.Cmd {
	return func() tea.Msg {
		msg := loadedMsg{viewID: viewID}
		var st api.Status
		if _, msg.err = getPage(c, "/api/v1/statuses/"+url.PathEscape(id), nil, &st); msg.err != nil {
			return msg
		}
		var tc api.Context
		if _, msg.err = getPage(c, "/api/v1/statuses/"+url.PathEscape(id)+"/context", nil, &tc); msg.err != nil {
			return msg
		}
		for i := range tc.Ancestors {
			if tc.Ancestors[i].HiddenIn(api.FilterThread) {
				continue
			}
			msg.entries = append(msg.entries, entry{status: &tc.Ancestors[i], filter: api.FilterThread})
		}
		msg.entries = append(msg.entries, entry{status: &st, focus: true})
		depth := map[api.ID]int{st.Shown().ID: 0}
		for i := range tc.Descendants {
			d := &tc.Descendants[i]
			pd := depth[d.InReplyToID]
			depth[d.ID] = pd + 1
			dd := pd + 1
			if dd > 6 {
				dd = 6
			}
			if d.HiddenIn(api.FilterThread) {
				continue
			}
			msg.entries = append(msg.entries, entry{status: d, depth: dd, filter: api.FilterThread})
		}
		return msg
	}
}

// reportEntries shows a report's posts.
func reportEntries(r *api.AdminReport) []entry {
	out := []entry{{report: r}}
	for i := range r.Statuses {
		out = append(out, entry{status: &r.Statuses[i]})
	}
	return out
}

func loadExtras(c *api.Client, admin bool) tea.Cmd {
	return func() tea.Msg {
		var m extrasMsg
		ctx, cancel := reqCtx()
		defer cancel()
		m.visibility = c.DefaultVisibility(ctx)
		_, _ = getPage(c, "/api/v1/lists", nil, &m.lists)
		_, _ = getPage(c, "/api/v1/followed_tags", url.Values{"limit": {"20"}}, &m.tags)
		if admin {
			var rs []json.RawMessage
			_, err := getPage(c, "/api/v1/admin/reports", url.Values{"limit": {"1"}}, &rs)
			m.moderation = err == nil
		}
		return m
	}
}

func loadUnread(c *api.Client) tea.Cmd {
	return func() tea.Msg {
		var res struct {
			Count int `json:"count"`
		}
		_, err := getPage(c, "/api/v1/notifications/unread_count", nil, &res)
		if err == nil {
			return unreadMsg{count: res.Count}
		}
		if !api.IsStatus(err, http.StatusNotFound) {
			return unreadMsg{err: err}
		}
		// Fallback: count notifications newer than the read marker.
		var markers map[string]struct {
			LastReadID string `json:"last_read_id"`
		}
		_, _ = getPage(c, "/api/v1/markers", url.Values{"timeline[]": {"notifications"}}, &markers)
		since := markers["notifications"].LastReadID
		if since == "" {
			return unreadMsg{}
		}
		var ns []json.RawMessage
		_, err = getPage(c, "/api/v1/notifications", url.Values{"since_id": {since}, "limit": {"40"}}, &ns)
		return unreadMsg{count: len(ns), err: err}
	}
}

func markActivitiesRead(c *api.Client, newest string) tea.Cmd {
	if newest == "" {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := reqCtx()
		defer cancel()
		_, _ = c.Post(ctx, "/api/v1/markers", map[string]any{"notifications": map[string]string{"last_read_id": newest}}, nil)
		return nil
	}
}

// statusAction posts to /api/v1/statuses/:id/<action> and returns the updated post.
func statusAction(c *api.Client, id, action, toast string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := reqCtx()
		defer cancel()
		var st api.Status
		_, err := c.Post(ctx, "/api/v1/statuses/"+url.PathEscape(id)+"/"+action, nil, &st)
		if err != nil {
			return statusMsg{err: err}
		}
		return statusMsg{st: &st, toast: toast}
	}
}

func reportAction(c *api.Client, id, action, toast string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := reqCtx()
		defer cancel()
		var r api.AdminReport
		_, err := c.Post(ctx, "/api/v1/admin/reports/"+url.PathEscape(id)+"/"+action, nil, &r)
		if err != nil {
			return reportMsg{err: err}
		}
		return reportMsg{r: &r, toast: toast}
	}
}

func loadSource(c *api.Client, id string) tea.Cmd {
	return func() tea.Msg {
		var src struct {
			Text        string `json:"text"`
			SpoilerText string `json:"spoiler_text"`
		}
		_, err := getPage(c, "/api/v1/statuses/"+url.PathEscape(id)+"/source", nil, &src)
		return sourceMsg{id: id, text: src.Text, cw: src.SpoilerText, err: err}
	}
}

func editStatus(c *api.Client, id, text, cw string, keepsRest bool) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := reqCtx()
		defer cancel()
		_, st, err := c.EditStatus(ctx, id, api.Edit{Text: &text, SpoilerText: &cw, KeepsRest: keepsRest})
		if errors.Is(err, api.ErrPollReopens) {
			err = errors.New("the poll has ended, and this server would open it again; to edit anyway, use `aloha edit " + id + "`")
		}
		if err != nil {
			return postedMsg{err: err}
		}
		return postedMsg{st: st}
	}
}

// editorCommand opens text in the person's editor and returns it via editorDoneMsg.
func editorCommand(editor, text string) tea.Cmd {
	f, err := os.CreateTemp("", "aloha-post-*.md")
	if err != nil {
		return func() tea.Msg { return editorDoneMsg{err: err} }
	}
	path := f.Name()
	_, _ = f.WriteString(text)
	f.Close()
	if editor == "" {
		editor = os.Getenv("VISUAL")
	}
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	if editor == "" {
		editor = "vi"
	}
	parts := strings.Fields(editor)
	cmd := exec.Command(parts[0], append(parts[1:], path)...)
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		defer os.Remove(path)
		if err != nil {
			return editorDoneMsg{err: err}
		}
		b, rerr := os.ReadFile(path)
		if rerr != nil {
			return editorDoneMsg{err: rerr}
		}
		return editorDoneMsg{text: strings.TrimRight(string(b), "\n")}
	})
}

// splitArgs splits a command line, honouring single and double quotes.
func splitArgs(s string) ([]string, error) {
	var out []string
	var cur strings.Builder
	inArg := false
	var quote rune
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote = r
			inArg = true
		case r == ' ' || r == '\t':
			if inArg {
				out = append(out, cur.String())
				cur.Reset()
				inArg = false
			}
		default:
			cur.WriteRune(r)
			inArg = true
		}
	}
	if quote != 0 {
		return nil, errors.New("unterminated quote")
	}
	if inArg {
		out = append(out, cur.String())
	}
	return out, nil
}
