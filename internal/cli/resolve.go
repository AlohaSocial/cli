// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/store"
)

// StatusID turns a post reference (id, URL or @N) into the id on this server.
func (a *App) StatusID(ctx context.Context, ref string) (string, error) {
	c, acct, err := a.Client(ctx)
	if err != nil {
		return "", err
	}
	ref = strings.TrimSpace(ref)
	if id, kind, ok, err := store.Ref(a.Paths.State, acct.Name, ref); ok {
		if err != nil {
			return "", &ExitError{Code: ExitUsage, Err: err}
		}
		if kind != "status" {
			return "", usageErr("%s refers to %s in the last listing, not a post", ref, kindName(kind))
		}
		return id, nil
	}
	if strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://") {
		// A link to a post on this server's web UI often ends in the id.
		var res api.SearchResults
		q := url.Values{"q": {ref}, "type": {"statuses"}, "resolve": {"true"}, "limit": {"1"}}
		if _, err := c.Get(ctx, "/api/v2/search", q, &res); err != nil {
			return "", err
		}
		if len(res.Statuses) == 0 {
			return "", &ExitError{Code: ExitNotFound, Err: fmt.Errorf("no post found at %s", ref)}
		}
		return string(res.Statuses[0].ID), nil
	}
	if ref == "" || strings.ContainsAny(ref, " /") {
		return "", usageErr("%q is not a post id, URL or @N", ref)
	}
	return ref, nil
}

// AccountID turns an account reference (@user, @user@server, id, URL or @N)
// into the id on this server, and returns the account.
func (a *App) AccountID(ctx context.Context, ref string) (*api.Account, error) {
	c, acct, err := a.Client(ctx)
	if err != nil {
		return nil, err
	}
	ref = strings.TrimSpace(ref)
	if id, kind, ok, err := store.Ref(a.Paths.State, acct.Name, ref); ok {
		if err != nil {
			return nil, &ExitError{Code: ExitUsage, Err: err}
		}
		if kind != "status" && kind != "account" {
			return nil, usageErr("%s refers to %s in the last listing, not an account", ref, kindName(kind))
		}
		if kind == "status" {
			var st api.Status
			if _, err := c.Get(ctx, "/api/v1/statuses/"+url.PathEscape(id), nil, &st); err != nil {
				return nil, err
			}
			sh := st.Shown()
			return &sh.Account, nil
		}
		var ac api.Account
		if _, err := c.Get(ctx, "/api/v1/accounts/"+url.PathEscape(id), nil, &ac); err != nil {
			return nil, err
		}
		return &ac, nil
	}
	if ref == "" {
		return nil, usageErr("no account given")
	}
	if ref == "me" || ref == "@me" {
		var me api.Account
		if _, err := c.Get(ctx, "/api/v1/accounts/verify_credentials", nil, &me); err != nil {
			return nil, err
		}
		return &me, nil
	}
	if _, err := strconv.ParseUint(ref, 10, 64); err == nil {
		var ac api.Account
		if _, err := c.Get(ctx, "/api/v1/accounts/"+ref, nil, &ac); err != nil {
			return nil, err
		}
		return &ac, nil
	}
	if !strings.HasPrefix(ref, "http") {
		handle := strings.TrimPrefix(ref, "@")
		var ac api.Account
		_, err := c.Get(ctx, "/api/v1/accounts/lookup", url.Values{"acct": {handle}}, &ac)
		if err == nil && ac.ID != "" {
			return &ac, nil
		}
		if err != nil && !api.IsStatus(err, 404) {
			return nil, err
		}
	}
	var res api.SearchResults
	q := url.Values{"q": {ref}, "type": {"accounts"}, "resolve": {"true"}, "limit": {"5"}}
	if _, err := c.Get(ctx, "/api/v2/search", q, &res); err != nil {
		return nil, err
	}
	want := strings.ToLower(strings.TrimPrefix(ref, "@"))
	for i := range res.Accounts {
		if strings.ToLower(res.Accounts[i].Acct) == want || res.Accounts[i].URL == ref {
			return &res.Accounts[i], nil
		}
	}
	if len(res.Accounts) == 1 {
		return &res.Accounts[0], nil
	}
	return nil, &ExitError{Code: ExitNotFound, Err: fmt.Errorf("no account %s", ref)}
}

// remember stores a listing so that @N can refer to its items.
func (a *App) remember(kind string, ids []string) {
	_, acct, err := a.Client(context.Background())
	if err != nil {
		return
	}
	// An empty listing is saved too, so @N cannot reach back to an older one.
	_ = store.SaveListing(a.Paths.State, acct.Name, store.Listing{Kind: kind, IDs: ids})
}

// Page is one page of a list call.
type Page[T any] struct {
	Items []T
	Raw   []json.RawMessage
	Next  string
}

// fetchList gets up to limit items of a paginated list (all of them with all).
func fetchList[T any](ctx context.Context, c *api.Client, path string, q url.Values, limit int, all bool) (*Page[T], error) {
	out := &Page[T]{}
	if limit <= 0 {
		limit = 20
	}
	if q == nil {
		q = url.Values{}
	}
	// Always ask for a full page and trim here: some servers apply the
	// limit before they filter (Aloha Social 0.26 hides replies and
	// repeats after counting), so a small limit can return an empty page
	// even though older posts exist. Empty pages are skipped as long as
	// the server links to another one.
	const perPage = 40
	const maxEmpty = 10
	next := path
	first := true
	empty := 0
	for next != "" {
		var raws []json.RawMessage
		var resp *api.Response
		var err error
		if first {
			q.Set("limit", strconv.Itoa(perPage))
			resp, err = c.Get(ctx, next, q, &raws)
			first = false
		} else {
			resp, err = c.Get(ctx, next, nil, &raws)
		}
		if err != nil {
			return nil, err
		}
		for _, r := range raws {
			var item T
			if err := json.Unmarshal(r, &item); err != nil {
				return nil, fmt.Errorf("the server's answer could not be read: %w", err)
			}
			out.Items = append(out.Items, item)
			out.Raw = append(out.Raw, r)
			if !all && len(out.Items) >= limit {
				break
			}
		}
		out.Next = resp.Next()
		if !all && len(out.Items) >= limit {
			break
		}
		if len(raws) == 0 {
			empty++
			if empty >= maxEmpty || (all && empty >= 2) {
				break
			}
		} else {
			empty = 0
		}
		if out.Next == next {
			break
		}
		next = out.Next
		if all && len(out.Items) >= 10000 {
			return out, errors.New("stopped after 10000 items")
		}
	}
	return out, nil
}

// printRaw prints a list's raw JSON as one array.
func (a *App) printRaw(raws []json.RawMessage) error {
	if raws == nil {
		raws = []json.RawMessage{}
	}
	b, _ := json.Marshal(raws)
	return a.PrintJSON(json.RawMessage(b))
}
