// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package mocktest

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
)

// Nextcloud is the part of the fake that is not Aloha Social: users with app
// passwords, their files over WebDAV, Login Flow v2 and a little OCS.
type Nextcloud struct {
	srv   *Server
	users map[string]ncUser // by login name
	files map[string]ncFile // by "uid/path"
	etag  int
	// grant is who approves the next Login Flow v2, "" for nobody.
	grant string
	fail  map[string]int
	quota bool
	hook  func(method, path string)
}

type ncUser struct{ uid, password string }

type ncFile struct {
	dir  bool
	data []byte
	etag string
}

// AddUser makes an app password that signs loginName in as the user uid.
func (n *Nextcloud) AddUser(loginName, uid, password string) {
	n.srv.mu.Lock()
	defer n.srv.mu.Unlock()
	n.users[loginName] = ncUser{uid, password}
	n.files[uid] = ncFile{dir: true}
}

// Grant makes loginName approve every Login Flow v2 from now on.
func (n *Nextcloud) Grant(loginName string) {
	n.srv.mu.Lock()
	defer n.srv.mu.Unlock()
	n.grant = loginName
}

// Has says whether the app password of loginName still works.
func (n *Nextcloud) Has(loginName string) bool {
	n.srv.mu.Lock()
	defer n.srv.mu.Unlock()
	return n.users[loginName].password != ""
}

// Fail answers every WebDAV request with this method with status (0: no more).
func (n *Nextcloud) Fail(method string, status int) {
	n.srv.mu.Lock()
	defer n.srv.mu.Unlock()
	n.fail[method] = status
}

// Full makes the server refuse every write with 507, as an account without
// space left does.
func (n *Nextcloud) Full(full bool) {
	n.srv.mu.Lock()
	defer n.srv.mu.Unlock()
	n.quota = full
}

// Before calls f before each WebDAV request is answered.
func (n *Nextcloud) Before(f func(method, path string)) {
	n.srv.mu.Lock()
	defer n.srv.mu.Unlock()
	n.hook = f
}

// Put writes a file of uid, with the folders above it.
func (n *Nextcloud) Put(uid, file string, data []byte) {
	n.srv.mu.Lock()
	defer n.srv.mu.Unlock()
	for d := path.Dir(uid + "/" + file); d != uid && d != "."; d = path.Dir(d) {
		n.files[d] = ncFile{dir: true}
	}
	n.put(uid+"/"+file, data)
}

func (n *Nextcloud) put(p string, data []byte) string {
	n.etag++
	e := fmt.Sprintf("etag-%d", n.etag)
	n.files[p] = ncFile{data: data, etag: e}
	return e
}

// Get reads a file of uid, nil when there is none.
func (n *Nextcloud) Get(uid, file string) []byte {
	n.srv.mu.Lock()
	defer n.srv.mu.Unlock()
	return n.files[uid+"/"+file].data
}

// Remove deletes a file of uid, or a folder with everything in it.
func (n *Nextcloud) Remove(uid, file string) {
	n.srv.mu.Lock()
	defer n.srv.mu.Unlock()
	n.remove(uid + "/" + file)
}

func (n *Nextcloud) remove(p string) {
	for k := range n.files {
		if k == p || strings.HasPrefix(k, p+"/") {
			delete(n.files, k)
		}
	}
}

// Files lists the files of uid below dir, sorted.
func (n *Nextcloud) Files(uid, dir string) []string {
	n.srv.mu.Lock()
	defer n.srv.mu.Unlock()
	return n.below(uid + "/" + dir)
}

func (n *Nextcloud) below(dir string) []string {
	var out []string
	for k := range n.files {
		if path.Dir(k) == dir {
			out = append(out, path.Base(k))
		}
	}
	sort.Strings(out)
	return out
}

// handle answers the Nextcloud routes; false means that it is not one.
func (n *Nextcloud) handle(w http.ResponseWriter, r *http.Request) bool {
	p := r.URL.Path
	switch {
	case p == "/index.php/login/v2" && r.Method == http.MethodPost:
		writeJSON(w, 200, map[string]any{"login": n.srv.URL + "/index.php/login/v2/flow/abc",
			"poll": map[string]any{"token": "poll-token", "endpoint": n.srv.URL + "/index.php/login/v2/poll"}})
	case p == "/index.php/login/v2/poll":
		n.srv.mu.Lock()
		login, u := n.grant, n.users[n.grant]
		n.srv.mu.Unlock()
		if login == "" {
			writeJSON(w, 404, []any{})
			break
		}
		writeJSON(w, 200, map[string]any{"server": n.srv.URL, "loginName": login, "appPassword": u.password})
	case p == "/ocs/v2.php/cloud/user":
		if u, ok := n.user(w, r); ok {
			writeJSON(w, 200, map[string]any{"ocs": map[string]any{"data": map[string]any{"id": u.uid}}})
		}
	case p == "/ocs/v2.php/core/apppassword" && r.Method == http.MethodDelete:
		if _, ok := n.user(w, r); ok {
			login, _, _ := r.BasicAuth()
			n.srv.mu.Lock()
			delete(n.users, login)
			n.srv.mu.Unlock()
			writeJSON(w, 200, map[string]any{"ocs": map[string]any{"data": []any{}}})
		}
	case strings.HasPrefix(p, "/remote.php/dav/files/"):
		n.dav(w, r, strings.TrimSuffix(strings.TrimPrefix(p, "/remote.php/dav/files/"), "/"))
	default:
		return false
	}
	return true
}

func (n *Nextcloud) user(w http.ResponseWriter, r *http.Request) (ncUser, bool) {
	login, pass, _ := r.BasicAuth()
	n.srv.mu.Lock()
	u, ok := n.users[login]
	n.srv.mu.Unlock()
	if !ok || u.password != pass || u.password == "" {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(401)
		return ncUser{}, false
	}
	return u, true
}

func (n *Nextcloud) dav(w http.ResponseWriter, r *http.Request, p string) {
	u, ok := n.user(w, r)
	if !ok {
		return
	}
	n.srv.mu.Lock()
	hook := n.hook
	n.srv.mu.Unlock()
	if hook != nil {
		hook(r.Method, p)
	}
	body, _ := io.ReadAll(r.Body)
	n.srv.mu.Lock()
	defer n.srv.mu.Unlock()
	if s := n.fail[r.Method]; s != 0 {
		w.WriteHeader(s)
		return
	}
	if p != u.uid && !strings.HasPrefix(p, u.uid+"/") {
		w.WriteHeader(404)
		return
	}
	f, there := n.files[p]
	_, parent := n.files[path.Dir(p)]
	if m := r.Header.Get("If-Match"); m != "" && (!there || m != "*" && m != `"`+f.etag+`"`) {
		w.WriteHeader(412)
		return
	}
	if r.Header.Get("If-None-Match") == "*" && there {
		w.WriteHeader(412)
		return
	}
	switch r.Method {
	case "PROPFIND":
		if !there {
			w.WriteHeader(404)
			return
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(207)
		fmt.Fprint(w, `<?xml version="1.0"?><d:multistatus xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns">`)
		n.propstat(w, p)
		for _, name := range n.below(p) {
			n.propstat(w, p+"/"+name)
		}
		fmt.Fprint(w, `</d:multistatus>`)
	case "MKCOL":
		switch {
		case there:
			w.WriteHeader(405)
		case !parent:
			w.WriteHeader(409)
		default:
			n.files[p] = ncFile{dir: true}
			w.WriteHeader(201)
		}
	case http.MethodGet:
		if !there || f.dir {
			w.WriteHeader(404)
			return
		}
		w.Header().Set("ETag", `"`+f.etag+`"`)
		_, _ = w.Write(f.data)
	case http.MethodPut:
		switch {
		case n.quota:
			w.WriteHeader(507)
		case !parent:
			w.WriteHeader(404)
		default:
			w.Header().Set("ETag", `"`+n.put(p, body)+`"`)
			if there {
				w.WriteHeader(204)
			} else {
				w.WriteHeader(201)
			}
		}
	case http.MethodDelete:
		if !there {
			w.WriteHeader(404)
			return
		}
		n.remove(p)
		w.WriteHeader(204)
	default:
		w.WriteHeader(405)
	}
}

func (n *Nextcloud) propstat(w io.Writer, p string) {
	f := n.files[p]
	href := (&url.URL{Path: "/remote.php/dav/files/" + p}).EscapedPath()
	if f.dir {
		fmt.Fprintf(w, `<d:response><d:href>%s/</d:href><d:propstat><d:prop><d:getetag>&quot;dir&quot;</d:getetag><d:resourcetype><d:collection/></d:resourcetype></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`, href)
		return
	}
	fmt.Fprintf(w, `<d:response><d:href>%s</d:href><d:propstat><d:prop><d:getetag>&quot;%s&quot;</d:getetag><d:resourcetype/></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`, href, f.etag)
}
