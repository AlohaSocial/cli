// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/mdp/qrterminal/v3"
	"github.com/spf13/cobra"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/auth"
	"github.com/alohasocial/cli/internal/render"
	"github.com/alohasocial/cli/internal/store"
)

const (
	defaultScopes = "read write follow push"
	adminScopes   = "admin:read admin:write"
)

func init() {
	register(GroupAccount, newLoginCmd)
	register(GroupAccount, newLogoutCmd)
	register(GroupAccount, newAccountCmd)
}

func newLoginCmd(app *App) *cobra.Command {
	var browser, admin, nextcloud, noQR bool
	var scopes string
	var port int
	cmd := &cobra.Command{
		Use:   "login [SERVER]",
		Short: "Sign in to a server",
		Long: `Sign in to an Aloha Social or Mastodon-compatible server.

Without SERVER, a machine nobody has signed in on yet shows the ways to get
started, with a list of servers that offer free accounts.

By default you get a short code to approve in any browser, on any device,
so this works over SSH. --browser opens a browser on this machine instead.
--admin asks for the moderation scopes; those always go through the browser,
where Nextcloud asks for your password.

--nextcloud adds a Nextcloud app password to an Aloha account, for attaching
from your Files and for the same drafts on all your devices (see
` + "`" + `aloha drafts sync --help` + "`" + `).

A server without the sign-in by code (Aloha Social 0.24 and older) uses a browser
on this machine. Over SSH, forward a port for the answer: connect with
` + "`" + `ssh -L 8765:127.0.0.1:8765 HOST` + "`" + `, run ` + "`" + `aloha login SERVER --browser --port 8765` + "`" + `
there and open the address it prints on your own computer.`,
		Example: `  aloha login cloud.example.com
  aloha login cloud.example.com --browser
  aloha login cloud.example.com --admin
  aloha login --nextcloud
  aloha login mastodon.social --scopes "read write:statuses"`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			signIn := func(server string) error {
				scopes := scopes
				if scopes == "" {
					scopes = defaultScopes
				}
				if admin {
					scopes += " " + adminScopes
				}
				acct, err := app.login(ctx, server, scopes, admin, browser || admin, noQR, port)
				if err != nil {
					return err
				}
				if nextcloud {
					return app.loginNextcloud(ctx, acct, noQR)
				}
				if acct.Info.IsAloha && app.InIsTTY() && app.OutIsTTY() && !app.Flags.Quiet {
					answer, err := app.ask(ctx, "\nAlso sign in to Nextcloud, for attaching from your Files and for drafts on all your devices? [y/N] ")
					if err != nil && !errors.Is(err, io.EOF) {
						return err
					}
					if a := strings.ToLower(answer); a == "y" || a == "yes" {
						return app.loginNextcloud(ctx, acct, noQR)
					}
					app.Info("You can do that later with `aloha login --nextcloud`.")
				}
				return nil
			}
			switch {
			case len(args) == 1:
				return signIn(args[0])
			case nextcloud:
				return app.loginNextcloud(ctx, nil, noQR)
			case !app.InIsTTY():
				return usageErr("which server? `aloha login SERVER`, or `aloha servers` to find one")
			case app.isNew():
				return app.welcome(ctx, signIn)
			}
			server, err := app.ask(ctx, "Server address: ")
			if errors.Is(err, io.EOF) || server == "" {
				return usageErr("no server given")
			} else if err != nil {
				return err
			}
			return signIn(server)
		},
	}
	f := cmd.Flags()
	f.BoolVar(&browser, "browser", false, "sign in with a browser on this machine")
	f.BoolVar(&admin, "admin", false, "also ask for the moderation scopes (browser only)")
	f.BoolVar(&nextcloud, "nextcloud", false, "add a Nextcloud app password, for attaching from your Files and for syncing drafts")
	f.BoolVar(&noQR, "no-qr", false, "do not draw a QR code for the sign-in link")
	f.StringVar(&scopes, "scopes", "", "OAuth scopes to ask for (default \""+defaultScopes+"\")")
	f.IntVar(&port, "port", 0, "loopback port for --browser (default: any free port)")
	return cmd
}

func (a *App) login(ctx context.Context, server, scopes string, admin, browser, noQR bool, port int) (*store.Account, error) {
	if admin && a.Flags.Insecure {
		return nil, usageErr("--insecure is refused for an admin sign-in")
	}
	a.Info("Looking up %s …", server)
	info, err := api.Probe(ctx, server, a.Flags.Insecure)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(info.APIBase, "http://") && !a.Flags.Insecure {
		host := strings.TrimPrefix(info.APIBase, "http://")
		if i := strings.IndexByte(host, '/'); i >= 0 {
			host = host[:i]
		}
		if !api.IsLoopbackHost(host) {
			return nil, usageErr("plain http is only used for this machine; pass --insecure for a test server")
		}
	}
	kind := "a Mastodon-compatible server"
	if info.IsAloha {
		kind = "Aloha Social"
	}
	if title := strings.TrimSpace(info.Title); title != "" && !strings.EqualFold(title, kind) {
		a.Info("Found %s (%s).", title, kind)
	} else {
		a.Info("Found %s.", kind)
	}
	c, err := api.New(info.APIBase)
	if err != nil {
		return nil, err
	}
	c.HTTP = a.httpClient()
	c.Debug = a.debugWriter()

	var app *auth.App
	var tok *auth.Token
	if !browser && info.OAuth.Device != "" {
		app, tok, err = a.deviceLogin(ctx, c, info, scopes, noQR)
		if errors.Is(err, auth.ErrNoDeviceFlow) {
			a.Info("This server has no sign-in with a code; using the browser.")
			browser = true
		} else if err != nil {
			return nil, err
		}
	} else if !browser {
		a.Info("This server has no sign-in with a code; using the browser.")
		browser = true
	}
	if browser {
		b := &auth.Browser{Port: port, Open: openURL, Show: func(u string, opened bool) {
			if opened {
				a.Info("\nA browser window opened. Approve the sign-in there.")
				a.Info("If it did not, open this address:\n\n  %s\n", u)
			} else {
				a.Info("\nOpen this address in a browser on this machine and approve the sign-in:\n\n  %s\n", u)
			}
			if os.Getenv("SSH_CONNECTION") != "" && port == 0 {
				a.Info("You are connected over SSH: the answer has to reach this machine. If your browser runs\nelsewhere, stop here and see `aloha login --help` for how to forward a port.\n")
			}
			a.Info("Waiting for approval …")
		}}
		app, tok, err = b.SignIn(ctx, c, info, scopes)
		if err != nil {
			return nil, err
		}
	}
	// who is this?
	c.Auth = staticAuth("Bearer " + tok.AccessToken)
	var me api.Account
	if _, err := c.Get(ctx, "/api/v1/accounts/verify_credentials", nil, &me); err != nil {
		return nil, fmt.Errorf("signed in, but the account could not be read: %w", err)
	}
	domain := info.Domain
	if domain == "" {
		domain = strings.TrimPrefix(strings.TrimPrefix(info.APIBase, "https://"), "http://")
		domain = strings.SplitN(domain, "/", 2)[0]
	}
	name := me.Username + "@" + domain
	cfg, err := a.Config()
	if err != nil {
		return nil, err
	}
	acct := &store.Account{
		Name: name, Server: server, UserID: string(me.ID), Username: me.Username, Acct: me.Acct,
		ClientID: app.ClientID, Scopes: tok.Scope, Admin: admin, Insecure: a.Flags.Insecure,
		AddedAt: time.Now().UTC(), Info: *info,
	}
	if acct.Scopes == "" {
		acct.Scopes = scopes
	}
	if old, ok := cfg.Accounts[name]; ok {
		acct.NextcloudUser, acct.DraftSyncOff = old.NextcloudUser, old.DraftSyncOff
	}
	sec := &store.Secret{AccessToken: tok.AccessToken, RefreshToken: tok.RefreshToken, ExpiresAt: tok.ExpiresAt(), ClientSecret: app.ClientSecret}
	if old, err := a.Secrets.Get(name); err == nil {
		sec.NextcloudPassword = old.NextcloudPassword
	}
	if err := a.Secrets.Put(name, sec); err != nil {
		return nil, fmt.Errorf("signed in, but the credentials could not be stored: %w", err)
	}
	cfg.Accounts[name] = acct
	if cfg.Default == "" || len(cfg.Accounts) == 1 {
		cfg.Default = name
	}
	if err := cfg.Save(); err != nil {
		return nil, err
	}
	a.Info("")
	a.Printf("Signed in as %s.\n", a.Theme().Bold.Render(name))
	if cfg.Default != name {
		a.Info("Your default account is still %s; switch with `aloha account use %s`.", cfg.Default, me.Username)
	}
	return acct, nil
}

func (a *App) deviceLogin(ctx context.Context, c *api.Client, info *api.ServerInfo, scopes string, noQR bool) (*auth.App, *auth.Token, error) {
	app, err := auth.Register(ctx, c, info, []string{auth.OOB}, scopes)
	if err != nil {
		return nil, nil, err
	}
	dc, err := auth.StartDevice(ctx, c, info, app, scopes)
	if err != nil {
		return nil, nil, err
	}
	t := a.Theme()
	mins := int(dc.ExpiresIn) / 60
	fmt.Fprintf(a.Err, "\nTo sign in, open  %s\nand enter the code  %s   %s\n",
		t.Link.Render(render.CleanLine(dc.VerificationURI)), t.Heading.Render(render.CleanLine(dc.UserCode)), t.Faint.Render(fmt.Sprintf("(expires in %d minutes)", mins)))
	if dc.VerificationURIComplete != "" {
		fmt.Fprintf(a.Err, "\nOr open this link, which has the code in it:\n  %s\n", t.Link.Render(render.CleanLine(dc.VerificationURIComplete)))
		if !noQR && isTTY(a.Err) && !a.Flags.Plain {
			fmt.Fprintln(a.Err)
			qrterminal.GenerateWithConfig(dc.VerificationURIComplete, qrterminal.Config{
				Level: qrterminal.L, Writer: a.Err, HalfBlocks: true,
				BlackChar: qrterminal.BLACK_BLACK, WhiteBlackChar: qrterminal.WHITE_BLACK,
				WhiteChar: qrterminal.WHITE_WHITE, BlackWhiteChar: qrterminal.BLACK_WHITE, QuietZone: 1,
			})
		}
	}
	fmt.Fprintln(a.Err, "\nWaiting for approval … (Ctrl-C to cancel)")
	tok, err := auth.PollDevice(ctx, c, info, app, dc)
	if err != nil {
		return nil, nil, err
	}
	return app, tok, nil
}

func (a *App) loginNextcloud(ctx context.Context, acct *store.Account, noQR bool) error {
	if acct == nil {
		var err error
		if _, acct, err = a.Client(ctx); err != nil {
			return err
		}
	}
	if !acct.Info.IsAloha {
		return errUnsupported("The Nextcloud sign-in")
	}
	c, err := api.New(acct.Info.APIBase)
	if err != nil {
		return err
	}
	c.HTTP = a.httpClient()
	c.Debug = a.debugWriter()
	lf, err := auth.StartNextcloud(ctx, c)
	if err != nil {
		return err
	}
	t := a.Theme()
	fmt.Fprintf(a.Err, "\nTo give Aloha Social CLI access to your Nextcloud, open\n  %s\nand grant access.\n", t.Link.Render(render.CleanLine(lf.Login)))
	if !noQR && isTTY(a.Err) && !a.Flags.Plain {
		fmt.Fprintln(a.Err)
		qrterminal.GenerateHalfBlock(lf.Login, qrterminal.L, a.Err)
	}
	fmt.Fprintln(a.Err, "\nWaiting … (Ctrl-C to cancel)")
	ap, err := auth.PollNextcloud(ctx, c, lf)
	if err != nil {
		return err
	}
	sec, err := a.Secrets.Get(acct.Name)
	if err != nil {
		return err
	}
	sec.NextcloudPassword = ap.AppPassword
	if err := a.Secrets.Put(acct.Name, sec); err != nil {
		return err
	}
	cfg, err := a.Config()
	if err != nil {
		return err
	}
	if stored, ok := cfg.Accounts[acct.Name]; ok {
		stored.NextcloudUser = ap.LoginName
	}
	if err := cfg.Save(); err != nil {
		return err
	}
	if a.client != nil && a.account.Name == acct.Name {
		a.client.Nextcloud = &api.BasicAuth{User: ap.LoginName, Password: ap.AppPassword}
	}
	a.Printf("Nextcloud access added for %s (as %s).\n", acct.Name, render.CleanLine(ap.LoginName))
	return nil
}

func newLogoutCmd(app *App) *cobra.Command {
	var all bool
	cmd := &cobra.Command{
		Use:   "logout [ACCOUNT]",
		Short: "Sign out: revoke the token on the server and forget it here",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := app.Config()
			if err != nil {
				return err
			}
			var names []string
			switch {
			case all:
				names = cfg.Names()
				if len(names) == 0 {
					return store.ErrNotSignedIn
				}
				if err := app.confirm(fmt.Sprintf("Sign out of all %d accounts?", len(names))); err != nil {
					return err
				}
			case len(args) == 1:
				acct, err := cfg.Find(args[0])
				if err != nil {
					return err
				}
				names = []string{acct.Name}
			default:
				acct, err := cfg.Current(app.accountName())
				if err != nil {
					return err
				}
				names = []string{acct.Name}
			}
			for _, n := range names {
				app.logoutOne(cmd.Context(), cfg, n)
			}
			return cfg.Save()
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "sign out of every account")
	return cmd
}

func (a *App) logoutOne(ctx context.Context, cfg *store.Config, name string) {
	acct := cfg.Accounts[name]
	if sec, err := a.Secrets.Get(name); err == nil && acct != nil {
		c, err := api.New(acct.Info.APIBase)
		if err == nil {
			c.HTTP = a.httpClient()
			c.Debug = a.debugWriter()
			if err := auth.Revoke(ctx, c, &acct.Info, acct.ClientID, sec.ClientSecret, sec.AccessToken); err != nil {
				a.Warn("the server did not confirm the sign-out of %s: %v", name, err)
			}
			if sec.NextcloudPassword != "" && acct.NextcloudUser != "" {
				c.Nextcloud = &api.BasicAuth{User: acct.NextcloudUser, Password: sec.NextcloudPassword}
				if err := auth.DeleteAppPassword(ctx, c); err != nil {
					a.Warn("the Nextcloud app password of %s could not be deleted on the server: %v", name, err)
				}
			}
		}
	}
	if err := a.Secrets.Delete(name); err != nil {
		a.Warn("could not delete the stored credentials of %s: %v", name, err)
	}
	delete(cfg.Accounts, name)
	if cfg.Default == name {
		cfg.Default = ""
		if names := cfg.Names(); len(names) > 0 {
			cfg.Default = names[0]
		}
	}
	a.Printf("Signed out of %s.\n", name)
}

func newAccountCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "account",
		Aliases: []string{"accounts"},
		Short:   "List, switch and remove signed-in accounts",
	}
	cmd.AddCommand(&cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List the accounts signed in on this machine",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := app.Config()
			if err != nil {
				return err
			}
			if app.Flags.JSON {
				type row struct {
					Name      string `json:"name"`
					Default   bool   `json:"default"`
					Server    string `json:"server"`
					Software  string `json:"software"`
					Admin     bool   `json:"admin"`
					Nextcloud bool   `json:"nextcloud"`
				}
				rows := []row{}
				for _, n := range cfg.Names() {
					ac := cfg.Accounts[n]
					rows = append(rows, row{n, n == cfg.Default, ac.Info.APIBase, ac.Info.Software, ac.Admin, ac.NextcloudUser != ""})
				}
				return app.PrintJSON(rows)
			}
			if len(cfg.Accounts) == 0 {
				app.Info("No accounts. Run `aloha` to get started, or `aloha login SERVER`.")
				return nil
			}
			t := app.Theme()
			for _, n := range cfg.Names() {
				ac := cfg.Accounts[n]
				mark := "  "
				if n == cfg.Default {
					mark = t.Accent.Render(t.Sym("● ", "* "))
				}
				var bits []string
				if ac.Info.IsAloha {
					bits = append(bits, "Aloha Social")
				} else {
					bits = append(bits, ac.Info.Software)
				}
				if ac.Admin {
					bits = append(bits, "moderator scopes")
				}
				if ac.NextcloudUser != "" {
					bits = append(bits, "Nextcloud")
				}
				app.Printf("%s%s  %s\n", mark, t.Bold.Render(n), t.Faint.Render(strings.Join(bits, " · ")))
			}
			app.Info("\nCredentials are kept in: %s", app.Secrets.Backend())
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "use ACCOUNT",
		Short: "Make an account the default",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := app.Config()
			if err != nil {
				return err
			}
			ac, err := cfg.Find(args[0])
			if err != nil {
				return err
			}
			cfg.Default = ac.Name
			if err := cfg.Save(); err != nil {
				return err
			}
			app.Printf("Now using %s.\n", ac.Name)
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "remove ACCOUNT",
		Short: "Forget an account on this machine without signing out on the server",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := app.Config()
			if err != nil {
				return err
			}
			ac, err := cfg.Find(args[0])
			if err != nil {
				return err
			}
			if err := app.Secrets.Delete(ac.Name); err != nil {
				app.Warn("%v", err)
			}
			delete(cfg.Accounts, ac.Name)
			if cfg.Default == ac.Name {
				cfg.Default = ""
			}
			if err := cfg.Save(); err != nil {
				return err
			}
			app.Printf("Removed %s from this machine. It is still listed under Authorized apps on the server; use `aloha logout` to sign out there too.\n", ac.Name)
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "whoami",
		Short: "Show the current account",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, acct, err := app.Client(cmd.Context())
			if err != nil {
				return err
			}
			var raw []byte
			var me api.Account
			r, err := c.Get(cmd.Context(), "/api/v1/accounts/verify_credentials", nil, &me)
			if err != nil {
				return err
			}
			raw = r.Body
			if app.Flags.JSON {
				return app.PrintJSON(raw)
			}
			t := app.Theme()
			app.Printf("%s %s\n", t.Bold.Render(render.CleanLine(me.Name())), t.Handle.Render("@"+render.CleanLine(me.Acct)+" on "+acct.Info.Domain))
			kind := acct.Info.Software
			if acct.Info.IsAloha {
				kind = "Aloha Social"
			}
			app.Printf("%s\n", t.Faint.Render(fmt.Sprintf("%s %s · scopes: %s", kind, acct.Info.SoftwareVersion, acct.Scopes)))
			return nil
		},
	})
	return cmd
}

// openURL opens a URL with the system's handler; tests replace it.
var openURL = func(u string) error {
	if os.Getenv("ALOHA_NO_BROWSER") == "1" {
		return errors.New("disabled")
	}
	return openWithSystem(u)
}
