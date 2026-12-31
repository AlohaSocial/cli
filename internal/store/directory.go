// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package store

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/alohasocial/cli/internal/directory"
)

func directoryPath(stateDir string) string { return filepath.Join(stateDir, "directory.json") }

// LoadDirectory reads the server lists kept from the last visit to the
// directory. Without any, or with a damaged file, it starts afresh.
func LoadDirectory(stateDir string) *directory.State {
	st := &directory.State{}
	b, err := os.ReadFile(directoryPath(stateDir))
	if err != nil || json.Unmarshal(b, st) != nil {
		return &directory.State{}
	}
	return st
}

// SaveDirectory keeps the server lists for the next run.
func SaveDirectory(stateDir string, st *directory.State) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return writeFileAtomic(directoryPath(stateDir), b, 0o600)
}
