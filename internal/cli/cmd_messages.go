// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"strings"

	"github.com/spf13/cobra"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/render"
)

func init() {
	register(GroupActive, newMessagesCmd)
}

func newMessagesCmd(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "messages",
		Aliases: []string{"dm", "dms", "conversations"},
		Short:   "Direct messages: list conversations, read one, send a message",
		Long: `Direct messages. ` + "`aloha messages`" + ` lists the conversations; @N then names
the latest message of conversation N, so ` + "`aloha messages show @1`" + ` reads it
and ` + "`aloha reply @1`" + ` answers it.`,
	}
	cmd.AddCommand(newMessagesListCmd(app), newMessagesShowCmd(app), newMessagesSendCmd(app))
	// `aloha messages` alone lists
	list := newMessagesListCmd(app)
	cmd.RunE = list.RunE
	cmd.Flags().AddFlagSet(list.Flags())
	return cmd
}

func newMessagesListCmd(app *App) *cobra.Command {
	var lo listOpts
	var unread bool
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List your conversations, newest first",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, acct, err := app.Client(ctx)
			if err != nil {
				return err
			}
			page, err := fetchList[api.Conversation](ctx, c, "/api/v1/conversations", lo.query(nil), lo.limit, lo.all)
			if err != nil {
				return err
			}
			items, raws := page.Items, page.Raw
			if unread {
				var fi []api.Conversation
				var fr = raws[:0:0]
				for i := range items {
					if items[i].Unread {
						fi = append(fi, items[i])
						fr = append(fr, raws[i])
					}
				}
				items, raws = fi, fr
			}
			ids := make([]string, len(items))
			kinds := make([]string, len(items))
			for i, cv := range items {
				if cv.LastStatus != nil {
					ids[i], kinds[i] = string(cv.LastStatus.ID), "status"
				}
			}
			app.rememberMixed(ids, kinds)
			if app.Flags.JSON {
				return app.printRaw(raws)
			}
			t := app.Theme()
			if app.OutIsTTY() {
				app.Printf("%s\n\n", t.Heading.Render("Direct messages"))
			}
			if len(items) == 0 {
				app.Info("No conversations yet. Start one with `aloha messages send @someone \"Hi!\"`.")
				return nil
			}
			for i := range items {
				app.Printf("%s\n", conversationBlock(t, &items[i], i+1, acct.Acct))
			}
			app.Info("%s", t.Faint.Render("Read one with: aloha messages show @1  ·  answer with: aloha reply @1"))
			return nil
		},
	}
	lo.add(cmd)
	cmd.Flags().BoolVar(&unread, "unread", false, "only conversations with unread messages")
	return cmd
}

func conversationBlock(t *render.Theme, cv *api.Conversation, index int, self string) string {
	var names []string
	for _, a := range cv.Accounts {
		if strings.EqualFold(a.Acct, self) {
			continue
		}
		names = append(names, t.Bold.Render(render.CleanLine(a.Name()))+" "+t.Handle.Render("@"+render.CleanLine(a.Acct)))
	}
	if len(names) == 0 {
		names = []string{t.Bold.Render("Only you")}
	}
	head := t.Index.Render(fmt.Sprintf("%-5s", fmt.Sprintf("@%d", index))) + strings.Join(names, ", ")
	if cv.Unread {
		head += " " + t.Accent.Render(t.Sym("● new", "(new)"))
	}
	var b strings.Builder
	if cv.LastStatus != nil {
		head += " " + t.Faint.Render("· "+render.Ago(cv.LastStatus.CreatedAt))
		b.WriteString(head + "\n")
		who := ""
		if strings.EqualFold(cv.LastStatus.Account.Acct, self) {
			who = "You: "
		}
		txt := strings.Join(strings.Fields(render.HTMLToText(cv.LastStatus.Content, false).Body), " ")
		txt = stripLeadingMentions(txt)
		if txt == "" && len(cv.LastStatus.MediaAttachments) > 0 {
			txt = fmt.Sprintf("[%d attachments]", len(cv.LastStatus.MediaAttachments))
		}
		if r := []rune(txt); len(r) > 140 {
			txt = string(r[:139]) + "…"
		}
		b.WriteString(t.Wrap(t.Muted.Render(who+txt), t.Width-5, "     "))
	} else {
		b.WriteString(head + "\n")
	}
	return b.String()
}

// stripLeadingMentions drops the "@a @b " every direct message starts with.
func stripLeadingMentions(s string) string {
	words := strings.Fields(s)
	i := 0
	for i < len(words) && strings.HasPrefix(words[i], "@") {
		i++
	}
	if i == len(words) {
		return s
	}
	return strings.Join(words[i:], " ")
}

func newMessagesShowCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:     "show CONVERSATION|@N",
		Aliases: []string{"read"},
		Short:   "Read a conversation and mark it as read",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, _, err := app.Client(ctx)
			if err != nil {
				return err
			}
			statusID, convID := "", ""
			if id, ok, err := app.listingRef(ctx, args[0], "status"); ok {
				if err != nil {
					return err
				}
				statusID = id
			} else {
				convID = args[0]
			}
			cv, err := findConversation(ctx, c, convID, statusID)
			if err != nil {
				return err
			}
			if cv != nil {
				convID = string(cv.ID)
				if statusID == "" && cv.LastStatus != nil {
					statusID = string(cv.LastStatus.ID)
				}
			}
			if statusID == "" {
				return &ExitError{Code: ExitNotFound, Err: fmt.Errorf("no conversation %s (see `aloha messages`)", args[0])}
			}
			if err := app.showThread(ctx, statusID, true, true); err != nil {
				return err
			}
			if convID != "" && cv != nil && cv.Unread {
				if _, err := c.Post(ctx, "/api/v1/conversations/"+url.PathEscape(convID)+"/read", nil, nil); err != nil {
					app.Warn("could not mark the conversation as read: %v", err)
				}
			}
			return nil
		},
	}
}

// findConversation looks a conversation up by its id or by the id of its
// latest message, among the 80 most recent (the API has no single-item route).
func findConversation(ctx context.Context, c *api.Client, convID, statusID string) (*api.Conversation, error) {
	page, err := fetchList[api.Conversation](ctx, c, "/api/v1/conversations", nil, 80, false)
	if err != nil {
		return nil, err
	}
	for i := range page.Items {
		cv := &page.Items[i]
		if convID != "" && string(cv.ID) == convID {
			return cv, nil
		}
		if statusID != "" && cv.LastStatus != nil && string(cv.LastStatus.ID) == statusID {
			return cv, nil
		}
	}
	return nil, nil
}

func newMessagesSendCmd(app *App) *cobra.Command {
	var pf postFlags
	cmd := &cobra.Command{
		Use:   "send ACCOUNT... [-- TEXT|-]",
		Short: "Send a direct message (opens your editor when no text is given)",
		Long: `Send a direct message: a post only the people mentioned can see.
Accounts start with @; the rest of the arguments are the text.`,
		Example: `  aloha messages send @aiko "Lunch tomorrow?"
  aloha messages send @aiko @tomas "Shall we hike on Saturday?"
  aloha messages send @aiko            # opens your editor`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			if err := pf.finish(); err != nil {
				return err
			}
			var mentions []string
			i := 0
			for ; i < len(args); i++ {
				a := args[i]
				if !strings.HasPrefix(a, "@") || isIndexRef(a) && i > 0 {
					break
				}
				ac, err := app.AccountID(ctx, a)
				if err != nil {
					return err
				}
				mentions = append(mentions, "@"+ac.Acct)
			}
			if len(mentions) == 0 {
				return usageErr("to whom? `aloha messages send @someone TEXT`")
			}
			pf.in.Visibility = "direct"
			prefix := strings.Join(mentions, " ") + " "
			rest := args[i:]
			switch {
			case len(rest) == 1 && rest[0] == "-":
				b, err := io.ReadAll(app.In)
				if err != nil {
					return err
				}
				return app.composeAndPost(ctx, &pf.in, []string{prefix + strings.TrimRight(string(b), "\n")}, pf.draft)
			case len(rest) > 0:
				return app.composeAndPost(ctx, &pf.in, []string{prefix + strings.Join(rest, " ")}, pf.draft)
			}
			if !app.InIsTTY() {
				return usageErr("no text given")
			}
			pf.in.Text = prefix
			return app.composeAndPost(ctx, &pf.in, nil, pf.draft)
		},
	}
	pf.add(cmd, true)
	return cmd
}
