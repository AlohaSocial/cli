// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

// Package render turns API entities into text for the terminal.
package render

import (
	"strings"
	"unicode"
)

// Clean removes everything from server-supplied text that a terminal would
// act on rather than print: ESC and the other C0 controls (except newline and
// tab), C1 controls, DEL, and the Unicode bidi overrides and isolates that can
// make text read differently from what it is. Posts are written by strangers;
// an escape sequence in one must not move the cursor, retitle the window,
// write to the clipboard (OSC 52) or plant a hyperlink (OSC 8).
func Clean(s string) string {
	if s == "" {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\n' || r == '\t':
			b.WriteRune(r)
		case r == '\r':
			// dropped: a bare CR returns to the start of the line and overwrites it
		case r < 0x20 || r == 0x7f:
			// C0 controls including ESC
		case r >= 0x80 && r <= 0x9f:
			// C1 controls (CSI, OSC, … as single code points)
		case isBidiControl(r):
		case r == unicode.ReplacementChar:
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// CleanLine is Clean plus newlines and tabs turned into spaces, for one-line fields
// (names, titles, alt text in placeholders).
func CleanLine(s string) string {
	s = Clean(s)
	s = strings.NewReplacer("\n", " ", "\t", " ").Replace(s)
	return strings.TrimSpace(s)
}

func isBidiControl(r rune) bool {
	switch r {
	case '\u202a', '\u202b', '\u202c', '\u202d', '\u202e', // LRE RLE PDF LRO RLO
		'\u2066', '\u2067', '\u2068', '\u2069', // LRI RLI FSI PDI
		'\u200e', '\u200f', '\u061c': // LRM RLM ALM
		return true
	}
	return false
}
