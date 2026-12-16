// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

// Command aloha is the Aloha Social command-line client.
package main

import (
	"os"

	"github.com/alohasocial/cli/internal/cli"
)

func main() {
	os.Exit(cli.Main())
}
