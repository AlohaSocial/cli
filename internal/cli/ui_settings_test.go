// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"strings"
	"testing"

	"github.com/alohasocial/cli/internal/api/mocktest"
	"github.com/alohasocial/cli/internal/render"
	"github.com/alohasocial/cli/internal/store"
)

func TestTimeFormatSetting(t *testing.T) {
	defer func() { render.Absolute = false }()
	for format, want := range map[string]string{"": "· 3h", "relative": "· 3h", "absolute": ":", "sundial": "warning: time_format"} {
		e := newEnv(t, mocktest.Options{})
		cfg, err := store.LoadConfig(e.dir)
		if err != nil {
			t.Fatal(err)
		}
		cfg.UI.TimeFormat = format
		if err := cfg.Save(); err != nil {
			t.Fatal(err)
		}
		out, stderr, code := e.run("", "feed", "-n", "1")
		head, _, _ := strings.Cut(out, "\n")
		if code != 0 || !strings.Contains(head+stderr, want) {
			t.Errorf("time_format %q: exit %d, %q %q, want %q", format, code, head, stderr, want)
		}
	}
}
