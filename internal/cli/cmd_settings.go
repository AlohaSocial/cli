// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alohasocial/cli/internal/api"
)

func init() { register(GroupProfile, newSettingsCmd) }

// settingKeys are what `aloha settings set` understands.
var settingKeys = map[string]string{
	"visibility":     "default audience of new posts: public, unlisted, followers or direct",
	"sensitive":      "mark your media as sensitive by default: true or false",
	"language":       "default language of new posts (ISO 639-1, e.g. de)",
	"expand-media":   "media others marked sensitive: show_all, default (blurred) or hide_all; \"\" follows the server",
	"locked":         "approve new followers by hand: true or false",
	"discoverable":   "list your account in directories and suggestions: true or false",
	"break-reminder": "minutes before the apps suggest a break (0 or off = never), Aloha only",
}

// breakMinutes reads "45", "off", "0".
func breakMinutes(s string) (int, error) {
	if s == "off" || s == "never" {
		return 0, nil
	}
	n, err := strconv.Atoi(strings.TrimSuffix(s, "m"))
	if err != nil || n < 0 || n > 1440 {
		return 0, fmt.Errorf("break reminder: give minutes from 0 to 1440, or off")
	}
	return n, nil
}

func parseBool(s string) (bool, error) {
	switch strings.ToLower(s) {
	case "true", "yes", "on", "1":
		return true, nil
	case "false", "no", "off", "0":
		return false, nil
	}
	return false, fmt.Errorf("%q is not true or false", s)
}

func newSettingsCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "settings",
		Short: "Show and change your account settings",
	}
	cmd.AddCommand(&cobra.Command{
		Use: "show", Short: "Your posting and reading settings", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, acct, err := app.Client(ctx)
			if err != nil {
				return err
			}
			var prefs map[string]any
			r, err := c.Get(ctx, "/api/v1/preferences", nil, &prefs)
			if err != nil {
				return err
			}
			var me api.Account
			if _, err := c.Get(ctx, "/api/v1/accounts/verify_credentials", nil, &me); err != nil {
				return err
			}
			var br struct {
				Minutes *int `json:"minutes"`
			}
			if acct.Info.IsAloha {
				if _, err := c.Get(ctx, "/api/v1/social/break_reminder", nil, &br); err != nil {
					br.Minutes = nil
				}
			}
			if app.Flags.JSON {
				return app.PrintJSON(r.Body)
			}
			t := app.Theme()
			row := func(k, v string) { app.Printf("  %-16s %s\n", t.Muted.Render(k), v) }
			str := func(k string) string {
				v, ok := prefs[k]
				if !ok || v == nil || v == "" {
					return t.Faint.Render("not set")
				}
				return fmt.Sprint(v)
			}
			app.Printf("%s\n", t.Heading.Render("Posting"))
			row("visibility", strings.Replace(str("posting:default:visibility"), "private", "followers", 1))
			row("sensitive", str("posting:default:sensitive"))
			row("language", str("posting:default:language"))
			app.Printf("\n%s\n", t.Heading.Render("Reading"))
			row("expand-media", str("reading:expand:media"))
			app.Printf("\n%s\n", t.Heading.Render("Account"))
			row("locked", fmt.Sprint(me.Locked))
			if me.Discoverable != nil {
				row("discoverable", fmt.Sprint(*me.Discoverable))
			}
			if br.Minutes != nil {
				v := fmt.Sprintf("%d minutes", *br.Minutes)
				if *br.Minutes == 0 {
					v = "off"
				}
				row("break-reminder", v+t.Faint.Render(" (shown by the Aloha apps; the CLI never interrupts you)"))
			}
			app.Info("\nChange one with `aloha settings set KEY VALUE`.")
			return nil
		},
	})
	keys := make([]string, 0, len(settingKeys))
	for k := range settingKeys {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var help strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&help, "  %-15s %s\n", k, settingKeys[k])
	}
	cmd.AddCommand(&cobra.Command{
		Use:       "set KEY VALUE",
		Short:     "Change one setting",
		Long:      "Change one setting. Keys:\n\n" + help.String(),
		Example:   "  aloha settings set visibility followers\n  aloha settings set expand-media hide_all\n  aloha settings set break-reminder 45",
		Args:      cobra.ExactArgs(2),
		ValidArgs: keys,
		RunE: func(cmd *cobra.Command, args []string) error {
			return app.setSetting(cmd, args[0], args[1])
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "break-reminder MINUTES|off",
		Short: "How long before the Aloha apps suggest a break (Aloha; the CLI itself never shows it)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return app.setSetting(cmd, "break-reminder", args[0])
		},
	})
	return cmd
}

func (a *App) setSetting(cmd *cobra.Command, key, value string) error {
	ctx := cmd.Context()
	c, acct, err := a.Client(ctx)
	if err != nil {
		return err
	}
	var r *api.Response
	switch key {
	case "break-reminder", "break_reminder":
		if !acct.Info.IsAloha {
			return errUnsupported("The break reminder setting")
		}
		n, err := breakMinutes(value)
		if err != nil {
			return usageErr("%v", err)
		}
		r, err = c.Send(ctx, http.MethodPatch, "/api/v1/social/break_reminder", map[string]any{"minutes": n}, nil)
		if err != nil {
			return err
		}
	case "expand-media", "expand_media":
		switch value {
		case "show_all", "default", "hide_all", "":
		default:
			return usageErr("expand-media: show_all, default, hide_all or \"\"")
		}
		r, err = c.Send(ctx, http.MethodPut, "/api/v1/preferences", map[string]any{"expand_media": value}, nil)
		if err != nil {
			return err
		}
	case "visibility", "sensitive", "language", "locked", "discoverable":
		mp := &api.Multipart{}
		switch key {
		case "visibility":
			v := value
			if v == "followers" {
				v = "private"
			}
			switch v {
			case "public", "unlisted", "private", "direct":
			default:
				return usageErr("visibility: public, unlisted, followers or direct")
			}
			mp.Fields = append(mp.Fields, [2]string{"source[privacy]", v})
		case "language":
			mp.Fields = append(mp.Fields, [2]string{"source[language]", value})
		default:
			b, err := parseBool(value)
			if err != nil {
				return usageErr("%s: %v", key, err)
			}
			field := key
			if key == "sensitive" {
				field = "source[sensitive]"
			}
			mp.Fields = append(mp.Fields, [2]string{field, strconv.FormatBool(b)})
		}
		r, err = c.Do(ctx, api.Request{Method: http.MethodPatch, Path: "/api/v1/accounts/update_credentials", Multipart: mp})
		if err != nil {
			return err
		}
	default:
		return usageErr("unknown setting %q; see `aloha settings set --help`", key)
	}
	if a.Flags.JSON {
		return a.PrintJSON(r.Body)
	}
	a.Printf("Set %s to %s.\n", key, value)
	return nil
}
