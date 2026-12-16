// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

// Package store keeps the CLI's configuration, secrets, cache and state on disk.
package store

import (
	"os"
	"path/filepath"
	"runtime"
)

// Paths are the directories the CLI writes to.
type Paths struct {
	Config string
	Cache  string
	State  string
}

// DefaultPaths follows XDG on Unix (also on macOS, as CLIs usually do) and
// AppData on Windows. ALOHA_CONFIG_DIR puts everything under one folder.
func DefaultPaths() Paths {
	if d := os.Getenv("ALOHA_CONFIG_DIR"); d != "" {
		return Paths{Config: d, Cache: filepath.Join(d, "cache"), State: filepath.Join(d, "state")}
	}
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "windows" {
		appData := os.Getenv("AppData")
		if appData == "" {
			appData = filepath.Join(home, "AppData", "Roaming")
		}
		local := os.Getenv("LocalAppData")
		if local == "" {
			local = filepath.Join(home, "AppData", "Local")
		}
		return Paths{
			Config: filepath.Join(appData, "aloha"),
			Cache:  filepath.Join(local, "aloha", "cache"),
			State:  filepath.Join(local, "aloha", "state"),
		}
	}
	xdg := func(env, fallback string) string {
		if v := os.Getenv(env); v != "" && filepath.IsAbs(v) {
			return filepath.Join(v, "aloha")
		}
		return filepath.Join(home, fallback, "aloha")
	}
	return Paths{
		Config: xdg("XDG_CONFIG_HOME", ".config"),
		Cache:  xdg("XDG_CACHE_HOME", ".cache"),
		State:  xdg("XDG_STATE_HOME", filepath.Join(".local", "state")),
	}
}

// writeFileAtomic writes data through a temporary file and a rename, with mode perm.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-"+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(perm); err != nil && runtime.GOOS != "windows" {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
