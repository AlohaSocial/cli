// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/render"
	"github.com/alohasocial/cli/internal/store"
)

func init() {
	register(GroupActive, newActivitiesCmd)
	register(GroupActive, newRequestsCmd)
}

// rememberMixed stores a listing whose items are of different kinds
// (status, account, scheduled, …), so @N resolves to the right thing.
func (a *App) rememberMixed(ids, kinds []string) {
	_, acct, err := a.Client(context.Background())
	if err != nil {
		return
	}
	_ = store.SaveListing(a.Paths.State, acct.Name, store.Listing{Kind: "mixed", IDs: ids, Kinds: kinds})
}

func kindName(kind string) string {
	switch kind {
	case "account":
		return "an account"
	case "status":
		return "a post"
	case "scheduled":
		return "a scheduled post"
	case "tag":
		return "a hashtag"
	case "":
		return "nothing"
	}
	return "a " + kind
}

// listingRef resolves @N against the last listing, requiring kind. ok is false
// when ref is not of the @N form.
func (a *App) listingRef(ctx context.Context, ref, kind string) (string, bool, error) {
	_, acct, err := a.Client(ctx)
	if err != nil {
		return "", false, err
	}
	id, k, ok, err := store.Ref(a.Paths.State, acct.Name, ref)
	if !ok {
		return "", false, nil
	}
	if err != nil {
		return "", true, &ExitError{Code: ExitUsage, Err: err}
	}
	if k != kind {
		return "", true, usageErr("%s refers to %s in the last listing, not %s", ref, kindName(k), kindName(kind))
	}
	return id, true, nil
}

// notificationTypes are the types `--types` accepts, in the web app's words too.
var notificationTypeAliases = map[string]string{
	"mentions": "mention", "replies": "mention", "reply": "mention",
	"boosts": "reblog", "boost": "reblog", "reblogs": "reblog",
	"favorite": "favourite", "favorites": "favourite", "favourites": "favourite", "likes": "favourite", "like": "favourite",
	"follows": "follow", "followers": "follow",
	"requests": "follow_request", "follow-requests": "follow_request",
	"polls": "poll", "posts": "status", "edits": "update", "quotes": "quote",
}

func newActivitiesCmd(app *App) *cobra.Command {
	var lo listOpts
	var unread, markRead bool
	var types []string
	cmd := &cobra.Command{
		Use:     "activities",
		Aliases: []string{"notifications", "activity", "notifs"},
		Short:   "Show your Activities: mentions, favorites, boosts, follows",
		Long: `Show your Activities, newest first.

Each entry is numbered. @N names the post the entry is about when there is
one (so ` + "`aloha reply @2`" + ` answers a mention), and otherwise the person
(so ` + "`aloha follow @3`" + ` follows back).`,
		Example: `  aloha activities
  aloha activities --unread --mark-read
  aloha activities --types mention,follow
  aloha activities --json | jq '.[] | select(.type=="mention")'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, _, err := app.Client(ctx)
			if err != nil {
				return err
			}
			q := lo.query(nil)
			for _, t := range types {
				for _, part := range strings.Split(t, ",") {
					part = strings.ToLower(strings.TrimSpace(part))
					if part == "" {
						continue
					}
					if alias, ok := notificationTypeAliases[part]; ok {
						part = alias
					}
					q.Add("types[]", part)
				}
			}
			lastRead := ""
			if unread || markRead {
				lastRead, err = notificationMarker(ctx, c)
				if err != nil && unread {
					return fmt.Errorf("could not read where you stopped reading: %w", err)
				}
			}
			if unread && lastRead != "" && lo.since == "" {
				q.Set("since_id", lastRead)
			}
			// Some servers (Aloha Social up to at least 0.26.302) apply the page
			// size before the type filter, so a small page can come back empty:
			// ask for a full page and trim here.
			fetch := lo.limit
			if len(q["types[]"]) > 0 && fetch < 40 {
				fetch = 40
			}
			page, err := fetchList[api.Notification](ctx, c, "/api/v1/notifications", q, fetch, lo.all)
			if err != nil {
				return err
			}
			if !lo.all && len(page.Items) > lo.limit {
				page.Items, page.Raw = page.Items[:lo.limit], page.Raw[:lo.limit]
				page.Next = "more"
			}
			if markRead && len(page.Items) > 0 {
				newest := string(page.Items[0].ID)
				if lastRead == "" || idLess(lastRead, newest) {
					body := map[string]any{"notifications": map[string]any{"last_read_id": newest}}
					if _, err := c.Post(ctx, "/api/v1/markers", body, nil); err != nil {
						app.Warn("could not mark Activities as read: %v", err)
					}
				}
			}
			hidden, last := 0, ""
			if len(page.Items) > 0 {
				last = string(page.Items[len(page.Items)-1].ID)
			}
			if !app.Flags.JSON && !app.Flags.Expand {
				var shown []api.Notification
				for _, n := range page.Items {
					if n.Status.HiddenIn(api.FilterNotifications) {
						hidden++
						continue
					}
					shown = append(shown, n)
				}
				page.Items = shown
			}
			ids := make([]string, len(page.Items))
			kinds := make([]string, len(page.Items))
			for i, n := range page.Items {
				if n.Status != nil {
					ids[i], kinds[i] = string(n.Status.Shown().ID), "status"
				} else {
					ids[i], kinds[i] = string(n.Account.ID), "account"
				}
			}
			app.rememberMixed(ids, kinds)
			if app.Flags.JSON {
				return app.printRaw(page.Raw)
			}
			t := app.Theme()
			if app.OutIsTTY() {
				title := "Activities"
				if unread {
					title += " · unread"
				}
				app.Printf("%s\n\n", t.Heading.Render(title))
			}
			if len(page.Items) == 0 && hidden == 0 {
				if unread {
					app.Info("Nothing new since you last looked.")
				} else {
					app.Info("No activities yet.")
				}
				return nil
			}
			for i := range page.Items {
				app.Printf("%s\n", t.Notification(&page.Items[i], i+1, render.StatusOpts{Expand: app.Flags.Expand, Images: app.Images, Filter: api.FilterNotifications}))
			}
			app.infoHidden(hidden)
			if markRead {
				app.Info("%s", t.Faint.Render("Marked as read."))
			}
			if page.Next != "" && app.OutIsTTY() && !lo.all {
				app.Info("%s", t.Faint.Render(fmt.Sprintf("Older: aloha activities --max %s", last)))
			}
			return nil
		},
	}
	lo.add(cmd)
	f := cmd.Flags()
	f.BoolVar(&unread, "unread", false, "only what came since you last marked Activities as read")
	f.BoolVar(&markRead, "mark-read", false, "mark what is shown as read (in every app)")
	f.StringSliceVarP(&types, "types", "t", nil, "only these kinds: mention, reblog, favorite, follow, follow_request, poll, status, update, quote")
	return cmd
}

// notificationMarker is the last_read_id of the notifications marker, or "".
func notificationMarker(ctx context.Context, c *api.Client) (string, error) {
	var m map[string]struct {
		LastReadID api.ID `json:"last_read_id"`
	}
	if _, err := c.Get(ctx, "/api/v1/markers", url.Values{"timeline[]": {"notifications"}}, &m); err != nil {
		return "", err
	}
	return string(m["notifications"].LastReadID), nil
}

// idLess compares Mastodon ids (numeric strings) without overflowing.
func idLess(a, b string) bool {
	if _, err := strconv.ParseUint(a, 10, 64); err == nil && len(a) != len(b) {
		return len(a) < len(b)
	}
	return a < b
}

func newRequestsCmd(app *App) *cobra.Command {
	var lo listOpts
	cmd := &cobra.Command{
		Use:     "requests [accept|reject ACCOUNT...]",
		Aliases: []string{"follow-requests"},
		Short:   "List follow requests, or accept or reject them",
		Example: `  aloha requests
  aloha requests accept @1
  aloha requests reject @spammer@example.net`,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, _, err := app.Client(ctx)
			if err != nil {
				return err
			}
			if len(args) > 0 {
				action := strings.ToLower(args[0])
				path := map[string]string{"accept": "authorize", "approve": "authorize", "authorize": "authorize", "reject": "reject", "deny": "reject"}[action]
				if path == "" {
					return usageErr("unknown action %q: use accept or reject", args[0])
				}
				if len(args) < 2 {
					return usageErr("whose request? `aloha requests %s ACCOUNT`", action)
				}
				for _, ref := range args[1:] {
					ac, err := app.AccountID(ctx, ref)
					if err != nil {
						return err
					}
					r, err := c.Post(ctx, "/api/v1/follow_requests/"+url.PathEscape(string(ac.ID))+"/"+path, nil, nil)
					if err != nil {
						if api.IsStatus(err, 404) {
							return &ExitError{Code: ExitNotFound, Err: fmt.Errorf("@%s has no pending follow request", ac.Acct)}
						}
						return err
					}
					if app.Flags.JSON {
						if err := app.PrintJSON(r.Body); err != nil {
							return err
						}
						continue
					}
					if path == "authorize" {
						app.Printf("@%s can now follow you.\n", render.CleanLine(ac.Acct))
					} else {
						app.Printf("Rejected the request from @%s.\n", render.CleanLine(ac.Acct))
					}
				}
				return nil
			}
			page, err := fetchList[api.Account](ctx, c, "/api/v1/follow_requests", lo.query(nil), lo.limit, lo.all)
			if err != nil {
				return err
			}
			ids := make([]string, len(page.Items))
			for i := range page.Items {
				ids[i] = string(page.Items[i].ID)
			}
			app.remember("account", ids)
			if app.Flags.JSON {
				return app.printRaw(page.Raw)
			}
			t := app.Theme()
			if app.OutIsTTY() {
				app.Printf("%s\n\n", t.Heading.Render("Follow requests"))
			}
			if len(page.Items) == 0 {
				app.Info("No one is waiting for you to accept them.")
				return nil
			}
			for i := range page.Items {
				app.Printf("%s", t.AccountLine(&page.Items[i], i+1, ""))
			}
			app.Info("")
			app.Info("%s", t.Faint.Render("Accept with: aloha requests accept @1  ·  reject with: aloha requests reject @1"))
			return nil
		},
	}
	lo.add(cmd)
	return cmd
}
