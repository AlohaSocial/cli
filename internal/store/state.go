// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Listing remembers what the last listing showed, so `@3` can name its third item.
type Listing struct {
	Kind string   `json:"kind"` // "status" or "account"
	IDs  []string `json:"ids"`
	// Kinds, when set, gives the kind of each item (a listing that mixes
	// posts and accounts, like Activities or search results).
	Kinds []string  `json:"kinds,omitempty"`
	Accts []string  `json:"accts,omitempty"`
	At    time.Time `json:"at"`
}

func stateName(account string) string {
	return strings.NewReplacer("/", "_", "\\", "_", ":", "_", "@", "_at_").Replace(account)
}

// SaveListing records the items of the last listing for account.
func SaveListing(stateDir, account string, l Listing) error {
	l.At = time.Now().UTC()
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(stateDir, "listings", stateName(account)+".json"), b, 0o600)
}

// LoadListing reads the last listing for account.
func LoadListing(stateDir, account string) (*Listing, error) {
	b, err := os.ReadFile(filepath.Join(stateDir, "listings", stateName(account)+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("there is no earlier listing to refer to with @N")
	}
	if err != nil {
		return nil, err
	}
	var l Listing
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, err
	}
	return &l, nil
}

// Ref resolves "@N" against the last listing. ok is false when s is not of that form.
func Ref(stateDir, account, s string) (id, kind string, ok bool, err error) {
	if !strings.HasPrefix(s, "@") {
		return "", "", false, nil
	}
	n, convErr := strconv.Atoi(s[1:])
	if convErr != nil {
		return "", "", false, nil
	}
	l, err := LoadListing(stateDir, account)
	if err != nil {
		return "", "", true, err
	}
	if n < 1 || n > len(l.IDs) {
		return "", "", true, fmt.Errorf("@%d is not in the last listing (it had %d items)", n, len(l.IDs))
	}
	kind = l.Kind
	if len(l.Kinds) == len(l.IDs) && l.Kinds[n-1] != "" {
		kind = l.Kinds[n-1]
	}
	return l.IDs[n-1], kind, true, nil
}
