// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"fmt"
	"strings"
	"testing"

	"github.com/alohasocial/cli/internal/api/mocktest"
)

func reportEnv(t *testing.T) *env {
	e := newEnv(t, mocktest.Options{})
	const at = "2026-12-16T10:00:00Z"
	e.srv.Stub("GET", "/api/v1/statuses/201", 200, mocktest.Status("201", mocktest.Aiko, "<p>one</p>", at))
	e.srv.Stub("GET", "/api/v1/statuses/202", 200, mocktest.Status("202", mocktest.Aiko, "<p>two</p>", at))
	e.srv.Stub("GET", "/api/v1/statuses/203", 200, mocktest.Status("203", mocktest.Tomas, "<p>three</p>", at))
	boost := mocktest.Status("204", mocktest.Tomas, "", at)
	boost["reblog"] = mocktest.Status("201", mocktest.Aiko, "<p>one</p>", at)
	e.srv.Stub("GET", "/api/v1/statuses/204", 200, boost)
	e.srv.Stub("GET", "/api/v1/accounts/lookup", 200, mocktest.Aiko)
	e.srv.Stub("GET", "/api/v1/instance/rules", 200, []any{map[string]any{"id": "2", "text": "Be kind"}})
	e.srv.Stub("POST", "/api/v1/reports", 200, map[string]any{"id": "77"})
	return e
}

func TestReport(t *testing.T) {
	aiko := fmt.Sprint(mocktest.Aiko["id"])
	for _, c := range []struct {
		args string
		want map[string]any // of the body, printed
	}{
		{"report 201 202 --yes --category spam", map[string]any{"account_id": aiko, "status_ids": "[201 202]", "category": "spam"}},
		{"report 204 201 --yes", map[string]any{"account_id": aiko, "status_ids": "[201]", "category": "other"}},
		{"report @aiko --yes --comment no --forward", map[string]any{"account_id": aiko, "comment": "no", "forward": "true", "status_ids": nil}},
		{"report 201 --account --yes", map[string]any{"account_id": aiko, "status_ids": nil}},
		{"report 201 --rule 2 --yes", map[string]any{"category": "violation", "rule_ids": "[2]"}},
	} {
		e := reportEnv(t)
		out, stderr, code := e.run("", strings.Fields(c.args)...)
		if code != 0 || !strings.Contains(out, "Reported") {
			t.Errorf("%s: exit %d %q %q", c.args, code, out, stderr)
			continue
		}
		body := e.srv.Last("POST", "/api/v1/reports").JSON
		for k, v := range c.want {
			if v == nil {
				if body[k] != nil {
					t.Errorf("%s: %s = %v, want none", c.args, k, body[k])
				}
			} else if fmt.Sprint(body[k]) != v {
				t.Errorf("%s: %s = %v, want %v", c.args, k, body[k], v)
			}
		}
	}
}

func TestReportRefusals(t *testing.T) {
	for args, want := range map[string]string{
		"report 201 203 --yes":                      "one by one",
		"report 201":                                "--yes",
		"report 201 --category rude --yes":          "--category",
		"report 201 --rule 9 --yes":                 "no rule",
		"report 201 --rule 2 --category spam --yes": "--rule goes with",
		"report": "requires at least 1 arg",
	} {
		e := reportEnv(t)
		_, stderr, code := e.run("", strings.Fields(args)...)
		if code == 0 || !strings.Contains(stderr, want) {
			t.Errorf("%s: exit %d %q, want %q", args, code, stderr, want)
		}
		if n := e.srv.CallsTo("POST", "/api/v1/reports"); n != 0 {
			t.Errorf("%s: sent a report", args)
		}
	}
	e := reportEnv(t)
	if out := e.rwOK("", "report", "--rules"); !strings.Contains(out, "Be kind") {
		t.Errorf("rules: %q", out)
	}
}

func TestMutedAndBlocked(t *testing.T) {
	for use, path := range map[string]string{"muted": "mutes", "blocked": "blocks"} {
		e := reportEnv(t)
		e.srv.Stub("GET", "/api/v1/"+path, 200, []any{mocktest.Aiko, mocktest.Tomas})
		id := fmt.Sprint(mocktest.Tomas["id"])
		e.srv.Stub("GET", "/api/v1/accounts/"+id, 200, mocktest.Tomas)
		undo := map[string]string{"muted": "unmute", "blocked": "unblock"}[use]
		e.srv.Stub("POST", "/api/v1/accounts/"+id+"/"+undo, 200, map[string]any{"id": id})
		if out := e.rwOK("", use); !strings.Contains(out, "@aiko") || !strings.Contains(out, "@tomas") {
			t.Errorf("%s: %q", use, out)
		}
		e.rwOK("", undo, "@2")
		if e.srv.CallsTo("POST", "/api/v1/accounts/"+id+"/"+undo) != 1 {
			t.Errorf("%s @2 did not reach the second account", undo)
		}
		if out := e.rwOK("", path, "--json"); !strings.HasPrefix(out, "[") {
			t.Errorf("%s --json: %q", path, out)
		}
	}
}
