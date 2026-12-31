// SPDX-FileCopyrightText: 2026 Aloha Social contributors
// SPDX-License-Identifier: MIT

package main

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestManPageHasNoDate(t *testing.T) {
	c := &cobra.Command{Use: "aloha", Short: "Aloha Social in your terminal"}
	head, _, _ := strings.Cut(manPage(c), "\n")
	if want := `.TH "ALOHA" 1 "" "Aloha CLI" "Aloha CLI Manual"`; head != want {
		t.Errorf("header is %s, want %s", head, want)
	}
}
