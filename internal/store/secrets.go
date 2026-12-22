// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/zalando/go-keyring"
)

// Secret is everything of one account that must not be written in clear text
// when a keyring is available.
type Secret struct {
	AccessToken       string    `json:"access_token" toml:"access_token"`
	RefreshToken      string    `json:"refresh_token,omitempty" toml:"refresh_token,omitempty"`
	ExpiresAt         time.Time `json:"expires_at,omitempty" toml:"expires_at,omitempty"`
	ClientSecret      string    `json:"client_secret,omitempty" toml:"client_secret,omitempty"`
	NextcloudPassword string    `json:"nextcloud_password,omitempty" toml:"nextcloud_password,omitempty"`
}

// Expired says whether the access token is known to be past its lifetime
// (with a minute of margin).
func (s *Secret) Expired() bool {
	return !s.ExpiresAt.IsZero() && time.Now().Add(time.Minute).After(s.ExpiresAt)
}

const keyringService = "aloha-cli"

// Secrets stores per-account secrets in the OS keyring, or in a 0600 file
// where there is none (headless Linux, containers).
type Secrets struct {
	dir       string
	forceFile bool
	Warn      io.Writer

	mu       sync.Mutex
	warned   bool
	probed   bool
	fileMode bool
}

// NewSecrets uses dir for the file fallback. ALOHA_KEYRING=file forces the file.
func NewSecrets(dir string) *Secrets {
	return &Secrets{dir: dir, forceFile: os.Getenv("ALOHA_KEYRING") == "file", Warn: os.Stderr}
}

func (s *Secrets) filePath() string { return filepath.Join(s.dir, "secrets.toml") }

// Backend names where secrets go: "keyring" or the fallback file's path.
func (s *Secrets) Backend() string {
	if s.useFile() {
		return s.filePath()
	}
	return "keyring"
}

func (s *Secrets) useFile() bool {
	if s.forceFile {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.probed {
		// A quick probe: a keyring that is not there fails at once.
		_, err := keyring.Get(keyringService, "__probe__")
		s.fileMode = !(err == nil || errors.Is(err, keyring.ErrNotFound))
		s.probed = true
	}
	return s.fileMode
}

// Get loads the secret of one account.
func (s *Secrets) Get(account string) (*Secret, error) {
	if !s.useFile() {
		// Put clears the file when the keyring takes the secret. If it is still
		// there, the keyring refused the last write and holds an older one,
		// whose refresh token is spent.
		if all, err := s.readFile(); err == nil && all[account] != nil {
			return all[account], nil
		}
		v, err := keyring.Get(keyringService, account)
		if err == nil {
			var sec Secret
			if err := json.Unmarshal([]byte(v), &sec); err != nil {
				return nil, fmt.Errorf("the keyring entry for %s is damaged: %w", account, err)
			}
			return &sec, nil
		}
		if !errors.Is(err, keyring.ErrNotFound) {
			return nil, err
		}
	}
	all, err := s.readFile()
	if err != nil {
		return nil, err
	}
	if sec, ok := all[account]; ok {
		return sec, nil
	}
	return nil, fmt.Errorf("no stored credentials for %s: run `aloha login` again", account)
}

// Put stores the secret of one account.
func (s *Secrets) Put(account string, sec *Secret) error {
	b, err := json.Marshal(sec)
	if err != nil {
		return err
	}
	if !s.useFile() {
		if err := keyring.Set(keyringService, account, string(b)); err == nil {
			// drop a stale file copy, if any
			_ = s.deleteFromFile(account)
			return nil
		}
	}
	s.mu.Lock()
	if !s.warned && !s.forceFile && s.Warn != nil {
		fmt.Fprintf(s.Warn, "warning: no keyring available; credentials are stored in %s (readable only by you)\n", s.filePath())
		s.warned = true
	}
	s.mu.Unlock()
	all, err := s.readFile()
	if err != nil {
		return err
	}
	all[account] = sec
	return s.writeFile(all)
}

// Delete removes the secret of one account from both places.
func (s *Secrets) Delete(account string) error {
	var kerr error
	if !s.forceFile {
		if err := keyring.Delete(keyringService, account); err != nil && !errors.Is(err, keyring.ErrNotFound) {
			kerr = err
		}
	}
	if err := s.deleteFromFile(account); err != nil {
		return err
	}
	if kerr != nil && !s.useFile() {
		return kerr
	}
	return nil
}

func (s *Secrets) deleteFromFile(account string) error {
	all, err := s.readFile()
	if err != nil {
		return err
	}
	if _, ok := all[account]; !ok {
		return nil
	}
	delete(all, account)
	return s.writeFile(all)
}

func (s *Secrets) readFile() (map[string]*Secret, error) {
	out := map[string]*Secret{}
	data, err := os.ReadFile(s.filePath())
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	if _, err := toml.Decode(string(data), &out); err != nil {
		return nil, fmt.Errorf("%s: %w", s.filePath(), err)
	}
	return out, nil
}

func (s *Secrets) writeFile(all map[string]*Secret) error {
	if len(all) == 0 {
		err := os.Remove(s.filePath())
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var buf bytes.Buffer
	buf.WriteString("# Aloha Social CLI credentials. Keep this file private.\n")
	if err := toml.NewEncoder(&buf).Encode(all); err != nil {
		return err
	}
	return writeFileAtomic(s.filePath(), buf.Bytes(), 0o600)
}
