<!--
SPDX-FileCopyrightText: 2026 Aloha Social contributors
SPDX-License-Identifier: MIT
-->

<h1 align="center">aloha</h1>

<p align="center">
  <strong>Aloha Social in your terminal.</strong><br>
  Read, post, reply and moderate from the command line, script it like <code>git</code>,
  or live in a full-screen, keyboard-driven client.
</p>

<p align="center">
  <img src="docs/media/tui.gif" alt="The aloha full-screen client: a sidebar with My Feed, For you, Local, Global, Photos, Videos, Activities and Direct messages, and a feed of posts with photos described by their alt text" width="860">
</p>

`aloha` is the command-line client of [Aloha Social](https://github.com/alohasocial/social),
next to the web app, the Apple apps, the Android app and the desktop app. It
speaks the same Mastodon-compatible API, so it also works with mastodon.social
and every other Mastodon-compatible server.

One small binary, no runtime, works over SSH.

---

## Why you'll like it

- **It's quick.** One command shows your feed, one more answers a post. No tabs, no
  scrolling past things you have seen, no waiting for a page to load.
- **It's scriptable.** Every command speaks `--json` (the server's own objects,
  untouched), `aloha watch --json` streams one event per line, and exit codes mean something. Post your
  release notes from CI, pipe your Saved posts into `jq`, or build a bot in ten lines of shell.
- **It's a real client, too.** `aloha tui` is a full-screen client with the
  same keyboard shortcuts as the web app (`j` `k` `l` `b` `r` `n` `?`), threads beside
  the feed, an inline composer, and a line that tells you when new posts have come in.
- **It signs in anywhere.** You get a short code to approve on your phone or laptop.
  No browser is needed on the machine you're on, so it works on a headless server over SSH.
  (The server has to offer this; see [Sign in](#sign-in).)
- **It's safe by default.** Tokens live in your OS keyring, and an expired token is renewed without asking you.
  Everything other people wrote is cleaned of terminal escape sequences before
  it reaches your screen, and a link whose text names another site is flagged.
- **It's accessible.** `--plain` gives screen-reader friendly output with no box drawing,
  no colour and no symbols. Alt text is always shown, and a picture without
  any says so.
- **It's tested against the real thing.** Every command has tests against a
  fake server, and an end-to-end test runs the real binary against a real
  Aloha Social server: posting, replying, favoriting, saving and deleting.
- **It's made for moderators.** Reports, account actions, domain blocks and trends
  can all be handled from the terminal.
- **It's Aloha Social all the way.** For you, Photos, Videos, Shorts, Collections, Statistics,
  On this day, account backups, attachments straight from your Files, and the same
  drafts here, on the web and in the apps.

## A quick tour

### Read your feed

```console
$ aloha feed -n 3
```

<img src="docs/media/feed.png" alt="aloha feed printing three posts with author, time, text, photo descriptions and counts" width="860">

Every item gets a number. Use it in the next command:

```console
$ aloha favorite @2
$ aloha reply @2 "Gorgeous light!"
$ aloha show @2          # the post with its whole thread
$ aloha open @2 --media  # its photos in your image viewer
```

### Write

```console
$ aloha post "Hello from the terminal 👋"
$ aloha post --media harbour.jpg --alt "Fishing boats in the harbour at dusk" "Evening walk"
$ aloha post --poll "Tea|Coffee|Both" --poll-expires 6h "Morning question"
$ aloha post --cw "Spoilers" "The butler did it."
$ aloha post --schedule "2026-12-24 09:00" "Merry Christmas!"
$ aloha post                       # opens $EDITOR, with the thread you reply to below the cut line
```

<img src="docs/media/post.gif" alt="Posting a photo with alt text, seeing it at the top of the feed, then favoriting and saving it with @1" width="860">

### Finish it later

```console
$ aloha post --draft "Notes from the harbour walk"
$ aloha drafts                     # what you have not sent yet
$ aloha drafts edit 6f96           # the start of its id is enough
$ aloha drafts post 6f96
$ aloha drafts connect             # once: the same drafts on all your devices
```

Drafts are on this machine only until you run `aloha drafts connect`. From then
on they are kept in the folder *Aloha Social/Drafts* of your own Nextcloud
Files, where the Aloha apps keep theirs, and are synced whenever you list or
change them. Without a connection everything goes on working and the next sync
catches up. If you changed a draft on two devices, you keep both versions.
`aloha drafts sync --off` stops it.

### Threads and Activities

<img src="docs/media/thread.png" alt="aloha show printing a post and its replies as an indented tree" width="860">

<img src="docs/media/activities.png" alt="aloha activities listing mentions with their text, and boosts of your posts" width="860">

```console
$ aloha activities --unread
$ aloha requests accept @anna
$ aloha messages send @ben "Lunch tomorrow?"
$ aloha watch activities           # live, until you press Ctrl-C
```

### Script it

```console
# The links of today's most favorited posts in Local
$ aloha feed local -n 40 --json | jq -r 'sort_by(-.favourites_count)[:5][].url'

# Post the latest release from CI, without any config file
$ ALOHA_SERVER=cloud.example.com ALOHA_TOKEN=$TOKEN aloha post "v2.1 is out: $URL"

# Follow everyone in a list of handles
$ xargs -n1 aloha follow < friends.txt

# Fix a typo: delete a post and post it again with new text
$ echo "The meetup is on Friday, not Thursday" | aloha delete @1 --redraft --yes

# Anything the API can do, with your sign-in
$ aloha api GET /api/v1/timelines/home -f limit=5 --paginate
```

<img src="docs/media/json.png" alt="aloha feed --json piped into jq" width="860">

### The full-screen client

```console
$ aloha tui
```

<img src="docs/media/tui-thread.png" alt="The full-screen client with the sidebar, My Feed in the middle and the open thread on the right" width="860">

On a wide terminal the thread opens beside the feed; on a narrow one it takes
its place. Pictures are described by their alt text; `v` opens them. The feed
is checked for new posts once a minute. The sidebar has the web app's places:
My Feed, For you, Local, Global, Photos, Videos, Shorts, Activities, Direct
messages and Discover, then your lists and tags.

Outside the full-screen client, commands such as `aloha feed` and `aloha show`
draw pictures inline in kitty, Ghostty, iTerm2, WezTerm and Sixel terminals.

| Key | | Key | |
|---|---|---|---|
| `j` / `k` | next / previous post | `n` | new post |
| `l` or `f` | favorite | `r` | reply |
| `b` | boost | `q` | quote |
| `s` | save | `e` | edit your post |
| `o` / Enter | open the thread | `x` | show content behind a warning |
| `1`–`9` | sidebar places | `/` | search |
| `a` | switch account | `:` | run any `aloha` command |
| `v` | open pictures and videos | `?` | all keys |

### Moderate

```console
$ aloha login cloud.example.com --admin   # moderator scopes; your server asks for your password
$ aloha mod reports
$ aloha mod account action @spammer@example.net suspend --text "Spam"
$ aloha mod domain-blocks add bad.example --severity suspend
```

## Install

Every [release](https://github.com/alohasocial/cli/releases/latest) has these files, for Intel (`amd64`) and ARM (`arm64`):

| Platform | File | How |
|---|---|---|
| macOS | `aloha_…_darwin_arm64.tar.gz` (Apple Silicon) or `…_darwin_amd64.tar.gz` (Intel) | see below |
| Windows | `aloha_…_windows_amd64.zip` or `…_windows_arm64.zip` | unpack it and put `aloha.exe` in a folder on your `PATH` |
| Debian, Ubuntu | `aloha_…_linux_amd64.deb` or `…_arm64.deb` | `sudo apt install ./aloha_…_linux_amd64.deb` |
| Fedora | `aloha_…_linux_amd64.rpm` or `…_arm64.rpm` | `sudo dnf install ./aloha_…_linux_amd64.rpm` |
| Any other Linux | `aloha_…_linux_amd64.tar.gz` or `…_arm64.tar.gz` | unpack it and put `aloha` in a folder on your `PATH` |
| Anywhere with Go | | `go install github.com/alohasocial/cli/cmd/aloha@latest` |

On a Mac, download it in the terminal:

```console
$ curl -fL https://github.com/AlohaSocial/cli/releases/download/v1.0.0/aloha_1.0.0_darwin_arm64.tar.gz | tar xz aloha
$ sudo mkdir -p /usr/local/bin && sudo mv aloha /usr/local/bin/
```

> [!NOTE]
> The macOS and Windows programs are not signed with a developer certificate yet.
> macOS blocks `aloha` if you download it with a browser; allow it under *System Settings →
> Privacy & Security*, or use the commands above. Windows may ask before the first
> start: choose *More info*, then *Run anyway*.

The archives also hold man pages and shell completions (bash, zsh, fish). Each release has
checksums with a Sigstore signature, and an SBOM for every archive.

## Sign in

```console
$ aloha login cloud.example.com
```

<img src="docs/media/login.png" alt="aloha login showing a short code and a link to approve the sign-in" width="860">

Open the link on any device, check the code and approve it. That's all.

> [!NOTE]
> Signing in with a code needs Aloha Social 1.0.0 or later on the server, or
> another server that offers it. On older ones `aloha login` uses a browser on the same machine;
> `aloha login --help` says how to do that over SSH.

| | |
|---|---|
| `aloha servers` | no account yet? find a server to join; see [Find a server](#find-a-server) |
| `aloha login SERVER --browser` | sign in with a browser on this machine instead |
| `aloha login SERVER --admin` | add the moderation scopes (always in the browser, where you confirm your password) |
| `aloha login --nextcloud` | add an app password of the Nextcloud your server runs on, for attaching from your Files and for syncing drafts |
| `aloha drafts connect` | the same, and sync your drafts right away |
| `aloha account list` / `use` / `whoami` | several accounts, one of them the default; `--account` on any command |
| `aloha logout` | sign out on the server and forget the token here |

`ALOHA_SERVER` and `ALOHA_TOKEN` skip all of this, for CI and bots.

### Find a server

```console
$ aloha servers                      # the ones you can join now come first
$ aloha servers --bluesky            # only those that support Bluesky
$ aloha servers --language de
$ aloha servers show social.example.org   # rules, terms, privacy policy, who runs it
$ aloha servers join social.example.org   # its sign-up page, if it still takes new accounts
```

The servers come from the [Aloha Directory](https://directory.aloha.social),
which signs its list; a list whose signature is not right is not shown. It is
fetched only when you run one of these commands, and sorted on your machine:
neither your language nor anything else about you is sent. The directory is
new, so the list may still be empty. Any server you know works with
`aloha login` as before.

## Output for scripts

- Text goes to stdout and progress goes to stderr. Colour is only used on a terminal, and `NO_COLOR` is honoured.
- `--json` prints exactly what the server sent; for `aloha servers` it is the verified
  list, with `bluesky`, `joinable` and `suggested` as true or false. `aloha watch --json` prints one event per line.
- Exit codes:

| Code | Meaning |
|---|---|
| 0 | OK |
| 1 | Other error |
| 2 | Usage error |
| 3 | Not signed in, or the sign-in ended |
| 4 | Not found |
| 5 | Refused (no permission, or the server rejected the request) |
| 6 | Rate-limited |
| 7 | Not offered by this server (an Aloha Social command on another server) |
| 8 | Network or server error |

A mistyped command or subcommand exits with 2 too, so a typo in a script never
passes for success.

## Configuration

| | macOS / Linux | Windows |
|---|---|---|
| Settings | `~/.config/aloha/config.toml` | `%AppData%\aloha\config.toml` |
| Tokens | Keychain / Secret Service | Credential Manager |
| Cache | `~/.cache/aloha` | `%LocalAppData%\aloha\cache` |
| Drafts, the last server list | `~/.local/state/aloha` | `%LocalAppData%\aloha\state` |

Display settings go into the `[ui]` section of `config.toml`:

```toml
[ui]
images = "auto"            # auto, on or off: draw pictures inline
time_format = "relative"   # relative ("5m") or absolute ("14:05")
cache_mb = 200             # how much space downloaded previews may take
mouse = true               # mouse support in aloha tui
plain = false              # always as with --plain
editor = "vim"             # used when $VISUAL and $EDITOR are not set
```

`ALOHA_CONFIG_DIR` keeps everything in one folder. On a machine without a
keyring, tokens go to a file only you can read, and `aloha` tells you so once.

## Works with

Aloha Social gets every command. Any other Mastodon-compatible server gets
everything except the Aloha Social features (For you, Collections, Statistics,
On this day, backups, attaching from your Files and syncing drafts). Those commands are hidden there, and if you call one anyway it
exits with code 7.

## Build from source

```console
$ git clone https://github.com/alohasocial/cli && cd cli
$ make build      # → ./aloha
$ make test
```

`make e2e` runs the real binary against a server. Use a test account, never
your own: it posts, replies and deletes as that account and cleans up after itself.

```console
$ ALOHA_E2E=1 ALOHA_SERVER=social.test ALOHA_TOKEN=$TEST_TOKEN make e2e
```

Go 1.26 or newer. See [CONTRIBUTING.md](CONTRIBUTING.md), and
[docs/SPEC.md](docs/SPEC.md) for the design.

## Licence

MIT. See [LICENSE](LICENSE).
