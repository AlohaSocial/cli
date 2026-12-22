// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

// Package auth signs in: app registration, the device flow, the browser flow
// with a loopback redirect, refreshing and revoking, and Nextcloud's Login
// Flow v2.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/alohasocial/cli/internal/api"
)

// ClientName is how the app shows up on consent pages and in "authorized apps".
const ClientName = "Aloha Social CLI"

// Website is registered with the app.
const Website = "https://github.com/alohasocial/cli"

// OOB is the out-of-band redirect URI.
const OOB = "urn:ietf:wg:oauth:2.0:oob"

// App is a registered OAuth client.
type App struct {
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
}

// Token is an answer of the token endpoint.
type Token struct {
	AccessToken  string    `json:"access_token"`
	TokenType    string    `json:"token_type"`
	Scope        string    `json:"scope"`
	CreatedAt    api.Int64 `json:"created_at"`
	ExpiresIn    api.Int64 `json:"expires_in"`
	RefreshToken string    `json:"refresh_token"`
}

// ExpiresAt is when the access token stops working, or zero for never.
func (t *Token) ExpiresAt() time.Time {
	if t.ExpiresIn <= 0 {
		return time.Time{}
	}
	return time.Now().Add(time.Duration(t.ExpiresIn) * time.Second).UTC()
}

// Register registers this CLI with the server.
func Register(ctx context.Context, c *api.Client, info *api.ServerInfo, redirectURIs []string, scopes string) (*App, error) {
	form := url.Values{
		"client_name":   {ClientName},
		"redirect_uris": {strings.Join(redirectURIs, "\n")},
		"scopes":        {scopes},
		"website":       {Website},
	}
	var app App
	r, err := c.Do(ctx, api.Request{Method: http.MethodPost, Path: info.OAuth.Registration, Form: form, NoAuth: true})
	if err != nil {
		return nil, fmt.Errorf("registering the app failed: %w", err)
	}
	if err := r.Decode(&app); err != nil {
		return nil, err
	}
	if app.ClientID == "" {
		return nil, errors.New("the server registered the app but sent no client id")
	}
	return &app, nil
}

// DeviceCode is the answer of the device authorization endpoint.
type DeviceCode struct {
	DeviceCode              string    `json:"device_code"`
	UserCode                string    `json:"user_code"`
	VerificationURI         string    `json:"verification_uri"`
	VerificationURIComplete string    `json:"verification_uri_complete"`
	ExpiresIn               api.Int64 `json:"expires_in"`
	Interval                api.Int64 `json:"interval"`
}

// StartDevice begins RFC 8628 device authorization.
func StartDevice(ctx context.Context, c *api.Client, info *api.ServerInfo, app *App, scopes string) (*DeviceCode, error) {
	if info.OAuth.Device == "" {
		return nil, ErrNoDeviceFlow
	}
	form := url.Values{"client_id": {app.ClientID}, "scope": {scopes}}
	if app.ClientSecret != "" {
		form.Set("client_secret", app.ClientSecret)
	}
	r, err := c.Do(ctx, api.Request{Method: http.MethodPost, Path: info.OAuth.Device, Form: form, NoAuth: true})
	if err != nil {
		if api.IsStatus(err, http.StatusNotFound) {
			return nil, ErrNoDeviceFlow
		}
		return nil, err
	}
	var dc DeviceCode
	if err := r.Decode(&dc); err != nil {
		return nil, err
	}
	if dc.DeviceCode == "" || dc.UserCode == "" {
		return nil, ErrNoDeviceFlow
	}
	if dc.Interval <= 0 {
		dc.Interval = 5
	}
	if dc.ExpiresIn <= 0 {
		dc.ExpiresIn = 600
	}
	return &dc, nil
}

// ErrNoDeviceFlow means the server has no device authorization; use the browser.
var ErrNoDeviceFlow = errors.New("this server does not offer sign-in with a code; use --browser")

// ErrDenied means the person refused the request.
var ErrDenied = errors.New("the sign-in was denied")

// ErrExpired means nobody approved the code in time.
var ErrExpired = errors.New("the code expired before it was approved; run `aloha login` again")

// PollUnit is one second of the server's polling interval; tests shrink it.
var PollUnit = time.Second

// PollDevice waits until the device code is approved, denied or expired.
func PollDevice(ctx context.Context, c *api.Client, info *api.ServerInfo, app *App, dc *DeviceCode) (*Token, error) {
	interval := time.Duration(dc.Interval) * PollUnit
	deadline := time.Now().Add(time.Duration(dc.ExpiresIn) * time.Second)
	form := url.Values{
		"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
		"device_code": {dc.DeviceCode},
		"client_id":   {app.ClientID},
	}
	if app.ClientSecret != "" {
		form.Set("client_secret", app.ClientSecret)
	}
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(interval):
		}
		if time.Now().After(deadline) {
			return nil, ErrExpired
		}
		r, err := c.Do(ctx, api.Request{Method: http.MethodPost, Path: info.OAuth.Token, Form: form, NoAuth: true})
		if err == nil {
			var t Token
			if err := r.Decode(&t); err != nil {
				return nil, err
			}
			if t.AccessToken == "" {
				return nil, errors.New("the server approved the sign-in but sent no token")
			}
			return &t, nil
		}
		if passing(err) && ctx.Err() == nil {
			// RFC 8628 §3.5: ask less often after a connection problem
			if interval < 30*PollUnit {
				interval += 5 * PollUnit
			}
			continue
		}
		var apiErr *api.Error
		if !errors.As(err, &apiErr) {
			return nil, err
		}
		switch apiErr.Code {
		case "authorization_pending":
		case "slow_down":
			interval += 5 * PollUnit
		case "access_denied":
			return nil, ErrDenied
		case "expired_token":
			return nil, ErrExpired
		default:
			return nil, err
		}
	}
}

// passing says whether err is a hiccup of the network or the server, which
// must not end a sign-in the person is just approving on their phone.
func passing(err error) bool {
	var ne *api.NetworkError
	if errors.As(err, &ne) {
		return true
	}
	var ae *api.Error
	return errors.As(err, &ae) && (ae.Status >= 500 || ae.Status == http.StatusTooManyRequests)
}

// Browser is the authorization-code flow with PKCE and a loopback redirect.
type Browser struct {
	// Open opens a URL in a browser; when it fails, the URL is only printed.
	Open func(string) error
	// Show tells the person what to do (prints the URL).
	Show func(authURL string, opened bool)
	// Port is the loopback port; 0 picks a free one.
	Port int
}

// SignIn registers an app for the loopback redirect and runs the flow.
func (b *Browser) SignIn(ctx context.Context, c *api.Client, info *api.ServerInfo, scopes string) (*App, *Token, error) {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", b.Port))
	if err != nil {
		return nil, nil, fmt.Errorf("could not listen for the browser's answer: %w", err)
	}
	defer ln.Close()
	redirect := fmt.Sprintf("http://127.0.0.1:%d/callback", ln.Addr().(*net.TCPAddr).Port)
	app, err := Register(ctx, c, info, []string{redirect}, scopes)
	if err != nil {
		return nil, nil, err
	}
	verifier := randomString(48)
	state := randomString(24)
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{
		"client_id":     {app.ClientID},
		"redirect_uri":  {redirect},
		"response_type": {"code"},
		"scope":         {scopes},
		"state":         {state},
	}
	if info.OAuth.PKCE || info.IsAloha {
		q.Set("code_challenge", base64.RawURLEncoding.EncodeToString(sum[:]))
		q.Set("code_challenge_method", "S256")
	}
	authURL := info.OAuth.Authorize + "?" + q.Encode()

	type result struct {
		code string
		err  error
	}
	done := make(chan result, 1)
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second}
	served := false
	srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/callback" || served {
			http.NotFound(w, r)
			return
		}
		served = true
		qq := r.URL.Query()
		var res result
		switch {
		case qq.Get("state") != state:
			res.err = errors.New("the browser's answer did not match this sign-in (state mismatch)")
		case qq.Get("error") != "":
			res.err = fmt.Errorf("%w: %s", ErrDenied, qq.Get("error"))
		case qq.Get("code") == "":
			res.err = errors.New("the browser's answer carried no code")
		default:
			res.code = qq.Get("code")
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		msg := "You are signed in to Aloha Social CLI. You can close this tab and return to the terminal."
		if res.err != nil {
			msg = "Signing in did not finish: " + res.err.Error()
		}
		fmt.Fprintf(w, `<!doctype html><meta charset="utf-8"><title>Aloha Social CLI</title><body style="font-family:system-ui;margin:4em auto;max-width:32em"><h1>Aloha Social CLI</h1><p>%s</p>`, html.EscapeString(msg))
		done <- res
	})
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	opened := false
	if b.Open != nil {
		opened = b.Open(authURL) == nil
	}
	if b.Show != nil {
		b.Show(authURL, opened)
	}
	var res result
	select {
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	case res = <-done:
	case <-time.After(10 * time.Minute):
		return nil, nil, ErrExpired
	}
	if res.err != nil {
		return nil, nil, res.err
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {res.code},
		"redirect_uri":  {redirect},
		"client_id":     {app.ClientID},
		"code_verifier": {verifier},
	}
	if app.ClientSecret != "" {
		form.Set("client_secret", app.ClientSecret)
	}
	tok, err := tokenRequest(ctx, c, info, form)
	if err != nil {
		return nil, nil, err
	}
	return app, tok, nil
}

// Refresh exchanges a refresh token for a new pair. The old pair stops working.
func Refresh(ctx context.Context, c *api.Client, info *api.ServerInfo, clientID, clientSecret, refreshToken string) (*Token, error) {
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
		"client_id":     {clientID},
	}
	if clientSecret != "" {
		form.Set("client_secret", clientSecret)
	}
	return tokenRequest(ctx, c, info, form)
}

// Revoke signs the token out on the server.
func Revoke(ctx context.Context, c *api.Client, info *api.ServerInfo, clientID, clientSecret, token string) error {
	form := url.Values{"token": {token}, "client_id": {clientID}}
	if clientSecret != "" {
		form.Set("client_secret", clientSecret)
	}
	_, err := c.Do(ctx, api.Request{Method: http.MethodPost, Path: info.OAuth.Revoke, Form: form, NoAuth: true})
	return err
}

func tokenRequest(ctx context.Context, c *api.Client, info *api.ServerInfo, form url.Values) (*Token, error) {
	r, err := c.Do(ctx, api.Request{Method: http.MethodPost, Path: info.OAuth.Token, Form: form, NoAuth: true})
	if err != nil {
		return nil, err
	}
	var t Token
	if err := r.Decode(&t); err != nil {
		return nil, err
	}
	if t.AccessToken == "" {
		return nil, errors.New("the server sent no access token")
	}
	return &t, nil
}

func randomString(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)[:n]
}
