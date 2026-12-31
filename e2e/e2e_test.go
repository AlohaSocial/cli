// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

//go:build e2e

// Package e2e runs the real aloha binary against a real Aloha Social (or
// Mastodon-compatible) server. It posts, replies, favorites, saves and deletes as
// the signed-in account, and cleans up after itself.
//
// It needs a test account, never a personal one:
//
//	ALOHA_E2E=1 ALOHA_SERVER=https://social.test ALOHA_TOKEN=… go test -tags e2e ./e2e
//
// or, with an account signed in through `aloha login`:
//
//	ALOHA_E2E=1 ALOHA_CONFIG_DIR=/path/to/test/config go test -tags e2e ./e2e
package e2e

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var bin string

func TestMain(m *testing.M) {
	if os.Getenv("ALOHA_E2E") != "1" {
		fmt.Println("e2e: skipped; set ALOHA_E2E=1 and point ALOHA_SERVER/ALOHA_TOKEN or ALOHA_CONFIG_DIR at a test account")
		os.Exit(0)
	}
	dir, err := os.MkdirTemp("", "aloha-e2e")
	if err != nil {
		panic(err)
	}
	bin = filepath.Join(dir, "aloha")
	build := exec.Command("go", "build", "-o", bin, "../cmd/aloha")
	build.Stdout, build.Stderr = os.Stdout, os.Stderr
	if err := build.Run(); err != nil {
		panic(err)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// aloha runs the binary and returns stdout, stderr and the exit code.
func aloha(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(), "NO_COLOR=1", "ALOHA_KEYRING=file")
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr, cmd.Stdin = &out, &errb, strings.NewReader("")
	err := cmd.Run()
	code := 0
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	} else if err != nil {
		t.Fatalf("aloha %v: %v", args, err)
	}
	return out.String(), errb.String(), code
}

// ok runs the binary and fails the test unless it exits 0.
func ok(t *testing.T, args ...string) string {
	t.Helper()
	out, stderr, code := aloha(t, args...)
	if code != 0 {
		t.Fatalf("aloha %s: exit %d\n%s", strings.Join(args, " "), code, stderr)
	}
	return out
}

func jsonOf[T any](t *testing.T, s string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, s)
	}
	return v
}

type status struct {
	ID         string `json:"id"`
	Content    string `json:"content"`
	Favourited bool   `json:"favourited"`
	Bookmarked bool   `json:"bookmarked"`
	InReplyTo  string `json:"in_reply_to_id"`
}

func TestSignedIn(t *testing.T) {
	me := jsonOf[map[string]any](t, ok(t, "account", "whoami", "--json"))
	if me["username"] == "" || me["username"] == nil {
		t.Fatalf("whoami without a username: %v", me)
	}
	inst := jsonOf[map[string]any](t, ok(t, "api", "GET", "/api/v2/instance"))
	if inst["domain"] == nil {
		t.Errorf("instance without a domain: %v", inst)
	}
}

func TestPostLifecycle(t *testing.T) {
	marker := fmt.Sprintf("aloha-e2e-%d", time.Now().UnixNano())
	st := jsonOf[status](t, ok(t, "post", "Test post from the CLI end-to-end test "+marker, "--visibility", "unlisted", "--json"))
	if st.ID == "" {
		t.Fatal("post returned no id")
	}
	deleted := false
	t.Cleanup(func() {
		if !deleted {
			aloha(t, "delete", st.ID, "--yes")
		}
	})

	shown := show(t, st.ID)
	if !strings.Contains(shown.Content, marker) {
		t.Fatalf("show: content %q lacks %s", shown.Content, marker)
	}

	// favorite and save, then undo both
	ok(t, "favorite", st.ID)
	ok(t, "save", st.ID)
	if s := show(t, st.ID); !s.Favourited || !s.Bookmarked {
		t.Errorf("after favorite and save: favourited %v bookmarked %v", s.Favourited, s.Bookmarked)
	}
	saved := jsonOf[[]status](t, ok(t, "saved", "--json", "-n", "40"))
	if !containsID(saved, st.ID) {
		t.Errorf("saved does not list %s", st.ID)
	}
	ok(t, "unfavorite", st.ID)
	ok(t, "unsave", st.ID)
	if s := show(t, st.ID); s.Favourited || s.Bookmarked {
		t.Errorf("after unfavorite and unsave: favourited %v bookmarked %v", s.Favourited, s.Bookmarked)
	}

	// a reply shows up in the thread
	reply := jsonOf[status](t, ok(t, "reply", st.ID, "A reply "+marker, "--json"))
	if reply.InReplyTo != st.ID {
		t.Errorf("reply in_reply_to_id %q, want %s", reply.InReplyTo, st.ID)
	}
	thread := ok(t, "thread", st.ID, "--plain")
	if !strings.Contains(thread, "A reply "+marker) {
		t.Errorf("thread lacks the reply:\n%s", thread)
	}
	ok(t, "delete", reply.ID, "--yes")

	// destructive commands refuse without --yes when nobody can be asked
	if _, _, code := aloha(t, "delete", st.ID); code != 2 {
		t.Errorf("delete without --yes: exit %d, want 2", code)
	}
	ok(t, "delete", st.ID, "--yes")
	deleted = true
	if _, _, code := aloha(t, "show", st.ID); code != 4 {
		t.Errorf("show after delete: exit %d, want 4", code)
	}
}

func TestReading(t *testing.T) {
	for _, args := range [][]string{
		{"feed", "--json", "-n", "5"},
		{"feed", "local", "--json", "-n", "5"},
		{"activities", "--json", "-n", "5"},
		{"messages", "list", "--json"},
		{"lists", "list", "--json"},
		{"filters", "list", "--json"},
		{"followers", "--json", "-n", "5"},
	} {
		out := ok(t, args...)
		if !json.Valid([]byte(out)) {
			t.Errorf("aloha %s: not JSON:\n%s", strings.Join(args, " "), out)
		}
	}
	// plain text output for screen readers has no escape sequences
	if out := ok(t, "feed", "--plain", "-n", "5"); strings.Contains(out, "\x1b") {
		t.Errorf("--plain output has escape sequences")
	}
}

func TestNotFound(t *testing.T) {
	if _, _, code := aloha(t, "show", "999999999999999999"); code != 4 {
		t.Errorf("show of a missing post: exit %d, want 4", code)
	}
}

// show is `aloha show ID --json`: the post and its thread context.
func show(t *testing.T, id string) status {
	t.Helper()
	return jsonOf[struct {
		Status status `json:"status"`
	}](t, ok(t, "show", id, "--json")).Status
}

func containsID(list []status, id string) bool {
	for _, s := range list {
		if s.ID == id {
			return true
		}
	}
	return false
}
