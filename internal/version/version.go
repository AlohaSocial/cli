// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

// Package version holds the build's version, set by the linker at release time.
package version

import (
	"fmt"
	"runtime"
	"runtime/debug"
)

// Set with -ldflags "-X github.com/alohasocial/cli/internal/version.Version=…".
var (
	Version = "dev"
	Commit  = ""
	Date    = ""
)

// String is the one-line version shown by `aloha version`.
func String() string {
	v := Version
	if v == "dev" {
		if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
			v = info.Main.Version
		}
	}
	s := "aloha " + v
	if Commit != "" {
		short := Commit
		if len(short) > 12 {
			short = short[:12]
		}
		s += " (" + short
		if Date != "" {
			s += ", " + Date
		}
		s += ")"
	}
	return fmt.Sprintf("%s %s/%s", s, runtime.GOOS, runtime.GOARCH)
}

// UserAgent is sent with every request.
func UserAgent() string {
	return "AlohaCLI/" + Version + " (+https://github.com/alohasocial/cli)"
}
