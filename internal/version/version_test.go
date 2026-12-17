// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package version

import (
	"runtime"
	"strings"
	"testing"
)

func TestString(t *testing.T) {
	defer func(v, c, d string) { Version, Commit, Date = v, c, d }(Version, Commit, Date)
	platform := " " + runtime.GOOS + "/" + runtime.GOARCH

	Version, Commit, Date = "1.0.0", "", ""
	if got := String(); got != "aloha 1.0.0"+platform {
		t.Errorf("release without commit: %q", got)
	}
	Version, Commit, Date = "1.0.0", "0123456789abcdef0123", "2026-12-17T10:00:00Z"
	if got := String(); got != "aloha 1.0.0 (0123456789ab, 2026-12-17T10:00:00Z)"+platform {
		t.Errorf("release build: %q", got)
	}
	Version, Commit, Date = "1.0.0", "abc", ""
	if got := String(); got != "aloha 1.0.0 (abc)"+platform {
		t.Errorf("short commit, no date: %q", got)
	}
	Version, Commit, Date = "dev", "", ""
	if got := String(); !strings.HasPrefix(got, "aloha ") || !strings.HasSuffix(got, platform) {
		t.Errorf("dev build: %q", got)
	}
}
