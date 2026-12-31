// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package store

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/alohasocial/cli/internal/api"
)

// Account is one signed-in account. Secrets are not in here.
type Account struct {
	// Name is user@domain, the key everything else uses.
	Name     string `toml:"name"`
	Server   string `toml:"server"` // what was typed at sign-in
	UserID   string `toml:"user_id"`
	Username string `toml:"username"`
	Acct     string `toml:"acct"`
	ClientID string `toml:"client_id"`
	Scopes   string `toml:"scopes"`
	Admin    bool   `toml:"admin"`
	Insecure bool   `toml:"insecure,omitempty"`
	// NextcloudUser is the login name for the Nextcloud app password, when there is one.
	NextcloudUser string `toml:"nextcloud_user,omitempty"`
	// DraftSyncOff keeps drafts on this machine although there is an app password.
	DraftSyncOff bool           `toml:"draft_sync_off,omitempty"`
	AddedAt      time.Time      `toml:"added_at"`
	Info         api.ServerInfo `toml:"server_info"`
}

// UI holds display preferences.
type UI struct {
	Images     string `toml:"images"` // auto, on, off
	Plain      bool   `toml:"plain"`
	Mouse      bool   `toml:"mouse"`
	Editor     string `toml:"editor,omitempty"`
	CacheMB    int    `toml:"cache_mb"`
	TimeFormat string `toml:"time_format,omitempty"` // relative (default) or absolute
}

// Config is config.toml.
type Config struct {
	Default  string              `toml:"default"`
	UI       UI                  `toml:"ui"`
	Accounts map[string]*Account `toml:"accounts"`

	path string
}

// LoadConfig reads config.toml from dir; a missing file is an empty config.
func LoadConfig(dir string) (*Config, error) {
	c := &Config{
		Accounts: map[string]*Account{},
		UI:       UI{Images: "auto", Mouse: true, CacheMB: 200},
		path:     filepath.Join(dir, "config.toml"),
	}
	data, err := os.ReadFile(c.path)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	if _, err := toml.Decode(string(data), c); err != nil {
		return nil, fmt.Errorf("%s: %w", c.path, err)
	}
	if c.Accounts == nil {
		c.Accounts = map[string]*Account{}
	}
	for k, a := range c.Accounts {
		if a.Name == "" {
			a.Name = k
		}
	}
	return c, nil
}

// Path is where the config is stored.
func (c *Config) Path() string { return c.path }

// Save writes config.toml (0600: it names accounts and servers).
func (c *Config) Save() error {
	var buf bytes.Buffer
	buf.WriteString("# Aloha Social CLI configuration. Tokens are not stored here.\n")
	if err := toml.NewEncoder(&buf).Encode(c); err != nil {
		return err
	}
	return writeFileAtomic(c.path, buf.Bytes(), 0o600)
}

// Names lists the accounts, sorted.
func (c *Config) Names() []string {
	out := make([]string, 0, len(c.Accounts))
	for k := range c.Accounts {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Find resolves a name given on the command line: the full user@domain, an
// unambiguous prefix, or just the username.
func (c *Config) Find(name string) (*Account, error) {
	name = strings.TrimPrefix(strings.TrimSpace(name), "@")
	if a, ok := c.Accounts[name]; ok {
		return a, nil
	}
	var hits []*Account
	for _, k := range c.Names() {
		a := c.Accounts[k]
		if strings.EqualFold(a.Username, name) || strings.HasPrefix(k, name) {
			hits = append(hits, a)
		}
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return nil, fmt.Errorf("no account %q (see `aloha account list`)", name)
	}
	names := make([]string, len(hits))
	for i, h := range hits {
		names[i] = h.Name
	}
	return nil, fmt.Errorf("%q matches several accounts: %s", name, strings.Join(names, ", "))
}

// Current is the account to use: name if given, else the default, else the only one.
func (c *Config) Current(name string) (*Account, error) {
	if name != "" {
		return c.Find(name)
	}
	if c.Default != "" {
		if a, ok := c.Accounts[c.Default]; ok {
			return a, nil
		}
	}
	if len(c.Accounts) == 1 {
		for _, a := range c.Accounts {
			return a, nil
		}
	}
	if len(c.Accounts) == 0 {
		return nil, ErrNotSignedIn
	}
	return nil, errors.New("several accounts and no default: run `aloha account use NAME` or pass --account")
}

// ErrNotSignedIn is returned when there is no account at all.
var ErrNotSignedIn = errors.New("not signed in: run `aloha` to get started, or `aloha login SERVER`")
