// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// hostingGuide is the documentation on running an Aloha Social server.
const hostingGuide = "https://aloha.social/docs/admin/"

// isNew says whether nobody has signed in on this machine yet.
func (a *App) isNew() bool {
	if os.Getenv("ALOHA_TOKEN") != "" {
		return false
	}
	cfg, err := a.Config()
	return err == nil && len(cfg.Accounts) == 0
}

// canWelcome says whether to greet somebody: a new person at a terminal, not a script.
func (a *App) canWelcome() bool {
	return a.isNew() && a.InIsTTY() && a.OutIsTTY() && !a.Flags.JSON && !a.Flags.Quiet
}

// signInHere is what `aloha login SERVER` does without any flags.
func (a *App) signInHere(ctx context.Context) func(string) error {
	return func(server string) error {
		_, err := a.login(ctx, server, defaultScopes, false, false, false, 0)
		return err
	}
}

// errBack returns to the menu before.
var errBack = errors.New("back")

// welcome is the first screen: what this is, and the three ways to start.
// Leaving without signing in is no error.
func (a *App) welcome(ctx context.Context, signIn func(server string) error) error {
	t := a.Theme()
	option := func(n, title, text string) {
		fmt.Fprintf(a.Err, "  %s  %s\n     %s\n", t.Accent.Render(n), t.Bold.Render(title), t.Muted.Render(text))
	}
	for {
		fmt.Fprintf(a.Err, "\n%s\n%s\n\n", t.Heading.Render("A calmer and better social network"), "A client for the social web")
		fmt.Fprint(a.Err, "Your account lives on a server, and all the servers are connected: from any of them\nyou can follow and talk to people on all the others. How do you want to start?\n\n")
		option("1", "I have an account", "Sign in to your Aloha Social or Mastodon server.")
		option("2", "Find a server with free accounts", "No account yet? See who offers one, and pick a server you like.")
		option("3", "Run your own server", "Read how to host Aloha Social yourself.")
		answer, err := a.ask(ctx, "\nChoose 1, 2 or 3 (q to quit): ")
		if err == nil {
			switch strings.ToLower(strings.TrimSuffix(answer, ".")) {
			case "1":
				err = a.welcomeSignIn(ctx, signIn)
			case "2":
				err = a.welcomeFind(ctx, signIn)
			case "3":
				a.show("The guide to running your own server", hostingGuide)
				return nil
			case "q", "quit", "exit":
				return nil
			default:
				continue
			}
		}
		if errors.Is(err, errBack) {
			continue
		}
		if errors.Is(err, io.EOF) {
			fmt.Fprintln(a.Err)
			return nil
		}
		return err
	}
}

// show opens an address in the browser, and prints it in any case.
func (a *App) show(what, address string) {
	fmt.Fprintf(a.Err, "\n%s:\n  %s\n", what, a.Theme().Link.Render(address))
	if os.Getenv("SSH_CONNECTION") == "" && openURL(address) == nil {
		fmt.Fprintln(a.Err, "It should open in your browser now.")
	}
}

func (a *App) welcomeSignIn(ctx context.Context, signIn func(string) error) error {
	fmt.Fprint(a.Err, "\nYou type your login and password on your server's own page, never in here.\n\n")
	server, err := a.ask(ctx, "Address of your server, for example cloud.example.com (Enter to go back): ")
	if err != nil {
		return err
	}
	if server == "" {
		return errBack
	}
	return signIn(server)
}

// welcomeFind goes from the list of servers to one of them, its sign-up page and the sign-in.
func (a *App) welcomeFind(ctx context.Context, signIn func(string) error) error {
	fmt.Fprintln(a.Err, "\nAsking the Aloha Directory …")
	list, err := a.serverList(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		a.Warn("%v", err)
		return errBack
	}
	servers := a.offered(list)
	if len(servers) == 0 {
		fmt.Fprintf(a.Err, "\n%s\n", noServers)
		return errBack
	}
	for {
		fmt.Fprintln(a.Err)
		for i := range servers {
			fmt.Fprintln(a.Err, a.serverSummary(&servers[i], fmt.Sprintf("%3d  ", i+1)))
		}
		answer, err := a.ask(ctx, "Number of a server to read more about it (Enter to go back): ")
		if err != nil {
			return err
		}
		if answer == "" {
			return errBack
		}
		n, err := strconv.Atoi(answer)
		if err != nil || n < 1 || n > len(servers) {
			continue
		}
		s := &servers[n-1]
		live := a.askServer(ctx, s.Domain)
		fmt.Fprintf(a.Err, "\n%s\n", a.serverDetails(s, live))
		if live == nil {
			fmt.Fprintf(a.Err, "%s does not answer right now. Try again later, or pick another one.\n", s.Domain)
		} else if signup := live.signupURL(); signup == "" {
			fmt.Fprintf(a.Err, "%s is not taking new people right now. Please pick another one.\n", s.Domain)
		} else {
			answer, err := a.ask(ctx, "Create an account there? [y/N] ")
			if err != nil {
				return err
			}
			if yes := strings.ToLower(answer); yes != "y" && yes != "yes" {
				continue
			}
			a.show("Create your account on this page", signup)
			fmt.Fprintf(a.Err, "\nIf it takes a while until your account is ready, sign in later with `aloha login %s`.\n", s.Domain)
			if _, err := a.ask(ctx, "Press Enter once you have your account, to sign in: "); err != nil {
				return err
			}
			return signIn(serverAddress(s.Domain))
		}
		if _, err := a.ask(ctx, "Press Enter to see the list again: "); err != nil {
			return err
		}
	}
}
