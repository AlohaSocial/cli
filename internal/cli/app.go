// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

// Package cli is the `aloha` command tree.
package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/auth"
	"github.com/alohasocial/cli/internal/render"
	"github.com/alohasocial/cli/internal/store"
)

// Flags are the global flags.
type Flags struct {
	Account  string
	JSON     bool
	NoColor  bool
	NoImages bool
	Plain    bool
	Quiet    bool
	Debug    bool
	Yes      bool
	Insecure bool
	Expand   bool
}

// App is what every command works with.
type App struct {
	Flags   Flags
	Paths   store.Paths
	Out     io.Writer
	Err     io.Writer
	In      io.Reader
	Secrets *store.Secrets

	// Images draws attachments inline; set by the termimg package when the
	// terminal can. nil means placeholders only.
	Images render.ImageFunc

	cfgOnce sync.Once
	cfg     *store.Config
	cfgErr  error

	clientOnce sync.Once
	client     *api.Client
	account    *store.Account
	clientErr  error

	theme *render.Theme

	inTTY bool // tests: treat stdin as a terminal

	lines *bufio.Reader
}

// NewApp makes an App writing to the process's stdio.
func NewApp() *App {
	p := store.DefaultPaths()
	return &App{
		Paths:   p,
		Out:     os.Stdout,
		Err:     os.Stderr,
		In:      os.Stdin,
		Secrets: store.NewSecrets(p.Config),
	}
}

// Config loads config.toml once.
func (a *App) Config() (*store.Config, error) {
	a.cfgOnce.Do(func() { a.cfg, a.cfgErr = store.LoadConfig(a.Paths.Config) })
	return a.cfg, a.cfgErr
}

// OutIsTTY says whether stdout is a terminal.
func (a *App) OutIsTTY() bool { return isTTY(a.Out) }

// InIsTTY says whether stdin is a terminal.
func (a *App) InIsTTY() bool {
	if a.inTTY {
		return true
	}
	if f, ok := a.In.(*os.File); ok {
		return term.IsTerminal(int(f.Fd()))
	}
	return false
}

func isTTY(w io.Writer) bool {
	if os.Getenv("ALOHA_FORCE_TTY") == "1" {
		return true
	}
	if f, ok := w.(*os.File); ok {
		return term.IsTerminal(int(f.Fd()))
	}
	return false
}

// Width is the terminal width, or 80.
func (a *App) Width() int {
	if s := os.Getenv("COLUMNS"); s != "" {
		var n int
		if _, err := fmt.Sscanf(s, "%d", &n); err == nil && n > 20 {
			return n
		}
	}
	if f, ok := a.Out.(*os.File); ok {
		if w, _, err := term.GetSize(int(f.Fd())); err == nil && w > 20 {
			return w
		}
	}
	return 80
}

// Theme is the style set for stdout.
func (a *App) Theme() *render.Theme {
	if a.theme == nil {
		cfg, _ := a.Config()
		plain := a.Flags.Plain || (cfg != nil && cfg.UI.Plain)
		color := a.OutIsTTY() && !a.Flags.NoColor && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
		if os.Getenv("CLICOLOR_FORCE") == "1" {
			color = true
		}
		w := a.Width()
		if w > 100 {
			w = 100
		}
		a.theme = render.NewTheme(a.Out, color, plain, w)
	}
	return a.theme
}

// Printf writes to stdout.
func (a *App) Printf(format string, args ...any) { fmt.Fprintf(a.Out, format, args...) }

// Info writes a progress or status line to stderr, unless --quiet.
func (a *App) Info(format string, args ...any) {
	if !a.Flags.Quiet {
		fmt.Fprintf(a.Err, format+"\n", args...)
	}
}

// Warn always writes to stderr.
func (a *App) Warn(format string, args ...any) {
	fmt.Fprintf(a.Err, "warning: "+format+"\n", args...)
}

// PrintJSON writes raw JSON (as the server sent it) indented, or any value.
func (a *App) PrintJSON(v any) error {
	var b []byte
	switch x := v.(type) {
	case json.RawMessage:
		var tmp any
		if err := json.Unmarshal(x, &tmp); err != nil {
			b = x
		} else {
			b, _ = json.MarshalIndent(tmp, "", "  ")
		}
	case []byte:
		return a.PrintJSON(json.RawMessage(x))
	default:
		var err error
		b, err = json.MarshalIndent(v, "", "  ")
		if err != nil {
			return err
		}
	}
	_, err := fmt.Fprintln(a.Out, string(a.termJSON(b)))
	return err
}

// termJSON makes JSON safe to look at on a terminal. Files and pipes get what
// the server sent.
func (a *App) termJSON(b []byte) []byte {
	if !isTTY(a.Out) {
		return b
	}
	return escapeControls(b)
}

// escapeControls writes DEL and the C1 controls, which some terminals act on,
// as \u escapes. JSON does that by itself only for ESC and its neighbours.
func escapeControls(b []byte) []byte {
	var out strings.Builder
	for _, r := range string(b) {
		if r >= 0x7f && r <= 0x9f {
			fmt.Fprintf(&out, "\\u%04x", r)
		} else {
			out.WriteRune(r)
		}
	}
	return []byte(out.String())
}

// writeRaw writes bytes from the server that are not JSON.
func (a *App) writeRaw(b []byte) error {
	if isTTY(a.Out) {
		b = []byte(render.Clean(string(b)))
	}
	_, err := a.Out.Write(b)
	return err
}

// Client returns an authorized client for the current account.
func (a *App) Client(ctx context.Context) (*api.Client, *store.Account, error) {
	a.clientOnce.Do(func() { a.client, a.account, a.clientErr = a.makeClient() })
	return a.client, a.account, a.clientErr
}

func (a *App) httpClient() *http.Client {
	// no Timeout: it would count a whole upload. api.Client.Idle ends requests that stand still.
	return &http.Client{}
}

func (a *App) debugWriter() io.Writer {
	if a.Flags.Debug || os.Getenv("ALOHA_DEBUG") == "1" {
		return a.Err
	}
	return nil
}

func (a *App) makeClient() (*api.Client, *store.Account, error) {
	// CI: ALOHA_SERVER + ALOHA_TOKEN, no config, no refreshing.
	if tok := os.Getenv("ALOHA_TOKEN"); tok != "" {
		server := os.Getenv("ALOHA_SERVER")
		acct := (*store.Account)(nil)
		if server == "" {
			cfg, err := a.Config()
			if err != nil {
				return nil, nil, err
			}
			if acct, err = cfg.Current(a.accountName()); err != nil {
				return nil, nil, errors.New("ALOHA_TOKEN is set but ALOHA_SERVER is not")
			}
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			info, err := api.Probe(ctx, server, a.Flags.Insecure)
			if err != nil {
				return nil, nil, err
			}
			acct = &store.Account{Name: "env@" + info.Domain, Server: server, Info: *info}
		}
		c, err := api.New(acct.Info.APIBase)
		if err != nil {
			return nil, nil, err
		}
		c.HTTP = a.httpClient()
		c.Debug = a.debugWriter()
		c.Auth = staticAuth("Bearer " + tok)
		return c, acct, nil
	}
	cfg, err := a.Config()
	if err != nil {
		return nil, nil, err
	}
	acct, err := cfg.Current(a.accountName())
	if err != nil {
		return nil, nil, err
	}
	return a.clientFor(acct)
}

// clientFor makes the client for one signed-in account.
func (a *App) clientFor(acct *store.Account) (*api.Client, *store.Account, error) {
	c, err := api.New(acct.Info.APIBase)
	if err != nil {
		return nil, nil, err
	}
	c.HTTP = a.httpClient()
	c.Debug = a.debugWriter()
	ts := &tokenSource{app: a, acct: acct, client: c}
	c.Auth = ts
	if acct.NextcloudUser != "" {
		if sec, err := a.Secrets.Get(acct.Name); err == nil && sec.NextcloudPassword != "" {
			c.Nextcloud = &api.BasicAuth{User: acct.NextcloudUser, Password: sec.NextcloudPassword}
		}
	}
	return c, acct, nil
}

func (a *App) accountName() string {
	if a.Flags.Account != "" {
		return a.Flags.Account
	}
	return os.Getenv("ALOHA_ACCOUNT")
}

type staticAuth string

func (s staticAuth) Authorization(context.Context) (string, error) { return string(s), nil }
func (s staticAuth) Refresh(context.Context, string) (bool, error) { return false, nil }

// tokenSource hands out the stored access token and renews it under a lock
// shared by every aloha process: refresh tokens rotate, and presenting a
// spent one revokes the whole authorization.
type tokenSource struct {
	app    *App
	acct   *store.Account
	client *api.Client

	mu  sync.Mutex
	sec *store.Secret
}

func (t *tokenSource) load() (*store.Secret, error) {
	if t.sec == nil {
		sec, err := t.app.Secrets.Get(t.acct.Name)
		if err != nil {
			return nil, &ExitError{Code: ExitAuth, Err: err}
		}
		t.sec = sec
	}
	return t.sec, nil
}

func (t *tokenSource) Authorization(ctx context.Context) (string, error) {
	t.mu.Lock()
	sec, err := t.load()
	t.mu.Unlock()
	if err != nil {
		return "", err
	}
	if sec.Expired() && sec.RefreshToken != "" {
		if _, err := t.Refresh(ctx, "Bearer "+sec.AccessToken); err != nil {
			return "", err
		}
		t.mu.Lock()
		sec = t.sec
		t.mu.Unlock()
	}
	return "Bearer " + sec.AccessToken, nil
}

func (t *tokenSource) Refresh(ctx context.Context, refused string) (bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	used := strings.TrimPrefix(refused, "Bearer ")
	if t.sec != nil && t.sec.AccessToken != used && !t.sec.Expired() {
		// A request beside this one renewed it while we waited. Renewing once
		// more would end the token that request is about to use.
		return true, nil
	}
	lctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	lock, err := store.AcquireLock(lctx, t.app.Paths.State, t.acct.Name)
	if err != nil {
		return false, fmt.Errorf("another aloha process is renewing the sign-in: %w", err)
	}
	defer lock.Release()
	// Another process may have renewed it while we waited.
	fresh, err := t.app.Secrets.Get(t.acct.Name)
	if err != nil {
		return false, &ExitError{Code: ExitAuth, Err: err}
	}
	if fresh.AccessToken != used && !fresh.Expired() {
		t.sec = fresh
		return true, nil
	}
	if fresh.RefreshToken == "" {
		return false, nil
	}
	plain, err := api.New(t.acct.Info.APIBase)
	if err != nil {
		return false, err
	}
	plain.HTTP = t.client.HTTP
	plain.Debug = t.client.Debug
	tok, err := auth.Refresh(ctx, plain, &t.acct.Info, t.acct.ClientID, fresh.ClientSecret, fresh.RefreshToken)
	if err != nil {
		if api.IsStatus(err, http.StatusBadRequest) || api.IsStatus(err, http.StatusUnauthorized) {
			return false, &ExitError{Code: ExitAuth, Err: fmt.Errorf("the sign-in for %s has ended: run `aloha login %s` again", t.acct.Name, t.acct.Server)}
		}
		return false, err
	}
	fresh.AccessToken = tok.AccessToken
	if tok.RefreshToken != "" {
		fresh.RefreshToken = tok.RefreshToken
	}
	fresh.ExpiresAt = tok.ExpiresAt()
	if err := t.app.Secrets.Put(t.acct.Name, fresh); err != nil {
		return false, err
	}
	t.sec = fresh
	return true, nil
}

// ask prints a question and reads one line of the answer. An answer that ends
// with the input (Ctrl-D) is io.EOF; Ctrl-C ends the wait for one.
func (a *App) ask(ctx context.Context, question string) (string, error) {
	fmt.Fprint(a.Err, question)
	if a.lines == nil {
		a.lines = bufio.NewReader(a.In)
	}
	type answer struct {
		line string
		err  error
	}
	got := make(chan answer, 1)
	go func() {
		line, err := a.lines.ReadString('\n')
		got <- answer{strings.TrimSpace(line), err}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case r := <-got:
		if r.line != "" {
			return r.line, nil
		}
		return "", r.err
	}
}

// confirm asks a yes/no question on the terminal; without one it needs --yes.
func (a *App) confirm(question string) error {
	if a.Flags.Yes {
		return nil
	}
	if !a.InIsTTY() {
		return &ExitError{Code: ExitUsage, Err: errors.New("this needs confirmation: pass --yes when not running in a terminal")}
	}
	fmt.Fprintf(a.Err, "%s [y/N] ", render.CleanLine(question))
	var answer string
	fmt.Fscanln(a.In, &answer)
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes", "j", "ja":
		return nil
	}
	return &ExitError{Code: ExitGeneral, Err: errors.New("cancelled")}
}
