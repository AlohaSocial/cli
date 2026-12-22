// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package render

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/alohasocial/cli/internal/api"
)

// ImageFunc returns the terminal sequence that draws an attachment inline, or
// "" when the terminal cannot (or images are off).
type ImageFunc func(a api.Attachment) string

// StatusOpts controls how a post is drawn.
type StatusOpts struct {
	Index     int  // shown as the @N reference when > 0
	Expand    bool // open content warnings
	Footnotes bool // number links in the text and list them below
	Images    ImageFunc
	Indent    int    // extra indentation (threads)
	Marker    string // replaces the index column (e.g. "›" for the focused post)
	NoCounts  bool
	// NoReplyLine drops the "↳ reply @x" line (Activities already say it).
	NoReplyLine bool
	// NoMediaLinks leaves out the address under each attachment (the TUI opens media with v).
	NoMediaLinks bool
	// Filter is the context the viewer's filters are applied in ("home",
	// "public", …); "" applies none.
	Filter string
}

// Status draws one post as a block of lines ending in a newline.
func (t *Theme) Status(st *api.Status, o StatusOpts) string {
	var b strings.Builder
	pad := strings.Repeat(" ", o.Indent)
	gutter := 5
	idx := ""
	switch {
	case o.Marker != "":
		idx = o.Marker
	case o.Index > 0:
		idx = fmt.Sprintf("@%d", o.Index)
	}
	head := pad + t.Index.Render(fmt.Sprintf("%-*s", gutter, idx))
	body := pad + strings.Repeat(" ", gutter)
	width := t.Width - o.Indent - gutter
	if width < 20 {
		width = 20
	}

	shown := st.Shown()
	if st.Reblog != nil {
		b.WriteString(head + t.Muted.Render(t.Sym("↻ ", "boost: ")+CleanLine(st.Account.Name())+" boosted") + "\n")
		head = body
	}

	// author line
	line := t.Name.Render(CleanLine(shown.Account.Name())) + " " + t.Handle.Render("@"+CleanLine(shown.Account.Acct))
	if shown.Account.Bot {
		line += " " + t.Faint.Render("[bot]")
	}
	meta := []string{Ago(shown.CreatedAt)}
	if shown.EditedAt != nil {
		meta = append(meta, "edited")
	}
	if v := visibilityLabel(shown.Visibility); v != "" {
		meta = append(meta, v)
	}
	line += " " + t.Faint.Render("· "+strings.Join(meta, " · "))
	b.WriteString(head + line + "\n")

	if shown.InReplyToID != "" && st.Reblog == nil && o.Indent == 0 && !o.NoReplyLine {
		who := ""
		for _, m := range shown.Mentions {
			if m.ID == shown.InReplyToAccountID {
				who = " @" + m.Acct
			}
		}
		if shown.InReplyToAccountID == shown.Account.ID {
			who = " (thread)"
		}
		b.WriteString(body + t.Faint.Render(t.Sym("↳ ", "")+"reply"+who) + "\n")
	}

	action, filter := st.FilteredIn(o.Filter)
	if (action == api.FilterActionWarn || action == api.FilterActionHide) && !o.Expand {
		b.WriteString(t.wrap(t.Faint.Render("(filtered: "+CleanLine(filter)+"; --expand shows it)"), width, body))
		return b.String()
	}

	text := HTMLToText(shown.Content, o.Footnotes)
	content := text.Body
	if shown.SpoilerText != "" {
		cw := t.Warn.Render(t.Sym("⚠ ", "CW: ") + CleanLine(shown.SpoilerText))
		b.WriteString(t.wrap(cw, width, body))
		if !o.Expand {
			b.WriteString(body + t.Faint.Render("(content hidden; --expand shows it)") + "\n")
			content = ""
		}
	}
	if content != "" {
		b.WriteString(t.wrap(t.highlight(content), width, body))
	}

	if shown.Poll != nil && (shown.SpoilerText == "" || o.Expand) {
		b.WriteString(t.poll(shown.Poll, width, body))
	}
	if (shown.SpoilerText == "" || o.Expand) && len(shown.MediaAttachments) > 0 {
		for i, a := range shown.MediaAttachments {
			b.WriteString(t.attachment(a, i+1, len(shown.MediaAttachments), (shown.Sensitive || action == api.FilterActionBlur) && !o.Expand, width, body, o.Images, !o.NoMediaLinks))
		}
	}
	if shown.Quote != nil && shown.Quote.Status != nil {
		q := shown.Quote.Status
		qt := HTMLToText(q.Content, false).Body
		if len([]rune(qt)) > 280 {
			qt = string([]rune(qt)[:279]) + "…"
		}
		bar := t.Faint.Render(t.Sym("│ ", "> "))
		b.WriteString(body + bar + t.Bold.Render(CleanLine(q.Account.Name())) + " " + t.Handle.Render("@"+CleanLine(q.Account.Acct)) + "\n")
		for _, l := range strings.Split(strings.TrimRight(t.wrap(qt, width-2, ""), "\n"), "\n") {
			b.WriteString(body + bar + t.Muted.Render(l) + "\n")
		}
	}
	if shown.Card != nil && shown.Card.Title != "" && len(shown.MediaAttachments) == 0 {
		host := Host(shown.Card.URL)
		c := t.Sym("▸ ", "link: ") + CleanLine(shown.Card.Title)
		if host != "" {
			c += t.Faint.Render(" (" + host + ")")
		}
		b.WriteString(t.wrap(c, width, body))
	}
	if o.Footnotes && len(text.Links) > 0 && content != "" {
		for i, l := range text.Links {
			s := t.Faint.Render(fmt.Sprintf("[%d] ", i+1)) + t.Link.Render(l.URL)
			if l.Mismatch {
				s += " " + t.Warn.Render("(the text says "+l.Text+", the link goes to "+Host(l.URL)+")")
			}
			b.WriteString(body + s + "\n")
		}
	}
	if !o.NoCounts {
		b.WriteString(body + t.counts(shown) + "\n")
	}
	return b.String()
}

func (t *Theme) counts(s *api.Status) string {
	part := func(sym, plain string, n int64, on bool, onStyle lipgloss.Style) string {
		label := t.Sym(sym, plain)
		txt := label + " " + Count(n)
		if on {
			return onStyle.Render(txt)
		}
		return t.Faint.Render(txt)
	}
	out := []string{
		part("↩", "replies", int64(s.RepliesCount), false, t.Faint),
		part("↻", "boosts", int64(s.ReblogsCount), s.Reblogged, t.Good),
		part("♥", "likes", int64(s.FavouritesCount), s.Favourited, t.Accent),
	}
	if s.Bookmarked {
		out = append(out, t.Accent.Render(t.Sym("⚑ saved", "saved")))
	}
	if s.Pinned {
		out = append(out, t.Faint.Render("pinned"))
	}
	return strings.Join(out, "   ")
}

func visibilityLabel(v string) string {
	switch v {
	case "unlisted":
		return "quiet public"
	case "private":
		return "followers"
	case "direct":
		return "direct"
	}
	return ""
}

func (t *Theme) poll(p *api.Poll, width int, pad string) string {
	var b strings.Builder
	total := int64(p.VotesCount)
	if p.Multiple && p.VotersCount != nil && *p.VotersCount > 0 {
		total = int64(*p.VotersCount)
	}
	barW := 20
	for i, o := range p.Options {
		votes := int64(0)
		if o.VotesCount != nil {
			votes = int64(*o.VotesCount)
		}
		pct := 0
		if total > 0 {
			pct = int(votes * 100 / total)
		}
		own := false
		for _, v := range p.OwnVotes {
			if v == i {
				own = true
			}
		}
		filled := pct * barW / 100
		bar := strings.Repeat(t.Sym("█", "#"), filled) + strings.Repeat(t.Sym("░", "."), barW-filled)
		mark := "  "
		if own {
			mark = t.Accent.Render(t.Sym("✓ ", "* "))
		}
		b.WriteString(fmt.Sprintf("%s%s%d. %s %s %3d%%  %s\n", pad, mark, i+1, t.Faint.Render(bar), "", pct, CleanLine(o.Title)))
	}
	state := fmt.Sprintf("%d votes", total)
	if p.Expired {
		state += " · closed"
	} else if p.ExpiresAt != nil {
		state += " · closes " + Until(*p.ExpiresAt)
	}
	if p.Multiple {
		state += " · several choices"
	}
	b.WriteString(pad + "  " + t.Faint.Render(state) + "\n")
	return b.String()
}

func (t *Theme) attachment(a api.Attachment, n, total int, hidden bool, width int, pad string, img ImageFunc, links bool) string {
	kind := map[string]string{"image": "photo", "gifv": "animation", "video": "video", "audio": "audio"}[a.Type]
	if kind == "" {
		kind = "file"
	}
	desc := CleanLine(a.Description)
	if desc == "" {
		desc = "no description"
	} else {
		desc = `"` + desc + `"`
	}
	if hidden {
		desc = "sensitive; --expand shows it"
	}
	extra := ""
	if a.Meta != nil && a.Meta.Original != nil && a.Meta.Original.Duration > 0 {
		d := int(a.Meta.Original.Duration)
		extra = fmt.Sprintf(" · %d:%02d", d/60, d%60)
	}
	link := a.URL
	if link == "" {
		link = a.RemoteURL
	}
	var b strings.Builder
	if img != nil && !hidden {
		if seq := img(a); seq != "" {
			b.WriteString(seq)
		}
	}
	label := fmt.Sprintf("[%s %d/%d: %s%s]", kind, n, total, desc, extra)
	b.WriteString(t.wrap(t.Muted.Render(label), width, pad))
	if link != "" && !hidden && links {
		b.WriteString(pad + t.Faint.Render(CleanLine(link)) + "\n")
	}
	return b.String()
}

// highlight colours #tags and @mentions in plain text.
func (t *Theme) highlight(s string) string {
	if !t.Color {
		return s
	}
	words := strings.Split(s, " ")
	for i, w := range words {
		if len(w) > 1 && (w[0] == '#' || w[0] == '@') {
			trimmed := strings.TrimRight(w, ".,;:!?)")
			words[i] = t.Tag.Render(trimmed) + w[len(trimmed):]
		}
	}
	return strings.Join(words, " ")
}

// wrap wraps s to width and prefixes each line with pad.
func (t *Theme) wrap(s string, width int, pad string) string {
	if width < 10 {
		width = 10
	}
	wrapped := t.R.NewStyle().Width(width).Render(s)
	var b strings.Builder
	for _, l := range strings.Split(wrapped, "\n") {
		b.WriteString(pad + strings.TrimRight(l, " ") + "\n")
	}
	return b.String()
}

// Wrap is wrap for other packages.
func (t *Theme) Wrap(s string, width int, pad string) string { return t.wrap(s, width, pad) }
