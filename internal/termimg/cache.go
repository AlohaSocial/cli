// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package termimg

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/alohasocial/cli/internal/version"
)

// maxDownload caps one preview; previews are small, originals are never fetched.
const maxDownload = 8 << 20

// cache keeps downloaded previews under dir/img/<sha256 of the URL>, trimmed
// to limit bytes, least recently used first.
type cache struct {
	dir   string
	limit int64
	http  *http.Client
}

func newCache(dir string, limit int64, c *http.Client) *cache {
	return &cache{dir: filepath.Join(dir, "img"), limit: limit, http: c}
}

func (c *cache) path(u string) string {
	sum := sha256.Sum256([]byte(u))
	return filepath.Join(c.dir, hex.EncodeToString(sum[:]))
}

func (c *cache) get(u string) ([]byte, error) {
	p := c.path(u)
	if data, err := os.ReadFile(p); err == nil {
		now := time.Now()
		_ = os.Chtimes(p, now, now) // mark as recently used
		return data, nil
	}
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", version.UserAgent())
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxDownload+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxDownload {
		return nil, errors.New("preview too large")
	}
	if c.dir != "" && os.MkdirAll(c.dir, 0o700) == nil {
		tmp := p + ".tmp"
		if os.WriteFile(tmp, data, 0o600) == nil {
			_ = os.Rename(tmp, p)
		}
		c.trim()
	}
	return data, nil
}

// trim deletes the least recently used files until the cache fits its limit.
func (c *cache) trim() {
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return
	}
	type file struct {
		path string
		size int64
		used time.Time
	}
	var files []file
	var total int64
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || info.IsDir() {
			continue
		}
		files = append(files, file{filepath.Join(c.dir, e.Name()), info.Size(), info.ModTime()})
		total += info.Size()
	}
	if total <= c.limit {
		return
	}
	sort.Slice(files, func(i, j int) bool { return files[i].used.Before(files[j].used) })
	for _, f := range files {
		if total <= c.limit {
			break
		}
		if os.Remove(f.path) == nil {
			total -= f.size
		}
	}
}
