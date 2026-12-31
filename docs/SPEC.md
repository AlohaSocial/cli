# Aloha Social CLI (`aloha`): specification

Status: draft 1, 2026-12-16. Decisions below were made by Frank Karlitschek on 2026-12-16.
Server reference: AlohaSocial/social `main` 9c51007b0, `docs/API.md`.

## 1. Purpose

A command-line client for Aloha Social, next to the web app, the Apple apps
(iOS/iPadOS/macOS/watchOS/visionOS/tvOS), the Android app and the Qt desktop app
(Windows/Linux/macOS). It has two faces in one binary:

- **Commands** that do one thing and exit (`aloha feed`, `aloha post "…"`), for
  people at a terminal and for scripts, bots, cron jobs and CI.
- **A full-screen terminal UI** (`aloha tui`) for reading, replying and
  moderating with the keyboard.

### Audience

All four, in this order of influence on design trade-offs:

1. **Scripting and bots**: stable JSON, exit codes and non-interactive sign-in.
2. **Terminal users**: fast, keyboard-driven, works over SSH.
3. **Server admins and moderators**: reports and account actions without the web UI.
4. **Accessibility and low bandwidth**: plain text that works with screen readers, small
   transfers, no required graphics.

## 2. Decisions

| Topic | Decision |
|---|---|
| Shape | Subcommands plus an optional TUI (`aloha tui`) |
| Servers | Full feature set on Aloha Social; the core on any Mastodon-compatible server, with commands for Aloha-only features hidden there. Bluesky is not signed in to directly. |
| Language | Go, one static binary per platform |
| v1 scope | Everything: read & write, Activities & messages, profile & relations, moderation & admin |
| Sign-in | OAuth device code by default; `--browser` uses a loopback redirect; admin scopes always go through the browser |
| Secrets | OS keyring; a 0600 file as fallback on machines without one (with a warning); `ALOHA_TOKEN` overrides |
| Media | Inline images on terminals that support it (kitty, iTerm2, WezTerm, Sixel); otherwise a text placeholder with alt text and the link; `aloha open` hands off to the system viewer |
| Output | Readable text by default, `--json`, NDJSON when streaming, documented exit codes |
| Accounts | Several, one of them the default; `--account` on every command |
| Nextcloud extras | Optional in v1: a second sign-in (Nextcloud Login Flow v2) for attaching from Files, importing events into Calendar and the Nextcloud Assistant |
| Break reminder | Not shown by the CLI or the TUI; only the server setting can be changed (`aloha settings break-reminder`) |
| Languages | English only in v1 (strings kept in one catalog so translation can come later) |
| Name | Binary `aloha`; repository `AlohaSocial/CLI` |
| Licence | MIT (like Apple and Android), SPDX headers, REUSE-compliant |
| Distribution | GitHub releases (GoReleaser) and `go install`, Homebrew tap, .deb/.rpm, winget and Scoop |

## 3. Non-goals for v1

- Showing the break reminder (see §2).
- Signing in to Bluesky directly. The Aloha server's own Bluesky bridge features are
  in scope where they are plain client-API routes (feeds, identity status).
- Playing video in the terminal. `aloha open` hands video to the system player.
- AI on the device. The Nextcloud Assistant runs on the server and is only used
  when the Nextcloud sign-in exists.
- Translated texts in the CLI (English only, see §2).
- Push notifications while the CLI is not running. `aloha watch` covers the live
  case.

## 4. Architecture

```
cmd/aloha/            main, cobra command tree
internal/api/         typed REST client: Mastodon entities + Aloha extensions,
                      pagination (Link headers), rate-limit handling, retries
internal/auth/        app registration, device flow, loopback flow (PKCE),
                      refresh with cross-process lock, Nextcloud Login Flow v2
internal/store/       config (TOML), keyring/file secrets, cache, local drafts,
                      "last listing" index for @N references
internal/drafts/      draft sync: file format, merge rules, WebDAV folder
internal/directory/   the signed server list of the Aloha Directory: verification,
                      order, sign-up check
internal/stream/      WebSocket streaming client, falls back to polling
internal/render/      text, JSON and NDJSON renderers; HTML→text for post content
internal/termimg/     kitty / iTerm2 / Sixel detection and encoding
internal/tui/         Bubble Tea app (panes, keymap, composer)
internal/features/    server detection and the feature table (§12)
```

Libraries (all MIT, BSD or Apache, so the binary can be MIT): `spf13/cobra`,
`charmbracelet/bubbletea` + `lipgloss` + `bubbles`, `zalando/go-keyring` (or
`99designs/keyring` if the file fallback is easier there), `coder/websocket`,
`BurntSushi/toml`, an HTML→text converter, `golang.org/x/term`.
Minimum Go version: the current stable release at the time the work starts.

## 5. Sign-in and accounts

### 5.1 Server discovery

`aloha login cloud.example.com` (scheme optional, https assumed):

1. `GET /.well-known/oauth-authorization-server` gives the real endpoint paths
   (on Aloha these sit under the app's path, not the domain root). Without the
   document, fall back to Mastodon's root paths.
2. `GET /api/v2/instance` (fall back to v1) and NodeInfo decide whether the
   server is Aloha Social or another Mastodon-compatible server (§12).

### 5.2 App registration

`POST /api/v1/apps` with `client_name: "Aloha CLI"`, `website`, the scopes, and
the redirect URIs `urn:ietf:wg:oauth:2.0:oob` plus, for `--browser`,
`http://127.0.0.1:<port>/callback`. The server compares redirect URIs as exact
strings, so the loopback port is picked before registering, and the CLI
registers once per sign-in rather than once per server.

### 5.3 Device code (default)

`POST /oauth/device_authorization` → the CLI prints:

```
To sign in, open  https://cloud.example.com/apps/social/oauth/device
and enter the code  WDJB-MJHT      (expires in 10 minutes)
Waiting for approval…
```

It also prints `verification_uri_complete` as a QR code when stdout is a TTY
and `--no-qr` is not set. It polls `/oauth/token` at `interval`, honouring
`slow_down`, and stops on `access_denied` and `expired_token` with a clear
message.

The server refuses `admin` scopes and `write:migration` over the device flow, by
design.

### 5.4 Browser and loopback (`--browser`, and always for `--admin`)

Authorization code with PKCE (S256) and `state`. A loopback listener on
127.0.0.1 receives the code. When no browser can be opened, the URL is printed
instead. Admin scopes go through `/oauth/authorize/confirmed`, where Nextcloud
asks for the password.

`aloha login --admin` asks for the scopes in §5.6 plus `admin:read admin:write`.

### 5.5 Tokens

- Access tokens expire (24 h after a refresh, 365 days at most) and refresh
  tokens **rotate on every use; presenting a spent refresh token revokes the
  whole authorization**. Two `aloha` processes refreshing at once would sign the
  account out, so refreshing takes an exclusive file lock
  (`<state>/locks/<account>.lock`): the process reads the newest token after
  getting the lock and refreshes only if that one is still stale.
- On a 401 (`the access_token has expired`), refresh once and retry. On a second
  401, or when the account was revoked, exit with code 3 and say to run
  `aloha login` again.
- A 403 with `account-not-set-up` prints the `setup_url`.
- `aloha logout` calls `/oauth/revoke`, then deletes the secrets.

### 5.6 Scopes

Default: `read write follow push`. Admin: add `admin:read admin:write`.
`--scopes` overrides this for bots that should get less, e.g. `--scopes "write:statuses"`.

### 5.7 Nextcloud sign-in (optional)

`aloha login --nextcloud` (also offered at the end of a normal sign-in on an Aloha
server) runs Nextcloud **Login Flow v2**: `POST /index.php/login/v2`, print the
login URL (same style as §5.3), poll until an app password is returned. That
app password is stored next to the OAuth token. It is sent as HTTP Basic with
`OCS-APIRequest: true` only to the routes that need it (Files/WebDAV, calendar
import, Assistant, drafts). A command that needs it and does not have it says which
login to run. `aloha logout` deletes the app password through Nextcloud's own
endpoint.

**Drafts.** The same app password lets the drafts travel. They are files in the
account's own Nextcloud, `Aloha Social/Drafts/<UUID IN CAPITALS>.json`, in the
format and with the merge rules every Aloha client shares (`internal/drafts`):

- A draft has the same UUID everywhere. A deletion leaves a tombstone for 60
  days, so that a device that was offline does not bring the draft back.
- Changed on one side: the newer version wins. Changed on both: the newer one
  stays the draft and the older is kept beside it as a copy. An edit outweighs
  a deletion.
- Writes carry `If-Match` or `If-None-Match`, so nothing is overwritten unseen.
  A file of a later format, or one that cannot be read, is left alone; fields
  this client does not know go back as they came.
- What was last agreed on is remembered per account in the state directory: ids,
  times and ETags, no text. `logout` keeps that record, and the drafts.

`aloha drafts connect` asks for the app password, once and only when it is
called; an account that has one syncs without asking. After that a sync runs
before drafts are listed, edited or posted and after one is made, changed or
deleted. It gives up after 5 seconds without an answer, warns on stderr and
never changes the exit code of the command it goes with. One sync runs at a time
per account, under a file lock. `aloha drafts sync` does it by hand,
`--off`/`--on` turn it off and on again.

A draft is posted with its own idempotency key, so one that is sent
twice is posted once. One that cannot be posted whole (a thread, attachments that are only on
another device, a picture card, an audience this version does not know) is
refused with exit code 5.

### 5.8 Several accounts

- An account is named `user@server`. `aloha account list | use <name> | remove <name> | whoami`.
- `--account <name>` or `ALOHA_ACCOUNT` on any command; otherwise the default.
- Non-interactive use: `ALOHA_SERVER` + `ALOHA_TOKEN` skip the config completely
  (CI). No refreshing happens then.

### 5.9 Finding a server

`aloha servers` shows the servers of the Aloha Directory, the list that every
Aloha app suggests from (`internal/directory`; the contract is `docs/lists.md`
of the directory).

- **Two files**, `keys.json` and `servers.json` under
  `https://directory.aloha.social/lists/v1/`, and no other address; redirects are not
  followed. The root key is compiled in; no flag, setting or environment
  variable replaces it.
- **Verification**: the Ed25519 signature is checked over the exact bytes of the payload,
  before they are parsed: the key set against the root key, the list against the
  active keys of that set. At most 8 MB are read. A serial has to be higher than the last accepted
  one, unless the payload is the same. After a wrong signature or serial both files are
  fetched once more. Failures are not reported anywhere.
- **The last list** is kept in the state directory as it was signed, and verified again
  whenever it is used. Once none of its signers is trusted any more it is
  dropped, and its serial with it. It is used without asking again for 5 minutes, and with a
  warning when no newer one can be had. It is marked as old after `expires_at` and not
  shown after 90 days.
- **Privacy**: fetched only by these commands, never by another one, without cookies,
  `If-None-Match`, language, or the version in the `User-Agent`. Filters and order are local. Logos are not
  fetched.
- **Order**: can be joined now (`signup.state` open and not full), shares the language
  (`--language`, or the locale's), featured, `weight × balance`, name. The first that can be
  joined is marked *Suggested*. Bluesky is supported where `atproto.enabled` is
  true, and not where it is missing.
- **Text of the list** is cleaned like posts are (§13) and cut to a sensible length. Entries
  whose `domain` is not a plain host name are left out, as are links that are not https.
- **`join`** asks the server's own `/api/v2/instance` whether `registrations.enabled` is
  still true, then opens or prints `registrations.url`, which has to be https on that
  host. Exit codes: 4 not listed, 5 full or closed, 8 no list, or no usable answer.

## 6. Storage

| What | macOS / Linux | Windows |
|---|---|---|
| Config (`config.toml`: accounts, defaults, UI options) | `$XDG_CONFIG_HOME/aloha` (default `~/.config/aloha`) | `%AppData%\aloha` |
| Secrets | Keychain / Secret Service; fallback `…/aloha/secrets.toml` (0600) | Credential Manager; fallback as left |
| Cache (images, instance info) | `$XDG_CACHE_HOME/aloha` | `%LocalAppData%\aloha\cache` |
| State (drafts, what was last synced, last listing, last server list, locks) | `$XDG_STATE_HOME/aloha` | `%LocalAppData%\aloha\state` |

`ALOHA_CONFIG_DIR` overrides all of them, for tests and portable setups. The
file fallback prints a one-line warning once per account. Nothing secret is
ever written to config.toml or to logs; `--debug` redacts `Authorization`
headers and tokens.

## 7. Commands (v1)

Wording follows the web app (Frank's rule of 2026-11-22): *My Feed, For you,
Local, Global, Activities, Direct messages, Saved, Drafts, Statistics, Favorite,
Boost*. Command names are short English verbs or nouns.

**Referring to posts and accounts.** Wherever a post is expected: its id, its
URL, or `@N` = the Nth item of the last listing in this terminal session (kept
in state per account). Accounts: `@user`, `@user@server` or an account URL.

### Sign-in and accounts
```
aloha login [SERVER] [--browser] [--admin] [--nextcloud] [--scopes S] [--no-qr]
aloha logout [ACCOUNT] [--all]
aloha account list | use NAME | remove NAME | whoami
aloha servers [--bluesky] [--language de] [--limit N|--all]   # find a server (§5.9)
aloha servers show SERVER | join SERVER
```

### Reading
```
aloha feed [my|foryou|local|global|photos|videos|shorts] [--scope my|local|global] [--limit N] [--since ID] [--max ID] [--all]
aloha feed tag TAG | list NAME|ID | bluesky FEED
aloha show POST                 # the post with its thread (ancestors + replies)
aloha thread POST               # only the replies, as a tree
aloha search TEXT [--people|--tags|--posts] [--resolve]
aloha discover                  # trending tags, posts, suggested people
aloha open POST|ACCOUNT|URL     # in the browser; media in the system viewer/player
```

### Writing
```
aloha post [TEXT|-] [--reply-to POST] [--quote POST] [--media FILE --alt TEXT]...
           [--cw TEXT] [--visibility public|unlisted|followers|direct]
           [--poll "A|B|C" --poll-expires 1d --poll-multiple] [--lang de]
           [--schedule "2026-12-24 09:00"] [--sensitive] [--edit]
           [--from-files PATH]          # Nextcloud Files, needs the Nextcloud sign-in
aloha reply POST [TEXT|-]       # short form of post --reply-to
aloha edit POST                 # opens $EDITOR with the current text
aloha delete POST [--redraft]
aloha favorite|unfavorite POST  aloha boost|unboost POST
aloha save|unsave POST          aloha pin|unpin POST
aloha vote POST CHOICE...
aloha drafts list|edit|post|delete   # kept locally, synced once connected (§5.7)
aloha drafts connect | sync [--on|--off]
aloha scheduled list|edit|cancel
```
No text and stdin a TTY → opens `$VISUAL`/`$EDITOR` with a commented template
(account, audience, character count, attached files). `-` reads from stdin.
Before uploading, it checks the server's limits from `/api/v2/instance`
(characters, attachments, media sizes).

### Activities and messages
```
aloha activities [--unread] [--types mention,follow,…] [--mark-read]
aloha requests [accept|reject ACCOUNT]          # follow requests
aloha messages list | show CONVERSATION | send @user TEXT
aloha watch [my|local|global|activities|tag TAG|list ID] [--json]   # NDJSON with --json
```
`watch` uses the streaming WebSocket from `configuration.urls.streaming`; when
there is none, it polls (every 30 s, with backoff) and prints only what is new.

### Profile and relations
```
aloha profile [ACCOUNT] [--posts|--photos|--videos|--tagged|--collections]
aloha profile edit [--name] [--bio] [--avatar FILE] [--header FILE] [--field "k=v"]... [--locked]
aloha follow|unfollow|block|unblock|mute|unmute ACCOUNT
aloha muted | blocked
aloha report POST...|ACCOUNT [--category C] [--comment TEXT] [--rule ID] [--forward]
aloha followers|following [ACCOUNT]
aloha lists list | show | create | rename | delete | add | remove
aloha tags followed | follow TAG | unfollow TAG
aloha filters list | add | edit | delete
aloha collections list | show | create | add | remove      # Aloha only
aloha saved | favorites                                    # own Saved posts / Favorites
aloha statistics [--days 0|30|90|365] [--export csv|json]  # Aloha only
aloha memories                                             # On this day, Aloha only
aloha backup status | run                                  # Aloha only
aloha export following|followers|blocks|mutes|lists|bookmarks|domain_blocks
aloha apps list | revoke ID                                # authorized apps
aloha settings show | set KEY VALUE | break-reminder MINUTES|off
```

### Moderation and admin (needs `login --admin` and a moderator)
```
aloha mod reports [--resolved] | show ID | resolve ID | reopen ID | assign ID | unassign ID
aloha mod account ACCOUNT | action ACCOUNT warn|silence|suspend|disable|sensitive [--text]
                  | enable | unsilence | unsuspend | unsensitive | delete
aloha mod domain-blocks list|add|edit|remove      aloha mod domain-allows …
aloha mod ip-blocks …                             aloha mod email-domain-blocks …
aloha mod trends tags|links|posts [approve|reject ID]
aloha mod held list | approve | reject             # see §11 (server gap)
aloha mod directory status                         # see §11 (server gap)
```

### Tools
```
aloha api METHOD PATH [-f key=value]... [--input FILE] [--paginate]   # raw, like `gh api`
aloha tui
aloha completion bash|zsh|fish|powershell
aloha version [--check]
```

### Global flags
`--account`, `--json`, `--no-color` (also `NO_COLOR`), `--no-images`,
`--plain` (no box drawing, no emoji, no colour; for screen readers),
`--quiet`, `--debug`, `--yes` (skip confirmations; required for destructive
commands when stdin is not a TTY).

## 8. Output and exit codes

- **Text**: one post per block, with author, relative time, content as plain
  text (HTML converted, links shown as their text plus a footnote URL), CW
  folded (`--expand` shows it), media as placeholders or inline images,
  counts. Colour and images only when stdout is a TTY.
- **`--json`**: the API entities exactly as the server returned them, with no
  re-shaping. Lists are a JSON array; `--all` follows `Link` pagination. Streaming
  is NDJSON, one event per line: `{"event": "update", "payload": {…}}`.
  `aloha servers` prints the verified entries under the names the directory gives them, cleaned, with
  `bluesky`, `joinable` and `suggested` as booleans.
- **stderr** gets progress and warnings; stdout only gets results.
- **Exit codes**:

| Code | Meaning |
|---|---|
| 0 | OK |
| 1 | Other error |
| 2 | Usage error (bad flag, missing argument) |
| 3 | Not signed in / token revoked / Nextcloud sign-in missing |
| 4 | Not found (404) |
| 5 | Refused: no permission (403) or the action is invalid (422) |
| 6 | Rate-limited (429). The CLI waits and retries once if `X-RateLimit-Reset` is less than 60 s away, otherwise it exits with this code |
| 7 | Not supported by this server (Aloha-only command on Mastodon) |
| 8 | Network or server error (5xx, timeout) |

## 9. TUI (`aloha tui`)

- **Layout**: a sidebar (My Feed, For you, Local, Global, Photos, Videos, Shorts,
  Activities with an unread count, Direct messages, Discover, lists, followed tags)
  and the timeline. On wide terminals (≥ 140 columns) a third pane shows the
  open thread. Narrow terminals show one pane with a breadcrumb.
- **Keys**, the same as the web app: `j`/`k` next/previous, `l`/`f` Favorite,
  `b` Boost, `r` reply, `o`/Enter open the thread, `n` new post, `g` My Feed,
  `?` help. Additionally `s` save, `q` quote, `e` edit own post, `/` search,
  `1`–`9` sidebar places, `a` account switcher, `Tab` next pane, `Esc`/`h`
  back, `x` expand CW, `v` open media externally, `:` command line (accepts any
  CLI command, e.g. `:follow @anna`), `Q` quit.
- **Composer**: in-TUI editor with a character count against the server's limit,
  audience picker, CW and attachments; `Ctrl-E` switches to `$EDITOR`,
  `Ctrl-D` keeps the text as a draft, which is then synced in the background.
- **Live**: the current timeline and the Activities count are checked once a
  minute (over the streaming connection later). New posts are queued behind a "N new posts" line, so the
  view does not jump.
- **Moderator view**: when the account is a moderator, a "Moderation" place lists
  the open reports, with the actions from §7.
- **Accessibility**: `--plain` / `tui.plain = true` uses no box drawing, keeps
  the cursor on the focused post (so screen readers follow it), and announces
  status changes as text lines.
- Mouse support on (scroll, click), can be switched off.

## 10. Media

- **Detection**: kitty graphics protocol (`TERM=xterm-kitty`, or a query),
  iTerm2 inline images (`TERM_PROGRAM`), Sixel (DA1 query); tmux pass-through
  where possible; otherwise placeholders. `--no-images` / `images = "off"`
  switches it off; `images = "auto"` is the default.
- **Placeholder**: `[photo 1/3: "Sunset over the harbour" · 1.2 MB · https://…]`.
  Posts without alt text say `no description`.
- **Sizes**: thumbnails (`preview_url`) inline, never the original; downloaded once
  into the cache (LRU, 200 MB default).
- **Upload**: `POST /api/v2/media` with alt text; wait for processing (poll
  `GET /api/v1/media/:id` until `url` is set) before posting. Video and audio
  are allowed when the server allows them.

## 11. Moderation and admin

Reachable with an admin-scoped bearer token: Mastodon's `/api/v1/admin/*`
(accounts and account actions, reports with resolve/reopen/assign, domain
blocks and allows, IP blocks, e-mail domain blocks, trends approval, tags,
measures/dimensions). Moderator = Nextcloud admin or a group with the Aloha
Social admin section delegated. Anyone else gets 403 → exit code 5.

**Server gaps (to decide, see §16):**

- **Held posts** (`/moderation/review`, the review queue) and the Aloha-specific
  moderation routes accept only a browser session with a CSRF token, never a
  bearer token.
- **Aloha Directory admin** (`/admin/aloha-directory`) is the same, and is for
  administrators only.

The CLI cannot do these today. The options are in §16. v1 ships
`aloha mod held` and `aloha mod directory` only if one of those options is
chosen; otherwise they are left out of the command tree.

## 12. Aloha vs. other Mastodon-compatible servers

On sign-in and once a day afterwards, the CLI records the server type, version
and features in the account's cached instance info:

- **Aloha Social**: NodeInfo `software.name` is the Aloha app, or the instance
  has Aloha's `configuration` keys.
- **Other**: everything else that answers the Mastodon API.

Commands that are Aloha-only (For you via `/api/v1/timelines/interests`, Photos and
Videos with server-side `only_media`, Collections, Statistics, memories, backup,
break-reminder setting, Bluesky feeds, Nextcloud extras) are hidden from `help`
and the TUI on other servers. Called anyway, they exit with 7 and a one-line
explanation. Photos, Videos and Shorts fall back to client-side filtering, as in the
Qt app. Shorts are asked for with `only_short` (Aloha Social 1.0); the rule is the
server's: a single video of at most three minutes, no wider than it is high. The
24-hour shorts (`/api/v1/stories`) are not in the CLI.
Mastodon-only features that Aloha lacks are detected per route (a 404 or 501 from a stub
becomes exit 7, not a crash).

## 13. Security

- Tokens only in the keyring, or in the 0600 fallback file. Never in config, the
  command line, logs or `ps` output (`ALOHA_TOKEN` is read from the environment,
  never from a flag).
- HTTPS only. `--insecure` exists for test servers, prints a warning on every
  run, and is refused for `--admin`.
- The loopback listener binds 127.0.0.1 only, checks `state`, uses PKCE and serves
  one request.
- Post content is untrusted: HTML is converted to text and terminal control
  sequences (ESC, C1 controls, OSC 8 hyperlinks other than the CLI's own,
  bidi overrides) are stripped from everything the server sends before
  printing. This matters for a terminal client: an escape sequence in a post
  could otherwise rewrite the screen or the clipboard.
- Links are shown with their real host when the text looks like a different
  URL (same rule as the other clients' link safety).
- Destructive commands (`delete`, `mod action`, `logout --all`, `apps revoke`)
  ask first; with no TTY they need `--yes`.

## 14. Quality and testing

- Unit tests with a mock server (`internal/api/mocktest`) answering recorded Aloha
  and Mastodon responses, the same idea as the Apple `MockAPIServer` and the
  Qt `MockServer`.
- Golden-file tests for text output, `--plain`, and NDJSON.
- TUI tests with `charmbracelet/x/exp/teatest`.
- An end-to-end job against a local Aloha test server (Docker Nextcloud plus the
  social app), and a smoke job against a Mastodon container.
- `go vet`, `staticcheck`, `golangci-lint`, `govulncheck`; REUSE lint; licence
  check of all dependencies (MIT-compatible).
- CI on GitHub Actions for Linux, macOS and Windows. Note: AlohaSocial repos
  have had Actions billing limits before; the Linux job is the required one.

## 15. Release and packaging

- **GoReleaser** builds darwin arm64/amd64, linux amd64/arm64, windows
  amd64/arm64; it attaches checksums, an SBOM and cosign signatures (keyless).
- **macOS**: signed with a Developer ID and notarized, so Gatekeeper does not block it.
- **Windows**: Authenticode signing is an open question (§16).
- **Homebrew**: tap `AlohaSocial/homebrew-tap` → `brew install alohasocial/tap/aloha`.
- **Linux**: .deb and .rpm from nfpm in each release; AUR and Nix later, by the community.
- **Windows**: a winget manifest (`AlohaSocial.CLI`) and a Scoop bucket.
- **go install**: `go install github.com/alohasocial/cli/cmd/aloha@latest`.
- **Version**: semver, starting at 0.1.0. `aloha version --check` compares with
  the latest GitHub release; there is no automatic update.
- **Docs**: man pages and Markdown reference generated from cobra; README with
  a terminal recording.

## 16. Open questions

1. **Held posts and Directory admin from the CLI.** Options:
   (a) a small server change: expose them as admin-scoped bearer routes under
   `/api/v1/admin/aloha/…`, the same gate as the Mastodon admin API;
   (b) use the Nextcloud app password with `OCS-APIRequest: true`, which passes
   Nextcloud's CSRF check. It needs testing whether `#[AuthorizedAdminSetting]`
   and admin-only routes accept an app password;
   (c) leave both out of the CLI (use the web admin page).
2. **Who creates the repo** `AlohaSocial/CLI` and the Homebrew tap. Earlier repos
   were created by Frank.
3. **Signing identities**: the Apple Developer ID for notarization (the team
   from the TestFlight work?), and whether Windows binaries get Authenticode
   signing at all.
4. **Command name clash**: other `aloha` tools exist in some package managers.
   If Homebrew core or winget refuse the name, the package becomes
   `aloha-social` and installs the binary as `aloha`.
5. **Website and docs**: whether the CLI gets a page on the Aloha website next to the
   other clients, and in the server's User-Guide.

## 17. Phases

| Phase | Content | Done when |
|---|---|---|
| 0 | Repo, CI, licence, mock server, `api` client core, config/secrets | `aloha api GET /api/v1/instance` works against Aloha and Mastodon |
| 1 | Sign-in (device, browser, admin), accounts, refresh lock | Sign-in, refresh with two processes at once, logout, all tested |
| 2 | Reading: feed, show, thread, search, discover, profile, open; text/JSON/plain output; inline images | Golden tests for all renderers |
| 3 | Writing: post/reply/edit/delete with media, polls, schedule, drafts; favorite/boost/save/pin/vote | Bot use case: post from CI with `ALOHA_TOKEN` |
| 4 | Activities, requests, messages, `watch` (streaming + polling fallback) | NDJSON stream stable for an hour |
| 5 | Relations: follow/block/mute, lists, tags, filters, collections, statistics, memories, backup, export, apps, settings | — |
| 6 | Moderation (`mod …`) over the admin API; §16.1 result | Against a test server with reports |
| 7 | TUI | Daily use for a week |
| 8 | Nextcloud sign-in: Files attach, calendar import, Assistant | — |
| 9 | Packaging and release 0.1.0 | Installs via brew, winget, Scoop, .deb, .rpm |
