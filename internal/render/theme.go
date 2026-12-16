// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package render

import (
	"io"
	"os"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// Aloha's coral accent, as in the Qt and Apple apps (light / dark).
var (
	Accent    = lipgloss.AdaptiveColor{Light: "#d2542a", Dark: "#ff8c5a"}
	Muted     = lipgloss.AdaptiveColor{Light: "#6b6b70", Dark: "#8e8e96"}
	Faint     = lipgloss.AdaptiveColor{Light: "#9a9aa0", Dark: "#5f5f66"}
	Good      = lipgloss.AdaptiveColor{Light: "#2f7d4f", Dark: "#6fcf97"}
	Warn      = lipgloss.AdaptiveColor{Light: "#a15c00", Dark: "#f2b84b"}
	Bad       = lipgloss.AdaptiveColor{Light: "#b42318", Dark: "#ff7b72"}
	LinkColor = lipgloss.AdaptiveColor{Light: "#1f5fa8", Dark: "#7cb7ff"}
)

// Theme is the set of styles one output uses. With colour off every style
// renders its text unchanged.
type Theme struct {
	R     *lipgloss.Renderer
	Color bool
	Plain bool // no box drawing, no emoji, no colour (screen readers)
	Width int

	Name    lipgloss.Style
	Handle  lipgloss.Style
	Muted   lipgloss.Style
	Faint   lipgloss.Style
	Accent  lipgloss.Style
	Good    lipgloss.Style
	Warn    lipgloss.Style
	Bad     lipgloss.Style
	Link    lipgloss.Style
	Tag     lipgloss.Style
	Index   lipgloss.Style
	Heading lipgloss.Style
	Bold    lipgloss.Style
}

// NewTheme builds the styles for w. color says whether to use colour at all.
func NewTheme(w io.Writer, color, plain bool, width int) *Theme {
	r := lipgloss.NewRenderer(w)
	if !color || plain {
		r.SetColorProfile(termenv.Ascii)
	} else if f, ok := w.(*os.File); ok {
		r.SetOutput(termenv.NewOutput(f))
	}
	if width <= 0 {
		width = 80
	}
	t := &Theme{R: r, Color: color && !plain, Plain: plain, Width: width}
	s := r.NewStyle
	t.Name = s().Bold(true)
	t.Handle = s().Foreground(Muted)
	t.Muted = s().Foreground(Muted)
	t.Faint = s().Foreground(Faint)
	t.Accent = s().Foreground(Accent)
	t.Good = s().Foreground(Good)
	t.Warn = s().Foreground(Warn)
	t.Bad = s().Foreground(Bad)
	t.Link = s().Foreground(LinkColor)
	t.Tag = s().Foreground(Accent)
	t.Index = s().Foreground(Faint)
	t.Heading = s().Bold(true).Foreground(Accent)
	t.Bold = s().Bold(true)
	return t
}

// Sym picks a symbol, or its plain-text stand-in in plain mode.
func (t *Theme) Sym(fancy, plain string) string {
	if t.Plain {
		return plain
	}
	return fancy
}
