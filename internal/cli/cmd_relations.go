// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"encoding/json"
	"fmt"
	"net/url"
	"time"

	"github.com/spf13/cobra"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/render"
)

func init() {
	for _, r := range relationActions {
		r := r
		register(GroupProfile, func(app *App) *cobra.Command { return newRelationCmd(app, r) })
	}
}

type relationAction struct {
	use, path, short, done string
	confirm                bool
}

var relationActions = []relationAction{
	{"follow", "follow", "Follow accounts", "Following", false},
	{"unfollow", "unfollow", "Stop following accounts", "No longer following", false},
	{"block", "block", "Block accounts: they cannot see or reach you", "Blocked", true},
	{"unblock", "unblock", "Unblock accounts", "Unblocked", false},
	{"mute", "mute", "Mute accounts: hide their posts without telling them", "Muted", false},
	{"unmute", "unmute", "Unmute accounts", "Unmuted", false},
}

// muteSeconds turns a --duration into the seconds the mute route takes (0 = until lifted).
func muteSeconds(s string) (int, error) {
	if s == "" || s == "0" || s == "forever" {
		return 0, nil
	}
	d, err := parseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("--duration %q: use 30m, 6h, 7d …", s)
	}
	if d < time.Minute {
		return 0, fmt.Errorf("--duration %q is too short", s)
	}
	return int(d.Seconds()), nil
}

func newRelationCmd(app *App, r relationAction) *cobra.Command {
	var duration string
	var notifications, reblogs bool
	cmd := &cobra.Command{
		Use:     r.use + " ACCOUNT...",
		Short:   r.short,
		Example: fmt.Sprintf("  aloha %s @maya@cloud.example.com\n  aloha %s @2 @5", r.use, r.use),
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, _, err := app.Client(ctx)
			if err != nil {
				return err
			}
			body := map[string]any{}
			switch r.use {
			case "mute":
				secs, err := muteSeconds(duration)
				if err != nil {
					return usageErr("%v", err)
				}
				body["duration"] = secs
				body["notifications"] = notifications
			case "follow":
				if cmd.Flags().Changed("boosts") {
					body["reblogs"] = reblogs
				}
			}
			var raws []json.RawMessage
			for _, ref := range args {
				ac, err := app.AccountID(ctx, ref)
				if err != nil {
					return err
				}
				if r.confirm {
					if err := app.confirm(fmt.Sprintf("%s @%s?", r.done[:len(r.done)-2], ac.Acct)); err != nil {
						return err
					}
				}
				var rel api.Relationship
				var b any
				if len(body) > 0 {
					b = body
				}
				resp, err := c.Post(ctx, "/api/v1/accounts/"+url.PathEscape(string(ac.ID))+"/"+r.path, b, &rel)
				if err != nil {
					return fmt.Errorf("%s: %w", ref, err)
				}
				raws = append(raws, resp.Body)
				if app.Flags.JSON {
					continue
				}
				done := r.done
				if r.use == "follow" && rel.Requested && !rel.Following {
					done = "Follow request sent to"
				}
				extra := ""
				if r.use == "mute" && duration != "" && duration != "0" {
					extra = " for " + duration
				}
				app.Printf("%s %s%s\n", done, app.Theme().Bold.Render("@"+render.CleanLine(ac.Acct)), extra)
			}
			if app.Flags.JSON {
				if len(raws) == 1 {
					return app.PrintJSON(raws[0])
				}
				return app.printRaw(raws)
			}
			return nil
		},
	}
	switch r.use {
	case "mute":
		cmd.Flags().StringVar(&duration, "duration", "", "lift the mute after this long (30m, 6h, 7d); default: until you unmute")
		cmd.Flags().BoolVar(&notifications, "notifications", true, "also hide their notifications")
	case "follow":
		cmd.Flags().BoolVar(&reblogs, "boosts", true, "show their boosts in My Feed")
	}
	return cmd
}
