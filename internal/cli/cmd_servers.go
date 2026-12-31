// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/spf13/cobra"

	"github.com/alohasocial/cli/internal/directory"
	"github.com/alohasocial/cli/internal/render"
)

func init() {
	register(GroupAccount, newServersCmd)
}

// newDirectory makes the client of the Aloha Directory; tests replace it.
var newDirectory = directory.New

func newServersCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "servers",
		Aliases: []string{"server"},
		Short:   "Find a server to join, in the Aloha Directory",
		Long: `Find a server to join. The Aloha Directory (` + directory.Website + `)
checks servers and publishes a signed list of them; ` + "`aloha servers`" + ` shows it,
the servers you can join now first. No sign-in is needed.

The list is fetched only when you run one of these commands, and nothing about
you is sent: sorting and filtering happen on this machine. Servers that share
the language of your system come first.`,
		Example: `  aloha servers
  aloha servers --bluesky --language de
  aloha servers show social.example.org
  aloha servers join social.example.org`,
	}
	var bluesky, all bool
	var language string
	var limit int
	list := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List the servers, those you can join now first",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("language") && !directory.IsLanguage(language) {
				return usageErr("--language takes a language code such as de or en")
			}
			if limit < 1 {
				return usageErr("--limit must be 1 or more")
			}
			l, err := app.serverList(cmd.Context())
			if err != nil {
				return err
			}
			found := directory.Choose(l.Servers, directory.Choice{Prefer: systemLanguage(), Language: language, Bluesky: bluesky})
			shown := found
			if !all && len(shown) > limit {
				shown = shown[:limit]
				defer app.Info("%d of %d servers shown; --all shows every one.", limit, len(found))
			}
			if app.Flags.JSON {
				return app.PrintJSON(shown)
			}
			switch {
			case len(l.Servers) == 0:
				app.Info("No servers are listed yet. The list is also at %s.\nIf you know a server, sign in with `aloha login SERVER`.", directory.Website)
			case len(found) == 0:
				app.Info("No listed server matches. `aloha servers` shows all of them.")
			default:
				app.printServers(shown)
			}
			return nil
		},
	}
	for _, c := range []*cobra.Command{cmd, list} {
		f := c.Flags()
		f.BoolVar(&bluesky, "bluesky", false, "only servers that support Bluesky")
		f.StringVar(&language, "language", "", "only servers in this language (a code such as de or en)")
		f.IntVarP(&limit, "limit", "n", 20, "how many servers to show")
		f.BoolVar(&all, "all", false, "show every server")
	}
	cmd.Args, cmd.RunE = cobra.NoArgs, list.RunE
	cmd.AddCommand(list)

	cmd.AddCommand(&cobra.Command{
		Use:     "show SERVER",
		Short:   "Show a listed server: its rules, terms, privacy policy and who runs it",
		Example: "  aloha servers show social.example.org",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := app.findServer(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if app.Flags.JSON {
				return app.PrintJSON(s)
			}
			app.printServer(s)
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "join SERVER",
		Short: "Open the sign-up page of a listed server",
		Long: `Open the sign-up page of a listed server in the browser, or print its address
where there is none. The server is asked first whether it still takes new
accounts. The page has to be an https page on that server; anything else is
not opened.

With --json nothing is opened: the address is part of the output.

When you have your account, sign in with ` + "`aloha login SERVER`" + `.`,
		Example: "  aloha servers join social.example.org",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return app.joinServer(cmd.Context(), args[0])
		},
	})
	return cmd
}

// systemLanguage is the language of the person's locale, English when there is none.
func systemLanguage() string {
	for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := os.Getenv(k); v != "" {
			l, _, _ := strings.Cut(v, ".")
			if l = strings.ReplaceAll(l, "_", "-"); directory.IsLanguage(l) {
				return l
			}
			break
		}
	}
	return "en"
}

// serverList fetches the list and says so when it is not today's.
func (a *App) serverList(ctx context.Context) (*directory.List, error) {
	c := newDirectory(a.Paths.State)
	c.Debug = a.debugWriter()
	l, err := c.Servers(ctx)
	if errors.Is(err, directory.ErrNoList) {
		return nil, &ExitError{Code: ExitNetwork, Err: fmt.Errorf("the server list of the Aloha Directory could not be loaded; see %s, or sign in to a server you know with `aloha login SERVER`", directory.Website)}
	}
	if err != nil {
		return nil, err
	}
	day := l.Issued.Local().Format("Jan 2, 2006")
	if l.Stale != nil {
		a.Warn("the server list could not be renewed; this is the one of %s", day)
	} else if l.Expired {
		a.Warn("the server list is of %s and may be out of date", day)
	}
	return l, nil
}

// findServer looks up one listed server by its host name.
func (a *App) findServer(ctx context.Context, ref string) (*directory.Server, error) {
	domain := strings.ToLower(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(ref), "https://"), "/"))
	l, err := a.serverList(ctx)
	if err != nil {
		return nil, err
	}
	servers := directory.Choose(l.Servers, directory.Choice{Prefer: systemLanguage()})
	i := slices.IndexFunc(servers, func(s directory.Server) bool { return s.Domain == domain })
	if i < 0 {
		return nil, &ExitError{Code: ExitNotFound, Err: fmt.Errorf("%s is not listed in the Aloha Directory; `aloha servers` shows what is", domain)}
	}
	return &servers[i], nil
}

func (a *App) joinServer(ctx context.Context, ref string) error {
	s, err := a.findServer(ctx, ref)
	if err != nil {
		return err
	}
	refused := func(why string) error {
		return &ExitError{Code: ExitRefused, Err: fmt.Errorf("%s %s; `aloha servers` shows the others. If you have an account there, sign in with `aloha login %s`", s.Domain, why, s.Domain)}
	}
	if s.Signup.Capacity == "full" {
		return refused("is full")
	}
	if !s.Joinable {
		return refused("takes no new accounts at the moment")
	}
	c := newDirectory(a.Paths.State)
	c.Debug = a.debugWriter()
	r, err := c.Registration(ctx, s.Domain)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return &ExitError{Code: ExitNetwork, Err: fmt.Errorf("%s could not be asked whether it takes new accounts, so nothing was opened: %w", s.Domain, err)}
	}
	if !r.Enabled {
		return refused("no longer takes new accounts")
	}
	if r.URL == "" {
		return &ExitError{Code: ExitNetwork, Err: fmt.Errorf("%s named no sign-up page of its own, so nothing was opened", s.Domain)}
	}
	if a.Flags.JSON {
		return a.PrintJSON(struct {
			Domain   string `json:"domain"`
			URL      string `json:"url"`
			Approval bool   `json:"approval_required"`
		}{s.Domain, r.URL, r.Approval})
	}
	if err := a.open(r.URL); err != nil {
		return err
	}
	if r.Approval {
		a.Info("New accounts there have to be approved, so it may take a while until you can sign in.")
	}
	a.Info("When you have your account, sign in with `aloha login %s`.", s.Domain)
	return nil
}

// signupLabel says how to get an account, in full and as short as the table has it.
func signupLabel(s *directory.Server) (long, short string) {
	switch {
	case s.Signup.State != "open":
		return "Closed", "Closed"
	case s.Signup.Mode == "open":
		return "Open sign-up", "Open"
	}
	return "Sign-up with approval", "Approval"
}

func placesLabel(s *directory.Server) (long, short string) {
	switch s.Signup.Capacity {
	case "plenty":
		return "Plenty of places", "Plenty"
	case "some":
		return "Places available", "Available"
	case "few":
		return "A few places left", "A few left"
	case "full":
		return "Full", "Full"
	}
	return "Not stated", "Not stated"
}

func blueskyLabel(s *directory.Server) (long, short string) {
	if s.Bluesky {
		return "Works with Bluesky", "yes"
	}
	return "No Bluesky", "no"
}

func languageNames(s *directory.Server) string {
	var names []string
	for _, l := range s.Languages {
		names = append(names, directory.LanguageName(l))
	}
	if len(names) == 0 {
		return "Not stated"
	}
	return strings.Join(names, ", ")
}

// Columns of the table, and the widths that names and languages keep when
// they have to be cut to fit the terminal.
const (
	colName, colLanguages     = 1, 2
	leastName, leastLanguages = 12, 12
	colGap                    = 2
)

// printServers draws the table, or a few lines per server where it does not
// fit and for screen readers.
func (a *App) printServers(servers []directory.Server) {
	t := a.Theme()
	if t.Plain {
		a.printServerBlocks(servers)
		return
	}
	rows := [][]string{{"SERVER", "NAME", "LANGUAGES", "SIGN-UP", "PLACES", "BLUESKY"}}
	for i := range servers {
		s := &servers[i]
		_, signup := signupLabel(s)
		_, places := placesLabel(s)
		_, bluesky := blueskyLabel(s)
		rows = append(rows, []string{s.Domain, s.Name, languageNames(s), signup, places, bluesky})
	}
	w := make([]int, len(rows[0]))
	total := 2 + colGap*(len(w)-1)
	for i := range w {
		for _, r := range rows {
			w[i] = max(w[i], ansi.StringWidth(r[i]))
		}
		total += w[i]
	}
	if a.OutIsTTY() {
		for _, c := range []struct{ col, least int }{{colLanguages, leastLanguages}, {colName, leastName}} {
			if over := total - a.Width(); over > 0 {
				cut := min(over, max(0, w[c.col]-c.least))
				w[c.col] -= cut
				total -= cut
			}
		}
		if total > a.Width() {
			a.printServerBlocks(servers)
			return
		}
	}
	for n, r := range rows {
		mark := "  "
		if n > 0 && servers[n-1].Suggested {
			mark = t.Accent.Render("● ")
		}
		var b strings.Builder
		for i, cell := range r {
			cell = ansi.Truncate(cell, w[i], "…")
			if i < len(r)-1 {
				cell += strings.Repeat(" ", w[i]-ansi.StringWidth(cell)+colGap)
			}
			switch {
			case n == 0:
				cell = t.Faint.Render(cell)
			case i == 0:
				cell = t.Bold.Render(cell)
			case !servers[n-1].Joinable:
				cell = t.Faint.Render(cell)
			}
			b.WriteString(cell)
		}
		a.Printf("%s%s\n", mark, b.String())
	}
	if servers[0].Suggested {
		a.Printf("\n%s\n", t.Accent.Render("● ")+"Suggested")
	}
	a.serverHint()
}

func (a *App) printServerBlocks(servers []directory.Server) {
	t := a.Theme()
	for i := range servers {
		s := &servers[i]
		head := t.Bold.Render(s.Name) + " " + t.Handle.Render(s.Domain)
		if s.Suggested {
			head += " " + t.Accent.Render(t.Sym("● ", "- ")+"Suggested")
		}
		a.Printf("%s\n", head)
		if s.Description != "" {
			a.Printf("%s", t.Wrap(s.Description, t.Width-4, "    "))
		}
		facts := []string{languageNames(s)}
		if s.Region.Hosting != "" {
			facts = append(facts, directory.CountryName(s.Region.Hosting))
		}
		signup, _ := signupLabel(s)
		places, _ := placesLabel(s)
		bluesky, _ := blueskyLabel(s)
		facts = append(facts, signup, places, bluesky)
		a.Printf("%s\n", t.Wrap(t.Muted.Render(strings.Join(facts, t.Sym(" · ", "; "))), t.Width-4, "    "))
	}
	a.serverHint()
}

func (a *App) serverHint() {
	a.Info("Details: `aloha servers show SERVER`. To get an account: `aloha servers join SERVER`.")
}

func (a *App) printServer(s *directory.Server) {
	t := a.Theme()
	a.Printf("%s %s\n", t.Bold.Render(s.Name), t.Handle.Render(s.Domain))
	if s.Description != "" {
		a.Printf("%s", t.Wrap(s.Description, t.Width, ""))
	}
	if s.LongDescription != "" {
		a.Printf("\n%s", t.Wrap(s.LongDescription, t.Width, ""))
	}
	a.Printf("\n")
	row := func(label, value string) {
		if value != "" {
			a.Printf("  %s %s\n", t.Muted.Render(fmt.Sprintf("%-15s", label)), value)
		}
	}
	country := ""
	if s.Region.Hosting != "" {
		country = directory.CountryName(s.Region.Hosting)
	}
	signup, _ := signupLabel(s)
	places, _ := placesLabel(s)
	bluesky, _ := blueskyLabel(s)
	row("Languages", languageNames(s))
	row("Country", country)
	row("Sign-up", signup)
	row("Places", places)
	row("Bluesky", bluesky)
	if s.MinAge > 0 {
		row("Minimum age", fmt.Sprint(s.MinAge))
	}
	row("Run by", s.Operator.Name)
	link := func(u string) string {
		if u == "" {
			return ""
		}
		return t.Link.Render(u)
	}
	row("Their website", link(s.Operator.Website))
	row("Terms", link(s.TermsURL))
	row("Privacy policy", link(s.PrivacyURL))
	if len(s.Rules) > 0 {
		a.Printf("\n%s\n", t.Heading.Render("Rules"))
		for i, r := range s.Rules {
			a.Printf("%s", t.Wrap(fmt.Sprintf("%d. %s", i+1, render.CleanLine(r)), t.Width-2, "  "))
		}
	}
	if s.Joinable {
		a.Info("\nTo get an account: `aloha servers join %s`", s.Domain)
	}
}
