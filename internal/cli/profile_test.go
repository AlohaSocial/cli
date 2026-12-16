// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

func TestParseField(t *testing.T) {
	k, v, err := parseField(" Website = https://maya.example=x ")
	if err != nil || k != "Website" || v != "https://maya.example=x" {
		t.Fatalf("got %q %q %v", k, v, err)
	}
	for _, bad := range []string{"nonsense", "=value", "name=", " = "} {
		if _, _, err := parseField(bad); err == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
}

func TestMuteSeconds(t *testing.T) {
	cases := map[string]int{"": 0, "0": 0, "forever": 0, "30m": 1800, "6h": 21600, "7d": 604800}
	for in, want := range cases {
		got, err := muteSeconds(in)
		if err != nil || got != want {
			t.Errorf("%q: got %d %v, want %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"5s", "soon", "-1h"} {
		if _, err := muteSeconds(bad); err == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
}

func TestParseContexts(t *testing.T) {
	got, err := parseContexts("feed, Activities,thread")
	if err != nil || !reflect.DeepEqual(got, []string{"home", "notifications", "thread"}) {
		t.Fatalf("got %v %v", got, err)
	}
	if all, _ := parseContexts("all"); len(all) != len(filterContexts) {
		t.Errorf("all: got %v", all)
	}
	if _, err := parseContexts("home,everywhere"); err == nil {
		t.Error("want an error for an unknown context")
	}
}

func TestBreakMinutes(t *testing.T) {
	for in, want := range map[string]int{"off": 0, "never": 0, "0": 0, "45": 45, "90m": 90, "1440": 1440} {
		if got, err := breakMinutes(in); err != nil || got != want {
			t.Errorf("%q: got %d %v", in, got, err)
		}
	}
	for _, bad := range []string{"-5", "1441", "half an hour"} {
		if _, err := breakMinutes(bad); err == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
}

func TestFlexTime(t *testing.T) {
	var v struct {
		A flexTime `json:"a"`
		B flexTime `json:"b"`
		C flexTime `json:"c"`
		D flexTime `json:"d"`
	}
	if err := json.Unmarshal([]byte(`{"a":1797434069,"b":"2026-12-16T10:00:00Z","c":null,"d":"1797434069"}`), &v); err != nil {
		t.Fatal(err)
	}
	if v.A.Unix() != 1797434069 || v.D.Unix() != 1797434069 {
		t.Errorf("unix: %v %v", v.A, v.D)
	}
	if !v.B.Equal(time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("rfc3339: %v", v.B)
	}
	if !v.C.IsZero() {
		t.Errorf("null: %v", v.C)
	}
}

func TestIDStringAndPlural(t *testing.T) {
	if got := idString(float64(1464342414)); got != "1464342414" {
		t.Errorf("idString: %q", got)
	}
	if got := idString("17"); got != "17" {
		t.Errorf("idString: %q", got)
	}
	if plural(1, "post") != "1 post" || plural(3, "post") != "3 posts" {
		t.Error("plural")
	}
}
