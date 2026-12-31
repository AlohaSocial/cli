// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"bytes"
	"context"
	"os"
	"os/exec"

	"github.com/spf13/cobra"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/store"
	"github.com/alohasocial/cli/internal/tui"
)

func init() {
	register(GroupRead, newTUICmd)
}

func newTUICmd(app *App) *cobra.Command {
	var noMouse bool
	cmd := &cobra.Command{
		Use:   "tui",
		Short: "Open the full-screen terminal client",
		Long: `Open the full-screen client: a sidebar with your feeds, Activities, direct
messages, lists and tags; the timeline; and, on wide terminals, the open
thread beside it. Press ? inside for the keys; they are the web app's
(j/k, l like, b boost, r reply, n new post …).`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if app.Flags.JSON {
				return usageErr("--json does not apply to the TUI")
			}
			if !app.OutIsTTY() || !app.InIsTTY() {
				return usageErr("`aloha tui` needs a terminal")
			}
			ctx := cmd.Context()
			if app.canWelcome() {
				if err := app.welcome(ctx, app.signInHere(ctx)); err != nil {
					return err
				}
				if app.isNew() {
					return nil // looked around and left
				}
			}
			c, acct, err := app.Client(ctx)
			if err != nil {
				return err
			}
			cfg, _ := app.Config()
			var names []string
			plain, mouse, editor := app.Flags.Plain, !noMouse, ""
			if cfg != nil {
				names = cfg.Names()
				plain = plain || cfg.UI.Plain
				mouse = mouse && cfg.UI.Mouse
				editor = cfg.UI.Editor
			}
			// SendPost reports progress on stderr, which would draw over the screen.
			app.Flags.Quiet = true
			opts := tui.Options{
				Client: c, Account: acct, Accounts: names,
				Plain: plain, Mouse: mouse, Editor: editor,
				Open: openURL,
				Switch: func(ctx context.Context, name string) (*api.Client, *store.Account, error) {
					other := NewApp()
					other.Flags = app.Flags
					other.Flags.Account = name
					return other.Client(ctx)
				},
				Post: func(ctx context.Context, c *api.Client, r tui.PostRequest) (*api.Status, error) {
					in := &PostInput{Text: r.Text, SpoilerText: r.SpoilerText, Visibility: r.Visibility,
						InReplyTo: r.InReplyTo, Quote: r.Quote, Media: r.Media}
					_, st, _, err := app.SendPost(ctx, c, in)
					return st, err
				},
				RunCLI: func(ctx context.Context, account string, args []string) (string, error) {
					exe, err := os.Executable()
					if err != nil {
						exe = os.Args[0]
					}
					x := exec.CommandContext(ctx, exe, args...)
					x.Env = append(os.Environ(), "NO_COLOR=1", "ALOHA_ACCOUNT="+account, "ALOHA_IMAGES=off")
					var out bytes.Buffer
					x.Stdout, x.Stderr = &out, &out
					err = x.Run()
					return out.String(), err
				},
			}
			return tui.Run(ctx, opts)
		},
	}
	cmd.Flags().BoolVar(&noMouse, "no-mouse", false, "do not capture the mouse (lets the terminal select text)")
	return cmd
}
