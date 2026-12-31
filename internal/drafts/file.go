// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

// Package drafts keeps the drafts of an account the same on every device, as
// files in the account's own Nextcloud: Aloha Social/Drafts/<UUID>.json. All
// Aloha clients read and write the same files and decide by the same rules.
package drafts

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/alohasocial/cli/internal/store"
)

// Format is the version of the file. A file with a later one is neither read
// nor written over.
const Format = 1

const timeLayout = "2006-01-02T15:04:05.000Z"

// File is one draft in the folder. A deleted draft leaves a tombstone, a file
// without content, from which a device that was offline learns of the deletion.
type File struct {
	ID string
	// Stamp is when the draft was last changed, or deleted.
	Stamp   time.Time
	Deleted bool
	// Fields is the content as it is in the file, with what this client has
	// no use for.
	Fields map[string]json.RawMessage
}

var errUnreadable = errors.New("not a draft of a format this version knows")

// Tombstone is the file of a deleted draft.
func Tombstone(id string, at time.Time) *File {
	return &File{ID: id, Stamp: ms(at), Deleted: true}
}

// ms is a time as the file keeps it.
func ms(t time.Time) time.Time { return t.UTC().Truncate(time.Millisecond) }

// sameTime compares times that may have been through a file.
func sameTime(a, b time.Time) bool { return a.Sub(b).Abs() < time.Millisecond }

// Decode reads a file. Anything that is not surely a draft of this format is
// an error, so that it is left alone.
func Decode(b []byte) (*File, error) {
	var raw struct {
		Format    int                        `json:"format"`
		ID        string                     `json:"id"`
		UpdatedAt string                     `json:"updatedAt"`
		DeletedAt *string                    `json:"deletedAt"`
		Draft     map[string]json.RawMessage `json:"draft"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, errUnreadable
	}
	f := &File{ID: strings.ToUpper(raw.ID), Deleted: raw.DeletedAt != nil || raw.Draft == nil}
	stamp := raw.UpdatedAt
	if raw.DeletedAt != nil {
		stamp = *raw.DeletedAt
	}
	at, err := time.Parse(time.RFC3339, stamp)
	if err != nil || raw.Format < 1 || raw.Format > Format || !store.IsID(f.ID) {
		return nil, errUnreadable
	}
	f.Stamp = ms(at)
	if !f.Deleted {
		f.Fields = raw.Draft
		if t, ok := raw.Draft["text"]; ok && !isString(t) {
			return nil, errUnreadable
		}
	}
	return f, nil
}

func isString(raw json.RawMessage) bool {
	var s *string
	return json.Unmarshal(raw, &s) == nil
}

// Encode writes the file indented and in order: it is the person's own file,
// and they may read it.
func (f *File) Encode() ([]byte, error) {
	m := map[string]any{"format": Format, "id": f.ID, "updatedAt": f.Stamp.UTC().Format(timeLayout)}
	if f.Deleted {
		m["deletedAt"] = m["updatedAt"]
	} else {
		m["draft"] = f.Fields
	}
	return encodeJSON(m, "  ")
}

// encodeJSON leaves <, > and & as they were typed.
func encodeJSON(v any, indent string) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", indent)
	err := enc.Encode(v)
	return buf.Bytes(), err
}

// mapped are the fields a store.Draft has a place for.
var mapped = []string{"text", "spoilerText", "visibility", "sensitive", "language", "inReplyToID",
	"quotedID", "uploadedMediaIDs", "attachmentsLeftOnDevice", "pollOptions", "pollExpiresIn",
	"pollMultiple", "scheduledAt", "idempotencyKey", "threadSegments", "isConflictCopy"}

// FileOf is the file for a draft of this device. audience stands in for "the
// account's default", which means nothing to another device.
func FileOf(d *store.Draft, audience string) *File {
	fields := maps.Clone(d.OtherFields)
	if fields == nil {
		fields = map[string]json.RawMessage{}
	}
	set := func(k string, v any) {
		b, err := encodeJSON(v, "")
		if err != nil {
			panic(fmt.Sprintf("drafts: %s: %v", k, err)) // only strings, numbers and lists of them
		}
		fields[k] = bytes.TrimSpace(b)
	}
	optional := func(k, v string) {
		if v != "" {
			set(k, v)
		}
	}
	list := func(k string, v []string) {
		if v == nil {
			v = []string{}
		}
		set(k, v)
	}
	visibility := d.Visibility
	if visibility == "" {
		visibility = audience
	}
	// Files on this machine do not travel, nor do their paths. Their number does.
	left := len(d.Media) + len(d.FromFiles)
	if left == 0 {
		left = d.AttachmentsElsewhere
	}
	key := d.IdempotencyKey
	if key == "" {
		key = d.ID
	}
	set("text", d.Text)
	set("spoilerText", d.SpoilerText)
	set("visibility", visibility)
	set("sensitive", d.Sensitive)
	optional("language", d.Language)
	optional("inReplyToID", d.InReplyToID)
	optional("quotedID", d.QuoteID)
	list("uploadedMediaIDs", d.MediaIDs)
	set("attachmentsLeftOnDevice", left)
	list("pollOptions", d.PollOptions)
	if d.PollSeconds > 0 {
		set("pollExpiresIn", d.PollSeconds)
	}
	set("pollMultiple", d.PollMulti)
	if !d.ScheduleAt.IsZero() {
		set("scheduledAt", d.ScheduleAt.UTC().Format(timeLayout))
	}
	set("idempotencyKey", key)
	list("threadSegments", d.ThreadSegments)
	set("isConflictCopy", d.ConflictCopy)
	for k, v := range map[string]any{"pollHideTotals": false, "marksAsAIGenerated": false, "threadIndex": 0, "threadPosition": 0} {
		if _, ok := fields[k]; !ok {
			set(k, v)
		}
	}
	return &File{ID: d.ID, Stamp: ms(d.UpdatedAt), Fields: fields}
}

// Draft is the draft in the file, for an account of this device. mine is the
// version here, or nil: what never travels is taken over from it.
func (f *File) Draft(account string, mine *store.Draft) *store.Draft {
	d := &store.Draft{ID: f.ID, Account: account, UpdatedAt: f.Stamp, Visibility: "public"}
	get := func(k string, into any) {
		if raw, ok := f.Fields[k]; ok {
			_ = json.Unmarshal(raw, into) // a field of another type has its default
		}
	}
	get("text", &d.Text)
	get("spoilerText", &d.SpoilerText)
	get("visibility", &d.Visibility)
	get("sensitive", &d.Sensitive)
	get("language", &d.Language)
	get("inReplyToID", &d.InReplyToID)
	get("quotedID", &d.QuoteID)
	get("uploadedMediaIDs", &d.MediaIDs)
	get("pollOptions", &d.PollOptions)
	get("pollExpiresIn", &d.PollSeconds)
	get("pollMultiple", &d.PollMulti)
	get("scheduledAt", &d.ScheduleAt)
	get("idempotencyKey", &d.IdempotencyKey)
	get("threadSegments", &d.ThreadSegments)
	get("isConflictCopy", &d.ConflictCopy)
	if d.IdempotencyKey == "" {
		d.IdempotencyKey = d.ID
	}
	d.MediaIDs, d.PollOptions, d.ThreadSegments = orNil(d.MediaIDs), orNil(d.PollOptions), orNil(d.ThreadSegments)
	left := 0
	get("attachmentsLeftOnDevice", &left)
	if mine != nil {
		d.OldID = mine.OldID
		if n := len(mine.Media) + len(mine.FromFiles); n > 0 && n == left {
			d.Media, d.Alt, d.FromFiles, left = mine.Media, mine.Alt, mine.FromFiles, 0
		}
	}
	d.AttachmentsElsewhere = max(left, 0)
	for k, v := range f.Fields {
		if slices.Contains(mapped, k) {
			continue
		}
		if d.OtherFields == nil {
			d.OtherFields = map[string]json.RawMessage{}
		}
		d.OtherFields[k] = v
	}
	return d
}

func orNil(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	return s
}

// sameContent says whether two files are the same draft, whatever their times
// say. An empty field is as good as a missing one, and the idempotency key is
// not something anybody wrote.
func sameContent(a, b *File) bool {
	return reflect.DeepEqual(bare(a.Fields), bare(b.Fields))
}

func bare(fields map[string]json.RawMessage) map[string]any {
	out := map[string]any{}
	for k, raw := range fields {
		var v any
		if k == "idempotencyKey" || json.Unmarshal(raw, &v) != nil {
			continue
		}
		if s, ok := v.(string); ok && k == "scheduledAt" {
			if t, err := time.Parse(time.RFC3339, s); err == nil {
				v = ms(t).Format(timeLayout)
			}
		}
		if list, ok := v.([]any); ok && len(list) == 0 || v == nil || v == "" || v == false || v == 0.0 {
			continue
		}
		out[k] = v
	}
	if _, poll := out["pollOptions"]; !poll {
		for _, k := range []string{"pollExpiresIn", "pollMultiple", "pollHideTotals"} {
			delete(out, k)
		}
	}
	return out
}
