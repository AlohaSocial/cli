// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/render"
	"github.com/alohasocial/cli/internal/store"
	"github.com/alohasocial/cli/internal/stream"
)

func init() {
	register(GroupActive, newWatchCmd)
}

func newWatchCmd(app *App) *cobra.Command {
	var interval time.Duration
	var noStream bool
	var scope string
	cmd := &cobra.Command{
		Use:   "watch [my|local|global|photos|videos|shorts|activities|tag TAG|list NAME]",
		Short: "Follow a feed or your Activities live, until Ctrl-C",
		Long: `Print new posts (or Activities) as they arrive, until you press Ctrl-C.

It uses the server's live stream when there is one and otherwise checks
every 30 seconds; Photos, Videos and Shorts are always checked that way.
After a lost connection it keeps trying, and shows what was posted in the
meantime. With --json every event is one line of JSON (NDJSON):
{"event":"update","payload":{…post…}}, "notification", "delete",
"status.update", and "error" lines when a check failed.`,
		Example: `  aloha watch
  aloha watch activities
  aloha watch tag nextcloud
  aloha watch local --json | jq -r 'select(.event=="update") | .payload.url'`,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, acct, err := app.Client(ctx)
			if err != nil {
				return err
			}
			src, title, err := watchSource(cmd, app, acct, args, scope)
			if err != nil {
				return err
			}
			t := app.Theme()
			events, err := stream.Open(ctx, c, acct.Info, src, stream.Options{
				PollInterval: interval,
				NoStreaming:  noStream,
				Info: func(s string) {
					app.Info("%s", t.Faint.Render(s))
				},
			})
			if err != nil {
				return usageErr("%v", err)
			}
			if !app.Flags.JSON {
				app.Info("%s", t.Heading.Render("Watching "+title)+t.Faint.Render(" · Ctrl-C to stop"))
			}
			filter := api.FilterPublic
			switch src.Kind {
			case stream.Home, stream.List:
				filter = api.FilterHome
			case stream.Feed:
				filter = feedContext(src.Path)
			case stream.Notifications:
				filter = api.FilterNotifications
			}
			for ev := range events {
				if app.Flags.JSON {
					if _, err := app.Out.Write(append(app.termJSON(ev.NDJSON()), '\n')); err != nil {
						return err
					}
					continue
				}
				if !app.Flags.Expand && (ev.Status.HiddenIn(filter) || ev.Notification != nil && ev.Notification.Status.HiddenIn(filter)) {
					continue
				}
				switch {
				case ev.Event == "error":
					app.Warn("%s", Explain(ev.Err))
				case ev.Status != nil:
					o := render.StatusOpts{Expand: app.Flags.Expand, Images: app.Images, Filter: filter}
					if ev.Event == "status.update" {
						app.Printf("%s\n", t.Faint.Render("     (edited)"))
					}
					app.Printf("%s\n", t.Status(ev.Status, o))
				case ev.Notification != nil:
					app.Printf("%s\n", t.Notification(ev.Notification, 0, render.StatusOpts{Expand: app.Flags.Expand, Images: app.Images, Filter: filter}))
				case ev.Event == "delete":
					// a post vanished; nothing on screen to take back
				}
			}
			if err := ctx.Err(); err != nil {
				return nil // Ctrl-C ends watching normally
			}
			return nil
		},
	}
	cmd.Flags().DurationVar(&interval, "interval", 30*time.Second, "how often to check when there is no live stream")
	cmd.Flags().BoolVar(&noStream, "poll", false, "do not use the live stream; check every --interval")
	cmd.Flags().StringVar(&scope, "scope", "my", scopeUsage)
	cmd.ValidArgsFunction = completeFirst("my", "local", "global", "photos", "videos", "shorts", "activities", "tag", "list")
	completeScope(cmd)
	return cmd
}

func watchSource(cmd *cobra.Command, app *App, acct *store.Account, args []string, scope string) (stream.Source, string, error) {
	kind := "my"
	if len(args) > 0 {
		kind = strings.ToLower(args[0])
	}
	need := func() error {
		if len(args) < 2 {
			return usageErr("`aloha watch %s` needs a name", kind)
		}
		return nil
	}
	switch kind {
	case "my", "home", "following":
		return stream.Source{Kind: stream.Home}, "My Feed", nil
	case "local":
		return stream.Source{Kind: stream.Local}, "Local", nil
	case "global", "federated":
		return stream.Source{Kind: stream.Public}, "Global", nil
	case "photos", "videos", "shorts":
		fs, err := ResolveFeed(cmd.Context(), app, acct, args, scope)
		if err != nil {
			return stream.Source{}, "", err
		}
		return stream.Source{Kind: stream.Feed, Path: fs.Path, Query: fs.Query, Filter: fs.Filter}, fs.Title, nil
	case "activities", "notifications", "activity":
		return stream.Source{Kind: stream.Notifications}, "Activities", nil
	case "tag", "hashtag":
		if err := need(); err != nil {
			return stream.Source{}, "", err
		}
		tag := strings.TrimPrefix(args[1], "#")
		return stream.Source{Kind: stream.Hashtag, Tag: tag}, "#" + tag, nil
	case "list":
		if err := need(); err != nil {
			return stream.Source{}, "", err
		}
		id, title, err := app.listID(cmd.Context(), strings.Join(args[1:], " "))
		if err != nil {
			return stream.Source{}, "", err
		}
		return stream.Source{Kind: stream.List, List: id}, "List · " + title, nil
	}
	if strings.HasPrefix(kind, "#") {
		tag := strings.TrimPrefix(kind, "#")
		return stream.Source{Kind: stream.Hashtag, Tag: tag}, "#" + tag, nil
	}
	return stream.Source{}, "", usageErr("unknown feed %q: use my, local, global, photos, videos, shorts, activities, tag TAG or list NAME", kind)
}
