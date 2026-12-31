// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package drafts

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/api/mocktest"
	"github.com/alohasocial/cli/internal/store"
)

// device is one machine with its own state and its own ledger.
type device struct {
	t     *testing.T
	state string
	acct  string
	dav   *api.DAV
	now   time.Time
}

func newDevice(t *testing.T, srv *mocktest.Server, login, uid string) *device {
	c, err := api.New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	c.Nextcloud = &api.BasicAuth{User: login, Password: "pw-" + login}
	return &device{t: t, state: t.TempDir(), acct: login + "@x", dav: &api.DAV{Client: c, User: uid}}
}

func (d *device) trySync() (*Outcome, error) {
	l := LoadLedger(d.state, d.acct)
	s := &Syncer{StateDir: d.state, Account: d.acct, Folder: &WebDAV{DAV: d.dav}, Audience: func() string { return "public" }}
	if !d.now.IsZero() {
		s.Now = func() time.Time { return d.now }
	}
	out, err := s.Sync(context.Background(), l)
	if err == nil {
		if serr := l.Save(d.state, d.acct); serr != nil {
			d.t.Fatal(serr)
		}
	}
	return out, err
}

func (d *device) sync() *Outcome {
	d.t.Helper()
	out, err := d.trySync()
	if err != nil || out.Failed > 0 {
		d.t.Fatalf("sync: %+v %v", out, err)
	}
	return out
}

func (d *device) write(text string) *store.Draft {
	d.t.Helper()
	dr := &store.Draft{Account: d.acct, Text: text, Visibility: "public"}
	if err := store.SaveDraft(d.state, dr); err != nil {
		d.t.Fatal(err)
	}
	return dr
}

func (d *device) edit(id, text string) {
	d.t.Helper()
	dr, err := store.LoadDraft(d.state, id)
	if err != nil {
		d.t.Fatal(err)
	}
	time.Sleep(3 * time.Millisecond)
	dr.Text = text
	if err := store.SaveDraft(d.state, dr); err != nil {
		d.t.Fatal(err)
	}
}

func (d *device) texts() string {
	d.t.Helper()
	ds, err := store.Drafts(d.state, d.acct)
	if err != nil {
		d.t.Fatal(err)
	}
	var out []string
	for _, x := range ds {
		out = append(out, x.Text)
	}
	slices.Sort(out)
	return strings.Join(out, "|")
}

func (d *device) want(texts string) {
	d.t.Helper()
	if got := d.texts(); got != texts {
		d.t.Fatalf("drafts %q, want %q", got, texts)
	}
}

func server(t *testing.T) *mocktest.Server {
	srv := mocktest.New(t, mocktest.Options{})
	srv.Nextcloud.AddUser("maya", "maya", "pw-maya")
	return srv
}

const dir = "Aloha Social/Drafts"

func TestTwoDevices(t *testing.T) {
	srv := server(t)
	laptop, phone := newDevice(t, srv, "maya", "maya"), newDevice(t, srv, "maya", "maya")
	id := laptop.write("Started on the laptop").ID
	if out := laptop.sync(); out.Sent != 1 {
		t.Errorf("first sync %+v", out)
	}
	if fs := srv.Nextcloud.Files("maya", dir); len(fs) != 1 || fs[0] != id+".json" {
		t.Fatalf("files %v", fs)
	}
	if out := phone.sync(); out.Received != 1 {
		t.Errorf("arrival %+v", out)
	}
	phone.want("Started on the laptop")
	phone.edit(id, "Finished on the phone")
	phone.sync()
	laptop.sync()
	laptop.want("Finished on the phone")

	if err := store.DeleteDraft(laptop.state, id); err != nil {
		t.Fatal(err)
	}
	laptop.sync()
	if f, err := Decode(srv.Nextcloud.Get("maya", dir+"/"+id+".json")); err != nil || !f.Deleted {
		t.Fatalf("no tombstone: %+v %v", f, err)
	}
	if out := phone.sync(); out.Deleted != 1 {
		t.Errorf("deletion %+v", out)
	}
	phone.want("")
	// settled: another round does nothing, and fetches nothing
	gets := srv.CallsTo("GET", "/remote.php/dav/files/maya/"+dir+"/"+id+".json")
	for _, d := range []*device{laptop, phone} {
		d.sync()
		if out := d.sync(); out.Sent+out.Received+out.Deleted != 0 {
			t.Errorf("not settled: %+v", out)
		}
	}
	if n := srv.CallsTo("GET", "/remote.php/dav/files/maya/"+dir+"/"+id+".json"); n > gets {
		t.Errorf("an unchanged file was fetched again")
	}
}

func TestBothDevicesKeepBothVersions(t *testing.T) {
	srv := server(t)
	laptop, phone := newDevice(t, srv, "maya", "maya"), newDevice(t, srv, "maya", "maya")
	id := laptop.write("Draft").ID
	laptop.sync()
	phone.sync()
	laptop.edit(id, "Laptop's ending")
	phone.edit(id, "Phone's ending")
	laptop.sync()
	out := phone.sync()
	if len(out.Copies) != 1 {
		t.Fatalf("copies %+v", out)
	}
	laptop.sync()
	laptop.want("Laptop's ending|Phone's ending")
	phone.want("Laptop's ending|Phone's ending")
	// the newer version kept the draft, the older is the copy
	if d, _ := store.LoadDraft(laptop.state, id); d.Text != "Phone's ending" || d.ConflictCopy {
		t.Errorf("kept %+v", d)
	}
	if d, _ := store.LoadDraft(laptop.state, out.Copies[0]); d.Text != "Laptop's ending" || !d.ConflictCopy {
		t.Errorf("copy %+v", d)
	}
}

func TestADraftEditedHereSurvivesItsDeletionThere(t *testing.T) {
	srv := server(t)
	laptop, phone := newDevice(t, srv, "maya", "maya"), newDevice(t, srv, "maya", "maya")
	id := laptop.write("Draft").ID
	laptop.sync()
	phone.sync()
	phone.edit(id, "More words")
	_ = store.DeleteDraft(laptop.state, id)
	laptop.sync()
	laptop.want("")
	phone.sync()
	laptop.sync()
	laptop.want("More words")
	phone.want("More words")
}

func TestAnotherDeviceIsFasterThanTheUpload(t *testing.T) {
	srv := server(t)
	laptop, phone := newDevice(t, srv, "maya", "maya"), newDevice(t, srv, "maya", "maya")
	id := laptop.write("Draft").ID
	laptop.sync()
	phone.sync()
	laptop.edit(id, "Laptop")
	phone.edit(id, "Phone")
	raced := false
	srv.Nextcloud.Before(func(method, _ string) {
		if method == "PUT" && !raced {
			raced = true
			srv.Nextcloud.Before(nil)
			phone.sync()
		}
	})
	out, err := laptop.trySync()
	if err != nil || out.Failed != 1 || !errors.Is(out.Err, ErrChangedThere) {
		t.Fatalf("outcome %+v %v", out, err)
	}
	laptop.want("Laptop")
	laptop.sync()
	laptop.want("Laptop|Phone")
	phone.sync()
	phone.want("Laptop|Phone")
}

func TestADraftSavedDuringTheSyncIsNotWrittenOver(t *testing.T) {
	srv := server(t)
	laptop, phone := newDevice(t, srv, "maya", "maya"), newDevice(t, srv, "maya", "maya")
	id := laptop.write("Draft").ID
	laptop.sync()
	phone.sync()
	phone.edit(id, "From the phone")
	phone.sync()
	srv.Nextcloud.Before(func(method, _ string) {
		if method == "GET" {
			srv.Nextcloud.Before(nil)
			laptop.edit(id, "Typed just now")
		}
	})
	out, err := laptop.trySync()
	if err != nil || out.Failed != 1 || !errors.Is(out.Err, store.ErrDraftChanged) {
		t.Fatalf("outcome %+v %v", out, err)
	}
	laptop.want("Typed just now")
	laptop.sync()
	laptop.want("From the phone|Typed just now")
}

func TestAFolderThatCannotBeReadDeletesNothing(t *testing.T) {
	srv := server(t)
	laptop := newDevice(t, srv, "maya", "maya")
	laptop.write("Keep me")
	laptop.sync()
	before := *LoadLedger(laptop.state, laptop.acct)
	for _, status := range []int{401, 403, 500, 503, 200} {
		srv.Nextcloud.Fail("PROPFIND", status)
		if _, err := laptop.trySync(); err == nil {
			t.Errorf("%d: no error", status)
		}
		laptop.want("Keep me")
	}
	if n := len(LoadLedger(laptop.state, laptop.acct).Drafts); n != len(before.Drafts) {
		t.Errorf("ledger %d", n)
	}
	// nor does a file that cannot be fetched
	srv.Nextcloud.Fail("PROPFIND", 0)
	phone := newDevice(t, srv, "maya", "maya")
	srv.Nextcloud.Fail("GET", 503)
	if _, err := phone.trySync(); !api.IsStatus(err, 503) {
		t.Errorf("GET: %v", err)
	}
}

func TestMissingFoldersAreMade(t *testing.T) {
	srv := server(t)
	laptop := newDevice(t, srv, "maya", "maya")
	laptop.write("First")
	laptop.sync()
	srv.Nextcloud.Remove("maya", "Aloha Social/Drafts") // the parent stays
	if out := laptop.sync(); out.Sent != 1 {
		t.Errorf("a file taken away by hand is put back: %+v", out)
	}
	laptop.want("First")
}

func TestNoSpaceLeft(t *testing.T) {
	srv := server(t)
	laptop := newDevice(t, srv, "maya", "maya")
	laptop.write("One")
	laptop.write("Two")
	srv.Nextcloud.Full(true)
	out, err := laptop.trySync()
	if err != nil || out.Failed != 2 || !api.IsStatus(out.Err, http.StatusInsufficientStorage) {
		t.Fatalf("outcome %+v %v", out, err)
	}
	laptop.want("One|Two")
	srv.Nextcloud.Full(false)
	if out := laptop.sync(); out.Sent != 2 {
		t.Errorf("tried again: %+v", out)
	}
}

func TestAConflictCopyThatCannotBeStoredKeepsTheOriginal(t *testing.T) {
	srv := server(t)
	laptop, phone := newDevice(t, srv, "maya", "maya"), newDevice(t, srv, "maya", "maya")
	id := laptop.write("Draft").ID
	laptop.sync()
	phone.sync()
	laptop.edit(id, "Laptop")
	phone.edit(id, "Phone")
	phone.sync()
	laptop.edit(id, "Laptop, newer")
	srv.Nextcloud.Full(true)
	if out, _ := laptop.trySync(); out.Failed != 1 {
		t.Fatalf("outcome %+v", out)
	}
	if f, _ := Decode(srv.Nextcloud.Get("maya", dir+"/"+id+".json")); text(f) != "Phone" {
		t.Error("the phone's words were written over before their copy was safe")
	}
}

func TestOtherFilesAreLeftAlone(t *testing.T) {
	srv := server(t)
	later, broken := store.NewID(), store.NewID()
	files := map[string]string{
		"notes.txt":         "my notes",
		"readme.json":       "{}",
		later + ".json":     `{"format":2,"id":"` + later + `","updatedAt":"2026-11-15T10:00:00Z","draft":{"blocks":[]}}`,
		broken + ".json":    `{"format":1,`,
		"sub/whatever.json": "x",
	}
	for n, s := range files {
		srv.Nextcloud.Put("maya", dir+"/"+n, []byte(s))
	}
	laptop := newDevice(t, srv, "maya", "maya")
	laptop.write("Mine")
	for range 2 {
		if out := laptop.sync(); out.Skipped != 2 {
			t.Errorf("outcome %+v", out)
		}
	}
	laptop.want("Mine")
	for n, s := range files {
		if got := string(srv.Nextcloud.Get("maya", dir+"/"+n)); got != s {
			t.Errorf("%s is now %q", n, got)
		}
	}
	// also when this device has a draft with that id
	d := &store.Draft{ID: later, Account: laptop.acct, Text: "older words"}
	if err := store.SaveDraft(laptop.state, d); err != nil {
		t.Fatal(err)
	}
	laptop.sync()
	if got := string(srv.Nextcloud.Get("maya", dir+"/"+later+".json")); got != files[later+".json"] {
		t.Errorf("a file of a later format was written over: %s", got)
	}
}

func TestExpiredTombstonesGo(t *testing.T) {
	srv := server(t)
	laptop, phone := newDevice(t, srv, "maya", "maya"), newDevice(t, srv, "maya", "maya")
	id := laptop.write("Draft").ID
	laptop.sync()
	phone.sync()
	_ = store.DeleteDraft(laptop.state, id)
	laptop.sync()
	laptop.now = time.Now().Add(59 * 24 * time.Hour)
	laptop.sync()
	if len(srv.Nextcloud.Files("maya", dir)) != 1 {
		t.Fatal("the tombstone went too early")
	}
	laptop.now = time.Now().Add(61 * 24 * time.Hour)
	laptop.sync()
	if fs := srv.Nextcloud.Files("maya", dir); len(fs) != 0 {
		t.Errorf("files %v", fs)
	}
	if l := LoadLedger(laptop.state, laptop.acct); len(l.Drafts) != 0 {
		t.Errorf("ledger %+v", l.Drafts)
	}
	// A device that was away for longer brings its draft back.
	phone.now = laptop.now
	phone.sync()
	laptop.sync()
	laptop.want("Draft")
}

func TestTwoAccountsOnOneMachine(t *testing.T) {
	srv := server(t)
	srv.Nextcloud.AddUser("ben@example.com", "ben", "pw-ben@example.com")
	maya := newDevice(t, srv, "maya", "maya")
	ben := newDevice(t, srv, "ben@example.com", "ben")
	ben.state = maya.state
	maya.write("Maya's")
	ben.write("Ben's")
	maya.sync()
	ben.sync()
	maya.sync()
	maya.want("Maya's")
	ben.want("Ben's")
	for uid, want := range map[string]string{"maya": "Maya's", "ben": "Ben's"} {
		fs := srv.Nextcloud.Files(uid, dir)
		if len(fs) != 1 || !strings.Contains(string(srv.Nextcloud.Get(uid, dir+"/"+fs[0])), want) {
			t.Errorf("%s has %v", uid, fs)
		}
	}
}

func TestLostStateIsNotADeletion(t *testing.T) {
	srv := server(t)
	laptop := newDevice(t, srv, "maya", "maya")
	id := laptop.write("Draft").ID
	laptop.write("Another")
	laptop.sync()
	// one file is damaged
	path := filepath.Join(laptop.state, "drafts", id+".json")
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	laptop.sync()
	if f, _ := Decode(srv.Nextcloud.Get("maya", dir+"/"+id+".json")); f == nil || f.Deleted {
		t.Fatal("a draft that could not be read here was deleted there")
	}
	// the whole folder is gone
	if err := os.RemoveAll(filepath.Join(laptop.state, "drafts")); err != nil {
		t.Fatal(err)
	}
	laptop.sync()
	laptop.want("Another|Draft")
	// the ledger is damaged
	if err := os.WriteFile(store.DraftLedgerPath(laptop.state, laptop.acct), []byte("nonsense"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := laptop.sync(); len(out.Copies) != 0 || out.Deleted != 0 {
		t.Errorf("outcome %+v", out)
	}
	laptop.want("Another|Draft")
}

func TestStateIsPrivateAndTellsNothing(t *testing.T) {
	srv := server(t)
	laptop, phone := newDevice(t, srv, "maya", "maya"), newDevice(t, srv, "maya", "maya")
	var log strings.Builder
	phone.dav.Client.Debug = &log
	laptop.write("Top secret words")
	laptop.sync()
	phone.sync()
	n := 0
	_ = filepath.WalkDir(phone.state, func(p string, e os.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		n++
		if st, _ := e.Info(); st.Mode().Perm() != 0o600 && os.PathSeparator == '/' {
			t.Errorf("%s has mode %v", p, st.Mode())
		}
		if b, _ := os.ReadFile(p); strings.Contains(p, "draftsync") && strings.Contains(string(b), "secret") {
			t.Errorf("the ledger tells: %s", b)
		}
		return nil
	})
	if n < 2 || strings.Contains(log.String(), "secret") || !strings.Contains(log.String(), "PROPFIND") {
		t.Errorf("%d files, log %q", n, log.String())
	}
}

func TestALowerCaseFileNameIsKept(t *testing.T) {
	srv := server(t)
	id := store.NewID()
	d := draftAt(id, "Lower case", t0)
	b, _ := FileOf(d, "").Encode()
	name := strings.ToLower(id) + ".json"
	srv.Nextcloud.Put("maya", dir+"/"+name, b)
	laptop := newDevice(t, srv, "maya", "maya")
	laptop.sync()
	laptop.edit(id, "Edited")
	laptop.sync()
	if fs := srv.Nextcloud.Files("maya", dir); len(fs) != 1 || fs[0] != name || !strings.Contains(string(srv.Nextcloud.Get("maya", dir+"/"+name)), "Edited") {
		t.Errorf("files %v", fs)
	}
}
