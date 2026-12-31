// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/render"
	"github.com/alohasocial/cli/internal/store"
)

func init() {
	register(GroupWrite, newPostCmd)
	register(GroupWrite, newReplyCmd)
	register(GroupWrite, newEditCmd)
	register(GroupWrite, newDeleteCmd)
	for _, act := range postActions {
		act := act
		register(GroupWrite, func(app *App) *cobra.Command { return newActionCmd(app, act) })
	}
	register(GroupWrite, newVoteCmd)
}

// PostInput is everything a new post can carry.
type PostInput struct {
	Text        string
	SpoilerText string
	Visibility  string
	InReplyTo   string
	Quote       string
	Media       []string // local files
	Alt         []string
	FromFiles   []string // Nextcloud paths
	MediaIDs    []string // already uploaded
	PollOptions []string
	PollExpires time.Duration
	PollMulti   bool
	Language    string
	Sensitive   bool
	ScheduleAt  time.Time
	// PollHideTotals hides the votes until the poll has ended.
	PollHideTotals bool
	// IdempotencyKey names this post; sent twice with the same key it is
	// posted once. SendPost makes one when there is none.
	IdempotencyKey string
	// Extra are more fields for the server, by their names in the API.
	Extra map[string]any
}

type postFlags struct {
	in          PostInput
	pollRaw     string
	pollExpires string
	schedule    string
	draft       bool
}

func (p *postFlags) add(cmd *cobra.Command, withReply bool) {
	f := cmd.Flags()
	if withReply {
		f.StringVar(&p.in.InReplyTo, "reply-to", "", "reply to this post (id, URL or @N)")
	}
	f.StringVar(&p.in.Quote, "quote", "", "quote this post (id, URL or @N)")
	f.StringArrayVarP(&p.in.Media, "media", "m", nil, "attach a picture, video, audio file or document (repeatable)")
	f.StringArrayVar(&p.in.Alt, "alt", nil, "description of the attachment at the same position (repeatable)")
	f.StringArrayVar(&p.in.FromFiles, "from-files", nil, "attach a file from your Files (needs `aloha login --nextcloud`)")
	f.StringVar(&p.in.SpoilerText, "cw", "", "content warning shown before the text")
	f.StringVarP(&p.in.Visibility, "visibility", "v", "", "public, unlisted, followers or direct")
	f.StringVar(&p.pollRaw, "poll", "", `poll choices separated by "|", e.g. "Tea|Coffee"`)
	f.StringVar(&p.pollExpires, "poll-expires", "1d", "how long the poll runs (30m, 6h, 3d …)")
	f.BoolVar(&p.in.PollMulti, "poll-multiple", false, "allow several choices")
	f.StringVar(&p.in.Language, "lang", "", "language of the post (ISO 639-1, e.g. de)")
	f.StringVar(&p.schedule, "schedule", "", `publish later: "2026-12-24 09:00" (local time) or RFC 3339`)
	f.BoolVar(&p.in.Sensitive, "sensitive", false, "mark the attachments as sensitive")
	f.BoolVar(&p.draft, "draft", false, "keep it as a draft instead of posting")
}

func (p *postFlags) finish() error {
	if p.pollRaw != "" {
		for _, o := range strings.Split(p.pollRaw, "|") {
			if o = strings.TrimSpace(o); o != "" {
				p.in.PollOptions = append(p.in.PollOptions, o)
			}
		}
		if len(p.in.PollOptions) < 2 {
			return usageErr("a poll needs at least two choices")
		}
		d, err := parseDuration(p.pollExpires)
		if err != nil {
			return usageErr("--poll-expires: %v", err)
		}
		p.in.PollExpires = d
	}
	if p.schedule != "" {
		t, err := parseWhen(p.schedule)
		if err != nil {
			return usageErr("--schedule: %v", err)
		}
		if time.Until(t) < 5*time.Minute {
			return usageErr("--schedule must be at least 5 minutes from now")
		}
		p.in.ScheduleAt = t
	}
	switch p.in.Visibility {
	case "", "public", "unlisted", "direct":
	case "followers", "private":
		p.in.Visibility = "private"
	case "quiet":
		p.in.Visibility = "unlisted"
	default:
		return usageErr("--visibility must be public, unlisted, followers or direct")
	}
	if len(p.in.Alt) > len(p.in.Media)+len(p.in.FromFiles) {
		return usageErr("more --alt than attachments")
	}
	return nil
}

// parseDuration accepts Go durations plus days ("3d").
func parseDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if strings.HasSuffix(s, "d") {
		n, err := strconv.Atoi(strings.TrimSuffix(s, "d"))
		if err != nil {
			return 0, err
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	return time.ParseDuration(s)
}

func parseWhen(s string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339, "2006-01-02 15:04", "2006-01-02T15:04", "2006-01-02 15:04:05"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t, nil
		}
	}
	if d, err := parseDuration(s); err == nil {
		return time.Now().Add(d), nil
	}
	return time.Time{}, fmt.Errorf("could not read %q as a time", s)
}

func newPostCmd(app *App) *cobra.Command {
	var pf postFlags
	cmd := &cobra.Command{
		Use:     "post [TEXT|-]",
		Aliases: []string{"toot", "new"},
		Short:   "Write a new post",
		Long: `Write a new post. The text comes from the arguments, from stdin ("-",
or when stdin is a pipe), or from your editor ($VISUAL / $EDITOR) when you
give none in a terminal.`,
		Example: `  aloha post "Hello from the terminal"
  aloha post --media sunset.jpg --alt "Sunset over the harbour" "Evening walk 🌅"
  aloha post --poll "Tea|Coffee|Both" --poll-expires 6h "Morning question"
  aloha post --cw "Spoilers" "The butler did it"
  aloha post --schedule "2026-12-24 09:00" "Merry Christmas!"
  git log -1 --pretty=%s | aloha post -`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := pf.finish(); err != nil {
				return err
			}
			return app.composeAndPost(cmd.Context(), &pf.in, args, pf.draft)
		},
	}
	pf.add(cmd, true)
	return cmd
}

func newReplyCmd(app *App) *cobra.Command {
	var pf postFlags
	var all bool
	cmd := &cobra.Command{
		Use:   "reply POST [TEXT|-]",
		Short: "Reply to a post",
		Example: `  aloha reply @2 "Beautiful!"
  aloha reply @2            # opens your editor`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := pf.finish(); err != nil {
				return err
			}
			pf.in.InReplyTo = args[0]
			ctx := cmd.Context()
			// Mention the people in the conversation, as the apps do.
			c, acct, err := app.Client(ctx)
			if err != nil {
				return err
			}
			id, err := app.StatusID(ctx, args[0])
			if err != nil {
				return err
			}
			pf.in.InReplyTo = id
			var st api.Status
			if _, err := c.Get(ctx, "/api/v1/statuses/"+url.PathEscape(id), nil, &st); err != nil {
				return err
			}
			sh := st.Shown()
			pf.in.InReplyTo = string(sh.ID)
			prefix := mentionPrefix(sh, acct.Acct, all)
			text := args[1:]
			if pf.in.Visibility == "" {
				// never a larger audience than the writer's own default
				pf.in.Visibility = api.StricterVisibility(sh.Visibility, c.DefaultVisibility(ctx))
			}
			if pf.in.SpoilerText == "" {
				pf.in.SpoilerText = sh.SpoilerText
			}
			if len(text) == 1 && text[0] == "-" || len(text) > 0 {
				if len(text) == 1 && text[0] == "-" {
					b, err := io.ReadAll(app.In)
					if err != nil {
						return err
					}
					text = []string{strings.TrimRight(string(b), "\n")}
				}
				body := strings.Join(text, " ")
				if !strings.HasPrefix(body, "@") {
					body = prefix + body
				}
				return app.composeAndPost(ctx, &pf.in, []string{body}, pf.draft)
			}
			pf.in.Text = prefix
			return app.composeAndPost(ctx, &pf.in, nil, pf.draft)
		},
	}
	pf.add(cmd, false)
	cmd.Flags().BoolVar(&all, "all", true, "mention everybody in the conversation, not only the author")
	return cmd
}

func mentionPrefix(st *api.Status, self string, all bool) string {
	seen := map[string]bool{strings.ToLower(self): true}
	var out []string
	add := func(acct string) {
		if acct == "" || seen[strings.ToLower(acct)] {
			return
		}
		seen[strings.ToLower(acct)] = true
		out = append(out, "@"+acct)
	}
	add(st.Account.Acct)
	if all {
		for _, m := range st.Mentions {
			add(m.Acct)
		}
	}
	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, " ") + " "
}

// composeAndPost gets the text (args, stdin or editor) and posts it.
func (a *App) composeAndPost(ctx context.Context, in *PostInput, args []string, asDraft bool) error {
	_, acct, err := a.Client(ctx)
	if err != nil {
		return err
	}
	switch {
	case len(args) == 1 && args[0] == "-":
		b, err := io.ReadAll(a.In)
		if err != nil {
			return err
		}
		in.Text = strings.TrimRight(string(b), "\n")
	case len(args) > 0:
		in.Text = strings.Join(args, " ")
	case !a.InIsTTY():
		b, err := io.ReadAll(a.In)
		if err != nil {
			return err
		}
		in.Text = strings.TrimRight(string(b), "\n")
	default:
		text, err := a.editInEditor(ctx, in, acct)
		if err != nil {
			return err
		}
		if strings.TrimSpace(text) == "" || strings.TrimSpace(text) == strings.TrimSpace(in.Text) && in.Text != "" && len(in.Media) == 0 {
			a.Info("Nothing written; not posted.")
			return nil
		}
		in.Text = text
		return a.keepingText(ctx, in, acct, a.publish(ctx, in, asDraft))
	}
	return a.publish(ctx, in, asDraft)
}

// keepingText saves what was written in the editor as a draft when err says
// that it could not be posted: nobody should have to write a post twice.
func (a *App) keepingText(ctx context.Context, in *PostInput, acct *store.Account, err error) error {
	if err == nil || strings.TrimSpace(in.Text) == "" {
		return err
	}
	d := newDraft(acct.Name, in)
	if serr := store.SaveDraft(a.Paths.State, d); serr != nil {
		// the last resort: put the text where it can be copied from
		fmt.Fprintf(a.Err, "Your text could not be kept as a draft (%v). Here it is:\n\n%s\n\n", serr, render.Clean(in.Text))
		return err
	}
	fmt.Fprintf(a.Err, "Your text is kept as draft %s. Try again with `aloha drafts post %s`, or change it with `aloha drafts edit %s`.\n", d.ID, draftRef(d.ID), draftRef(d.ID))
	a.syncKeptDraft(ctx, acct, err)
	return err
}

// keepEdit saves the new text of an edit that the server did not take.
func (a *App) keepEdit(ctx context.Context, text, id string, acct *store.Account, err error) {
	d := newDraft(acct.Name, &PostInput{Text: text})
	if serr := store.SaveDraft(a.Paths.State, d); serr != nil {
		fmt.Fprintf(a.Err, "Your text could not be kept as a draft (%v). Here it is:\n\n%s\n\n", serr, render.Clean(text))
		return
	}
	fmt.Fprintf(a.Err, "Post %s is unchanged. Your new text is kept as draft %s (see `aloha drafts list`).\n", id, d.ID)
	a.syncKeptDraft(ctx, acct, err)
}

// syncKeptDraft syncs after a draft was kept because of err, unless err says
// that the server cannot be reached anyway.
func (a *App) syncKeptDraft(ctx context.Context, acct *store.Account, err error) {
	var ne *api.NetworkError
	if !errors.As(err, &ne) {
		a.syncDrafts(ctx, acct.Name)
	}
}

// publish posts, schedules or (asDraft) stores a complete post.
func (a *App) publish(ctx context.Context, in *PostInput, asDraft bool) error {
	c, acct, err := a.Client(ctx)
	if err != nil {
		return err
	}
	if in.InReplyTo != "" && (!looksNumericOrPlain(in.InReplyTo) || strings.HasPrefix(in.InReplyTo, "@")) {
		id, err := a.StatusID(ctx, in.InReplyTo)
		if err != nil {
			return err
		}
		in.InReplyTo = id
	}
	if in.Quote != "" {
		id, err := a.StatusID(ctx, in.Quote)
		if err != nil {
			return err
		}
		in.Quote = id
	}
	if asDraft {
		d := newDraft(acct.Name, in)
		if err := store.SaveDraft(a.Paths.State, d); err != nil {
			return err
		}
		a.Printf("Draft %s kept. Post it with `aloha drafts post %s`.\n", d.ID, draftRef(d.ID))
		a.syncDrafts(ctx, acct.Name)
		return nil
	}
	if strings.TrimSpace(in.Text) == "" && len(in.Media)+len(in.FromFiles)+len(in.MediaIDs) == 0 {
		return usageErr("the post is empty")
	}
	if n, max := postLength(in.Text, in.SpoilerText), acct.Info.MaxCharacters; max > 0 && n > max {
		return &ExitError{Code: ExitRefused, Err: fmt.Errorf("the post has %d characters; this server takes %d", n, max)}
	}
	raw, st, sched, err := a.SendPost(ctx, c, in)
	if err != nil {
		return err
	}
	return a.printPosted(raw, st, sched)
}

// printPosted reports a new or scheduled post.
func (a *App) printPosted(raw json.RawMessage, st *api.Status, sched *api.ScheduledStatus) error {
	if a.Flags.JSON {
		return a.PrintJSON(raw)
	}
	if sched != nil {
		a.Printf("Scheduled for %s (id %s). See `aloha scheduled list`.\n", sched.ScheduledAt.Local().Format("Mon Jan 2 15:04"), sched.ID)
		return nil
	}
	u := st.URL
	if u == "" {
		u = st.URI
	}
	a.Printf("Posted: %s\n", a.Theme().Link.Render(render.CleanLine(u)))
	a.remember("status", []string{string(st.ID)})
	return nil
}

func looksNumericOrPlain(s string) bool {
	return !strings.HasPrefix(s, "@") && !strings.HasPrefix(s, "http")
}

func absPaths(ps []string) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		if ap, err := filepath.Abs(p); err == nil {
			out[i] = ap
		} else {
			out[i] = p
		}
	}
	return out
}

var urlRe = regexp.MustCompile(`https?://\S+`)

// postLength counts as Mastodon does: every link is 23 characters, a remote
// mention counts only its user part.
func postLength(text, cw string) int {
	t := urlRe.ReplaceAllString(text, strings.Repeat("x", 23))
	t = regexp.MustCompile(`(@[\w.]+)@[\w.-]+\w`).ReplaceAllString(t, "$1")
	return len([]rune(t)) + len([]rune(cw))
}

// SendPost uploads attachments and publishes (or schedules) the post.
func (a *App) SendPost(ctx context.Context, c *api.Client, in *PostInput) (json.RawMessage, *api.Status, *api.ScheduledStatus, error) {
	ids := append([]string{}, in.MediaIDs...)
	altAt := func(i int) string {
		if i < len(in.Alt) {
			return in.Alt[i]
		}
		return ""
	}
	for i, path := range in.Media {
		a.Info("Uploading %s …", filepath.Base(path))
		m, err := UploadMedia(ctx, c, path, altAt(i))
		if err != nil {
			return nil, nil, nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
		}
		if m.Description == "" && a.OutIsTTY() {
			a.Info("%s", a.Theme().Faint.Render("  tip: --alt describes a picture for people who cannot see it"))
		}
		ids = append(ids, string(m.ID))
	}
	for i, path := range in.FromFiles {
		a.Info("Attaching %s from Nextcloud …", path)
		var m api.Attachment
		r, err := c.Do(ctx, api.Request{Method: http.MethodPost, Path: "/api/v1/media/from-file", UseNextcloud: true,
			Form: url.Values{"path": {path}, "description": {altAt(len(in.Media) + i)}}})
		if err != nil {
			return nil, nil, nil, fmt.Errorf("%s: %w", path, err)
		}
		if err := r.Decode(&m); err != nil {
			return nil, nil, nil, err
		}
		ids = append(ids, string(m.ID))
	}
	body := map[string]any{"status": in.Text}
	if len(ids) > 0 {
		body["media_ids"] = ids
	}
	if in.Visibility != "" {
		body["visibility"] = in.Visibility
	}
	if in.InReplyTo != "" {
		body["in_reply_to_id"] = in.InReplyTo
	}
	if in.Quote != "" {
		body["quoted_status_id"] = in.Quote
		body["quote_id"] = in.Quote
	}
	if in.SpoilerText != "" {
		body["spoiler_text"] = in.SpoilerText
	}
	if in.Sensitive {
		body["sensitive"] = true
	}
	if in.Language != "" {
		body["language"] = in.Language
	}
	if len(in.PollOptions) > 0 {
		poll := map[string]any{"options": in.PollOptions, "expires_in": int(in.PollExpires.Seconds()), "multiple": in.PollMulti}
		if in.PollHideTotals {
			poll["hide_totals"] = true
		}
		body["poll"] = poll
	}
	maps.Copy(body, in.Extra)
	if !in.ScheduleAt.IsZero() {
		body["scheduled_at"] = in.ScheduleAt.UTC().Format(time.RFC3339)
	}
	if in.IdempotencyKey == "" {
		in.IdempotencyKey = randomHex(16)
	}
	r, err := c.Do(ctx, api.Request{Method: http.MethodPost, Path: "/api/v1/statuses", JSON: body,
		Header: http.Header{"Idempotency-Key": {in.IdempotencyKey}}})
	if err != nil {
		return nil, nil, nil, err
	}
	if !in.ScheduleAt.IsZero() {
		var s api.ScheduledStatus
		if err := r.Decode(&s); err == nil && s.ScheduledAt.Year() > 2000 {
			return r.Body, nil, &s, nil
		}
	}
	var st api.Status
	if err := r.Decode(&st); err != nil {
		return nil, nil, nil, err
	}
	return r.Body, &st, nil, nil
}

// How long and how often to ask for an upload the server is still working on.
var (
	mediaWait = 10 * time.Minute
	mediaPoll = time.Second
)

// UploadMedia uploads one file and waits until the server has processed it.
func UploadMedia(ctx context.Context, c *api.Client, path, alt string) (*api.Attachment, error) {
	part, err := filePart("file", path)
	if err != nil {
		return nil, err
	}
	mp := &api.Multipart{Files: []api.FilePart{part}}
	if alt != "" {
		mp.Fields = append(mp.Fields, [2]string{"description", alt})
	}
	r, err := c.Do(ctx, api.Request{Method: http.MethodPost, Path: "/api/v2/media", Multipart: mp})
	if api.IsStatus(err, http.StatusNotFound) {
		r, err = c.Do(ctx, api.Request{Method: http.MethodPost, Path: "/api/v1/media", Multipart: mp})
	}
	if err != nil {
		return nil, err
	}
	var m api.Attachment
	if err := r.Decode(&m); err != nil {
		return nil, err
	}
	// 202: still processing; poll until it has a URL.
	deadline := time.Now().Add(mediaWait)
	for m.URL == "" {
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("the server is still processing it after %s; try again later", mediaWait)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(mediaPoll):
		}
		rr, err := c.Get(ctx, "/api/v1/media/"+url.PathEscape(string(m.ID)), nil, &m)
		if err != nil {
			return nil, err
		}
		if rr.Status == http.StatusOK && m.URL == "" {
			break
		}
	}
	return &m, nil
}

// filePart describes a local file for an upload; it is read while it is sent.
func filePart(field, path string) (api.FilePart, error) {
	f, err := os.Open(path)
	if err != nil {
		return api.FilePart{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return api.FilePart{}, err
	}
	if !st.Mode().IsRegular() {
		return api.FilePart{}, fmt.Errorf("%s is not a file", path)
	}
	ct := mime.TypeByExtension(strings.ToLower(filepath.Ext(path)))
	if ct == "" {
		head := make([]byte, 512)
		n, _ := io.ReadFull(f, head)
		ct = http.DetectContentType(head[:n])
	}
	return api.FilePart{Field: field, Name: filepath.Base(path), ContentType: ct, Size: st.Size(),
		Open: func() (io.ReadCloser, error) { return os.Open(path) }}, nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

const scissors = "# ------------------------ >8 ------------------------"

// editInEditor opens $VISUAL/$EDITOR with the text and a commented footer.
func (a *App) editInEditor(ctx context.Context, in *PostInput, acct *store.Account) (string, error) {
	var foot strings.Builder
	foot.WriteString(scissors + "\n")
	foot.WriteString("# Write your post above this line; everything from it down is ignored.\n")
	foot.WriteString("# Save and quit to post. An empty post is not sent.\n#\n")
	vis := in.Visibility
	if vis == "" {
		vis = "your default"
	}
	fmt.Fprintf(&foot, "# Account:   %s\n# Audience:  %s\n# Limit:     %d characters\n", acct.Name, vis, acct.Info.MaxCharacters)
	if in.SpoilerText != "" {
		fmt.Fprintf(&foot, "# Warning:   %s\n", render.CleanLine(in.SpoilerText))
	}
	for i, m := range in.Media {
		alt := ""
		if i < len(in.Alt) {
			alt = " — " + in.Alt[i]
		}
		fmt.Fprintf(&foot, "# Attached:  %s%s\n", filepath.Base(m), alt)
	}
	if in.InReplyTo != "" {
		c, _, err := a.Client(ctx)
		if err == nil {
			var st api.Status
			if _, err := c.Get(ctx, "/api/v1/statuses/"+url.PathEscape(in.InReplyTo), nil, &st); err == nil {
				txt := render.HTMLToText(st.Shown().Content, false).Body
				fmt.Fprintf(&foot, "#\n# Replying to %s (@%s):\n", render.CleanLine(st.Shown().Account.Name()), render.CleanLine(st.Shown().Account.Acct))
				for _, l := range strings.Split(txt, "\n") {
					fmt.Fprintf(&foot, "#   %s\n", l)
				}
			}
		}
	}
	return a.Editor(in.Text, foot.String(), "post.md")
}

// Editor runs the person's editor on text + footer and returns the text above the scissors.
func (a *App) Editor(text, footer, name string) (string, error) {
	dir, err := os.MkdirTemp("", "aloha-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, name)
	content := text
	if footer != "" {
		content += "\n\n" + footer
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return "", err
	}
	editor := os.Getenv("VISUAL")
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	if editor == "" {
		if cfg, _ := a.Config(); cfg != nil {
			editor = cfg.UI.Editor
		}
	}
	if editor == "" {
		editor = "vi"
		if runtime.GOOS == "windows" {
			editor = "notepad"
		}
	}
	parts := strings.Fields(editor)
	cmd := exec.Command(parts[0], append(parts[1:], path)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("the editor (%s) failed: %w", editor, err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	out := string(b)
	if i := strings.Index(out, scissors); i >= 0 {
		out = out[:i]
	}
	return strings.TrimSpace(out), nil
}

func newEditCmd(app *App) *cobra.Command {
	var text, cw string
	var setCW bool
	cmd := &cobra.Command{
		Use:   "edit POST",
		Short: "Edit one of your posts (opens your editor unless --text is given)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, acct, err := app.Client(ctx)
			if err != nil {
				return err
			}
			id, err := app.StatusID(ctx, args[0])
			if err != nil {
				return err
			}
			var src struct {
				Text        string `json:"text"`
				SpoilerText string `json:"spoiler_text"`
			}
			if _, err := c.Get(ctx, "/api/v1/statuses/"+url.PathEscape(id)+"/source", nil, &src); err != nil {
				return err
			}
			change := api.Edit{KeepsRest: acct.Info.IsAloha}
			written := false
			switch {
			case cmd.Flags().Changed("text"):
				change.Text = &text
			default:
				newText, err := app.Editor(src.Text, scissors+"\n# Editing your post on "+acct.Name+". Save and quit to update it.\n", "edit.md")
				if err != nil {
					return err
				}
				if newText == strings.TrimSpace(src.Text) && !setCW {
					app.Info("No change.")
					return nil
				}
				change.Text = &newText
				written = true
			}
			if setCW {
				change.SpoilerText = &cw
			}
			r, _, err := c.EditStatus(ctx, id, change)
			if errors.Is(err, api.ErrPollReopens) {
				if err = app.confirm("The poll of this post has ended, and " + acct.Info.Domain + " opens it again for five minutes when the post is edited. Edit anyway?"); err == nil {
					change.ReopenPoll = true
					r, _, err = c.EditStatus(ctx, id, change)
				}
			}
			if err != nil {
				if written {
					app.keepEdit(ctx, *change.Text, id, acct, err)
				}
				return err
			}
			if app.Flags.JSON {
				return app.PrintJSON(r.Body)
			}
			app.Printf("Updated.\n")
			return nil
		},
	}
	cmd.Flags().StringVar(&text, "text", "", "the new text (instead of opening the editor)")
	cmd.Flags().StringVar(&cw, "cw", "", "set (or with \"\" remove) the content warning")
	cmd.PreRun = func(cmd *cobra.Command, args []string) { setCW = cmd.Flags().Changed("cw") }
	return cmd
}

func newDeleteCmd(app *App) *cobra.Command {
	var redraft bool
	cmd := &cobra.Command{
		Use:     "delete POST",
		Aliases: []string{"rm"},
		Short:   "Delete one of your posts (--redraft: and write it again)",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, acct, err := app.Client(ctx)
			if err != nil {
				return err
			}
			id, err := app.StatusID(ctx, args[0])
			if err != nil {
				return err
			}
			var st api.Status
			if _, err := c.Get(ctx, "/api/v1/statuses/"+url.PathEscape(id), nil, &st); err != nil {
				return err
			}
			preview := render.HTMLToText(st.Content, false).Body
			if r := []rune(preview); len(r) > 60 {
				preview = string(r[:59]) + "…"
			}
			// Without a terminal there is no editor to redraft in: text on
			// stdin replaces the post's text, and with none the deleted text
			// is posted again. Read it before deleting, so nothing is lost.
			var piped string
			if redraft && !app.InIsTTY() {
				b, err := io.ReadAll(app.In)
				if err != nil {
					return err
				}
				piped = strings.TrimRight(string(b), "\n")
			}
			if err := app.confirm(fmt.Sprintf("Delete your post %q?", strings.ReplaceAll(preview, "\n", " "))); err != nil {
				return err
			}
			in := redraftInput(&st)
			if redraft {
				var src struct {
					Text string `json:"text"`
				}
				if _, err := c.Get(ctx, "/api/v1/statuses/"+url.PathEscape(id)+"/source", nil, &src); err == nil {
					in.Text = src.Text
				}
				if app.InIsTTY() {
					// Write first, delete afterwards: closing the editor must
					// never cost the post that is already there.
					old := in.Text
					if old == "" {
						old = render.HTMLToText(st.Content, false).Body
					}
					in.Text = old
					text, err := app.editInEditor(ctx, in, acct)
					if err != nil {
						return err
					}
					if strings.TrimSpace(text) == "" || strings.TrimSpace(text) == strings.TrimSpace(old) {
						app.Info("Nothing changed; your post is still there.")
						return nil
					}
					in.Text = text
				} else if strings.TrimSpace(piped) != "" {
					in.Text = piped
				}
			}
			var gone api.Status
			r, err := c.Send(ctx, http.MethodDelete, "/api/v1/statuses/"+url.PathEscape(id), nil, &gone)
			if err != nil {
				if redraft {
					return app.keepingText(ctx, in, acct, err)
				}
				return err
			}
			if !redraft {
				if app.Flags.JSON {
					return app.PrintJSON(r.Body)
				}
				app.Printf("Deleted.\n")
				return nil
			}
			if in.Text == "" {
				in.Text = gone.Text
			}
			if len(in.MediaIDs) == 0 {
				for _, m := range gone.MediaAttachments {
					in.MediaIDs = append(in.MediaIDs, string(m.ID))
				}
			}
			if in.Text == "" {
				in.Text = render.HTMLToText(st.Content, false).Body
			}
			return app.keepingText(ctx, in, acct, app.publish(ctx, in, false))
		},
	}
	cmd.Flags().BoolVar(&redraft, "redraft", false, "open the deleted text in your editor to post it again")
	return cmd
}

// redraftInput carries over everything of a post but its text.
func redraftInput(st *api.Status) *PostInput {
	in := &PostInput{SpoilerText: st.SpoilerText, Visibility: st.Visibility, InReplyTo: string(st.InReplyToID),
		Language: st.Language, Sensitive: st.Sensitive}
	for _, m := range st.MediaAttachments {
		in.MediaIDs = append(in.MediaIDs, string(m.ID))
	}
	if st.Quote != nil && st.Quote.Status != nil {
		in.Quote = string(st.Quote.Status.ID)
	}
	if p := st.Poll; p != nil {
		for _, o := range p.Options {
			in.PollOptions = append(in.PollOptions, o.Title)
		}
		in.PollMulti = p.Multiple
		in.PollExpires = 24 * time.Hour
		if p.ExpiresAt != nil { // as long as it ran the first time
			if d := p.ExpiresAt.Sub(st.CreatedAt).Round(time.Minute); d >= 5*time.Minute {
				in.PollExpires = d
			}
		}
	}
	return in
}

type postAction struct {
	use, undo, short, path string
	done, undone           string   // what is said, before the post's excerpt
	aliases, undoAliases   []string // other names that work, too
}

var postActions = []postAction{
	{"favorite", "unfavorite", "Favorite posts", "favourite", "Favorited", "Removed from favorites:",
		[]string{"fav", "favourite", "like"}, []string{"unfav", "unfavourite", "unlike"}},
	{"boost", "unboost", "Boost posts to your followers", "reblog", "Boosted", "Boost removed from",
		[]string{"reblog"}, []string{"unreblog"}},
	{"save", "unsave", "Save posts (only you see your Saved posts)", "bookmark", "Saved", "Removed from Saved:",
		[]string{"bookmark"}, []string{"unbookmark"}},
	{"pin", "unpin", "Pin your own posts to your profile", "pin", "Pinned", "Unpinned", nil, nil},
}

func newActionCmd(app *App, act postAction) *cobra.Command {
	var undo bool
	cmd := &cobra.Command{
		Use:     act.use + " POST...",
		Aliases: append(append([]string{act.undo}, act.aliases...), act.undoAliases...),
		Short:   act.short + " (`" + act.undo + "` takes it back)",
		Example: fmt.Sprintf("  aloha %s @1 @3\n  aloha %s @1", act.use, act.undo),
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, _, err := app.Client(ctx)
			if err != nil {
				return err
			}
			reverse := undo || cmd.CalledAs() == act.undo || slices.Contains(act.undoAliases, cmd.CalledAs())
			path := act.path
			done := act.done
			if reverse {
				path = "un" + act.path
				done = act.undone
			}
			var raws []json.RawMessage
			for _, ref := range args {
				id, err := app.StatusID(ctx, ref)
				if err != nil {
					return err
				}
				var st api.Status
				r, err := c.Post(ctx, "/api/v1/statuses/"+url.PathEscape(id)+"/"+path, nil, &st)
				if err != nil {
					return fmt.Errorf("%s: %w", ref, err)
				}
				raws = append(raws, r.Body)
				if !app.Flags.JSON {
					sh := st.Shown()
					app.Printf("%s %s\n", done, app.Theme().Faint.Render(fmt.Sprintf("@%s: %s", render.CleanLine(sh.Account.Acct), excerpt(sh, 50))))
				}
			}
			if app.Flags.JSON {
				if len(raws) == 1 {
					return app.PrintJSON(raws[0])
				}
				return app.printRaw(raws)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&undo, "undo", false, "take it back")
	return cmd
}

func excerpt(st *api.Status, n int) string {
	t := render.HTMLToText(st.Content, false).Body
	if t == "" && len(st.MediaAttachments) > 0 {
		t = fmt.Sprintf("[%d attachments]", len(st.MediaAttachments))
	}
	t = strings.Join(strings.Fields(t), " ")
	if r := []rune(t); len(r) > n {
		t = string(r[:n-1]) + "…"
	}
	return `"` + t + `"`
}

func newVoteCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:     "vote POST CHOICE...",
		Short:   "Vote in a poll (choices are numbered from 1)",
		Example: "  aloha vote @4 2\n  aloha vote @4 1 3     # in a poll with several choices",
		Args:    cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, _, err := app.Client(ctx)
			if err != nil {
				return err
			}
			id, err := app.StatusID(ctx, args[0])
			if err != nil {
				return err
			}
			var st api.Status
			if _, err := c.Get(ctx, "/api/v1/statuses/"+url.PathEscape(id), nil, &st); err != nil {
				return err
			}
			p := st.Shown().Poll
			if p == nil {
				return &ExitError{Code: ExitNotFound, Err: errors.New("that post has no poll")}
			}
			var choices []int
			for _, s := range args[1:] {
				n, err := strconv.Atoi(s)
				if err != nil || n < 1 || n > len(p.Options) {
					return usageErr("choice %q: give a number from 1 to %d", s, len(p.Options))
				}
				choices = append(choices, n-1)
			}
			var poll api.Poll
			r, err := c.Post(ctx, "/api/v1/polls/"+url.PathEscape(string(p.ID))+"/votes", map[string]any{"choices": choices}, &poll)
			if err != nil {
				return err
			}
			if app.Flags.JSON {
				return app.PrintJSON(r.Body)
			}
			sh := st.Shown()
			sh.Poll = &poll
			app.Printf("Voted.\n\n%s", app.Theme().Status(sh, render.StatusOpts{NoCounts: true}))
			return nil
		},
	}
}
