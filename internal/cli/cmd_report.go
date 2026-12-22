// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/render"
	"github.com/alohasocial/cli/internal/store"
)

func init() {
	register(GroupProfile, newReportCmd)
	register(GroupProfile, func(app *App) *cobra.Command {
		return newOwnAccountListCmd(app, "muted", "mutes", "Accounts you muted", "/api/v1/mutes", "aloha unmute @1")
	})
	register(GroupProfile, func(app *App) *cobra.Command {
		return newOwnAccountListCmd(app, "blocked", "blocks", "Accounts you blocked", "/api/v1/blocks", "aloha unblock @1")
	})
}

// newOwnAccountListCmd lists accounts only you can see the list of.
func newOwnAccountListCmd(app *App, use, alias, short, path, undo string) *cobra.Command {
	var lo listOpts
	cmd := &cobra.Command{
		Use:     use,
		Aliases: []string{alias},
		Short:   short + " (only you see this list)",
		Example: fmt.Sprintf("  aloha %s\n  %s", use, undo),
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, _, err := app.Client(cmd.Context())
			if err != nil {
				return err
			}
			page, err := fetchList[api.Account](cmd.Context(), c, path, lo.query(nil), lo.limit, lo.all)
			if err != nil {
				return err
			}
			if err := app.printAccounts(short, page.Items, page.Raw, page.Next); err != nil {
				return err
			}
			if len(page.Items) > 0 && !app.Flags.JSON && app.OutIsTTY() {
				app.Info("%s", app.Theme().Faint.Render("Undo with: "+undo))
			}
			return nil
		},
	}
	lo.add(cmd)
	return cmd
}

var reportCategories = []string{"other", "spam", "legal", "violation"}

func newReportCmd(app *App) *cobra.Command {
	var comment, category string
	var rules []string
	var forward, account, listRules bool
	cmd := &cobra.Command{
		Use:   "report POST...|ACCOUNT",
		Short: "Report posts or an account to your server's moderators",
		Long: `Report posts, or an account, to the moderators of your server.

A report names one account: give one or more posts by the same person, or the
person (@user, @user@server). With an @N of a listing the thing listed is
reported; --account reports the author of a post without naming the post.

The person is not told. --forward also sends the report, without your name,
to the moderators of the server the account is on.`,
		Example: `  aloha report @3 --category spam
  aloha report @2 @5 --comment "Insults in both posts"
  aloha report @someone@example.net --comment "Pretends to be me" --forward
  aloha report --rules
  aloha report @4 --rule 2`,
		Args: func(cmd *cobra.Command, args []string) error {
			if listRules {
				return cobra.NoArgs(cmd, args)
			}
			return cobra.MinimumNArgs(1)(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, acct, err := app.Client(ctx)
			if err != nil {
				return err
			}
			if listRules {
				return app.printRules(ctx, c)
			}
			if len(rules) > 0 {
				if cmd.Flags().Changed("category") && category != "violation" {
					return usageErr("--rule goes with --category violation")
				}
				category = "violation"
			}
			if !slices.Contains(reportCategories, category) {
				return usageErr("--category %q: use %s", category, strings.Join(reportCategories, ", "))
			}
			if len(rules) > 0 {
				if err := app.checkRules(ctx, c, rules); err != nil {
					return err
				}
			}
			var target *api.Account
			var posts []string
			for _, ref := range args {
				ac, post, err := app.reportTarget(ctx, c, acct.Name, ref)
				if err != nil {
					return err
				}
				if target != nil && target.ID != ac.ID {
					return usageErr("a report is about one account, but these are @%s and @%s: report them one by one",
						render.CleanLine(target.Acct), render.CleanLine(ac.Acct))
				}
				target = ac
				if post != "" && !account && !slices.Contains(posts, post) {
					posts = append(posts, post)
				}
			}
			if string(target.ID) == acct.UserID {
				return usageErr("that is your own account")
			}
			what := "@" + render.CleanLine(target.Acct)
			if n := len(posts); n == 1 {
				what = "1 post by " + what
			} else if n > 1 {
				what = fmt.Sprintf("%d posts by %s", n, what)
			}
			if err := app.confirm("Report " + what + " to your server's moderators?"); err != nil {
				return err
			}
			body := map[string]any{"account_id": string(target.ID), "category": category}
			if len(posts) > 0 {
				body["status_ids"] = posts
			}
			if comment != "" {
				body["comment"] = comment
			}
			if len(rules) > 0 {
				body["rule_ids"] = rules
			}
			if forward {
				body["forward"] = true
			}
			r, err := c.Post(ctx, "/api/v1/reports", body, nil)
			if err != nil {
				return err
			}
			if app.Flags.JSON {
				return app.PrintJSON(r.Body)
			}
			app.Printf("Reported %s. Thank you.\n", what)
			app.Info("%s", app.Theme().Faint.Render("To see no more of them: aloha mute or aloha block @"+render.CleanLine(target.Acct)))
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&comment, "comment", "", "what the moderators should know")
	f.StringVar(&category, "category", "other", "spam, legal, violation (of the server's rules) or other")
	f.StringArrayVar(&rules, "rule", nil, "id of the server rule that was broken (repeatable; see --rules)")
	f.BoolVar(&listRules, "rules", false, "list the server's rules with their ids, and report nothing")
	f.BoolVar(&forward, "forward", false, "also send it to the server the account is on")
	f.BoolVar(&account, "account", false, "report only the author, not the post")
	return cmd
}

// reportTarget finds the account a reference is about, and the id of the post
// when it names one.
func (a *App) reportTarget(ctx context.Context, c *api.Client, account, ref string) (*api.Account, string, error) {
	isPost := !strings.Contains(ref, "@")
	if _, kind, ok, err := store.Ref(a.Paths.State, account, ref); ok && err == nil {
		isPost = kind == "status"
	}
	id := ""
	if strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://") {
		// a link can be to either
		var res api.SearchResults
		if _, err := c.Get(ctx, "/api/v2/search", url.Values{"q": {ref}, "resolve": {"true"}, "limit": {"1"}}, &res); err != nil {
			return nil, "", err
		}
		switch {
		case len(res.Statuses) > 0:
			id = string(res.Statuses[0].ID)
		case len(res.Accounts) > 0:
			return &res.Accounts[0], "", nil
		default:
			return nil, "", &ExitError{Code: ExitNotFound, Err: fmt.Errorf("no post or account found at %s", ref)}
		}
	} else if !isPost {
		ac, err := a.AccountID(ctx, ref)
		return ac, "", err
	} else {
		var err error
		if id, err = a.StatusID(ctx, ref); err != nil {
			return nil, "", err
		}
	}
	var st api.Status
	if _, err := c.Get(ctx, "/api/v1/statuses/"+url.PathEscape(id), nil, &st); err != nil {
		return nil, "", fmt.Errorf("%s: %w", ref, err)
	}
	sh := st.Shown() // a boost is reported as the post it shows
	return &sh.Account, string(sh.ID), nil
}

type serverRule struct {
	ID   api.ID `json:"id"`
	Text string `json:"text"`
}

func (a *App) printRules(ctx context.Context, c *api.Client) error {
	var rules []serverRule
	r, err := c.Get(ctx, "/api/v1/instance/rules", nil, &rules)
	if err != nil {
		return err
	}
	if a.Flags.JSON {
		return a.PrintJSON(r.Body)
	}
	if len(rules) == 0 {
		a.Info("This server lists no rules.")
	}
	for _, r := range rules {
		a.Printf("%s  %s\n", a.Theme().Faint.Render(fmt.Sprintf("%4s", render.CleanLine(string(r.ID)))), render.CleanLine(r.Text))
	}
	return nil
}

func (a *App) checkRules(ctx context.Context, c *api.Client, ids []string) error {
	var rules []serverRule
	if _, err := c.Get(ctx, "/api/v1/instance/rules", nil, &rules); err != nil {
		return err
	}
	for _, id := range ids {
		if !slices.ContainsFunc(rules, func(r serverRule) bool { return string(r.ID) == id }) {
			return usageErr("this server has no rule %q: see `aloha report --rules`", id)
		}
	}
	return nil
}
