// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package store

import "testing"

func TestRefMixedKinds(t *testing.T) {
	dir := t.TempDir()
	if err := SaveListing(dir, "me@x", Listing{Kind: "mixed", IDs: []string{"10", "20"}, Kinds: []string{"status", "account"}}); err != nil {
		t.Fatal(err)
	}
	for ref, want := range map[string][2]string{"@1": {"10", "status"}, "@2": {"20", "account"}} {
		id, kind, ok, err := Ref(dir, "me@x", ref)
		if !ok || err != nil || id != want[0] || kind != want[1] {
			t.Errorf("Ref(%s) = %s %s %v %v", ref, id, kind, ok, err)
		}
	}
	if _, _, ok, err := Ref(dir, "me@x", "@3"); !ok || err == nil {
		t.Error("@3 should be out of range")
	}
	if _, _, ok, _ := Ref(dir, "me@x", "@maya"); ok {
		t.Error("@maya is not an index")
	}
	// an empty listing replaces the old one
	_ = SaveListing(dir, "me@x", Listing{Kind: "status"})
	if _, _, _, err := Ref(dir, "me@x", "@1"); err == nil {
		t.Error("@1 must not reach back past an empty listing")
	}
}
