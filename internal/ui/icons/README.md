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
| `ai21.svg` | AI21 Labs | LobeHub Icons (MIT), mono variant, path data verbatim from @lobehub/icons-static-svg 1.107.0 |
| `aleph.svg` | Aleph Alpha | LobeHub Icons (MIT), mono variant, from alephalpha.svg in @lobehub/icons-static-svg 1.107.0 |
| `anyscale.svg` | Anyscale | LobeHub Icons (MIT), mono variant, path data verbatim from @lobehub/icons-static-svg 1.107.0 |
| `aya.svg` | Aya · Cohere | LobeHub Icons (MIT), mono variant, path data verbatim from @lobehub/icons-static-svg 1.107.0 |
| `azure.svg` | Azure OpenAI | LobeHub Icons (MIT), mono variant, path data verbatim from @lobehub/icons-static-svg 1.107.0 |
| `bedrock.svg` | AWS Bedrock | LobeHub Icons (MIT), mono variant, path data verbatim from @lobehub/icons-static-svg 1.107.0 |
| `cerebras.svg` | Cerebras | LobeHub Icons (MIT), mono variant, path data verbatim from @lobehub/icons-static-svg 1.107.0 |
| `cloudflare.svg` | Cloudflare | Simple Icons v16.40.0 (CC0), path from Meguri Mobile Mockup BRAND_PATHS, verbatim |
| `codeium.svg` | Codeium | Codeium favicon (codeium.com), cream background rect stripped, single-colour mark kept |
| `cody.svg` | Sourcegraph Cody | gilbarbara/logos (CC0), Sourcegraph mark, https://raw.githubusercontent.com/gilbarbara/logos/main/logos/sourcegraph.svg — keeps its original multi-colour fills (the mark is not a mono icon) |
| `cohere.svg` | Cohere | LobeHub Icons (MIT), mono variant, path data verbatim from @lobehub/icons-static-svg 1.107.0 |
| `cursor.svg` | Cursor | Simple Icons v16.40.0 (CC0), path from Meguri Mobile Mockup BRAND_PATHS, verbatim |
| `dashscope.svg` | Alibaba DashScope | Simple Icons v16.40.0 (CC0), path from Meguri Mobile Mockup BRAND_PATHS, verbatim |
| `deepinfra.svg` | DeepInfra | LobeHub Icons (MIT), mono variant, path data verbatim from @lobehub/icons-static-svg 1.107.0 |
| `doubao.svg` | ByteDance Doubao | Simple Icons v16.40.0 (CC0), path from Meguri Mobile Mockup BRAND_PATHS, verbatim |
| `elevenlabs.svg` | ElevenLabs | Simple Icons v16.40.0 (CC0), path from Meguri Mobile Mockup BRAND_PATHS, verbatim |
| `ernie.svg` | Baidu Ernie | Simple Icons v16.40.0 (CC0), path from Meguri Mobile Mockup BRAND_PATHS, verbatim |
| `fireworks.svg` | Fireworks AI | LobeHub Icons (MIT), mono variant, path data verbatim from @lobehub/icons-static-svg 1.107.0 |
| `gemma.svg` | Gemma | LobeHub Icons (MIT), mono variant, path data verbatim from @lobehub/icons-static-svg 1.107.0 |
| `githubmodels.svg` | GitHub Models | Simple Icons v16.40.0 (CC0), path from Meguri Mobile Mockup BRAND_PATHS, verbatim (GitHub mark) |
| `glm.svg` | Zhipu GLM | LobeHub Icons (MIT), mono variant, from zhipu.svg in @lobehub/icons-static-svg 1.107.0 |
| `grok.svg` | xAI Grok | LobeHub Icons (MIT), mono variant, path data verbatim from @lobehub/icons-static-svg 1.107.0 |
| `huggingface.svg` | Hugging Face | Simple Icons v16.40.0 (CC0), path from Meguri Mobile Mockup BRAND_PATHS, verbatim |
| `hunyuan.svg` | Tencent Hunyuan | Simple Icons v16.40.0 (CC0), path from Meguri Mobile Mockup BRAND_PATHS, verbatim |
| `hyperbolic.svg` | Hyperbolic | LobeHub Icons (MIT), mono variant, path data verbatim from @lobehub/icons-static-svg 1.107.0 |
| `jetbrains.svg` | JetBrains AI | Simple Icons v16.40.0 (CC0), path from Meguri Mobile Mockup BRAND_PATHS, verbatim |
| `kilo.svg` | Kilo Code | LobeHub Icons (MIT), mono variant, from kilocode.svg in @lobehub/icons-static-svg 1.107.0 |
| `kimi.svg` | Moonshot Kimi | Simple Icons v16.40.0 (CC0), path from Meguri Mobile Mockup BRAND_PATHS, verbatim |
| `lepton.svg` | Lepton AI | LobeHub Icons (MIT), mono variant, from leptonai.svg in @lobehub/icons-static-svg 1.107.0 |
| `llama.svg` | Llama · Meta | Simple Icons v16.40.0 (CC0), path from Meguri Mobile Mockup BRAND_PATHS, verbatim (Meta mark) |
| `metaai.svg` | Meta AI | Simple Icons v16.40.0 (CC0), path from Meguri Mobile Mockup BRAND_PATHS, verbatim (Meta mark) |
| `midjourney.svg` | Midjourney API | LobeHub Icons (MIT), mono variant, path data verbatim from @lobehub/icons-static-svg 1.107.0 |
| `minimax.svg` | MiniMax | Simple Icons v16.40.0 (CC0), path from Meguri Mobile Mockup BRAND_PATHS, verbatim |
| `mixtral.svg` | Mixtral · Mistral | Simple Icons v16.40.0 (CC0), path from Meguri Mobile Mockup BRAND_PATHS, verbatim (Mistral mark) |
| `novita.svg` | Novita AI | LobeHub Icons (MIT), mono variant, path data verbatim from @lobehub/icons-static-svg 1.107.0 |
| `nvidia.svg` | NVIDIA NIM | Simple Icons v16.40.0 (CC0), path from Meguri Mobile Mockup BRAND_PATHS, verbatim |
| `ollama.svg` | Lokal (Ollama) | Simple Icons v16.40.0 (CC0), path from Meguri Mobile Mockup BRAND_PATHS, verbatim |
| `openrouter.svg` | OpenRouter | Simple Icons v16.40.0 (CC0), path from Meguri Mobile Mockup BRAND_PATHS, verbatim |
| `perplexity.svg` | Perplexity | Simple Icons v16.40.0 (CC0), path from Meguri Mobile Mockup BRAND_PATHS, verbatim |
| `qwen.svg` | Qwen | Simple Icons v16.40.0 (CC0), path from Meguri Mobile Mockup BRAND_PATHS, verbatim |
| `replicate.svg` | Replicate | Simple Icons v16.40.0 (CC0), path from Meguri Mobile Mockup BRAND_PATHS, verbatim |
| `runway.svg` | Runway | LobeHub Icons (MIT), mono variant, path data verbatim from @lobehub/icons-static-svg 1.107.0 |
| `sambanova.svg` | SambaNova | LobeHub Icons (MIT), mono variant, path data verbatim from @lobehub/icons-static-svg 1.107.0 |
| `solar.svg` | Solar · Upstage | LobeHub Icons (MIT), mono variant, from upstage.svg in @lobehub/icons-static-svg 1.107.0 |
| `stability.svg` | Stability AI | LobeHub Icons (MIT), mono variant, path data verbatim from @lobehub/icons-static-svg 1.107.0 |
| `stepfun.svg` | StepFun | LobeHub Icons (MIT), mono variant, path data verbatim from @lobehub/icons-static-svg 1.107.0 |
| `tabnine.svg` | Tabnine | Tabler Icons (MIT), brand-tabnine outline, https://cdn.jsdelivr.net/npm/@tabler/icons/icons/outline/brand-tabnine.svg — stroke icon, not a fill path |
| `together.svg` | Together AI | LobeHub Icons (MIT), mono variant, path data verbatim from @lobehub/icons-static-svg 1.107.0 |
| `vertex.svg` | Google Vertex AI | Simple Icons v16.40.0 (CC0), path from Meguri Mobile Mockup BRAND_PATHS, verbatim (Google Cloud mark) |
| `windsurf.svg` | Windsurf | Simple Icons v16.40.0 (CC0), path from Meguri Mobile Mockup BRAND_PATHS, verbatim |
| `yi.svg` | Yi · 01.AI | LobeHub Icons (MIT), mono variant, path data verbatim from @lobehub/icons-static-svg 1.107.0 |


No verified icon yet (neutral initial tile, never an invented logo):
`blackbox` (no SVG found on blackbox.ai), `amazonq` (no stable AWS
Architecture Icons file found), `commandr`, `phi`, `falcon`, `octoai`
(no matching icon in Simple Icons v16.40.0 or LobeHub
@lobehub/icons-static-svg 1.107.0). The mockup's SOURCES.md claimed
LobeHub icons for `commandr`, `phi`, `falcon` and `octoai`, but the
1.107.0 package contains none of those four ids — the claim was not
reproduced, so these four keep the initial tile. `custom` also has no
brand mark by design.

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
