// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Lock is an exclusive lock between aloha processes, made by creating a file
// with O_EXCL. It works the same on every OS. A lock older than StaleAfter is
// taken over: the process holding it died.
type Lock struct {
	path string
}

// StaleAfter is how old a lock file may get before another process breaks it.
const StaleAfter = 60 * time.Second

// AcquireLock waits (up to ctx) for the lock named name under dir.
func AcquireLock(ctx context.Context, dir, name string) (*Lock, error) {
	if err := os.MkdirAll(filepath.Join(dir, "locks"), 0o700); err != nil {
		return nil, err
	}
	safe := strings.NewReplacer("/", "_", "\\", "_", ":", "_", "@", "_at_").Replace(name)
	path := filepath.Join(dir, "locks", safe+".lock")
	delay := 20 * time.Millisecond
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			fmt.Fprintf(f, "%d\n", os.Getpid())
			f.Close()
			return &Lock{path: path}, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		if st, serr := os.Stat(path); serr == nil && time.Since(st.ModTime()) > StaleAfter {
			_ = os.Remove(path)
			continue
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("another aloha process holds the lock %s: %w", path, ctx.Err())
		case <-time.After(delay):
		}
		if delay < 250*time.Millisecond {
			delay *= 2
		}
	}
}

// Touch tells the other processes that the holder is alive. Whoever holds a
// lock for longer than StaleAfter calls it now and then.
func (l *Lock) Touch() {
	if l != nil {
		now := time.Now()
		_ = os.Chtimes(l.path, now, now)
	}
}

// Release frees the lock.
func (l *Lock) Release() {
	if l != nil {
		_ = os.Remove(l.path)
	}
}
