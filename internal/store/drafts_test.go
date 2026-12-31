// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func writeOldDraft(t *testing.T, dir, id, text string) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"id": id, "account": "maya@x", "text": text, "media": []string{"/a.jpg"},
		"updated_at": "2026-12-20T10:00:00.123456789Z"})
	if err := os.MkdirAll(filepath.Join(dir, "drafts"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "drafts", id+".json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestOldDraftsGetUUIDs(t *testing.T) {
	dir := t.TempDir()
	writeOldDraft(t, dir, "mj4x1abc", "first")
	writeOldDraft(t, dir, "mj4x2def", "second")
	broken := filepath.Join(dir, "drafts", "mj4x3bad.json")
	if err := os.WriteFile(broken, []byte("{half a dra"), 0o600); err != nil {
		t.Fatal(err)
	}
	ds, err := Drafts(dir, "maya@x")
	if err != nil || len(ds) != 2 {
		t.Fatalf("drafts %+v %v", ds, err)
	}
	for _, d := range ds {
		if !IsID(d.ID) || !strings.HasPrefix(d.OldID, "mj4x") || d.IdempotencyKey != d.ID || len(d.Media) != 1 ||
			!d.UpdatedAt.Equal(time.Date(2026, 12, 20, 10, 0, 0, 123e6, time.UTC)) {
			t.Errorf("migrated %+v", d)
		}
		for _, name := range []string{d.OldID, d.OldID[:5], d.ID, strings.ToLower(d.ID), strings.ToLower(d.ID[:8])} {
			if got, err := LoadDraft(dir, name); err != nil || got.Text != d.Text {
				t.Errorf("LoadDraft(%q) = %+v %v", name, got, err)
			}
		}
		if st, err := os.Stat(filepath.Join(dir, "drafts", d.ID+".json")); err != nil || st.Mode().Perm() != 0o600 && os.PathSeparator == '/' {
			t.Errorf("file %v %v", st, err)
		}
	}
	if _, err := LoadDraft(dir, "mj4x"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Errorf("ambiguous: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "drafts", "mj4x1abc.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the old file is still there: %v", err)
	}
	if b, err := os.ReadFile(broken); err != nil || string(b) != "{half a dra" {
		t.Errorf("the unreadable file: %q %v", b, err)
	}
}

func TestAnInterruptedMigrationEndsTheSame(t *testing.T) {
	dir := t.TempDir()
	writeOldDraft(t, dir, "mj4x1abc", "first")
	ds, _ := Drafts(dir, "")
	id := ds[0].ID
	// as if the old file had not been removed yet
	writeOldDraft(t, dir, "mj4x1abc", "first")
	ds, _ = Drafts(dir, "")
	if len(ds) != 1 || ds[0].ID != id {
		t.Errorf("drafts %+v", ds)
	}
}

func TestDraftsThatChangedMeanwhile(t *testing.T) {
	dir := t.TempDir()
	d := &Draft{Account: "maya@x", Text: "one"}
	if err := SaveDraft(dir, d); err != nil {
		t.Fatal(err)
	}
	seen := d.UpdatedAt
	other := *d
	other.Text = "two"
	if err := UpdateDraft(dir, &other, seen); err != nil || !other.UpdatedAt.After(seen) {
		t.Fatalf("update %v, %v → %v", err, seen, other.UpdatedAt)
	}
	stale := *d
	stale.Text = "three"
	if err := UpdateDraft(dir, &stale, seen); !errors.Is(err, ErrDraftChanged) {
		t.Errorf("UpdateDraft: %v", err)
	}
	if err := PutDraft(dir, &stale, seen); !errors.Is(err, ErrDraftChanged) {
		t.Errorf("PutDraft: %v", err)
	}
	if err := PutDraft(dir, &stale, time.Time{}); !errors.Is(err, ErrDraftChanged) {
		t.Errorf("PutDraft of a new one: %v", err)
	}
	if err := RemoveDraft(dir, d.ID, seen); !errors.Is(err, ErrDraftChanged) {
		t.Errorf("RemoveDraft: %v", err)
	}
	if got, _ := LoadDraft(dir, d.ID); got.Text != "two" {
		t.Errorf("draft %+v", got)
	}
	// from another device it keeps its own time
	at := time.Date(2026, 1, 2, 3, 4, 5, 6e6, time.UTC)
	stale.UpdatedAt = at
	if err := PutDraft(dir, &stale, other.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	if got, _ := LoadDraft(dir, d.ID); got.Text != "three" || !got.UpdatedAt.Equal(at) {
		t.Errorf("draft %+v", got)
	}
	if err := RemoveDraft(dir, d.ID, at); err != nil {
		t.Fatal(err)
	}
	if err := UpdateDraft(dir, d, seen); err != nil {
		t.Errorf("an edit of a deleted draft writes it again: %v", err)
	}
}

func TestDraftsSavedAtTheSameTime(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			if err := SaveDraft(dir, &Draft{Account: "maya@x", Text: fmt.Sprint(i)}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if ds, _ := Drafts(dir, ""); len(ds) != 8 {
		t.Errorf("%d drafts", len(ds))
	}
}
