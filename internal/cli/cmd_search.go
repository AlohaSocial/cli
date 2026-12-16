// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/render"
)

func init() {
	register(GroupRead, newSearchCmd)
	register(GroupRead, newDiscoverCmd)
}

// listing collects mixed items for @N while printing.
type listing struct {
	ids, kinds []string
}

func (l *listing) add(id, kind string) int {
	l.ids = append(l.ids, id)
	l.kinds = append(l.kinds, kind)
	return len(l.ids)
}

func newSearchCmd(app *App) *cobra.Command {
	var people, tags, posts, resolve bool
	var limit int
	cmd := &cobra.Command{
		Use:   "search TEXT",
		Short: "Search people, hashtags and posts",
		Long: `Search people, hashtags and posts. --resolve also looks up an address
on another server (a handle like @someone@example.social or a post's URL),
which fetches it to this server.`,
		Example: `  aloha search hiking
  aloha search --people maya
  aloha search --resolve @someone@mastodon.social
  aloha search --posts "first frost" --json`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, _, err := app.Client(ctx)
			if err != nil {
				return err
			}
			q := url.Values{"q": {strings.Join(args, " ")}, "limit": {strconv.Itoa(limit)}}
			n := 0
			for _, b := range []bool{people, tags, posts} {
				if b {
					n++
				}
			}
			if n > 1 {
				return usageErr("use at most one of --people, --tags and --posts")
			}
			switch {
			case people:
				q.Set("type", "accounts")
			case tags:
				q.Set("type", "hashtags")
			case posts:
				q.Set("type", "statuses")
			}
			if resolve {
				q.Set("resolve", "true")
			}
			var res api.SearchResults
			r, err := c.Get(ctx, "/api/v2/search", q, &res)
			if err != nil {
				return err
			}
			var l listing
			for i := range res.Accounts {
				l.add(string(res.Accounts[i].ID), "account")
			}
			for i := range res.Statuses {
				l.add(string(res.Statuses[i].Shown().ID), "status")
			}
			app.rememberMixed(l.ids, l.kinds)
			if app.Flags.JSON {
				return app.PrintJSON(r.Body)
			}
			t := app.Theme()
			if len(res.Accounts)+len(res.Hashtags)+len(res.Statuses) == 0 {
				app.Info("Nothing found for %q.", q.Get("q"))
				if !resolve && (strings.Contains(q.Get("q"), "@") || strings.HasPrefix(q.Get("q"), "http")) {
					app.Info("%s", t.Faint.Render("To look it up on its own server, add --resolve."))
				}
				return nil
			}
			idx := 0
			if len(res.Accounts) > 0 {
				app.Printf("%s\n", t.Heading.Render("People"))
				for i := range res.Accounts {
					idx++
					app.Printf("%s", t.AccountLine(&res.Accounts[i], idx, ""))
				}
				app.Printf("\n")
			}
			if len(res.Hashtags) > 0 {
				app.Printf("%s\n", t.Heading.Render("Hashtags"))
				for _, tg := range res.Hashtags {
					app.Printf("     %s%s\n", t.Tag.Render("#"+render.CleanLine(tg.Name)), tagUsage(t, tg))
				}
				app.Printf("\n")
			}
			if len(res.Statuses) > 0 {
				app.Printf("%s\n", t.Heading.Render("Posts"))
				for i := range res.Statuses {
					idx++
					app.Printf("%s\n", t.Status(&res.Statuses[i], render.StatusOpts{Index: idx, Expand: app.Flags.Expand, Images: app.Images}))
				}
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.BoolVar(&people, "people", false, "only people")
	f.BoolVar(&tags, "tags", false, "only hashtags")
	f.BoolVar(&posts, "posts", false, "only posts")
	f.BoolVar(&resolve, "resolve", false, "look up handles and URLs on their own server")
	f.IntVarP(&limit, "limit", "n", 10, "results per kind")
	return cmd
}

// tagUsage is " · 12 posts this week" from a tag's history, or "".
func tagUsage(t *render.Theme, tg api.Tag) string {
	uses, people := 0, 0
	for _, h := range tg.History {
		u, _ := strconv.Atoi(h.Uses)
		p, _ := strconv.Atoi(h.Accounts)
		uses += u
		people += p
	}
	if uses == 0 {
		return ""
	}
	s := fmt.Sprintf(" · %d posts", uses)
	if people > 0 {
		s += fmt.Sprintf(" by %d people", people)
	}
	if len(tg.History) > 0 {
		s += " recently"
	}
	return t.Faint.Render(s)
}

func newDiscoverCmd(app *App) *cobra.Command {
	var tags, posts, people bool
	var limit int
	cmd := &cobra.Command{
		Use:     "discover",
		Aliases: []string{"trends", "explore"},
		Short:   "What is being talked about: trending hashtags and posts, people to follow",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, _, err := app.Client(ctx)
			if err != nil {
				return err
			}
			all := !tags && !posts && !people
			lim := url.Values{"limit": {strconv.Itoa(limit)}}
			out := map[string]json.RawMessage{}
			var trendTags []api.Tag
			var trendPosts []api.Status
			type suggestion struct {
				Source  string      `json:"source"`
				Sources []string    `json:"sources"`
				Account api.Account `json:"account"`
			}
			var sugg []suggestion
			if all || tags {
				r, err := c.Get(ctx, "/api/v1/trends/tags", lim, &trendTags)
				if err != nil && !api.IsStatus(err, 404) {
					return err
				}
				if r != nil {
					out["tags"] = r.Body
				}
			}
			if all || posts {
				r, err := c.Get(ctx, "/api/v1/trends/statuses", lim, &trendPosts)
				if err != nil && !api.IsStatus(err, 404) {
					return err
				}
				if r != nil {
					out["posts"] = r.Body
				}
			}
			if all || people {
				r, err := c.Get(ctx, "/api/v2/suggestions", lim, &sugg)
				if api.IsStatus(err, 404) {
					var accts []api.Account
					r, err = c.Get(ctx, "/api/v1/suggestions", lim, &accts)
					for _, a := range accts {
						sugg = append(sugg, suggestion{Account: a})
					}
				}
				if err != nil && !api.IsStatus(err, 404) {
					return err
				}
				if r != nil {
					out["people"] = r.Body
				}
			}
			var l listing
			for i := range sugg {
				l.add(string(sugg[i].Account.ID), "account")
			}
			for i := range trendPosts {
				l.add(string(trendPosts[i].Shown().ID), "status")
			}
			app.rememberMixed(l.ids, l.kinds)
			if app.Flags.JSON {
				return app.PrintJSON(out)
			}
			t := app.Theme()
			shown := false
			idx := 0
			if len(trendTags) > 0 {
				shown = true
				app.Printf("%s\n", t.Heading.Render("Trending now"))
				for _, tg := range trendTags {
					app.Printf("     %s%s\n", t.Tag.Render("#"+render.CleanLine(tg.Name)), tagUsage(t, tg))
				}
				app.Printf("\n")
			}
			if len(sugg) > 0 {
				shown = true
				app.Printf("%s\n", t.Heading.Render("People to follow"))
				for i := range sugg {
					idx++
					app.Printf("%s", t.AccountLine(&sugg[i].Account, idx, ""))
				}
				app.Printf("\n")
			}
			if len(trendPosts) > 0 {
				shown = true
				app.Printf("%s\n", t.Heading.Render("Popular posts"))
				for i := range trendPosts {
					idx++
					app.Printf("%s\n", t.Status(&trendPosts[i], render.StatusOpts{Index: idx, Expand: app.Flags.Expand, Images: app.Images}))
				}
			}
			if !shown {
				app.Info("Nothing trending right now.")
			} else if idx > 0 {
				app.Info("%s", t.Faint.Render("Follow someone with: aloha follow @1"))
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.BoolVar(&tags, "tags", false, "only trending hashtags")
	f.BoolVar(&posts, "posts", false, "only popular posts")
	f.BoolVar(&people, "people", false, "only people to follow")
	f.IntVarP(&limit, "limit", "n", 5, "items per section")
	return cmd
}
