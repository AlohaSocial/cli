// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/text/language"
	"golang.org/x/text/language/display"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/directory"
	"github.com/alohasocial/cli/internal/render"
	"github.com/alohasocial/cli/internal/store"
)

func init() {
	register(GroupAccount, newServersCmd)
}

// newDirectory makes the directory's client; tests replace it.
var newDirectory = func(a *App) *directory.Client {
	return &directory.Client{HTTP: a.httpClient()}
}

// serverAddress is where a listed server is reached; tests put their own there.
var serverAddress = func(domain string) string { return domain }

func newServersCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "servers [DOMAIN]",
		Short: "Find a server with free accounts",
		Long: `List the servers in the Aloha Directory that offer free accounts, or show
one of them in full: its country, who runs it, its contact address, whether it
works with Bluesky, and its rules.

The list is signed by the Aloha Directory (` + directory.Website + `), and
the signature is checked before anything is shown.`,
		Example: `  aloha servers
  aloha servers social.example.org
  aloha servers --json | jq -r '.[].domain'`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			list, err := app.serverList(ctx)
			if err != nil {
				return err
			}
			if len(args) == 1 {
				for i := range list.Servers {
					s := &list.Servers[i]
					if !strings.EqualFold(s.Domain, args[0]) {
						continue
					}
					if app.Flags.JSON {
						return app.PrintJSON(s.Raw)
					}
					app.Printf("%s", app.serverDetails(s, app.askServer(ctx, s.Domain)))
					return nil
				}
				return &ExitError{Code: ExitNotFound, Err: fmt.Errorf("%s is not in the Aloha Directory", args[0])}
			}
			servers := app.offered(list)
			if app.Flags.JSON {
				rows := make([]json.RawMessage, len(servers))
				for i, s := range servers {
					rows[i] = s.Raw
				}
				return app.PrintJSON(rows)
			}
			if len(servers) == 0 {
				app.Info("%s", noServers)
				return nil
			}
			for i := range servers {
				if i > 0 {
					app.Printf("\n")
				}
				app.Printf("%s", app.serverSummary(&servers[i], ""))
			}
			app.Info("\nMore about one of them: `aloha servers DOMAIN`. Got an account? `aloha login DOMAIN`.")
			return nil
		},
	}
}

const noServers = "The Aloha Directory lists no server with free accounts right now. Look again later at\n" +
	directory.Website + ", or ask somebody who runs a server for an account."

// serverList reads the directory, and keeps what it accepted.
func (a *App) serverList(ctx context.Context) (*directory.List, error) {
	st := store.LoadDirectory(a.Paths.State)
	list, err := newDirectory(a).Fetch(ctx, st)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &ExitError{Code: ExitNetwork, Err: fmt.Errorf("the Aloha Directory could not be read: %w\nYou can also look at %s in a browser", err, directory.Website)}
	}
	if err := store.SaveDirectory(a.Paths.State, st); err != nil {
		a.Warn("could not keep the server list: %v", err)
	}
	return list, nil
}

// offered are the servers with free accounts, best for this person's language and region first.
func (a *App) offered(list *directory.List) []directory.Server {
	lang, region := "en", ""
	for _, v := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		s, _, _ := strings.Cut(os.Getenv(v), ".")
		if s == "" || s == "C" || s == "POSIX" {
			continue
		}
		if tag, err := language.Parse(strings.ReplaceAll(s, "_", "-")); err == nil {
			b, _ := tag.Base()
			lang = b.String()
			if r, c := tag.Region(); c == language.Exact {
				region = r.String()
			}
			break
		}
	}
	return list.Offer(lang, region)
}

// liveServer is what a server says about itself right now.
type liveServer struct {
	Contact struct {
		Email   string `json:"email"`
		Account *struct {
			Acct string `json:"acct"`
		} `json:"account"`
	} `json:"contact"`
	Registrations struct {
		Enabled          bool   `json:"enabled"`
		ApprovalRequired bool   `json:"approval_required"`
		URL              string `json:"url"`
	} `json:"registrations"`
	Rules []struct {
		Text string `json:"text"`
	} `json:"rules"`

	host string
}

// askServer asks the server itself for what the directory does not carry or
// may have wrong by now. nil when it does not answer.
func (a *App) askServer(ctx context.Context, domain string) *liveServer {
	info, err := api.Probe(ctx, serverAddress(domain), a.Flags.Insecure)
	if err != nil {
		return nil
	}
	c, err := api.New(info.APIBase)
	if err != nil {
		return nil
	}
	c.HTTP = a.httpClient()
	c.Debug = a.debugWriter()
	live := &liveServer{host: c.Base.Host}
	if _, err := c.Get(ctx, "/api/v2/instance", nil, live); err != nil {
		return nil
	}
	return live
}

// signupURL is the page to create an account on, or "" while there is none.
// A page on another host is refused: the directory vouches for this server only.
func (l *liveServer) signupURL() string {
	u, err := url.Parse(l.Registrations.URL)
	if !l.Registrations.Enabled || err != nil || u.Host != l.host ||
		(u.Scheme != "https" && !api.IsLoopbackHost(u.Host)) {
		return ""
	}
	return u.String()
}

func (l *liveServer) contact() string {
	var ways []string
	if e := render.CleanLine(l.Contact.Email); e != "" {
		ways = append(ways, e)
	}
	if ac := l.Contact.Account; ac != nil && ac.Acct != "" {
		ways = append(ways, "@"+render.CleanLine(ac.Acct))
	}
	return strings.Join(ways, ", ")
}

func countryName(code string) string {
	r, err := language.ParseRegion(code)
	if err != nil {
		return render.CleanLine(code)
	}
	if n := display.English.Regions().Name(r); n != "" {
		return n
	}
	return r.String()
}

func languageNames(codes []string) string {
	var names []string
	for _, c := range codes {
		n := render.CleanLine(c)
		if tag, err := language.Parse(c); err == nil {
			if s := display.English.Languages().Name(tag); s != "" {
				n = s
			}
		}
		names = append(names, n)
	}
	return strings.Join(names, ", ")
}

func capacityText(s *directory.Server) string {
	switch {
	case !s.Open():
		return "Not taking new people right now"
	case s.Signup.Capacity == "plenty":
		return "Plenty of places"
	case s.Signup.Capacity == "few":
		return "A few places left"
	}
	return "Places free"
}

func blueskyText(s *directory.Server) string {
	if s.Atproto.Enabled {
		return "Works with Bluesky"
	}
	return "No Bluesky"
}

// serverSummary is one server of a list. mark is its number, when it can be chosen.
func (a *App) serverSummary(s *directory.Server, mark string) string {
	t := a.Theme()
	var b strings.Builder
	indent := strings.Repeat(" ", len(mark))
	fmt.Fprintf(&b, "%s%s  %s\n", t.Accent.Render(mark), t.Bold.Render(render.CleanLine(s.Name)), t.Handle.Render(s.Domain))
	if d := render.CleanLine(s.Description); d != "" {
		b.WriteString(t.Wrap(d, t.Width-len(indent), indent))
	}
	var facts []string
	if s.Region.Hosting != "" {
		facts = append(facts, countryName(s.Region.Hosting))
	}
	if len(s.Languages) > 0 {
		facts = append(facts, languageNames(s.Languages))
	}
	if n := render.CleanLine(s.Operator.Name); n != "" {
		facts = append(facts, "run by "+n)
	}
	facts = append(facts, capacityText(s), blueskyText(s))
	text := t.Wrap(strings.Join(facts, t.Sym(" · ", ", ")), t.Width-len(indent), indent)
	for l := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
		b.WriteString(t.Faint.Render(l) + "\n")
	}
	return b.String()
}

// serverDetails is everything a person decides by. live may be nil.
func (a *App) serverDetails(s *directory.Server, live *liveServer) string {
	t := a.Theme()
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s\n", t.Heading.Render(render.CleanLine(s.Name)), t.Handle.Render(s.Domain))
	about := s.LongDescription
	if about == "" {
		about = s.Description
	}
	for _, p := range strings.Split(render.Clean(about), "\n") {
		if p = strings.TrimSpace(p); p != "" {
			b.WriteString("\n" + t.Wrap(p, t.Width, ""))
		}
	}
	b.WriteString("\n")
	row := func(label, value string) {
		if value = render.CleanLine(value); value != "" {
			fmt.Fprintf(&b, "%s %s\n", t.Muted.Render(fmt.Sprintf("%-12s", label)), value)
		}
	}
	if s.Region.Hosting != "" {
		row("Country", countryName(s.Region.Hosting))
	}
	row("Languages", languageNames(s.Languages))
	operator := s.Operator.Name
	if s.Region.OperatorSeat != "" && s.Region.OperatorSeat != s.Region.Hosting {
		operator += " (" + countryName(s.Region.OperatorSeat) + ")"
	}
	row("Run by", operator)
	row("Website", s.Operator.Website)
	if live != nil {
		row("Contact", live.contact())
	} else {
		row("Contact", "the server did not answer just now")
	}
	signup := capacityText(s)
	if s.Open() {
		if s.Signup.Mode == "approval" {
			signup += "; the moderators approve each new account"
		}
		if s.Signup.EmailRequired {
			signup += "; you need an email address"
		}
	}
	row("Accounts", signup)
	row("Bluesky", blueskyText(s))
	if s.MinAge > 0 {
		row("Minimum age", fmt.Sprint(s.MinAge))
	}
	if s.Account.StorageMB > 0 {
		row("Storage", fmt.Sprintf("%d MB", s.Account.StorageMB))
	}
	if m := s.Moderation; m.Moderators > 0 {
		text := fmt.Sprintf("%d moderators", m.Moderators)
		if m.Moderators == 1 {
			text = "1 moderator"
		}
		if m.ResponseHours > 0 {
			text += fmt.Sprintf(", usually answering within %d hours", m.ResponseHours)
		}
		row("Moderation", text)
	}
	row("Terms", s.TermsURL)
	row("Privacy", s.PrivacyURL)

	rules := s.Rules
	if live != nil && len(live.Rules) > 0 {
		rules = nil
		for _, r := range live.Rules {
			rules = append(rules, r.Text)
		}
	}
	if len(rules) > 0 {
		b.WriteString("\n" + t.Bold.Render("Rules") + "\n")
		for i, r := range rules {
			num := fmt.Sprintf("%2d. ", i+1)
			pad := strings.Repeat(" ", len(num))
			b.WriteString(num + strings.TrimPrefix(t.Wrap(render.CleanLine(r), t.Width-len(pad), pad), pad))
		}
	}
	return b.String()
}
