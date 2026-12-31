// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

// Package directorytest is a fake Aloha Directory with keys of its own.
package directorytest

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alohasocial/cli/internal/directory"
)

// Directory serves signed lists; its fields can be changed between requests.
type Directory struct {
	*httptest.Server

	mu    sync.Mutex
	files map[string][]byte
	Hits  map[string]int // full answers, by file name
}

// Key makes the same key pair for the same name every time.
func Key(name string) ed25519.PrivateKey {
	seed := sha256.Sum256([]byte(name))
	return ed25519.NewKeyFromSeed(seed[:])
}

// Public is a key's public half as the lists write it.
func Public(name string) string {
	return base64.RawURLEncoding.EncodeToString(Key(name).Public().(ed25519.PublicKey))
}

// Sign wraps a payload in an envelope signed by the key called kid.
func Sign(kid string, payload any) []byte {
	b, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	enc := base64.RawURLEncoding.EncodeToString
	env, _ := json.Marshal(map[string]any{
		"payload":    enc(b),
		"signatures": []any{map[string]any{"kid": kid, "alg": "Ed25519", "sig": enc(ed25519.Sign(Key(kid), b))}},
	})
	return env
}

// Keys is a key set naming active and revoked list keys, signed by "root".
func Keys(serial int, active []string, revoked ...string) []byte {
	var keys []any
	for _, k := range active {
		keys = append(keys, map[string]any{"kid": k, "alg": "Ed25519", "public_key": Public(k), "status": "active"})
	}
	for _, k := range revoked {
		keys = append(keys, map[string]any{"kid": k, "alg": "Ed25519", "public_key": Public(k), "status": "revoked"})
	}
	return Sign("root", map[string]any{"list": "keys", "version": 1, "serial": serial, "issued_at": time.Now().UTC(), "keys": keys})
}

// Servers is a server list signed by kid.
func Servers(kid string, serial int, issued time.Time, entries ...any) []byte {
	if entries == nil {
		entries = []any{}
	}
	return Sign(kid, map[string]any{"list": "servers", "version": 1, "serial": serial, "issued_at": issued.UTC(), "entries": entries})
}

// New starts a directory listing entries.
func New(t *testing.T, entries ...any) *Directory {
	d := &Directory{files: map[string][]byte{}, Hits: map[string]int{}}
	d.Set("keys.json", Keys(1, []string{"list-a"}))
	d.Set("servers.json", Servers("list-a", 1, time.Now(), entries...))
	d.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		d.mu.Lock()
		defer d.mu.Unlock()
		b, ok := d.files[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		tag := fmt.Sprintf(`"%x"`, sha256.Sum256(b))
		if r.Header.Get("If-None-Match") == tag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		d.Hits[name]++
		w.Header().Set("ETag", tag)
		_, _ = w.Write(b)
	}))
	t.Cleanup(d.Close)
	return d
}

// Set replaces a file; nil removes it.
func (d *Directory) Set(name string, b []byte) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if b == nil {
		delete(d.files, name)
		return
	}
	d.files[name] = b
}

// Client is a client that trusts this directory's root key.
func (d *Directory) Client() *directory.Client {
	return &directory.Client{URL: d.URL + "/", Root: map[string]string{"root": Public("root")}}
}
