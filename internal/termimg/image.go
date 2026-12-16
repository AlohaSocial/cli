// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package termimg

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	_ "image/gif" // register decoders
	_ "image/jpeg"
	_ "image/png"
)

// pixelsPerCell is the assumed width of one terminal cell in pixels.
const pixelsPerCell = 10

// maxPixels guards against decompression bombs in a preview.
const maxPixels = 40_000_000

func decode(data []byte) (image.Image, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > maxPixels {
		return nil, errors.New("picture too large")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	return img, err
}

// fit scales img down (never up) to at most cols cells wide, keeping the
// aspect ratio, with an area average so thin lines do not shimmer.
func fit(img image.Image, cols int) *image.RGBA {
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	maxW := cols * pixelsPerCell
	maxH := maxW // keep tall pictures from filling the screen
	w, h := sw, sh
	if w > maxW {
		h = h * maxW / w
		w = maxW
	}
	if h > maxH {
		w = w * maxH / h
		h = maxH
	}
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		y0 := b.Min.Y + y*sh/h
		y1 := b.Min.Y + (y+1)*sh/h
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < w; x++ {
			x0 := b.Min.X + x*sw/w
			x1 := b.Min.X + (x+1)*sw/w
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var r, g, bl, a, n uint64
			// sample at most 4×4 points per output pixel: fast and good enough
			stepY := (y1 - y0 + 3) / 4
			stepX := (x1 - x0 + 3) / 4
			for yy := y0; yy < y1; yy += stepY {
				for xx := x0; xx < x1; xx += stepX {
					cr, cg, cb, ca := img.At(xx, yy).RGBA()
					r += uint64(cr)
					g += uint64(cg)
					bl += uint64(cb)
					a += uint64(ca)
					n++
				}
			}
			dst.SetRGBA(x, y, color.RGBA{uint8(r / n >> 8), uint8(g / n >> 8), uint8(bl / n >> 8), uint8(a / n >> 8)})
		}
	}
	return dst
}
