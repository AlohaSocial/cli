// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package directory_test

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/alohasocial/cli/internal/directory"
	"github.com/alohasocial/cli/internal/directory/directorytest"
)

func entry(domain, state, signup, capacity string, langs ...string) map[string]any {
	return map[string]any{"domain": domain, "name": domain, "state": state, "languages": langs,
		"signup": map[string]any{"state": signup, "capacity": capacity}}
}

func domains(servers []directory.Server) string {
	var out []string
	for _, s := range servers {
		out = append(out, s.Domain)
	}
	return strings.Join(out, " ")
}

func TestFetchKeepsAndRevalidates(t *testing.T) {
	d := directorytest.New(t, entry("one.example", "listed", "open", "some", "en"))
	st := &directory.State{}
	for range 2 {
		l, err := d.Client().Fetch(context.Background(), st)
		if err != nil || domains(l.Servers) != "one.example" {
			t.Fatalf("%+v %v", l, err)
		}
	}
	if d.Hits["servers.json"] != 1 || d.Hits["keys.json"] != 1 {
		t.Errorf("fetched in full again: %v", d.Hits)
	}
	// offline, the kept list still serves
	d.Close()
	if l, err := d.Client().Fetch(context.Background(), st); err != nil || len(l.Servers) != 1 {
		t.Errorf("offline: %+v %v", l, err)
	}
	// but not for ever
	c := d.Client()
	c.Now = func() time.Time { return time.Now().Add(91 * 24 * time.Hour) }
	if l, err := c.Fetch(context.Background(), st); err == nil {
		t.Errorf("a list of 91 days was used: %+v", l)
	}
}

func TestFetchRefuses(t *testing.T) {
	now := time.Now()
	evil := entry("evil.example", "featured", "open", "plenty", "en")
	good := directorytest.Servers("list-a", 5, now, evil)
	for name, servers := range map[string][]byte{
		"unknown key":    directorytest.Servers("stranger", 9, now, evil),
		"altered":        bytes.Replace(good, []byte(`"payload":"ey`), []byte(`"payload":"eY`), 1),
		"other list":     directorytest.Sign("list-a", map[string]any{"list": "search", "version": 1, "serial": 9, "issued_at": now}),
		"other version":  directorytest.Sign("list-a", map[string]any{"list": "servers", "version": 2, "serial": 9, "issued_at": now}),
		"from tomorrow":  directorytest.Servers("list-a", 9, now.Add(24*time.Hour), evil),
		"no JSON at all": []byte("<html>"),
	} {
		t.Run(name, func(t *testing.T) {
			d := directorytest.New(t)
			d.Set("servers.json", servers)
			if l, err := d.Client().Fetch(context.Background(), &directory.State{}); err == nil {
				t.Errorf("accepted %+v", l)
			}
		})
	}
	t.Run("keys of another root", func(t *testing.T) {
		d := directorytest.New(t, evil)
		c := d.Client()
		c.Root = map[string]string{"root": directorytest.Public("another")}
		if l, err := c.Fetch(context.Background(), &directory.State{}); err == nil {
			t.Errorf("accepted %+v", l)
		}
	})
}

func TestFetchKeepsNewerThanReplayed(t *testing.T) {
	d := directorytest.New(t)
	st := &directory.State{}
	d.Set("servers.json", directorytest.Servers("list-a", 7, time.Now(), entry("new.example", "listed", "open", "some")))
	if _, err := d.Client().Fetch(context.Background(), st); err != nil {
		t.Fatal(err)
	}
	d.Set("servers.json", directorytest.Servers("list-a", 6, time.Now(), entry("delisted.example", "listed", "open", "some")))
	l, err := d.Client().Fetch(context.Background(), st)
	if err != nil || domains(l.Servers) != "new.example" {
		t.Errorf("%+v %v", l, err)
	}
}

// A stolen list key must not pin this machine to a forged list with a huge serial.
func TestRevokedKeyDropsItsList(t *testing.T) {
	d := directorytest.New(t)
	st := &directory.State{}
	d.Set("servers.json", directorytest.Servers("list-a", 1<<40, time.Now(), entry("forged.example", "listed", "open", "some")))
	if _, err := d.Client().Fetch(context.Background(), st); err != nil {
		t.Fatal(err)
	}
	d.Set("keys.json", directorytest.Keys(2, []string{"list-b"}, "list-a"))
	d.Set("servers.json", directorytest.Servers("list-b", 8, time.Now(), entry("real.example", "listed", "open", "some")))
	l, err := d.Client().Fetch(context.Background(), st)
	if err != nil || domains(l.Servers) != "real.example" {
		t.Errorf("%+v %v", l, err)
	}
	// and an old key set does not bring the revoked key back
	d.Set("keys.json", directorytest.Keys(1, []string{"list-a"}))
	d.Set("servers.json", directorytest.Servers("list-a", 1<<41, time.Now(), entry("forged.example", "listed", "open", "some")))
	if l, err = d.Client().Fetch(context.Background(), st); err != nil || domains(l.Servers) != "real.example" {
		t.Errorf("%+v %v", l, err)
	}
}

func TestOffer(t *testing.T) {
	d := directorytest.New(t,
		entry("closed.example", "featured", "closed", "plenty", "de"),
		entry("full.example", "full", "open", "full", "de"),
		entry("english.example", "featured", "open", "plenty", "en"),
		entry("listed.example", "listed", "open", "few", "de-AT"),
		entry("featured.example", "featured", "open", "some", "de"),
		entry("evil.example/@x", "featured", "open", "some", "de"),
		"not an entry",
	)
	l, err := d.Client().Fetch(context.Background(), &directory.State{})
	if err != nil {
		t.Fatal(err)
	}
	if got := domains(l.Offer("de", "AT")); got != "featured.example listed.example english.example" {
		t.Errorf("offered %q", got)
	}
}

// A clock set back must not make this machine forget how new its lists were.
func TestClockSetBackKeepsTheSerials(t *testing.T) {
	d := directorytest.New(t)
	st := &directory.State{}
	d.Set("servers.json", directorytest.Servers("list-a", 7, time.Now(), entry("new.example", "listed", "open", "some")))
	if _, err := d.Client().Fetch(context.Background(), st); err != nil {
		t.Fatal(err)
	}
	c := d.Client()
	yesterday := time.Now().Add(-24 * time.Hour)
	c.Now = func() time.Time { return yesterday }
	d.Set("servers.json", directorytest.Servers("list-a", 6, yesterday, entry("delisted.example", "listed", "open", "some")))
	l, err := c.Fetch(context.Background(), st)
	if err != nil || domains(l.Servers) != "new.example" {
		t.Errorf("%+v %v", l, err)
	}
}

// Without its last key, the list is dropped rather than kept.
func TestRevokingTheOnlyKeyDropsTheList(t *testing.T) {
	d := directorytest.New(t, entry("one.example", "listed", "open", "some"))
	st := &directory.State{}
	if _, err := d.Client().Fetch(context.Background(), st); err != nil {
		t.Fatal(err)
	}
	d.Set("keys.json", directorytest.Keys(2, nil, "list-a"))
	if l, err := d.Client().Fetch(context.Background(), st); err == nil {
		t.Errorf("still used %+v", l)
	}
}

func TestEntriesThatLeadElsewhere(t *testing.T) {
	good := entry("good.example", "listed", "open", "some")
	good["terms_url"] = "http://good.example/terms"
	good["privacy_url"] = "https://good.example@other.example/"
	good["operator"] = map[string]any{"website": "https://operator.example/"}
	d := directorytest.New(t, good,
		entry("192.168.1.20", "listed", "open", "some"),
		entry("one.example/path", "listed", "open", "some"),
		entry("one.example:8443", "listed", "open", "some"),
		entry("localhost", "listed", "open", "some"))
	l, err := d.Client().Fetch(context.Background(), &directory.State{})
	if err != nil || domains(l.Servers) != "good.example" {
		t.Fatalf("%+v %v", l, err)
	}
	if s := l.Servers[0]; s.TermsURL != "" || s.PrivacyURL != "" || s.Operator.Website != "https://operator.example/" {
		t.Errorf("links: %q %q %q", s.TermsURL, s.PrivacyURL, s.Operator.Website)
	}
}
