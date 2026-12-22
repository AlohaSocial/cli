// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package auth

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/alohasocial/cli/internal/api"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestDeviceSignInSurvivesAHiccup: a lost connection or a 502 while the person
// approves the code on their phone must not end the sign-in.
func TestDeviceSignInSurvivesAHiccup(t *testing.T) {
	unit := PollUnit
	PollUnit = time.Millisecond
	defer func() { PollUnit = unit }()
	c, _ := api.New("https://cloud.example.com")
	n := 0
	c.HTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		n++
		answer := func(status int, body string) (*http.Response, error) {
			return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
		}
		switch n {
		case 1:
			return nil, errors.New("connection reset by peer")
		case 2:
			return answer(502, "<html>Bad gateway</html>")
		}
		return answer(200, `{"access_token":"t"}`)
	})}
	info := &api.ServerInfo{OAuth: api.OAuthEndpoints{Token: "https://cloud.example.com/oauth/token"}}
	tok, err := PollDevice(context.Background(), c, info, &App{ClientID: "c"}, &DeviceCode{DeviceCode: "d", Interval: 1, ExpiresIn: 60})
	if err != nil || tok.AccessToken != "t" {
		t.Fatalf("token %+v err %v after %d polls", tok, err, n)
	}
}
