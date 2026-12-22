// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package store

import (
	"testing"

	"github.com/zalando/go-keyring"
)

// TestGetPrefersTheFileAfterARefusedKeyring: when the keyring refuses a
// renewed token it goes to the file, and the keyring's old one is spent.
func TestGetPrefersTheFileAfterARefusedKeyring(t *testing.T) {
	keyring.MockInit()
	t.Setenv("ALOHA_KEYRING", "")
	s := NewSecrets(t.TempDir())
	s.Warn = nil
	if err := s.Put("maya@x", &Secret{AccessToken: "old"}); err != nil {
		t.Fatal(err)
	}
	if err := s.writeFile(map[string]*Secret{"maya@x": {AccessToken: "new"}}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Get("maya@x"); err != nil || got.AccessToken != "new" {
		t.Fatalf("got %+v %v", got, err)
	}
	if err := s.Put("maya@x", &Secret{AccessToken: "newer"}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Get("maya@x"); err != nil || got.AccessToken != "newer" {
		t.Fatalf("got %+v %v", got, err)
	}
}
