// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package drafts

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alohasocial/cli/internal/store"
)

const acct = "maya@x"

var t0 = time.Unix(1_800_000_000, 0).UTC()

func after(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }

func draftAt(id, text string, at time.Time) *store.Draft {
	return &store.Draft{ID: id, Account: acct, Text: text, Visibility: "public", UpdatedAt: at, IdempotencyKey: id}
}

func entryAt(at time.Time) Entry { return Entry{Stamp: at, ETag: "e1"} }

func seen(etag string) Remote { return Remote{ETag: etag} }

// plan is a Merge with everything a test does not care about filled in.
func plan(now time.Time, local []*store.Draft, remote map[string]Remote, ledger map[string]Entry) []Action {
	m := Merge{Account: acct, Audience: func() string { return "unlisted" }, Now: now, NewID: func() string { return copyID }}
	var out []Action
	for _, s := range m.Plan(local, remote, ledger) {
		out = append(out, s.Actions...)
	}
	return out
}

const copyID = "00000000-0000-4000-8000-00000000C0B1"

func kinds(as []Action) []Kind {
	out := []Kind{}
	for _, a := range as {
		out = append(out, a.Kind)
	}
	return out
}

func wantKinds(t *testing.T, as []Action, want ...Kind) {
	t.Helper()
	if want == nil {
		want = []Kind{}
	}
	if got := kinds(as); !reflect.DeepEqual(got, want) {
		t.Fatalf("actions %v, want %v", got, want)
	}
}

func text(f *File) string { return f.Draft(acct, nil).Text }

func TestMergeDraftOnlyHereIsUploaded(t *testing.T) {
	d := draftAt(store.NewID(), "Hello", t0)
	as := plan(t0, []*store.Draft{d}, nil, nil)
	wantKinds(t, as, Upload)
	if as[0].Over != "" || as[0].File.ID != d.ID || text(as[0].File) != "Hello" || !as[0].File.Stamp.Equal(t0) {
		t.Errorf("upload %+v", as[0])
	}
}

func TestMergeDraftOnlyThereArrivesWithItsTime(t *testing.T) {
	// The account's name is this device's own, whatever wrote the file.
	there := draftAt(store.NewID(), "From the Mac", after(-60))
	there.Account = "somebody@elsewhere"
	as := plan(t0, nil, map[string]Remote{there.ID: {"e1", FileOf(there, "")}}, nil)
	wantKinds(t, as, SaveLocal)
	a := as[0]
	if a.Draft.Text != "From the Mac" || !a.Draft.UpdatedAt.Equal(after(-60)) || a.Draft.Account != acct || !a.Expected.IsZero() || a.Entry.ETag != "e1" {
		t.Errorf("saved %+v", a)
	}
}

func TestMergeUnchangedDoesNothing(t *testing.T) {
	d := draftAt(store.NewID(), "Same", t0)
	wantKinds(t, plan(t0, []*store.Draft{d}, map[string]Remote{d.ID: seen("e1")}, map[string]Entry{d.ID: entryAt(t0)}))
}

func TestMergeChangedOnlyHere(t *testing.T) {
	d := draftAt(store.NewID(), "Edited here", after(30))
	as := plan(t0, []*store.Draft{d}, map[string]Remote{d.ID: seen("e1")}, map[string]Entry{d.ID: entryAt(t0)})
	wantKinds(t, as, Upload)
	if as[0].Over != "e1" {
		t.Errorf("written over %q", as[0].Over)
	}
	// the same when the file was fetched, because its ETag is another
	same := draftAt(d.ID, "Old", t0)
	as = plan(t0, []*store.Draft{d}, map[string]Remote{d.ID: {"e2", FileOf(same, "")}}, map[string]Entry{d.ID: entryAt(t0)})
	wantKinds(t, as, Upload)
	if as[0].Over != "e2" || text(as[0].File) != "Edited here" {
		t.Errorf("upload %+v", as[0])
	}
}

func TestMergeChangedOnlyThere(t *testing.T) {
	id := store.NewID()
	mine, there := draftAt(id, "Old", t0), draftAt(id, "Edited there", after(30))
	as := plan(t0, []*store.Draft{mine}, map[string]Remote{id: {"e2", FileOf(there, "")}}, map[string]Entry{id: entryAt(t0)})
	wantKinds(t, as, SaveLocal)
	if as[0].Draft.Text != "Edited there" || !as[0].Expected.Equal(t0) || as[0].Entry.ETag != "e2" {
		t.Errorf("saved %+v", as[0])
	}
}

func TestMergeDeletedHere(t *testing.T) {
	id := store.NewID()
	as := plan(after(100), nil, map[string]Remote{id: seen("e1")}, map[string]Entry{id: entryAt(t0)})
	wantKinds(t, as, Upload)
	if f := as[0].File; !f.Deleted || !f.Stamp.Equal(after(100)) || as[0].Over != "e1" {
		t.Errorf("tombstone %+v", as[0])
	}
	// fetched, but with the version this device knows
	as = plan(after(100), nil, map[string]Remote{id: {"e2", FileOf(draftAt(id, "Same", t0), "")}}, map[string]Entry{id: entryAt(t0)})
	wantKinds(t, as, Upload)
	if !as[0].File.Deleted {
		t.Error("no tombstone")
	}
}

func TestMergeDeletedThere(t *testing.T) {
	id := store.NewID()
	as := plan(after(60), []*store.Draft{draftAt(id, "Doomed", t0)},
		map[string]Remote{id: {"e2", Tombstone(id, after(50))}}, map[string]Entry{id: entryAt(t0)})
	wantKinds(t, as, DeleteLocal)
	if a := as[0]; !a.Expected.Equal(t0) || !a.Entry.Deleted || !a.Entry.Stamp.Equal(after(50)) || a.Entry.ETag != "e2" {
		t.Errorf("deletion %+v", a)
	}
}

func TestMergeEditHereOutweighsDeletionThere(t *testing.T) {
	id := store.NewID()
	as := plan(after(60), []*store.Draft{draftAt(id, "Still writing", after(40))},
		map[string]Remote{id: {"e2", Tombstone(id, after(50))}}, map[string]Entry{id: entryAt(t0)})
	wantKinds(t, as, Upload)
	if text(as[0].File) != "Still writing" || as[0].Over != "e2" {
		t.Errorf("upload %+v", as[0])
	}
}

func TestMergeEditThereOutweighsDeletionHere(t *testing.T) {
	id := store.NewID()
	as := plan(after(60), nil, map[string]Remote{id: {"e2", FileOf(draftAt(id, "Edited on the iPad", after(40)), "")}},
		map[string]Entry{id: entryAt(t0)})
	wantKinds(t, as, SaveLocal)
	if as[0].Draft.Text != "Edited on the iPad" || !as[0].Expected.IsZero() {
		t.Errorf("saved %+v", as[0])
	}
}

func TestMergeDivergedNewerHere(t *testing.T) {
	id := store.NewID()
	mine, there := draftAt(id, "Phone version", after(90)), draftAt(id, "Mac version", after(30))
	as := plan(after(100), []*store.Draft{mine}, map[string]Remote{id: {"e2", FileOf(there, "")}}, map[string]Entry{id: entryAt(t0)})
	wantKinds(t, as, SaveLocal, Upload, Upload)
	c := as[0].Draft
	if c.ID != copyID || c.Text != "Mac version" || !c.ConflictCopy || c.IdempotencyKey == id || !as[0].Expected.IsZero() || !c.UpdatedAt.Equal(after(30)) {
		t.Errorf("copy %+v", c)
	}
	if as[1].File.ID != copyID || as[1].Over != "" || text(as[1].File) != "Mac version" {
		t.Errorf("copy upload %+v", as[1])
	}
	if as[2].File.ID != id || text(as[2].File) != "Phone version" || as[2].Over != "e2" {
		t.Errorf("kept %+v", as[2])
	}
}

func TestMergeDivergedNewerThere(t *testing.T) {
	id := store.NewID()
	mine, there := draftAt(id, "Phone version", after(30)), draftAt(id, "Mac version", after(90))
	mine.Media, mine.OldID = []string{"/tmp/a.jpg"}, "abc"
	as := plan(after(100), []*store.Draft{mine}, map[string]Remote{id: {"e2", FileOf(there, "")}}, map[string]Entry{id: entryAt(t0)})
	wantKinds(t, as, SaveLocal, Upload, SaveLocal)
	if c := as[0].Draft; c.Text != "Phone version" || !c.ConflictCopy || len(c.Media) != 1 || c.OldID != "" {
		t.Errorf("copy %+v", c)
	}
	if d := as[2].Draft; d.ID != id || d.Text != "Mac version" || !as[2].Expected.Equal(after(30)) || d.OldID != "abc" {
		t.Errorf("replaced %+v", d)
	}
	if mine.ConflictCopy || mine.ID != id {
		t.Error("the draft here was changed by planning")
	}
}

func TestMergeSameWordsOnBothMakeNoCopy(t *testing.T) {
	id := store.NewID()
	mine, there := draftAt(id, "Same words", after(30)), draftAt(id, "Same words", after(90))
	there.IdempotencyKey = "another"
	remote := map[string]Remote{id: {"e2", FileOf(there, "")}}
	as := plan(t0, []*store.Draft{mine}, remote, map[string]Entry{id: entryAt(t0)})
	wantKinds(t, as, SaveLocal)
	if !as[0].Draft.UpdatedAt.Equal(after(90)) {
		t.Errorf("time %v", as[0].Draft.UpdatedAt)
	}
	mine.UpdatedAt = after(120)
	wantKinds(t, plan(t0, []*store.Draft{mine}, remote, map[string]Entry{id: entryAt(t0)}), Upload)
}

func TestMergeWithoutALedgerKeepsBoth(t *testing.T) {
	id := store.NewID()
	mine, there := draftAt(id, "Mine", t0), draftAt(id, "Theirs", after(10))
	wantKinds(t, plan(t0, []*store.Draft{mine}, map[string]Remote{id: {"e1", FileOf(there, "")}}, nil), SaveLocal, Upload, SaveLocal)
}

func TestMergeTombstonesExpire(t *testing.T) {
	id := store.NewID()
	ledger := map[string]Entry{id: {Stamp: t0, Deleted: true, ETag: "e1"}}
	old := t0.Add(TombstoneLifetime + time.Second)
	as := plan(old, nil, map[string]Remote{id: seen("e1")}, ledger)
	wantKinds(t, as, RemoveRemote)
	if as[0].Over != "e1" {
		t.Errorf("removed %+v", as[0])
	}
	wantKinds(t, plan(old, nil, map[string]Remote{id: {"e2", Tombstone(id, t0)}}, nil), RemoveRemote)
	// A recent one stays, so that a device that was offline learns of it.
	wantKinds(t, plan(after(3600), nil, map[string]Remote{id: seen("e1")}, ledger))
	wantKinds(t, plan(after(3600), nil, map[string]Remote{id: {"e2", Tombstone(id, t0)}}, nil), Remember)
}

func TestMergeFileRemovedByHandIsNoDeletion(t *testing.T) {
	id := store.NewID()
	ledger := map[string]Entry{id: entryAt(t0)}
	as := plan(t0, []*store.Draft{draftAt(id, "Keep me", t0)}, nil, ledger)
	wantKinds(t, as, Upload)
	if as[0].Over != "" {
		t.Errorf("over %q", as[0].Over)
	}
	as = plan(t0, nil, nil, ledger) // gone on both sides
	wantKinds(t, as, Remember)
	if as[0].Entry != nil {
		t.Errorf("entry %+v", as[0].Entry)
	}
}

func TestMergeLeavesExcludedDraftsAlone(t *testing.T) {
	id := store.NewID()
	m := Merge{Account: acct, Now: t0, NewID: store.NewID, Exclude: map[string]bool{id: true}}
	steps := m.Plan([]*store.Draft{draftAt(id, "Open", t0)},
		map[string]Remote{id: {"e1", FileOf(draftAt(id, "Changed", after(30)), "")}}, map[string]Entry{id: entryAt(t0)})
	if len(steps) != 0 {
		t.Errorf("steps %+v", steps)
	}
}

func TestMergeNewETagOnlyChangesTheLedger(t *testing.T) {
	id := store.NewID()
	d := draftAt(id, "Same", t0)
	as := plan(t0, []*store.Draft{d}, map[string]Remote{id: {"e9", FileOf(d, "")}}, map[string]Entry{id: {Stamp: t0}})
	wantKinds(t, as, Remember)
	if as[0].Entry.ETag != "e9" || !as[0].Entry.Stamp.Equal(t0) {
		t.Errorf("entry %+v", as[0].Entry)
	}
}

func TestMergeFileNobodyKnowsAnythingAbout(t *testing.T) {
	id := store.NewID()
	wantKinds(t, plan(t0, []*store.Draft{draftAt(id, "x", t0)}, map[string]Remote{id: seen("e1")}, nil))
}

func TestMergeWithoutAnETagNeverWritesUnseen(t *testing.T) {
	id := store.NewID()
	as := plan(t0, []*store.Draft{draftAt(id, "x", after(5))}, map[string]Remote{id: {"", FileOf(draftAt(id, "y", t0), "")}}, map[string]Entry{id: entryAt(t0)})
	wantKinds(t, as, Upload)
	if as[0].Over != AnyETag {
		t.Errorf("over %q", as[0].Over)
	}
}

// -- the file ----------------------------------------------------------------

func reread(t *testing.T, f *File) *File {
	t.Helper()
	b, err := f.Encode()
	if err != nil {
		t.Fatal(err)
	}
	back, err := Decode(b)
	if err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	return back
}

func TestFileRoundTrip(t *testing.T) {
	d := &store.Draft{
		ID: store.NewID(), Account: acct, Text: "Round <trip> & \"back\"\n2nd", SpoilerText: "cw", Visibility: "unlisted",
		InReplyToID: "7", QuoteID: "8", Language: "de", Sensitive: true, MediaIDs: []string{"m1", "m2"},
		PollOptions: []string{"Yes", "No"}, PollSeconds: 3600, PollMulti: true, ScheduleAt: after(5), UpdatedAt: t0.Add(123 * time.Millisecond),
		IdempotencyKey: "key", ThreadSegments: []string{"second"}, ConflictCopy: true,
	}
	back := reread(t, FileOf(d, "")).Draft(acct, nil)
	back.OtherFields = nil
	if !reflect.DeepEqual(back, d) {
		t.Errorf("got  %+v\nwant %+v", back, d)
	}
}

func TestFileLooksLikeTheOtherClients(t *testing.T) {
	d := draftAt("6F9619FF-8B86-4011-B42D-00C04FC964FF", "a & b", t0.Add(120*time.Millisecond))
	b, _ := FileOf(d, "").Encode()
	for _, want := range []string{"{\n  \"draft\": {\n", `"text": "a & b"`, `"format": 1,`, `"id": "6F9619FF-8B86-4011-B42D-00C04FC964FF",`,
		`"updatedAt": "2027-01-15T08:00:00.120Z"`, `"uploadedMediaIDs": []`, `"threadPosition": 0`, `"marksAsAIGenerated": false`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("no %s in\n%s", want, b)
		}
	}
	b, _ = Tombstone(d.ID, t0).Encode()
	want := "{\n  \"deletedAt\": \"2027-01-15T08:00:00.000Z\",\n  \"format\": 1,\n  \"id\": \"6F9619FF-8B86-4011-B42D-00C04FC964FF\",\n  \"updatedAt\": \"2027-01-15T08:00:00.000Z\"\n}\n"
	if string(b) != want {
		t.Errorf("tombstone\n%s", b)
	}
}

func TestFilesOnTheDeviceDoNotTravel(t *testing.T) {
	d := draftAt(store.NewID(), "With a picture", t0)
	d.Media, d.Alt, d.FromFiles = []string{"/home/maya/a.jpg"}, []string{"a sunset"}, []string{"/Photos/b.jpg"}
	f := FileOf(d, "")
	b, _ := f.Encode()
	if strings.Contains(string(b), "/home/maya") || strings.Contains(string(b), "Photos") || strings.Contains(string(b), "sunset") {
		t.Errorf("a path left this machine:\n%s", b)
	}
	if other := reread(t, f).Draft("other", nil); other.AttachmentsElsewhere != 2 || len(other.Media) != 0 || other.Attachments() != 2 {
		t.Errorf("elsewhere %+v", other)
	}
	// back on the machine that has them, they are there again
	if back := reread(t, f).Draft(acct, d); len(back.Media) != 1 || len(back.FromFiles) != 1 || back.AttachmentsElsewhere != 0 || back.Alt[0] != "a sunset" {
		t.Errorf("back %+v", back)
	}
	// but not when they were taken off elsewhere
	d.Media, d.FromFiles = nil, nil
	bare := FileOf(d, "")
	d.Media = []string{"/home/maya/a.jpg"}
	if back := bare.Draft(acct, d); back.Attachments() != 0 {
		t.Errorf("removed attachments came back: %+v", back)
	}
}

func TestSparseFile(t *testing.T) {
	f, err := Decode([]byte(`{"format":1,"id":"6f9619ff-8b86-d011-b42d-00c04fc964ff","updatedAt":"2026-11-15T10:00:00Z","draft":{"text":"Hand-written"}}`))
	if err != nil {
		t.Fatal(err)
	}
	d := f.Draft(acct, nil)
	if d.ID != "6F9619FF-8B86-D011-B42D-00C04FC964FF" || d.Text != "Hand-written" || d.Visibility != "public" || d.IdempotencyKey == "" {
		t.Errorf("draft %+v", d)
	}
}

func TestWhatIsNotADraftIsNotRead(t *testing.T) {
	id := store.NewID()
	for name, s := range map[string]string{
		"later format": `{"format":2,"id":"` + id + `","updatedAt":"2026-11-15T10:00:00Z","draft":{"text":"x"}}`,
		"no format":    `{"id":"` + id + `","updatedAt":"2026-11-15T10:00:00Z","draft":{"text":"x"}}`,
		"no time":      `{"format":1,"id":"` + id + `","draft":{"text":"x"}}`,
		"no id":        `{"format":1,"id":"../../etc/passwd","updatedAt":"2026-11-15T10:00:00Z","draft":{"text":"x"}}`,
		"not JSON":     "Dear diary",
		"a list":       "[]",
		"empty":        "",
		"other draft":  `{"format":1,"id":"` + id + `","updatedAt":"2026-11-15T10:00:00Z","draft":"x"}`,
		"other text":   `{"format":1,"id":"` + id + `","updatedAt":"2026-11-15T10:00:00Z","draft":{"text":{"blocks":[]}}}`,
	} {
		if f, err := Decode([]byte(s)); err == nil {
			t.Errorf("%s: read as %+v", name, f)
		}
	}
}

func TestUnknownFieldsSurviveAnEditHere(t *testing.T) {
	f, err := Decode([]byte(`{"format":1,"id":"` + store.NewID() + `","updatedAt":"2026-11-15T10:00:00.5Z","draft":{"text":"x","visibility":"circle",
		"placeName":"Lisbon","pollHideTotals":true,"desktop":{"extra":{"a":[1,2.50,12345678901234567890]}},"attachmentsLeftOnDevice":3}}`))
	if err != nil {
		t.Fatal(err)
	}
	// through the file the draft is kept in here
	b, _ := json.Marshal(f.Draft(acct, nil))
	var d store.Draft
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	d.Text = "changed"
	back := reread(t, FileOf(&d, "public"))
	for k, want := range map[string]string{"text": `"changed"`, "placeName": `"Lisbon"`, "pollHideTotals": "true", "attachmentsLeftOnDevice": "3",
		"visibility": `"circle"`} { // an audience nobody here knows is not widened
		if string(back.Fields[k]) != want {
			t.Errorf("%s: %s, want %s", k, back.Fields[k], want)
		}
	}
	if !strings.Contains(string(back.Fields["desktop"]), "12345678901234567890") {
		t.Errorf("desktop: %s", back.Fields["desktop"])
	}
}

func TestDefaultAudienceIsNamedForOthers(t *testing.T) {
	d := draftAt(store.NewID(), "x", t0)
	d.Visibility = ""
	if v := string(FileOf(d, "private").Fields["visibility"]); v != `"private"` {
		t.Errorf("visibility %s", v)
	}
}

func TestSameContent(t *testing.T) {
	id := store.NewID()
	a, b := draftAt(id, "x", t0), draftAt(id, "x", after(9))
	a.ScheduleAt, b.IdempotencyKey = t0, "other"
	fa, fb := FileOf(a, ""), FileOf(b, "")
	if sameContent(fa, fb) {
		t.Error("another time to be published is another draft")
	}
	fb.Fields["scheduledAt"] = json.RawMessage(`"2027-01-15T09:00:00+01:00"`)
	fb.Fields["placeName"] = json.RawMessage(`null`)
	delete(fb.Fields, "pollMultiple")
	if !sameContent(fa, fb) {
		t.Error("only the spelling differs")
	}
}
