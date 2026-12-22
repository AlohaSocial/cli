// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

// Package termimg draws pictures inline in terminals that can (kitty,
// Ghostty, iTerm2, WezTerm, Sixel terminals).
package termimg

import (
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/render"
)

// Protocol is how a terminal takes pictures.
type Protocol int

// The protocols termimg can speak.
const (
	None Protocol = iota
	Kitty
	ITerm2
	Sixel
)

func (p Protocol) String() string {
	switch p {
	case Kitty:
		return "kitty"
	case ITerm2:
		return "iterm2"
	case Sixel:
		return "sixel"
	}
	return "none"
}

// Env is the environment Detect looks at; a function so tests can fake it.
type Env func(string) string

// Detect picks a protocol from the environment alone. It never sends a query
// to the terminal: an unanswered query would block, and a stray answer would
// land in the person's input. mode "on" also allows Sixel for terminals that
// cannot be recognised from the environment. ALOHA_IMAGES=kitty|iterm2|sixel
// forces a protocol.
func Detect(env Env, mode string) Protocol {
	if mode == "off" {
		return None
	}
	switch strings.ToLower(env("ALOHA_IMAGES")) {
	case "off":
		return None
	case "kitty":
		return Kitty
	case "iterm2", "iterm":
		return ITerm2
	case "sixel":
		return Sixel
	}
	t := env("TERM")
	prog := env("TERM_PROGRAM")
	switch {
	case t == "dumb":
		return None
	case t == "xterm-kitty" || env("KITTY_WINDOW_ID") != "":
		return Kitty
	case t == "xterm-ghostty" || prog == "ghostty" || env("GHOSTTY_RESOURCES_DIR") != "":
		return Kitty
	case prog == "iTerm.app" || env("LC_TERMINAL") == "iTerm2" || prog == "WezTerm" || env("WEZTERM_EXECUTABLE") != "":
		return ITerm2
	case strings.Contains(t, "mlterm") || strings.HasPrefix(t, "foot") || prog == "contour" || strings.Contains(t, "sixel"):
		return Sixel
	case env("KONSOLE_VERSION") != "":
		return Sixel
	}
	if mode == "on" {
		return Sixel
	}
	return None
}

// Config is everything a Drawer needs.
type Config struct {
	Protocol Protocol
	CacheDir string
	CacheMB  int
	// Cols is how many terminal cells wide a picture may be.
	Cols int
	// Tmux wraps the sequence in tmux's passthrough.
	Tmux bool
	HTTP *http.Client
}

// Drawer renders attachments for one terminal.
type Drawer struct {
	cfg   Config
	cache *cache
}

// NewDrawer makes a Drawer.
func NewDrawer(cfg Config) *Drawer {
	if cfg.HTTP == nil {
		cfg.HTTP = &http.Client{Timeout: 15 * time.Second}
	}
	if cfg.Cols <= 0 {
		cfg.Cols = 30
	}
	if cfg.CacheMB <= 0 {
		cfg.CacheMB = 200
	}
	return &Drawer{cfg: cfg, cache: newCache(cfg.CacheDir, int64(cfg.CacheMB)<<20, cfg.HTTP)}
}

// New returns an ImageFunc for the terminal behind w, or nil when it cannot
// draw pictures (or mode is "off"). mode is auto, on or off. cacheDir holds
// downloaded previews, at most cacheMB of them (0 for the default);
// ALOHA_IMAGE_CACHE_MB overrides that.
func New(cacheDir string, cacheMB int, mode string, w io.Writer) render.ImageFunc {
	p := Detect(os.Getenv, mode)
	if p == None {
		return nil
	}
	width := 80
	if f, ok := w.(*os.File); ok {
		if cw, _, err := term.GetSize(int(f.Fd())); err == nil && cw > 0 {
			width = cw
		}
	}
	cols := width / 3
	if cols > 40 {
		cols = 40
	}
	if cols < 12 {
		cols = 12
	}
	if mb, err := strconv.Atoi(os.Getenv("ALOHA_IMAGE_CACHE_MB")); err == nil && mb > 0 {
		cacheMB = mb
	}
	d := NewDrawer(Config{Protocol: p, CacheDir: cacheDir, CacheMB: cacheMB, Cols: cols, Tmux: os.Getenv("TMUX") != ""})
	return d.Draw
}

// Draw returns the sequence that shows a's preview, or "" when there is
// nothing to show (no preview, a failed download, an undecodable format).
// It only ever fetches the preview, never the original.
func (d *Drawer) Draw(a api.Attachment) string {
	if a.Type != "image" && a.Type != "gifv" && a.Type != "video" {
		return ""
	}
	u := a.PreviewURL
	if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
		return ""
	}
	data, err := d.cache.get(u)
	if err != nil {
		return ""
	}
	img, err := decode(data)
	if err != nil {
		return ""
	}
	small := fit(img, d.cfg.Cols)
	var seq string
	switch d.cfg.Protocol {
	case Kitty:
		seq = kittySeq(small, d.cfg.Cols, d.cfg.Tmux)
	case ITerm2:
		seq = itermSeq(small, d.cfg.Cols, d.cfg.Tmux)
	case Sixel:
		seq = sixelSeq(small, d.cfg.Tmux)
	}
	if seq == "" {
		return ""
	}
	return seq + "\n"
}
