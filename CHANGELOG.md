# Changelog

All notable changes to Meguri are documented here, newest version on top.
Releases are made step by step, one version one release/tag, following
semantic versioning.

## [0.3.1] — 2026-12-09 (branch `fix/v0.3.1-spec`, not released yet)

Spec-compliance fix release: the code is brought back in line with
GOAL.md, the mobile mockup, and the pre-coding checklist. No new
features outside the spec were added; MCP was removed entirely
(it was never in the spec, goal, or mockup).

### Fixed (spec deviations, 66 items from `v030-spec-deviation-2026-12-09.md`)

- UI: desktop rail 76px starting collapsed, click-outside closes the
  sidebar, real account in the sidebar footer, folders + search,
  quota warning survives reload, per-chat model picker, topbar
  transparent, glass only on the Settings panel / open drawer,
  theme builder dark variant + background image + export/import.
- Provider/quota/pricing: dashboard reports 65 providers, account
  PATCH (enabled/nickname/default model/thinking/Round Robin order),
  Round Robin saved in DB, Smart Combos runnable, live quota and
  live price from OpenRouter, manual limit/price override, 6-hour
  model sync.
- Memory/keeper: importance 1-5 converts to 0-1 (save-to-memory no
  longer 400s), keeper rules are proposal-only, keeper schedule,
  extractor reads the AI reply too.
- Agent Mode: real git commit/branch, real PRs + issue reading,
  native provider tool calling (OpenAI-compatible, Anthropic,
  Azure; Bedrock and Vertex fall back to structured/fenced with an
  honest label, streaming with tools is not supported), usage
  recorded once.
- Auth/sync: pair token auto-regenerates on expiry, password change
  re-encrypts local backups, attachments travel in snapshots, orphan
  uploads cleaned up after 24h.
- Auth/sync (C27): mDNS discovery is implemented (`_meguri._tcp`,
  via github.com/grandcat/zeroconf): a serve3 started with
  --allow-lan on a LAN address advertises itself, Settings > Account
  & Sync can scan the Wi-Fi for other Meguri devices (GET/POST
  /api/v3/auth/pair/discover), and GET /api/v3/auth/pair/lan reports
  the same snapshot. Scanning is on-demand only and advertising is
  opt-in; the manual LAN address + guide stay as the fallback.
  Two-device discovery could not be verified live on the VM: the
  sandbox blocks multicast sends, so the loopback test skips there
  and a real two-phone check is still open.
- Dead code: pre-revamp leftovers unreachable from prod and tests
  removed (6 files, 17 dead functions); the v0.2.1 CLI/serve/config
  are KEPT because `meguri chat` autostart and serve3 still use them.

### Changed (OAuth audit, 2026-12-10 — 65 providers audited one by one)

- OAuth is now wired for **7** providers (was 5): `claudecode`, `gemini`,
  `githubmodels`, `qwen`, `amazonq`, plus new **Muse AI** (Meta device
  flow RFC 8628 + key mint, `LLM|...` valid ~24h, re-minted while the
  Meta sign-in lasts) and new **OpenRouter** (official PKCE, no client
  registration; stateless `?code=` callback + paste-code fallback).
  Full per-provider table:
  `goals/meguri-ai-router/files/v030-oauth-audit-2026-12-10.md`.
- Gemini OAuth no longer requires editing `meguri.yaml`: the BYO Google
  OAuth client id + secret can be set from Add Account > OAuth
  (new `POST/GET /api/v3/oauth/setup`, secret stored encrypted, never
  returned). A Gemini CLI / Cloud Code Assist lane was deliberately NOT
  built: the Gemini CLI public client token only entitles Cloud Code
  Assist, not the `generativelanguage.googleapis.com` endpoint the
  gemini provider calls.
- Dead OAuth buttons removed: the 12 mockup-OAuth providers with no
  wired flow no longer show an OAuth tab, the provider list badge only
  uses `oauth_wired`, and `POST /api/v3/oauth/start` for them answers
  `api_key_only` / `provider_disabled` with a reason. `oauth_not_configured`
  now carries step-by-step setup instructions; a wrong GitHub App client
  id (HTTP 404) is translated into "check the client id in the setup form".
- Cookie login is NOT wired for any provider in v0.3.1 (9Router's cookie
  lanes exist only for web providers — DeepSeek Web, Gemini Web, Kimi
  Web — each needing a reverse-engineered web backend Meguri does not
  have). The Cookie tab now shows the mockup fields + risk note + an
  honest explanation, with no save button and no fake cookie accounts.
- Fixed: the builtin `gemini` and `muse` providers ignored `cfg.TokenFn`,
  so an OAuth account failed every chat with "no API key configured".
- Known caveat: Amazon Q's OAuth login is real and wired, but chat has
  no backend in v0.3.1 (stub refuses with a reason) — a real Amazon Q
  Developer chat backend is separate future work.

### Fixed (release, re-audit bugs B1-B3, B5)

- B1: `npm test` no longer uses a shell glob. The v0.3.0 workflow
  failed on Windows (CI run 48321385321, job test windows-latest)
  because PowerShell does not expand `npm/test/*.test.js`; the
  script is now the explicit file `node --test
  npm/test/download.test.js` (11/11 pass on Linux; the directory
  form `node --test npm/test/` was tried first and fails on Node 24
  with MODULE_NOT_FOUND, so the explicit file is the fix).
- B3: the release workflow was deleted from master in `fac43c2`
  and is restored here, fixed: the test job builds and runs the
  binary with the correct per-OS executable name (`.exe` on
  Windows), and also runs `go test ./...`.
- B2: there is still no GitHub Release for v0.3.0, so `npm install
  -g meguri` still cannot install a binary. A v0.3.1 release has
  NOT been published yet: this branch is unpushed, untagged, and
  the workflow has not run on CI (it cannot be run from the VM;
  it runs on the v0.3.1 tag push).
- B5: this changelog no longer claims the workflow "has not run
  yet" for v0.3.0. It ran once (run 48321385321) and failed on the
  Windows test; see the correction in the 0.3.0 section below.
- Manual release: `scripts/release.sh <version>` builds the 7
  binaries and SHA256SUMS.txt locally and prints the publish
  command; it never pushes, tags, or publishes by itself.

### Removed

- MCP server (`meguri mcp`, stdio JSON-RPC, tools/list + tools/call):
  not in the spec, goal, or mockup. Agent Mode internal tools
  (read/write/run/fetch) are unchanged.

### Added (continuation session, 2026-12-09 23:11 WIB)

- Format Translator (`internal/translator`): real request/response
  translation between OpenAI, Anthropic, Gemini and Codex formats,
  with format detection, `/api/v3/translator/settings` + `/api/v3/
  translator/translate`, auto-translate hook in `/v1/chat/completions`
  (non-OpenAI bodies translated in, translated back; streaming
  translated formats honestly 400), plus `/v1/messages` (Anthropic)
  and `/v1beta/models/{model}:generateContent` (Gemini) endpoints.
  The Translator Settings page is wired end to end, with a test
  playground.
- RTK Token Saver + Caveman (`internal/tokensaver`): RTK compresses
  old turns (system + last 4 turns kept whole, older turns
  condensed with a `[condensed]` marker, no turn dropped), Caveman
  adds a short-reply system instruction level 1-5. Settings in
  SQLite (`/api/v3/tokensaver`), applied in chat completions,
  responses and translated handlers, stats in the `meguri.tokensaver`
  meta (saved tokens and percent are estimates, chars / 4, labelled
  as such). The Hemat Token page is wired and shows the last
  measured saving.
- Proxy Pools (`internal/proxy`): minimal implementation, OFF by
  default, http/https only (SOCKS5 rejected), sequential/random
  rotation, per-pool test, Risk Notice in the UI. The provider HTTP
  client uses the configured proxy per request.
- MITM Bridge (`internal/mitm`, Arief 2026-12-10: build it, OFF by
  default, with a warning — the user who enables it is
  responsible, not the developer): real implementation, no longer
  "not available". Per-device local CA (ECDSA P-256, 10 years)
  generated once under <data>/mitm/ (key file mode 0600, only the
  public certificate is downloadable from
  GET /api/v3/mitm/ca); loopback-only CONNECT proxy on
  127.0.0.1:18081 that terminates TLS with per-host leaf
  certificates signed by that CA and forwards the decrypted
  request to its original destination (upstream TLS verified
  against system roots). OFF by default; enabling requires
  ticking the Risk Notice acknowledgement in Settings > Proxy &
  Bridge (the toggle stays disabled until then, and the API
  refuses enabled-without-acknowledgement with 400), and the
  warning is returned by GET /api/v3/mitm and logged on every
  start. No traffic is logged or stored: only an intercepted
  request counter and the last destination host are kept, in
  memory. Honest limits: intercepted traffic is forwarded to its
  original destination, not routed through Meguri's router or
  re-authed — to route through Meguri, point the IDE at /v1
  directly; the CA is never installed into the OS trust store by
  Meguri, the user installs it themselves.
- Tunnel / Cloud Sync: labelled honestly — no tunnel is implemented
  and there is no central server (local-first per spec). The API
  returns available:false with the reason, warning and the
  `--allow-lan` / SSH alternative. Pair-code snapshot sync and
  local auto-backup are unchanged.
- Voice: real Web Speech API — dictation from the composer mic
  button (SpeechRecognition, honest "unsupported" toast where the
  browser has no engine), read-aloud button on assistant messages
  and a test-voice button in Conversation settings. All
  device-local; nothing is sent to a server.
- Update check: `/api/v3/updates` reads the latest GitHub release
  (10s timeout, honest error when offline or when no release exists
  yet); Settings > Tentang > Check for updates shows it, with a
  link to GitHub Releases.
- Supabase email sending (C22): the BYO email test now sends through
  Supabase Auth `POST /auth/v1/otp` with the stored project key;
  Supabase sends its own OTP template (not Meguri's custom text).
- `/v1/search` is wired for real: POST /v1/search calls the
  Perplexity Search API (`POST https://api.perplexity.ai/search`,
  the only provider in the registry offering a search backend) and
  returns ranked results (title, URL, snippet, dates), no generated
  answer. With no Perplexity account it answers 400 naming what to
  connect; a connected provider that claims search without a backend
  (Antigravity, disabled) gets its own honest error. The old
  `handleUnsupported` 501 helper is removed with it.
- Incremental sync between devices (C24): after pairing, the old
  device issues a long-lived per-device sync credential (32 random
  bytes, stored encrypted with the device key on both sides,
  revocable from the issuing device) embedded in the pair snapshot;
  the pair code itself stays single-use. The new device then pulls
  the peer's delta and pushes its own every 5 minutes, on demand
  (Settings > Account & Sync > Sync now) and at shutdown, over the
  LAN with `--allow-lan`. Deltas carry only rows changed since the
  last watermark (updated_at / created_at), encrypted under the sync
  secret; conflicts resolve last-write-wins per row with per-chat
  message merge, nothing is ever deleted. New endpoints
  `GET/POST /api/v3/auth/sync/delta` (peer, credential auth),
  `GET /api/v3/auth/sync/peers`, `POST .../peers/{id}/revoke`,
  `POST /api/v3/auth/sync/peer/forget`, `POST /api/v3/auth/sync/now`.
  The pairing import now passes the old device's origin, so the
  credential is stored and sync starts automatically. Honest limits:
  deletions do not propagate, usage_events do not travel (quota
  snapshots do), and both devices must be reachable on the same
  network — there is still no central server or cloud relay.
- Attribution (D3.3): "Adapted from 9Router (MIT)" comments added to
  the router (selector/tiers/combo), provider registry and quota
  tracker, where the ported logic lives.

### Still open in v0.3.1 (honest gaps)

- Windows/macOS/Android binaries have still never actually run;
  LAN sync between two phones, keeper rotation and the memory
  extractor with a real provider account, and compare/attach
  end-to-end in a real browser are still unproven live.
- `/v1/search` has only been tested against a fake upstream, never
  against the live Perplexity Search API with a real key; the
  Perplexity account itself is untested live.
- Native tool calling is not wired for Bedrock (Converse toolConfig)
  or Vertex (function_declarations); both fall back to
  structured/fenced with an honest label. Streaming with tools is
  not supported; Agent Mode uses non-streaming Chat rounds.
- B02: 5 providers have no Simple Icons logo (`blackbox`, `amazonq`,
  `commandr`, `phi`, `octoai`) and use a letter tile, which is the
  correct fallback per spec. B12/B13: no public quota/price endpoint
  for most providers; covered by manual limit + manual price
  override, never invented numbers.

## [0.3.0] — 2026-12-09

Core Go revamp, from v0.2.1, on branch `revamp/v0.3.0-core`.
Tag `v0.3.0` points at the final commit of this release (the
CHANGELOG finalize commit after all gap fixes, Gap 7). Tags for the
earlier versions were created at the same time, ordered by commit
time: v0.1.0, v0.2.0, v0.2.1, v0.3.0. Gap numbering follows the fix
commits: Gap 1 `418ea94`, Gap 2 `cd958e7`, Gap 3 `331288a`,
Gap 4 `2aebef0`, Gap 5 `9e65a09`, Gap 6 `c24bb1a`, Gap 7 (this
CHANGELOG commit).

### Added (npm publish + release workflow prep, Gap 7, v0.3.0)

- `npm publish --dry-run` + `npm pack` re-run on the fixed code:
  `meguri` 0.3.0, 18.1 kB, 8 files, shasum
  `eb1d4b59df450334a6cd00a5b11d6fe70f2f03eb`. Nothing was published
  for real (publishing is Arief's step, after the tag).
- Fresh global install from the packed tarball, both ways: with
  scripts on and with `--ignore-scripts`. Both succeed; with
  scripts on, postinstall warns and continues when the GitHub
  release does not exist yet (no binary installed at install time).
- First-run download re-run against a local fake release server
  serving the real linux/amd64 binary: download, checksum verify
  against `SHA256SUMS.txt`, extract, `meguri 0.3.0`, and cached
  reuse on the second run — from both install prefixes.
- Release workflow (`.github/workflows/release.yml`) validated:
  YAML parses (trigger `push` tags `v*.*.*`; jobs `test`, `build`,
  `release` with `release` needing `build` + `test`), `actionlint`
  clean, and the build matrix dry-run locally: all 7 binaries build
  (`linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`,
  `windows/amd64`, `windows/arm64`, `android/arm64`, all
  `CGO_ENABLED=0`); linux/amd64 executed (`meguri 0.3.0`); the rest
  verified by `file` + `go version -m` (correct OS/arch, go1.25.5);
  archives + `SHA256SUMS.txt` use exactly the workflow's asset
  names; the tag-vs-source version check passes (tag 0.3.0 =
  `cmd/meguri/main.go` `0.3.0` = `internal/app` `v0.3.0`).
- Correction (2026-12-09): the workflow DID run once, on the v0.3.0
  tag push (CI run 48321385321), and FAILED on the Windows test job
  (`npm test` shell glob, bug B1). No GitHub Release v0.3.0 was ever
  published, and the workflow was then deleted from master in
  `fac43c2`. It is restored, fixed, in v0.3.1 (see above). The npm
  package has still not been published.

### Added (keeper, memory auto-write, backup, pairing, git hosts, Gap 6, v0.3.0)

- Keeper rotation (`c24bb1a`, `internal/memory/keeper.go`,
  migration `0009_keeper_attempts.sql`, schema version 9): on a
  quota/auth/rate-limit/unavailable failure the keeper run retries
  with the next model (explicit Candidates list, else the router
  aliases auto/fast/smart), max 3 attempts; `keeper_runs` records
  which model served the run and how many attempts it took.
- Front-AI auto-write of memories from chat (`internal/memory/
  extract.go`): a rules-based extractor runs after a chat response
  (only when memory is enabled) and stores explicit "remember
  this" / preference / name / home / work statements as
  `propose_create` proposals (`reviewed=0`, actor "front"), capped
  3 per message, near-duplicates skipped; nothing is ever applied
  silently — approval happens in Settings > Memori through the
  existing review flow.
- Backup now covers `usage_events` (last 90 days) and chats +
  messages (per-chat 1 MB size guard; an over-guard chat lands in
  `skipped_chats`, never fails the backup). Pair snapshots carry
  chats too, so the old "chats do not move in a pair snapshot, only
  in file backups" gap is closed. Restore dedupes by natural key
  (usage) / `INSERT OR IGNORE` (chats, messages), never overwrites
  local rows. Attachment files still do not travel, only the rows.
- Password change vs old backups: no backup key material is stored
  server-side, so there is nothing to re-encrypt — `ChangePassword`
  and seed recovery now return an explicit warning ("old backups
  still need the old password"), carried in the API response and
  shown in the UI, instead of silently orphaning old backups.
- Pairing token survives a server restart: the active code is stored
  encrypted with the device key in the settings table, so a restart
  inside the 5-minute window keeps the same code + countdown
  (expiry / single-use / wrong-code-burns unchanged).
- Repo creation implemented for Bitbucket (`POST /2.0/repositories/
  {workspace}`) and Gitea/Codeberg (`POST /api/v1/user/repos`),
  alongside GitHub/GitLab — `APICreate: true` for all five hosts.
- Agent Mode browser tool: `fetch_page` (HTTP GET,
  text extraction, 1 MB cap, private IPs blocked) is a plan step
  when a prompt links a web page. The `fetch_page` tool finished
  and tested in this release — no v0.3.1 remainder.
- Plan and step titles go through the i18n dictionary (EN/ID/JA)
  via `title_key`, with the stored Indonesian title as fallback.
- Tests: `go test ./...` all 44 packages ok, `npm test` 11/11.
  Live smoke: pair code survives a restart (same code 234614,
  `regenerated: false`), pair snapshot import carries chats, keeper
  LLM with no accounts fails honestly after exactly 3 attempts.

### Added (chat persistence, model comparison, attachments, Gap 5, v0.3.0)

- Chat persistence (`9e65a09`, migration `0008_chats.sql`, schema
  version 8): `chats` / `messages` / `attachments` tables +
  `GET/POST /api/v3/chats`, `GET/PATCH/DELETE /api/v3/chats/{id}`,
  `GET/POST /api/v3/chats/{id}/messages`. Incognito chats are never
  persisted. The UI chat list + messages load from the API;
  localStorage is only a labelled offline draft cache.
- Model comparison: `POST /api/v3/compare {prompt, models: [2-3]}`
  fans out through the router concurrently (shared 120 s timeout),
  returns one column per model with content, usage, latency or its
  own error — a failing model never fails the whole comparison. The
  UI compare view has "continue with this one" per answer.
- Attachments: `POST /api/v3/chats/{id}/attachments` (multipart,
  10 MB cap, stored under `<data>/attachments/<chat-id>/`). Images
  go to vision-capable models as `image_url` data URIs; text/code
  files are inlined as context (100 KB truncate + marker); PDFs get
  best-effort pure-Go text extraction with an honest "text could not
  be extracted" fallback. Chat send accepts `attachment_ids`.
- Tests + live smoke: API tests for chats CRUD, persistence across
  a server restart, compare fan-out, upload + send-path proof;
  `go test ./...` all 44 packages ok, `npm test` 11/11.

### Added (Windows .zip extract + Windows/macOS CI jobs, Gap 4, v0.3.0)

- Windows `.zip` extract is now tested (`2aebef0`): a test builds a
  real `.zip` asset, serves it from the local fake release server,
  and runs `extractArchive` + `downloadBinary` for a `windows`
  target on Linux (the `tar -xf` path for `.zip`); `meguri.exe`
  lands with matching bytes. The PowerShell `Expand-Archive`
  fallback cannot run on Linux — it is covered by the CI job below,
  said honestly.
- Release workflow gains a `test` job on `windows-latest` and
  `macos-latest`: checkout, `npm test`, build the binary for that
  OS and run `meguri -version`, `npm pack` contains the wrapper.
  It runs on every tag push, before the release job publishes.
- Locally all 7 binaries cross-compile (`CGO_ENABLED=0`); only
  linux/amd64 was executed end to end here, the rest verified by
  `file` + `go version -m`. The definitive Windows/macOS run proof
  comes from the CI jobs after the tag push.

### Added (--allow-lan for two-phone sync, Gap 3, v0.3.0)

- `meguri serve3 --listen 0.0.0.0:PORT --allow-lan` (`331288a`):
  a non-loopback listen address is accepted only with the new
  `--allow-lan` flag; without it the loopback refusal stays. A LAN
  bind logs a clear warning. Pairing over LAN works with the
  existing redeem endpoint (`POST /api/v3/auth/pair/redeem`). The
  SSH-tunnel alternative stays documented as the no-LAN option.
  Localhost remains the default; sync over LAN is opt-in.

### Added (npm wrapper slice, v0.3.0)

- npm wrapper (`npm install -g meguri`, package `meguri` 0.3.0, MIT,
  zero dependencies, Node 18+): `package.json` + `npm/install.js`
  (postinstall) + `npm/run.js` (the `meguri` bin) + `npm/lib/download.js`
  download the prebuilt Go binary for the user's platform from GitHub
  Releases and verify it against `SHA256SUMS.txt` before installing it
  (fail closed: no checksum file, or a checksum mismatch, means no
  install). No Go install, no compile on the user device, and no Node
  runtime runs while Meguri itself runs. Platforms: Linux amd64/arm64,
  macOS amd64/arm64, Windows amd64/arm64 (`.zip`), Android arm64
  (Termux is auto-detected; `MEGURI_PLATFORM=linux` forces the Linux
  arm64 binary instead). The wrapper survives npm setups that block
  postinstall scripts: postinstall is best-effort (a failed download
  warns and the install still succeeds) and `npm/run.js` downloads the
  binary on first run as a fallback.
- GitHub Release workflow (`.github/workflows/release.yml`, runs on a
  `v*.*.*` tag push): builds all 7 platform binaries with
  `CGO_ENABLED=0`, packs them as
  `meguri_<version>_<os>_<arch>.tar.gz` / `.zip`, writes
  `SHA256SUMS.txt`, and publishes the release. It fails fast if the tag
  does not match the version in the Go source (`cmd/meguri/main.go`,
  `internal/app/version.go`).
- Alternatives to npm, documented in the README Install section:
  `go install github.com/21xthSerenade/meguri/cmd/meguri@v0.3.0` and a
  direct GitHub Releases binary download (with checksum verification).
- Version strings bumped to 0.3.0 for the release (`cmd/meguri/main.go`,
  `internal/app.Version`; the two hardcoded `(v0.3.0-dev)` prints in
  `serve3 -version` / startup log now print `app.Version` only).
- Tests: `npm test` (9 tests, `node --test`, no dependencies) covers
  platform detection incl. Termux/Android, asset names, download +
  checksum verify + extract against a local fake release server,
  checksum-mismatch / missing-checksum refusal, first-run download via
  `run.js`, and postinstall warn-and-continue vs strict mode.
- Honest gaps in this slice, updated by Gap 4 and Gap 7: the package
  has NOT been published to npm yet (publishing is Arief's step, after
  the tag). Checked 2026-12-09: the name `meguri` is free on the npm
  registry (`npm view meguri` returns 404), so no rename is needed. No
  real `npm install -g meguri` from the public registry has been run.
  The local simulation was re-run on the fixed code (Gap 7): `npm
  publish --dry-run`, `npm pack`, fresh global install from the
  tarball with scripts on and with `--ignore-scripts`, plus a local
  release server serving the real linux/amd64 binary — both install
  paths work end to end (first-run download, checksum verify,
  extract, `meguri 0.3.0`, cached reuse). All 7 platform binaries
  build (`linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`,
  `windows/amd64`, `windows/arm64`, `android/arm64`, all
  `CGO_ENABLED=0`); only linux/amd64 was executed locally, the rest
  verified by `file` + `go version -m`. The Windows `.zip` extract
  path is now tested (Gap 4, via the local fake release server; the
  PowerShell Expand-Archive fallback itself runs only on Windows,
  covered by the new CI test job). Extraction needs a system `tar`
  on Unix (preinstalled on macOS / most Linux distros, `pkg install
  tar` on Termux). The GitHub Release workflow itself has not run
  yet — it runs on the `v0.3.0` tag push, and its Windows/macOS test
  job is the remaining proof that the macOS and Windows binaries run.

### Added (OAuth login flows, Gap 2, v0.3.0-dev)

- OAuth login is now wired in the dashboard (`internal/api/oauth.go`,
  `internal/oauth/device.go`): Add Account > OAuth tab starts a real
  login instead of showing "not available yet". Browser PKCE flow
  for `claudecode` (Anthropic's public Claude Code client) and
  `gemini` (BYO Google client id, `gemini.oauth_client_id`):
  `POST /api/v3/oauth/start` returns the authorize URL,
  `GET /oauth/callback` completes it, and a paste-callback box
  (`POST /api/v3/oauth/callback`) covers browsers that do not return
  to localhost. Device flow (RFC 8628) for `githubmodels` (BYO
  GitHub OAuth App id, `github-models.oauth_client_id`), `qwen`
  (the qwen-code CLI's public client, PKCE) and `amazonq` (AWS
  Builder ID SSO OIDC, client registered on the fly):
  `POST /api/v3/oauth/start` returns the user code + verification
  URL, `GET /api/v3/oauth/device/qr` renders it as a QR code, and
  `POST /api/v3/oauth/device/poll` completes the login. A completed
  login becomes a real account via `accounts.AddOAuth` (tokens
  encrypted at rest). The PKCE verifier and device code never leave
  the server; states are single-use, 10-minute expiry.
- Honest errors instead of fake logins: API-key-only providers
  answer `api_key_only`; providers with a login URL but no wired
  flow (e.g. `azure`, `openai`'s ChatGPT lane) answer
  `oauth_not_configured` with setup help; a missing BYO client id
  names the exact `oauth_client_id` to add in meguri.yaml. Risk
  notices show before start: the provider's own Risk Warning plus
  flow notes (Qwen's free OAuth tier ended 2026-04-15; GitHub and
  Amazon Q logins have no refresh token, so Meguri asks for a fresh
  sign-in instead of failing silently). Qwen refresh is now wired
  in the auto-refresher (same token endpoint + public client).
- Verified live 2026-12-09 (not just against the fake server):
  `claudecode` start returns a real claude.ai authorize URL with
  PKCE challenge + `redirect_uri=http://localhost:18099/oauth/callback`;
  `qwen` start returns a real user code from chat.qwen.ai;
  `amazonq` start returns a real user code from the SSO OIDC API;
  device poll returns `pending` before authorization. Two
  live-probe corrections are in the code: the SSO OIDC API host is
  `https://oidc.{region}.amazonaws.com`, not
  `portal.sso.{region}.amazonaws.com` (the portal 404s
  `/client/register`), and the SSO OIDC API is rest-json (JSON
  bodies, camelCase keys), not form-encoded OAuth; Qwen's WAF
  blocks Go's default User-Agent with a 405 block page, so Qwen
  OAuth requests send the CLI's `node` UA.
- Fixed alongside: the auto-refresher matched the config name
  `"claude-code"`, which never matches a registry account id
  (`"claudecode"`), so Claude Code token refresh could never fire —
  it now matches the registry id. Flow ids are registry ids
  (`claudecode`, `githubmodels`, `amazonq`); a regression test pins
  that, because the hyphenated config names look right but do not
  exist in the registry.
- Tests: 8 new tests in `internal/api/oauth_test.go` against a fake
  OAuth server (browser start/callback/paste, device flows incl.
  QR + pending/complete, honest errors, registry-id pinning) —
  `go test ./...` all 43 packages ok, `npm test` 9/9.

### Added (Provider expansion slice, v0.3.0)

- All 65 providers from the Meguri Mobile Mockup are now registered
  (`internal/providers/catalog/`). Gap 1 (2026-12-09) made them all
  LIVE or honestly reclassified: the former 26 STUB are now live
  clients (Azure deployment-scoped, Bedrock SigV4, Vertex
  generateContent, Replicate predictions, Stability image,
  ElevenLabs speech, Runway video, 7 Hugging Face model families
  served by the HF router) or KindNoAPI (10 providers with no public
  API), plus 2 DISABLED (OctoAI, Anyscale — services closed; yi
  joined them, `/v1/models` returns 410). OAuth 19 / API-key-only
  46, verified live from `/api/v3/providers`. Antigravity stays
  disabled with its warning, OFF by default.
- 51 real provider icons vendored to `internal/ui/icons/` (Simple
  Icons CC0, LobeHub MIT, gilbarbara CC0, Tabler MIT); 6 providers
  keep the neutral initial tile because no verified icon exists
  (no invented logos). The dashboard icon list is no longer
  hardcoded to the 10 Core providers.
- OAuth login URL + Risk Warning added to gemini/openai/muse
  metadata; the token flow itself is the Auth slice. Prices stay
  UNKNOWN, never invented.
- Honest note, fixed by Gap 1 (`418ea94`): the registry counts 67,
  not 65 — the mockup's 65 plus the pre-existing `anthropic` (API-key
  Claude, a second auth path the mockup folds into one "Claude" tile)
  and `custom` (user-defined provider). Neither was removed; the
  dashboard now shows 65 with `registry_total: 67` and a note naming
  the two extra entries, instead of counting registry IDs.

### Added (Auth/Sync slice, v0.3.0-dev)

- Local account, no central server (`internal/auth/`, migration
  `0007_auth.sql`, schema version 7): register signs in immediately,
  no email verification; passwords are PBKDF2-HMAC-SHA256
  (600,000 iterations, constant-time verify); 12-word BIP39 seed
  phrase recovery (seed stored encrypted with the device key, so
  recovery works after a forgotten password; showing or
  regenerating the seed needs the password again; recovery deletes
  all sessions). One account per device. Login is optional: with no
  account the app works fully offline and the dashboard API stays
  open; once an account exists, `/api/v3/*` requires a session
  (except `/api/v3/auth/*` and `/api/v3/health`) while `/v1/*`
  stays localhost-only. Sessions last 30 days (random 32-byte
  token, only the SHA-256 hash stored; HttpOnly cookie or Bearer),
  login is rate-limited (5 failed attempts per email per 15 min),
  password change deletes other sessions.
- Pairing (`internal/auth/pair.go`): QR and 6-digit code are one
  token, created only in Settings > Akun & Sync on a signed-in
  device, manual Generate only, never automatic, 5-minute
  countdown, single use, wrong code burns the token and a fresh one
  is generated; the code and the QR payload (`meguri://pair?code=`)
  are the same token. The login/sync gate on a new device has only
  code input + QR scan, no Generate and no token display. Email in
  the code login is only an account check: empty works, matching
  confirms, different rejects. Redeeming returns an encrypted
  snapshot; the endpoint answers CORS preflights because the new
  device calls the old device's server from another origin (the
  6-digit code is the credential and the snapshot is encrypted
  with a key derived from it).
- Sync backup/restore (`internal/auth/backup.go`, `Snapshot`
  format `meguri-backup-v1`): encrypted backup file (password
  derived key, `meguri-backup-file-v1`) and pair snapshot (key
  `SHA256("meguri-pair-v1:"+code)`) cover providers, provider
  accounts, OAuth tokens, settings, budgets, memories, quota
  snapshots, `usage_events` (last 90 days) and chats + messages
  (per-chat 1 MB size guard: an over-guard chat is skipped and
  listed in `skipped_chats`, never fails the backup). Pair
  snapshots carry chats too, so chats move between devices with
  pairing, not only with file backups. Attachment files themselves
  never travel in a snapshot, only the rows. Import on a fresh
  device creates the account and a session; on an existing device
  it needs a session and the same account id. Last backup/restore
  times are stored in settings.
- OAuth auto-refresh (`internal/accounts/`, `internal/oauth/`):
  expired tokens refresh automatically where the provider supports
  it (claude-code and gemini wired in `serve3`; rotated refresh
  tokens are stored; `invalid_grant` gives an honest
  `ErrReauthRequired`, "log in again"); every other provider
  answers with the same honest error. Refresh is serialized per
  account so concurrent calls refresh once. This closes the
  Core/UI/Providers refresh gap.
- Dashboard UI: login gate (login / register / one-time seed view /
  seed recovery / sync with QR scan via BarcodeDetector or code
  input) with quick language + theme buttons, and a full
  Settings > Akun & Sync page (account card, seed show/regenerate,
  pairing Generate with live countdown + QR, encrypted backup
  export/import, change password, sign out). All new strings in
  EN/ID/JA (formal Indonesian in the UI).
- Honest gaps in this slice, updated by Gap 3 (`331288a`): the
  server binds loopback by default, and a second physical device can
  now reach it with the opt-in `--allow-lan` flag (`--listen
  0.0.0.0:PORT --allow-lan`; without the flag a non-loopback listen
  is still refused at startup, and a LAN bind logs a warning). The
  pair redeem flow is fully implemented and testable on one device
  (two browsers), via curl, and over LAN. The OAuth login flow (start/callback/device) is wired since
  Gap 2 (see the OAuth login flows slice above); only auto-refresh
  of already-connected accounts was in before that. Changing the
  login password cannot re-encrypt old backups (no backup key
  material is stored server-side — the password is the only thing
  that opens a backup file), so the password-change and
  seed-recovery responses carry an explicit warning that old
  backups still need the old password, shown in the UI too. The
  pairing code survives a server restart inside its 5-minute
  window now: an encrypted copy lives in the settings table and
  PairStatus reloads it, keeping the same code + countdown
  (expiry/single-use/wrong-code-burns unchanged).

### Added (Agent Mode slice, v0.3.0-dev)

- Agent Mode (`internal/agent/`, migration `0006_agent.sql`, schema
  version 6): Plan-and-Execute — intent detection from the prompt
  (ID/EN/JA keywords, mirroring the Meguri Mobile Mockup), a
  deterministic plan per intent kind, a permission gate before any
  write/command, and a second push gate before push/merge/publish.
  Manual per-chat toggle (auto/on/off) overrides detection.
  Suspicious prompts (direct-injection phrasing) never
  auto-activate. Plans are templates, never model text; filenames
  and commands pass allowlists; the workspace is local
  (`<data>/agent-workspace/<run-id>/`); file contents come only
  from fenced code blocks in the model draft.
- Dashboard API (`/api/v3/agent/*`): detect, create/list/get runs,
  permission (execute/push), SSE execute (model draft streams
  through the normal router with shared-memory context injected),
  preview of written files (traversal-blocked), and Git
  integrations for GitHub/GitLab/Bitbucket/Gitea/Codeberg (token
  encrypted with the device key, never returned; repo creation via
  API for all five hosts: Bitbucket `POST /2.0/repositories/
  {workspace}`, Gitea/Codeberg `POST /api/v1/user/repos`),
  clone/commit/push via git CLI with a temporary 0600 credential
  file for push. A prompt that links a web page gets a `fetch_page`
  step first (HTTP GET, text extraction, 1 MB cap, private IPs
  blocked); the fetched text feeds the write step as model context.
- Dashboard UI: Agent toggle in the composer + banner when Agent
  Mode is active in the chat, plan card with step states,
  permission boxes, result + preview link, and a real Settings >
  Integrasi page (connect/test/disconnect per host). Plan and step
  titles go through the i18n dictionary (EN/ID/JA) via `title_key`,
  with the stored Indonesian title as fallback. All new strings in
  EN/ID/JA.
- Honest gaps in this slice: Agent Mode has no real browser (it
  cannot open a browser window); fetch_page only GETs public pages.
  Since Gap 6 (`c24bb1a`) the fetch_page tool is in; see the Gap 6
  section above.

### Added (Memory slice, v0.3.0-dev)

- Shared memory owned by the app (`internal/memory/`, migration
  `0005_memory.sql`, schema version 5): `memories` (kind
  fact/preference/project/person/decision, importance 0-1, pinned,
  status active/superseded/archived), `memory_events` (the edit log:
  create/update/supersede/archive/merge/proposals/approve/reject),
  `keeper_runs`. The app starts empty, no sample memories, and
  nothing is ever hard-deleted: DELETE only archives.
- Retrieval is hybrid keyword + recency + importance (pinned first)
  under a hard token budget (default 800 tokens, ~chars/4), injected
  into `/v1/chat/completions` (streaming and not) and `/v1/responses`
  as one prepended system block, from the last user message, without
  mutating stored messages. With no memory service wired, chat works
  exactly as before.
- Keeper (`internal/memory`): rules mode deterministically dedupes
  near-duplicates (token Jaccard >= 0.85, survivor is higher
  importance/newer, loser superseded, every action logged with
  reviewed=1) and archives stale low-importance memories (older than
  90 days, importance < 0.3, not accessed recently). LLM mode makes
  one call per run over at most 20 active memories and stores
  JSON proposals only (`propose_merge`/`propose_correct`,
  reviewed=0, never applied); without a connected account/model it
  fails honestly with "llm keeper needs a connected account/model".
  Keeper LLM is wired in `serve3` only when `memory.keeper_llm_enabled`
  is set, and it runs async/periodic, never per message. On a
  quota/auth/rate-limit failure the run rotates to the next model
  (explicit Candidates list, else the router aliases auto/fast/
  smart), max 3 attempts; `keeper_runs` records which model served
  the run and how many attempts it took (migration `0009`, schema
  version 9). The front AI also auto-writes memories from chat:
  a rules-based extractor runs after a chat response (only when
  memory is enabled) and stores explicit "remember this" /
  preference / name / home / work statements as `propose_create`
  proposals (reviewed=0, approved in Settings > Memori through the
  same review flow); nothing is ever applied silently.
- Dashboard API (`/api/v3/memory/*`): list/search, create (201),
  patch (logs before/after), soft-delete, export JSON/Markdown,
  events list, event review (approve applies a pending LLM proposal,
  reject only marks reviewed), keeper run/runs, and settings
  (persisted as `memory.*` keys: enabled=true, budget 800,
  keeper LLM off, model "auto").

### Added (UI slice, v0.3.0-dev dashboard)

- Chat-first web UI (`internal/ui/`, embedded in the binary, served by
  `meguri serve3` at `/`): empty-start chat, collapsible desktop
  sidebar + mobile drawer, medium greeting with "Start with" chips
  only while the chat is empty, no Chat/Task tabs, no mockup data.
- Model dropdown with a live quota indicator, per-reply label showing
  which account/model answered, and an 80–90% quota warning above the
  reply. Chat sends to `/v1/chat/completions` (SSE streaming) or
  `/v1/responses`, shows real token usage, and answers honestly when
  no account is connected instead of faking success.
- Settings as full pages with a back button: Providers (detail per
  provider, accounts, model grid, Round Robin, live prices),
  Remaining Quota, Cost & Budget (live FX, unknown-priced request
  count), Rotation & Fallback, Memory (honest placeholder), Appearance
  & Language, Data, About (version, changelog, 8 social pills),
  Token Saver, Integrations, Account & Sync, Format Translator,
  Proxy & Bridge (both OFF by default with Risk Notices).
- i18n: English (default), Bahasa Indonesia, Japanese — every UI
  string through one dictionary; one money nominal converted to the
  active language's currency (USD / IDR / JPY) with live FX.
- Themes: Sakura (light), Yozakura (dark), System, preset palettes,
  custom theme builder (paired light/dark, preview, save/apply/edit/
  delete, built-ins never overwritten), Glassmorphism OFF by default,
  preferences stored per device. Provider logos vendored (10 Core
  providers, real marks; `custom` gets a neutral initial tile).
- API additions for the UI (no Core logic changed): budget responses
  now carry `unknown_requests` (new `Ledger.TotalUnknown`), and chat
  streams end with a `meguri` event carrying account id, model and
  quota percent, matching the non-streaming response.

### Added (Core Go slice)

- SQLite as the core database (single file, embedded in the binary),
  with ordered migrations and repositories for providers, accounts,
  models, pricing, quota, budgets, chats, memory, themes, settings,
  local users, sync state, integrations, and backups.
- New provider registry (`internal/providers/`): one contract for all
  providers (Chat, Models, Test, Quota, Health), shared OpenAI-compatible
  client, per-provider folders following the same file pattern.
- Providers in the Core slice: OpenAI, Anthropic, Gemini, Groq,
  Claude Code (OAuth), Muse AI (Meta Model API, `muse-spark-1.3`
  default), DeepSeek, Mistral, and custom OpenAI-compatible providers.
- Automatic model sync: model lists are fetched from each provider's
  own API on connect, on start, and periodically, cached in SQLite
  for offline use, with the static list only as a fallback.
- Live pricing: prices are fetched live from each provider's official
  pricing API or official pricing page, stored in SQLite, refreshed
  periodically, and shown with a "last updated" time. A price that
  cannot be fetched is shown as unknown, never invented.
- Real quota tracking per account and per model, with warnings at
  80% and 90%, and rolling to the next account before 100%.
- Budget and cost: cost is always real tokens × live model price,
  monthly budget with 80% warning and automatic switch to free
  models at 100%, per-provider breakdown, end-of-month projection.
- Live FX rates (USD → IDR, USD → JPY) for the single-nominal
  currency display, cached with a stale marker when offline.
- Smart 3-tier fallback (Subscription → Cheap → Free), per-provider
  Round Robin (sequential / random / most-quota-first), same-provider
  rolling first so the model stays the same, and the `auto` / `fast` /
  `smart` aliases from v0.2.1 kept working.
- OpenAI-compatible `/v1` API: chat completions (streaming and
  non-streaming), responses, and `GET /v1/models` from the synced
  model list. Images, audio, and video are capability-gated
  endpoints: they answer 400 when no connected provider offers the
  capability; since Gap 1 (`418ea94`) the image/audio/video backends
  are wired (Stability image, ElevenLabs speech, Runway video), so
  they no longer answer 501 when a capable account is connected.
  Embeddings, search, and web fetch still answer 501 (no fake
  success).
- New `meguri serve3` subcommand: the v0.3.0 server (SQLite accounts,
  account-aware router, `/v1` + dashboard API), localhost-only by
  default, with opt-in `--allow-lan` since Gap 3 (`331288a`).
  The v0.2.1 `serve` / `chat` paths are unchanged.
- API keys, OAuth tokens, and Git tokens encrypted at rest in SQLite.
- Structured logging and per-provider metrics (requests, errors,
  latency) without logging keys or chat content.
- `THIRD_PARTY_NOTICES.md` with the 9Router MIT licence text and
  a Credits section in the README.

### Changed

- Config format stays YAML v1; the dashboard no longer needs
  hand-written prices — prices come from the live pricing sync.
- The old file-based store (`internal/store/`) is superseded by
  SQLite; the Terminal Chat CLI keeps working as a thin client
  over the same local server.

### Release status — corrected 2026-12-09 (v0.3.1)

- Correction: the "all honest gaps closed" claim above was wrong.
  The v0.3.0 release workflow ran once (run 48321385321) and FAILED
  on the Windows test job (npm test shell glob); no GitHub Release
  v0.3.0 was published, so the 7 release binaries never existed.
  The workflow was then deleted from master (`fac43c2`) and is
  restored, fixed, in v0.3.1. The npm package has still NOT been
  published. The spec-deviation audit (`v030-spec-deviation`) found
  66 deviations after v0.3.0; most are fixed in v0.3.1, with the
  remaining honest gaps listed in the [0.3.1] section at the top.

## [0.2.1] — 2026-12-01

- Terminal Chat CLI: pinned status bar, splash, hanging-indent wrap,
  popup fix (popup makes a room instead of overwriting chat history).
- Dashboard: provider status lines, empty states, Connections +
  Risk Notice.
- Provider: disabled models for OpenAI-compatible providers.
- Server: OAuth endpoints + provider status (ready / no-key /
  key-rejected).
- README v0.2.1 (OAuth Connections, clean keys, status bar).

## [0.2.0] — 2026-11-30

- OpenAI-compatible `/v1` proxy with failover and key round-robin.
- Providers: OpenAI, Gemini, Groq, Anthropic, Claude Code.
- YAML config, keys local only, localhost dashboard.

## [0.1.0] — 2026-11-30

- First working Meguri: Go single binary + vanilla-JS dashboard,
  `/v1` proxy, aliases auto / fast / smart.
