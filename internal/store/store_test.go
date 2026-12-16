// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alohasocial/cli/internal/api"
)

func TestConfigRoundTrip(t *testing.T) {
	dir := t.TempDir()
	c, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Accounts) != 0 || c.UI.Images != "auto" || c.UI.CacheMB != 200 {
		t.Fatalf("defaults: %+v", c)
	}
	if _, err := c.Current(""); err != ErrNotSignedIn {
		t.Fatalf("empty config: %v", err)
	}
	c.Accounts["maya@cloud.example"] = &Account{Name: "maya@cloud.example", Username: "maya", Info: api.ServerInfo{APIBase: "https://cloud.example/", IsAloha: true}}
	c.Accounts["maya@social.example"] = &Account{Name: "maya@social.example", Username: "maya"}
	c.Accounts["bob@cloud.example"] = &Account{Name: "bob@cloud.example", Username: "bob"}
	c.Default = "bob@cloud.example"
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(c.Path())
		if st.Mode().Perm() != 0o600 {
			t.Errorf("config mode %v", st.Mode().Perm())
		}
	}
	c2, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(c2.Accounts) != 3 || !c2.Accounts["maya@cloud.example"].Info.IsAloha {
		t.Fatalf("reloaded: %+v", c2.Accounts)
	}
	if a, _ := c2.Current(""); a.Name != "bob@cloud.example" {
		t.Errorf("default = %v", a.Name)
	}
	if a, err := c2.Find("bob"); err != nil || a.Name != "bob@cloud.example" {
		t.Errorf("Find(bob) = %v, %v", a, err)
	}
	if _, err := c2.Find("maya"); err == nil {
		t.Error("ambiguous username should fail")
	}
	if a, err := c2.Find("maya@social"); err != nil || a.Name != "maya@social.example" {
		t.Errorf("prefix: %v %v", a, err)
	}
	if _, err := c2.Find("nobody"); err == nil {
		t.Error("unknown account should fail")
	}
}

func TestSecretsFileFallback(t *testing.T) {
	t.Setenv("ALOHA_KEYRING", "file")
	dir := t.TempDir()
	s := NewSecrets(dir)
	s.Warn = nil
	if s.Backend() != filepath.Join(dir, "secrets.toml") {
		t.Fatalf("backend %s", s.Backend())
	}
	sec := &Secret{AccessToken: "a1", RefreshToken: "r1", ExpiresAt: time.Now().Add(time.Hour).UTC().Truncate(time.Second)}
	if err := s.Put("maya@x", sec); err != nil {
		t.Fatal(err)
	}
	if err := s.Put("bob@x", &Secret{AccessToken: "b"}); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(s.Backend())
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("secrets file mode: %v %v", st, err)
		}
	}
	got, err := s.Get("maya@x")
	if err != nil || got.AccessToken != "a1" || got.RefreshToken != "r1" || got.Expired() {
		t.Fatalf("Get: %+v %v", got, err)
	}
	if err := s.Delete("maya@x"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get("maya@x"); err == nil {
		t.Error("deleted secret still there")
	}
	if err := s.Delete("bob@x"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.Backend()); !os.IsNotExist(err) {
		t.Error("empty secrets file should be removed")
	}
	if !(&Secret{ExpiresAt: time.Now().Add(30 * time.Second)}).Expired() {
		t.Error("token expiring within a minute counts as expired")
	}
	if (&Secret{}).Expired() {
		t.Error("no expiry is never expired")
	}
}

func TestLockIsExclusive(t *testing.T) {
	dir := t.TempDir()
	var inside, maxInside int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l, err := AcquireLock(context.Background(), dir, "maya@cloud.example")
			if err != nil {
				t.Error(err)
				return
			}
			n := atomic.AddInt32(&inside, 1)
			for {
				m := atomic.LoadInt32(&maxInside)
				if n <= m || atomic.CompareAndSwapInt32(&maxInside, m, n) {
					break
				}
			}
			time.Sleep(5 * time.Millisecond)
			atomic.AddInt32(&inside, -1)
			l.Release()
		}()
	}
	wg.Wait()
	if maxInside != 1 {
		t.Fatalf("%d holders at once", maxInside)
	}
}

func TestLockTimeoutAndStale(t *testing.T) {
	dir := t.TempDir()
	l, err := AcquireLock(context.Background(), dir, "a")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := AcquireLock(ctx, dir, "a"); err == nil {
		t.Fatal("second lock should time out")
	}
	// a lock left behind by a dead process is broken after StaleAfter
	old := time.Now().Add(-2 * StaleAfter)
	_ = os.Chtimes(l.path, old, old)
	l2, err := AcquireLock(context.Background(), dir, "a")
	if err != nil {
		t.Fatalf("stale lock not broken: %v", err)
	}
	l2.Release()
}

func TestListingRefs(t *testing.T) {
	dir := t.TempDir()
	if _, _, ok, err := Ref(dir, "maya@x", "@1"); !ok || err == nil {
		t.Error("@1 without listing should be an error")
	}
	if err := SaveListing(dir, "maya@x", Listing{Kind: "status", IDs: []string{"10", "20"}}); err != nil {
		t.Fatal(err)
	}
	id, kind, ok, err := Ref(dir, "maya@x", "@2")
	if !ok || err != nil || id != "20" || kind != "status" {
		t.Errorf("@2 = %q %q %v %v", id, kind, ok, err)
	}
	if _, _, ok, err := Ref(dir, "maya@x", "@3"); !ok || err == nil {
		t.Error("@3 out of range")
	}
	if _, _, ok, _ := Ref(dir, "maya@x", "@aiko"); ok {
		t.Error("@aiko is a handle, not a reference")
	}
	if _, _, ok, _ := Ref(dir, "maya@x", "12345"); ok {
		t.Error("bare id is not a reference")
	}
}

func TestDrafts(t *testing.T) {
	dir := t.TempDir()
	d1 := &Draft{Account: "maya@x", Text: "first"}
	if err := SaveDraft(dir, d1); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	d2 := &Draft{Account: "bob@x", Text: "second"}
	if err := SaveDraft(dir, d2); err != nil {
		t.Fatal(err)
	}
	all, _ := Drafts(dir, "")
	if len(all) != 2 || all[0].Text != "second" {
		t.Fatalf("drafts %+v", all)
	}
	mine, _ := Drafts(dir, "maya@x")
	if len(mine) != 1 {
		t.Fatalf("maya's drafts %d", len(mine))
	}
	got, err := LoadDraft(dir, d1.ID)
	if err != nil || got.Text != "first" {
		t.Fatalf("LoadDraft %v %v", got, err)
	}
	if err := DeleteDraft(dir, d1.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadDraft(dir, d1.ID); err == nil {
		t.Error("deleted draft still loads")
	}
}

func TestDefaultPathsOverride(t *testing.T) {
	t.Setenv("ALOHA_CONFIG_DIR", "/tmp/aloha-x")
	p := DefaultPaths()
	if p.Config != "/tmp/aloha-x" || p.State != filepath.Join("/tmp/aloha-x", "state") {
		t.Errorf("%+v", p)
	}
}
