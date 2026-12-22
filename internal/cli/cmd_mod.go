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
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/render"
)

func init() { register(GroupMod, newModCmd) }

// modErr explains a refused admin call.
func (a *App) modErr(err error) error {
	if err == nil {
		return nil
	}
	if api.IsStatus(err, http.StatusForbidden) {
		msg := "you are not a moderator on this server"
		if _, acct, cerr := a.Client(context.Background()); cerr == nil && !acct.Admin && os.Getenv("ALOHA_TOKEN") == "" {
			msg += ", or this sign-in has no moderation scopes: run `aloha login " + acct.Server + " --admin`"
		}
		return &ExitError{Code: ExitRefused, Err: errors.New(msg)}
	}
	return err
}

// modDo runs one admin call and prints its JSON answer, or done.
func (a *App) modDo(cmd *cobra.Command, method, path string, body any, done string) error {
	c, _, err := a.Client(cmd.Context())
	if err != nil {
		return err
	}
	r, err := c.Send(cmd.Context(), method, path, body, nil)
	if err != nil {
		return a.modErr(err)
	}
	if a.Flags.JSON {
		if len(r.Body) == 0 {
			return a.PrintJSON(map[string]any{})
		}
		return a.PrintJSON(r.Body)
	}
	a.Printf("%s\n", done)
	return nil
}

func newModCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "mod",
		Aliases: []string{"admin", "moderation"},
		Short:   "Reports, account actions, domain and IP blocks, trends",
		Long: `Moderation through the Mastodon admin API. It needs an account that moderates
this server (a Nextcloud administrator, or a group the Aloha Social settings
were delegated to) signed in with the moderation scopes:

  aloha login SERVER --admin

Posts held for review and the Aloha Directory are handled in the web
administration page (Administration settings › Aloha Social); they are not
reachable with an app token.`,
	}
	cmd.AddCommand(newModReportsCmd(app), newModAccountCmd(app), newModAccountsCmd(app), newModTrendsCmd(app))
	cmd.AddCommand(newModBlockListCmd(app, blockKind{
		use: "domain-blocks", path: "/api/v1/admin/domain_blocks", short: "Servers you limit or block", key: "domain",
		fields: []blockField{
			{"severity", "silence", "silence (limit), suspend (block) or noop (only reject media/reports)"},
			{"private_comment", "", "note for moderators"},
			{"public_comment", "", "reason shown publicly"},
		},
		bools: []blockField{{"reject_media", "", "do not store their media"}, {"reject_reports", "", "ignore their reports"}, {"obfuscate", "", "hide the domain name in the public list"}},
	}))
	cmd.AddCommand(newModBlockListCmd(app, blockKind{
		use: "domain-allows", path: "/api/v1/admin/domain_allows", short: "Servers allowed to federate (allow-list mode)", key: "domain", noEdit: true,
	}))
	cmd.AddCommand(newModBlockListCmd(app, blockKind{
		use: "ip-blocks", path: "/api/v1/admin/ip_blocks", short: "IP address ranges with sign-up or access limits", key: "ip",
		fields: []blockField{
			{"severity", "no_access", "no_access; on Mastodon also sign_up_requires_approval or sign_up_block"},
			{"comment", "", "why"},
			{"expires_in", "", "seconds until the block ends"},
		},
	}))
	cmd.AddCommand(newModBlockListCmd(app, blockKind{
		use: "email-domain-blocks", path: "/api/v1/admin/email_domain_blocks", short: "E-mail domains that cannot sign up", key: "domain", noEdit: true,
	}))
	return cmd
}

func newModReportsCmd(app *App) *cobra.Command {
	var resolved bool
	var limit int
	cmd := &cobra.Command{
		Use:   "reports",
		Short: "Open reports (--resolved: the ones dealt with)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := app.Client(cmd.Context())
			if err != nil {
				return err
			}
			q := url.Values{}
			if resolved {
				q.Set("resolved", "true")
			}
			page, err := fetchList[api.AdminReport](cmd.Context(), c, "/api/v1/admin/reports", q, limit, false)
			if err != nil {
				return app.modErr(err)
			}
			if app.Flags.JSON {
				return app.printRaw(page.Raw)
			}
			if len(page.Items) == 0 {
				if resolved {
					app.Info("No resolved reports.")
				} else {
					app.Info("No open reports. " + app.Theme().Sym("☀", ""))
				}
				return nil
			}
			t := app.Theme()
			if app.OutIsTTY() {
				title := "Open reports"
				if resolved {
					title = "Resolved reports"
				}
				app.Printf("%s\n\n", t.Heading.Render(title))
			}
			for _, rp := range page.Items {
				app.Printf("%s", reportLine(t, &rp))
			}
			app.Info("%s", t.Faint.Render("Details: aloha mod reports show ID"))
			return nil
		},
	}
	cmd.Flags().BoolVar(&resolved, "resolved", false, "show resolved reports")
	cmd.Flags().IntVarP(&limit, "limit", "n", 40, "how many")
	show := &cobra.Command{
		Use: "show ID", Short: "One report with the posts it names", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := app.Client(cmd.Context())
			if err != nil {
				return err
			}
			var rp api.AdminReport
			r, err := c.Get(cmd.Context(), "/api/v1/admin/reports/"+url.PathEscape(args[0]), nil, &rp)
			if err != nil {
				return app.modErr(err)
			}
			if app.Flags.JSON {
				return app.PrintJSON(r.Body)
			}
			t := app.Theme()
			app.Printf("%s", reportLine(t, &rp))
			if cm := render.Clean(rp.Comment); cm != "" {
				app.Printf("\n%s", t.Wrap(t.Muted.Render("“"+cm+"”"), t.Width-5, "     "))
			}
			if rp.AssignedAccount != nil {
				app.Printf("     %s\n", t.Faint.Render("assigned to @"+render.CleanLine(rp.AssignedAccount.Account.Acct)))
			}
			ids := []string{}
			for i := range rp.Statuses {
				app.Printf("\n%s", t.Status(&rp.Statuses[i], render.StatusOpts{Index: i + 1, Expand: true, NoCounts: true}))
				ids = append(ids, string(rp.Statuses[i].ID))
			}
			app.remember("status", ids)
			app.Info("\n%s", t.Faint.Render(fmt.Sprintf("Act: aloha mod account action @%s warn|silence|suspend --report %s  ·  aloha mod reports resolve %s", render.CleanLine(rp.TargetAccount.Account.Acct), rp.ID, rp.ID)))
			return nil
		},
	}
	cmd.AddCommand(show)
	for _, op := range []struct{ use, path, short, done string }{
		{"resolve", "resolve", "Mark a report as dealt with", "Resolved."},
		{"reopen", "reopen", "Open a resolved report again", "Reopened."},
		{"assign", "assign_to_self", "Take a report", "Assigned to you."},
		{"unassign", "unassign", "Give a report back", "Unassigned."},
	} {
		op := op
		cmd.AddCommand(&cobra.Command{
			Use: op.use + " ID", Short: op.short, Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return app.modDo(cmd, http.MethodPost, "/api/v1/admin/reports/"+url.PathEscape(args[0])+"/"+op.path, nil, op.done)
			},
		})
	}
	return cmd
}

func reportLine(t *render.Theme, rp *api.AdminReport) string {
	state := t.Warn.Render("open")
	if rp.ActionTaken {
		state = t.Good.Render("resolved")
	}
	cat := rp.Category
	if cat == "" {
		cat = "other"
	}
	return fmt.Sprintf("%s  %s %s %s %s\n", t.Bold.Render("#"+string(rp.ID)), state,
		t.Accent.Render("@"+render.CleanLine(rp.TargetAccount.Account.Acct)),
		t.Muted.Render(fmt.Sprintf("· %s · by @%s · %d posts", render.CleanLine(cat), render.CleanLine(rp.Account.Account.Acct), len(rp.Statuses))),
		t.Faint.Render("· "+render.Ago(rp.CreatedAt)))
}

func newModAccountsCmd(app *App) *cobra.Command {
	var status, origin string
	var limit int
	cmd := &cobra.Command{
		Use:   "accounts",
		Short: "Accounts as moderators see them (--status pending|disabled|silenced|suspended)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := app.Client(cmd.Context())
			if err != nil {
				return err
			}
			q := url.Values{}
			if status != "" {
				q.Set("status", status)
			}
			if origin != "" {
				q.Set("origin", origin)
			}
			page, err := fetchList[api.AdminAccount](cmd.Context(), c, "/api/v2/admin/accounts", q, limit, false)
			if err != nil {
				return app.modErr(err)
			}
			if app.Flags.JSON {
				return app.printRaw(page.Raw)
			}
			t := app.Theme()
			ids := []string{}
			for i, ac := range page.Items {
				ids = append(ids, string(ac.ID))
				app.Printf("%-5s%s %s %s\n", t.Index.Render(fmt.Sprintf("@%d", i+1)), t.Bold.Render("@"+render.CleanLine(ac.Account.Acct)),
					adminFlags(t, &ac), t.Faint.Render("· joined "+render.Ago(ac.CreatedAt)))
			}
			app.remember("account", ids)
			return nil
		},
	}
	cmd.Flags().StringVar(&status, "status", "", "active, pending, disabled, silenced or suspended")
	cmd.Flags().StringVar(&origin, "origin", "", "local or remote")
	cmd.Flags().IntVarP(&limit, "limit", "n", 40, "how many")
	return cmd
}

func adminFlags(t *render.Theme, ac *api.AdminAccount) string {
	var f []string
	if ac.Suspended {
		f = append(f, t.Bad.Render("suspended"))
	}
	if ac.Silenced {
		f = append(f, t.Warn.Render("limited"))
	}
	if ac.Disabled {
		f = append(f, t.Warn.Render("login disabled"))
	}
	if ac.Sensitized {
		f = append(f, t.Warn.Render("media sensitive"))
	}
	if !ac.Approved && ac.Domain == "" {
		f = append(f, t.Warn.Render("pending"))
	}
	if len(f) == 0 {
		return t.Faint.Render("ok")
	}
	return strings.Join(f, " ")
}

var modActions = map[string]string{"warn": "none", "silence": "silence", "limit": "silence", "suspend": "suspend", "disable": "disable", "sensitive": "sensitive"}

func newModAccountCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "account ACCOUNT",
		Short: "An account as moderators see it",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, _, err := app.Client(ctx)
			if err != nil {
				return err
			}
			ac, err := app.AccountID(ctx, args[0])
			if err != nil {
				return err
			}
			var adm api.AdminAccount
			r, err := c.Get(ctx, "/api/v1/admin/accounts/"+url.PathEscape(string(ac.ID)), nil, &adm)
			if err != nil {
				return app.modErr(err)
			}
			if app.Flags.JSON {
				return app.PrintJSON(r.Body)
			}
			t := app.Theme()
			app.Printf("%s", t.Profile(&adm.Account, nil))
			app.Printf("\n%s  %s\n", t.Muted.Render("Moderation:"), adminFlags(t, &adm))
			if adm.Email != "" {
				app.Printf("%s  %s\n", t.Muted.Render("E-mail:    "), render.CleanLine(adm.Email))
			}
			if adm.Role != nil && adm.Role.Name != "" {
				app.Printf("%s  %s\n", t.Muted.Render("Role:      "), render.CleanLine(adm.Role.Name))
			}
			return nil
		},
	}
	var text, report string
	var noEmail bool
	action := &cobra.Command{
		Use:   "action ACCOUNT warn|silence|suspend|disable|sensitive",
		Short: "Act on an account (warn sends a warning only)",
		Example: `  aloha mod account action @spammer@example.net suspend --text "Spam" --report 12
  aloha mod account action @someone warn --text "Please add content warnings"`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			typ, ok := modActions[args[1]]
			if !ok {
				return usageErr("action must be warn, silence, suspend, disable or sensitive")
			}
			ac, err := app.AccountID(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if typ != "none" {
				if err := app.confirm(fmt.Sprintf("%s @%s?", strings.ToUpper(args[1][:1])+args[1][1:], render.CleanLine(ac.Acct))); err != nil {
					return err
				}
			}
			body := map[string]any{"type": typ, "send_email_notification": !noEmail}
			if text != "" {
				body["text"] = text
			}
			if report != "" {
				body["report_id"] = report
			}
			return app.modDo(cmd, http.MethodPost, "/api/v1/admin/accounts/"+url.PathEscape(string(ac.ID))+"/action", body,
				fmt.Sprintf("Done: %s @%s.", args[1], render.CleanLine(ac.Acct)))
		},
	}
	action.Flags().StringVar(&text, "text", "", "the message for the account")
	action.Flags().StringVar(&report, "report", "", "the report this resolves")
	action.Flags().BoolVar(&noEmail, "no-email", false, "do not e-mail the person")
	cmd.AddCommand(action)
	for _, op := range []struct{ use, method, path, short, done string }{
		{"enable", http.MethodPost, "enable", "Let a disabled account sign in again", "Enabled"},
		{"unsilence", http.MethodPost, "unsilence", "Lift a limit", "Limit lifted for"},
		{"unsuspend", http.MethodPost, "unsuspend", "Lift a suspension", "Suspension lifted for"},
		{"unsensitive", http.MethodPost, "unsensitive", "Stop marking the account's media as sensitive", "Media no longer forced sensitive for"},
		{"delete", http.MethodDelete, "", "Delete the data of a suspended account", "Deleted the data of"},
	} {
		op := op
		cmd.AddCommand(&cobra.Command{
			Use: op.use + " ACCOUNT", Short: op.short, Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				ac, err := app.AccountID(cmd.Context(), args[0])
				if err != nil {
					return err
				}
				path := "/api/v1/admin/accounts/" + url.PathEscape(string(ac.ID))
				if op.path != "" {
					path += "/" + op.path
				} else if err := app.confirm(fmt.Sprintf("Delete all data of @%s? This cannot be undone.", render.CleanLine(ac.Acct))); err != nil {
					return err
				}
				return app.modDo(cmd, op.method, path, nil, fmt.Sprintf("%s @%s.", op.done, render.CleanLine(ac.Acct)))
			},
		})
	}
	return cmd
}

func newModTrendsCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "trends tags|links|posts",
		Short:   "Review what trends: list, approve or reject",
		Example: "  aloha mod trends tags\n  aloha mod trends tags approve 12\n  aloha mod trends posts reject 1101…",
		Args:    cobra.RangeArgs(1, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			kind := map[string]string{"tags": "tags", "links": "links", "posts": "statuses", "statuses": "statuses"}[args[0]]
			if kind == "" {
				return usageErr("trends of what? tags, links or posts")
			}
			base := "/api/v1/admin/trends/" + kind
			if len(args) == 3 {
				if args[1] != "approve" && args[1] != "reject" {
					return usageErr("use approve or reject")
				}
				return app.modDo(cmd, http.MethodPost, base+"/"+url.PathEscape(args[2])+"/"+args[1], nil, map[string]string{"approve": "Approved.", "reject": "Rejected."}[args[1]])
			}
			if len(args) == 2 {
				return usageErr("approve or reject which id?")
			}
			c, _, err := app.Client(cmd.Context())
			if err != nil {
				return err
			}
			var raws []json.RawMessage
			r, err := c.Get(cmd.Context(), base, nil, &raws)
			if err != nil {
				return app.modErr(err)
			}
			if app.Flags.JSON {
				return app.PrintJSON(r.Body)
			}
			t := app.Theme()
			if len(raws) == 0 {
				app.Info("Nothing trending to review.")
				return nil
			}
			for _, raw := range raws {
				var m map[string]any
				_ = api.Unmarshal(raw, &m)
				id := idString(m["id"])
				req := ""
				if b, ok := m["requires_review"].(bool); ok && b {
					req = t.Warn.Render(" needs review")
				}
				if tr, ok := m["trendable"].(bool); ok && tr {
					req += t.Good.Render(" approved")
				}
				switch kind {
				case "tags":
					var tg api.Tag
					_ = api.Unmarshal(raw, &tg)
					app.Printf("%s %s%s%s\n", t.Faint.Render(fmt.Sprintf("%-6s", id)), t.Tag.Render("#"+render.CleanLine(tg.Name)), t.Faint.Render(tagUse(&tg)), req)
				case "links":
					title, _ := m["title"].(string)
					u, _ := m["url"].(string)
					app.Printf("%s %s %s%s\n", t.Faint.Render(fmt.Sprintf("%-6s", id)), render.CleanLine(title), t.Faint.Render("("+render.Host(u)+")"), req)
				default:
					var st api.Status
					_ = api.Unmarshal(raw, &st)
					app.Printf("%s @%s %s%s\n", t.Faint.Render(fmt.Sprintf("%-6s", id)), render.CleanLine(st.Account.Acct), excerpt(&st, 60), req)
				}
			}
			return nil
		},
	}
	return cmd
}

type blockField struct{ name, def, help string }

type blockKind struct {
	use, path, short, key string
	fields, bools         []blockField
	noEdit                bool
}

func newModBlockListCmd(app *App, k blockKind) *cobra.Command {
	cmd := &cobra.Command{Use: k.use, Short: k.short}
	cmd.AddCommand(&cobra.Command{
		Use: "list", Aliases: []string{"ls"}, Short: "List them", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := app.Client(cmd.Context())
			if err != nil {
				return err
			}
			page, err := fetchList[map[string]any](cmd.Context(), c, k.path, nil, 0, true)
			if err != nil {
				return app.modErr(err)
			}
			if app.Flags.JSON {
				return app.printRaw(page.Raw)
			}
			if len(page.Items) == 0 {
				app.Info("None.")
				return nil
			}
			t := app.Theme()
			for _, m := range page.Items {
				var extra []string
				for _, f := range append(append([]blockField{}, k.fields...), k.bools...) {
					if v, ok := m[f.name]; ok && v != nil && v != "" && v != false {
						if v == true {
							extra = append(extra, f.name)
						} else {
							extra = append(extra, render.CleanLine(fmt.Sprint(v)))
						}
					}
				}
				app.Printf("%s %s  %s\n", t.Faint.Render(fmt.Sprintf("%-6s", idString(m["id"]))), t.Bold.Render(render.CleanLine(fmt.Sprint(m[k.key]))), t.Muted.Render(strings.Join(extra, " · ")))
			}
			return nil
		},
	})
	vals := map[string]*string{}
	bools := map[string]*bool{}
	collect := func(cmd *cobra.Command, all bool) map[string]any {
		body := map[string]any{}
		for _, f := range k.fields {
			if all || cmd.Flags().Changed(strings.ReplaceAll(f.name, "_", "-")) {
				if *vals[f.name] != "" {
					body[f.name] = *vals[f.name]
				}
			}
		}
		for _, f := range k.bools {
			if all || cmd.Flags().Changed(strings.ReplaceAll(f.name, "_", "-")) {
				body[f.name] = *bools[f.name]
			}
		}
		return body
	}
	addFlags := func(c *cobra.Command, withDefaults bool) {
		for _, f := range k.fields {
			v := new(string)
			vals[f.name] = v
			def := ""
			if withDefaults {
				def = f.def
			}
			c.Flags().StringVar(v, strings.ReplaceAll(f.name, "_", "-"), def, f.help)
		}
		for _, f := range k.bools {
			b := new(bool)
			bools[f.name] = b
			c.Flags().BoolVar(b, strings.ReplaceAll(f.name, "_", "-"), false, f.help)
		}
	}
	add := &cobra.Command{
		Use: "add " + strings.ToUpper(k.key), Short: "Add one", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			body := collect(cmd, true)
			body[k.key] = args[0]
			return app.modDo(cmd, http.MethodPost, k.path, body, "Added "+args[0]+".")
		},
	}
	addFlags(add, true)
	cmd.AddCommand(add)
	// find maps an id or the domain/ip to the id.
	find := func(cmd *cobra.Command, ref string) (string, error) {
		c, _, err := app.Client(cmd.Context())
		if err != nil {
			return "", err
		}
		page, err := fetchList[map[string]any](cmd.Context(), c, k.path, nil, 0, true)
		if err != nil {
			return "", app.modErr(err)
		}
		for _, m := range page.Items {
			id := idString(m["id"])
			if id == ref || strings.EqualFold(fmt.Sprint(m[k.key]), ref) {
				return id, nil
			}
		}
		return "", &ExitError{Code: ExitNotFound, Err: fmt.Errorf("no entry %q", ref)}
	}
	if !k.noEdit {
		edit := &cobra.Command{
			Use: "edit ID|" + strings.ToUpper(k.key), Short: "Change one", Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				id, err := find(cmd, args[0])
				if err != nil {
					return err
				}
				body := collect(cmd, false)
				if len(body) == 0 {
					return usageErr("nothing to change")
				}
				return app.modDo(cmd, http.MethodPut, k.path+"/"+url.PathEscape(id), body, "Updated.")
			},
		}
		// edit has its own flag variables; rebind
		editVals := map[string]*string{}
		editBools := map[string]*bool{}
		for _, f := range k.fields {
			v := new(string)
			editVals[f.name] = v
			edit.Flags().StringVar(v, strings.ReplaceAll(f.name, "_", "-"), "", f.help)
		}
		for _, f := range k.bools {
			b := new(bool)
			editBools[f.name] = b
			edit.Flags().BoolVar(b, strings.ReplaceAll(f.name, "_", "-"), false, f.help)
		}
		edit.PreRun = func(cmd *cobra.Command, args []string) {
			for n, v := range editVals {
				vals[n] = v
			}
			for n, b := range editBools {
				bools[n] = b
			}
		}
		cmd.AddCommand(edit)
	}
	cmd.AddCommand(&cobra.Command{
		Use: "remove ID|" + strings.ToUpper(k.key), Aliases: []string{"rm", "delete"}, Short: "Remove one", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := find(cmd, args[0])
			if err != nil {
				return err
			}
			if err := app.confirm("Remove " + args[0] + "?"); err != nil {
				return err
			}
			return app.modDo(cmd, http.MethodDelete, k.path+"/"+url.PathEscape(id), nil, "Removed "+args[0]+".")
		},
	})
	return cmd
}

// idString prints an id decoded from JSON, which may be a number.
func idString(v any) string {
	if f, ok := v.(float64); ok {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}
