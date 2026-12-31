// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/render"
	"github.com/alohasocial/cli/internal/store"
)

func init() {
	register(GroupRead, newFeedCmd)
	register(GroupRead, newShowCmd)
	register(GroupRead, newThreadCmd)
	register(GroupRead, newOpenCmd)
}

// listOpts are the paging flags list commands share.
type listOpts struct {
	limit int
	max   string
	since string
	all   bool
}

func (o *listOpts) add(cmd *cobra.Command) {
	f := cmd.Flags()
	f.IntVarP(&o.limit, "limit", "n", 20, "how many items to show")
	f.StringVar(&o.max, "max", "", "only items older than this id")
	f.StringVar(&o.since, "since", "", "only items newer than this id")
	f.BoolVar(&o.all, "all", false, "follow pagination and fetch everything")
}

func (o *listOpts) query(q url.Values) url.Values {
	if q == nil {
		q = url.Values{}
	}
	if o.max != "" {
		q.Set("max_id", o.max)
	}
	if o.since != "" {
		q.Set("since_id", o.since)
	}
	return q
}

// FeedSource says where a feed comes from.
type FeedSource struct {
	Title     string
	Path      string
	Query     url.Values
	AlohaOnly bool
	// Filter keeps only some posts (client-side Photos, Videos and Shorts on other servers).
	Filter func(*api.Status) bool
	// Context is where the viewer's own filters apply: api.FilterHome or api.FilterPublic.
	Context string
}

// ResolveFeed maps `aloha feed` arguments to a source.
func ResolveFeed(ctx context.Context, a *App, acct *store.Account, args []string, scope string) (*FeedSource, error) {
	fs, err := resolveFeed(ctx, a, acct, args, scope)
	if err != nil {
		return nil, err
	}
	fs.Context = feedContext(fs.Path)
	return fs, nil
}

// feedContext is where the viewer's filters apply in a feed. As in Mastodon's
// own clients, lists count as the home feed.
func feedContext(path string) string {
	if path == "/api/v1/timelines/home" || path == "/api/v1/timelines/interests" || strings.HasPrefix(path, "/api/v1/timelines/list/") {
		return api.FilterHome
	}
	return api.FilterPublic
}

func resolveFeed(ctx context.Context, a *App, acct *store.Account, args []string, scope string) (*FeedSource, error) {
	kind := "my"
	if len(args) > 0 {
		kind = strings.ToLower(args[0])
	}
	need := func(n int) error {
		if len(args) < n {
			return usageErr("`aloha feed %s` needs a name", kind)
		}
		return nil
	}
	scoped := func(title string) *FeedSource {
		fs := &FeedSource{Title: title, Path: "/api/v1/timelines/home", Query: url.Values{}}
		switch scope {
		case "local":
			fs.Path = "/api/v1/timelines/public"
			fs.Query.Set("local", "true")
			fs.Title += " · Local"
		case "global":
			fs.Path = "/api/v1/timelines/public"
			fs.Title += " · Global"
		}
		return fs
	}
	switch kind {
	case "my", "home", "following":
		return &FeedSource{Title: "My Feed", Path: "/api/v1/timelines/home"}, nil
	case "foryou", "for-you", "interests":
		return &FeedSource{Title: "For you", Path: "/api/v1/timelines/interests", AlohaOnly: true}, nil
	case "local":
		return &FeedSource{Title: "Local", Path: "/api/v1/timelines/public", Query: url.Values{"local": {"true"}}}, nil
	case "global", "federated":
		return &FeedSource{Title: "Global", Path: "/api/v1/timelines/public"}, nil
	case "photos":
		fs := scoped("Photos")
		fs.Query.Set("only_media", "true")
		if acct.Info.IsAloha {
			fs.Query.Set("media_type", "visual")
		} else {
			fs.Filter = func(s *api.Status) bool {
				for _, m := range s.Shown().MediaAttachments {
					if m.Type == "image" || m.Type == "gifv" || m.Type == "video" {
						return true
					}
				}
				return false
			}
		}
		return fs, nil
	case "videos":
		fs := scoped("Videos")
		fs.Query.Set("only_media", "true")
		if acct.Info.IsAloha {
			fs.Query.Set("only_video", "true")
		} else {
			fs.Filter = func(s *api.Status) bool {
				for _, m := range s.Shown().MediaAttachments {
					if m.Type == "video" || m.Type == "gifv" {
						return true
					}
				}
				return false
			}
		}
		return fs, nil
	case "shorts":
		fs := scoped("Shorts")
		q, filter := api.ShortsFeed(acct.Info.IsAloha)
		for k, v := range q {
			fs.Query[k] = v
		}
		fs.Filter = filter
		return fs, nil
	case "tag", "hashtag":
		if err := need(2); err != nil {
			return nil, err
		}
		tag := strings.TrimPrefix(args[1], "#")
		return &FeedSource{Title: "#" + tag, Path: "/api/v1/timelines/tag/" + url.PathEscape(tag)}, nil
	case "list":
		if err := need(2); err != nil {
			return nil, err
		}
		id, title, err := a.listID(ctx, strings.Join(args[1:], " "))
		if err != nil {
			return nil, err
		}
		return &FeedSource{Title: "List · " + title, Path: "/api/v1/timelines/list/" + url.PathEscape(id)}, nil
	case "bluesky":
		if err := need(2); err != nil {
			return nil, err
		}
		return &FeedSource{Title: "Bluesky feed", Path: "/api/v1/timelines/bluesky", Query: url.Values{"feed": {args[1]}}, AlohaOnly: true}, nil
	case "link":
		if err := need(2); err != nil {
			return nil, err
		}
		return &FeedSource{Title: "Posts about " + args[1], Path: "/api/v1/timelines/link", Query: url.Values{"url": {args[1]}}, AlohaOnly: true}, nil
	}
	if strings.HasPrefix(kind, "#") {
		tag := strings.TrimPrefix(kind, "#")
		return &FeedSource{Title: "#" + tag, Path: "/api/v1/timelines/tag/" + url.PathEscape(tag)}, nil
	}
	return nil, usageErr("unknown feed %q: use my, foryou, local, global, photos, videos, shorts, tag TAG, list NAME, bluesky FEED or link URL", kind)
}

// listID finds a list by id or (case-insensitive) title.
func (a *App) listID(ctx context.Context, ref string) (string, string, error) {
	c, _, err := a.Client(ctx)
	if err != nil {
		return "", "", err
	}
	var lists []api.List
	if _, err := c.Get(ctx, "/api/v1/lists", nil, &lists); err != nil {
		return "", "", err
	}
	for _, l := range lists {
		if string(l.ID) == ref || strings.EqualFold(l.Title, ref) {
			return string(l.ID), render.CleanLine(l.Title), nil
		}
	}
	return "", "", &ExitError{Code: ExitNotFound, Err: fmt.Errorf("no list %q (see `aloha lists list`)", ref)}
}

const scopeUsage = "for photos, videos and shorts: my, local or global"

// completeFirst offers words for the first argument in the shell's completion.
func completeFirst(words ...string) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return func(_ *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
		if len(args) > 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return words, cobra.ShellCompDirectiveNoFileComp
	}
}

func completeScope(cmd *cobra.Command) {
	_ = cmd.RegisterFlagCompletionFunc("scope", cobra.FixedCompletions([]string{"my", "local", "global"}, cobra.ShellCompDirectiveNoFileComp))
}

func newFeedCmd(app *App) *cobra.Command {
	var lo listOpts
	var scope string
	cmd := &cobra.Command{
		Use:     "feed [my|foryou|local|global|photos|videos|shorts|tag TAG|list NAME|bluesky FEED|link URL]",
		Aliases: []string{"timeline", "tl"},
		Short:   "Read a feed (My Feed by default)",
		Example: `  aloha feed
  aloha feed foryou -n 5
  aloha feed local
  aloha feed photos --scope global
  aloha feed shorts
  aloha feed tag nextcloud
  aloha feed list "Close friends"
  aloha feed --json | jq -r '.[].url'`,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, acct, err := app.Client(ctx)
			if err != nil {
				return err
			}
			src, err := ResolveFeed(ctx, app, acct, args, scope)
			if err != nil {
				return err
			}
			if src.AlohaOnly && !acct.Info.IsAloha {
				return errUnsupported(src.Title)
			}
			q := lo.query(src.Query)
			want := lo.limit
			fetch := lo.limit
			if src.Filter != nil && !acct.Info.IsAloha {
				fetch = lo.limit * 4
			}
			page, err := fetchList[api.Status](ctx, c, src.Path, q, fetch, lo.all)
			if err != nil {
				return err
			}
			items, raws := page.Items, page.Raw
			if src.Filter != nil {
				var fi []api.Status
				var fr []json.RawMessage
				for i := range items {
					if src.Filter(&items[i]) && (lo.all || len(fi) < want) {
						fi = append(fi, items[i])
						fr = append(fr, raws[i])
					}
				}
				items, raws = fi, fr
			}
			return app.printStatuses(src.Title, items, raws, page.Next, "feed "+strings.Join(args, " "), src.Context)
		},
	}
	lo.add(cmd)
	cmd.Flags().StringVar(&scope, "scope", "my", scopeUsage)
	cmd.ValidArgsFunction = completeFirst("my", "foryou", "local", "global", "photos", "videos", "shorts", "tag", "list", "bluesky", "link")
	completeScope(cmd)
	return cmd
}

// printStatuses prints a list of posts and remembers them for @N. Posts that
// the viewer's filters hide in context are left out; "" applies no filters.
// --json always prints what the server sent, with its "filtered" field.
func (a *App) printStatuses(title string, items []api.Status, raws []json.RawMessage, next, again, context string) error {
	last := ""
	if len(items) > 0 {
		last = string(items[len(items)-1].ID)
	}
	hidden := 0
	if !a.Flags.JSON && !a.Flags.Expand {
		var shown []api.Status
		for i := range items {
			if items[i].HiddenIn(context) {
				hidden++
				continue
			}
			shown = append(shown, items[i])
		}
		items = shown
	}
	ids := make([]string, len(items))
	for i := range items {
		ids[i] = string(items[i].Shown().ID)
	}
	a.remember("status", ids)
	if a.Flags.JSON {
		return a.printRaw(raws)
	}
	t := a.Theme()
	if a.OutIsTTY() && title != "" {
		a.Printf("%s\n\n", t.Heading.Render(title))
	}
	if len(items) == 0 && hidden == 0 {
		a.Info("Nothing here yet.")
		return nil
	}
	for i := range items {
		a.Printf("%s\n", t.Status(&items[i], render.StatusOpts{Index: i + 1, Expand: a.Flags.Expand, Images: a.Images, Filter: context}))
	}
	a.infoHidden(hidden)
	if next != "" && a.OutIsTTY() && last != "" {
		a.Info("%s", t.Faint.Render(fmt.Sprintf("Older: aloha %s --max %s  ·  act on a post with @N, e.g. aloha favorite @1", strings.TrimSpace(again), last)))
	}
	return nil
}

// infoHidden says how many posts the viewer's filters left out.
func (a *App) infoHidden(n int) {
	if n > 0 {
		a.Info("%s", a.Theme().Faint.Render(plural(int64(n), "post")+" hidden by your filters; --expand shows them"))
	}
}

func newShowCmd(app *App) *cobra.Command {
	var noThread bool
	cmd := &cobra.Command{
		Use:   "show POST",
		Short: "Show a post with its thread",
		Example: `  aloha show @2
  aloha show 110512345678901234
  aloha show https://cloud.example.com/@maya/110512345678901234`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return app.showThread(cmd.Context(), args[0], !noThread, true)
		},
	}
	cmd.Flags().BoolVar(&noThread, "no-thread", false, "only the post itself")
	return cmd
}

func newThreadCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "thread POST",
		Short: "Show the replies to a post as a tree",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return app.showThread(cmd.Context(), args[0], true, false)
		},
	}
}

func (a *App) showThread(ctx context.Context, ref string, withContext, withAncestors bool) error {
	c, _, err := a.Client(ctx)
	if err != nil {
		return err
	}
	id, err := a.StatusID(ctx, ref)
	if err != nil {
		return err
	}
	var st api.Status
	r, err := c.Get(ctx, "/api/v1/statuses/"+url.PathEscape(id), nil, &st)
	if err != nil {
		return err
	}
	var tc api.Context
	var rawCtx json.RawMessage
	if withContext {
		rc, err := c.Get(ctx, "/api/v1/statuses/"+url.PathEscape(id)+"/context", nil, &tc)
		if err != nil {
			return err
		}
		rawCtx = rc.Body
	}
	if a.Flags.JSON {
		if !withContext {
			return a.PrintJSON(r.Body)
		}
		return a.PrintJSON(map[string]json.RawMessage{"status": r.Body, "context": rawCtx})
	}
	t := a.Theme()
	var ids []string
	n := 0
	opts := func() render.StatusOpts {
		n++
		return render.StatusOpts{Index: n, Expand: a.Flags.Expand, Images: a.Images, Footnotes: true, Filter: api.FilterThread}
	}
	hidden := 0
	hide := func(s *api.Status) bool {
		if a.Flags.Expand || !s.HiddenIn(api.FilterThread) {
			return false
		}
		hidden++
		return true
	}
	if withAncestors {
		for i := range tc.Ancestors {
			if hide(&tc.Ancestors[i]) {
				continue
			}
			o := opts()
			o.NoCounts = true
			ids = append(ids, string(tc.Ancestors[i].ID))
			a.Printf("%s", t.Status(&tc.Ancestors[i], o))
			a.Printf("%s\n", t.Faint.Render("     "+t.Sym("│", "|")))
		}
	}
	// the post that was asked for is shown whatever the filters say
	o := opts()
	o.Filter = ""
	ids = append(ids, string(st.Shown().ID))
	a.Printf("%s\n", t.Status(&st, o))
	// replies as a tree: depth from the in_reply_to chain
	depth := map[api.ID]int{st.Shown().ID: 0}
	for i := range tc.Descendants {
		d := tc.Descendants[i]
		pd, ok := depth[d.InReplyToID]
		if !ok {
			pd = 0
		}
		depth[d.ID] = pd + 1
		if hide(&d) {
			continue
		}
		o := opts()
		ind := (pd) * 3
		if ind > 18 {
			ind = 18
		}
		o.Indent = ind + 2
		ids = append(ids, string(d.ID))
		a.Printf("%s\n", t.Status(&d, o))
	}
	if len(tc.Descendants) == 0 && withContext && !withAncestors {
		a.Info("No replies yet.")
	}
	a.infoHidden(hidden)
	a.remember("status", ids)
	return nil
}

func newOpenCmd(app *App) *cobra.Command {
	var media bool
	cmd := &cobra.Command{
		Use:   "open POST|ACCOUNT|URL",
		Short: "Open a post, profile or link in the browser (--media: its pictures and videos in the system viewer)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			ref := args[0]
			if (strings.HasPrefix(ref, "https://") || strings.HasPrefix(ref, "http://")) && !media {
				return app.open(ref)
			}
			if strings.HasPrefix(ref, "@") && !isIndexRef(ref) {
				ac, err := app.AccountID(ctx, ref)
				if err != nil {
					return err
				}
				return app.open(ac.URL)
			}
			c, _, err := app.Client(ctx)
			if err != nil {
				return err
			}
			id, err := app.StatusID(ctx, ref)
			if err != nil {
				return err
			}
			var st api.Status
			if _, err := c.Get(ctx, "/api/v1/statuses/"+url.PathEscape(id), nil, &st); err != nil {
				return err
			}
			sh := st.Shown()
			if media {
				if len(sh.MediaAttachments) == 0 {
					return &ExitError{Code: ExitNotFound, Err: fmt.Errorf("that post has no pictures or videos")}
				}
				for _, m := range sh.MediaAttachments {
					u := m.URL
					if u == "" {
						u = m.RemoteURL
					}
					if err := app.open(u); err != nil {
						return err
					}
				}
				return nil
			}
			u := sh.URL
			if u == "" {
				u = sh.URI
			}
			return app.open(u)
		},
	}
	cmd.Flags().BoolVarP(&media, "media", "m", false, "open the post's pictures and videos")
	return cmd
}

func isIndexRef(s string) bool {
	if len(s) < 2 || s[0] != '@' {
		return false
	}
	for _, r := range s[1:] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func (a *App) open(u string) error {
	if u == "" {
		return &ExitError{Code: ExitNotFound, Err: fmt.Errorf("there is no address to open")}
	}
	if err := openURL(u); err != nil {
		a.Printf("%s\n", u)
		return nil
	}
	a.Info("Opened %s", u)
	return nil
}
