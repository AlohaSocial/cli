// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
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

// Draft is a post kept on this machine.
type Draft struct {
	ID          string    `json:"id"`
	Account     string    `json:"account"`
	Text        string    `json:"text"`
	SpoilerText string    `json:"spoiler_text,omitempty"`
	Visibility  string    `json:"visibility,omitempty"`
	InReplyToID string    `json:"in_reply_to_id,omitempty"`
	QuoteID     string    `json:"quote_id,omitempty"`
	Media       []string  `json:"media,omitempty"`
	Alt         []string  `json:"alt,omitempty"`
	Language    string    `json:"language,omitempty"`
	Sensitive   bool      `json:"sensitive,omitempty"`
	FromFiles   []string  `json:"from_files,omitempty"` // paths in the Nextcloud Files
	MediaIDs    []string  `json:"media_ids,omitempty"`  // already on the server
	PollOptions []string  `json:"poll_options,omitempty"`
	PollSeconds int       `json:"poll_seconds,omitempty"`
	PollMulti   bool      `json:"poll_multiple,omitempty"`
	ScheduleAt  time.Time `json:"schedule_at,omitzero"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func draftsDir(stateDir string) string { return filepath.Join(stateDir, "drafts") }

// SaveDraft writes d, giving it an id when it has none.
func SaveDraft(stateDir string, d *Draft) error {
	if d.ID == "" {
		d.ID = strconv.FormatInt(time.Now().UnixNano()/1e6, 36)
	}
	d.UpdatedAt = time.Now().UTC()
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(draftsDir(stateDir), d.ID+".json"), b, 0o600)
}

// Drafts lists the drafts of account (all accounts when account is ""), newest first.
func Drafts(stateDir, account string) ([]*Draft, error) {
	entries, err := os.ReadDir(draftsDir(stateDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []*Draft
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(draftsDir(stateDir), e.Name()))
		if err != nil {
			continue
		}
		var d Draft
		if json.Unmarshal(b, &d) != nil {
			continue
		}
		if account == "" || d.Account == account {
			out = append(out, &d)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out, nil
}

// LoadDraft reads one draft by id (or unique id prefix).
func LoadDraft(stateDir, id string) (*Draft, error) {
	all, err := Drafts(stateDir, "")
	if err != nil {
		return nil, err
	}
	var hit *Draft
	for _, d := range all {
		if d.ID == id {
			return d, nil
		}
		if strings.HasPrefix(d.ID, id) {
			if hit != nil {
				return nil, fmt.Errorf("draft id %q is ambiguous", id)
			}
			hit = d
		}
	}
	if hit == nil {
		return nil, fmt.Errorf("no draft %q (see `aloha drafts list`)", id)
	}
	return hit, nil
}

// DeleteDraft removes one draft.
func DeleteDraft(stateDir, id string) error {
	return os.Remove(filepath.Join(draftsDir(stateDir), id+".json"))
}
