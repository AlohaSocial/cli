// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package drafts

import (
	"encoding/json"
	"os"
	"time"

	"github.com/alohasocial/cli/internal/store"
)

// Entry is what this device and the folder last agreed on for one draft.
type Entry struct {
	Stamp   time.Time `json:"stamp"`
	Deleted bool      `json:"deleted,omitempty"`
	ETag    string    `json:"etag,omitempty"`
}

func (e Entry) same(o Entry) bool {
	return e.Deleted == o.Deleted && e.ETag == o.ETag && sameTime(e.Stamp, o.Stamp)
}

// Ledger remembers for one account what was last synced. It holds ids and
// times, nothing of a draft.
type Ledger struct {
	// Root and User say whose folder the entries are about.
	Root string `json:"root"`
	User string `json:"user"`
	// Login is the name the app password belongs to; User was asked for with it.
	Login    string           `json:"login"`
	SyncedAt time.Time        `json:"synced_at,omitzero"`
	Drafts   map[string]Entry `json:"drafts"`
}

// LoadLedger reads the ledger of account. A missing or damaged one is empty:
// then nothing is taken for deleted.
func LoadLedger(stateDir, account string) *Ledger {
	l := &Ledger{}
	if b, err := os.ReadFile(store.DraftLedgerPath(stateDir, account)); err == nil && json.Unmarshal(b, l) != nil {
		l = &Ledger{}
	}
	if l.Drafts == nil {
		l.Drafts = map[string]Entry{}
	}
	return l
}

// Save writes the ledger.
func (l *Ledger) Save(stateDir, account string) error {
	b, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	return store.WriteDraftLedger(stateDir, account, b)
}
