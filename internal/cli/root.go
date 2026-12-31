// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alohasocial/cli/internal/render"
	"github.com/alohasocial/cli/internal/termimg"
)

// Command groups, in the order `aloha help` shows them.
const (
	GroupRead    = "read"
	GroupWrite   = "write"
	GroupActive  = "activity"
	GroupProfile = "profile"
	GroupMod     = "mod"
	GroupAccount = "account"
	GroupTools   = "tools"
)

var groups = []*cobra.Group{
	{ID: GroupRead, Title: "Reading:"},
	{ID: GroupWrite, Title: "Writing:"},
	{ID: GroupActive, Title: "Activities and messages:"},
	{ID: GroupProfile, Title: "Profile and relations:"},
	{ID: GroupMod, Title: "Moderation (moderators only):"},
	{ID: GroupAccount, Title: "Signing in:"},
	{ID: GroupTools, Title: "Tools:"},
}

type factory struct {
	group string
	make  func(*App) *cobra.Command
}

var registry []factory

// register adds a top-level command. Each command file calls it from init().
func register(group string, f func(*App) *cobra.Command) {
	registry = append(registry, factory{group, f})
}

// alohaOnly marks a command as needing an Aloha Social server.
const alohaOnlyKey = "aloha-only"

func alohaOnly(c *cobra.Command) *cobra.Command {
	if c.Annotations == nil {
		c.Annotations = map[string]string{}
	}
	c.Annotations[alohaOnlyKey] = "true"
	return c
}

// NewRoot builds the command tree for app.
func NewRoot(app *App) *cobra.Command {
	root := &cobra.Command{
		Use:   "aloha",
		Short: "Aloha Social in your terminal",
		Long: `aloha reads and writes Aloha Social, and any Mastodon-compatible server,
from the command line: feeds, posts, Activities, direct messages, profiles,
lists and moderation. Run ` + "`aloha tui`" + ` for the full-screen client.

Posts and accounts can be named by id, by URL, or as @N: the Nth item of
the last listing you printed (for example ` + "`aloha favorite @3`" + `).

On a machine nobody has signed in on yet, ` + "`aloha`" + ` alone shows the ways to
get started.`,
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			return app.prepare(cmd)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if app.canWelcome() {
				return app.welcome(cmd.Context(), app.signInHere(cmd.Context()))
			}
			return cmd.Help()
		},
	}
	root.SetOut(app.Out)
	root.SetErr(app.Err)
	f := root.PersistentFlags()
	f.StringVarP(&app.Flags.Account, "account", "a", "", "account to use (user@server); the default is set with: aloha account use")
	f.BoolVar(&app.Flags.JSON, "json", false, "print the server's JSON instead of text")
	f.BoolVar(&app.Flags.NoColor, "no-color", false, "no colour (also NO_COLOR=1)")
	f.BoolVar(&app.Flags.NoImages, "no-images", false, "never draw pictures inline")
	f.BoolVar(&app.Flags.Plain, "plain", false, "plain text: no colour, symbols or box drawing (screen readers)")
	f.BoolVarP(&app.Flags.Quiet, "quiet", "q", false, "print only results, no progress")
	f.BoolVar(&app.Flags.Debug, "debug", false, "log requests to stderr (tokens are redacted)")
	f.BoolVarP(&app.Flags.Yes, "yes", "y", false, "do not ask for confirmation")
	f.BoolVar(&app.Flags.Insecure, "insecure", false, "allow plain http to a test server (never for admin sign-in)")
	f.BoolVarP(&app.Flags.Expand, "expand", "x", false, "show content behind content warnings and sensitive media")
	root.SetFlagErrorFunc(func(c *cobra.Command, err error) error {
		return &ExitError{Code: ExitUsage, Err: err}
	})
	for _, g := range groups {
		root.AddGroup(g)
	}
	for _, f := range registry {
		c := f.make(app)
		c.GroupID = f.group
		root.AddCommand(c)
	}
	guardGroups(root)
	root.SetCompletionCommandGroupID(GroupTools)
	root.SetHelpCommandGroupID(GroupTools)
	hideForServer(app, root)
	return root
}

// hideForServer hides Aloha-only commands when the current account is on
// another server. Reading the config is cheap; nothing goes over the network.
func hideForServer(app *App, root *cobra.Command) {
	cfg, err := app.Config()
	if err != nil {
		return
	}
	acct, err := cfg.Current(app.accountName())
	if err != nil || acct.Info.IsAloha {
		return
	}
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Annotations[alohaOnlyKey] == "true" {
			c.Hidden = true
		}
		for _, s := range c.Commands() {
			walk(s)
		}
	}
	walk(root)
}

const groupKey = "group"

// guardGroups gives every command that only groups subcommands an action:
// its help when run bare, and a usage error (exit 2) for an unknown
// subcommand. Cobra would print the help and exit 0 for a typo, so a script
// could not tell `aloha lists crate x` failed.
func guardGroups(c *cobra.Command) {
	for _, s := range c.Commands() {
		if s.HasSubCommands() && s.Run == nil && s.RunE == nil {
			if s.Annotations == nil {
				s.Annotations = map[string]string{}
			}
			s.Annotations[groupKey] = "true"
			s.Args = cobra.ArbitraryArgs
			s.RunE = func(cmd *cobra.Command, args []string) error {
				if len(args) > 0 {
					return usageErr("unknown command %q for %q; see `%s --help`", args[0], cmd.CommandPath(), cmd.CommandPath())
				}
				return cmd.Help()
			}
		}
		guardGroups(s)
	}
}

// prepare runs before every command.
func (a *App) prepare(cmd *cobra.Command) error {
	if cmd.Annotations[groupKey] == "true" {
		return nil
	}
	for c := cmd; c != nil; c = c.Parent() {
		if c.Annotations[alohaOnlyKey] == "true" {
			if err := a.requireAloha(cmd.Context(), c.CommandPath()); err != nil {
				return err
			}
			break
		}
	}
	cfg, _ := a.Config()
	mode, cacheMB := "auto", 0
	if cfg != nil {
		if cfg.UI.Images != "" {
			mode = cfg.UI.Images
		}
		cacheMB = cfg.UI.CacheMB
		switch cfg.UI.TimeFormat {
		case "", "relative":
			render.Absolute = false
		case "absolute":
			render.Absolute = true
		default:
			a.Warn("time_format = %q in config.toml: use \"relative\" or \"absolute\"", cfg.UI.TimeFormat)
		}
	}
	if a.Flags.NoImages || a.Flags.Plain || a.Flags.JSON || os.Getenv("ALOHA_IMAGES") == "off" {
		mode = "off"
	}
	if mode != "off" && a.OutIsTTY() && a.Images == nil {
		a.Images = termimg.New(a.Paths.Cache, cacheMB, mode, a.Out)
	}
	return nil
}

// requireAloha fails with exit 7 when the current account's server is not Aloha Social.
func (a *App) requireAloha(ctx context.Context, command string) error {
	_, acct, err := a.Client(ctx)
	if err != nil {
		return nil // let the command report the sign-in problem itself
	}
	if !acct.Info.IsAloha {
		return errUnsupported("`" + command + "`")
	}
	return nil
}

var cobraUsagePrefixes = []string{
	"unknown command", "unknown flag", "unknown shorthand", "accepts ", "requires at least",
	"requires at most", "invalid argument", "flag needs", "required flag", "if any flags",
}

// Main runs the CLI and returns the process exit code.
func Main() int {
	app := NewApp()
	root := NewRoot(app)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err := root.ExecuteContext(ctx)
	if err == nil {
		return ExitOK
	}
	if errors.Is(err, context.Canceled) {
		return 130
	}
	code := ExitCode(err)
	if code == ExitGeneral {
		for _, p := range cobraUsagePrefixes {
			if strings.HasPrefix(err.Error(), p) {
				code = ExitUsage
			}
		}
	}
	fmt.Fprintln(app.Err, "aloha: "+Explain(err))
	if code == ExitUsage && !strings.Contains(err.Error(), "--yes") {
		fmt.Fprintln(app.Err, "Run `aloha help` or `aloha COMMAND --help` for usage.")
	}
	return code
}
