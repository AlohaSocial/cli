// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package termimg

import (
	"fmt"
	"image"
	"strings"
)

// The Sixel palette: a 6×6×6 colour cube (216 entries), which every Sixel
// terminal of note can hold, and which needs no per-picture quantising pass.
const cubeLevels = 6

func cubeIndex(r, g, b uint8) int {
	q := func(v uint8) int { return (int(v)*(cubeLevels-1) + 127) / 255 }
	return q(r)*cubeLevels*cubeLevels + q(g)*cubeLevels + q(b)
}

// sixelSeq encodes img as Sixel with the colour cube palette.
func sixelSeq(img *image.RGBA, tmux bool) string {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	idx := make([]int, w*h)
	used := map[int]bool{}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := img.RGBAAt(b.Min.X+x, b.Min.Y+y)
			i := -1 // transparent
			if c.A >= 128 {
				i = cubeIndex(c.R, c.G, c.B)
				used[i] = true
			}
			idx[y*w+x] = i
		}
	}
	var s strings.Builder
	s.WriteString("\x1bP0;1;0q")
	fmt.Fprintf(&s, "\"1;1;%d;%d", w, h)
	for i := 0; i < cubeLevels*cubeLevels*cubeLevels; i++ {
		if !used[i] {
			continue
		}
		r := i / (cubeLevels * cubeLevels)
		g := (i / cubeLevels) % cubeLevels
		bl := i % cubeLevels
		pct := func(v int) int { return v * 100 / (cubeLevels - 1) }
		fmt.Fprintf(&s, "#%d;2;%d;%d;%d", i, pct(r), pct(g), pct(bl))
	}
	row := make([]byte, w)
	for top := 0; top < h; top += 6 {
		// which colours appear in this band of six rows
		bandColors := map[int]bool{}
		for y := top; y < top+6 && y < h; y++ {
			for x := 0; x < w; x++ {
				if c := idx[y*w+x]; c >= 0 {
					bandColors[c] = true
				}
			}
		}
		first := true
		for c := 0; c < cubeLevels*cubeLevels*cubeLevels; c++ {
			if !bandColors[c] {
				continue
			}
			if !first {
				s.WriteByte('$')
			}
			first = false
			for x := 0; x < w; x++ {
				var bits byte
				for k := 0; k < 6 && top+k < h; k++ {
					if idx[(top+k)*w+x] == c {
						bits |= 1 << k
					}
				}
				row[x] = '?' + bits
			}
			fmt.Fprintf(&s, "#%d", c)
			writeRLE(&s, row)
		}
		s.WriteByte('-')
	}
	s.WriteString("\x1b\\")
	if tmux {
		return tmuxWrap(s.String())
	}
	return s.String()
}

// writeRLE writes one sixel row with run-length encoding (!n<char>).
func writeRLE(s *strings.Builder, row []byte) {
	for i := 0; i < len(row); {
		j := i
		for j < len(row) && row[j] == row[i] {
			j++
		}
		n := j - i
		if n > 3 {
			fmt.Fprintf(s, "!%d%c", n, row[i])
		} else {
			for k := 0; k < n; k++ {
				s.WriteByte(row[i])
			}
		}
		i = j
	}
}
