// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package auth

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/alohasocial/cli/internal/api"
)

// LoginFlow is the start of Nextcloud's Login Flow v2.
type LoginFlow struct {
	Poll struct {
		Token    string `json:"token"`
		Endpoint string `json:"endpoint"`
	} `json:"poll"`
	Login string `json:"login"`
}

// AppPassword is what Login Flow v2 gives back.
type AppPassword struct {
	Server      string `json:"server"`
	LoginName   string `json:"loginName"`
	AppPassword string `json:"appPassword"`
}

// StartNextcloud begins Login Flow v2 at the Nextcloud root.
func StartNextcloud(ctx context.Context, c *api.Client) (*LoginFlow, error) {
	r, err := c.Do(ctx, api.Request{Method: http.MethodPost, Path: "/index.php/login/v2", FromRoot: true, NoAuth: true,
		Header: http.Header{"User-Agent": {ClientName}}})
	if err != nil {
		if api.IsStatus(err, http.StatusNotFound) {
			return nil, errors.New("this server is not a Nextcloud (no Login Flow v2)")
		}
		return nil, err
	}
	var lf LoginFlow
	if err := r.Decode(&lf); err != nil {
		return nil, err
	}
	if lf.Login == "" || lf.Poll.Token == "" {
		return nil, errors.New("the server's Login Flow answer was incomplete")
	}
	return &lf, nil
}

// PollNextcloud waits for the person to grant access (20 minutes at most).
func PollNextcloud(ctx context.Context, c *api.Client, lf *LoginFlow) (*AppPassword, error) {
	deadline := time.Now().Add(20 * time.Minute)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
		r, err := c.Do(ctx, api.Request{Method: http.MethodPost, Path: lf.Poll.Endpoint, Form: url.Values{"token": {lf.Poll.Token}}, NoAuth: true})
		if err != nil {
			if api.IsStatus(err, http.StatusNotFound) || passing(err) && ctx.Err() == nil {
				continue
			}
			return nil, err
		}
		var ap AppPassword
		if err := r.Decode(&ap); err != nil {
			return nil, err
		}
		if ap.AppPassword != "" {
			return &ap, nil
		}
	}
	return nil, ErrExpired
}

// DeleteAppPassword revokes the app password the client is using.
func DeleteAppPassword(ctx context.Context, c *api.Client) error {
	_, err := c.Do(ctx, api.Request{Method: http.MethodDelete, Path: "/ocs/v2.php/core/apppassword", FromRoot: true, UseNextcloud: true})
	return err
}
