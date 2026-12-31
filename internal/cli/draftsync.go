// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/drafts"
	"github.com/alohasocial/cli/internal/render"
	"github.com/alohasocial/cli/internal/store"
)

// A sync beside another command gives up soon: what the person asked for
// matters more, and the next one catches up.
var (
	draftSyncTime = 20 * time.Second
	draftSyncIdle = 5 * time.Second
)

var errNoDraftSync = &ExitError{Code: ExitAuth, Err: errors.New("drafts are only on this machine: run `aloha drafts connect` to have them on all your devices")}

// syncDrafts brings the drafts of the account called name and its Nextcloud
// into agreement, when that is set up. A failure is only a warning.
func (a *App) syncDrafts(ctx context.Context, name string) {
	if ctx.Err() != nil {
		return
	}
	c, acct := a.client, a.account
	if acct == nil || acct.Name != name {
		cfg, err := a.Config()
		if err != nil || cfg.Accounts[name] == nil || cfg.Accounts[name].NextcloudUser == "" {
			return
		}
		if c, acct, err = a.clientFor(cfg.Accounts[name]); err != nil {
			return
		}
	}
	if !syncsDrafts(c, acct) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, draftSyncTime)
	defer cancel()
	out, first, err := a.runDraftSync(ctx, c, acct, draftSyncIdle)
	if err != nil {
		a.Warn("the drafts are not synced: %s. They are safe on this machine.", explainDraftSync(err))
		return
	}
	if first {
		a.Info("Drafts of %s are now also in %q in your Nextcloud Files, for your other devices. `aloha drafts sync --off` ends that.", acct.Name, drafts.FolderPath)
	}
	a.tellCopies(out)
}

// syncsDrafts says whether drafts of acct are synced without being asked.
func syncsDrafts(c *api.Client, acct *store.Account) bool {
	return c != nil && c.Nextcloud != nil && acct.Info.IsAloha && !acct.DraftSyncOff
}

func (a *App) tellCopies(out *drafts.Outcome) {
	for _, id := range out.Copies {
		a.Info("A draft was changed here and on another device. The newer version is the draft; the older is kept as %s.", draftRef(id))
	}
}

// draftRef is a short way to name a draft.
func draftRef(id string) string {
	if store.IsID(id) {
		return strings.ToLower(id[:8])
	}
	return id
}

func explainDraftSync(err error) string {
	switch {
	case api.IsStatus(err, http.StatusUnauthorized):
		return "Nextcloud does not accept the app password any more; run `aloha drafts connect`"
	case api.IsStatus(err, http.StatusInsufficientStorage):
		return "there is no space left in your Nextcloud"
	case errors.Is(err, context.DeadlineExceeded):
		return "the server takes too long"
	}
	return Explain(err)
}

// runDraftSync does one sync under a lock that every aloha process takes. first
// is true when it is the first one for this folder.
func (a *App) runDraftSync(ctx context.Context, c *api.Client, acct *store.Account, idle time.Duration) (total *drafts.Outcome, first bool, err error) {
	lock, err := store.AcquireLock(ctx, a.Paths.State, "draftsync-"+acct.Name)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			err = errors.New("another aloha process is syncing them")
		}
		return nil, false, err
	}
	defer lock.Release()
	dc := *c
	dc.Idle = idle
	dc.Sleep = func(time.Duration) {} // rate-limited: not now

	ledger := drafts.LoadLedger(a.Paths.State, acct.Name)
	if root := dc.RootURL(); ledger.User == "" || ledger.Login != dc.Nextcloud.User || ledger.Root != root {
		uid, err := dc.NextcloudUser(ctx)
		if err != nil {
			return nil, false, err
		}
		if ledger.User != uid || ledger.Root != root {
			// another folder: what was agreed on for the old one says nothing about it
			ledger = &drafts.Ledger{Drafts: map[string]drafts.Entry{}}
		}
		ledger.Root, ledger.User, ledger.Login = root, uid, dc.Nextcloud.User
	}
	first = ledger.SyncedAt.IsZero()
	s := &drafts.Syncer{
		StateDir: a.Paths.State, Account: acct.Name, Alive: lock.Touch,
		Folder: &drafts.WebDAV{DAV: &api.DAV{Client: &dc, User: ledger.User}},
		Audience: sync.OnceValue(func() string {
			if v := dc.DefaultVisibility(ctx); v != "" {
				return v
			}
			return "private" // not known: nobody gets to see more than was meant
		}),
	}
	total = &drafts.Outcome{Copies: []string{}}
	for round := 1; ; round++ {
		out, err := s.Sync(ctx, ledger)
		if out != nil {
			total.Sent += out.Sent
			total.Received += out.Received
			total.Deleted += out.Deleted
			total.Copies = append(total.Copies, out.Copies...)
			total.Skipped, total.Failed, total.Err = out.Skipped, out.Failed, out.Err
			if serr := ledger.Save(a.Paths.State, acct.Name); serr != nil && err == nil {
				err = serr
			}
		}
		if err != nil {
			return total, first, err
		}
		overtaken := errors.Is(out.Err, drafts.ErrChangedThere) || errors.Is(out.Err, drafts.ErrGone) || errors.Is(out.Err, store.ErrDraftChanged)
		if !overtaken || round == 3 {
			return total, first, out.Err
		}
	}
}

// findDraft syncs and then looks a draft up by id, or by the start of one.
func (a *App) findDraft(ctx context.Context, id string) (*store.Draft, error) {
	current := ""
	if _, acct, err := a.Client(ctx); err == nil {
		current = acct.Name
		a.syncDrafts(ctx, current)
	}
	d, err := store.LoadDraft(a.Paths.State, id)
	if err == nil && d.Account != current {
		a.syncDrafts(ctx, d.Account)
		d, err = store.LoadDraft(a.Paths.State, d.ID)
	}
	if err != nil {
		return nil, &ExitError{Code: ExitNotFound, Err: err}
	}
	return d, nil
}

func newDraftsConnectCmd(app *App) *cobra.Command {
	var noQR bool
	cmd := &cobra.Command{
		Use:   "connect",
		Short: "Have the same drafts on all your devices",
		Long: `Keep the drafts of this account in the folder "Aloha Social/Drafts" of its
Nextcloud Files, where the Aloha apps keep theirs. That needs an app password
of your Nextcloud, which you approve once in a browser. It is stored beside
the sign-in and deleted on the server by ` + "`aloha logout`" + `.

An account that has one already, from ` + "`aloha login --nextcloud`" + `, is
connected without asking. See ` + "`aloha drafts sync --help`" + ` for the rest.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, acct, err := app.Client(ctx)
			if err != nil {
				return err
			}
			cfg, err := app.Config()
			if err != nil {
				return err
			}
			if cfg.Accounts[acct.Name] == nil {
				return usageErr("drafts are synced only for an account signed in with `aloha login`")
			}
			if c.Nextcloud != nil {
				if _, err := c.NextcloudUser(ctx); api.IsStatus(err, http.StatusUnauthorized) {
					c.Nextcloud = nil
				} else if err != nil {
					return err
				}
			}
			if c.Nextcloud == nil {
				if err := app.loginNextcloud(ctx, acct, noQR); err != nil {
					return err
				}
			}
			if err := app.setDraftSync(acct, true); err != nil {
				return err
			}
			return app.syncDraftsByHand(ctx, c, acct)
		},
	}
	cmd.Flags().BoolVar(&noQR, "no-qr", false, "do not draw a QR code for the link")
	return cmd
}

func newDraftsSyncCmd(app *App) *cobra.Command {
	var on, off bool
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Sync the drafts with your other devices now, or turn that off",
		Long: `Drafts of a connected account (` + "`aloha drafts connect`" + `) are synced by
themselves: before they are listed, edited or posted, and after one is made,
changed or deleted. A server that cannot be reached is only a warning, and
the next sync catches up. This command syncs right away.

When two devices changed the same draft, the newer version stays the draft
and the older one is kept beside it as a copy. A draft that was deleted on
one device and changed on another since comes back. Pictures that are still
files on this machine stay here; the other devices learn how many there are.

--off keeps drafts on this machine only. The files that are in your Nextcloud
already, and the app password, stay.`,
		Example: `  aloha drafts sync
  aloha drafts sync --off`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if on && off {
				return usageErr("--on or --off, not both")
			}
			ctx := cmd.Context()
			c, acct, err := app.Client(ctx)
			if err != nil {
				return err
			}
			if off {
				if err := app.setDraftSync(acct, false); err != nil {
					return err
				}
				app.Printf("Drafts of %s stay on this machine from now on.\n", acct.Name)
				return nil
			}
			if c.Nextcloud == nil {
				return errNoDraftSync
			}
			if on {
				if err := app.setDraftSync(acct, true); err != nil {
					return err
				}
			}
			return app.syncDraftsByHand(ctx, c, acct)
		},
	}
	cmd.Flags().BoolVar(&on, "on", false, "sync by itself again")
	cmd.Flags().BoolVar(&off, "off", false, "do not sync by itself any more")
	return cmd
}

func (a *App) setDraftSync(acct *store.Account, on bool) error {
	cfg, err := a.Config()
	if err != nil {
		return err
	}
	stored := cfg.Accounts[acct.Name]
	if stored == nil {
		return usageErr("drafts are synced only for an account signed in with `aloha login`")
	}
	if stored.DraftSyncOff == !on {
		return nil
	}
	stored.DraftSyncOff, acct.DraftSyncOff = !on, !on
	return cfg.Save()
}

func (a *App) syncDraftsByHand(ctx context.Context, c *api.Client, acct *store.Account) error {
	out, _, err := a.runDraftSync(ctx, c, acct, 30*time.Second)
	if err != nil {
		return &ExitError{Code: ExitCode(err), Err: fmt.Errorf("the drafts are not all synced: %s", explainDraftSync(err))}
	}
	if a.Flags.JSON {
		return a.PrintJSON(struct {
			*drafts.Outcome
			Automatic bool `json:"automatic"`
		}{out, syncsDrafts(c, acct)})
	}
	var did []string
	for _, x := range []struct {
		n    int
		what string
	}{{out.Sent, "sent"}, {out.Received, "received"}, {out.Deleted, "deleted"}} {
		if x.n > 0 {
			did = append(did, fmt.Sprintf("%d %s", x.n, x.what))
		}
	}
	if len(did) == 0 {
		did = []string{"nothing had changed"}
	}
	a.Printf("Drafts of %s are in sync (%s).\n", render.CleanLine(acct.Name), strings.Join(did, ", "))
	a.tellCopies(out)
	if out.Skipped > 0 {
		a.Info("%s in %q could not be read and were left alone.", plural(int64(out.Skipped), "file"), drafts.FolderPath)
	}
	return nil
}
