// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package tui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/render"
)

// truncate cuts a (possibly styled) line to w cells.
func truncate(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if ansi.StringWidth(s) <= w {
		return s
	}
	return ansi.Truncate(s, w, "…")
}

// pad makes a line exactly w cells wide.
func pad(s string, w int) string {
	s = truncate(s, w)
	if n := ansi.StringWidth(s); n < w {
		s += strings.Repeat(" ", w-n)
	}
	return s
}

// wrapPlain wraps unstyled text at spaces.
func wrapPlain(s string, w int) string {
	if w < 10 {
		w = 10
	}
	var out, line []string
	n := 0
	for _, word := range strings.Fields(s) {
		if n+len(word)+1 > w && len(line) > 0 {
			out = append(out, strings.Join(line, " "))
			line, n = nil, 0
		}
		line = append(line, word)
		n += len(word) + 1
	}
	if len(line) > 0 {
		out = append(out, strings.Join(line, " "))
	}
	return strings.Join(out, "\n")
}

// block turns rendered text into exactly h lines of width w.
func block(s string, w, h int) []string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	out := make([]string, 0, h)
	for _, l := range lines {
		if len(out) == h {
			break
		}
		out = append(out, pad(l, w))
	}
	for len(out) < h {
		out = append(out, strings.Repeat(" ", w))
	}
	return out
}

// View implements tea.Model.
func (m *Model) View() string {
	if m.width <= 0 || m.height <= 0 {
		return ""
	}
	th := m.theme
	bodyH := m.height - 1
	m.hits = layout{side: map[int]int{}, main: map[int]int{}, thread: map[int]int{}}
	sep := th.Faint.Render("│")
	if m.opts.Plain {
		sep = " "
	}

	sideW := 0
	if m.medium() {
		sideW = sidebarW
	} else if m.focus == focusSidebar {
		sideW = m.width
	}
	var cols [][]string
	var widths []int
	if sideW > 0 {
		cols = append(cols, m.renderSidebar(sideW, bodyH))
		widths = append(widths, sideW)
		m.hits.sideW = sideW + 1
	}
	rest := m.width - sideW
	if sideW > 0 {
		rest--
	}
	if rest > 0 {
		m.hits.mainX0 = m.width - rest
		switch {
		case m.mode == modeHelp || m.mode == modeCompose || m.mode == modeOutput || m.mode == modeAccounts:
			cols = append(cols, m.renderOverlay(rest, bodyH))
			widths = append(widths, rest)
		case m.thread != nil && m.wide():
			threadW := rest * 45 / 100
			mainW := rest - threadW - 1
			cols = append(cols, m.renderList(m.stack[len(m.stack)-1], mainW, bodyH, m.focus == focusMain, m.hits.mainX0, m.hits.main))
			m.hits.threadX0 = m.hits.mainX0 + mainW + 1
			cols = append(cols, m.renderList(m.thread, threadW, bodyH, m.focus == focusThread, m.hits.threadX0, m.hits.thread))
			widths = append(widths, mainW, threadW)
		default:
			cols = append(cols, m.renderList(m.stack[len(m.stack)-1], rest, bodyH, m.focus != focusSidebar, m.hits.mainX0, m.hits.main))
			widths = append(widths, rest)
		}
	}
	var b strings.Builder
	for y := 0; y < bodyH; y++ {
		for i, col := range cols {
			if i > 0 {
				b.WriteString(sep)
			}
			if y < len(col) {
				b.WriteString(col[y])
			} else {
				b.WriteString(strings.Repeat(" ", widths[i]))
			}
		}
		b.WriteString("\n")
	}
	b.WriteString(m.renderStatusBar())
	return b.String()
}

func (m *Model) renderSidebar(w, h int) []string {
	th := m.theme
	var lines []string
	lines = append(lines, th.Heading.Render(th.Sym("✿ ", "")+"Aloha Social"))
	if m.acct != nil {
		lines = append(lines, th.Faint.Render(m.acct.Name))
	}
	lines = append(lines, "")
	section := ""
	for i, p := range m.places {
		if p.Section != section {
			section = p.Section
			if section != "" {
				lines = append(lines, "", th.Faint.Render(section))
			}
		}
		num := " "
		if i < 9 {
			num = strconv.Itoa(i + 1)
		}
		label := p.Title
		if p.Kind == PlaceActivities && m.unread > 0 {
			label += " " + th.Accent.Render(strconv.Itoa(m.unread))
		}
		marker := "  "
		style := th.Muted
		if i == m.placeIdx {
			marker = th.Accent.Render(th.Sym("▎ ", "> "))
			style = th.Bold
		}
		if m.focus == focusSidebar && i == m.sideSel {
			marker = th.Accent.Render(th.Sym("› ", "* "))
			style = th.Accent.Bold(true)
		}
		m.hits.side[len(lines)] = i
		lines = append(lines, marker+th.Faint.Render(num)+" "+style.Render(label))
	}
	return block(strings.Join(lines, "\n"), w, h)
}

// breadcrumb is the title line of the main pane.
func (m *Model) breadcrumb(v *listView) string {
	if v == m.thread {
		return v.title
	}
	var parts []string
	for _, s := range m.stack {
		parts = append(parts, s.title)
		if s == v {
			break
		}
	}
	return strings.Join(parts, " › ")
}

func (m *Model) renderList(v *listView, w, h int, focused bool, x0 int, hits map[int]int) []string {
	th := m.theme
	var head []string
	title := th.Heading.Render(m.breadcrumb(v))
	if v.loading {
		title += " " + th.Faint.Render("loading …")
	}
	head = append(head, title)
	if v.err != "" {
		head = append(head, th.Bad.Render(truncate(v.err, w)))
	}
	if len(v.pending) > 0 {
		head = append(head, th.Accent.Render(fmt.Sprintf("%s %d new posts — press . to show", th.Sym("↑", "^"), len(v.pending))))
	}
	head = append(head, "")
	avail := h - len(head)
	if avail < 1 {
		return block(strings.Join(head, "\n"), w, h)
	}
	if len(v.entries) == 0 {
		msg := "Nothing here yet."
		if v.loading || !v.loaded {
			msg = ""
		}
		return block(strings.Join(head, "\n")+"\n"+th.Faint.Render(msg), w, h)
	}
	if v.cursor >= len(v.entries) {
		v.cursor = len(v.entries) - 1
	}
	if v.cursor < v.offset || m.opts.Plain {
		v.offset = v.cursor
	}
	for v.offset < v.cursor {
		total := 0
		for i := v.offset; i <= v.cursor; i++ {
			total += len(m.entryLines(v.entries[i], w-2)) + 1
		}
		if total <= avail {
			break
		}
		v.offset++
	}
	lines := append([]string{}, head...)
	for i := v.offset; i < len(v.entries) && len(lines) < h; i++ {
		el := m.entryLines(v.entries[i], w-2)
		bar := "  "
		if i == v.cursor {
			if focused {
				bar = th.Accent.Render(th.Sym("▎ ", "> "))
			} else {
				bar = th.Faint.Render(th.Sym("▎ ", "> "))
			}
		}
		for _, l := range el {
			if len(lines) >= h {
				break
			}
			hits[len(lines)] = i
			lines = append(lines, bar+l)
		}
		if len(lines) < h {
			lines = append(lines, "")
		}
	}
	if v.loading && len(v.entries) > 0 && v.next != "" {
		lines = append(lines, th.Faint.Render("  loading older …"))
	}
	return block(strings.Join(lines, "\n"), w, h)
}

// entryLines renders one entry for a pane w cells wide (cached).
func (m *Model) entryLines(e entry, w int) []string {
	if m.cacheW != w {
		m.cache = map[string][]string{}
		m.cacheW = w
	}
	key := fmt.Sprintf("%s|%d|%d", e.key(), w, e.depth)
	if p := e.post(); p != nil && m.expanded[p.Shown().ID] {
		key += "|x"
	}
	if l, ok := m.cache[key]; ok {
		return l
	}
	th := m.theme
	th.Width = w
	var s string
	switch {
	case e.status != nil:
		o := render.StatusOpts{Expand: m.expanded[e.status.Shown().ID], Indent: e.depth * 2, NoMediaLinks: true, Filter: e.filter}
		if e.focus {
			o.Footnotes = true
		}
		s = th.Status(e.status, o)
	case e.notif != nil:
		o := render.StatusOpts{NoMediaLinks: true, Filter: e.filter}
		if e.notif.Status != nil {
			o.Expand = m.expanded[e.notif.Status.Shown().ID]
		}
		s = th.Notification(e.notif, 0, o)
	case e.conv != nil:
		s = m.convText(e.conv, w)
	case e.tag != nil:
		s = tagText(th, e.tag)
	case e.account != nil:
		s = th.AccountLine(e.account, 0, "")
	case e.report != nil:
		s = reportText(th, e.report, w)
	}
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i := range lines {
		lines[i] = truncate(lines[i], w)
	}
	m.cache[key] = lines
	return lines
}

func (m *Model) convText(c *api.Conversation, w int) string {
	th := m.theme
	var names []string
	for _, a := range c.Accounts {
		names = append(names, render.CleanLine(a.Name()))
	}
	head := "Direct message with " + strings.Join(names, ", ")
	if c.Unread {
		head = th.Accent.Render(th.Sym("● ", "new: ")) + th.Bold.Render(head)
	} else {
		head = th.Bold.Render(head)
	}
	var b strings.Builder
	b.WriteString("     " + head)
	if c.LastStatus != nil {
		b.WriteString(" " + th.Faint.Render("· "+render.Ago(c.LastStatus.CreatedAt)) + "\n")
		b.WriteString("     " + th.Muted.Render(truncate(render.CleanLine(c.LastStatus.Account.Name())+": "+excerpt(c.LastStatus, 200), w-5)))
	}
	return b.String()
}

func tagText(th *render.Theme, t *api.Tag) string {
	s := "     " + th.Tag.Render("#"+render.CleanLine(t.Name))
	if len(t.History) > 0 {
		s += " " + th.Faint.Render(fmt.Sprintf("· %s posts by %s people today", t.History[0].Uses, t.History[0].Accounts))
	}
	if t.Following != nil && *t.Following {
		s += " " + th.Accent.Render("· following")
	}
	return s
}

func reportText(th *render.Theme, r *api.AdminReport, w int) string {
	var b strings.Builder
	state := th.Warn.Render("open")
	if r.ActionTaken {
		state = th.Good.Render("resolved")
	}
	cat := r.Category
	if cat == "" {
		cat = "other"
	}
	b.WriteString(fmt.Sprintf("     %s %s · %s · %s\n", th.Bold.Render("Report #"+string(r.ID)), state, cat, th.Faint.Render(render.Ago(r.CreatedAt))))
	b.WriteString(fmt.Sprintf("     %s → %s", th.Handle.Render("@"+render.CleanLine(r.Account.Account.Acct)), th.Bold.Render("@"+render.CleanLine(r.TargetAccount.Account.Acct))))
	if n := len(r.Statuses); n > 0 {
		b.WriteString(th.Faint.Render(fmt.Sprintf(" · %d posts", n)))
	}
	if r.AssignedAccount != nil {
		b.WriteString(th.Faint.Render(" · assigned to @" + render.CleanLine(r.AssignedAccount.Account.Acct)))
	}
	b.WriteString("\n")
	if c := render.CleanLine(r.Comment); c != "" {
		b.WriteString(th.Wrap(th.Muted.Render(`"`+c+`"`), w-5, "     "))
	}
	return b.String()
}

func (m *Model) renderOverlay(w, h int) []string {
	th := m.theme
	var s string
	switch m.mode {
	case modeHelp:
		var b strings.Builder
		b.WriteString(th.Heading.Render("Keys") + "\n\n")
		for _, l := range helpLines {
			b.WriteString(fmt.Sprintf("  %s  %s\n", th.Accent.Render(fmt.Sprintf("%-14s", l[0])), l[1]))
		}
		b.WriteString("\n" + th.Faint.Render("  Any key closes this help."))
		s = b.String()
	case modeCompose:
		if m.composer != nil {
			s = m.composer.view(m, w-2)
		}
		lines := strings.Split(s, "\n")
		for i := range lines {
			lines[i] = " " + lines[i]
		}
		s = strings.Join(lines, "\n")
	case modeOutput:
		var b strings.Builder
		b.WriteString(th.Heading.Render(truncate(m.outputTitle, w)) + "\n\n")
		end := m.outputOff + h - 4
		if end > len(m.output) {
			end = len(m.output)
		}
		for _, l := range m.output[min(m.outputOff, len(m.output)):end] {
			b.WriteString(l + "\n")
		}
		b.WriteString("\n" + th.Faint.Render("j/k scroll · any other key closes"))
		s = b.String()
	case modeAccounts:
		var b strings.Builder
		b.WriteString(th.Heading.Render("Switch account") + "\n\n")
		for i, n := range m.opts.Accounts {
			marker := "  "
			if i == m.accSel {
				marker = th.Accent.Render(th.Sym("› ", "> "))
			}
			cur := ""
			if m.acct != nil && n == m.acct.Name {
				cur = th.Faint.Render("  (current)")
			}
			b.WriteString(marker + n + cur + "\n")
		}
		b.WriteString("\n" + th.Faint.Render("Enter switches · Esc closes"))
		s = b.String()
	}
	return block(s, w, h)
}

func (m *Model) renderStatusBar() string {
	th := m.theme
	if m.mode == modePrompt {
		return pad(m.prompt.View(), m.width)
	}
	left := ""
	switch {
	case m.toast != "" && m.toastErr:
		left = th.Bad.Render(m.toast)
	case m.toast != "":
		left = th.Accent.Render(m.toast)
	case m.mode == modeCompose:
		left = th.Faint.Render("Writing a post")
	default:
		left = th.Faint.Render("j/k move · o open · l favorite · b boost · r reply · n new · / search · : command · ? help · Q quit")
	}
	right := ""
	if m.acct != nil {
		right = th.Faint.Render(m.acct.Name)
	}
	gap := m.width - ansi.StringWidth(left) - ansi.StringWidth(right)
	if gap < 1 {
		return pad(left, m.width)
	}
	return left + strings.Repeat(" ", gap) + right
}
