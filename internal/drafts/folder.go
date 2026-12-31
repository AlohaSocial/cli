// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package drafts

import (
	"context"
	"net/http"
	"strings"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/store"
)

// FolderPath is where the drafts are in the account's Nextcloud Files.
const FolderPath = "Aloha Social/Drafts"

// WebDAV is the folder in the account's own Nextcloud.
type WebDAV struct {
	DAV *api.DAV

	names map[string]string // id → file name, when it is not in capitals
}

func (w *WebDAV) path(id string) string {
	if n := w.names[id]; n != "" {
		return FolderPath + "/" + n
	}
	return FolderPath + "/" + id + ".json"
}

// List implements Folder. It creates the folder when it is not there.
func (w *WebDAV) List(ctx context.Context) (map[string]string, error) {
	files, err := w.DAV.List(ctx, FolderPath)
	if api.IsStatus(err, http.StatusNotFound) {
		parent, _, _ := strings.Cut(FolderPath, "/")
		if err := w.DAV.MakeDir(ctx, parent); err != nil {
			return nil, err
		}
		return map[string]string{}, w.DAV.MakeDir(ctx, FolderPath)
	}
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	w.names = map[string]string{}
	for _, f := range files {
		base, ok := strings.CutSuffix(f.Name, ".json")
		id := strings.ToUpper(base)
		if f.Dir || !ok || !store.IsID(id) {
			continue // a note somebody left there is not ours to touch
		}
		if _, twice := out[id]; twice && base != id {
			continue
		}
		out[id] = f.ETag
		delete(w.names, id)
		if base != id {
			w.names[id] = f.Name
		}
	}
	return out, nil
}

// Read implements Folder.
func (w *WebDAV) Read(ctx context.Context, id string) ([]byte, error) {
	b, err := w.DAV.Get(ctx, w.path(id))
	return b, davError(err)
}

// Write implements Folder.
func (w *WebDAV) Write(ctx context.Context, id string, data []byte, over string) (string, error) {
	etag, err := w.DAV.Put(ctx, w.path(id), data, "application/json", over)
	return etag, davError(err)
}

// Remove implements Folder.
func (w *WebDAV) Remove(ctx context.Context, id, over string) error {
	return davError(w.DAV.Delete(ctx, w.path(id), over))
}

func davError(err error) error {
	switch {
	case api.IsStatus(err, http.StatusNotFound):
		return ErrGone
	case api.IsStatus(err, http.StatusPreconditionFailed):
		return ErrChangedThere
	}
	return err
}
