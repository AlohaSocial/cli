// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package store

import (
	"os"
	"path/filepath"
)

func directoryPath(stateDir string) string { return filepath.Join(stateDir, "directory.json") }

// ReadDirectory reads the server list of the Aloha Directory kept last.
func ReadDirectory(stateDir string) ([]byte, error) { return os.ReadFile(directoryPath(stateDir)) }

// WriteDirectory keeps the server list of the Aloha Directory.
func WriteDirectory(stateDir string, b []byte) error {
	return writeFileAtomic(directoryPath(stateDir), b, 0o600)
}
