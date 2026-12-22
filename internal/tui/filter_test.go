// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package tui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alohasocial/cli/internal/api"
)

// TestPlacesApplyFilters: a hidden post is left out, a warned one covered, and
// a page that is filtered away completely does not look like an empty feed.
func TestPlacesApplyFilters(t *testing.T) {
	filtered := func(id, text, action string) string {
		return strings.Replace(status(id, "11", "aiko", "Aiko", text, false), `"mentions":[]`,
			`"mentions":[],"filtered":[{"filter":{"id":"1","title":"Spoilers","filter_action":"`+action+`","context":["home"]}}]`, 1)
	}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("max_id") == "" {
			w.Header().Set("Link", "<"+srv.URL+"/api/v1/timelines/home?max_id=9>; rel=\"next\"")
			_, _ = w.Write([]byte("[" + filtered("9", "hidden words", "hide") + "]"))
			return
		}
		_, _ = w.Write([]byte("[" + filtered("8", "warned words", "warn") + "," + status("7", "11", "aiko", "Aiko", "plain words", false) + "]"))
	}))
	defer srv.Close()
	c, _ := api.New(srv.URL)
	m := newTestModel(t, 100, 30, true)
	msg := loadPlace(c, 1, m.places[0], "")().(loadedMsg)
	if msg.err != nil || len(msg.entries) != 2 {
		t.Fatalf("entries %+v err %v", msg.entries, msg.err)
	}
	if s := strings.Join(m.entryLines(msg.entries[0], 80), "\n"); strings.Contains(s, "warned words") || !strings.Contains(s, "filtered: Spoilers") {
		t.Errorf("warned post:\n%s", s)
	}
	m.expanded["8"] = true
	if s := strings.Join(m.entryLines(msg.entries[0], 80), "\n"); !strings.Contains(s, "warned words") {
		t.Errorf("x should show it:\n%s", s)
	}
}
