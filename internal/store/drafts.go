// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Draft is a post that is still being written. It is kept on this machine
// and, for a connected account, as a file in the account's Nextcloud Files
// (package drafts).
type Draft struct {
	// ID is a UUID in capitals, the same on every device.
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

	// OldID is the shorter id the draft had before ids were UUIDs. It still names it.
	OldID string `json:"old_id,omitempty"`
	// IdempotencyKey is sent with the post, so that a draft sent twice, by
	// two devices or after a timeout, is posted once.
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	// AttachmentsElsewhere counts the files that are only on the device the
	// draft was written on.
	AttachmentsElsewhere int `json:"attachments_elsewhere,omitempty"`
	// ThreadSegments are the posts of a thread that follow Text.
	ThreadSegments []string `json:"thread_segments,omitempty"`
	// ConflictCopy marks the older version of a draft that two devices changed.
	ConflictCopy bool `json:"conflict_copy,omitempty"`
	// OtherFields is what another client keeps in the draft and this one has
	// no field for. It goes back into the file as it came.
	OtherFields map[string]json.RawMessage `json:"other_fields,omitempty"`
}

// Attachments is how many files and uploads the draft has, wherever they are.
func (d *Draft) Attachments() int {
	return len(d.Media) + len(d.FromFiles) + len(d.MediaIDs) + d.AttachmentsElsewhere
}

// NewID makes a random UUID in capitals.
func NewID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return formatID(b, 4)
}

func formatID(b [16]byte, version byte) string {
	b[6] = b[6]&0x0f | version<<4
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%X-%X-%X-%X-%X", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// IsID says whether s is a UUID in capitals.
func IsID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, r := range s {
		dash := i == 8 || i == 13 || i == 18 || i == 23
		if dash != (r == '-') || !dash && !strings.ContainsRune("0123456789ABCDEF", r) {
			return false
		}
	}
	return true
}

// ErrDraftChanged means that the draft on disk is not the one that was read.
var ErrDraftChanged = errors.New("the draft has changed meanwhile")

func draftsDir(stateDir string) string { return filepath.Join(stateDir, "drafts") }

func draftPath(stateDir, id string) string { return filepath.Join(draftsDir(stateDir), id+".json") }

// lockDrafts guards the files of drafts against other aloha processes. It is
// held only while files are read and written, never across a request.
func lockDrafts(stateDir string) (*Lock, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return AcquireLock(ctx, stateDir, "drafts")
}

// SaveDraft writes d as changed now. A draft without an id gets one.
func SaveDraft(stateDir string, d *Draft) error {
	lock, err := lockDrafts(stateDir)
	if err != nil {
		return err
	}
	defer lock.Release()
	return saveDraft(stateDir, d)
}

// UpdateDraft is SaveDraft for a draft that was read before: it returns
// ErrDraftChanged, and writes nothing, when the one on disk is not from the
// time seen any more. A draft that is gone from the disk is written again.
func UpdateDraft(stateDir string, d *Draft, seen time.Time) error {
	lock, err := lockDrafts(stateDir)
	if err != nil {
		return err
	}
	defer lock.Release()
	now, err := readDraft(draftPath(stateDir, d.ID))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if now != nil && !now.UpdatedAt.Equal(seen) {
		return ErrDraftChanged
	}
	return saveDraft(stateDir, d)
}

func saveDraft(stateDir string, d *Draft) error {
	if d.ID == "" {
		d.ID = NewID()
	}
	if d.IdempotencyKey == "" {
		d.IdempotencyKey = d.ID
	}
	// The file that travels has milliseconds, and a change must never carry
	// the time of the version it replaces.
	now := time.Now().UTC().Truncate(time.Millisecond)
	if old := d.UpdatedAt.UTC().Truncate(time.Millisecond); now.Equal(old) {
		now = now.Add(time.Millisecond)
	}
	d.UpdatedAt = now
	return writeDraft(stateDir, d)
}

func writeDraft(stateDir string, d *Draft) error {
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(draftPath(stateDir, d.ID), b, 0o600)
}

// PutDraft writes a draft that came from another device, with the time it has
// there. It returns ErrDraftChanged when the draft here is no longer from the
// time seen (zero: when there is one).
func PutDraft(stateDir string, d *Draft, seen time.Time) error {
	lock, err := lockDrafts(stateDir)
	if err != nil {
		return err
	}
	defer lock.Release()
	if err := expectDraft(stateDir, d.ID, seen); err != nil {
		return err
	}
	return writeDraft(stateDir, d)
}

// RemoveDraft deletes a draft unless it has changed since seen (ErrDraftChanged).
func RemoveDraft(stateDir, id string, seen time.Time) error {
	lock, err := lockDrafts(stateDir)
	if err != nil {
		return err
	}
	defer lock.Release()
	if err := expectDraft(stateDir, id, seen); err != nil {
		return err
	}
	return os.Remove(draftPath(stateDir, id))
}

func expectDraft(stateDir, id string, seen time.Time) error {
	d, err := readDraft(draftPath(stateDir, id))
	switch {
	case errors.Is(err, os.ErrNotExist):
		if !seen.IsZero() {
			return ErrDraftChanged
		}
		return nil
	case err != nil:
		return err
	case seen.IsZero() || !d.UpdatedAt.Equal(seen):
		return ErrDraftChanged
	}
	return nil
}

// DeleteDraft removes one draft.
func DeleteDraft(stateDir, id string) error {
	lock, err := lockDrafts(stateDir)
	if err != nil {
		return err
	}
	defer lock.Release()
	return os.Remove(draftPath(stateDir, id))
}

func readDraft(path string) (*Draft, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var d Draft
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

// Drafts lists the drafts of account (all accounts when account is ""), newest first.
func Drafts(stateDir, account string) ([]*Draft, error) {
	names, err := draftNames(stateDir)
	if err != nil {
		return nil, err
	}
	for _, n := range names {
		if !IsID(n) {
			if migrateDrafts(stateDir) == nil {
				names, err = draftNames(stateDir)
			}
			break
		}
	}
	if err != nil {
		return nil, err
	}
	var out []*Draft
	for _, n := range names {
		d, err := readDraft(draftPath(stateDir, n))
		if err == nil && (account == "" || d.Account == account) {
			out = append(out, d)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out, nil
}

// draftNames are the names of the draft files, without the ending.
func draftNames(stateDir string) ([]string, error) {
	entries, err := os.ReadDir(draftsDir(stateDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if n, ok := strings.CutSuffix(e.Name(), ".json"); ok && !strings.HasPrefix(n, ".") {
			out = append(out, n)
		}
	}
	return out, nil
}

// DraftIDs are the ids of all draft files, readable or not. known is false when
// the folder is not there at all, so that nothing can be told from its absence.
func DraftIDs(stateDir string) (ids []string, known bool, err error) {
	if _, err := os.Stat(draftsDir(stateDir)); errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	ids, err = draftNames(stateDir)
	return ids, true, err
}

// migrateDrafts gives every draft with an id of the older form a UUID. The new
// file is complete before the old one goes. The UUID follows from the old id,
// so a migration that was interrupted ends the same when it runs again. A file
// that cannot be read stays where it is.
func migrateDrafts(stateDir string) error {
	lock, err := lockDrafts(stateDir)
	if err != nil {
		return err
	}
	defer lock.Release()
	names, err := draftNames(stateDir)
	if err != nil {
		return err
	}
	for _, old := range names {
		if IsID(old) {
			continue
		}
		path := draftPath(stateDir, old)
		d, err := readDraft(path)
		if err != nil {
			continue
		}
		sum := sha256.Sum256([]byte("aloha draft\x00" + d.Account + "\x00" + old))
		d.OldID, d.ID = old, formatID([16]byte(sum[:16]), 8)
		if d.IdempotencyKey == "" {
			d.IdempotencyKey = d.ID
		}
		if d.UpdatedAt.IsZero() {
			if st, err := os.Stat(path); err == nil {
				d.UpdatedAt = st.ModTime()
			}
		}
		d.UpdatedAt = d.UpdatedAt.UTC().Truncate(time.Millisecond)
		if _, err := os.Stat(draftPath(stateDir, d.ID)); errors.Is(err, os.ErrNotExist) {
			if err := writeDraft(stateDir, d); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	return nil
}

// LoadDraft reads one draft by id, by a prefix of it that no other draft has,
// or by the id it had before ids were UUIDs. Upper and lower case are the same.
func LoadDraft(stateDir, id string) (*Draft, error) {
	all, err := Drafts(stateDir, "")
	if err != nil {
		return nil, err
	}
	want := strings.ToUpper(id)
	if want == "" {
		return nil, errors.New("no draft id given")
	}
	for _, d := range all {
		if strings.ToUpper(d.ID) == want || strings.ToUpper(d.OldID) == want {
			return d, nil
		}
	}
	var hit *Draft
	for _, d := range all {
		if strings.HasPrefix(strings.ToUpper(d.ID), want) || strings.HasPrefix(strings.ToUpper(d.OldID), want) {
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

// DraftLedgerPath is where package drafts remembers what it last synced for account.
func DraftLedgerPath(stateDir, account string) string {
	return filepath.Join(stateDir, "draftsync", stateName(account)+".json")
}

// WriteDraftLedger replaces that file.
func WriteDraftLedger(stateDir, account string, b []byte) error {
	return writeFileAtomic(DraftLedgerPath(stateDir, account), b, 0o600)
}
