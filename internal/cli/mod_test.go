// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/alohasocial/cli/internal/api/mocktest"
)

func adminAcct(id, acct string) map[string]any {
	return map[string]any{"id": id, "username": strings.Split(acct, "@")[0], "created_at": "2026-12-01T00:00:00Z", "approved": true,
		"account": map[string]any{"id": id, "username": strings.Split(acct, "@")[0], "acct": acct}}
}

func modReport() map[string]any {
	return map[string]any{
		"id": "12", "action_taken": false, "category": "spam", "comment": "Buy cheap watches", "created_at": "2026-12-16T10:00:00Z",
		"account": adminAcct("2", "aiko"), "target_account": adminAcct("66", "spammer@example.net"),
		"statuses": []any{mocktest.Status("501", map[string]any{"id": "66", "username": "spammer", "acct": "spammer@example.net"}, "<p>cheap watches</p>", "2026-12-16T09:00:00Z")},
	}
}

func TestModReports(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/admin/reports", 200, []any{modReport()})
	out, stderr, code := e.run("", "mod", "reports")
	if code != 0 {
		t.Fatalf("exit %d %s", code, stderr)
	}
	for _, want := range []string{"#12", "open", "@spammer@example.net", "spam", "by @aiko", "1 posts"} {
		if !strings.Contains(out, want) {
			t.Errorf("reports lacks %q:\n%s", want, out)
		}
	}
	if c := e.srv.Last("GET", "/api/v1/admin/reports"); c.Query.Get("resolved") != "" {
		t.Errorf("open reports asked for resolved=%q", c.Query.Get("resolved"))
	}
	e.run("", "mod", "reports", "--resolved")
	if c := e.srv.Last("GET", "/api/v1/admin/reports"); c.Query.Get("resolved") != "true" {
		t.Errorf("--resolved query %v", c.Query)
	}
	out, _, _ = e.run("", "mod", "reports", "--json")
	var raw []map[string]any
	if err := json.Unmarshal([]byte(out), &raw); err != nil || len(raw) != 1 || raw[0]["comment"] != "Buy cheap watches" {
		t.Errorf("json %q %v", out, err)
	}

	e.srv.Stub("GET", "/api/v1/admin/reports", 200, []any{})
	if _, stderr, _ := e.run("", "mod", "reports"); !strings.Contains(stderr, "No open reports") {
		t.Errorf("empty: %s", stderr)
	}
}

func TestModReportShowAndActions(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/admin/reports/12", 200, modReport())
	out, stderr, code := e.run("", "mod", "reports", "show", "12")
	if code != 0 || !strings.Contains(out, "Buy cheap watches") || !strings.Contains(out, "cheap watches") || !strings.Contains(stderr, "aloha mod reports resolve 12") {
		t.Fatalf("show: %d\n%s\n%s", code, out, stderr)
	}
	for op, path := range map[string]string{"resolve": "resolve", "reopen": "reopen", "assign": "assign_to_self", "unassign": "unassign"} {
		route := "/api/v1/admin/reports/12/" + path
		e.srv.Stub("POST", route, 200, modReport())
		if _, stderr, code := e.run("", "mod", "reports", op, "12"); code != 0 || e.srv.CallsTo("POST", route) != 1 {
			t.Errorf("%s: exit %d calls %d %s", op, code, e.srv.CallsTo("POST", route), stderr)
		}
	}
	e.srv.Stub("POST", "/api/v1/admin/reports/12/resolve", 200, modReport())
	if out, _, _ := e.run("", "mod", "reports", "resolve", "12"); out != "Resolved.\n" {
		t.Errorf("resolve said %q", out)
	}
	if out, _, _ := e.run("", "mod", "reports", "resolve", "12", "--json"); !strings.Contains(out, `"id": "12"`) {
		t.Errorf("resolve --json %q", out)
	}
	if _, _, code := e.run("", "mod", "reports", "show", "99"); code != ExitNotFound {
		t.Errorf("unknown report: exit %d", code)
	}
}

func TestModForbidden(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/admin/reports", 403, map[string]any{"error": "This action is not allowed"})
	_, stderr, code := e.run("", "mod", "reports")
	if code != ExitRefused || !strings.Contains(stderr, "not a moderator") || !strings.Contains(stderr, "--admin") {
		t.Fatalf("exit %d %s", code, stderr)
	}
}

func TestModAccounts(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	sus := adminAcct("66", "spammer@example.net")
	sus["suspended"] = true
	sus["domain"] = "example.net"
	e.srv.Stub("GET", "/api/v2/admin/accounts", 200, []any{adminAcct("2", "aiko"), sus})
	out, stderr, code := e.run("", "mod", "accounts", "--status", "suspended", "--origin", "remote")
	if code != 0 || !strings.Contains(out, "@aiko") || !strings.Contains(out, "suspended") {
		t.Fatalf("exit %d\n%s\n%s", code, out, stderr)
	}
	q := e.srv.Last("GET", "/api/v2/admin/accounts").Query
	if q.Get("status") != "suspended" || q.Get("origin") != "remote" {
		t.Errorf("query %v", q)
	}
	// @2 from the listing is the suspended account
	e.srv.Stub("GET", "/api/v1/accounts/66", 200, sus["account"])
	e.srv.Stub("POST", "/api/v1/admin/accounts/66/unsuspend", 200, sus)
	if out, stderr, code := e.run("", "mod", "account", "unsuspend", "@2"); code != 0 || !strings.Contains(out, "Suspension lifted for @spammer@example.net") {
		t.Errorf("unsuspend @2: %d %q %s", code, out, stderr)
	}
}

func TestModAccountAction(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	spammer := adminAcct("66", "spammer@example.net")
	e.srv.Stub("GET", "/api/v1/accounts/lookup", 200, spammer["account"])
	e.srv.Stub("POST", "/api/v1/admin/accounts/66/action", 200, map[string]any{})

	// a suspension needs confirmation
	if _, stderr, code := e.run("", "mod", "account", "action", "@spammer@example.net", "suspend"); code != ExitUsage || !strings.Contains(stderr, "--yes") {
		t.Fatalf("suspend without --yes: %d %s", code, stderr)
	}
	if e.srv.CallsTo("POST", "/api/v1/admin/accounts/66/action") != 0 {
		t.Fatal("acted without confirmation")
	}
	out, stderr, code := e.run("", "mod", "account", "action", "@spammer@example.net", "suspend", "--yes", "--text", "Spam", "--report", "12", "--no-email")
	if code != 0 || !strings.Contains(out, "Done: suspend @spammer@example.net") {
		t.Fatalf("suspend: %d %q %s", code, out, stderr)
	}
	body := e.srv.Last("POST", "/api/v1/admin/accounts/66/action").JSON
	if body["type"] != "suspend" || body["text"] != "Spam" || body["report_id"] != "12" || body["send_email_notification"] != false {
		t.Errorf("body %v", body)
	}
	if look := e.srv.Last("GET", "/api/v1/accounts/lookup"); look.Query.Get("acct") != "spammer@example.net" {
		t.Errorf("lookup %v", look.Query)
	}
	// warn needs no confirmation; "limit" is silence
	for action, typ := range map[string]string{"warn": "none", "limit": "silence", "sensitive": "sensitive"} {
		args := []string{"mod", "account", "action", "@spammer@example.net", action}
		if action != "warn" {
			args = append(args, "--yes")
		}
		if _, stderr, code := e.run("", args...); code != 0 {
			t.Errorf("%s: %d %s", action, code, stderr)
		}
		if b := e.srv.Last("POST", "/api/v1/admin/accounts/66/action").JSON; b["type"] != typ || b["send_email_notification"] != true {
			t.Errorf("%s body %v", action, b)
		}
	}
	if _, _, code := e.run("", "mod", "account", "action", "@spammer@example.net", "ban", "--yes"); code != ExitUsage {
		t.Errorf("unknown action: exit %d", code)
	}

	for op, route := range map[string]string{"enable": "/enable", "unsilence": "/unsilence", "unsuspend": "/unsuspend", "unsensitive": "/unsensitive"} {
		e.srv.Stub("POST", "/api/v1/admin/accounts/66"+route, 200, spammer)
		if _, stderr, code := e.run("", "mod", "account", op, "@spammer@example.net"); code != 0 || e.srv.CallsTo("POST", "/api/v1/admin/accounts/66"+route) != 1 {
			t.Errorf("%s: %d %s", op, code, stderr)
		}
	}
	e.srv.Stub("DELETE", "/api/v1/admin/accounts/66", 200, spammer)
	if _, _, code := e.run("", "mod", "account", "delete", "@spammer@example.net"); code != ExitUsage {
		t.Errorf("delete without --yes: exit %d", code)
	}
	if _, stderr, code := e.run("", "mod", "account", "delete", "@spammer@example.net", "--yes"); code != 0 || e.srv.CallsTo("DELETE", "/api/v1/admin/accounts/66") != 1 {
		t.Errorf("delete: %d %s", code, stderr)
	}

	// the moderator's view of the account
	full := adminAcct("66", "spammer@example.net")
	full["email"] = "spam@example.net"
	full["silenced"] = true
	e.srv.Stub("GET", "/api/v1/admin/accounts/66", 200, full)
	if out, stderr, code := e.run("", "mod", "account", "@spammer@example.net"); code != 0 || !strings.Contains(out, "spam@example.net") || !strings.Contains(out, "limited") {
		t.Errorf("account view: %d\n%s\n%s", code, out, stderr)
	}
}

func TestModDomainBlocks(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	list := []any{map[string]any{"id": "7", "domain": "bad.example", "severity": "suspend", "reject_media": true}}
	e.srv.Stub("GET", "/api/v1/admin/domain_blocks", 200, list)
	out, stderr, code := e.run("", "mod", "domain-blocks", "list")
	if code != 0 || !strings.Contains(out, "bad.example") || !strings.Contains(out, "suspend") || !strings.Contains(out, "reject_media") {
		t.Fatalf("list: %d\n%s\n%s", code, out, stderr)
	}

	e.srv.Stub("POST", "/api/v1/admin/domain_blocks", 200, list[0])
	if _, stderr, code := e.run("", "mod", "domain-blocks", "add", "worse.example", "--reject-reports", "--public-comment", "spam"); code != 0 {
		t.Fatalf("add: %d %s", code, stderr)
	}
	b := e.srv.Last("POST", "/api/v1/admin/domain_blocks").JSON
	if b["domain"] != "worse.example" || b["severity"] != "silence" || b["reject_reports"] != true || b["reject_media"] != false || b["public_comment"] != "spam" {
		t.Errorf("add body %v", b)
	}

	// edit by domain name sends only what changed
	e.srv.Stub("PUT", "/api/v1/admin/domain_blocks/7", 200, list[0])
	if _, stderr, code := e.run("", "mod", "domain-blocks", "edit", "bad.example", "--severity", "silence"); code != 0 {
		t.Fatalf("edit: %d %s", code, stderr)
	}
	if b := e.srv.Last("PUT", "/api/v1/admin/domain_blocks/7").JSON; len(b) != 1 || b["severity"] != "silence" {
		t.Errorf("edit body %v", b)
	}
	if _, _, code := e.run("", "mod", "domain-blocks", "edit", "7"); code != ExitUsage {
		t.Errorf("edit with nothing: exit %d", code)
	}

	e.srv.Stub("DELETE", "/api/v1/admin/domain_blocks/7", 200, map[string]any{})
	if _, _, code := e.run("", "mod", "domain-blocks", "remove", "bad.example"); code != ExitUsage {
		t.Errorf("remove without --yes: exit %d", code)
	}
	if out, stderr, code := e.run("", "mod", "domain-blocks", "rm", "bad.example", "--yes"); code != 0 || !strings.Contains(out, "Removed bad.example") {
		t.Errorf("remove: %d %q %s", code, out, stderr)
	}
	if _, _, code := e.run("", "mod", "domain-blocks", "remove", "nope.example", "--yes"); code != ExitNotFound {
		t.Errorf("remove unknown: exit %d", code)
	}
}

func TestModOtherBlockLists(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	cases := []struct {
		use, path, key, value string
		extra                 []string
		want                  map[string]any
	}{
		{"domain-allows", "/api/v1/admin/domain_allows", "domain", "friends.example", nil, map[string]any{"domain": "friends.example"}},
		{"email-domain-blocks", "/api/v1/admin/email_domain_blocks", "domain", "spam.example", nil, map[string]any{"domain": "spam.example"}},
		{"ip-blocks", "/api/v1/admin/ip_blocks", "ip", "192.0.2.0/24", []string{"--comment", "bots", "--expires-in", "86400"},
			map[string]any{"ip": "192.0.2.0/24", "severity": "no_access", "comment": "bots", "expires_in": "86400"}},
	}
	for _, c := range cases {
		e.srv.Stub("GET", c.path, 200, []any{map[string]any{"id": 3, c.key: c.value}})
		if out, stderr, code := e.run("", "mod", c.use, "list"); code != 0 || !strings.Contains(out, c.value) || !strings.HasPrefix(out, "3 ") {
			t.Errorf("%s list: %d %q %s", c.use, code, out, stderr)
		}
		e.srv.Stub("POST", c.path, 200, map[string]any{"id": 3})
		if _, stderr, code := e.run("", append([]string{"mod", c.use, "add", c.value}, c.extra...)...); code != 0 {
			t.Errorf("%s add: %d %s", c.use, code, stderr)
		}
		got := e.srv.Last("POST", c.path).JSON
		for k, v := range c.want {
			if got[k] != v {
				t.Errorf("%s add: %s = %v, want %v (%v)", c.use, k, got[k], v, got)
			}
		}
		e.srv.Stub("DELETE", c.path+"/3", 200, map[string]any{})
		if _, stderr, code := e.run("", "mod", c.use, "remove", "3", "--yes"); code != 0 || e.srv.CallsTo("DELETE", c.path+"/3") != 1 {
			t.Errorf("%s remove by id: %d %s", c.use, code, stderr)
		}
	}
	// allow lists and e-mail blocks cannot be edited
	if _, _, code := e.run("", "mod", "domain-allows", "edit", "3"); code == 0 {
		t.Error("domain-allows edit exists")
	}
}

func TestModTrends(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.srv.Stub("GET", "/api/v1/admin/trends/tags", 200, []any{map[string]any{"id": "4", "name": "hiking", "requires_review": true,
		"history": []any{map[string]any{"day": "1797000000", "uses": "9", "accounts": "5"}}}})
	out, stderr, code := e.run("", "mod", "trends", "tags")
	if code != 0 || !strings.Contains(out, "#hiking") || !strings.Contains(out, "needs review") {
		t.Fatalf("tags: %d\n%s\n%s", code, out, stderr)
	}
	e.srv.Stub("GET", "/api/v1/admin/trends/statuses", 200, []any{})
	if _, stderr, code := e.run("", "mod", "trends", "posts"); code != 0 || !strings.Contains(stderr, "Nothing trending") {
		t.Errorf("posts: %d %s", code, stderr)
	}
	e.srv.Stub("POST", "/api/v1/admin/trends/links/9/approve", 200, map[string]any{})
	if out, _, code := e.run("", "mod", "trends", "links", "approve", "9"); code != 0 || out != "Approved.\n" {
		t.Errorf("approve: %d %q", code, out)
	}
	for _, bad := range [][]string{{"trends", "people"}, {"trends", "tags", "approve"}, {"trends", "tags", "ban", "4"}} {
		if _, _, code := e.run("", append([]string{"mod"}, bad...)...); code != ExitUsage {
			t.Errorf("%v: exit %d", bad, code)
		}
	}
}
