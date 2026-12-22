// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/render"
	"github.com/alohasocial/cli/internal/store"
)

func init() {
	register(GroupWrite, newDraftsCmd)
	register(GroupWrite, newScheduledCmd)
}

func newDraftsCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "drafts",
		Aliases: []string{"draft"},
		Short:   "Posts kept on this machine: list, edit, post, delete",
		Long: `Drafts are kept on this machine, like in the other Aloha apps (they are
not synced). Make one with ` + "`aloha post --draft`" + `; an id prefix is enough
to name it.`,
	}
	var all bool
	list := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List drafts, newest first",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			account := ""
			if !all {
				_, acct, err := app.Client(cmd.Context())
				if err != nil {
					return err
				}
				account = acct.Name
			}
			ds, err := store.Drafts(app.Paths.State, account)
			if err != nil {
				return err
			}
			if app.Flags.JSON {
				if ds == nil {
					ds = []*store.Draft{}
				}
				return app.PrintJSON(ds)
			}
			if len(ds) == 0 {
				app.Info("No drafts. Keep one with `aloha post --draft \"…\"`.")
				return nil
			}
			t := app.Theme()
			for _, d := range ds {
				head := t.Bold.Render(d.ID) + " " + t.Faint.Render("· "+render.Ago(d.UpdatedAt))
				if all {
					head += t.Faint.Render(" · " + d.Account)
				}
				if d.InReplyToID != "" {
					head += t.Faint.Render(" · reply")
				}
				if n := len(d.Media) + len(d.FromFiles) + len(d.MediaIDs); n > 0 {
					head += t.Faint.Render(" · " + plural(int64(n), "attachment"))
				}
				if len(d.PollOptions) > 0 {
					head += t.Faint.Render(" · poll")
				}
				if !d.ScheduleAt.IsZero() {
					head += t.Faint.Render(" · for " + d.ScheduleAt.Local().Format("Mon Jan 2 2006, 15:04"))
				}
				app.Printf("%s\n", head)
				txt := strings.Join(strings.Fields(d.Text), " ")
				if r := []rune(txt); len(r) > 160 {
					txt = string(r[:159]) + "…"
				}
				if d.SpoilerText != "" {
					app.Printf("%s", t.Wrap(t.Warn.Render(t.Sym("⚠ ", "CW: ")+render.CleanLine(d.SpoilerText)), t.Width-4, "    "))
				}
				app.Printf("%s\n", t.Wrap(render.Clean(txt), t.Width-4, "    "))
			}
			return nil
		},
	}
	list.Flags().BoolVar(&all, "all", false, "drafts of every account on this machine")
	cmd.AddCommand(list)
	cmd.RunE = list.RunE

	cmd.AddCommand(&cobra.Command{
		Use:   "edit DRAFT",
		Short: "Edit a draft in your editor",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			d, err := store.LoadDraft(app.Paths.State, args[0])
			if err != nil {
				return &ExitError{Code: ExitNotFound, Err: err}
			}
			text, err := app.Editor(d.Text, scissors+"\n# Editing draft "+d.ID+" of "+d.Account+". Save and quit to keep it.\n", "draft.md")
			if err != nil {
				return err
			}
			if text == strings.TrimSpace(d.Text) {
				app.Info("No change.")
				return nil
			}
			d.Text = text
			if err := store.SaveDraft(app.Paths.State, d); err != nil {
				return err
			}
			app.Printf("Draft %s saved.\n", d.ID)
			return nil
		},
	})

	var keep, now bool
	post := &cobra.Command{
		Use:   "post DRAFT",
		Short: "Publish a draft (and delete it here)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			d, err := store.LoadDraft(app.Paths.State, args[0])
			if err != nil {
				return &ExitError{Code: ExitNotFound, Err: err}
			}
			c, acct, err := app.Client(ctx)
			if err != nil {
				return err
			}
			if d.Account != "" && d.Account != acct.Name {
				return usageErr("draft %s belongs to %s; pass --account %s", d.ID, d.Account, d.Account)
			}
			in := draftInput(d)
			if n, max := postLength(in.Text, in.SpoilerText), acct.Info.MaxCharacters; max > 0 && n > max {
				return &ExitError{Code: ExitRefused, Err: fmt.Errorf("the draft has %d characters; this server takes %d", n, max)}
			}
			if now {
				in.ScheduleAt = time.Time{}
			}
			if !in.ScheduleAt.IsZero() && time.Until(in.ScheduleAt) < 5*time.Minute {
				return usageErr("draft %s was to be published at %s; pass --now to post it right away", d.ID, in.ScheduleAt.Local().Format("Mon Jan 2 2006, 15:04"))
			}
			raw, st, sched, err := app.SendPost(ctx, c, in)
			if err != nil {
				return err
			}
			if !keep {
				if err := store.DeleteDraft(app.Paths.State, d.ID); err != nil {
					app.Warn("posted, but the draft could not be deleted: %v", err)
				}
			}
			return app.printPosted(raw, st, sched)
		},
	}
	post.Flags().BoolVar(&now, "now", false, "post it now, even if the draft has a time to be published")
	post.Flags().BoolVar(&keep, "keep", false, "keep the draft after posting")
	cmd.AddCommand(post)

	cmd.AddCommand(&cobra.Command{
		Use:     "delete DRAFT...",
		Aliases: []string{"rm"},
		Short:   "Delete drafts",
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var ds []*store.Draft
			for _, id := range args {
				d, err := store.LoadDraft(app.Paths.State, id)
				if err != nil {
					return &ExitError{Code: ExitNotFound, Err: err}
				}
				ds = append(ds, d)
			}
			q := fmt.Sprintf("Delete draft %s?", ds[0].ID)
			if len(ds) > 1 {
				q = fmt.Sprintf("Delete %d drafts?", len(ds))
			}
			if err := app.confirm(q); err != nil {
				return err
			}
			for _, d := range ds {
				if err := store.DeleteDraft(app.Paths.State, d.ID); err != nil {
					return err
				}
				app.Printf("Deleted draft %s.\n", d.ID)
			}
			return nil
		},
	})
	return cmd
}

func draftInput(d *store.Draft) *PostInput {
	return &PostInput{
		Text: d.Text, SpoilerText: d.SpoilerText, Visibility: d.Visibility,
		InReplyTo: d.InReplyToID, Quote: d.QuoteID, Media: d.Media, Alt: d.Alt,
		Language: d.Language, Sensitive: d.Sensitive,
		FromFiles: d.FromFiles, MediaIDs: d.MediaIDs, PollOptions: d.PollOptions,
		PollExpires: time.Duration(d.PollSeconds) * time.Second, PollMulti: d.PollMulti,
		ScheduleAt: d.ScheduleAt,
	}
}

// newDraft is the opposite of draftInput: everything a post can carry.
func newDraft(account string, in *PostInput) *store.Draft {
	return &store.Draft{
		Account: account, Text: in.Text, SpoilerText: in.SpoilerText, Visibility: in.Visibility,
		InReplyToID: in.InReplyTo, QuoteID: in.Quote, Media: absPaths(in.Media), Alt: in.Alt,
		Language: in.Language, Sensitive: in.Sensitive,
		FromFiles: in.FromFiles, MediaIDs: in.MediaIDs, PollOptions: in.PollOptions,
		PollSeconds: int(in.PollExpires.Seconds()), PollMulti: in.PollMulti, ScheduleAt: in.ScheduleAt,
	}
}

func newScheduledCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "scheduled",
		Aliases: []string{"schedule"},
		Short:   "Posts waiting to go out: list, move, cancel",
		Long:    "Posts made with `aloha post --schedule`. @N names an item of the last `aloha scheduled list`.",
	}
	var lo listOpts
	list := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List scheduled posts, soonest first",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, _, err := app.Client(ctx)
			if err != nil {
				return err
			}
			page, err := fetchList[api.ScheduledStatus](ctx, c, "/api/v1/scheduled_statuses", lo.query(nil), lo.limit, lo.all)
			if err != nil {
				return err
			}
			ids := make([]string, len(page.Items))
			kinds := make([]string, len(page.Items))
			for i := range page.Items {
				ids[i], kinds[i] = string(page.Items[i].ID), "scheduled"
			}
			app.rememberMixed(ids, kinds)
			if app.Flags.JSON {
				return app.printRaw(page.Raw)
			}
			if len(page.Items) == 0 {
				app.Info("Nothing scheduled. Schedule a post with `aloha post --schedule \"2026-12-24 09:00\" \"…\"`.")
				return nil
			}
			t := app.Theme()
			for i, s := range page.Items {
				when := s.ScheduledAt.Local().Format("Mon Jan 2 2006, 15:04")
				head := t.Index.Render(fmt.Sprintf("%-5s", fmt.Sprintf("@%d", i+1))) + t.Bold.Render(when) +
					t.Faint.Render(fmt.Sprintf(" · %s · id %s", render.Until(s.ScheduledAt), s.ID))
				if v := s.Params.Visibility; v != "" && v != "public" {
					head += t.Faint.Render(" · " + v)
				}
				if len(s.MediaAttachments) > 0 {
					head += t.Faint.Render(fmt.Sprintf(" · %d attachments", len(s.MediaAttachments)))
				}
				app.Printf("%s\n", head)
				app.Printf("%s\n", t.Wrap(render.Clean(s.Params.Text), t.Width-5, "     "))
			}
			return nil
		},
	}
	lo.add(list)
	cmd.AddCommand(list)
	cmd.RunE = list.RunE
	cmd.Flags().AddFlagSet(list.Flags())

	var at string
	edit := &cobra.Command{
		Use:     "edit SCHEDULED --at TIME",
		Aliases: []string{"move"},
		Short:   "Move a scheduled post to another time",
		Example: `  aloha scheduled edit @1 --at "2026-12-24 18:00"
  aloha scheduled edit 42 --at 2h`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			if at == "" {
				return usageErr("when? pass --at \"2026-12-24 18:00\" (or a duration like 2h)")
			}
			when, err := parseWhen(at)
			if err != nil {
				return usageErr("--at: %v", err)
			}
			if time.Until(when) < 5*time.Minute {
				return usageErr("--at must be at least 5 minutes from now")
			}
			c, _, err := app.Client(ctx)
			if err != nil {
				return err
			}
			id, err := app.scheduledID(ctx, args[0])
			if err != nil {
				return err
			}
			var s api.ScheduledStatus
			r, err := c.Send(ctx, http.MethodPut, "/api/v1/scheduled_statuses/"+url.PathEscape(id),
				map[string]any{"scheduled_at": when.UTC().Format(time.RFC3339)}, &s)
			if err != nil {
				return err
			}
			if app.Flags.JSON {
				return app.PrintJSON(r.Body)
			}
			app.Printf("Moved to %s.\n", s.ScheduledAt.Local().Format("Mon Jan 2 2006, 15:04"))
			return nil
		},
	}
	edit.Flags().StringVar(&at, "at", "", `new time: "2026-12-24 18:00" (local), RFC 3339, or a duration from now (2h, 3d)`)
	cmd.AddCommand(edit)

	cmd.AddCommand(&cobra.Command{
		Use:     "cancel SCHEDULED...",
		Aliases: []string{"delete", "rm"},
		Short:   "Cancel scheduled posts",
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, _, err := app.Client(ctx)
			if err != nil {
				return err
			}
			var ids []string
			for _, ref := range args {
				id, err := app.scheduledID(ctx, ref)
				if err != nil {
					return err
				}
				ids = append(ids, id)
			}
			q := "Cancel the scheduled post?"
			if len(ids) > 1 {
				q = fmt.Sprintf("Cancel %d scheduled posts?", len(ids))
			}
			if err := app.confirm(q); err != nil {
				return err
			}
			for _, id := range ids {
				if _, err := c.Send(ctx, http.MethodDelete, "/api/v1/scheduled_statuses/"+url.PathEscape(id), nil, nil); err != nil {
					return err
				}
				app.Printf("Cancelled %s.\n", id)
			}
			return nil
		},
	})
	return cmd
}

func (a *App) scheduledID(ctx context.Context, ref string) (string, error) {
	if id, ok, err := a.listingRef(ctx, ref, "scheduled"); ok {
		return id, err
	}
	if ref == "" || strings.ContainsAny(ref, " /") {
		return "", usageErr("%q is not a scheduled post id or @N", ref)
	}
	return ref, nil
}
