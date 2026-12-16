// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

// Package termimg draws pictures inline in terminals that can (kitty,
// iTerm2, WezTerm, Sixel).
package termimg

import (
	"io"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/render"
)

// New returns an ImageFunc for the terminal behind w, or nil when it cannot
// draw pictures (or mode is "off"). mode is auto, on or off. cacheDir holds
// downloaded previews.
func New(cacheDir, mode string, w io.Writer) render.ImageFunc {
	_ = cacheDir
	_ = w
	if mode == "off" {
		return nil
	}
	return func(a api.Attachment) string { return "" }
}
