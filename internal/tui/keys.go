// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package tui

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/alohasocial/cli/internal/api"
)

// helpLines is the `?` screen. The keys follow the web app's shortcuts.
var helpLines = [][2]string{
	{"j / k, ↓ / ↑", "next / previous post"},
	{"o, Enter", "open the thread (or the tag, profile, report)"},
	{"l, f", "favorite / remove from favorites"},
	{"b", "boost / remove boost"},
	{"s", "save / unsave"},
	{"r", "reply"},
	{"q", "quote"},
	{"e", "edit your own post"},
	{"n", "new post"},
	{"x", "show / hide content behind a warning"},
	{"v", "open the pictures and videos outside the terminal"},
	{"O", "open the post in the browser"},
	{".", "show new posts"},
	{"g", "My Feed"},
	{"1 – 9", "jump to a place in the sidebar"},
	{"/", "search"},
	{":", "run any aloha command, e.g. :follow @anna"},
	{"a", "switch account"},
	{"Tab, ← / →", "move between sidebar, timeline and thread"},
	{"Esc, h", "back"},
	{"ctrl+r", "reload"},
	{"R / U / A", "in Moderation: resolve / reopen / assign to me"},
	{"?", "this help"},
	{"Q, ctrl+c", "quit"},
}

func (m *Model) handleKey(k tea.KeyMsg) tea.Cmd {
	key := k.String()
	if key == "ctrl+c" && (m.mode != modeCompose || m.composer == nil || m.composer.mayLeave(key)) {
		m.cancel()
		return tea.Quit
	}
	if key == "ctrl+c" {
		return nil
	}
	switch m.mode {
	case modeHelp:
		m.mode = modeNormal
		return nil
	case modeOutput:
		switch key {
		case "j", "down":
			if m.outputOff < len(m.output)-1 {
				m.outputOff++
			}
		case "k", "up":
			if m.outputOff > 0 {
				m.outputOff--
			}
		case "pgdown", " ":
			m.outputOff = min(m.outputOff+m.height/2, max(len(m.output)-1, 0))
		case "pgup":
			m.outputOff = max(m.outputOff-m.height/2, 0)
		default:
			m.mode = modeNormal
		}
		return nil
	case modeAccounts:
		switch key {
		case "j", "down":
			if m.accSel < len(m.opts.Accounts)-1 {
				m.accSel++
			}
		case "k", "up":
			if m.accSel > 0 {
				m.accSel--
			}
		case "enter":
			if m.accSel < len(m.opts.Accounts) && m.opts.Switch != nil {
				name := m.opts.Accounts[m.accSel]
				sw := m.opts.Switch
				return func() tea.Msg {
					ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
					defer cancel()
					c, a, err := sw(ctx, name)
					return switchedMsg{c: c, acct: a, err: err}
				}
			}
		default:
			m.mode = modeNormal
		}
		return nil
	case modePrompt:
		switch key {
		case "esc":
			m.mode = modeNormal
			return nil
		case "enter":
			m.mode = modeNormal
			return m.runPrompt(strings.TrimSpace(m.prompt.Value()))
		}
		var cmd tea.Cmd
		m.prompt, cmd = m.prompt.Update(k)
		return cmd
	case modeCompose:
		if key == "ctrl+d" && m.composer.canKeep {
			return m.keepDraft()
		}
		cmd, send, cancel, editor := m.composer.update(k)
		switch {
		case cancel:
			m.composer = nil
			m.mode = modeNormal
			return m.setToast("Not posted.", false)
		case send:
			return m.send()
		case editor:
			return editorCommand(m.opts.Editor, m.composer.text.Value())
		}
		return cmd
	}

	if m.focus == focusSidebar {
		switch key {
		case "j", "down":
			if m.sideSel < len(m.places)-1 {
				m.sideSel++
			}
			return nil
		case "k", "up":
			if m.sideSel > 0 {
				m.sideSel--
			}
			return nil
		case "enter", "l", "right", "o":
			cmd := m.openPlace(m.sideSel)
			m.focus = focusMain
			return cmd
		case "tab":
			m.focus = focusMain
			return nil
		case "esc", "h", "left":
			return nil
		}
	}

	v := m.current()
	sel := v.selected()
	var post *api.Status
	if sel != nil {
		post = sel.post()
	}
	switch key {
	case "Q":
		m.cancel()
		return tea.Quit
	case "?":
		m.mode = modeHelp
	case "j", "down":
		return m.move(v, 1)
	case "k", "up":
		if v.cursor == 0 && len(v.pending) > 0 {
			m.showPending(v)
			return nil
		}
		return m.move(v, -1)
	case "pgdown", "ctrl+d", " ":
		return m.move(v, 5)
	case "pgup", "ctrl+u":
		return m.move(v, -5)
	case "home":
		v.cursor, v.offset = 0, 0
	case "G", "end":
		return m.move(v, len(v.entries))
	case ".":
		m.showPending(v)
	case "g":
		return m.openPlace(0)
	case "tab":
		m.cycleFocus(1)
	case "right":
		m.cycleFocus(1)
	case "left":
		m.cycleFocus(-1)
	case "esc", "h":
		m.back()
	case "ctrl+r":
		return m.reload(v)
	case "n":
		m.startCompose("new", nil)
	case "/":
		m.startPrompt("search", "Search: ")
	case ":":
		m.startPrompt("command", ":")
	case "a":
		if len(m.opts.Accounts) > 1 {
			m.mode = modeAccounts
			m.accSel = 0
			for i, n := range m.opts.Accounts {
				if m.acct != nil && n == m.acct.Name {
					m.accSel = i
				}
			}
		} else {
			return m.setToast("Only one account is signed in. Add one with `aloha login`.", false)
		}
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		n, _ := strconv.Atoi(key)
		return m.openPlace(n - 1)
	case "l", "f":
		if post != nil {
			sh := post.Shown()
			if sh.Favourited {
				return statusAction(m.client, string(sh.ID), "unfavourite", "Removed from favorites.")
			}
			return statusAction(m.client, string(sh.ID), "favourite", "Favorited.")
		}
	case "b":
		if post != nil {
			sh := post.Shown()
			if sh.Reblogged {
				return statusAction(m.client, string(sh.ID), "unreblog", "Boost removed.")
			}
			return statusAction(m.client, string(sh.ID), "reblog", "Boosted.")
		}
	case "s":
		if post != nil {
			sh := post.Shown()
			if sh.Bookmarked {
				return statusAction(m.client, string(sh.ID), "unbookmark", "Removed from Saved.")
			}
			return statusAction(m.client, string(sh.ID), "bookmark", "Saved.")
		}
	case "r":
		if post != nil {
			m.startCompose("reply", post)
		}
	case "q":
		if post != nil {
			m.startCompose("quote", post)
		}
	case "e":
		if post != nil {
			sh := post.Shown()
			if !m.ownPost(sh) {
				return m.setToast("Only your own posts can be edited.", false)
			}
			return loadSource(m.client, string(sh.ID))
		}
	case "x":
		if post != nil {
			id := post.Shown().ID
			m.expanded[id] = !m.expanded[id]
			m.cache = map[string][]string{}
		}
	case "v":
		if post != nil {
			sh := post.Shown()
			if len(sh.MediaAttachments) == 0 {
				return m.setToast("This post has no pictures or videos.", false)
			}
			for _, a := range sh.MediaAttachments {
				u := a.URL
				if u == "" {
					u = a.RemoteURL
				}
				m.openExternal(u)
			}
			return m.setToast("Opened outside the terminal.", false)
		}
	case "O":
		if post != nil {
			sh := post.Shown()
			u := sh.URL
			if u == "" {
				u = sh.URI
			}
			m.openExternal(u)
			return m.setToast("Opened in the browser.", false)
		}
	case "o", "enter":
		if sel != nil {
			return m.openEntry(*sel)
		}
	case "R", "U", "A":
		if sel != nil && sel.report != nil {
			id := string(sel.report.ID)
			switch key {
			case "R":
				return reportAction(m.client, id, "resolve", "Report resolved.")
			case "U":
				return reportAction(m.client, id, "reopen", "Report reopened.")
			case "A":
				return reportAction(m.client, id, "assign_to_self", "Report assigned to you.")
			}
		}
	}
	return nil
}

func (m *Model) openExternal(u string) {
	if u != "" && m.opts.Open != nil {
		_ = m.opts.Open(u)
	}
}

// move moves the cursor by d and loads the next page near the end.
func (m *Model) move(v *listView, d int) tea.Cmd {
	if len(v.entries) == 0 {
		return nil
	}
	v.cursor += d
	if v.cursor < 0 {
		v.cursor = 0
	}
	if v.cursor >= len(v.entries) {
		v.cursor = len(v.entries) - 1
	}
	if v.cursor >= len(v.entries)-3 && v.next != "" && !v.loading && v.place != nil {
		v.loading = true
		return loadPlace(m.client, v.id, *v.place, v.next)
	}
	return nil
}

func (m *Model) showPending(v *listView) {
	if len(v.pending) == 0 {
		return
	}
	v.entries = append(v.pending, v.entries...)
	v.pending = nil
	v.cursor, v.offset = 0, 0
	m.cache = map[string][]string{}
}

func (m *Model) cycleFocus(d int) {
	order := []focusArea{focusMain}
	if m.medium() {
		order = []focusArea{focusSidebar, focusMain}
	}
	if m.thread != nil {
		order = append(order, focusThread)
	}
	if !m.medium() {
		order = append(order, focusSidebar)
	}
	idx := 0
	for i, f := range order {
		if f == m.focus {
			idx = i
		}
	}
	m.focus = order[(idx+d+len(order))%len(order)]
	if m.focus == focusSidebar {
		m.sideSel = m.placeIdx
	}
}

func (m *Model) back() {
	switch {
	case m.focus == focusThread && m.thread != nil:
		m.thread = nil
		m.focus = focusMain
	case m.thread != nil:
		m.thread = nil
	case len(m.stack) > 1:
		m.stack = m.stack[:len(m.stack)-1]
	default:
		m.focus = focusSidebar
		m.sideSel = m.placeIdx
	}
}

func (m *Model) reload(v *listView) tea.Cmd {
	v.loading = true
	if v.isThread {
		for _, e := range v.entries {
			if e.focus && e.status != nil {
				return loadThread(m.client, v.id, string(e.status.Shown().ID))
			}
		}
		return nil
	}
	if v.place == nil {
		v.loading = false
		return nil
	}
	return loadPlace(m.client, v.id, *v.place, "")
}

// openThread shows the thread of a post: in the side pane when wide, else instead of the timeline.
func (m *Model) openThread(st *api.Status) tea.Cmd {
	id := string(st.Shown().ID)
	if m.wide() {
		m.thread = &listView{id: m.nextID(), title: "Thread", loading: true, isThread: true}
		m.focus = focusThread
		return loadThread(m.client, m.thread.id, id)
	}
	v := m.pushView("Thread", nil, true)
	return loadThread(m.client, v.id, id)
}

func (m *Model) openEntry(e entry) tea.Cmd {
	switch {
	case e.report != nil:
		v := &listView{id: m.nextID(), title: "Report #" + string(e.report.ID), entries: reportEntries(e.report), loaded: true, isThread: true}
		if m.wide() {
			m.thread = v
			m.focus = focusThread
		} else {
			m.stack = append(m.stack, v)
		}
		return nil
	case e.tag != nil:
		p := tagPlace(e.tag.Name)
		v := m.pushView(p.Title, &p, false)
		return loadPlace(m.client, v.id, p, "")
	case e.account != nil:
		p := accountPlace(e.account)
		v := m.pushView(p.Title, &p, false)
		return loadPlace(m.client, v.id, p, "")
	case e.notif != nil && e.notif.Status == nil:
		a := e.notif.Account
		p := accountPlace(&a)
		v := m.pushView(p.Title, &p, false)
		return loadPlace(m.client, v.id, p, "")
	}
	if st := e.post(); st != nil {
		return m.openThread(st)
	}
	return nil
}

func (m *Model) startPrompt(kind, prompt string) {
	m.mode = modePrompt
	m.promptKind = kind
	m.prompt.Reset()
	m.prompt.Prompt = prompt
	m.prompt.Placeholder = ""
	if kind == "command" {
		m.prompt.Placeholder = "follow @anna · lists list · help"
	}
	m.prompt.Focus()
}

func (m *Model) runPrompt(text string) tea.Cmd {
	if text == "" {
		return nil
	}
	switch m.promptKind {
	case "search":
		p := Place{Kind: PlaceSearch, Title: "Search: " + text, Query: url.Values{"q": {text}}}
		v := m.pushView(p.Title, &p, false)
		return loadPlace(m.client, v.id, p, "")
	case "command":
		args, err := splitArgs(strings.TrimPrefix(text, "aloha "))
		if err != nil {
			return m.setToast(err.Error(), true)
		}
		if len(args) > 0 && (args[0] == "tui") {
			return m.setToast("You are already in the TUI.", false)
		}
		if m.opts.RunCLI == nil {
			return m.setToast("Commands are not available here.", true)
		}
		run := m.opts.RunCLI
		name := ""
		if m.acct != nil {
			name = m.acct.Name
		}
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			out, err := run(ctx, name, args)
			return outputMsg{title: "aloha " + strings.Join(args, " "), text: out, err: err}
		}
	}
	return nil
}

func (m *Model) handleMouse(msg tea.MouseMsg) tea.Cmd {
	if m.mode != modeNormal {
		return nil
	}
	area := focusMain
	switch {
	case msg.X < m.hits.sideW:
		area = focusSidebar
	case m.thread != nil && msg.X >= m.hits.threadX0:
		area = focusThread
	}
	view := func() *listView {
		if area == focusThread {
			return m.thread
		}
		return m.stack[len(m.stack)-1]
	}
	switch {
	case msg.Button == tea.MouseButtonWheelDown && msg.Action == tea.MouseActionPress:
		if area == focusSidebar {
			return nil
		}
		return m.move(view(), 1)
	case msg.Button == tea.MouseButtonWheelUp && msg.Action == tea.MouseActionPress:
		if area == focusSidebar {
			return nil
		}
		return m.move(view(), -1)
	case msg.Button == tea.MouseButtonLeft && msg.Action == tea.MouseActionPress:
		switch area {
		case focusSidebar:
			if i, ok := m.hits.side[msg.Y]; ok {
				cmd := m.openPlace(i)
				m.focus = focusMain
				return cmd
			}
		case focusThread:
			if i, ok := m.hits.thread[msg.Y]; ok {
				m.focus = focusThread
				m.thread.cursor = i
			}
		default:
			if i, ok := m.hits.main[msg.Y]; ok {
				m.focus = focusMain
				v := view()
				if v.cursor == i {
					return m.openEntry(v.entries[i])
				}
				v.cursor = i
			}
		}
	}
	return nil
}
