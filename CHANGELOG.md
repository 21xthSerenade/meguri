# Changelog

All notable changes to Meguri are documented here, newest version on top.
Releases are made step by step, one version one release/tag, following
semantic versioning.

## [0.3.0] — 2026-12-09

Core Go revamp, from v0.2.1, on branch `revamp/v0.3.0-core`.
Tag `v0.3.0` points at the final commit of this release (npm wrapper
slice). Tags for the earlier versions were created at the same time,
ordered by commit time: v0.1.0, v0.2.0, v0.2.1, v0.3.0.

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
- Honest gaps in this slice: the package has NOT been published to npm
  yet (publishing is the coordinator's / Arief's step, after the tag).
  Checked 2026-12-09: the name `meguri` is free on the npm registry
  (`npm view meguri` returns 404), so no rename is needed. No real
  `npm install -g meguri` from the public registry has been run; the
  simulation used a local tarball (`npm pack` + global install from the
  file, both with `--ignore-scripts` and with scripts on) plus a local
  release server serving the real linux/amd64 binary — both paths work
  end to end (first-run download, checksum verify, extract, `meguri
  0.3.0`, cached reuse). All 7 platform binaries build (`linux/amd64`,
  `linux/arm64`, `darwin/amd64`, `darwin/arm64`, `windows/amd64`,
  `windows/arm64`, `android/arm64`, all `CGO_ENABLED=0`). Still
  untested here: the Windows `.zip` extract path (PowerShell
  Expand-Archive fallback) and actually running the macOS / Windows /
  Android binaries — only the linux/amd64 binary was executed.
  Extraction needs a system `tar` on Unix (preinstalled on macOS /
  most Linux distros, `pkg install tar` on Termux). The GitHub Release
  workflow itself has not run yet (it only runs on a `v*.*.*` tag push,
  which the coordinator does after this slice).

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
- Honest note: the registry counts 67, not 65 — the mockup's 65
  plus the pre-existing `anthropic` (API-key Claude, a second auth
  path the mockup folds into one "Claude" tile) and `custom`
  (user-defined provider). Neither was removed; the dashboard
  counts registry IDs.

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
- Honest gaps in this slice: the server still binds loopback only,
  so a real second physical device cannot reach it yet (a LAN
  pairing listener is still missing); the pair redeem flow is fully
  implemented and testable on one device (two browsers) and via
  curl. The OAuth login flow (start/callback/device) is wired since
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
  `meguri mcp` serves a minimal stdio JSON-RPC MCP server exposing
  `tools/list` + `tools/call` for read_file, write_file,
  run_command and fetch_page behind the same permission gate
  (writes/commands need `--allow-write`).
- Dashboard UI: Agent toggle in the composer + banner when Agent
  Mode is active in the chat, plan card with step states,
  permission boxes, result + preview link, and a real Settings >
  Integrasi page (connect/test/disconnect per host). Plan and step
  titles go through the i18n dictionary (EN/ID/JA) via `title_key`,
  with the stored Indonesian title as fallback. All new strings in
  EN/ID/JA.
- Honest gaps in this slice: Agent Mode has no real browser (it
  cannot open a browser window); fetch_page only GETs public pages.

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
  model list. Embeddings, images, audio, video, search, and web
  fetch exist as capability-gated endpoints: they answer 400 when
  no connected provider offers the capability, and 501 until their
  backend is wired in a later slice (no fake success).
- New `meguri serve3` subcommand: the v0.3.0 server (SQLite accounts,
  account-aware router, `/v1` + dashboard API), localhost-only.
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

### Honest gaps remaining in v0.3.0

- The server still binds loopback only, so sync between two
  physical devices cannot reach it yet (no LAN pairing listener).
- The Windows `.zip` extract path is untested and the macOS /
  Windows / Android binaries were built but never run; only
  linux/amd64 was executed end to end.
- Not built in this release: model comparison, file attachments,
  chat persistence in `/api/v3/chats` (chat still lives in browser
  localStorage), Keeper rotation on token exhaustion, front-AI
  auto-write of memories from chat.
- The npm package has NOT been published yet; the GitHub Release
  workflow has not run yet (it runs on a `v*.*.*` tag push).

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
