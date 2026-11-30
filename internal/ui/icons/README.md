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

Fetched: 2026-12-01. Simple Icons v16.39.0 was checked the same day
and does **not** contain Groq or OpenAI (both 404), which is why those
two come from the sources above instead.

Adding an icon for a new provider type: drop its SVG in this
directory, add one row to this table, and add its tile colour in
`app.js` (`BRAND_TILES`). No server or router change is needed.
