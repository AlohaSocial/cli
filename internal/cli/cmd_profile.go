// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alohasocial/cli/internal/api"
)

func init() {
	register(GroupProfile, newProfileCmd)
	register(GroupProfile, newFollowersCmd)
	register(GroupProfile, newFollowingCmd)
	register(GroupProfile, newSavedCmd)
	register(GroupProfile, newLikedCmd)
}

// printAccounts prints a list of accounts and remembers them for @N.
func (a *App) printAccounts(title string, items []api.Account, raws []json.RawMessage, next string) error {
	ids := make([]string, len(items))
	for i := range items {
		ids[i] = string(items[i].ID)
	}
	a.remember("account", ids)
	if a.Flags.JSON {
		return a.printRaw(raws)
	}
	t := a.Theme()
	if a.OutIsTTY() && title != "" {
		a.Printf("%s\n\n", t.Heading.Render(title))
	}
	if len(items) == 0 {
		a.Info("Nobody here yet.")
		return nil
	}
	for i := range items {
		a.Printf("%s", t.AccountLine(&items[i], i+1, ""))
	}
	if next != "" && a.OutIsTTY() {
		a.Info("%s", t.Faint.Render("More with --limit or --all. Act on an account with @N, e.g. aloha follow @1"))
	}
	return nil
}

func newProfileCmd(app *App) *cobra.Command {
	var lo listOpts
	var posts, photos, videos, tagged, collections, replies bool
	cmd := &cobra.Command{
		Use:   "profile [ACCOUNT]",
		Short: "Show a profile (yours without ACCOUNT), or its posts, photos, videos, tagged posts or collections",
		Example: `  aloha profile
  aloha profile @maya@cloud.example.com
  aloha profile @3 --photos
  aloha profile --collections`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, acct, err := app.Client(ctx)
			if err != nil {
				return err
			}
			ref := "me"
			if len(args) == 1 {
				ref = args[0]
			}
			ac, err := app.AccountID(ctx, ref)
			if err != nil {
				return err
			}
			id := url.PathEscape(string(ac.ID))
			switch {
			case posts || photos || videos || replies:
				q := lo.query(url.Values{})
				title := ac.Name() + " · Posts"
				if !replies {
					q.Set("exclude_replies", "true")
				}
				if photos {
					q.Set("only_media", "true")
					title = ac.Name() + " · Photos"
					if acct.Info.IsAloha {
						q.Set("media_type", "image")
					}
				}
				if videos {
					q.Set("only_media", "true")
					title = ac.Name() + " · Videos"
					if acct.Info.IsAloha {
						q.Set("only_video", "true")
					} else {
						q.Set("media_type", "video")
					}
				}
				page, err := fetchList[api.Status](ctx, c, "/api/v1/accounts/"+id+"/statuses", q, lo.limit, lo.all)
				if err != nil {
					return err
				}
				return app.printStatuses(title, page.Items, page.Raw, page.Next, "profile "+ref)
			case tagged:
				if !acct.Info.IsAloha {
					return errUnsupported("The Tagged tab")
				}
				page, err := fetchList[api.Status](ctx, c, "/api/v1.1/accounts/"+id+"/tagged", lo.query(nil), lo.limit, lo.all)
				if err != nil {
					return err
				}
				return app.printStatuses(ac.Name()+" · Tagged", page.Items, page.Raw, page.Next, "profile "+ref+" --tagged")
			case collections:
				if !acct.Info.IsAloha {
					return errUnsupported("Collections")
				}
				return app.listCollections(cmd, string(ac.ID), ac.Name())
			}
			var raw json.RawMessage
			r, err := c.Get(ctx, "/api/v1/accounts/"+id, nil, &raw)
			if err != nil {
				return err
			}
			var full api.Account
			if err := json.Unmarshal(r.Body, &full); err != nil {
				return err
			}
			var rel *api.Relationship
			if string(full.ID) != acct.UserID {
				var rels []api.Relationship
				if _, err := c.Get(ctx, "/api/v1/accounts/relationships", url.Values{"id[]": {string(full.ID)}}, &rels); err == nil && len(rels) > 0 {
					rel = &rels[0]
				}
			}
			app.remember("account", []string{string(full.ID)})
			if app.Flags.JSON {
				return app.PrintJSON(r.Body)
			}
			app.Printf("%s", app.Theme().Profile(&full, rel))
			return nil
		},
	}
	lo.add(cmd)
	f := cmd.Flags()
	f.BoolVar(&posts, "posts", false, "list the account's posts")
	f.BoolVar(&replies, "replies", false, "list posts including replies")
	f.BoolVar(&photos, "photos", false, "list posts with pictures")
	f.BoolVar(&videos, "videos", false, "list posts with videos")
	f.BoolVar(&tagged, "tagged", false, "posts the account is tagged in (Aloha)")
	f.BoolVar(&collections, "collections", false, "the account's collections (Aloha)")
	cmd.MarkFlagsMutuallyExclusive("posts", "photos", "videos", "tagged", "collections", "replies")
	cmd.AddCommand(newProfileEditCmd(app))
	return cmd
}

// parseField splits "name=value" for a profile field.
func parseField(s string) (string, string, error) {
	k, v, ok := strings.Cut(s, "=")
	k, v = strings.TrimSpace(k), strings.TrimSpace(v)
	if !ok || k == "" || v == "" {
		return "", "", usageErr("--field %q: use name=value (both halves required)", s)
	}
	return k, v, nil
}

func newProfileEditCmd(app *App) *cobra.Command {
	var name, bio, avatar, header string
	var fields []string
	var locked, bot, clearFields, removeAvatar, removeHeader bool
	cmd := &cobra.Command{
		Use:   "edit",
		Short: "Change your name, bio, picture, banner, profile fields and follower approval",
		Example: `  aloha profile edit --name "Maya L." --bio "Photos from the north"
  aloha profile edit --avatar me.jpg
  aloha profile edit --field "Website=https://maya.example" --field "Pronouns=she/her"
  aloha profile edit --locked`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, acct, err := app.Client(ctx)
			if err != nil {
				return err
			}
			changed := cmd.Flags().Changed
			mp := &api.Multipart{}
			add := func(k, v string) { mp.Fields = append(mp.Fields, [2]string{k, v}) }
			if changed("name") {
				add("display_name", name)
			}
			if changed("bio") {
				add("note", bio)
			}
			if changed("locked") {
				add("locked", fmt.Sprint(locked))
			}
			if changed("bot") {
				add("bot", fmt.Sprint(bot))
			}
			if len(fields) > 0 || clearFields {
				if len(fields) > 4 {
					return usageErr("a profile has at most four fields")
				}
				for i, f := range fields {
					k, v, err := parseField(f)
					if err != nil {
						return err
					}
					add(fmt.Sprintf("fields_attributes[%d][name]", i), k)
					add(fmt.Sprintf("fields_attributes[%d][value]", i), v)
				}
				if len(fields) == 0 {
					add("fields_attributes", "")
				}
			}
			for field, path := range map[string]string{"avatar": avatar, "header": header} {
				if path == "" {
					continue
				}
				data, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				ct := mime.TypeByExtension(strings.ToLower(filepath.Ext(path)))
				if ct == "" {
					ct = http.DetectContentType(data)
				}
				mp.Files = append(mp.Files, api.FilePart{Field: field, Name: filepath.Base(path), ContentType: ct, Data: data})
			}
			if (removeAvatar || removeHeader) && !acct.Info.IsAloha {
				return errUnsupported("Removing the picture or banner")
			}
			if len(mp.Fields) == 0 && len(mp.Files) == 0 && !removeAvatar && !removeHeader {
				return usageErr("nothing to change: see `aloha profile edit --help`")
			}
			var last *api.Response
			if len(mp.Fields) > 0 || len(mp.Files) > 0 {
				last, err = c.Do(ctx, api.Request{Method: http.MethodPatch, Path: "/api/v1/accounts/update_credentials", Multipart: mp})
				if err != nil {
					return err
				}
			}
			if removeAvatar {
				if last, err = c.Send(ctx, http.MethodDelete, "/api/v1/profile/avatar", nil, nil); err != nil {
					return err
				}
			}
			if removeHeader {
				if last, err = c.Send(ctx, http.MethodDelete, "/api/v1/profile/header", nil, nil); err != nil {
					return err
				}
			}
			if app.Flags.JSON {
				return app.PrintJSON(last.Body)
			}
			var me api.Account
			if err := last.Decode(&me); err == nil && me.ID != "" {
				app.Printf("Profile updated.\n\n%s", app.Theme().Profile(&me, nil))
				return nil
			}
			app.Printf("Profile updated.\n")
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&name, "name", "", "display name")
	f.StringVar(&bio, "bio", "", "the text on your profile (500 characters)")
	f.StringVar(&avatar, "avatar", "", "profile picture (JPEG, PNG, GIF or WebP)")
	f.StringVar(&header, "header", "", "banner picture")
	f.StringArrayVar(&fields, "field", nil, "profile field name=value (repeatable, at most 4; replaces all fields)")
	f.BoolVar(&clearFields, "clear-fields", false, "remove all profile fields")
	f.BoolVar(&locked, "locked", false, "approve new followers by hand (--locked=false to stop)")
	f.BoolVar(&bot, "bot", false, "mark the account as automated (--bot=false to stop)")
	f.BoolVar(&removeAvatar, "remove-avatar", false, "remove the profile picture (Aloha)")
	f.BoolVar(&removeHeader, "remove-header", false, "remove the banner (Aloha)")
	return cmd
}

func newFollowersCmd(app *App) *cobra.Command { return newFollowListCmd(app, "followers", "Followers") }
func newFollowingCmd(app *App) *cobra.Command { return newFollowListCmd(app, "following", "Following") }

func newFollowListCmd(app *App, which, title string) *cobra.Command {
	var lo listOpts
	cmd := &cobra.Command{
		Use:   which + " [ACCOUNT]",
		Short: "List who " + map[string]string{"followers": "follows an account (you by default)", "following": "an account follows (you by default)"}[which],
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, _, err := app.Client(ctx)
			if err != nil {
				return err
			}
			ref := "me"
			if len(args) == 1 {
				ref = args[0]
			}
			ac, err := app.AccountID(ctx, ref)
			if err != nil {
				return err
			}
			page, err := fetchList[api.Account](ctx, c, "/api/v1/accounts/"+url.PathEscape(string(ac.ID))+"/"+which, lo.query(nil), lo.limit, lo.all)
			if err != nil {
				return err
			}
			return app.printAccounts(title+" of "+ac.Name(), page.Items, page.Raw, page.Next)
		},
	}
	lo.add(cmd)
	return cmd
}

func newSavedCmd(app *App) *cobra.Command {
	return newOwnStatusListCmd(app, "saved", []string{"bookmarks"}, "Your Saved posts (only you see them)", "/api/v1/bookmarks", "Saved")
}

func newLikedCmd(app *App) *cobra.Command {
	return newOwnStatusListCmd(app, "liked", []string{"favourites", "favorites"}, "Posts you liked", "/api/v1/favourites", "Liked")
}

func newOwnStatusListCmd(app *App, use string, aliases []string, short, path, title string) *cobra.Command {
	var lo listOpts
	cmd := &cobra.Command{
		Use:     use,
		Aliases: aliases,
		Short:   short,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, _, err := app.Client(ctx)
			if err != nil {
				return err
			}
			page, err := fetchList[api.Status](ctx, c, path, lo.query(nil), lo.limit, lo.all)
			if err != nil {
				return err
			}
			return app.printStatuses(title, page.Items, page.Raw, page.Next, use)
		},
	}
	lo.add(cmd)
	return cmd
}
