// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package render

import (
	"fmt"
	"time"
)

// Now is replaced in tests.
var Now = time.Now

// Absolute makes Ago print clock times and dates (time_format = "absolute").
var Absolute bool

// Ago is a short relative time: "now", "42s", "5m", "3h", "2d", then a date.
// With Absolute it is the local time instead: "14:05", "Jan 2 14:05".
func Ago(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	if Absolute {
		l, now := t.Local(), Now().Local()
		switch {
		case l.Format(time.DateOnly) == now.Format(time.DateOnly):
			return l.Format("15:04")
		case l.Year() == now.Year():
			return l.Format("Jan 2 15:04")
		}
		return l.Format("Jan 2, 2006 15:04")
	}
	d := Now().Sub(t)
	switch {
	case d < 10*time.Second:
		return "now"
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	case t.Year() == Now().Year():
		return t.Local().Format("Jan 2")
	}
	return t.Local().Format("Jan 2, 2006")
}

// AgoWords is Ago for the middle of a sentence: "5m ago", but "Jan 2".
func AgoWords(t time.Time) string {
	s := Ago(t)
	if s == "" || s == "now" || Absolute || Now().Sub(t) >= 7*24*time.Hour {
		return s
	}
	return s + " ago"
}

// Until is a short time to come: "in 5m", "in 2d".
func Until(t time.Time) string {
	d := time.Until(t)
	switch {
	case d <= 0:
		return "ended"
	case d < time.Hour:
		return fmt.Sprintf("in %dm", int(d.Minutes())+1)
	case d < 24*time.Hour:
		return fmt.Sprintf("in %dh", int(d.Hours()))
	}
	return fmt.Sprintf("in %dd", int(d.Hours()/24))
}

// Count is a compact number: 999, 1.2K, 34K, 1.5M.
func Count(n int64) string {
	switch {
	case n < 1000:
		return fmt.Sprintf("%d", n)
	case n < 10_000:
		return fmt.Sprintf("%.1fK", float64(n)/1000)
	case n < 1_000_000:
		return fmt.Sprintf("%dK", n/1000)
	}
	return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
}

// Bytes is a compact size: 512 B, 1.2 MB.
func Bytes(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.0f KB", float64(n)/1024)
	case n < 1024*1024*1024:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	}
	return fmt.Sprintf("%.1f GB", float64(n)/(1024*1024*1024))
}
