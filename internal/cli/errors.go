// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/alohasocial/cli/internal/api"
	"github.com/alohasocial/cli/internal/auth"
	"github.com/alohasocial/cli/internal/render"
	"github.com/alohasocial/cli/internal/store"
)

// Exit codes, as documented in the README and `aloha help exit-codes`.
const (
	ExitOK          = 0
	ExitGeneral     = 1
	ExitUsage       = 2
	ExitAuth        = 3
	ExitNotFound    = 4
	ExitRefused     = 5
	ExitRateLimited = 6
	ExitUnsupported = 7
	ExitNetwork     = 8
)

// ExitError carries an exit code.
type ExitError struct {
	Code int
	Err  error
}

func (e *ExitError) Error() string { return e.Err.Error() }
func (e *ExitError) Unwrap() error { return e.Err }

// usageErr is a usage error (exit 2).
func usageErr(format string, args ...any) error {
	return &ExitError{Code: ExitUsage, Err: fmt.Errorf(format, args...)}
}

// errUnsupported is exit 7.
func errUnsupported(what string) error {
	return &ExitError{Code: ExitUnsupported, Err: fmt.Errorf("%s is an Aloha Social feature; this server does not offer it", what)}
}

// ExitCode maps an error to the documented exit code.
func ExitCode(err error) int {
	if err == nil {
		return ExitOK
	}
	var ee *ExitError
	if errors.As(err, &ee) {
		return ee.Code
	}
	if errors.Is(err, store.ErrNotSignedIn) || errors.Is(err, api.ErrNoNextcloud) ||
		errors.Is(err, auth.ErrDenied) || errors.Is(err, auth.ErrExpired) {
		return ExitAuth
	}
	var ae *api.Error
	if errors.As(err, &ae) {
		switch {
		case ae.Status == http.StatusUnauthorized:
			return ExitAuth
		case ae.Status == http.StatusForbidden && ae.Code == "account-not-set-up":
			return ExitAuth
		case ae.Status == http.StatusNotFound:
			return ExitNotFound
		case ae.Status == http.StatusForbidden || ae.Status == http.StatusUnprocessableEntity || ae.Status == http.StatusConflict || ae.Status == http.StatusBadRequest:
			return ExitRefused
		case ae.Status == http.StatusTooManyRequests:
			return ExitRateLimited
		case ae.Status == http.StatusNotImplemented:
			return ExitUnsupported
		case ae.Status >= 500:
			return ExitNetwork
		}
		return ExitGeneral
	}
	var ne *api.NetworkError
	if errors.As(err, &ne) || errors.Is(err, context.DeadlineExceeded) {
		return ExitNetwork
	}
	return ExitGeneral
}

// Explain turns an error into the message printed before exiting.
func Explain(err error) string { return render.Clean(explain(err)) }

func explain(err error) string {
	var ae *api.Error
	if errors.As(err, &ae) {
		switch {
		case ae.Status == http.StatusForbidden && ae.Code == "account-not-set-up":
			msg := "your Nextcloud user has no Aloha Social account yet"
			if ae.SetupURL != "" {
				msg += ": choose a username at " + ae.SetupURL
			}
			return msg
		case ae.Status == http.StatusUnauthorized:
			return "the server did not accept the sign-in (" + ae.Error() + "): run `aloha login` again"
		case ae.Status == http.StatusNotFound && ae.Message == "":
			return "not found"
		case ae.Status == http.StatusTooManyRequests:
			s := "the server is rate-limiting requests"
			if ae.RetryAfter > 0 {
				s += fmt.Sprintf("; try again in %s", ae.RetryAfter.Round(1e9))
			}
			return s
		}
	}
	return err.Error()
}
