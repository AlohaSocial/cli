// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

var audiences = []string{"", "public", "unlisted", "private", "direct"}

func audienceLabel(v string) string {
	switch v {
	case "":
		return "your default"
	case "private":
		return "followers"
	}
	return v
}

// composer is the new-post / reply / edit form.
type composer struct {
	text        textarea.Model
	cw          textinput.Model
	attach      textinput.Model
	field       int // 0 text, 1 content warning, 2 attachment path
	showCW      bool
	visibility  string
	media       []string
	replyTo     string
	quote       string
	editID      string
	context     string // "Replying to …", "Quoting …", "Editing your post"
	max         int
	sending     bool
	err         string
	clean       string // what the form held when it opened
	audienceSet bool   // the writer chose the audience
	leaving     bool   // Esc was pressed once with unsent text
	canKeep     bool   // the text can be kept as a draft
}

func newComposer(max int) *composer {
	ta := textarea.New()
	ta.Placeholder = "What's on your mind?"
	ta.ShowLineNumbers = false
	ta.CharLimit = 0
	ta.Prompt = ""
	// no highlighted cursor line: Frank prefers subtle controls
	ta.FocusedStyle.CursorLine = lipgloss.NewStyle()
	ta.FocusedStyle.Base = lipgloss.NewStyle()
	ta.Focus()
	cw := textinput.New()
	cw.Placeholder = "Content warning"
	cw.Prompt = "CW: "
	at := textinput.New()
	at.Placeholder = "path/to/picture.jpg (Enter adds it)"
	at.Prompt = "Attach: "
	if max <= 0 {
		max = 500
	}
	return &composer{text: ta, cw: cw, attach: at, max: max}
}

func (c *composer) setSize(w, h int) {
	if w < 20 {
		w = 20
	}
	c.text.SetWidth(w)
	c.cw.Width = w - 6
	c.attach.Width = w - 10
	lines := h - 8
	if lines < 3 {
		lines = 3
	}
	c.text.SetHeight(lines)
}

func (c *composer) focusField(i int) {
	c.field = i
	c.text.Blur()
	c.cw.Blur()
	c.attach.Blur()
	switch i {
	case 0:
		c.text.Focus()
	case 1:
		c.cw.Focus()
	case 2:
		c.attach.Focus()
	}
}

var urlInText = regexp.MustCompile(`https?://\S+`)
var remoteMention = regexp.MustCompile(`(@[\w.]+)@[\w.-]+\w`)

// length counts as Mastodon does: links are 23 characters, remote mentions count their user part.
func (c *composer) length() int {
	t := urlInText.ReplaceAllString(c.text.Value(), strings.Repeat("x", 23))
	t = remoteMention.ReplaceAllString(t, "$1")
	n := len([]rune(t))
	if c.showCW {
		n += len([]rune(c.cw.Value()))
	}
	return n
}

func (c *composer) request() PostRequest {
	r := PostRequest{Text: c.text.Value(), Visibility: c.visibility, InReplyTo: c.replyTo, Quote: c.quote, Media: c.media}
	if c.showCW {
		r.SpoilerText = strings.TrimSpace(c.cw.Value())
	}
	return r
}

func (c *composer) state() string {
	return strings.Join(append([]string{strings.TrimSpace(c.text.Value()), c.cw.Value()}, c.media...), "\x00")
}

// markClean remembers the form as it is, so that only real changes are asked about.
func (c *composer) markClean() { c.clean = c.state() }

// mayLeave says whether the composer can close without losing anything. The
// first time there is unsent text it says so; the second time it agrees.
func (c *composer) mayLeave(key string) bool {
	if c.leaving || c.state() == c.clean {
		return true
	}
	c.leaving = true
	c.err = "This is not sent yet: " + key + " again throws it away, ctrl+s sends it"
	if c.canKeep {
		c.err += ", ctrl+d keeps it as a draft"
	}
	c.err += "."
	return false
}

// update handles a key in the composer. It returns done=true when the
// composer should close (cancelled), and send=true to publish.
func (c *composer) update(msg tea.Msg) (cmd tea.Cmd, send, cancel, editor bool) {
	if k, ok := msg.(tea.KeyMsg); ok {
		if k.String() == "esc" {
			return nil, false, c.mayLeave("esc"), false
		}
		if c.leaving {
			c.leaving, c.err = false, ""
		}
		switch k.String() {
		case "ctrl+s", "alt+enter":
			return nil, true, false, false
		case "ctrl+e":
			return nil, false, false, true
		case "ctrl+w":
			c.showCW = !c.showCW
			if c.showCW {
				c.focusField(1)
			} else {
				c.focusField(0)
			}
			return nil, false, false, false
		case "ctrl+o":
			if c.editID != "" {
				return nil, false, false, false
			}
			c.audienceSet = true
			for i, a := range audiences {
				if a == c.visibility {
					c.visibility = audiences[(i+1)%len(audiences)]
					break
				}
			}
			return nil, false, false, false
		case "ctrl+t":
			if c.editID == "" {
				c.focusField(2)
			}
			return nil, false, false, false
		case "tab":
			next := (c.field + 1) % 3
			if next == 1 && !c.showCW {
				next = 2
			}
			if next == 2 && c.editID != "" {
				next = 0
			}
			c.focusField(next)
			return nil, false, false, false
		case "enter":
			if c.field == 2 {
				p := strings.TrimSpace(c.attach.Value())
				if p != "" {
					if strings.HasPrefix(p, "~/") {
						if home, err := os.UserHomeDir(); err == nil {
							p = filepath.Join(home, p[2:])
						}
					}
					if _, err := os.Stat(p); err != nil {
						c.err = "cannot attach: " + err.Error()
					} else {
						c.media = append(c.media, p)
						c.err = ""
					}
				}
				c.attach.SetValue("")
				c.focusField(0)
				return nil, false, false, false
			}
			if c.field == 1 {
				c.focusField(0)
				return nil, false, false, false
			}
		}
	}
	switch c.field {
	case 1:
		c.cw, cmd = c.cw.Update(msg)
	case 2:
		c.attach, cmd = c.attach.Update(msg)
	default:
		c.text, cmd = c.text.Update(msg)
	}
	return cmd, false, false, false
}

func (c *composer) view(m *Model, w int) string {
	th := m.theme
	var b strings.Builder
	title := "New post"
	if c.editID != "" {
		title = "Edit post"
	}
	b.WriteString(th.Heading.Render(title) + "\n")
	if c.context != "" {
		b.WriteString(th.Faint.Render(truncate(c.context, w)) + "\n")
	}
	b.WriteString("\n")
	if c.showCW {
		b.WriteString(c.cw.View() + "\n")
	}
	b.WriteString(c.text.View() + "\n")
	if c.field == 2 {
		b.WriteString(c.attach.View() + "\n")
	}
	for _, p := range c.media {
		b.WriteString(th.Muted.Render("["+filepath.Base(p)+"]") + " ")
	}
	if len(c.media) > 0 {
		b.WriteString("\n")
	}
	n := c.length()
	count := fmt.Sprintf("%d/%d", n, c.max)
	if n > c.max {
		count = th.Bad.Render(count)
	} else {
		count = th.Faint.Render(count)
	}
	aud := th.Faint.Render("audience: " + audienceLabel(c.visibility))
	b.WriteString(count + "  " + aud + "\n")
	if c.err != "" {
		b.WriteString(th.Bad.Render(c.err) + "\n")
	}
	if c.sending {
		b.WriteString(th.Muted.Render("Sending …") + "\n")
	}
	keys := "ctrl+s send · esc cancel · ctrl+e editor · ctrl+w warning · ctrl+o audience · ctrl+t attach · tab next field"
	if c.canKeep {
		keys = strings.Replace(keys, " · esc", " · ctrl+d keep as draft · esc", 1)
	}
	if c.editID != "" {
		keys = "ctrl+s save · esc cancel · ctrl+e editor · ctrl+w warning"
	}
	b.WriteString(th.Faint.Render(wrapPlain(keys, w)))
	return b.String()
}
