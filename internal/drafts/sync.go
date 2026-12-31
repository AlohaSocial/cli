// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package drafts

import (
	"context"
	"errors"
	"time"

	"github.com/alohasocial/cli/internal/store"
)

// Folder is where synced drafts are kept.
type Folder interface {
	// List returns the ETag of every draft file by its id. A folder that is
	// not there is empty; one that cannot be read is an error.
	List(ctx context.Context) (map[string]string, error)
	// Read returns ErrGone for a file that is not there any more.
	Read(ctx context.Context, id string) ([]byte, error)
	// Write replaces the version with the ETag over; "" means that there is
	// none yet. It returns the new ETag, if the server gives one, and
	// ErrChangedThere when the file there is another.
	Write(ctx context.Context, id string, data []byte, over string) (string, error)
	Remove(ctx context.Context, id, over string) error
}

var (
	// ErrGone means that the file is not there any more.
	ErrGone = errors.New("the draft is gone from the server")
	// ErrChangedThere means that another device was faster.
	ErrChangedThere = errors.New("another device changed the draft meanwhile")
)

// Outcome counts what a sync did.
type Outcome struct {
	Sent     int `json:"sent"`
	Received int `json:"received"`
	// Deleted counts deletions passed on in either direction.
	Deleted int `json:"deleted"`
	// Copies are the ids of the conflict copies made.
	Copies []string `json:"conflict_copies"`
	// Skipped counts files that were left alone: of a later format, or not readable.
	Skipped int `json:"left_alone"`
	Failed  int `json:"failed"`
	// Err is why the first step that failed did.
	Err error `json:"-"`
}

// Syncer syncs the drafts of one account.
type Syncer struct {
	StateDir string
	Account  string
	Folder   Folder
	// Audience says what the account's default visibility is.
	Audience func() string
	Now      func() time.Time
	// Alive is called between requests.
	Alive func()
}

// Sync does one round and brings ledger up to date with what was done. A step
// that failed is tried again by the next round. An error means that the folder
// could not be read, and that nothing was changed on either side.
func (s *Syncer) Sync(ctx context.Context, ledger *Ledger) (*Outcome, error) {
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	local, err := store.Drafts(s.StateDir, s.Account)
	if err != nil {
		return nil, err
	}
	files, known, err := store.DraftIDs(s.StateDir)
	if err != nil {
		return nil, err
	}
	if !known {
		// The folder of the drafts here is gone as a whole. That is not
		// somebody deleting every draft.
		ledger.Drafts = map[string]Entry{}
	}
	listing, err := s.Folder.List(ctx)
	if err != nil {
		return nil, err
	}

	out := &Outcome{Copies: []string{}}
	m := &Merge{Account: s.Account, Audience: s.Audience, Now: ms(now()), Exclude: map[string]bool{}, NewID: store.NewID}
	for _, id := range files {
		m.Exclude[id] = true // a draft file that cannot be read is not a deleted draft
	}
	for _, d := range local {
		if store.IsID(d.ID) {
			delete(m.Exclude, d.ID)
		} else {
			m.Exclude[d.ID] = true
		}
	}
	remote := map[string]Remote{}
	for id, etag := range listing {
		if e, ok := ledger.Drafts[id]; ok && etag != "" && e.ETag == etag {
			remote[id] = Remote{ETag: etag}
			continue
		}
		s.alive()
		b, err := s.Folder.Read(ctx, id)
		if errors.Is(err, ErrGone) {
			m.Exclude[id] = true
			continue
		}
		if err != nil {
			return nil, err
		}
		f, err := Decode(b)
		if err != nil || f.ID != id {
			m.Exclude[id] = true
			out.Skipped++
			continue
		}
		remote[id] = Remote{ETag: etag, File: f}
	}

	for _, step := range m.Plan(local, remote, ledger.Drafts) {
		for _, a := range step.Actions {
			s.alive()
			if err := s.do(ctx, a, ledger, out); err != nil {
				if ctx.Err() != nil {
					return out, ctx.Err()
				}
				out.Failed++
				if out.Err == nil {
					out.Err = err
				}
				break
			}
		}
	}
	ledger.SyncedAt = now().UTC()
	return out, nil
}

func (s *Syncer) alive() {
	if s.Alive != nil {
		s.Alive()
	}
}

func (s *Syncer) do(ctx context.Context, a Action, ledger *Ledger, out *Outcome) error {
	switch a.Kind {
	case SaveLocal:
		if err := store.PutDraft(s.StateDir, a.Draft, a.Expected); err != nil {
			return err
		}
		ledger.Drafts[a.ID] = *a.Entry
		if a.Draft.ConflictCopy && a.Expected.IsZero() && a.Entry.ETag == "" {
			out.Copies = append(out.Copies, a.ID)
		} else {
			out.Received++
		}
	case DeleteLocal:
		if err := store.RemoveDraft(s.StateDir, a.ID, a.Expected); err != nil {
			return err
		}
		ledger.Drafts[a.ID] = *a.Entry
		out.Deleted++
	case Upload:
		b, err := a.File.Encode()
		if err != nil {
			return err
		}
		etag, err := s.Folder.Write(ctx, a.ID, b, a.Over)
		if err != nil {
			return err
		}
		ledger.Drafts[a.ID] = Entry{Stamp: a.File.Stamp, Deleted: a.File.Deleted, ETag: etag}
		if a.File.Deleted {
			out.Deleted++
		} else {
			out.Sent++
		}
	case RemoveRemote:
		if err := s.Folder.Remove(ctx, a.ID, a.Over); err != nil && !errors.Is(err, ErrGone) {
			return err
		}
		delete(ledger.Drafts, a.ID)
	case Remember:
		if a.Entry == nil {
			delete(ledger.Drafts, a.ID)
		} else {
			ledger.Drafts[a.ID] = *a.Entry
		}
	}
	return nil
}
