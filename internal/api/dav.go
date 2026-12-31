// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package api

import (
	"context"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"
)

// DAV is the Nextcloud Files of one user over WebDAV, with the client's app
// password. Paths are relative to the user's files.
type DAV struct {
	Client *Client
	// User is the user id, which is not always the name typed to sign in.
	User string
}

// DAVFile is one entry of a folder.
type DAVFile struct {
	Name string
	ETag string // without quotes; "" when the server gave none
	Dir  bool
}

// NextcloudUser asks for the id of the user the app password belongs to.
func (c *Client) NextcloudUser(ctx context.Context) (string, error) {
	r, err := c.Do(ctx, Request{Path: "/ocs/v2.php/cloud/user", Query: url.Values{"format": {"json"}}, FromRoot: true, UseNextcloud: true})
	if err != nil {
		return "", err
	}
	var v struct {
		OCS struct {
			Data struct {
				ID string `json:"id"`
			} `json:"data"`
		} `json:"ocs"`
	}
	if err := r.Decode(&v); err != nil {
		return "", err
	}
	if v.OCS.Data.ID == "" {
		return "", fmt.Errorf("the server did not say which Nextcloud user this is")
	}
	return v.OCS.Data.ID, nil
}

func (d *DAV) do(ctx context.Context, method, p string, body []byte, contentType string, header http.Header, want ...int) (*Response, error) {
	segs := append([]string{d.User}, strings.Split(strings.Trim(p, "/"), "/")...)
	for i := range segs {
		segs[i] = url.PathEscape(segs[i])
	}
	r, err := d.Client.Do(ctx, Request{Method: method, Path: "/remote.php/dav/files/" + strings.Join(segs, "/"),
		Body: body, ContentType: contentType, Header: header, FromRoot: true, UseNextcloud: true})
	if err != nil {
		return nil, err
	}
	for _, s := range want {
		if r.Status == s {
			return r, nil
		}
	}
	// A captive portal or a sign-in page, for example, answers 200 to everything.
	return nil, &Error{Status: r.Status, URL: r.URL, Message: "this is not the answer of a Nextcloud"}
}

const propfindETags = `<?xml version="1.0"?>` +
	`<d:propfind xmlns:d="DAV:"><d:prop><d:getetag/><d:resourcetype/></d:prop></d:propfind>`

// List returns what is in a folder, without the folder itself.
func (d *DAV) List(ctx context.Context, dir string) ([]DAVFile, error) {
	r, err := d.do(ctx, "PROPFIND", dir, []byte(propfindETags), "application/xml", http.Header{"Depth": {"1"}}, http.StatusMultiStatus)
	if err != nil {
		return nil, err
	}
	var ms struct {
		XMLName   xml.Name `xml:"DAV: multistatus"`
		Responses []struct {
			Href  string `xml:"DAV: href"`
			Props []struct {
				Status string `xml:"DAV: status"`
				Prop   struct {
					ETag string `xml:"DAV: getetag"`
					Type struct {
						Collection *struct{} `xml:"DAV: collection"`
					} `xml:"DAV: resourcetype"`
				} `xml:"DAV: prop"`
			} `xml:"DAV: propstat"`
		} `xml:"DAV: response"`
	}
	if err := xml.Unmarshal(r.Body, &ms); err != nil {
		return nil, fmt.Errorf("the list of files could not be read: %w", err)
	}
	self := path.Base(strings.Trim(dir, "/"))
	var out []DAVFile
	for i, res := range ms.Responses {
		u, err := url.Parse(res.Href)
		if err != nil {
			return nil, fmt.Errorf("the list of files could not be read: %w", err)
		}
		f := DAVFile{Name: path.Base(u.Path)}
		for _, p := range res.Props {
			if p.Status != "" && !strings.Contains(p.Status, " 200 ") {
				continue
			}
			f.ETag = cleanETag(p.Prop.ETag)
			f.Dir = p.Prop.Type.Collection != nil
		}
		if i == 0 && f.Dir && f.Name == self {
			continue
		}
		out = append(out, f)
	}
	return out, nil
}

// MakeDir creates a folder. One that exists already is fine.
func (d *DAV) MakeDir(ctx context.Context, dir string) error {
	_, err := d.do(ctx, "MKCOL", dir, nil, "", nil, http.StatusCreated)
	if IsStatus(err, http.StatusMethodNotAllowed) {
		return nil
	}
	return err
}

// Get reads a file.
func (d *DAV) Get(ctx context.Context, file string) ([]byte, error) {
	r, err := d.do(ctx, http.MethodGet, file, nil, "", nil, http.StatusOK)
	if err != nil {
		return nil, err
	}
	return r.Body, nil
}

// Put writes a file over the version with the ETag over, "*" for any version,
// or only if there is none (""). It returns the new ETag, if the server gives
// one. The server refuses with 412 when the file there is another.
func (d *DAV) Put(ctx context.Context, file string, data []byte, contentType, over string) (string, error) {
	h := http.Header{"If-None-Match": {"*"}}
	if over != "" {
		h = ifMatch(over)
	}
	if data == nil {
		data = []byte{}
	}
	r, err := d.do(ctx, http.MethodPut, file, data, contentType, h, http.StatusCreated, http.StatusNoContent)
	if err != nil {
		return "", err
	}
	return cleanETag(r.Header.Get("ETag")), nil
}

// Delete removes a file if it is still the version with the ETag over ("*": any).
func (d *DAV) Delete(ctx context.Context, file, over string) error {
	_, err := d.do(ctx, http.MethodDelete, file, nil, "", ifMatch(over), http.StatusNoContent, http.StatusOK)
	return err
}

func ifMatch(etag string) http.Header {
	if etag != "*" {
		etag = `"` + etag + `"`
	}
	return http.Header{"If-Match": {etag}}
}

func cleanETag(s string) string {
	return strings.Trim(strings.TrimPrefix(strings.TrimSpace(s), "W/"), `"`)
}
