# Provider icons

The dashboard shows each provider's real brand mark instead of a
letter tile. The SVG files in this directory are vendored into the
repo so the dashboard keeps working offline — nothing is hotlinked
from the internet at runtime.

The SVGs are served from the embedded filesystem (`/icons/*.svg`) and
inlined by the dashboard JavaScript, so they inherit the tile colour
(`fill: currentColor`). None of the files carry `fill` attributes of
their own. The monogram letter tile (`tile()` in `app.js`) is kept
only as a fallback for provider types without an icon here.

| File | Provider | Source | Licence / notes |
|------|----------|--------|-----------------|
| `groq.svg` | Groq | https://commons.wikimedia.org/wiki/File:Groq_logo.svg | Logo of Groq, Inc., hosted on Wikimedia Commons; used nominatively to identify the provider. Trademark belongs to Groq, Inc. The file is the full wordmark — the dashboard crops the `viewBox` to the "G" letterform (x 0–36) so it reads as an icon. |
| `gemini.svg` | Gemini | https://cdn.jsdelivr.net/npm/simple-icons@16.39.0/icons/googlegemini.svg | Simple Icons, CC0. Single-colour star (the real Gemini mark is a multi-colour gradient; the tile background supplies the brand blue/purple instead). |
| `openai.svg` | OpenAI | https://cdn.worldvectorlogo.com/logos/openai-2.svg | The OpenAI "blossom" mark; trademark belongs to OpenAI. Used nominatively to identify the provider. |
| `anthropic.svg` | Anthropic | https://cdn.jsdelivr.net/npm/simple-icons@16.39.0/icons/anthropic.svg | Simple Icons, CC0. |
| `deepseek.svg` | DeepSeek | Meguri Mobile Mockup `BRAND_PATHS` (Simple Icons v16.40.0, CC0), path extracted verbatim 2026-12-09 | Simple Icons, CC0. |
| `mistral.svg` | Mistral AI | Meguri Mobile Mockup `BRAND_PATHS` (Simple Icons v16.40.0, CC0), path extracted verbatim 2026-12-09 | Simple Icons, CC0. |
| `muse.svg` | Muse AI | Meguri Mobile Mockup `BRAND_PATHS` (Simple Icons v16.40.0, CC0), path extracted verbatim 2026-12-09 | Simple Icons, CC0. |
| `antigravity.svg` | Antigravity | Meguri Mobile Mockup `BRAND_PATHS` (Simple Icons v16.40.0, CC0), path extracted verbatim 2026-12-09 | Simple Icons, CC0. |
| `claudecode.svg` | Claude Code | Meguri Mobile Mockup `BRAND_PATHS` entry `claude` (Simple Icons v16.40.0, CC0), path extracted verbatim 2026-12-09 | Simple Icons, CC0. Claude Code is the Claude brand; the Core provider id is `claudecode`, the mark is the Claude mark. |

Meguri logo (`meguri-logo-light.webp` / `meguri-logo-dark.webp`):
extracted 2026-12-09 from the Meguri Mobile Mockup's own embedded
logo images (the mockup is the design source of truth). The `custom`
provider has no brand mark: the UI shows a neutral initial tile for
it, never an invented logo.

Fetched: 2026-12-01. Simple Icons v16.39.0 was checked the same day
and does **not** contain Groq or OpenAI (both 404), which is why those
two come from the sources above instead.

Adding an icon for a new provider type: drop its SVG in this
directory and add one row to this table. No server or router change
is needed.
