# Contributing to the Aloha CLI

Thank you for helping. A few things keep the project easy to work on:

- **Build and test:** `make build`, `make test` (or `make race`). Tests are hermetic: they run against a
  fake server in `internal/api/mocktest` and never touch your keychain (`ALOHA_KEYRING=file`).
- **Output changes:** text output is checked against golden files under `testdata/`. After an intended
  change run `make golden` and review the diff.
- **Style:** `gofmt`, `go vet` and `staticcheck` must be clean (`make lint`). Every source file starts with
  SPDX headers (`MIT`); the repository is REUSE-compliant.
- **Wording:** use the Aloha Social web app's terms (*My Feed, For you, Activities, Direct messages, Saved,
  Favorite, Boost, Unlisted*), so the CLI reads like the other clients.
- **Server text is untrusted.** Everything a server sends goes through `render.Clean` (or `CleanLine`)
  before it is printed, so posts cannot send terminal escape sequences.
- **Docs:** the command reference and man pages are generated from the command tree (`make docs`); edit
  the command's `Short`, `Long` and `Example` instead of the generated files.
- **Commits:** small, focused, with a message that says why. Pull requests run CI on Linux (required),
  macOS and Windows.
