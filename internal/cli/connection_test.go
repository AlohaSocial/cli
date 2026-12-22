// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alohasocial/cli/internal/api/mocktest"
)

// slowLine delays requests by different times, so that they overtake each other.
type slowLine struct {
	mu sync.Mutex
	n  int
}

func (s *slowLine) RoundTrip(r *http.Request) (*http.Response, error) {
	s.mu.Lock()
	s.n++
	d := time.Duration(5+(s.n*17)%40) * time.Millisecond
	s.mu.Unlock()
	time.Sleep(d)
	return http.DefaultTransport.RoundTrip(r)
}

// TestParallelRequestsRenewTheTokenOnce: the TUI asks for several things at
// once. When the token has ended, every renewal ends the one before it, so
// more than one signs the person out at random.
func TestParallelRequestsRenewTheTokenOnce(t *testing.T) {
	for round := 0; round < 4; round++ {
		e := newEnv(t, mocktest.Options{})
		app, _, _ := newTestApp("")
		c, _, err := app.Client(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		c.HTTP = &http.Client{Transport: &slowLine{}}
		e.srv.ExpireAll()
		var wg sync.WaitGroup
		for i := 0; i < 6; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := c.Get(context.Background(), "/api/v1/timelines/home", nil, nil); err != nil {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
		if e.srv.RefreshCalls != 1 {
			t.Errorf("renewed %d times", e.srv.RefreshCalls)
		}
	}
}

func TestUploadStillProcessingIsAnError(t *testing.T) {
	e := newEnv(t, mocktest.Options{})
	wait, poll := mediaWait, mediaPoll
	mediaWait, mediaPoll = 30*time.Millisecond, 5*time.Millisecond
	defer func() { mediaWait, mediaPoll = wait, poll }()
	e.srv.Stub("POST", "/api/v2/media", 202, map[string]any{"id": "m1", "type": "video"})
	e.srv.Stub("GET", "/api/v1/media/m1", 206, map[string]any{"id": "m1", "type": "video"})
	_, stderr, code := e.run("", "post", "--media", writeTemp(t, "v.mp4", "x"), "hello")
	if code == 0 || !strings.Contains(stderr, "still processing") {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if e.srv.CallsTo("POST", "/api/v1/statuses") != 0 {
		t.Error("posted without the video")
	}
}

func writeTemp(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}
