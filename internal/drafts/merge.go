// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package drafts

import (
	"slices"
	"time"

	"github.com/alohasocial/cli/internal/store"
)

// TombstoneLifetime is how long the folder remembers a deletion. A device that
// stays offline for longer brings the draft back.
const TombstoneLifetime = 60 * 24 * time.Hour

// AnyETag stands for the state of a file for which the server gave no ETag.
const AnyETag = "*"

// Remote is one file in the folder.
type Remote struct {
	ETag string
	// File is nil when it was not fetched because its ETag is the one in the
	// ledger: it is what this device last synced.
	File *File
}

// Kind says what an Action does.
type Kind int

const (
	// SaveLocal writes Draft here, if the one here is still from Expected (zero: absent).
	SaveLocal Kind = iota
	// DeleteLocal deletes the draft here, if it is still from Expected.
	DeleteLocal
	// Upload writes File there, over the version with Over ("": there must be none).
	Upload
	// RemoveRemote removes the file there, an expired tombstone.
	RemoveRemote
	// Remember changes only the ledger, to Entry (nil: forget the draft).
	Remember
)

// Action is one thing to do about a draft.
type Action struct {
	Kind     Kind
	ID       string
	Draft    *store.Draft
	File     *File
	Expected time.Time
	Over     string
	Entry    *Entry
}

// Step is everything to do about one draft. The actions run in order and stop
// at the first one that fails, so that the version a conflict copy is made of
// is never written over before the copy is safe.
type Step struct {
	ID      string
	Actions []Action
}

// Merge decides what one sync does.
//
//  1. Text is never lost. When two devices changed a draft differently, the
//     newer version keeps the draft and the older becomes a copy beside it.
//     An edit made after a deletion elsewhere brings the draft back.
//  2. The newest version wins where only one side changed.
//  3. A deletion is applied only to a draft that has not changed here since
//     this device last synced it.
type Merge struct {
	Account string
	// Audience says what "the account's default" is, for other devices. It is
	// asked for only when a draft with that audience is sent there.
	Audience func() string
	Now      time.Time
	// Exclude names the drafts to leave alone this time.
	Exclude map[string]bool
	NewID   func() string
}

// Plan returns the steps that bring this device and the folder into agreement.
func (m *Merge) Plan(local []*store.Draft, remote map[string]Remote, ledger map[string]Entry) []Step {
	mine := map[string]*store.Draft{}
	ids := []string{}
	for _, d := range local {
		mine[d.ID] = d
		ids = append(ids, d.ID)
	}
	for id := range remote {
		ids = append(ids, id)
	}
	for id := range ledger {
		ids = append(ids, id)
	}
	slices.Sort(ids) // the same input always makes the same plan
	var steps []Step
	for _, id := range slices.Compact(ids) {
		if m.Exclude[id] {
			continue
		}
		var there *Remote
		if r, ok := remote[id]; ok {
			there = &r
		}
		var base *Entry
		if e, ok := ledger[id]; ok {
			base = &e
		}
		if actions := m.decide(id, mine[id], there, base); len(actions) > 0 {
			steps = append(steps, Step{ID: id, Actions: actions})
		}
	}
	return steps
}

func (m *Merge) decide(id string, mine *store.Draft, there *Remote, base *Entry) []Action {
	changedHere := mine != nil && (base == nil || base.Deleted || !sameTime(mine.UpdatedAt, base.Stamp))
	expired := func(at time.Time) bool { return m.Now.Sub(at) > TombstoneLifetime }

	if there == nil {
		// New here; or a file that somebody took away by hand, which is not
		// surely meant as a deletion.
		if mine != nil {
			return []Action{m.upload(mine, "")}
		}
		if base != nil {
			return []Action{{Kind: Remember, ID: id}}
		}
		return nil
	}

	over := there.ETag
	if over == "" {
		over = AnyETag
	}
	bury := Action{Kind: Upload, ID: id, File: Tombstone(id, m.Now), Over: over}
	clearAway := Action{Kind: RemoveRemote, ID: id, Over: over}

	if there.File == nil {
		switch {
		case base == nil:
			return nil // nothing is known about it, and a guess could only do harm
		case mine != nil && changedHere:
			return []Action{m.upload(mine, over)}
		case mine != nil:
			return nil
		case base.Deleted && expired(base.Stamp):
			return []Action{clearAway}
		case base.Deleted:
			return nil
		}
		return []Action{bury} // gone here and untouched there: deleted on this device
	}

	file := there.File
	changedThere := base == nil || base.Deleted != file.Deleted || !sameTime(base.Stamp, file.Stamp)
	entry := Entry{Stamp: file.Stamp, Deleted: file.Deleted, ETag: there.ETag}
	remember := func() []Action {
		if base != nil && base.same(entry) {
			return nil
		}
		return []Action{{Kind: Remember, ID: id, Entry: &entry}}
	}
	if file.Deleted {
		switch {
		case mine == nil && expired(file.Stamp):
			return []Action{clearAway}
		case mine == nil:
			return remember()
		case changedHere:
			return []Action{m.upload(mine, over)}
		}
		return []Action{{Kind: DeleteLocal, ID: id, Expected: mine.UpdatedAt, Entry: &entry}}
	}
	if mine == nil {
		// Deleted here and untouched there is a deletion to pass on. New
		// there, or edited there since, it is a draft.
		if base != nil && !base.Deleted && !changedThere {
			return []Action{bury}
		}
		return []Action{m.save(file, nil, entry)}
	}
	switch {
	case changedHere && changedThere:
		return m.bothChanged(mine, file, entry, over)
	case changedHere:
		return []Action{m.upload(mine, over)}
	case changedThere:
		return []Action{m.save(file, mine, entry)}
	}
	return remember()
}

func (m *Merge) fileOf(d *store.Draft) *File {
	audience := ""
	if d.Visibility == "" && m.Audience != nil {
		audience = m.Audience()
	}
	return FileOf(d, audience)
}

func (m *Merge) upload(d *store.Draft, over string) Action {
	return Action{Kind: Upload, ID: d.ID, File: m.fileOf(d), Over: over}
}

func (m *Merge) save(f *File, mine *store.Draft, e Entry) Action {
	a := Action{Kind: SaveLocal, ID: f.ID, Draft: f.Draft(m.Account, mine), Entry: &e}
	if mine != nil {
		a.Expected = mine.UpdatedAt
	}
	return a
}

func (m *Merge) bothChanged(mine *store.Draft, file *File, e Entry, over string) []Action {
	here := m.fileOf(mine)
	mineIsNewer := !here.Stamp.Before(file.Stamp)
	settle := m.save(file, mine, e)
	if mineIsNewer {
		settle = m.upload(mine, over)
	}
	if sameContent(here, file) {
		return []Action{settle}
	}
	older := *mine
	if mineIsNewer {
		older = *file.Draft(m.Account, mine)
	}
	// Its own id and its own key: the two are different posts now, and with
	// one key the server would swallow the second.
	older.ID, older.OldID, older.ConflictCopy = m.NewID(), "", true
	older.IdempotencyKey = older.ID
	older.UpdatedAt = ms(older.UpdatedAt)
	return []Action{
		{Kind: SaveLocal, ID: older.ID, Draft: &older, Entry: &Entry{Stamp: older.UpdatedAt}},
		m.upload(&older, ""),
		settle,
	}
}
