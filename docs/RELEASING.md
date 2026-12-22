<!--
SPDX-FileCopyrightText: 2026 Aloha Social contributors
SPDX-License-Identifier: MIT
-->

# Making a release

Pushing a tag `vX.Y.Z` runs [release.yml](../.github/workflows/release.yml): it
runs the tests, builds every platform with GoReleaser, and puts the archives,
`.deb` and `.rpm` packages, checksums, SBOMs and the signature on a **draft**
release. Nothing on GitHub is public until someone publishes that draft.

`make snapshot` builds the same on your machine without publishing anything.

## Once, before the first release

| What | Why | Without it |
|---|---|---|
| Secrets `MACOS_SIGN_P12`, `MACOS_SIGN_PASSWORD` (Developer ID Application certificate, base64) and `MACOS_NOTARY_ISSUER_ID`, `MACOS_NOTARY_KEY_ID`, `MACOS_NOTARY_KEY` (App Store Connect API key) | macOS refuses to start downloaded programs that are not signed and notarized | The release works; the macOS binaries are unsigned and the Homebrew cask is left out |
| Repositories `AlohaSocial/homebrew-tap`, `AlohaSocial/scoop-bucket`, and a fork of `microsoft/winget-pkgs` as `AlohaSocial/winget-pkgs` | They hold the package descriptions | See the next line |
| Secret `TAP_GITHUB_TOKEN`: a token that may write to these three | The workflow's own token reaches only this repository | Homebrew, Scoop and winget are left out |

Set the token only when all three repositories exist: with it, a missing one
makes the release fail.

## Every time

1. Check that CI on `main` is green, and run `make e2e` against a test server.
2. Tag and push: `git tag -s v1.0.0 && git push origin v1.0.0`. A tag such as
   `v1.0.0-rc.1` makes a pre-release and leaves the package managers alone.
3. Read the draft release, then publish it soon: the Homebrew, Scoop and winget
   descriptions are pushed by the workflow and point at files that can be
   downloaded only from then on.
4. After the first release, take the "No release has been tagged yet" note out
   of the README, and any install command that does not work yet.
