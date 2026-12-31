// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alohasocial/cli/internal/api/mocktest"
	"github.com/alohasocial/cli/internal/drafts"
	"github.com/alohasocial/cli/internal/store"
)

const davDrafts = "Aloha Social/Drafts"

// connected is newEnv with an app password beside the token.
func connected(t *testing.T) *env {
	t.Helper()
	e := newEnv(t, mocktest.Options{})
	e.connectAs(e.name, "maya@example.org", "maya")
	return e
}

func (e *env) connectAs(name, login, uid string) {
	e.t.Helper()
	e.srv.Nextcloud.AddUser(login, uid, "app-"+uid)
	cfg, err := store.LoadConfig(e.dir)
	if err != nil {
		e.t.Fatal(err)
	}
	cfg.Accounts[name].NextcloudUser = login
	if err := cfg.Save(); err != nil {
		e.t.Fatal(err)
	}
	secs := store.NewSecrets(e.dir)
	secs.Warn = nil
	sec, err := secs.Get(name)
	if err != nil {
		e.t.Fatal(err)
	}
	sec.NextcloudPassword = "app-" + uid
	if err := secs.Put(name, sec); err != nil {
		e.t.Fatal(err)
	}
}

// there reads the drafts in the Nextcloud of uid, by id.
func (e *env) there(uid string) map[string]*drafts.File {
	e.t.Helper()
	out := map[string]*drafts.File{}
	for _, n := range e.srv.Nextcloud.Files(uid, davDrafts) {
		f, err := drafts.Decode(e.srv.Nextcloud.Get(uid, davDrafts+"/"+n))
		if err != nil {
			e.t.Fatalf("%s: %v", n, err)
		}
		out[f.ID] = f
	}
	return out
}

// elsewhere saves a draft the way another device does.
func (e *env) elsewhere(uid, fields string, at time.Time) string {
	e.t.Helper()
	id := store.NewID()
	e.elsewhereAs(uid, id, fields, at)
	return id
}

func (e *env) elsewhereAs(uid, id, fields string, at time.Time) {
	e.t.Helper()
	f := &drafts.File{ID: id, Stamp: at}
	if err := json.Unmarshal([]byte(fields), &f.Fields); err != nil {
		e.t.Fatal(err)
	}
	b, err := f.Encode()
	if err != nil {
		e.t.Fatal(err)
	}
	e.srv.Nextcloud.Put(uid, davDrafts+"/"+id+".json", b)
}

func TestDraftsTravelWhenConnected(t *testing.T) {
	e := connected(t)
	out, stderr, code := e.run("", "post", "--draft", "-v", "unlisted", "From the terminal")
	if code != 0 || !strings.Contains(out, " kept. Post it with") || !strings.Contains(stderr, davDrafts) {
		t.Fatalf("exit %d %q %q", code, out, stderr)
	}
	id := e.drafts()[0].ID
	if f := e.there("maya")[id]; f == nil || string(f.Fields["text"]) != `"From the terminal"` || string(f.Fields["visibility"]) != `"unlisted"` {
		t.Fatalf("there: %+v", e.there("maya"))
	}

	// the first sync says where drafts go, the later ones say nothing
	other := e.elsewhere("maya", `{"text":"From the phone","isConflictCopy":true}`, time.Now())
	out, stderr, _ = e.run("", "drafts", "--plain")
	if !strings.Contains(out, "From the phone") || !strings.Contains(out, "older version, changed on two devices") || stderr != "" {
		t.Errorf("list %q %q", out, stderr)
	}

	rwEditor(t, "Changed in the editor\n")
	key := e.drafts()[1].IdempotencyKey
	e.rwOK("", "drafts", "edit", strings.ToLower(id[:8]))
	if f := e.there("maya")[id]; string(f.Fields["text"]) != `"Changed in the editor"` || string(f.Fields["idempotencyKey"]) == `"`+key+`"` {
		t.Errorf("after edit %s", f.Fields)
	}

	e.rwOK("", "drafts", "delete", "-y", other)
	if f := e.there("maya")[other]; !f.Deleted {
		t.Errorf("after delete %+v", f)
	}

	// posted with the draft's own key, and gone everywhere
	want := string(e.there("maya")[id].Fields["idempotencyKey"])
	e.rwOK("", "drafts", "post", id)
	if got := e.srv.Last("POST", "/api/v1/statuses").Header.Get("Idempotency-Key"); `"`+got+`"` != want {
		t.Errorf("key %q, want %s", got, want)
	}
	if f := e.there("maya")[id]; !f.Deleted || len(e.drafts()) != 0 {
		t.Errorf("after post %+v, here %v", f, e.drafts())
	}
}

func TestADraftFromElsewhereIsFoundAndPosted(t *testing.T) {
	e := connected(t)
	id := e.elsewhere("maya", `{"text":"Written on the phone","visibility":"private","inReplyToID":"104","quotedID":"105","uploadedMediaIDs":["m1"],
		"pollOptions":["A","B"],"pollMultiple":true,"pollHideTotals":true,"idempotencyKey":"phone-key","quotePolicy":"followers",
		"replyPolicy":"followers","postAs":"team","placeID":"7","marksAsAIGenerated":true,"language":"de","sensitive":true}`, time.Now())
	e.rwOK("", "drafts", "post", "--keep", strings.ToLower(id[:8]))
	p := e.rwLastPost()
	for k, want := range map[string]string{
		"status": `"Written on the phone\n\n#AIgenerated"`, "visibility": `"private"`, "in_reply_to_id": `"104"`, "quoted_status_id": `"105"`,
		"media_ids": `["m1"]`, "poll": `{"expires_in":86400,"hide_totals":true,"multiple":true,"options":["A","B"]}`,
		"quote_approval_policy": `"followers"`, "reply_policy": `"followers"`, "post_as": `"team"`, "place_id": `"7"`, "language": `"de"`, "sensitive": "true",
	} {
		same(t, k, p[k], want)
	}
	if k := e.srv.Last("POST", "/api/v1/statuses").Header.Get("Idempotency-Key"); k != "phone-key" {
		t.Errorf("key %q", k)
	}
	// kept, it is to be another post the next time
	if f := e.there("maya")[id]; f.Deleted || string(f.Fields["idempotencyKey"]) == `"phone-key"` || string(f.Fields["placeID"]) != `"7"` {
		t.Errorf("kept %s", f.Fields)
	}
}

func TestADraftThatCannotBePostedWholeIsRefused(t *testing.T) {
	e := connected(t)
	for fields, why := range map[string]string{
		`{"text":"1","threadSegments":["2","3"]}`:     "a thread of 3 posts",
		`{"text":"2","threadPosition":1}`:             "the rest of a thread",
		`{"text":"x","attachmentsLeftOnDevice":2}`:    "2 attachments that are only on the device",
		`{"text":"x","cardBackgroundID":"sunset"}`:    "picture card",
		`{"text":"x","visibility":"circle"}`:          "an audience this version does not know",
		`{"text":"x","quotePolicy":{"allow":["me"]}}`: "cannot read",
	} {
		id := e.elsewhere("maya", fields, time.Now())
		before := string(e.srv.Nextcloud.Get("maya", davDrafts+"/"+id+".json"))
		if msg := e.rwFail(ExitRefused, "drafts", "post", id); !strings.Contains(msg, why) {
			t.Errorf("%s: %s", fields, msg)
		}
		if after := string(e.srv.Nextcloud.Get("maya", davDrafts+"/"+id+".json")); after != before {
			t.Errorf("the draft was changed: %s", after)
		}
	}
	if e.srv.CallsTo("POST", "/api/v1/statuses") != 0 {
		t.Error("something was posted")
	}
	rwEditor(t, "One\n")
	id := e.elsewhere("maya", `{"text":"1","threadSegments":["2","3"],"new":{"a":1}}`, time.Now())
	e.rwOK("", "drafts", "edit", id)
	if f := e.there("maya")[id]; string(f.Fields["text"]) != `"One"` || string(f.Fields["threadSegments"]) == "[]" || f.Fields["new"] == nil {
		t.Errorf("edited thread %s", f.Fields)
	}
}

func TestSyncTroubleIsOnlyAWarning(t *testing.T) {
	e := connected(t)
	e.rwOK("", "post", "--draft", "First")
	for _, c := range []struct {
		method string
		status int
		want   string
	}{
		{"PROPFIND", 503, "HTTP 503"},
		{"PROPFIND", 401, "aloha drafts connect"},
		{"PUT", 507, "no space left"},
	} {
		e.srv.Nextcloud.Fail(c.method, c.status)
		out, stderr, code := e.run("", "post", "--draft", "Another")
		if code != 0 || !strings.HasPrefix(out, "Draft ") || !strings.Contains(stderr, c.want) || !strings.Contains(stderr, "safe on this machine") {
			t.Errorf("%+v: exit %d %q %q", c, code, out, stderr)
		}
		if _, stderr, code := e.run("", "drafts", "sync"); code == 0 || !strings.Contains(stderr, c.want) {
			t.Errorf("%+v by hand: exit %d %q", c, code, stderr)
		}
		e.srv.Nextcloud.Fail(c.method, 0)
	}
	if n := len(e.drafts()); n != 4 {
		t.Fatalf("%d drafts here", n)
	}
	if out := e.rwOK("", "drafts", "sync"); !strings.Contains(out, "3 sent") || len(e.there("maya")) != 4 {
		t.Errorf("caught up: %q", out)
	}
}

func TestADeadNetworkDoesNotHoldADraftUp(t *testing.T) {
	e := connected(t)
	old := draftSyncIdle
	draftSyncIdle = 50 * time.Millisecond
	t.Cleanup(func() { draftSyncIdle = old })
	wait := make(chan struct{})
	e.srv.Nextcloud.Before(func(string, string) { <-wait })
	defer close(wait)
	start := time.Now()
	_, stderr, code := e.run("", "post", "--draft", "Offline")
	if code != 0 || !strings.Contains(stderr, "not synced") || time.Since(start) > 3*time.Second {
		t.Errorf("exit %d after %v: %s", code, time.Since(start), stderr)
	}
	if ds := e.drafts(); len(ds) != 1 || ds[0].Text != "Offline" {
		t.Errorf("drafts %+v", ds)
	}
}

func TestAnotherProcessIsSyncing(t *testing.T) {
	e := connected(t)
	old := draftSyncTime
	draftSyncTime = 200 * time.Millisecond
	t.Cleanup(func() { draftSyncTime = old })
	lock, err := store.AcquireLock(context.Background(), filepath.Join(e.dir, "state"), "draftsync-"+e.name)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	if _, stderr, code := e.run("", "post", "--draft", "Meanwhile"); code != 0 || !strings.Contains(stderr, "another aloha process") {
		t.Errorf("exit %d: %s", code, stderr)
	}
}

func TestDraftsConnect(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	e.rwOK("", "post", "--draft", "Before connecting")
	if e.srv.CallsTo("POST", "/index.php/login/v2") != 0 {
		t.Fatal("asked for access by itself")
	}
	if _, stderr, _ := e.run("", "drafts"); strings.Count(stderr, "aloha drafts connect") != 1 {
		t.Errorf("hint: %q", stderr)
	}
	if _, stderr, _ := e.run("", "drafts", "-q"); stderr != "" {
		t.Errorf("hint with --quiet: %q", stderr)
	}
	if msg := e.rwFail(ExitAuth, "drafts", "sync"); !strings.Contains(msg, "aloha drafts connect") {
		t.Errorf("sync: %s", msg)
	}

	e.srv.Nextcloud.AddUser("maya@example.org", "maya", "app-pw")
	e.srv.Nextcloud.Grant("maya@example.org")
	out := e.rwOK("", "drafts", "connect")
	mustContainInOrder(t, out, "Nextcloud access added for "+e.name+" (as maya@example.org)", "in sync (1 sent)")
	if len(e.there("maya")) != 1 {
		t.Errorf("there %v", e.there("maya"))
	}
	if b, err := os.ReadFile(filepath.Join(e.dir, "config.toml")); err != nil || strings.Contains(string(b), "app-pw") {
		t.Errorf("the app password is in the config: %v", err)
	}
	// connected already: nothing to approve
	n := e.srv.CallsTo("POST", "/index.php/login/v2")
	if out := e.rwOK("", "drafts", "connect"); !strings.Contains(out, "nothing had changed") || e.srv.CallsTo("POST", "/index.php/login/v2") != n {
		t.Errorf("again: %q", out)
	}
	if _, stderr, _ := e.run("", "drafts"); stderr != "" {
		t.Errorf("still a hint: %q", stderr)
	}
}

func TestDraftSyncOff(t *testing.T) {
	e := connected(t)
	e.rwOK("", "drafts", "sync", "--off")
	e.rwOK("", "post", "--draft", "Only here")
	if _, stderr, _ := e.run("", "drafts"); stderr != "" || len(e.srv.Nextcloud.Files("maya", davDrafts)) != 0 {
		t.Errorf("synced although off: %q", stderr)
	}
	// by hand it still works, and says that it is by hand
	var js map[string]any
	if err := json.Unmarshal([]byte(e.rwOK("", "drafts", "sync", "--json")), &js); err != nil || js["sent"] != 1.0 || js["automatic"] != false {
		t.Errorf("json %v %v", js, err)
	}
	e.rwOK("", "drafts", "sync", "--on")
	e.rwOK("", "post", "--draft", "Everywhere")
	if len(e.there("maya")) != 2 {
		t.Errorf("there %v", e.there("maya"))
	}
	e.rwFail(ExitUsage, "drafts", "sync", "--on", "--off")
}

func TestDraftsOnAnotherServer(t *testing.T) {
	e := newEnv(t, mocktest.Options{Mastodon: true})
	e.rwOK("", "post", "--draft", "Hello")
	if _, stderr, _ := e.run("", "drafts"); stderr != "" {
		t.Errorf("a hint that leads nowhere: %q", stderr)
	}
	e.rwFail(ExitUnsupported, "drafts", "connect")
	e.rwFail(ExitUnsupported, "drafts", "sync")
}

func TestDraftsOfTwoAccounts(t *testing.T) {
	e := connected(t)
	cfg, _ := store.LoadConfig(e.dir)
	ben := *cfg.Accounts[e.name]
	ben.Name, ben.Username, ben.Acct = "ben@example.net", "ben", "ben"
	cfg.Accounts[ben.Name] = &ben
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	access, _ := e.srv.IssueToken()
	secs := store.NewSecrets(e.dir)
	if err := secs.Put(ben.Name, &store.Secret{AccessToken: access}); err != nil {
		t.Fatal(err)
	}
	e.connectAs(ben.Name, "ben", "ben")

	e.rwOK("", "post", "--draft", "Maya's")
	e.rwOK("", "post", "--draft", "-a", "ben", "Ben's")
	e.elsewhere("maya", `{"text":"Maya's phone"}`, time.Now())
	bens := e.elsewhere("ben", `{"text":"Ben's phone"}`, time.Now())
	if out := e.rwOK("", "drafts", "--plain"); strings.Contains(out, "Ben") || !strings.Contains(out, "Maya's phone") {
		t.Errorf("maya's list %q", out)
	}
	if out := e.rwOK("", "drafts", "list", "--all", "--plain"); !strings.Contains(out, "Ben's phone") || !strings.Contains(out, "Maya's phone") {
		t.Errorf("all %q", out)
	}
	if m, b := len(e.there("maya")), len(e.there("ben")); m != 2 || b != 2 {
		t.Errorf("maya has %d, ben %d", m, b)
	}
	// deleting a draft of the other account reaches its own folder
	e.rwOK("", "drafts", "delete", "-y", bens)
	if !e.there("ben")[bens].Deleted {
		t.Error("ben's draft is still there")
	}

	// signing out takes the app password back and leaves the drafts alone
	before := len(e.drafts())
	e.rwOK("", "logout", "ben")
	if e.srv.Nextcloud.Has("ben") {
		t.Error("the app password still works")
	}
	if _, err := secs.Get(ben.Name); err == nil {
		t.Error("the secret is still stored")
	}
	if len(e.drafts()) != before || len(e.there("ben")) != 2 {
		t.Errorf("drafts here %d (was %d), there %d", len(e.drafts()), before, len(e.there("ben")))
	}
	e.rwOK("", "drafts", "sync")
}

func TestSigningInAgainDoesNotBringDeletedDraftsBack(t *testing.T) {
	e := connected(t)
	e.rwOK("", "post", "--draft", "Doomed")
	d := e.drafts()[0]
	cfg, _ := store.LoadConfig(e.dir)
	acct := cfg.Accounts[e.name]
	e.rwOK("", "logout")
	// deleted on the phone while this machine was signed out
	b, _ := drafts.Tombstone(d.ID, time.Now()).Encode()
	e.srv.Nextcloud.Put("maya", davDrafts+"/"+d.ID+".json", b)
	cfg, _ = store.LoadConfig(e.dir)
	cfg.Accounts[e.name], cfg.Default = acct, e.name
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	access, _ := e.srv.IssueToken()
	if err := store.NewSecrets(e.dir).Put(e.name, &store.Secret{AccessToken: access}); err != nil {
		t.Fatal(err)
	}
	e.connectAs(e.name, "maya@example.org", "maya")
	e.rwOK("", "drafts", "sync")
	if ds := e.drafts(); len(ds) != 0 {
		t.Errorf("back again: %+v", ds)
	}
}

func TestAnotherNextcloudUserIsAnotherFolder(t *testing.T) {
	e := connected(t)
	e.rwOK("", "post", "--draft", "Hello")
	e.connectAs(e.name, "other", "other")
	e.rwOK("", "drafts", "sync")
	if ds := e.drafts(); len(ds) != 1 || len(e.there("other")) != 1 {
		t.Errorf("here %v, there %v", ds, e.there("other"))
	}
	if e.there("maya")[e.drafts()[0].ID].Deleted {
		t.Error("deleted in the first folder")
	}
}

func TestADraftEditedElsewhereWhileTheEditorIsOpen(t *testing.T) {
	e := connected(t)
	e.rwOK("", "post", "--draft", "Start")
	d := e.drafts()[0]
	dir := t.TempDir()
	// the editor of the test changes the stored draft before it saves
	changed := *d
	changed.Text = "From another window"
	changed.UpdatedAt = d.UpdatedAt.Add(time.Second)
	b, _ := json.Marshal(changed)
	if err := os.WriteFile(filepath.Join(dir, "d.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	rwEditor(t, "From the editor\n")
	script := strings.TrimPrefix(os.Getenv("VISUAL"), "sh ")
	sh, _ := os.ReadFile(script)
	sh = append(sh, "cp '"+filepath.Join(dir, "d.json")+"' '"+filepath.Join(e.dir, "state", "drafts", d.ID+".json")+"'\n"...)
	if err := os.WriteFile(script, sh, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, stderr, code := e.run("", "drafts", "edit", d.ID); code != 0 || !strings.Contains(stderr, "kept beside it") {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	texts := map[string]bool{}
	for _, x := range e.drafts() {
		texts[x.Text] = x.ConflictCopy
	}
	if len(texts) != 2 || !texts["From the editor"] || texts["From another window"] {
		t.Errorf("drafts %v", texts)
	}
}

func TestHostileDraftsAreCleaned(t *testing.T) {
	e := connected(t)
	e.elsewhere("maya", `{"text":"evil \u001b]0;title\u0007 text","spoilerText":"cw\u001b[2J"}`, time.Now())
	if out := e.rwOK("", "drafts"); strings.ContainsAny(out, "\x1b\x07") || !strings.Contains(out, "evil") {
		t.Errorf("list %q", out)
	}
	_, stderr, _ := e.run("", "drafts", "sync", "--debug")
	if strings.Contains(stderr, "evil") || !strings.Contains(stderr, "PROPFIND") {
		t.Errorf("debug %q", stderr)
	}
}

func TestOldDraftIdsStillWork(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	dir := filepath.Join(e.dir, "state", "drafts")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old := `{"id":"mj4x1abc","account":"` + e.name + `","text":"From an older version","updated_at":"2026-12-20T10:00:00Z"}`
	if err := os.WriteFile(filepath.Join(dir, "mj4x1abc.json"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := e.rwOK("", "drafts", "--plain"); !strings.Contains(out, "From an older version") {
		t.Errorf("list %q", out)
	}
	e.rwOK("", "drafts", "post", "mj4x1")
	if e.rwLastPost()["status"] != "From an older version" || len(e.drafts()) != 0 {
		t.Errorf("posted %v, left %v", e.rwLastPost(), e.drafts())
	}
}
