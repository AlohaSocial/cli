// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package render

import (
	"testing"
	"time"
)

func TestAbsoluteTimes(t *testing.T) {
	now := time.Date(2026, 12, 16, 18, 0, 0, 0, time.Local)
	Now = func() time.Time { return now }
	defer func() { Now = time.Now; Absolute = false }()
	for at, want := range map[time.Time][3]string{
		now.Add(-5 * time.Minute):                     {"5m", "5m ago", "17:55"},
		now.Add(-30 * time.Hour):                      {"1d", "1d ago", "Dec 15 12:00"},
		time.Date(2026, 3, 2, 9, 5, 0, 0, time.Local): {"Mar 2", "Mar 2", "Mar 2 09:05"},
		time.Date(2025, 3, 2, 9, 5, 0, 0, time.Local): {"Mar 2, 2025", "Mar 2, 2025", "Mar 2, 2025 09:05"},
	} {
		Absolute = false
		got := [3]string{Ago(at), AgoWords(at)}
		Absolute = true
		got[2] = Ago(at)
		if got != want || AgoWords(at) != want[2] {
			t.Errorf("%s: %q, want %q", at, got, want)
		}
	}
}
