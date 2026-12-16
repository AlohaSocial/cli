// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package termimg

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alohasocial/cli/internal/api"
)

func envOf(m map[string]string) Env { return func(k string) string { return m[k] } }

func TestDetect(t *testing.T) {
	cases := []struct {
		env  map[string]string
		mode string
		want Protocol
	}{
		{map[string]string{"TERM": "xterm-kitty"}, "auto", Kitty},
		{map[string]string{"KITTY_WINDOW_ID": "1", "TERM": "xterm-256color"}, "auto", Kitty},
		{map[string]string{"TERM": "xterm-ghostty"}, "auto", Kitty},
		{map[string]string{"TERM_PROGRAM": "iTerm.app"}, "auto", ITerm2},
		{map[string]string{"LC_TERMINAL": "iTerm2"}, "auto", ITerm2},
		{map[string]string{"TERM_PROGRAM": "WezTerm"}, "auto", ITerm2},
		{map[string]string{"TERM": "foot"}, "auto", Sixel},
		{map[string]string{"TERM": "mlterm"}, "auto", Sixel},
		{map[string]string{"TERM": "xterm-256color", "TERM_PROGRAM": "Apple_Terminal"}, "auto", None},
		{map[string]string{"TERM": "xterm-256color"}, "on", Sixel},
		{map[string]string{"TERM": "xterm-kitty"}, "off", None},
		{map[string]string{"TERM": "dumb"}, "on", None},
		{map[string]string{"TERM": "xterm-256color", "ALOHA_IMAGES": "kitty"}, "auto", Kitty},
		{map[string]string{"TERM": "xterm-kitty", "ALOHA_IMAGES": "off"}, "auto", None},
	}
	for _, c := range cases {
		if got := Detect(envOf(c.env), c.mode); got != c.want {
			t.Errorf("Detect(%v, %s) = %s, want %s", c.env, c.mode, got, c.want)
		}
	}
}

func testImage(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x * 255 / w), uint8(y * 255 / h), 128, 255})
		}
	}
	return img
}

func pngBytes(img image.Image) []byte {
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func TestFitKeepsAspectAndNeverUpscales(t *testing.T) {
	small := fit(testImage(50, 20), 30)
	if small.Bounds().Dx() != 50 || small.Bounds().Dy() != 20 {
		t.Errorf("upscaled: %v", small.Bounds())
	}
	wide := fit(testImage(2000, 1000), 30)
	if wide.Bounds().Dx() != 300 || wide.Bounds().Dy() != 150 {
		t.Errorf("wide: %v", wide.Bounds())
	}
	tall := fit(testImage(500, 2000), 30)
	if tall.Bounds().Dy() != 300 || tall.Bounds().Dx() != 75 {
		t.Errorf("tall: %v", tall.Bounds())
	}
}

func TestKittySequence(t *testing.T) {
	img := testImage(300, 300)
	seq := kittySeq(img, 20, false)
	if !strings.HasPrefix(seq, "\x1b_Gf=100,a=T,q=2,c=20,m=") || !strings.HasSuffix(seq, "\x1b\\") {
		t.Fatalf("bad kitty sequence start/end: %q…", seq[:40])
	}
	// reassemble the chunks and check they are the PNG
	var payload strings.Builder
	parts := strings.Split(seq, "\x1b\\")
	for i, p := range parts[:len(parts)-1] {
		semi := strings.IndexByte(p, ';')
		payload.WriteString(p[semi+1:])
		last := i == len(parts)-2
		if last != strings.Contains(p[:semi], "m=0") {
			t.Errorf("chunk %d: wrong m= flag in %q", i, p[:semi])
		}
	}
	data, err := base64.StdEncoding.DecodeString(payload.String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := png.Decode(bytes.NewReader(data)); err != nil {
		t.Fatalf("payload is not a PNG: %v", err)
	}
	tm := kittySeq(img, 20, true)
	if !strings.HasPrefix(tm, "\x1bPtmux;\x1b\x1b_G") {
		t.Errorf("tmux passthrough missing: %q", tm[:20])
	}
}

func TestITermSequence(t *testing.T) {
	seq := itermSeq(testImage(40, 40), 15, false)
	if !strings.HasPrefix(seq, "\x1b]1337;File=inline=1;size=") || !strings.Contains(seq, "width=15") || !strings.HasSuffix(seq, "\a") {
		t.Fatalf("bad iTerm2 sequence: %q", seq[:60])
	}
}

func TestSixelSequence(t *testing.T) {
	img := fit(testImage(64, 13), 30)
	seq := sixelSeq(img, false)
	if !strings.HasPrefix(seq, "\x1bP0;1;0q\"1;1;64;13") || !strings.HasSuffix(seq, "\x1b\\") {
		t.Fatalf("bad sixel framing: %q", seq[:30])
	}
	// 13 rows → three bands of six
	body := strings.TrimSuffix(seq, "\x1b\\")
	if n := strings.Count(body, "-"); n != 3 {
		t.Errorf("bands = %d", n)
	}
	for _, r := range body[len("\x1bP"):] {
		if r == 0x1b {
			t.Fatal("ESC inside the sixel body")
		}
	}
	var s strings.Builder
	writeRLE(&s, []byte("????????A"))
	if s.String() != "!8?A" {
		t.Errorf("rle = %q", s.String())
	}
}

func TestDrawDownloadsPreviewOnlyAndCaches(t *testing.T) {
	var hits int32
	var paths []string
	img := pngBytes(testImage(120, 80))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		paths = append(paths, r.URL.Path)
		if r.URL.Path == "/broken.png" {
			w.Write([]byte("not a picture"))
			return
		}
		w.Write(img)
	}))
	defer srv.Close()
	dir := t.TempDir()
	d := NewDrawer(Config{Protocol: Kitty, CacheDir: dir, Cols: 20})
	a := api.Attachment{Type: "image", URL: srv.URL + "/original.png", PreviewURL: srv.URL + "/small.png"}
	s1 := d.Draw(a)
	s2 := d.Draw(a)
	if s1 == "" || s1 != s2 || !strings.HasSuffix(s1, "\n") {
		t.Fatalf("draw failed or differs: %d %d", len(s1), len(s2))
	}
	if hits != 1 || paths[0] != "/small.png" {
		t.Fatalf("hits %d paths %v (originals must not be fetched, previews cached)", hits, paths)
	}
	if d.Draw(api.Attachment{Type: "audio", PreviewURL: srv.URL + "/x.png"}) != "" {
		t.Error("audio drawn")
	}
	if d.Draw(api.Attachment{Type: "image", PreviewURL: srv.URL + "/broken.png"}) != "" {
		t.Error("undecodable picture drawn")
	}
	if d.Draw(api.Attachment{Type: "image", PreviewURL: "file:///etc/passwd"}) != "" {
		t.Error("non-http URL fetched")
	}
}

func TestCacheTrim(t *testing.T) {
	dir := t.TempDir()
	c := newCache(dir, 2500, http.DefaultClient)
	_ = os.MkdirAll(c.dir, 0o700)
	for i, name := range []string{"a", "b", "c"} {
		p := filepath.Join(c.dir, name)
		_ = os.WriteFile(p, make([]byte, 1000), 0o600)
		ts := time.Now().Add(time.Duration(i-10) * time.Minute)
		_ = os.Chtimes(p, ts, ts)
	}
	c.trim()
	if _, err := os.Stat(filepath.Join(c.dir, "a")); !os.IsNotExist(err) {
		t.Error("oldest file kept")
	}
	if _, err := os.Stat(filepath.Join(c.dir, "c")); err != nil {
		t.Error("newest file removed")
	}
}
