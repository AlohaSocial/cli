// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/render"
)

func init() {
	register(GroupProfile, newCollectionsCmd)
	register(GroupProfile, newStatisticsCmd)
	register(GroupProfile, newMemoriesCmd)
	register(GroupProfile, newBackupCmd)
	register(GroupProfile, newExportCmd)
	register(GroupProfile, newAppsCmd)
}

// collectionID finds one of the viewer's collections by id or title.
func (a *App) collectionID(cmd *cobra.Command, ref string) (*api.Collection, error) {
	c, _, err := a.Client(cmd.Context())
	if err != nil {
		return nil, err
	}
	var cols []api.Collection
	if _, err := c.Get(cmd.Context(), "/api/v1/collections", nil, &cols); err != nil {
		return nil, err
	}
	for i := range cols {
		if string(cols[i].ID) == ref || strings.EqualFold(cols[i].Title, ref) {
			return &cols[i], nil
		}
	}
	return nil, &ExitError{Code: ExitNotFound, Err: fmt.Errorf("no collection %q (see `aloha collections list`)", ref)}
}

func collectionCount(c *api.Collection) int64 {
	if c.Size > 0 {
		return int64(c.Size)
	}
	if c.ItemsCount > 0 {
		return int64(c.ItemsCount)
	}
	return int64(c.PostCount)
}

// listCollections prints the viewer's collections (accountID "") or another account's.
func (a *App) listCollections(cmd *cobra.Command, accountID, name string) error {
	c, acct, err := a.Client(cmd.Context())
	if err != nil {
		return err
	}
	path := "/api/v1/collections"
	if accountID != "" && accountID != acct.UserID {
		path = "/api/v1/accounts/" + url.PathEscape(accountID) + "/collections"
	}
	var cols []api.Collection
	r, err := c.Get(cmd.Context(), path, nil, &cols)
	if err != nil {
		return err
	}
	if a.Flags.JSON {
		return a.PrintJSON(r.Body)
	}
	t := a.Theme()
	if a.OutIsTTY() && name != "" {
		a.Printf("%s\n\n", t.Heading.Render(name+" · Collections"))
	}
	if len(cols) == 0 {
		a.Info("No collections yet.")
		return nil
	}
	for _, col := range cols {
		meta := []string{"id " + string(col.ID), plural(collectionCount(&col), "post")}
		if col.Visibility == "followers" {
			meta = append(meta, "followers only")
		}
		a.Printf("%s  %s\n", t.Bold.Render(render.CleanLine(col.Title)), t.Faint.Render(strings.Join(meta, " · ")))
		if d := render.CleanLine(col.Description); d != "" {
			a.Printf("     %s\n", t.Muted.Render(d))
		}
	}
	return nil
}

func newCollectionsCmd(app *App) *cobra.Command {
	cmd := alohaOnly(&cobra.Command{
		Use:     "collections",
		Aliases: []string{"collection"},
		Short:   "Collections: your own posts gathered under a title",
	})
	cmd.AddCommand(&cobra.Command{
		Use: "list", Aliases: []string{"ls"}, Short: "Your collections", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error { return app.listCollections(cmd, "", "") },
	})
	var lo listOpts
	show := &cobra.Command{
		Use: "show COLLECTION", Short: "The posts in a collection", Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := app.Client(cmd.Context())
			if err != nil {
				return err
			}
			col, err := app.collectionID(cmd, strings.Join(args, " "))
			if err != nil {
				return err
			}
			// paged by offset, not Link
			var items []api.Status
			var raws []json.RawMessage
			for off := 0; ; off += 40 {
				var page []json.RawMessage
				if _, err := c.Get(cmd.Context(), "/api/v1/collections/"+url.PathEscape(string(col.ID))+"/items",
					url.Values{"limit": {"40"}, "offset": {strconv.Itoa(off)}}, &page); err != nil {
					return err
				}
				for _, p := range page {
					var st api.Status
					if api.Unmarshal(p, &st) == nil {
						items = append(items, st)
						raws = append(raws, p)
					}
				}
				if len(page) < 40 || (!lo.all && len(items) >= lo.limit) {
					break
				}
			}
			if !lo.all && len(items) > lo.limit {
				items, raws = items[:lo.limit], raws[:lo.limit]
			}
			return app.printStatuses("Collection · "+col.Title, items, raws, "", "", "")
		},
	}
	show.Flags().IntVarP(&lo.limit, "limit", "n", 40, "how many posts to show")
	show.Flags().BoolVar(&lo.all, "all", false, "show every post")
	cmd.AddCommand(show)
	var desc string
	var followersOnly bool
	create := &cobra.Command{
		Use: "create TITLE", Short: "Make a collection", Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := app.Client(cmd.Context())
			if err != nil {
				return err
			}
			vis := "public"
			if followersOnly {
				vis = "followers"
			}
			var col api.Collection
			r, err := c.Post(cmd.Context(), "/api/v1/collections", map[string]any{"title": strings.Join(args, " "), "description": desc, "visibility": vis}, &col)
			if err != nil {
				return err
			}
			if app.Flags.JSON {
				return app.PrintJSON(r.Body)
			}
			app.Printf("Made the collection %s (id %s). Add posts with `aloha collections add %s @N`.\n", app.Theme().Bold.Render(render.CleanLine(col.Title)), col.ID, col.ID)
			return nil
		},
	}
	create.Flags().StringVar(&desc, "description", "", "a line about the collection")
	create.Flags().BoolVar(&followersOnly, "followers-only", false, "only your followers can see it")
	cmd.AddCommand(create)
	cmd.AddCommand(&cobra.Command{
		Use: "delete COLLECTION", Short: "Delete a collection (the posts stay)", Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := app.Client(cmd.Context())
			if err != nil {
				return err
			}
			col, err := app.collectionID(cmd, strings.Join(args, " "))
			if err != nil {
				return err
			}
			if err := app.confirm(fmt.Sprintf("Delete the collection %q? The posts stay.", render.CleanLine(col.Title))); err != nil {
				return err
			}
			if _, err := c.Send(cmd.Context(), http.MethodDelete, "/api/v1/collections/"+url.PathEscape(string(col.ID)), nil, nil); err != nil {
				return err
			}
			app.Printf("Deleted.\n")
			return nil
		},
	})
	for _, op := range []struct{ use, short, done string }{
		{"add", "Add your own posts to a collection", "Added to"},
		{"remove", "Take posts out of a collection", "Removed from"},
	} {
		op := op
		cmd.AddCommand(&cobra.Command{
			Use: op.use + " COLLECTION POST...", Short: op.short, Args: cobra.MinimumNArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				ctx := cmd.Context()
				c, _, err := app.Client(ctx)
				if err != nil {
					return err
				}
				col, err := app.collectionID(cmd, args[0])
				if err != nil {
					return err
				}
				base := "/api/v1/collections/" + url.PathEscape(string(col.ID)) + "/items"
				for _, ref := range args[1:] {
					id, err := app.StatusID(ctx, ref)
					if err != nil {
						return err
					}
					if op.use == "add" {
						_, err = c.Post(ctx, base, map[string]any{"status_id": id}, nil)
					} else {
						_, err = c.Send(ctx, http.MethodDelete, base+"/"+url.PathEscape(id), nil, nil)
					}
					if err != nil {
						return fmt.Errorf("%s: %w", ref, err)
					}
				}
				app.Printf("%s %s.\n", op.done, app.Theme().Bold.Render(render.CleanLine(col.Title)))
				return nil
			},
		})
	}
	return cmd
}

func newStatisticsCmd(app *App) *cobra.Command {
	var days int
	var export, out string
	var fresh bool
	cmd := alohaOnly(&cobra.Command{
		Use:     "statistics",
		Aliases: []string{"stats"},
		Short:   "How your posts are doing: reach, favorites, boosts, best times",
		Example: "  aloha statistics\n  aloha statistics --days 90\n  aloha statistics --export csv -o stats.csv",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, _, err := app.Client(ctx)
			if err != nil {
				return err
			}
			switch days {
			case 0, 30, 90, 365:
			default:
				return usageErr("--days must be 0 (all), 30, 90 or 365")
			}
			q := url.Values{"days": {strconv.Itoa(days)}}
			if export != "" {
				if export != "csv" && export != "json" {
					return usageErr("--export must be csv or json")
				}
				q.Set("format", export)
				r, err := c.Get(ctx, "/api/v1/statistics/export", q, nil)
				if err != nil {
					return err
				}
				return app.writeOut(out, r.Body)
			}
			if fresh {
				q.Set("fresh", "true")
			}
			var s map[string]any
			r, err := c.Get(ctx, "/api/v1/statistics", q, &s)
			if err != nil {
				return err
			}
			if app.Flags.JSON {
				return app.PrintJSON(r.Body)
			}
			app.printStatistics(s, days)
			return nil
		},
	})
	cmd.Flags().IntVar(&days, "days", 30, "the window: 30, 90, 365 or 0 for everything")
	cmd.Flags().StringVar(&export, "export", "", "write the figures as csv or json")
	cmd.Flags().StringVarP(&out, "output", "o", "", "file to write the export to (default: stdout)")
	cmd.Flags().BoolVar(&fresh, "fresh", false, "count again instead of using the 15-minute cache")
	return cmd
}

// num reads a number at a path in a decoded JSON object.
func num(m map[string]any, path ...string) float64 {
	var cur any = m
	for _, p := range path {
		mm, ok := cur.(map[string]any)
		if !ok {
			return 0
		}
		cur = mm[p]
	}
	switch v := cur.(type) {
	case float64:
		return v
	case string:
		f, _ := strconv.ParseFloat(v, 64)
		return f
	}
	return 0
}

func (a *App) printStatistics(s map[string]any, days int) {
	t := a.Theme()
	window := "all time"
	if days > 0 {
		window = fmt.Sprintf("the last %d days", days)
	}
	a.Printf("%s %s\n\n", t.Heading.Render("Statistics"), t.Faint.Render("· "+window))
	row := func(label string, value string) {
		a.Printf("  %-22s %s\n", t.Muted.Render(label), value)
	}
	cnt := func(f float64) string { return render.Count(int64(f)) }
	row("Posts", fmt.Sprintf("%s  %s", t.Bold.Render(cnt(num(s, "posts", "total"))),
		t.Faint.Render(fmt.Sprintf("%s originals · %s replies · %s boosts", cnt(num(s, "posts", "originals")), cnt(num(s, "posts", "replies")), cnt(num(s, "posts", "boosts"))))))
	row("Favorites", t.Accent.Render(cnt(num(s, "engagement", "likes"))))
	row("Boosts", cnt(num(s, "engagement", "boosts")))
	row("Replies", cnt(num(s, "engagement", "replies")))
	if q := num(s, "engagement", "quotes"); q > 0 {
		row("Quotes", cnt(q))
	}
	row("Per post", fmt.Sprintf("%.1f interactions", num(s, "rates", "per_post")))
	if per, ok := s["periods"].(map[string]any); ok {
		if ch, ok := per["change"].(map[string]any); ok {
			if v, ok := ch["interactions"].(float64); ok {
				arrow := t.Good.Render(fmt.Sprintf("▲ %.0f%%", v))
				if v < 0 {
					arrow = t.Bad.Render(fmt.Sprintf("▼ %.0f%%", -v))
				}
				row("Compared with before", arrow+t.Faint.Render(" interactions"))
			}
		}
		if cur, ok := per["current"].(map[string]any); ok {
			row("Estimated reach", cnt(num(cur, "reach")))
		}
	}
	if bh, ok := s["best_hour"].(map[string]any); ok {
		if h, ok := bh["hour"].(float64); ok {
			row("Best time to post", fmt.Sprintf("%02d:00", int(h))+t.Faint.Render(fmt.Sprintf(" (%.1f interactions on average)", num(bh, "average"))))
		}
	}
	if m, ok := s["media"].(map[string]any); ok && num(m, "images") > 0 {
		row("Pictures described", fmt.Sprintf("%.0f%%", num(m, "described_share"))+t.Faint.Render(fmt.Sprintf(" (%s of %s)", cnt(num(m, "described")), cnt(num(m, "images")))))
	}
	if tags, ok := s["hashtags"].([]any); ok && len(tags) > 0 {
		var names []string
		for i, tg := range tags {
			if i == 5 {
				break
			}
			switch v := tg.(type) {
			case map[string]any:
				name, _ := v["name"].(string)
				if name == "" {
					name, _ = v["tag"].(string)
				}
				if name != "" {
					names = append(names, t.Tag.Render("#"+strings.TrimPrefix(render.CleanLine(name), "#")))
				}
			case string:
				names = append(names, t.Tag.Render("#"+strings.TrimPrefix(render.CleanLine(v), "#")))
			}
		}
		if len(names) > 0 {
			row("Top hashtags", strings.Join(names, " "))
		}
	}
	if best, ok := s["best"].([]any); ok && len(best) > 0 {
		a.Printf("\n  %s\n", t.Bold.Render("Most-answered posts"))
		for i, b := range best {
			m, ok := b.(map[string]any)
			if !ok {
				continue
			}
			ex, _ := m["excerpt"].(string)
			ex = render.CleanLine(ex)
			if r := []rune(ex); len(r) > 60 {
				ex = string(r[:59]) + "…"
			}
			a.Printf("  %d. %s %s\n", i+1, ex, t.Faint.Render(fmt.Sprintf("♥ %s  ↻ %s  ↩ %s",
				cnt(num(m, "likes")), cnt(num(m, "boosts")), cnt(num(m, "replies")))))
		}
	}
	if w, ok := s["window"].(map[string]any); ok {
		if c, _ := w["cached"].(bool); c {
			a.Info("\n%s", t.Faint.Render("Counted up to 15 minutes ago; --fresh counts again."))
		}
	}
}

// writeOut writes data to path, or stdout when path is "" or "-".
func (a *App) writeOut(path string, data []byte) error {
	if path == "" || path == "-" {
		return a.writeRaw(data)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return err
	}
	a.Info("Wrote %s (%s).", path, render.Bytes(int64(len(data))))
	return nil
}

func newMemoriesCmd(app *App) *cobra.Command {
	return alohaOnly(&cobra.Command{
		Use:   "memories",
		Short: "On this day: your posts from this date in earlier years",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := app.Client(cmd.Context())
			if err != nil {
				return err
			}
			var raws []json.RawMessage
			if _, err := c.Get(cmd.Context(), "/api/v1/memories/on_this_day", nil, &raws); err != nil {
				return err
			}
			var items []api.Status
			for _, r := range raws {
				var st api.Status
				if api.Unmarshal(r, &st) == nil {
					items = append(items, st)
				}
			}
			if len(items) == 0 && !app.Flags.JSON {
				app.Info("Nothing from this day in earlier years.")
				return nil
			}
			return app.printStatuses("On this day · "+time.Now().Format("January 2"), items, raws, "", "", "")
		},
	})
}

type backupState struct {
	Enabled      bool    `json:"enabled"`
	Frequency    string  `json:"frequency"`
	Folder       string  `json:"folder"`
	Keep         int     `json:"keep"`
	LastBackupAt *string `json:"last_backup_at"`
	LastError    *string `json:"last_error"`
	NextBackupAt *string `json:"next_backup_at"`
	Running      bool    `json:"running"`
}

func (a *App) printBackup(r *api.Response) error {
	if a.Flags.JSON {
		return a.PrintJSON(r.Body)
	}
	var b backupState
	if err := r.Decode(&b); err != nil {
		return err
	}
	t := a.Theme()
	state := t.Faint.Render("off")
	if b.Enabled {
		state = t.Good.Render("on") + ", " + b.Frequency
	}
	a.Printf("Automatic backup: %s\n", state)
	a.Printf("Folder:           %s %s\n", render.CleanLine(b.Folder), t.Faint.Render(fmt.Sprintf("(in your Files, keeps %d)", b.Keep)))
	when := func(s *string) string {
		if s == nil || *s == "" {
			return "never"
		}
		if tm, err := time.Parse(time.RFC3339, *s); err == nil {
			return tm.Local().Format("Mon Jan 2 15:04")
		}
		return *s
	}
	a.Printf("Last backup:      %s\n", when(b.LastBackupAt))
	if b.Enabled {
		a.Printf("Next backup:      %s\n", when(b.NextBackupAt))
	}
	if b.Running {
		a.Printf("%s\n", t.Accent.Render("A backup is running now."))
	}
	if b.LastError != nil && *b.LastError != "" {
		a.Printf("%s\n", t.Bad.Render("Last error: "+render.CleanLine(*b.LastError)))
	}
	return nil
}

func newBackupCmd(app *App) *cobra.Command {
	cmd := alohaOnly(&cobra.Command{
		Use:   "backup",
		Short: "Backups of your account into your Files",
	})
	cmd.AddCommand(&cobra.Command{
		Use: "status", Short: "Whether backups are on and when the last one ran", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := app.Client(cmd.Context())
			if err != nil {
				return err
			}
			r, err := c.Get(cmd.Context(), "/api/v1/social/backup", nil, nil)
			if err != nil {
				return err
			}
			return app.printBackup(r)
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use: "run", Short: "Make a backup now", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := app.Client(cmd.Context())
			if err != nil {
				return err
			}
			r, err := c.Post(cmd.Context(), "/api/v1/social/backup/run", nil, nil)
			if err != nil {
				return err
			}
			if !app.Flags.JSON {
				app.Printf("Backup started. It is written to your Files in the background.\n\n")
			}
			return app.printBackup(r)
		},
	})
	var freq string
	set := &cobra.Command{
		Use: "set on|off", Short: "Turn automatic backups on or off", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := app.Client(cmd.Context())
			if err != nil {
				return err
			}
			body := map[string]any{}
			switch args[0] {
			case "on":
				body["enabled"] = true
			case "off":
				body["enabled"] = false
			default:
				return usageErr("use on or off")
			}
			if cmd.Flags().Changed("frequency") {
				body["frequency"] = freq
			}
			r, err := c.Send(cmd.Context(), http.MethodPatch, "/api/v1/social/backup", body, nil)
			if err != nil {
				return err
			}
			return app.printBackup(r)
		},
	}
	set.Flags().StringVar(&freq, "frequency", "weekly", "daily or weekly")
	cmd.AddCommand(set)
	return cmd
}

var exportKinds = []string{"following", "followers", "blocks", "mutes", "lists", "bookmarks", "domain_blocks"}

func newExportCmd(app *App) *cobra.Command {
	var out string
	cmd := alohaOnly(&cobra.Command{
		Use:       "export " + strings.Join(exportKinds, "|"),
		Short:     "Export one of your lists as CSV, the way other servers import it",
		Example:   "  aloha export following -o following_accounts.csv\n  aloha export bookmarks",
		Args:      cobra.ExactArgs(1),
		ValidArgs: exportKinds,
		RunE: func(cmd *cobra.Command, args []string) error {
			kind := strings.ReplaceAll(args[0], "-", "_")
			ok := false
			for _, k := range exportKinds {
				if k == kind {
					ok = true
				}
			}
			if !ok {
				return usageErr("export what? %s", strings.Join(exportKinds, ", "))
			}
			c, _, err := app.Client(cmd.Context())
			if err != nil {
				return err
			}
			r, err := c.Do(cmd.Context(), api.Request{Method: http.MethodGet, Path: "/api/v1/migration/export/" + kind, Header: http.Header{"Accept": {"text/csv"}}})
			if err != nil {
				return err
			}
			return app.writeOut(out, r.Body)
		},
	})
	cmd.Flags().StringVarP(&out, "output", "o", "", "file to write (default: stdout)")
	return cmd
}

type authorizedApp struct {
	ID         api.ID   `json:"id"`
	Name       string   `json:"name"`
	Website    string   `json:"website"`
	Scopes     []string `json:"scopes"`
	CreatedAt  flexTime `json:"created_at"`
	LastUsedAt flexTime `json:"last_used_at"`
	ExpiresAt  flexTime `json:"expires_at"`
	SignedIn   bool     `json:"signed_in"`
}

func newAppsCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "apps",
		Short: "Apps signed in to your account, and signing one out",
	}
	cmd.AddCommand(&cobra.Command{
		Use: "list", Aliases: []string{"ls"}, Short: "Apps that can use your account", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := app.Client(cmd.Context())
			if err != nil {
				return err
			}
			var apps []authorizedApp
			r, err := c.Get(cmd.Context(), "/api/v1/authorized_apps", nil, &apps)
			if err != nil {
				return err
			}
			if app.Flags.JSON {
				return app.PrintJSON(r.Body)
			}
			sort.SliceStable(apps, func(i, j int) bool { return apps[i].LastUsedAt.After(apps[j].LastUsedAt.Time) })
			t := app.Theme()
			for _, ap := range apps {
				used := "never used"
				if !ap.LastUsedAt.IsZero() {
					used = "used " + render.AgoWords(ap.LastUsedAt.Time)
					if render.Ago(ap.LastUsedAt.Time) == "now" {
						used = "in use now"
					}
				}
				if !ap.ExpiresAt.IsZero() {
					used += " · signed out on " + ap.ExpiresAt.Local().Format("Jan 2, 2006") + " at the latest"
				}
				app.Printf("%s  %s\n     %s\n", t.Bold.Render(render.CleanLine(ap.Name)), t.Faint.Render("id "+string(ap.ID)+" · "+used),
					t.Muted.Render(render.CleanLine(strings.Join(ap.Scopes, " "))))
			}
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use: "revoke ID", Short: "Sign an app out (another app needs the web page or a Nextcloud sign-in)", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := app.Client(cmd.Context())
			if err != nil {
				return err
			}
			if err := app.confirm("Sign app " + args[0] + " out of your account?"); err != nil {
				return err
			}
			_, err = c.Send(cmd.Context(), http.MethodDelete, "/api/v1/authorized_apps/"+url.PathEscape(args[0]), nil, nil)
			if api.IsStatus(err, http.StatusForbidden) {
				return &ExitError{Code: ExitRefused, Err: fmt.Errorf("an app may only sign itself out with its token; sign other apps out in the web settings (Settings › Apps), or use `aloha logout` for this one")}
			}
			if err != nil {
				return err
			}
			app.Printf("Signed out.\n")
			return nil
		},
	})
	return cmd
}

// plural is "1 post" / "3 posts".
func plural(n int64, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return render.Count(n) + " " + word + "s"
}

// flexTime reads a time sent as Unix seconds or as RFC 3339 text.
type flexTime struct{ time.Time }

// UnmarshalJSON accepts a number, a string or null.
func (f *flexTime) UnmarshalJSON(b []byte) error {
	var n float64
	if err := json.Unmarshal(b, &n); err == nil {
		if n > 0 {
			f.Time = time.Unix(int64(n), 0)
		}
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil || s == "" {
		return nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		f.Time = t
	} else if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
		f.Time = time.Unix(n, 0)
	}
	return nil
}
