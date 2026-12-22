// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/render"
)

func init() {
	register(GroupProfile, newListsCmd)
	register(GroupProfile, newTagsCmd)
}

func newListsCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "lists",
		Aliases: []string{"list"},
		Short:   "Make and manage lists of accounts (read one with `aloha feed list NAME`)",
	}
	cmd.AddCommand(&cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "Your lists",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := app.Client(cmd.Context())
			if err != nil {
				return err
			}
			var lists []api.List
			r, err := c.Get(cmd.Context(), "/api/v1/lists", nil, &lists)
			if err != nil {
				return err
			}
			if app.Flags.JSON {
				return app.PrintJSON(r.Body)
			}
			if len(lists) == 0 {
				app.Info("No lists yet. Make one with `aloha lists create NAME`.")
				return nil
			}
			t := app.Theme()
			for _, l := range lists {
				extra := ""
				if l.Exclusive {
					extra = " · hidden from My Feed"
				}
				app.Printf("%s  %s%s\n", t.Bold.Render(render.CleanLine(l.Title)), t.Faint.Render("id "+string(l.ID)), t.Faint.Render(extra))
			}
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "show LIST",
		Short: "The accounts in a list",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, _, err := app.Client(ctx)
			if err != nil {
				return err
			}
			id, title, err := app.listID(ctx, strings.Join(args, " "))
			if err != nil {
				return err
			}
			page, err := fetchList[api.Account](ctx, c, "/api/v1/lists/"+url.PathEscape(id)+"/accounts", nil, 0, true)
			if err != nil {
				return err
			}
			return app.printAccounts("List · "+title, page.Items, page.Raw, "")
		},
	})
	var exclusive bool
	var replies string
	create := &cobra.Command{
		Use:   "create NAME",
		Short: "Make a new list",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := app.Client(cmd.Context())
			if err != nil {
				return err
			}
			body := map[string]any{"title": strings.Join(args, " "), "replies_policy": replies, "exclusive": exclusive}
			var l api.List
			r, err := c.Post(cmd.Context(), "/api/v1/lists", body, &l)
			if err != nil {
				return err
			}
			if app.Flags.JSON {
				return app.PrintJSON(r.Body)
			}
			app.Printf("Made the list %s (id %s). Add people with `aloha lists add %q @someone`.\n", app.Theme().Bold.Render(render.CleanLine(l.Title)), l.ID, l.Title)
			return nil
		},
	}
	create.Flags().BoolVar(&exclusive, "exclusive", false, "keep the list's posts out of My Feed")
	create.Flags().StringVar(&replies, "replies", "list", "which replies to show: followed, list or none")
	cmd.AddCommand(create)
	cmd.AddCommand(&cobra.Command{
		Use:   "rename LIST NEW-NAME",
		Short: "Rename a list",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, _, err := app.Client(ctx)
			if err != nil {
				return err
			}
			id, _, err := app.listID(ctx, args[0])
			if err != nil {
				return err
			}
			r, err := c.Send(ctx, http.MethodPut, "/api/v1/lists/"+url.PathEscape(id), map[string]any{"title": args[1]}, nil)
			if err != nil {
				return err
			}
			if app.Flags.JSON {
				return app.PrintJSON(r.Body)
			}
			app.Printf("Renamed to %s.\n", args[1])
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "delete LIST",
		Short: "Delete a list (the accounts in it are not touched)",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, _, err := app.Client(ctx)
			if err != nil {
				return err
			}
			id, title, err := app.listID(ctx, strings.Join(args, " "))
			if err != nil {
				return err
			}
			if err := app.confirm(fmt.Sprintf("Delete the list %q?", title)); err != nil {
				return err
			}
			if _, err := c.Send(ctx, http.MethodDelete, "/api/v1/lists/"+url.PathEscape(id), nil, nil); err != nil {
				return err
			}
			app.Printf("Deleted the list %s.\n", title)
			return nil
		},
	})
	for _, op := range []struct{ use, method, short, done string }{
		{"add", http.MethodPost, "Add accounts to a list (you have to follow them)", "Added"},
		{"remove", http.MethodDelete, "Take accounts off a list", "Removed"},
	} {
		op := op
		cmd.AddCommand(&cobra.Command{
			Use:   op.use + " LIST ACCOUNT...",
			Short: op.short,
			Args:  cobra.MinimumNArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				ctx := cmd.Context()
				c, _, err := app.Client(ctx)
				if err != nil {
					return err
				}
				id, title, err := app.listID(ctx, args[0])
				if err != nil {
					return err
				}
				var ids []string
				var names []string
				for _, ref := range args[1:] {
					ac, err := app.AccountID(ctx, ref)
					if err != nil {
						return err
					}
					ids = append(ids, string(ac.ID))
					names = append(names, "@"+ac.Acct)
				}
				if _, err := c.Do(ctx, api.Request{Method: op.method, Path: "/api/v1/lists/" + url.PathEscape(id) + "/accounts",
					JSON: map[string]any{"account_ids": ids}}); err != nil {
					return err
				}
				app.Printf("%s %s %s %s.\n", op.done, strings.Join(names, ", "), map[string]string{"add": "to", "remove": "from"}[op.use], title)
				return nil
			},
		})
	}
	return cmd
}

func newTagsCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "tags",
		Aliases: []string{"hashtags"},
		Short:   "Hashtags you follow (read one with `aloha feed tag TAG`)",
	}
	var lo listOpts
	followed := &cobra.Command{
		Use:     "followed",
		Aliases: []string{"list", "ls"},
		Short:   "The hashtags you follow",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := app.Client(cmd.Context())
			if err != nil {
				return err
			}
			page, err := fetchList[api.Tag](cmd.Context(), c, "/api/v1/followed_tags", nil, lo.limit, lo.all)
			if err != nil {
				return err
			}
			if app.Flags.JSON {
				return app.printRaw(page.Raw)
			}
			if len(page.Items) == 0 {
				app.Info("You follow no hashtags yet. Try `aloha tags follow photography`.")
				return nil
			}
			t := app.Theme()
			for _, tg := range page.Items {
				app.Printf("%s%s\n", t.Tag.Render("#"+render.CleanLine(tg.Name)), t.Faint.Render(tagUse(&tg)))
			}
			return nil
		},
	}
	lo.add(followed)
	cmd.AddCommand(followed)
	for _, op := range []struct{ use, path, short, done string }{
		{"follow", "follow", "Follow hashtags: their posts show up in My Feed", "Following"},
		{"unfollow", "unfollow", "Stop following hashtags", "No longer following"},
	} {
		op := op
		cmd.AddCommand(&cobra.Command{
			Use:   op.use + " TAG...",
			Short: op.short,
			Args:  cobra.MinimumNArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				c, _, err := app.Client(cmd.Context())
				if err != nil {
					return err
				}
				var raws []json.RawMessage
				for _, tag := range args {
					tag = strings.TrimPrefix(tag, "#")
					r, err := c.Post(cmd.Context(), "/api/v1/tags/"+url.PathEscape(tag)+"/"+op.path, nil, nil)
					if err != nil {
						return fmt.Errorf("#%s: %w", tag, err)
					}
					raws = append(raws, r.Body)
					if !app.Flags.JSON {
						app.Printf("%s %s\n", op.done, app.Theme().Tag.Render("#"+tag))
					}
				}
				if app.Flags.JSON {
					return app.printRaw(raws)
				}
				return nil
			},
		})
	}
	return cmd
}

// tagUse is " · N posts this week" from a tag's history, or "".
func tagUse(t *api.Tag) string {
	total := 0
	for _, h := range t.History {
		var n int
		fmt.Sscanf(h.Uses, "%d", &n)
		total += n
	}
	if total == 0 {
		return ""
	}
	return fmt.Sprintf(" · %d posts this week", total)
}
