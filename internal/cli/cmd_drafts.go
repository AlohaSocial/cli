// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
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
		Short:   "Posts you have not sent yet: list, edit, post, delete, sync",
		Long: `Posts you have not sent yet. Make one with ` + "`aloha post --draft`" + `; the start
of its id is enough to name it.

Drafts are kept on this machine. ` + "`aloha drafts connect`" + ` keeps them in your
Nextcloud as well, so that they are the same here, on the web and in the apps.`,
	}
	var all bool
	list := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List drafts, newest first",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			account := ""
			c, acct, clientErr := app.Client(ctx)
			if !all {
				if clientErr != nil {
					return clientErr
				}
				account = acct.Name
				app.syncDrafts(ctx, account)
			} else if cfg, err := app.Config(); err == nil {
				for _, n := range cfg.Names() {
					app.syncDrafts(ctx, n)
				}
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
			if clientErr == nil && acct.Info.IsAloha && c.Nextcloud == nil && !acct.DraftSyncOff {
				defer app.Info("Drafts are only on this machine; `aloha drafts connect` shares them with your other devices.")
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
				if n := len(d.ThreadSegments); n > 0 {
					head += t.Faint.Render(fmt.Sprintf(" · thread of %d", n+1))
				}
				if n := d.Attachments(); n > 0 {
					head += t.Faint.Render(" · " + plural(int64(n), "attachment"))
				}
				if len(d.PollOptions) > 0 {
					head += t.Faint.Render(" · poll")
				}
				if !d.ScheduleAt.IsZero() {
					head += t.Faint.Render(" · for " + d.ScheduleAt.Local().Format("Mon Jan 2 2006, 15:04"))
				}
				if d.ConflictCopy {
					head += t.Faint.Render(" · older version, changed on two devices")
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
			ctx := cmd.Context()
			d, err := app.findDraft(ctx, args[0])
			if err != nil {
				return err
			}
			foot := scissors + "\n# Editing draft " + d.ID + " of " + d.Account + ". Save and quit to keep it.\n"
			if n := len(d.ThreadSegments); n > 0 {
				foot += fmt.Sprintf("# It is the first post of a thread; the %s after it stay as they are.\n", plural(int64(n), "post"))
			}
			text, err := app.Editor(d.Text, foot, "draft.md")
			if err != nil {
				return err
			}
			if text == strings.TrimSpace(d.Text) {
				app.Info("No change.")
				return nil
			}
			// Other words are another post: with the old key the server would
			// answer with one that an earlier attempt has left there.
			d.Text, d.IdempotencyKey = text, store.NewID()
			err = store.UpdateDraft(app.Paths.State, d, d.UpdatedAt)
			if errors.Is(err, store.ErrDraftChanged) {
				d.ID, d.OldID, d.IdempotencyKey, d.ConflictCopy = "", "", "", true
				err = store.SaveDraft(app.Paths.State, d)
				if err == nil {
					app.Info("The draft was changed elsewhere while you were writing. Your version is kept beside it.")
				}
			}
			if err != nil {
				fmt.Fprintf(app.Err, "Your text could not be saved. Here it is:\n\n%s\n\n", render.Clean(text))
				return err
			}
			app.Printf("Draft %s saved.\n", d.ID)
			app.syncDrafts(ctx, d.Account)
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
			c, acct, err := app.Client(ctx)
			if err != nil {
				return err
			}
			d, err := app.findDraft(ctx, args[0])
			if err != nil {
				return err
			}
			if d.Account != "" && d.Account != acct.Name {
				return usageErr("draft %s belongs to %s; pass --account %s", d.ID, d.Account, d.Account)
			}
			in, err := draftInput(d)
			if err != nil {
				return err
			}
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
			if keep {
				// posted again, it is to be another post
				d.IdempotencyKey = store.NewID()
				err = store.UpdateDraft(app.Paths.State, d, d.UpdatedAt)
			} else {
				err = store.RemoveDraft(app.Paths.State, d.ID, d.UpdatedAt)
			}
			if errors.Is(err, store.ErrDraftChanged) {
				app.Warn("posted, but the draft was changed meanwhile, so it is still there")
			} else if err != nil {
				app.Warn("posted, but the draft could not be updated: %v", err)
			}
			err = app.printPosted(raw, st, sched)
			app.syncDrafts(ctx, d.Account)
			return err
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
			ctx := cmd.Context()
			var ds []*store.Draft
			for i, id := range args {
				d, err := store.LoadDraft(app.Paths.State, id)
				if i == 0 || err != nil {
					d, err = app.findDraft(ctx, id)
				}
				if err != nil {
					return err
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
			synced := map[string]bool{}
			for _, d := range ds {
				if !synced[d.Account] {
					synced[d.Account] = true
					app.syncDrafts(ctx, d.Account)
				}
			}
			return nil
		},
	})
	cmd.AddCommand(alohaOnly(newDraftsConnectCmd(app)), alohaOnly(newDraftsSyncCmd(app)))
	return cmd
}

// draftInput is the post a draft becomes. A draft with something that this
// client cannot post is refused: half of what was written must not go out.
func draftInput(d *store.Draft) (*PostInput, error) {
	refuse := func(why string) (*PostInput, error) {
		return nil, &ExitError{Code: ExitRefused, Err: fmt.Errorf("draft %s %s; post it from the web or from an app", draftRef(d.ID), why)}
	}
	var o struct { // see package drafts for the names
		ThreadPosition, ThreadIndex                                                          int
		PollHideTotals, MarksAsAIGenerated                                                   bool
		QuotePolicy, ReplyPolicy, PostAs, PlaceID, PlaceName, PlaceCountry, CardBackgroundID string
		VideoTitle, VideoCategory, VideoLicence                                              string
	}
	if b, err := json.Marshal(d.OtherFields); err != nil || json.Unmarshal(b, &o) != nil {
		return refuse("has something this version cannot read")
	}
	switch {
	case len(d.ThreadSegments) > 0:
		return refuse(fmt.Sprintf("is a thread of %d posts, which this client cannot send as one", len(d.ThreadSegments)+1))
	case o.ThreadPosition > 0 || o.ThreadIndex > 0:
		return refuse("is the rest of a thread that another device has begun to send")
	case d.AttachmentsElsewhere > 0:
		return refuse("has " + plural(int64(d.AttachmentsElsewhere), "attachment") + " that are only on the device it was written on")
	case o.CardBackgroundID != "":
		return refuse("is to be a picture card, which this client cannot draw")
	case !slices.Contains([]string{"", "public", "unlisted", "private", "direct"}, d.Visibility):
		return refuse("is for an audience this version does not know")
	}
	text := d.Text
	if o.MarksAsAIGenerated {
		text = markAsAI(text)
	}
	extra := map[string]any{}
	for k, v := range map[string]string{"quote_approval_policy": o.QuotePolicy, "reply_policy": o.ReplyPolicy, "post_as": o.PostAs,
		"place_id": o.PlaceID, "video_title": o.VideoTitle, "video_category": o.VideoCategory, "video_licence": o.VideoLicence} {
		if v != "" {
			extra[k] = v
		}
	}
	if o.PlaceID == "" && o.PlaceName != "" {
		extra["place_name"], extra["place_country"] = o.PlaceName, o.PlaceCountry
	}
	if len(d.PollOptions) > 0 && d.PollSeconds <= 0 {
		d.PollSeconds = 24 * 60 * 60 // what every client takes when the draft does not say
	}
	return &PostInput{
		Text: text, SpoilerText: d.SpoilerText, Visibility: d.Visibility,
		InReplyTo: d.InReplyToID, Quote: d.QuoteID, Media: d.Media, Alt: d.Alt,
		Language: d.Language, Sensitive: d.Sensitive,
		FromFiles: d.FromFiles, MediaIDs: d.MediaIDs, PollOptions: d.PollOptions,
		PollExpires: time.Duration(d.PollSeconds) * time.Second, PollMulti: d.PollMulti,
		ScheduleAt: d.ScheduleAt, IdempotencyKey: d.IdempotencyKey, PollHideTotals: o.PollHideTotals, Extra: extra,
	}, nil
}

// markAsAI adds the hashtag by which the server knows a post made with AI,
// unless the text has one already.
func markAsAI(text string) string {
	for _, w := range strings.Fields(strings.ToLower(text)) {
		if slices.Contains([]string{"#aigenerated", "#madewithai", "#ai", "#genai"}, w) {
			return text
		}
	}
	return strings.TrimSpace(strings.TrimSpace(text) + "\n\n#AIgenerated")
}

// newDraft is the opposite of draftInput: everything a post can carry.
func newDraft(account string, in *PostInput) *store.Draft {
	return &store.Draft{
		Account: account, Text: in.Text, SpoilerText: in.SpoilerText, Visibility: in.Visibility,
		InReplyToID: in.InReplyTo, QuoteID: in.Quote, Media: absPaths(in.Media), Alt: in.Alt,
		Language: in.Language, Sensitive: in.Sensitive,
		FromFiles: in.FromFiles, MediaIDs: in.MediaIDs, PollOptions: in.PollOptions,
		PollSeconds: int(in.PollExpires.Seconds()), PollMulti: in.PollMulti, ScheduleAt: in.ScheduleAt,
		IdempotencyKey: in.IdempotencyKey,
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
