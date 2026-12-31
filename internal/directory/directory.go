// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

// Package directory reads the signed list of servers the Aloha Directory
// publishes, and asks a server from it whether it takes new accounts.
//
// Only the signature makes the list trustworthy: a list that does not verify is
// never returned, not even in part. The rules are the directory's own
// (docs/lists.md there), shared by all Aloha clients.
//
// Nothing about the person goes out. The list is fetched whole and only when
// somebody asks for it; choosing and sorting happen here.
package directory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/store"
)

const (
	// Website is where the same list can be read in a browser.
	Website = "https://directory.aloha.social"

	listBase = Website + "/lists/v1/"

	rootKID = "aloha-root-2026"
	rootKey = "ZO7uwcJAyHOrjodIZ3YkovSB5XbcX4num7El5qkBe0o"

	// fresh is how long a copy is used without asking for a newer one. The
	// directory lets caches keep the list that long too.
	fresh = 5 * time.Minute
	// refreshTime is less than store.StaleAfter, as the lock is held meanwhile.
	refreshTime  = 45 * time.Second
	instanceTime = 20 * time.Second

	// userAgent names the program and nothing about this copy of it.
	userAgent = "AlohaCLI"
)

// ErrNoList means there is no list that may be shown. The error it wraps says why.
var ErrNoList = errors.New("the server list could not be loaded")

// Client reads the directory. The zero value is not usable; see New.
type Client struct {
	// StateDir keeps the last list, whose serial later ones have to exceed.
	StateDir string
	HTTP     *http.Client
	Now      func() time.Time
	Debug    io.Writer

	roots map[string]string
}

// New makes a client that trusts the root key of the Aloha Directory.
func New(stateDir string) *Client {
	return &Client{StateDir: stateDir, HTTP: &http.Client{}, Now: time.Now, roots: map[string]string{rootKID: rootKey}}
}

// NewWithRoot is New with another root key (kid, and base64url of the public
// key), for tests.
func NewWithRoot(stateDir, kid, key string) *Client {
	c := New(stateDir)
	c.roots = map[string]string{kid: key}
	return c
}

// List is a verified server list.
type List struct {
	Servers []Server
	Issued  time.Time
	// Expired is set when the directory should have published a newer list.
	Expired bool
	// Stale says why this is the copy from last time and not today's list.
	Stale error
}

// kept is the last accepted key set and list.
type kept struct {
	fetched time.Time
	keys    *signed
	servers *signed
}

// keptFile is how it is stored: the envelopes as they came, so that they are
// verified again whenever they are used.
type keptFile struct {
	Fetched time.Time `json:"fetched_at"`
	Keys    string    `json:"keys"`
	Servers string    `json:"servers"`
}

// Servers returns the list, fetching it when the copy here is not from just
// now. A copy that still counts is the answer too when no newer one can be had.
func (c *Client) Servers(ctx context.Context) (*List, error) {
	k := c.load()
	var stale error
	if !c.isFresh(k) {
		k, stale = c.refresh(ctx)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if stale != nil {
			c.debugf("directory: %v", stale)
		}
	}
	switch {
	case k.servers == nil:
		return nil, fmt.Errorf("%w: %w", ErrNoList, stale)
	case k.servers.tooOld(c.Now()):
		return nil, fmt.Errorf("%w: the last one is more than 90 days old", ErrNoList)
	}
	servers, err := parse(k.servers.payload)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNoList, err)
	}
	return &List{Servers: servers, Issued: k.servers.issued, Expired: k.servers.expires.Before(c.Now()), Stale: stale}, nil
}

// isFresh says whether the copy can be used without asking for a newer one.
func (c *Client) isFresh(k *kept) bool {
	age := c.Now().Sub(k.fetched)
	return k.servers != nil && age >= 0 && age <= fresh
}

// refresh fetches both files, one aloha process at a time, and returns what is
// kept afterwards, together with the error when that is not today's list.
func (c *Client) refresh(ctx context.Context) (*kept, error) {
	ctx, cancel := context.WithTimeout(ctx, refreshTime)
	defer cancel()
	lock, err := store.AcquireLock(ctx, c.StateDir, "directory")
	if err != nil {
		if ctx.Err() != nil {
			return c.load(), err
		}
		// Nothing can be kept in such a state directory, but the list can be shown.
		c.debugf("directory: %v", err)
	}
	defer lock.Release()
	k := c.load()
	if c.isFresh(k) {
		return k, nil // another process fetched it while this one waited
	}
	err = c.update(ctx, k)
	if errors.Is(err, errSignature) || errors.Is(err, errSerial) {
		// The keys may have changed between the two files.
		c.debugf("directory: %v; trying once more", err)
		err = c.update(ctx, k)
	}
	return k, err
}

func (c *Client) update(ctx context.Context, k *kept) error {
	b, err := c.fetch(ctx, "keys.json")
	if err != nil {
		return err
	}
	keys, err := verify(b, c.rootKeys(), "keys", c.Now())
	if err != nil {
		return err
	}
	trusted, err := keys.listKeys(c.Now())
	if err != nil {
		return err
	}
	if err := keys.follows(k.keys); err != nil {
		return err
	}
	k.keys = keys
	if k.servers != nil && !c.signedBy(k.servers, trusted) {
		// Without its signer the list is void, and so is its serial: a forged
		// one would otherwise hold back every list that follows.
		k.servers = nil
	}
	c.save(k)

	if b, err = c.fetch(ctx, "servers.json"); err != nil {
		return err
	}
	servers, err := verify(b, trusted, "servers", c.Now())
	if err != nil {
		return err
	}
	if err := servers.follows(k.servers); err != nil {
		return err
	}
	k.servers, k.fetched = servers, c.Now()
	c.save(k)
	return nil
}

func (c *Client) rootKeys() keyring {
	r := keyring{}
	for kid, s := range c.roots {
		if key, err := publicKey(s); err == nil {
			r[kid] = key
		}
	}
	return r
}

func (c *Client) signedBy(s *signed, trusted keyring) bool {
	_, err := verify(s.envelope, trusted, "servers", c.Now())
	return err == nil
}

// load reads what was kept and verifies it again: the key set against the root
// key, the list against the keys that are trusted now. What no longer verifies
// is left out, and with it the serial the next one would have to exceed.
func (c *Client) load() *kept {
	k := &kept{}
	b, err := store.ReadDirectory(c.StateDir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			c.debugf("directory: %v", err)
		}
		return k
	}
	var f keptFile
	if json.Unmarshal(b, &f) != nil {
		return k
	}
	now := c.Now()
	keys, err := verify([]byte(f.Keys), c.rootKeys(), "keys", now)
	if err != nil {
		return k
	}
	trusted, err := keys.listKeys(now)
	if err != nil {
		return k
	}
	k.keys = keys
	if servers, err := verify([]byte(f.Servers), trusted, "servers", now); err == nil {
		k.servers, k.fetched = servers, f.Fetched
	}
	return k
}

// save keeps k. A state directory that cannot be written to only means that
// the list is fetched again next time.
func (c *Client) save(k *kept) {
	f := keptFile{Fetched: k.fetched}
	if k.keys != nil {
		f.Keys = string(k.keys.envelope)
	}
	if k.servers != nil {
		f.Servers = string(k.servers.envelope)
	}
	b, err := json.Marshal(f)
	if err == nil {
		err = store.WriteDirectory(c.StateDir, b)
	}
	if err != nil {
		c.debugf("directory: the list could not be kept: %v", err)
	}
}

// fetch gets one file of the directory, and from nowhere else: redirects are
// not followed.
func (c *Client) fetch(ctx context.Context, name string) ([]byte, error) {
	return c.get(ctx, listBase+name, maxEnvelope, func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	})
}

func (c *Client) get(ctx context.Context, u string, limit int64, redirect func(*http.Request, []*http.Request) error) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	h := http.Client{Transport: c.HTTP.Transport, CheckRedirect: redirect}
	res, err := h.Do(req)
	if err != nil {
		return nil, &api.NetworkError{Err: err}
	}
	defer res.Body.Close()
	c.debugf("GET %s → %d", u, res.StatusCode)
	if res.StatusCode != http.StatusOK {
		return nil, &api.NetworkError{Err: fmt.Errorf("%s answered HTTP %d", req.URL.Host, res.StatusCode)}
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, &api.NetworkError{Err: err}
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("the answer of %s is too large", req.URL.Host)
	}
	return b, nil
}

func (c *Client) debugf(format string, args ...any) {
	if c.Debug != nil {
		fmt.Fprintf(c.Debug, "debug: "+format+"\n", args...)
	}
}

// Registration is what a server itself says about new accounts.
type Registration struct {
	Enabled  bool
	Approval bool
	// URL is its sign-up page, "" unless that is an https page on the server.
	URL string
}

// Registration asks a server whether it takes new accounts now.
func (c *Client) Registration(ctx context.Context, domain string) (*Registration, error) {
	host, ok := hostName(domain)
	if !ok {
		return nil, errors.New("that is not a host name")
	}
	ctx, cancel := context.WithTimeout(ctx, instanceTime)
	defer cancel()
	b, err := c.get(ctx, "https://"+host+"/api/v2/instance", 4_000_000, func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || req.URL.Scheme != "https" || !strings.EqualFold(req.URL.Host, host) {
			return errors.New("it redirects to another address")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	var inst struct {
		Registrations *struct {
			Enabled  bool    `json:"enabled"`
			Approval bool    `json:"approval_required"`
			URL      *string `json:"url"`
		} `json:"registrations"`
	}
	if err := api.Unmarshal(b, &inst); err != nil || inst.Registrations == nil {
		return nil, errors.New("its answer says nothing about new accounts")
	}
	r := &Registration{Enabled: inst.Registrations.Enabled, Approval: inst.Registrations.Approval}
	if inst.Registrations.URL != nil {
		if s := httpsURL(*inst.Registrations.URL); s != "" {
			if u, err := url.Parse(s); err == nil && strings.EqualFold(u.Host, host) {
				r.URL = s
			}
		}
	}
	return r, nil
}
