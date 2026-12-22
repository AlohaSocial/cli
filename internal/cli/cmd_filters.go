// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/render"
)

func init() { register(GroupProfile, newFiltersCmd) }

var filterContexts = []string{"home", "notifications", "public", "thread", "account"}

// parseContexts reads --context "home,public"; "all" means every context.
func parseContexts(s string) ([]string, error) {
	if s == "" || s == "all" {
		return filterContexts, nil
	}
	var out []string
	for _, c := range strings.Split(s, ",") {
		c = strings.TrimSpace(strings.ToLower(c))
		switch c {
		case "feed", "my":
			c = "home"
		case "activities":
			c = "notifications"
		case "threads":
			c = "thread"
		case "profiles":
			c = "account"
		}
		ok := false
		for _, k := range filterContexts {
			if c == k {
				ok = true
			}
		}
		if !ok {
			return nil, fmt.Errorf("unknown context %q: use %s or all", c, strings.Join(filterContexts, ", "))
		}
		out = append(out, c)
	}
	return out, nil
}

func newFiltersCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "filters",
		Aliases: []string{"filter"},
		Short:   "Keyword filters: hide or warn about posts with certain words",
	}
	cmd.AddCommand(&cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "Your keyword filters",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := app.Client(cmd.Context())
			if err != nil {
				return err
			}
			var fs []api.Filter
			r, err := c.Get(cmd.Context(), "/api/v2/filters", nil, &fs)
			if err != nil {
				return err
			}
			if app.Flags.JSON {
				return app.PrintJSON(r.Body)
			}
			if len(fs) == 0 {
				app.Info("No filters. Add one with `aloha filters add TITLE --keyword WORD`.")
				return nil
			}
			t := app.Theme()
			for _, f := range fs {
				var kws []string
				for _, k := range f.Keywords {
					kw := k.Keyword
					if k.WholeWord {
						kw = `"` + kw + `"`
					}
					kws = append(kws, kw)
				}
				meta := []string{"id " + string(f.ID), f.FilterAction, strings.Join(f.Context, ",")}
				if f.ExpiresAt != nil {
					meta = append(meta, "ends "+render.Until(*f.ExpiresAt))
				}
				app.Printf("%s  %s\n     %s\n", t.Bold.Render(render.CleanLine(f.Title)), t.Faint.Render(strings.Join(meta, " · ")), render.CleanLine(strings.Join(kws, ", ")))
			}
			return nil
		},
	})

	var keywords, removeKw []string
	var ctxs, action, expires, title string
	var partial bool
	build := func(cmd *cobra.Command, create bool, existing *api.Filter) (map[string]any, error) {
		body := map[string]any{}
		if create || cmd.Flags().Changed("title") {
			body["title"] = title
		}
		if create || cmd.Flags().Changed("context") {
			cs, err := parseContexts(ctxs)
			if err != nil {
				return nil, usageErr("%v", err)
			}
			body["context"] = cs
		}
		if create || cmd.Flags().Changed("action") {
			switch action {
			case "warn", "hide", "blur":
			default:
				return nil, usageErr("--action must be warn, hide or blur")
			}
			body["filter_action"] = action
		}
		if cmd.Flags().Changed("expires") {
			if expires == "" || expires == "never" {
				body["expires_in"] = ""
			} else {
				d, err := parseDuration(expires)
				if err != nil {
					return nil, usageErr("--expires: %v", err)
				}
				body["expires_in"] = int(d.Seconds())
			}
		}
		var attrs []map[string]any
		for _, k := range keywords {
			attrs = append(attrs, map[string]any{"keyword": k, "whole_word": !partial})
		}
		if existing != nil {
			for _, rm := range removeKw {
				found := false
				for _, k := range existing.Keywords {
					if strings.EqualFold(k.Keyword, rm) {
						attrs = append(attrs, map[string]any{"id": string(k.ID), "_destroy": true})
						found = true
					}
				}
				if !found {
					return nil, usageErr("the filter has no keyword %q", rm)
				}
			}
		}
		if len(attrs) > 0 {
			body["keywords_attributes"] = attrs
		}
		return body, nil
	}

	add := &cobra.Command{
		Use:     "add TITLE",
		Short:   "Add a filter",
		Example: `  aloha filters add "No spoilers" --keyword "season finale" --keyword spoiler --action warn --expires 7d`,
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			title = strings.Join(args, " ")
			if len(keywords) == 0 {
				return usageErr("give at least one --keyword")
			}
			c, _, err := app.Client(cmd.Context())
			if err != nil {
				return err
			}
			body, err := build(cmd, true, nil)
			if err != nil {
				return err
			}
			var f api.Filter
			r, err := c.Post(cmd.Context(), "/api/v2/filters", body, &f)
			if err != nil {
				return err
			}
			if app.Flags.JSON {
				return app.PrintJSON(r.Body)
			}
			app.Printf("Added the filter %s (id %s).\n", app.Theme().Bold.Render(render.CleanLine(f.Title)), f.ID)
			return nil
		},
	}
	edit := &cobra.Command{
		Use:     "edit ID",
		Short:   "Change a filter",
		Example: `  aloha filters edit 3 --keyword finale --remove-keyword spoiler --action hide`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := app.Client(cmd.Context())
			if err != nil {
				return err
			}
			var cur api.Filter
			if _, err := c.Get(cmd.Context(), "/api/v2/filters/"+url.PathEscape(args[0]), nil, &cur); err != nil {
				return err
			}
			body, err := build(cmd, false, &cur)
			if err != nil {
				return err
			}
			if len(body) == 0 {
				return usageErr("nothing to change")
			}
			r, err := c.Send(cmd.Context(), http.MethodPut, "/api/v2/filters/"+url.PathEscape(args[0]), body, nil)
			if err != nil {
				return err
			}
			if app.Flags.JSON {
				return app.PrintJSON(r.Body)
			}
			app.Printf("Updated the filter %s.\n", render.CleanLine(cur.Title))
			return nil
		},
	}
	for _, c := range []*cobra.Command{add, edit} {
		f := c.Flags()
		f.StringArrayVarP(&keywords, "keyword", "k", nil, "a word or phrase to filter (repeatable)")
		f.BoolVar(&partial, "partial", false, "also match inside longer words")
		f.StringVar(&ctxs, "context", "all", "where it applies: home, notifications, public, thread, account (comma-separated) or all")
		f.StringVar(&action, "action", "warn", "warn (show behind a warning), hide, or blur (media only)")
		f.StringVar(&expires, "expires", "", "end the filter after this long (1h, 7d); never by default")
	}
	edit.Flags().StringVar(&title, "title", "", "new title")
	edit.Flags().StringArrayVar(&removeKw, "remove-keyword", nil, "drop a keyword (repeatable)")
	cmd.AddCommand(add, edit)
	cmd.AddCommand(&cobra.Command{
		Use:   "delete ID",
		Short: "Delete a filter",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := app.Client(cmd.Context())
			if err != nil {
				return err
			}
			if err := app.confirm("Delete filter " + args[0] + "?"); err != nil {
				return err
			}
			if _, err := c.Send(cmd.Context(), http.MethodDelete, "/api/v2/filters/"+url.PathEscape(args[0]), nil, nil); err != nil {
				return err
			}
			app.Printf("Deleted.\n")
			return nil
		},
	})
	return cmd
}
