// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package api

import "testing"

func TestIsShort(t *testing.T) {
	video := func(meta string) string { return `[{"id":"1","type":"video","meta":` + meta + `}]` }
	cases := []struct {
		name, media  string
		short, known bool
	}{
		{"upright", video(`{"original":{"width":1080,"height":1920,"duration":31.5}}`), true, true},
		{"square, three minutes", video(`{"duration":180,"original":{"width":720,"height":720}}`), true, true},
		{"only the ratio", video(`{"duration":12,"aspect":0.5625}`), true, true},
		{"too long", video(`{"original":{"width":1080,"height":1920,"duration":181}}`), false, true},
		{"landscape of unknown length", video(`{"original":{"width":1920,"height":1080}}`), false, true},
		{"nothing measured", video(`null`), false, false},
		{"no length", video(`{"original":{"width":1080,"height":1920}}`), false, false},
		{"picture", `[{"id":"1","type":"image"}]`, false, true},
		{"two videos", `[{"id":"1","type":"video"},{"id":"2","type":"video"}]`, false, true},
		{"text", `[]`, false, true},
	}
	for _, c := range cases {
		var s Status
		if err := Unmarshal([]byte(`{"id":"9","media_attachments":`+c.media+`}`), &s); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if short, known := s.IsShort(); short != c.short || known != c.known {
			t.Errorf("%s: short %v known %v", c.name, short, known)
		}
	}
	// a boost of a short is in the feed as well
	var b Status
	if err := Unmarshal([]byte(`{"id":"8","media_attachments":[],"reblog":{"id":"9","media_attachments":`+cases[0].media+`}}`), &b); err != nil {
		t.Fatal(err)
	}
	if short, _ := b.IsShort(); !short {
		t.Error("a boosted short is a short")
	}
}
