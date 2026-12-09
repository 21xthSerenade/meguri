# Changelog

All notable changes to Meguri are documented here, newest version on top.
Releases are made step by step, one version one release/tag, following
semantic versioning.

## [Unreleased] — v0.3.0 (revamp, in progress)

Core Go revamp, from v0.2.1. Work in progress on branch
`revamp/v0.3.0-core`. Nothing in this section is released yet, and no
tag has been created for it.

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
  API for GitHub/GitLab only, clone/commit/push via git CLI with a
  temporary 0600 credential file for push).
- Dashboard UI: Agent toggle in the composer + banner when Agent
  Mode is active in the chat, plan card with step states,
  permission boxes, result + preview link, and a real Settings >
  Integrasi page (connect/test/disconnect per host). All new
  strings in EN/ID/JA.
- Honest gaps in this slice: repo creation via API is not
  implemented for Bitbucket/Gitea/Codeberg (create the repo in the
  browser, then ask Agent Mode to clone it); Agent Mode has no
  browser tool (it cannot open a browser) and no MCP server; the
  plan titles are stored in Indonesian like the mockup.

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
  exactly one call per run over at most 20 active memories and stores
  JSON proposals only (`propose_merge`/`propose_correct`,
  reviewed=0, never applied); without a connected account/model it
  fails honestly with "llm keeper needs a connected account/model".
  Keeper LLM is wired in `serve3` only when `memory.keeper_llm_enabled`
  is set, and it runs async/periodic, never per message.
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

### Not yet in this slice (later slices)

- Shared MEMORY + Keeper AI — Memory slice, after UI.
- Agent Mode + Git integrations — Agent slice.
- Local auth (register / login / seed phrase / QR + 6-digit code),
  encrypted backup + sync — Auth/Sync slice.
- npm wrapper (`npm install -g meguri`) and multi-platform
  releases — distribution, after everything is done.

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
