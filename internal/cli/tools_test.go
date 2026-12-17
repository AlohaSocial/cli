// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/alohasocial/cli/internal/api/mocktest"
)

func TestAPIGetSendsFieldsAsQuery(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/custom", 200, map[string]any{"answer": 42})
	out, stderr, code := e.run("", "api", "get", "api/v1/custom", "-f", "limit=5", "-f", "local=true")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil || got["answer"] != float64(42) {
		t.Fatalf("output %q (%v)", out, err)
	}
	c := e.srv.Last("GET", "/api/v1/custom")
	if c == nil || c.Query.Get("limit") != "5" || c.Query.Get("local") != "true" {
		t.Fatalf("query %+v", c)
	}
}

func TestAPIPostSendsTypedJSON(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("PATCH", "/api/v1/social/break_reminder", 200, map[string]any{"minutes": 45})
	_, stderr, code := e.run("", "api", "PATCH", "/api/v1/social/break_reminder",
		"-f", "minutes=45", "-F", "label=45", "-f", "on=false", "-f", "tags[]=a", "-f", "tags[]=b")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	c := e.srv.Last("PATCH", "/api/v1/social/break_reminder")
	if c == nil {
		t.Fatal("no request")
	}
	if c.JSON["minutes"] != float64(45) || c.JSON["label"] != "45" || c.JSON["on"] != false {
		t.Errorf("typed fields: %v", c.JSON)
	}
	if tags, _ := c.JSON["tags"].([]any); len(tags) != 2 || tags[0] != "a" || tags[1] != "b" {
		t.Errorf("array field: %v", c.JSON["tags"])
	}
}

func TestAPIInputFromStdin(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("POST", "/api/v1/lists", 200, map[string]any{"id": "9"})
	if _, stderr, code := e.run(`{"title":"Friends"}`, "api", "POST", "/api/v1/lists", "--input", "-"); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if c := e.srv.Last("POST", "/api/v1/lists"); c == nil || c.JSON["title"] != "Friends" {
		t.Fatalf("body %+v", c)
	}
	if _, _, code := e.run(`not json`, "api", "POST", "/api/v1/lists", "--input", "-"); code != ExitUsage {
		t.Errorf("invalid --input: exit %d, want %d", code, ExitUsage)
	}
}

func TestAPIPaginateJoinsPages(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	out, stderr, code := e.run("", "api", "GET", "/api/v1/timelines/home", "-f", "limit=1", "--paginate")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	var items []map[string]any
	if err := json.Unmarshal([]byte(out), &items); err != nil || len(items) != len(mocktest.Timeline()) {
		t.Fatalf("%d items (%v)", len(items), err)
	}
}

func TestAPIErrorsKeepTheirExitCodeAndBody(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/missing", 404, map[string]any{"error": "Record not found"})
	out, _, code := e.run("", "api", "GET", "/api/v1/missing")
	if code != ExitNotFound || !strings.Contains(out, "Record not found") {
		t.Fatalf("exit %d out %q", code, out)
	}
	if _, _, code := e.run("", "api", "GET", "/x", "-H", "no colon"); code != ExitUsage {
		t.Errorf("bad header: exit %d", code)
	}
	if _, _, code := e.run("", "api", "POST", "/x", "-f", "novalue"); code != ExitUsage {
		t.Errorf("bad field: exit %d", code)
	}
}

func TestAPIRefusesToSendTheTokenElsewhere(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	_, stderr, code := e.run("", "api", "GET", "https://elsewhere.example/api/v1/instance")
	if code == 0 || !strings.Contains(stderr, "refusing to send credentials") {
		t.Fatalf("exit %d: %s", code, stderr)
	}
}

func TestUnknownSubcommandIsAUsageError(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	_, stderr, code := e.run("", "lists", "crate", "Friends")
	if code != ExitUsage || !strings.Contains(stderr, `unknown command "crate"`) {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	// the bare group still shows its help and succeeds
	out, _, code := e.run("", "lists")
	if code != 0 || !strings.Contains(out, "create") {
		t.Fatalf("bare group: exit %d\n%s", code, out)
	}
	// a typo under an Aloha-only group is a usage error on any server
	m := newEnv(t, mocktest.Options{Mastodon: true})
	if _, _, code := m.run("", "mod", "nonsense"); code != ExitUsage {
		t.Errorf("mod nonsense: exit %d", code)
	}
}

func TestVersionCommand(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	out, _, code := e.run("", "version")
	if code != 0 || !strings.HasPrefix(out, "aloha ") {
		t.Fatalf("exit %d out %q", code, out)
	}
}
