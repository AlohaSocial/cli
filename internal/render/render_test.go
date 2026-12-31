// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package render

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/api/mocktest"
)

var update = flag.Bool("update", false, "rewrite golden files")

func TestCleanStripsTerminalControls(t *testing.T) {
	cases := map[string]string{
		"plain text":                          "plain text",
		"line\nbreak\ttab":                    "line\nbreak\ttab",
		"red \x1b[31mtext\x1b[0m":             "red [31mtext[0m",
		"clip \x1b]52;c;ZXZpbA==\x07 done":    "clip ]52;c;ZXZpbA== done",
		"link \x1b]8;;https://evil\x1b\\x":    "link ]8;;https://evil\\x",
		"c1 \u009b31m csi":                    "c1 31m csi",
		"bidi \u202eexe.txt\u202c":            "bidi exe.txt",
		"isolate \u2066a\u2069 and \u200fRLM": "isolate a and RLM",
		"cr\roverwrite":                       "croverwrite",
		"del\x7f":                             "del",
		"umlauts äöü and emoji 🌅":             "umlauts äöü and emoji 🌅",
	}
	for in, want := range cases {
		if got := Clean(in); got != want {
			t.Errorf("Clean(%q) = %q, want %q", in, got, want)
		}
	}
	if got := CleanLine(" a\nb\tc "); got != "a b c" {
		t.Errorf("CleanLine = %q", got)
	}
}

func TestHTMLToText(t *testing.T) {
	src := `<p>Hello <span class="h-card"><a href="https://x.example/@aiko" class="u-url mention">@<span>aiko</span></a></span>, see ` +
		`<a href="https://example.org/a/very/long/path"><span class="invisible">https://</span><span class="ellipsis">example.org/a/very</span><span class="invisible">/long/path</span></a>` +
		` and <a href="https://cloud.example/tags/news" class="mention hashtag">#<span>news</span></a></p><p>Second<br>line</p>` +
		`<blockquote><p>quoted</p></blockquote><ul><li>one</li><li>two</li></ul><script>alert(1)</script>`
	got := HTMLToText(src, true)
	want := "Hello @aiko, see example.org/a/very…[1] and #news\n\nSecond\nline\n\n│ quoted\n\n• one\n• two"
	if got.Body != want {
		t.Errorf("body =\n%q\nwant\n%q", got.Body, want)
	}
	if len(got.Links) != 1 || got.Links[0].URL != "https://example.org/a/very/long/path" || got.Links[0].Mismatch {
		t.Errorf("links = %+v", got.Links)
	}
	// link safety: the text names one host, the link goes to another
	ph := HTMLToText(`<a href="https://evil.example/login">bank.example/login</a>`, false)
	if len(ph.Links) != 1 || !ph.Links[0].Mismatch {
		t.Errorf("mismatch not flagged: %+v", ph.Links)
	}
	same := HTMLToText(`<a href="https://www.bank.example/login">bank.example/login</a>`, false)
	if same.Links[0].Mismatch {
		t.Error("www. prefix flagged as mismatch")
	}
	// escape sequences hidden in entities are stripped too
	esc := HTMLToText("<p>a&#27;[2Jb</p>", false)
	if strings.ContainsRune(esc.Body, 0x1b) {
		t.Errorf("ESC survived: %q", esc.Body)
	}
	if HTMLToText("no markup", false).Body != "no markup" {
		t.Error("plain passthrough")
	}
}

func TestAgoAndCount(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	Now = func() time.Time { return now }
	defer func() { Now = time.Now }()
	cases := map[time.Duration]string{3 * time.Second: "now", 30 * time.Second: "30s", 5 * time.Minute: "5m", 3 * time.Hour: "3h", 50 * time.Hour: "2d"}
	for d, want := range cases {
		if got := Ago(now.Add(-d)); got != want {
			t.Errorf("Ago(-%s) = %q, want %q", d, got, want)
		}
	}
	for n, want := range map[int64]string{999: "999", 1234: "1.2K", 34567: "34K", 1500000: "1.5M"} {
		if got := Count(n); got != want {
			t.Errorf("Count(%d) = %q", n, got)
		}
	}
}

func timelineStatuses(t *testing.T) []api.Status {
	b, err := json.Marshal(mocktest.Timeline())
	if err != nil {
		t.Fatal(err)
	}
	var sts []api.Status
	if err := json.Unmarshal(b, &sts); err != nil {
		t.Fatal(err)
	}
	return sts
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test -update)", err)
	}
	if got != string(want) {
		t.Errorf("%s differs:\n--- got\n%s\n--- want\n%s", name, got, want)
	}
}

func TestStatusPlainGolden(t *testing.T) {
	Now = func() time.Time { return time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC) }
	defer func() { Now = time.Now }()
	var buf bytes.Buffer
	th := NewTheme(&buf, false, true, 80)
	var out strings.Builder
	for i, st := range timelineStatuses(t) {
		st := st
		out.WriteString(th.Status(&st, StatusOpts{Index: i + 1, Footnotes: true}))
		out.WriteString("\n")
	}
	got := out.String()
	if strings.ContainsRune(got, 0x1b) {
		t.Error("plain output contains escape sequences")
	}
	golden(t, "timeline_plain.txt", got)
}

func TestStatusExpandAndImages(t *testing.T) {
	var buf bytes.Buffer
	th := NewTheme(&buf, false, true, 80)
	sts := timelineStatuses(t)
	cw := sts[2]
	hidden := th.Status(&cw, StatusOpts{})
	if strings.Contains(hidden, "bank.example") || !strings.Contains(hidden, "content hidden") {
		t.Errorf("CW not folded:\n%s", hidden)
	}
	shown := th.Status(&cw, StatusOpts{Expand: true, Footnotes: true})
	if !strings.Contains(shown, "the link goes to evil.example") {
		t.Errorf("mismatch warning missing:\n%s", shown)
	}
	calls := 0
	img := func(a api.Attachment) string { calls++; return "<IMG>" }
	media := sts[0]
	out := th.Status(&media, StatusOpts{Images: img})
	if calls != 1 || !strings.Contains(out, "<IMG>") {
		t.Errorf("image func not used: %d\n%s", calls, out)
	}
	media.Sensitive = true
	calls = 0
	out = th.Status(&media, StatusOpts{Images: img})
	if calls != 0 || !strings.Contains(out, "sensitive") {
		t.Errorf("sensitive media drawn: %d\n%s", calls, out)
	}
}

func TestNotificationText(t *testing.T) {
	n := &api.Notification{Type: "favourite", Account: api.Account{DisplayName: "Aiko"}}
	if NotificationText(n) != "Aiko favorited your post" {
		t.Error(NotificationText(n))
	}
	n.Type = "follow_request"
	if NotificationText(n) != "Aiko wants to follow you" {
		t.Error(NotificationText(n))
	}
}

func TestNotificationSummaryFitsTheWidth(t *testing.T) {
	th := NewTheme(&bytes.Buffer{}, false, false, 60)
	st := &api.Status{Content: "<p>Rose-coloured dawn from the ridge above the lake. Took three tries to be up early enough. #photography #mountains</p>"}
	n := &api.Notification{Type: "reblog", Account: api.Account{Username: "aiko", Acct: "aiko", DisplayName: "Aiko"}, Status: st}
	lines := strings.Split(strings.TrimRight(th.Notification(n, 1, StatusOpts{}), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("want a head and one summary line, got %d:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	if w := ansi.StringWidth(lines[1]); w > 60 {
		t.Errorf("summary is %d cells wide on a 60-cell terminal: %q", w, lines[1])
	}
	if !strings.HasSuffix(lines[1], "…") {
		t.Errorf("a cut summary ends with an ellipsis: %q", lines[1])
	}
}

func TestUnlistedIsCalledUnlisted(t *testing.T) {
	st := &api.Status{ID: "1", Visibility: "unlisted", Content: "<p>x</p>", FavouritesCount: 2}
	out := NewTheme(&strings.Builder{}, false, true, 80).Status(st, StatusOpts{})
	if !strings.Contains(out, "unlisted") || !strings.Contains(out, "favorites 2") {
		t.Errorf("got %q", out)
	}
}
