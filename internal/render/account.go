// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package render

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/alohasocial/cli/internal/api"
)

// AccountLine is one account on one line: "@3  Name @acct · 120 followers".
func (t *Theme) AccountLine(a *api.Account, index int, note string) string {
	idx := ""
	if index > 0 {
		idx = fmt.Sprintf("@%d", index)
	}
	s := t.Index.Render(fmt.Sprintf("%-5s", idx)) + t.Name.Render(CleanLine(a.Name())) + " " + t.Handle.Render("@"+CleanLine(a.Acct))
	var bits []string
	if a.Locked {
		bits = append(bits, "approves followers")
	}
	if a.Bot {
		bits = append(bits, "bot")
	}
	bits = append(bits, Count(int64(a.FollowersCount))+pluralS(int64(a.FollowersCount), " follower"))
	if note != "" {
		bits = append(bits, note)
	}
	return s + " " + t.Faint.Render("· "+strings.Join(bits, " · ")) + "\n"
}

// Profile draws an account's profile.
func (t *Theme) Profile(a *api.Account, rel *api.Relationship) string {
	var b strings.Builder
	b.WriteString(t.Name.Render(CleanLine(a.Name())) + " " + t.Handle.Render("@"+CleanLine(a.Acct)) + "\n")
	var tags []string
	if a.Bot {
		tags = append(tags, "bot")
	}
	if a.Locked {
		tags = append(tags, "approves followers")
	}
	if rel != nil {
		switch {
		case rel.Following && rel.FollowedBy:
			tags = append(tags, "you follow each other")
		case rel.Following:
			tags = append(tags, "you follow")
		case rel.Requested:
			tags = append(tags, "follow requested")
		case rel.FollowedBy:
			tags = append(tags, "follows you")
		}
		if rel.Blocking {
			tags = append(tags, "blocked")
		}
		if rel.Muting {
			tags = append(tags, "muted")
		}
	}
	if len(tags) > 0 {
		b.WriteString(t.Accent.Render(strings.Join(tags, " · ")) + "\n")
	}
	if a.Moved != nil {
		b.WriteString(t.Warn.Render("Moved to @"+CleanLine(a.Moved.Acct)) + "\n")
	}
	if note := HTMLToText(a.Note, false).Body; note != "" {
		b.WriteString("\n" + t.wrap(note, t.Width, ""))
	}
	if len(a.Fields) > 0 {
		b.WriteString("\n")
		w := 0
		for _, f := range a.Fields {
			if n := len([]rune(CleanLine(f.Name))); n > w {
				w = n
			}
		}
		for _, f := range a.Fields {
			val := HTMLToText(f.Value, false).Body
			mark := ""
			if f.VerifiedAt != "" {
				mark = " " + t.Good.Render(t.Sym("✓", "(verified)"))
			}
			b.WriteString(t.Muted.Render(fmt.Sprintf("%-*s", w, CleanLine(f.Name))) + "  " + CleanLine(val) + mark + "\n")
		}
	}
	b.WriteString("\n" + t.Faint.Render(fmt.Sprintf("%s%s · %s following · %s%s",
		Count(int64(a.StatusesCount)), pluralS(int64(a.StatusesCount), " post"), Count(int64(a.FollowingCount)),
		Count(int64(a.FollowersCount)), pluralS(int64(a.FollowersCount), " follower"))))
	if !a.CreatedAt.IsZero() {
		b.WriteString(t.Faint.Render(" · joined " + a.CreatedAt.Local().Format("Jan 2006")))
	}
	b.WriteString("\n")
	if a.URL != "" {
		b.WriteString(t.Faint.Render(CleanLine(a.URL)) + "\n")
	}
	return b.String()
}

// NotificationText is the one-line summary of an Activities entry, in the web
// app's words.
func NotificationText(n *api.Notification) string {
	who := CleanLine(n.Account.Name())
	switch n.Type {
	case "mention":
		if n.Status != nil && n.Status.Visibility == "direct" {
			return who + " sent you a direct message"
		}
		return who + " mentioned you"
	case "reblog":
		return who + " boosted your post"
	case "favourite":
		return who + " favorited your post"
	case "follow":
		return who + " followed you"
	case "follow_request":
		return who + " wants to follow you"
	case "poll":
		return "A poll you voted in or created has ended"
	case "status":
		return who + " just posted"
	case "update":
		return who + " edited a post you interacted with"
	case "quote":
		return who + " quoted your post"
	case "admin.sign_up":
		return who + " signed up"
	case "admin.report":
		return who + " filed a report"
	case "moderation_warning":
		return "You received a moderation warning"
	case "severed_relationships":
		return "Some of your follow relationships were severed"
	}
	return who + " · " + n.Type
}

// Notification draws one Activities entry.
func (t *Theme) Notification(n *api.Notification, index int, o StatusOpts) string {
	idx := ""
	if index > 0 {
		idx = fmt.Sprintf("@%d", index)
	}
	sym := map[string]string{"mention": "@", "reblog": "↻", "favourite": "♥", "follow": "+", "follow_request": "?", "poll": "▤", "status": "•", "update": "✎", "quote": "❝"}[n.Type]
	if sym == "" {
		sym = "•"
	}
	head := t.Index.Render(fmt.Sprintf("%-5s", idx)) + t.Accent.Render(t.Sym(sym+" ", "")) + NotificationText(n) + " " + t.Faint.Render("· "+Ago(n.CreatedAt))
	var b strings.Builder
	b.WriteString(head + "\n")
	if n.Status != nil {
		switch n.Type {
		case "mention", "status", "quote":
			o.Indent = 0
			o.Index = 0
			o.Marker = " "
			o.NoReplyLine = true
			full := t.Status(n.Status, o)
			// drop the author line: the head already says who
			if i := strings.IndexByte(full, '\n'); i >= 0 {
				full = full[i+1:]
			}
			b.WriteString(full)
		default:
			if a, title := n.Status.FilteredIn(o.Filter); (a == api.FilterActionWarn || a == api.FilterActionHide) && !o.Expand {
				b.WriteString("     " + t.Faint.Render("(filtered: "+CleanLine(title)+"; --expand shows it)") + "\n")
				break
			}
			// one line that fits beside the index column, at most 120 cells
			txt := strings.Join(strings.Fields(HTMLToText(n.Status.Content, false).Body), " ")
			limit := t.Width - 5
			if limit > 120 || limit <= 0 {
				limit = 120
			}
			if limit < 20 {
				limit = 20
			}
			b.WriteString("     " + t.Muted.Render(ansi.Truncate(txt, limit, "…")) + "\n")
		}
	}
	return b.String()
}

// pluralS is word, with an "s" unless n is 1.
func pluralS(n int64, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}
