// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package api

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestUnmarshalStripsControls(t *testing.T) {
	esc := `\u001b]52;c;eA==\u0007`
	var got struct {
		Name string
		Ptr  *string
		List []struct{ Title string }
		Map  map[string]string
		Any  map[string]any
		Raw  json.RawMessage
		ID   ID
	}
	in := `{"Name":"a` + esc + "\u009b" + `b\nc","Ptr":"p` + esc + `","List":[{"Title":"t` + esc + `"}],"Map":{"k` + esc + `":"v` + esc +
		`"},"Any":{"x":["y` + esc + `",{"z":"w` + esc + `"}],"n":null},"Raw":{"r":"` + esc + `"},"ID":"7` + esc + `"}`
	if err := Unmarshal([]byte(in), &got); err != nil {
		t.Fatal(err)
	}
	if got.Name != "a]52;c;eA==b\nc" {
		t.Errorf("name %q", got.Name)
	}
	if !strings.Contains(string(got.Raw), `\u001b`) {
		t.Errorf("raw JSON was changed: %s", got.Raw)
	}
	got.Raw = nil
	all, _ := json.Marshal(got)
	if strings.Contains(string(all), `\u001b`) || strings.Contains(string(all), `\u0007`) || !strings.Contains(string(all), "w]52") {
		t.Errorf("left over: %s", all)
	}
	var top map[string]any
	if err := Unmarshal([]byte(`{"a":"`+esc+`"}`), &top); err != nil || top["a"] != "]52;c;eA==" {
		t.Errorf("map %q %v", top, err)
	}
}
