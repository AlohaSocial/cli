// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package cli

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// openWithSystem hands a URL or file to the desktop: open on macOS, xdg-open
// on Linux and the BSDs, the URL handler on Windows. Only http(s) URLs and
// local paths are passed on.
func openWithSystem(target string) error {
	if strings.Contains(target, "://") && !strings.HasPrefix(target, "https://") && !strings.HasPrefix(target, "http://") {
		return errors.New("only http and https links are opened")
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", target)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	default:
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return errors.New("no graphical session")
		}
		cmd = exec.Command("xdg-open", target)
	}
	cmd.Stdout = nil
	cmd.Stderr = nil
	return cmd.Start()
}
