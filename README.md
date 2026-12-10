# Meguri AI Router

**Meguri** (巡り — "going around") is a lightweight, self-hosted AI router.
One small binary speaks the OpenAI chat-completions API and routes each
request to the upstream provider you choose — OpenAI, Gemini, Groq,
Anthropic, or Claude Code (via your claude.ai login) — with automatic
failover and API-key rotation. Your keys never leave your machine.

```
you ──► Meguri (localhost:8080) ──► Groq / Gemini / OpenAI / Anthropic / Claude Code
              ▲ dashboard at http://localhost:8080/
```

## Why Meguri

- **Lightweight** — a single static binary, no Docker, no database, no
  setup beyond one YAML file.
- **OpenAI-compatible** — point any OpenAI client at it (curl, Python,
  Claude Code, OpenCode, …) and it just works.
- **Failover** — on a 401, 403, 429 or 5xx the request automatically retries
  on the next provider (a bad key on one provider no longer blocks the
  others). On a bad request it fails fast instead of burning calls.
- **Key rotation** — several keys per provider are used round-robin, so
  free tiers last longer.
- **Auto-discovered models** — Meguri asks each provider for its current
  model list at startup and refreshes it every 6 hours, so new models
  show up and retired ones disappear with no config edits. A static
  list still works if you prefer it.
- **Local dashboard** — sidebar pages for overview, requests, providers,
  models, API keys, combos, quota and connect, plus a playground to try
  a prompt without code. Providers show their official brand icon, a
  click opens a detail page with keys, models and usage; the overview
  shows the endpoint, a Today / 7D / 30D filter and an estimated cost
  per request; the quota page shows your daily token pools with a reset
  countdown; the connect page has copy-paste guides for Claude Code,
  OpenCode and curl. Keys are added and removed without editing files.
  Every provider shows an honest status — Ready, No key yet, Key
  rejected, Not connected — instead of a silently empty model list, and
  a brand-new install starts with no keys at all: add your first key
  from the dashboard and the provider wakes up.
- **OAuth Connections** — log in with an account instead of pasting a
  key: Claude Code (your claude.ai subscription, `cc/…` models) and
  Gemini (your Google account, Developer API). Tokens live only on your
  own machine (`data/meguri-oauth.json`, mode 0600), refresh
  automatically, and are deleted on disconnect. See
  [OAuth Connections](#oauth-connections) — including the Risk Notice
  for Claude Code, which you must read before connecting.
- **Per-model token usage** — every request is counted per concrete model,
  split into input and output tokens, and the dashboard shows tokens
  used and remaining per model and per provider, with an estimated cost
  from the optional `prices` table in your config (labelled "estimated,
  not a bill"; a model without a price shows "—"). Limits come from
  `token_pools` in your config (providers do not report remaining quota
  through their APIs), reset daily, and models that share one quota
  share one bar.
- **Boring on purpose** — small packages, one job each, no framework
  magic. See [Architecture](#architecture).

## Install

Pick one — all three install the same Go binary, no Go toolchain and no
compile step on your machine, and no Node runtime runs while Meguri runs.

**npm** (easiest if you already have Node 18+):

```sh
npm install -g meguri
meguri -version   # prints: meguri 0.3.1
```

The npm package is a thin wrapper: it downloads the prebuilt binary for
your platform (Linux, macOS, Windows, Android arm64) from
[GitHub Releases](https://github.com/21xthSerenade/meguri/releases) and
verifies its SHA-256 checksum first. If your npm setup blocks postinstall
scripts, the download simply happens on the first `meguri` run instead.
On Termux the wrapper picks the Android arm64 binary automatically; set
`MEGURI_PLATFORM=linux` to use the Linux arm64 binary instead.

**Go** (if you have a Go toolchain):

```sh
go install github.com/21xthSerenade/meguri/cmd/meguri@v0.3.1
```

**Direct download:** grab the `meguri_0.3.1_<os>_<arch>.tar.gz`
(`.zip` on Windows) and `SHA256SUMS.txt` from
[GitHub Releases](https://github.com/21xthSerenade/meguri/releases),
verify the checksum (`sha256sum -c SHA256SUMS.txt`), unpack it, and put
the `meguri` binary on your `PATH`.

Then start it — v0.3.1 runs with `serve3`:

```sh
meguri serve3
```

Two phones, one account (pairing/sync): by default the server is
localhost-only, so a second physical phone cannot reach it. On the
first phone, start it on the LAN only for the pairing step, then turn
LAN off again:

```sh
meguri serve3 --listen 0.0.0.0:8080 --allow-lan
# second phone: open http://<first-phone-LAN-IP>:8080/ and redeem the
# 6-digit code from Settings > Account & Sync (the dashboard API still
# needs a session once a local account exists). Without --allow-lan
# the same --listen address refuses to start, and public IPs are
# never accepted even with the flag. No SSH tunnel is needed; if you
# prefer no LAN at all, use ssh -L 8080:127.0.0.1:8080 <host> instead.
```

## Quickstart

Build from source instead:

```sh
git clone https://github.com/21xthSerenade/meguri
cd meguri
cp configs/meguri.example.yaml meguri.yaml
# edit meguri.yaml and paste your API keys
go run ./cmd/meguri serve
```

Or build a binary:

```sh
go build -o meguri ./cmd/meguri
./meguri serve -config meguri.yaml
```

Run `./meguri` with no arguments for the chooser menu instead: Web UI,
Terminal Chat, Run in Background, or Exit.

Then try it:

```sh
# list models
curl localhost:8080/v1/models

# chat — "auto" tries providers in router order
curl localhost:8080/v1/chat/completions -H 'Content-Type: application/json' -d '{
  "model": "auto",
  "messages": [{"role": "user", "content": "Say hello in one word."}]
}'

# streaming
curl -N localhost:8080/v1/chat/completions -H 'Content-Type: application/json' -d '{
  "model": "fast",
  "stream": true,
  "messages": [{"role": "user", "content": "Count to three."}]
}'
```

Open http://localhost:8080/ for the dashboard.

## Terminal Chat (CLI)

One binary, no extra setup — the CLI is a thin client over the server,
so it never calls providers directly and never reads your API keys.

```sh
./meguri                     # chooser menu: Web UI / Terminal Chat / …
./meguri chat                # interactive chat in the terminal
./meguri chat -m fast        # start on a specific model or alias
./meguri chat "Say hello"    # one-shot: one prompt, one answer, exit
```

If the server is down, the CLI starts it in the background and waits
for it (up to 10 s). Picking Terminal Chat also opens the dashboard in
your browser when it can. When you leave the chat, the server keeps
running in the background — stop it from the menu (Stop WebUI / Exit)
or with Ctrl+C there.

In the chat, answers stream in as they arrive. The top of the screen is
a pinned status bar — a bold amber **Meguri Chat** wordmark with the
live current model, and the session totals (`N tokens · est. $X`) on
the right; it updates the moment you change models with `/model`. The
first time you open an empty chat you get a big centered "Meguri Chat"
banner that disappears on your first message (resuming a chat skips
it). Messages look like a chat app: `You` and `Meguri` labels, a
divider after each reply, one blank line between exchanges, and long
messages wrap with a hanging indent (continuation lines align with the
text, never under the label). Commands:

| Command        | What it does                                     |
| -------------- | ------------------------------------------------ |
| `/model`       | pick a model — aliases on top, then per-provider |
| `/model <name>`| switch to a model or alias directly              |
| `/reset`       | start a new chat (clears messages and totals)    |
| `/usage`       | today's usage from the server                    |
| `/help`        | list the commands                                |
| `/exit`        | leave the chat (the server keeps running)        |

Typing `/` opens a command popup you can navigate with the arrow keys
(Tab completes, Esc closes). Menus use arrow keys too, with number
keys as a fallback. History is saved as you go to
`data/meguri-chats.jsonl` (local only, gitignored); when you come back
to the chat it asks whether to continue the last chat or start a new
one.

## Configuration

One file, `meguri.yaml` (versioned — the `version` field must be `1`).
Never commit it; it holds your keys.

```yaml
version: 1
listen: ":8080"

providers:
  # A provider with no keys is valid — it is dormant (not built into
  # the router) until a key is added from the dashboard or an OAuth
  # connection is made. Removing the last key is fine, too. The
  # example config ships with empty keys on purpose: a new user starts
  # clean and adds their own.
  - name: groq
    type: groq
    base_url: https://api.groq.com/openai/v1
    keys: []
    discover: true

  - name: gemini
    type: gemini
    base_url: https://generativelanguage.googleapis.com/v1beta/openai
    keys: []
    discover: true
    # oauth_client_id enables the Google login for Gemini (see
    # "OAuth Connections" below). Without it, Gemini works with API
    # keys only.
    oauth_client_id: ""

  # Claude Code: the same Anthropic subscription models, reached
  # through a claude.ai login instead of an API key. No keys here —
  # connect from the dashboard (Anthropic provider page → Connections).
  - name: claude-code
    type: claude-code
    base_url: https://api.anthropic.com
    kind: oauth
    models:
      - cc/claude-opus-5-5
      - cc/claude-opus-5
      - cc/claude-fable-5-2

router:
  order: [groq, gemini, openai, anthropic, claude-code]
  aliases:
    auto: [groq, gemini, openai, anthropic]
    fast: [groq, gemini]
    smart: [anthropic, openai]
```

- `providers[].type` — one of `openai`, `gemini`, `groq`,
  `anthropic`, `claude-code`.
- `providers[].kind` — optional grouping for the dashboard: `api-key`
  (default), `oauth` or `free-tier`. API-key and OAuth providers are
  both built: `claude-code` is always `oauth`, and Gemini becomes an
  OAuth provider when a connection exists (keys and a connection can
  coexist — requests cycle through both).
- `providers[].oauth_client_id` — the Google OAuth client id for
  Gemini's login (see "OAuth Connections"). Empty means no Google
  login for that provider.
- `prices` — optional per-model price table (top level, keyed by model
  id) in USD per 1 million tokens, `{input, output}`. The dashboard
  multiplies each request's input/output tokens by these numbers and
  shows an estimated cost, labelled "estimated, not a bill". A model
  with no entry shows "—" instead of a guessed number. See the example
  config (numbers there are examples only — copy the real prices from
  each provider's pricing page).
- `providers[].discover` — when `true`, Meguri asks the provider for its
  current model list at startup and re-fetches it every 6 hours (change
  with `discover_refresh: "30m"` / `"12h"`, or `"0"` for startup only),
  so new models appear and retired ones vanish without editing the
  config. Only text-chat models are kept — audio, image, embedding and
  realtime models are filtered out. A failed fetch never wipes the
  current list; the provider keeps its previous models and the failure
  is logged. You can still list `models:` explicitly as a fallback, and
  setting `discover: false` goes back to a fully static list.
- `router.order` — the try-order for the `auto` alias and the default
  fallback chain.
- `router.aliases` — friendly model names. Requesting `auto` tries each
  listed provider in order (each with its first configured model);
  requesting a concrete model id (e.g.
  `openai/gpt-oss-120b`) tries the providers that serve it.
- `token_pools` — daily token limits, because providers do not expose
  remaining quota through their chat APIs. Each pool has a `name`, a
  `limit` (tokens per day) and the `models` that share it; a model
  belongs to at most one pool. Meguri counts tokens locally per model
  and the dashboard shows used vs remaining as a segmented bar (green =
  remaining, transparent = spent). Models in one pool share one bar and
  one remaining number; models in no pool show usage only. Counters
  reset every calendar day (server local time); the request log is kept.
  The limits must match your own plan — e.g. on Gemini, hydrogen,
  3.8-flash and 3.5-flash-lite usually have separate quotas, so give
  each its own pool (or one shared pool if your plan shares them). The
  example config shows the shape with example numbers only.

## OAuth Connections

Seven providers can log in with an account instead of (or next to) an
API key: Claude Code, Gemini, GitHub Models, Qwen, Amazon Q, Muse AI
and OpenRouter. All flows use a localhost callback
(`http://localhost:8080/callback`) and a manual callback-URL paste
fallback for when the browser does not return by itself. Tokens are
stored only in `data/meguri-oauth.json` (mode 0600, gitignored), are
never logged or sent to the browser in full, refresh automatically
before they expire, and are deleted when you disconnect. The dashboard
(Providers → a provider's detail page → Connections) is where you
connect, disconnect, turn round-robin between accounts on or off, and
switch individual models on or off.

**Claude Code** — sign in at claude.ai and use your subscription
models (`cc/claude-opus-5-5`, `cc/claude-opus-5`,
`cc/claude-fable-5-2`). There is no Meguri-owned registration: the
flow uses Claude Code's own public client id (no secret — PKCE
protects the exchange), the same one the Claude Code CLI uses.
Requests carry the Claude Code headers (Bearer token,
`anthropic-beta: oauth-2025-04-20`, `claude-cli` User-Agent and the
`X-Stainless-*` headers) and the system prompt starts with Claude
Code's identity line, as the OAuth surface expects. The model list is
static — the OAuth surface has no `/models` endpoint. Claude Code is
not in any alias by default; add it to an alias yourself if you want
`auto` to try your connection.

> **⚠ Risk Notice — read before connecting.** Claude Code OAuth uses
> your personal Claude subscription session. Anthropic does not
> officially license using that session through a proxy or router, and
> your account may be restricted or banned. Connect only if you accept
> that risk. The same notice is shown on the Anthropic provider page
> in the dashboard before you connect.

**Gemini** — sign in with Google and use the Developer API with your
account (the same endpoint and model discovery as API keys). This
needs a Google OAuth client of Meguri's own, which only you can
register:

1. Open [Google Cloud Console](https://console.cloud.google.com/apis/credentials)
   and create an **OAuth 2.0 Client ID** of type **Desktop app**.
2. Add `http://localhost:8080/callback` as an authorized redirect URI
   (use your own port if `listen` is different).
3. Paste the client id into `meguri.yaml` as the gemini provider's
   `oauth_client_id` and restart Meguri (or reload from the dashboard),
   or paste the client id + secret in Add Account > OAuth > Google OAuth
   setup — no `meguri.yaml` edit needed.
4. Connect from the Gemini provider page. If no client id is set, the
   dashboard says so instead of starting a broken login.

Gemini can use keys and a connection at the same time: requests cycle
through the static keys and then the fresh OAuth token. A provider
with a rejected key (401) shows "Key rejected" on the dashboard
instead of a silently empty model list.

**Muse AI** — sign in with a Meta account (device code, no client
registration): the login mints a chat key (`LLM|...`) valid about 24
hours, and Meguri mints a fresh one automatically while your Meta
sign-in lasts. This flow is unofficial and undocumented — Meta
publishes no public OAuth for third-party routers — so it can stop
working at any time; use a spare Meta account. Muse AI also works
with an API key (`MODEL_API_KEY`).

**OpenRouter** — sign in with OpenRouter (official PKCE, no client
registration). The login creates a long-lived OpenRouter API key on
your account, stored as an API-key account; revoke it in the
OpenRouter dashboard any time. There is no token to refresh.

**GitHub Models, Qwen, Amazon Q** — GitHub Models uses a device code
with a GitHub OAuth App client id of your own (set it in Add Account >
OAuth > GitHub OAuth setup); Qwen uses a device code with Qwen Code's
public client; Amazon Q uses a device code with an AWS Builder ID.
Amazon Q's login is wired, but chat has no backend in v0.3.1 — the
account is stored honestly and chat refuses with a reason until a real
Amazon Q Developer backend exists. Every other provider is API-key
only: no OAuth tab is shown, and starting OAuth for one answers with
an honest error instead of a dead button.

## Architecture

```
meguri/
  cmd/meguri/      thin dispatcher: serve / chat / menu (no-args)
  internal/
    cli/           terminal chat: HTTP client, REPL, chooser menu, history
    config/        read + validate the versioned YAML config
    oauth/         OAuth login flows (PKCE) + the token store
    provider/      the Provider interface + one file per provider
    router/        alias resolution, provider selection, failover
    server/        HTTP handlers: OpenAI-compatible API + dashboard API
    store/         file-backed usage counts + request log
    ui/            the dashboard (embedded HTML/JS, no framework)
```

The rule that keeps this codebase small: the router and server only ever
talk to providers through the `provider.Provider` interface. **Adding a
provider is one new file** in `internal/provider/` — the router, server
and dashboard never change.

## Roadmap

v0.3.0 shipped the revamp (serve3 + chat UI, 65 providers, memory +
keeper, Agent Mode, local auth + pairing, chat persistence, compare,
attachments). v0.3.1 fixes the spec deviations found after v0.3.0
and restores the fixed release workflow. Still not built: Format
Translator backend, RTK Token Saver + Caveman backend, Proxy Pools,
Cloud Sync / Tunnel, voice input/read aloud, in-app update check —
the dashboard labels for these say so honestly instead of claiming
they work. MCP was removed in v0.3.1: it was never in the spec.

## Development

```sh
go build ./...   # build everything
go vet ./...     # static checks
go test ./...    # unit + integration tests (mock upstreams only, no keys)
```

## Credits

Meguri's router design — multi-provider routing, Smart 3-tier fallback
(Subscription → Cheap → Free), Smart Combos, multi-account Round Robin,
the Format Translator, real-time quota tracking, and the RTK Token
Saver — is adapted from [9Router](https://github.com/decolua/9router)
by decolua, MIT-licensed. Meguri is original Go code written from
scratch; it does not copy 9Router's code, UI, name, or logo. The full
attribution and licence text live in
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md). Provider brand logos
come from [Simple Icons](https://simpleicons.org/) (CC0).

## License

MIT — see [LICENSE](LICENSE).
