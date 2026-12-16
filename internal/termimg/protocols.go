// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package termimg

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"strings"
)

func encodePNG(img image.Image) []byte {
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, img); err != nil {
		return nil
	}
	return buf.Bytes()
}

// tmuxWrap passes a sequence through tmux to the outer terminal (needs
// `set -g allow-passthrough on` in tmux ≥ 3.3).
func tmuxWrap(seq string) string {
	return "\x1bPtmux;" + strings.ReplaceAll(seq, "\x1b", "\x1b\x1b") + "\x1b\\"
}

// kittySeq is the kitty graphics protocol: PNG, transmitted and shown at once
// (a=T), scaled to cols cells, quiet (q=2: the terminal sends no answer), in
// chunks of 4096 base64 bytes.
func kittySeq(img image.Image, cols int, tmux bool) string {
	data := encodePNG(img)
	if data == nil {
		return ""
	}
	enc := base64.StdEncoding.EncodeToString(data)
	var b strings.Builder
	const chunk = 4096
	for i := 0; i < len(enc); i += chunk {
		end := i + chunk
		if end > len(enc) {
			end = len(enc)
		}
		more := 1
		if end == len(enc) {
			more = 0
		}
		var s string
		if i == 0 {
			s = fmt.Sprintf("\x1b_Gf=100,a=T,q=2,c=%d,m=%d;%s\x1b\\", cols, more, enc[i:end])
		} else {
			s = fmt.Sprintf("\x1b_Gm=%d;%s\x1b\\", more, enc[i:end])
		}
		if tmux {
			s = tmuxWrap(s)
		}
		b.WriteString(s)
	}
	return b.String()
}

// itermSeq is iTerm2's inline image protocol (also WezTerm).
func itermSeq(img image.Image, cols int, tmux bool) string {
	data := encodePNG(img)
	if data == nil {
		return ""
	}
	s := fmt.Sprintf("\x1b]1337;File=inline=1;size=%d;width=%d;preserveAspectRatio=1:%s\a",
		len(data), cols, base64.StdEncoding.EncodeToString(data))
	if tmux {
		s = tmuxWrap(s)
	}
	return s
}
