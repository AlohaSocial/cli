// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/render"
	"github.com/alohasocial/cli/internal/version"
)

func init() {
	register(GroupTools, newAPICmd)
	register(GroupTools, newVersionCmd)
}

func newAPICmd(app *App) *cobra.Command {
	var fields, rawFields, headers []string
	var input string
	var paginate, nextcloud, include bool
	cmd := &cobra.Command{
		Use:   "api METHOD PATH",
		Short: "Call any API route with your sign-in (like `gh api`)",
		Long: `Call any route of the server's API with the current account's token and
print the answer. -f adds a field (a query parameter for GET, a JSON body
field otherwise); values true, false, null and numbers are sent as such, use
-F to always send a string. --input sends a file (or - for stdin) as the body.`,
		Example: `  aloha api GET /api/v1/accounts/verify_credentials
  aloha api GET /api/v1/timelines/home -f limit=5 --paginate
  aloha api POST /api/v1/statuses -f status="Hello from the API"
  aloha api PATCH /api/v1/social/break_reminder -f minutes=45`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, _, err := app.Client(ctx)
			if err != nil {
				return err
			}
			method := strings.ToUpper(args[0])
			path := args[1]
			if !strings.HasPrefix(path, "/") && !strings.HasPrefix(path, "http") {
				path = "/" + path
			}
			req := api.Request{Method: method, Path: path, UseNextcloud: nextcloud, Header: http.Header{}}
			for _, h := range headers {
				k, v, ok := strings.Cut(h, ":")
				if !ok {
					return usageErr("header %q: use Name: value", h)
				}
				req.Header.Add(strings.TrimSpace(k), strings.TrimSpace(v))
			}
			body := map[string]any{}
			q := url.Values{}
			addField := func(kv string, typed bool) error {
				k, v, ok := strings.Cut(kv, "=")
				if !ok {
					return usageErr("field %q: use key=value", kv)
				}
				if method == http.MethodGet || method == http.MethodDelete && input == "" {
					q.Add(k, v)
					return nil
				}
				var val any = v
				if typed {
					var j any
					if json.Unmarshal([]byte(v), &j) == nil {
						switch j.(type) {
						case bool, float64, nil:
							val = j
						}
					}
				}
				if strings.HasSuffix(k, "[]") {
					k = strings.TrimSuffix(k, "[]")
					list, _ := body[k].([]any)
					body[k] = append(list, val)
				} else {
					body[k] = val
				}
				return nil
			}
			for _, f := range fields {
				if err := addField(f, true); err != nil {
					return err
				}
			}
			for _, f := range rawFields {
				if err := addField(f, false); err != nil {
					return err
				}
			}
			req.Query = q
			switch {
			case input != "":
				var data []byte
				if input == "-" {
					data, err = io.ReadAll(app.In)
				} else {
					data, err = os.ReadFile(input)
				}
				if err != nil {
					return err
				}
				var j any
				if err := json.Unmarshal(data, &j); err != nil {
					return usageErr("--input must be JSON: %v", err)
				}
				req.JSON = json.RawMessage(data)
			case len(body) > 0:
				req.JSON = body
			}
			var pages []json.RawMessage
			for {
				r, err := c.Do(ctx, req)
				if err != nil {
					var ae *api.Error
					if asErr(err, &ae) && len(ae.Body) > 0 {
						_ = app.PrintJSON(json.RawMessage(ae.Body))
					}
					return err
				}
				if include {
					fmt.Fprintf(app.Out, "HTTP %d\n", r.Status)
					for k, vs := range r.Header {
						for _, v := range vs {
							fmt.Fprintf(app.Out, "%s: %s\n", render.CleanLine(k), render.CleanLine(v))
						}
					}
					fmt.Fprintln(app.Out)
				}
				if !paginate {
					if len(r.Body) == 0 {
						return nil
					}
					if json.Valid(r.Body) {
						return app.PrintJSON(json.RawMessage(r.Body))
					}
					return app.writeRaw(r.Body)
				}
				var items []json.RawMessage
				if err := json.Unmarshal(r.Body, &items); err != nil {
					return app.PrintJSON(json.RawMessage(r.Body))
				}
				pages = append(pages, items...)
				next := r.Next()
				if next == "" || len(items) == 0 {
					break
				}
				req.Path, req.Query = next, nil
			}
			return app.printRaw(pages)
		},
	}
	f := cmd.Flags()
	f.StringArrayVarP(&fields, "field", "f", nil, "add a field key=value (typed: numbers, true/false, null)")
	f.StringArrayVarP(&rawFields, "raw-field", "F", nil, "add a string field key=value")
	f.StringArrayVarP(&headers, "header", "H", nil, "add a request header")
	f.StringVar(&input, "input", "", "send this JSON file as the body (- for stdin)")
	f.BoolVar(&paginate, "paginate", false, "follow Link pagination and print one array")
	f.BoolVar(&nextcloud, "nextcloud", false, "authenticate with the Nextcloud app password instead of the token")
	f.BoolVarP(&include, "include", "i", false, "print the status and headers too")
	return cmd
}

func asErr(err error, target **api.Error) bool {
	e, ok := err.(*api.Error)
	if ok {
		*target = e
	}
	return ok
}

func newVersionCmd(app *App) *cobra.Command {
	var check bool
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Print the version (--check: compare with the latest release)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			app.Printf("%s\n", version.String())
			if !check {
				return nil
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 15*time.Second)
			defer cancel()
			c, err := api.New("https://api.github.com/")
			if err != nil {
				return err
			}
			var rel struct {
				TagName string `json:"tag_name"`
				HTMLURL string `json:"html_url"`
			}
			if _, err := c.Get(ctx, "/repos/alohasocial/cli/releases/latest", nil, &rel); err != nil {
				if api.IsStatus(err, http.StatusNotFound) {
					app.Printf("No release has been published yet.\n")
					return nil
				}
				return err
			}
			latest := strings.TrimPrefix(rel.TagName, "v")
			if latest == strings.TrimPrefix(version.Version, "v") {
				app.Printf("You have the latest release.\n")
			} else {
				app.Printf("The latest release is %s: %s\n", latest, rel.HTMLURL)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, "check GitHub for a newer release")
	return cmd
}
