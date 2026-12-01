# Meguri AI Router

**Meguri** (巡り — "going around") is a lightweight, self-hosted AI router.
One small binary speaks the OpenAI chat-completions API and routes each
request to the upstream provider you choose — OpenAI, Gemini, Groq or
Anthropic — with automatic failover and API-key rotation. Your keys never
leave your machine.

```
you ──► Meguri (localhost:8080) ──► Groq / Gemini / OpenAI / Anthropic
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

## Quickstart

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

In the chat, answers stream in as they arrive. A footer line at the
bottom of the screen shows the session totals (`Meguri Chat · N tokens
· est. $X`); there is no per-reply token line in the stream. Commands:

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
  - name: groq
    type: groq
    base_url: https://api.groq.com/openai/v1
    keys:
      - gsk-YOUR-GROQ-KEY
    discover: true

  - name: gemini
    type: gemini
    base_url: https://generativelanguage.googleapis.com/v1beta/openai
    keys:
      - AIza-YOUR-GEMINI-KEY
    discover: true

router:
  order: [groq, gemini, openai, anthropic]
  aliases:
    auto: [groq, gemini, openai, anthropic]
    fast: [groq, gemini]
    smart: [anthropic, openai]
```

- `providers[].type` — one of `openai`, `gemini`, `groq`, `anthropic`.
- `providers[].kind` — optional grouping for the dashboard: `api-key`
  (default), `oauth` or `free-tier`. v4 only builds the "API Key
  Providers" group; the other kinds are accepted so the shape is ready,
  but nothing acts on them yet.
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

## Architecture

```
meguri/
  cmd/meguri/      thin dispatcher: serve / chat / menu (no-args)
  internal/
    cli/           terminal chat: HTTP client, REPL, chooser menu, history
    config/        read + validate the versioned YAML config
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

Not built yet — noted here so nobody mistakes the dashboard labels for
features: **Round Robin** combos (rotate across models instead of
falling back), **Smart Router** (pick a provider by cost or latency),
**Fusion** (combine several models' answers), and **OAuth / free-tier
providers** (Claude Code, Gemini CLI, OpenRouter, Ollama and friends).
v4 ships Fallback combos only.

## Development

```sh
go build ./...   # build everything
go vet ./...     # static checks
go test ./...    # unit + integration tests (mock upstreams only, no keys)
```

## License

MIT — see [LICENSE](LICENSE).
