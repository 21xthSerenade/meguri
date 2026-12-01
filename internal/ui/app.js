// Meguri dashboard — vanilla JS, no dependencies.
//
// Pages, hash-routed: #/overview, #/providers, #/providers/<name>,
// #/models, #/keys, #/combos, #/quota, #/requests, #/playground,
// #/connect. Data is refreshed from the API every 5s; only the
// visible page is re-rendered. (#/routing is kept as a legacy alias
// for #/combos, renamed in v4.)
const $ = (id) => document.getElementById(id);

async function api(path, opts) {
  const res = await fetch(path, opts);
  if (!res.ok) {
    const body = await res.json().catch(() => ({}));
    throw new Error(body.error?.message || res.statusText);
  }
  return res.json();
}

function esc(s) {
  return String(s ?? "").replace(/[&<>"']/g, (c) => ({
    "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;",
  }[c]));
}

const ROUTES = {
  overview: "Overview",
  providers: "Providers",
  models: "Models",
  keys: "API Keys",
  combos: "Combos",
  quota: "Quota",
  requests: "Requests",
  playground: "Playground",
  connect: "Connect",
};

let providers = [];
let oauthState = []; // /api/oauth: connections, round-robin, disabled models
let modelList = []; // /v1/models: live models with their provider
let usage = {}; // selected range
let usageToday = {}; // today, for provider cards / detail / models
let modelUsage = { day: "", models: [], providers: [], cost: null, reset_in_seconds: 0 };
let modelUsageToday = { day: "", models: [], providers: [], cost: null, reset_in_seconds: 0 };
let logs = [];
let cfg = { listen: "", order: [], aliases: {} };
let range = "today";
let quotaAuto = true;
let currentPage = "overview";

function route() {
  const parts = (location.hash.replace(/^#\/?/, "") || "overview").split("/");
  let name = parts[0] || "overview";
  if (name === "routing") name = "combos"; // renamed in v4
  document.querySelectorAll(".page").forEach((el) => el.classList.remove("active"));
  if (name === "providers" && parts[1]) {
    // Provider detail page: #/providers/<name>.
    $("page-provider-detail").classList.add("active");
    document.querySelectorAll(".nav-item").forEach((el) =>
      el.classList.toggle("active", el.dataset.route === "providers"));
    $("page-title").textContent = decodeURIComponent(parts[1]);
    currentPage = "provider-detail";
    return currentPage;
  }
  const page = ROUTES[name] ? name : "overview";
  $("page-" + page).classList.add("active");
  document.querySelectorAll(".nav-item").forEach((el) =>
    el.classList.toggle("active", el.dataset.route === page));
  $("page-title").textContent = ROUTES[page];
  currentPage = page;
  return page;
}

function fmt(n) {
  return (n ?? 0).toLocaleString();
}

// fmtCost renders an estimated cost in USD, or "—" when the model has
// no price entry in the config (never a guessed number).
function fmtCost(c) {
  if (c == null) return "—";
  return "$" + Number(c.toFixed(6)).toString();
}

// fmtCountdown renders seconds until the daily reset as "5h 12m".
function fmtCountdown(sec) {
  if (sec == null) return "";
  const h = Math.floor(sec / 3600), m = Math.floor((sec % 3600) / 60);
  if (h > 0) return "reset in " + h + "h " + m + "m";
  if (m > 0) return "reset in " + m + "m";
  return "reset in " + sec + "s";
}

// segBar renders a segmented token bar: n segments, green = remaining,
// transparent = used. Without a limit there is nothing to segment.
function segBar(used, limit, n, mini) {
  if (limit == null || limit <= 0) return "";
  const segs = n || 20;
  const usedFrac = Math.min(1, (used || 0) / limit);
  const off = Math.round(usedFrac * segs);
  let html = '<span class="segbar' + (mini ? " mini" : "") + '">';
  for (let i = 0; i < segs; i++) html += '<i class="' + (i < off ? "off" : "") + '"></i>';
  return html + "</span>";
}

// --- Official brand icons (v4) ---
// The SVGs are vendored in internal/ui/icons/ and served from
// /icons/<type>.svg. They are inlined (not <img>) so they inherit the
// tile colour. Provider types without an icon fall back to the monogram
// tile below.
const ICON_TYPES = ["groq", "gemini", "openai", "anthropic"];
const ICONS = {};
// The Groq file is the full wordmark; crop the viewBox to the "G"
// letterform so it reads as an icon.
const ICON_VIEWBOX = { groq: "0 32.25 36 56" };

async function loadIcons() {
  await Promise.all(ICON_TYPES.map(async (type) => {
    try {
      const res = await fetch("/icons/" + type + ".svg");
      if (!res.ok) return;
      let svg = await res.text();
      if (ICON_VIEWBOX[type]) svg = svg.replace(/viewBox="[^"]*"/, 'viewBox="' + ICON_VIEWBOX[type] + '"');
      ICONS[type] = svg;
    } catch (_) { /* monogram fallback */ }
  }));
  render();
}

function brandTile(type, name, small) {
  if (type && ICONS[type]) {
    return '<span class="brand-tile tile-' + esc(type) + (small ? " small" : "") + '">' + ICONS[type] + "</span>";
  }
  return tile(name);
}

function tileForProvider(name) {
  const p = providers.find((x) => x.name === name);
  return brandTile(p ? p.type : "", name);
}

// tileColor picks a stable background for a provider's monogram tile
// from its name — fallback for provider types without an official icon.
const TILE_COLORS = ["#7c5cff", "#2f9e6e", "#c2703d", "#3d7ec2", "#b04a6e", "#5b8c5a"];
function tileColor(name) {
  let h = 0;
  for (const c of String(name)) h = (h * 31 + c.charCodeAt(0)) >>> 0;
  return TILE_COLORS[h % TILE_COLORS.length];
}

function tile(name) {
  return '<span class="icon-box" style="--tile:' + tileColor(name) + '">' +
    esc(String(name).charAt(0).toUpperCase()) + "</span>";
}

function endpointBase() {
  const listen = cfg.listen || ":8080";
  const port = listen.includes(":") ? listen.slice(listen.lastIndexOf(":")) : "";
  return "http://localhost" + port;
}

function tokenSub(u) {
  return '<div class="sub-num">in ' + fmt(u.prompt_tokens) + ' · out ' + fmt(u.completion_tokens) + "</div>";
}

function logRow(l) {
  return '<tr><td class="mono" data-label="Time">' + esc(new Date(l.Time).toLocaleTimeString()) + "</td>" +
    '<td data-label="Provider">' + esc(l.Provider) + '</td><td class="mono" data-label="Model">' + esc(l.Model) + "</td>" +
    '<td class="' + (l.Status === "ok" ? "ok" : "err") + '" data-label="Status">' + esc(l.Status) +
    (l.StatusCode ? " " + l.StatusCode : "") + "</td>" +
    '<td data-label="Latency">' + l.LatencyMs + " ms</td><td class=\"muted mono\" data-label=\"Error\">" + esc(l.Error || "") + "</td></tr>";
}

function render() {
  const page = route();

  document.querySelectorAll(".range-btn").forEach((b) =>
    b.classList.toggle("active", b.dataset.range === range));
  $("status").textContent = "listening on " + (cfg.listen || "…") + " · " + providers.length + " providers";
  $("listen-pill").textContent = cfg.listen || "";

  if (page === "overview") {
    const base = endpointBase();
    $("endpoint-chat").textContent = "POST " + base + "/v1/chat/completions";
    $("endpoint-models").textContent = "GET " + base + "/v1/models";
    $("endpoint-status").textContent = "listening on " + (cfg.listen || "…") + " · " + providers.length + " providers";

    const total = Object.values(usage).reduce((acc, u) => ({
      requests: acc.requests + (u.requests || 0),
      errors: acc.errors + (u.errors || 0),
      tokens: acc.tokens + (u.tokens || 0),
    }), { requests: 0, errors: 0, tokens: 0 });
    $("stat-providers").textContent = providers.length;
    $("stat-providers-sub").textContent = providers.map((p) => p.name).join(", ") || "none configured";
    $("stat-requests").textContent = total.requests;
    $("stat-errors").textContent = total.errors;
    $("stat-tokens").textContent = total.tokens.toLocaleString();
    $("stat-cost").textContent = fmtCost(modelUsage.cost);

    const provRows = (modelUsage.providers || []).length ? modelUsage.providers :
      providers.map((p) => ({ name: p.name, ...(usage[p.name] || { requests: 0, errors: 0, tokens: 0 }), remaining: null, cost: null }));
    $("overview-providers").innerHTML = provRows.map((p) =>
      '<tr><td data-label="Name"><strong>' + esc(p.name) + "</strong></td>" +
      '<td data-label="Requests">' + p.requests + "</td><td data-label=\"Errors\">" + p.errors + "</td>" +
      '<td data-label="Tokens used">' + fmt(p.tokens) + tokenSub(p) + "</td>" +
      '<td data-label="Est. cost">' + fmtCost(p.cost) + "</td>" +
      '<td data-label="Tokens remaining">' + (p.remaining == null ? '<span class="muted">—</span>' : fmt(p.remaining)) + "</td></tr>"
    ).join("") || '<tr><td colspan="6" class="muted">no providers configured</td></tr>';
    const usedModels = (modelUsage.models || []).filter((m) => m.requests > 0)
      .sort((a, b) => (b.tokens || 0) - (a.tokens || 0));
    $("overview-models").innerHTML = usedModels.length === 0
      ? '<tr><td colspan="6" class="muted">no requests yet in this range</td></tr>'
      : usedModels.map((m) =>
        '<tr><td class="mono" data-label="Model">' + esc(m.model) + '</td><td data-label="Provider">' + esc(m.provider) + "</td>" +
        '<td data-label="Requests">' + m.requests + "</td>" +
        '<td data-label="Tokens used">' + fmt(m.tokens) + tokenSub(m) + "</td>" +
        '<td data-label="Est. cost">' + fmtCost(m.cost) + "</td><td data-label=\"Remaining\">" +
        (m.limit == null ? '<span class="muted">no limit set</span>' :
          segBar(m.tokens, m.limit, 10, true) + " " + fmt(m.remaining) + " left") + "</td></tr>"
      ).join("");
    const latest = logs.slice(-5).reverse();
    $("overview-logs").innerHTML = latest.length === 0
      ? '<tr><td colspan="6" class="muted">no requests yet</td></tr>'
      : latest.map(logRow).join("");
  }

  if (page === "providers") {
    const labels = { "api-key": "API Key Providers", "oauth": "OAuth Providers", "free-tier": "Free Tier Providers" };
    const order = ["api-key", "oauth", "free-tier"];
    const groups = {};
    for (const p of providers) {
      const kind = p.kind || "api-key";
      (groups[kind] = groups[kind] || []).push(p);
    }
    $("provider-groups").innerHTML = order.filter((k) => groups[k]).map((k) =>
      '<h3 class="group-title">' + labels[k] + ' <span>· ' + groups[k].length + " provider" +
      (groups[k].length === 1 ? "" : "s") + "</span></h3>" +
      '<div class="provider-grid">' + groups[k].map((p) => {
        const u = usageToday[p.name] || { requests: 0, errors: 0, tokens: 0 };
        const pr = (modelUsageToday.providers || []).find((x) => x.name === p.name);
        let bar = "";
        if (pr && pr.limit != null) {
          const usedToday = pr.limit - (pr.remaining ?? 0);
          bar = '<div class="pc-bar">' + segBar(usedToday, pr.limit, 20, true) +
            '<div class="bar-nums">' + fmt(pr.remaining) + " tokens left today</div></div>";
        }
        return '<div class="provider-card" data-provider="' + esc(p.name) + '" tabindex="0" role="link">' +
          '<div class="pc-head">' + brandTile(p.type, p.name, true) +
          '<div><div class="pc-name">' + esc(p.name) + '</div><div class="pc-status">' + p.keys + " key" +
          (p.keys === 1 ? "" : "s") + " · " + esc(p.type) + "</div>" + statusLine(p) +
          (p.placeholder_keys ? '<div class="status-line warn">Sample key — replace it with your real key</div>' : "") +
          "</div></div>" +
          '<div class="pc-usage">' + u.requests + " req · " + u.errors + " err · " + fmt(u.tokens) + " tok today</div>" +
          bar + "</div>";
      }).join("") + "</div>"
    ).join("") || '<p class="muted">no providers configured</p>';
  }

  if (page === "provider-detail") {
    const name = decodeURIComponent((location.hash.replace(/^#\/?/, "").split("/")[1] || ""));
    const p = providers.find((x) => x.name === name);
    if (!p) {
      $("detail-head").innerHTML = '<p class="muted">unknown provider</p>';
      $("detail-usage").innerHTML = "";
      $("detail-keys").innerHTML = "";
      $("detail-models").innerHTML = "";
      $("detail-connections-panel").hidden = true;
      $("detail-risk").hidden = true;
    } else {
      $("detail-head").innerHTML = brandTile(p.type, p.name) +
        "<div><h2>" + esc(p.name) + "</h2><p>" + esc(p.kind || "api-key") + " · " + esc(p.type) + " · " +
        p.keys + " key" + (p.keys === 1 ? "" : "s") + "</p>" + statusLine(p) + "</div>";
      const u = usageToday[p.name] || { requests: 0, errors: 0, tokens: 0, prompt_tokens: 0, completion_tokens: 0 };
      const pr = (modelUsageToday.providers || []).find((x) => x.name === p.name);
      let usageHtml = "<p>" + u.requests + " requests · " + u.errors + " errors · " + fmt(u.tokens) +
        " tokens today (in " + fmt(u.prompt_tokens) + " · out " + fmt(u.completion_tokens) + ")</p>";
      if (pr && pr.limit != null) {
        const usedToday = pr.limit - (pr.remaining ?? 0);
        usageHtml += segBar(usedToday, pr.limit, 20, false) +
          '<p class="hint">' + fmt(usedToday) + " / " + fmt(pr.limit) + " used · " + fmt(pr.remaining) + " remaining today</p>";
      } else {
        usageHtml += '<p class="hint">No token pool for this provider — add a token_pool in meguri.yaml to track what is left.</p>';
      }
      $("detail-usage").innerHTML = usageHtml;
      // Keys: claude-code has none — it logs in instead. Everyone else
      // gets the list (or an empty state when there are no keys yet).
      if (p.name === "claude-code") {
        $("detail-keys").innerHTML = '<p class="muted">Claude Code has no API keys — it logs in with your claude.ai account. See Connections below.</p>';
        $("detail-add-key").style.display = "none";
      } else {
        $("detail-add-key").style.display = "";
        $("detail-keys").innerHTML = (p.key_previews || []).map((k) =>
          '<div class="modal-key-row"><span class="mono">' + esc(k.preview) + "</span>" +
          '<button type="button" class="danger" data-index="' + k.index + '">Remove</button></div>'
        ).join("") || '<div class="empty-state"><b>No keys yet</b>Add your first API key to start chatting.</div>';
      }
      // Connections (v0.2.1): the Anthropic page shows the Claude Code
      // connections (one family); gemini and claude-code show their own.
      const oaName = oauthProviderFor(p.name);
      const showConnections = p.name === "anthropic" || p.name === "claude-code" || p.name === "gemini";
      $("detail-risk").hidden = !(p.name === "anthropic" || p.name === "claude-code");
      $("detail-connections-panel").hidden = !showConnections;
      if (showConnections) {
        const oa = oauthFor(oaName);
        if (p.name === "anthropic") {
          $("detail-connections-desc").textContent = "Claude Code is the OAuth side of the Anthropic family — keys live above, connections live here. Signing in uses your Claude subscription.";
        } else if (p.name === "gemini") {
          $("detail-connections-desc").textContent = "Sign in with Google to use the Developer API with your account — with or without API keys (requests cycle through both). Needs oauth_client_id in meguri.yaml.";
        } else {
          $("detail-connections-desc").textContent = "Sign in at claude.ai to use your subscription models (cc/…). Read the Risk Notice above first.";
        }
        const conns = oa.connections || [];
        let connHtml = conns.map((c) =>
          '<div class="conn-row"><div class="who"><b>' + esc(c.account) + "</b><span>" +
          (c.refresh_error ? '<span class="err">Disconnected — sign in again</span>' : '<span class="ok">Connected</span>') +
          "</span></div>" +
          '<button type="button" class="danger" data-oauth-disconnect data-provider="' + esc(oaName) + '" data-account="' + esc(c.account) + '">Disconnect</button></div>'
        ).join("");
        if (conns.length > 1) {
          connHtml += '<label class="rr-toggle"><input type="checkbox" data-oauth-rr data-provider="' + esc(oaName) + '"' +
            (oa.round_robin ? " checked" : "") + "> Round robin between accounts</label>";
        }
        connHtml += '<div style="margin-top:12px"><button type="button" data-oauth-connect data-provider="' + esc(oaName) + '">Connect ' +
          (oaName === "claude-code" ? "with claude.ai" : "with Google") + "</button></div>";
        // Model toggles: which of this provider's models are enabled.
        const live = modelList.filter((m) => m.owned_by === oaName).map((m) => m.id);
        const allModels = live.length ? live : (p.models || []);
        if (allModels.length) {
          const disabled = new Set(oa.disabled_models || []);
          connHtml += '<h3 style="margin:18px 0 6px;font-size:14px">Models</h3>' +
            allModels.map((m) =>
              '<label class="model-toggle"><input type="checkbox" data-oauth-model data-provider="' + esc(oaName) + '" data-model="' + esc(m) + '"' +
              (disabled.has(m) ? "" : " checked") + '> <span class="mono">' + esc(m) + "</span></label>"
            ).join("");
        }
        $("detail-connections").innerHTML = connHtml;
      }
      const rows = (modelUsageToday.models || []).filter((m) => m.provider === p.name);
      $("detail-models").innerHTML = rows.map((m) =>
        '<div class="model-chip"><span class="mono">' + esc(m.model) + "</span>" +
        '<span class="muted">' + fmt(m.tokens) + " tokens today" +
        (m.pool ? " · pool " + esc(m.pool) : "") + "</span>" +
        '<button type="button" class="ghost" data-copy-text="' + esc(m.model) + '">Copy model id</button></div>'
      ).join("") || '<p class="muted">' + noModelsText(p) + "</p>";
    }
  }

  if (page === "models") {
    const rows = modelUsageToday.models || [];
    if (rows.length === 0) {
      $("models-list").innerHTML = '<div class="panel"><p class="muted">no models configured</p></div>';
    } else {
      // Group by provider, keeping the router's order.
      const groups = [];
      for (const m of rows) {
        let g = groups.find((x) => x.name === m.provider);
        if (!g) { g = { name: m.provider, models: [] }; groups.push(g); }
        g.models.push(m);
      }
      $("models-list").innerHTML = groups.map((g) =>
        '<h3 class="provider-group">' + esc(g.name) + ' <span>· ' + g.models.length + ' model' +
        (g.models.length === 1 ? "" : "s") + "</span></h3>" +
        g.models.map((m) => {
          let nums, poolLine;
          if (m.limit == null) {
            nums = fmt(m.tokens) + " tokens used · no limit set";
            poolLine = "Add this model to a <span class=\"mono\">token_pool</span> in meguri.yaml to track what is left.";
          } else {
            const over = (m.tokens || 0) - m.limit;
            nums = fmt(m.tokens) + " / " + fmt(m.limit) + " used · " + fmt(m.remaining) + " remaining" +
              (over > 0 ? ' · <span class="err">over by ' + fmt(over) + "</span>" : "");
            poolLine = "Pool " + esc(m.pool) +
              (m.shared_with && m.shared_with.length
                ? " · shared with " + m.shared_with.map((s) => '<span class="mono">' + esc(s) + "</span>").join(", ")
                : " · this model alone");
          }
          if (m.tokens > 0) nums += ' <span class="muted">(in ' + fmt(m.prompt_tokens) + ' · out ' + fmt(m.completion_tokens) + ")</span>";
          if (m.cost != null) nums += ' · <span class="muted">est. ' + fmtCost(m.cost) + "</span>";
          return '<div class="model-card"><div class="model-left">' + tileForProvider(m.provider) +
            '<div class="model-title">' + esc(m.model) + "</div></div>" +
            '<div class="model-right">' + segBar(m.tokens, m.limit, 20, false) +
            '<div class="model-nums">' + nums + '</div><div class="model-pool">' + poolLine + "</div></div></div>";
        }).join("")
      ).join("");
    }
  }

  if (page === "keys") {
    $("key-grid").innerHTML = providers.map((p) =>
      '<button type="button" class="key-card" data-provider="' + esc(p.name) + '">' +
      tileForProvider(p.name) + "<b>" + esc(p.name) + "</b><span class=\"key-sub\">" + p.keys + " key" +
      (p.keys === 1 ? "" : "s") + " · " + esc(p.type) + "</span>" + statusLine(p) + "</button>"
    ).join("") || '<p class="muted">no providers configured</p>';
    const totalKeys = providers.reduce((n, p) => n + (p.keys || 0), 0);
    $("key-empty").hidden = totalKeys > 0 || providers.length === 0;
    if (modalProvider) fillModalKeys();
  }

  if (page === "combos") {
    const firstModel = (provName) => {
      const p = providers.find((x) => x.name === provName);
      return p && p.models && p.models.length ? p.models[0] : null;
    };
    const chain = (names) => (names || []).map((n) => {
      const m = firstModel(n);
      return '<span class="step">' + esc(n) + (m ? ' <span class="muted mono">· ' + esc(m) + "</span>" : "") + "</span>";
    }).join('<span class="arrow">→</span>');
    const cards = Object.entries(cfg.aliases || {}).map(([a, ps]) =>
      '<div class="combo-card"><div class="combo-head"><b>' + esc(a) + '</b><span class="badge">Fallback</span></div>' +
      '<div class="flow">' + chain(ps) + "</div></div>").join("");
    const def = '<div class="combo-card"><div class="combo-head"><b>Default</b><span class="badge">Fallback</span></div>' +
      '<div class="flow">' + chain(cfg.order || []) + '</div><p class="hint">The fallback chain for models without an alias.</p></div>';
    $("combos-list").innerHTML = (cards + def) || '<p class="muted">no aliases configured</p>';
  }

  if (page === "quota") {
    const rows = modelUsage.models || [];
    const pools = {};
    for (const m of rows) {
      if (!m.pool) continue;
      if (!pools[m.pool]) pools[m.pool] = { name: m.pool, limit: m.limit, models: [], usedRange: 0, remaining: m.remaining };
      pools[m.pool].models.push(m.model);
      pools[m.pool].usedRange += m.tokens;
    }
    const list = Object.values(pools);
    $("quota-countdown").textContent = "Pools reset daily — " + fmtCountdown(modelUsage.reset_in_seconds) + " (server time).";
    $("quota-note").textContent = range === "today"
      ? "Used, remaining and the bar are all today's."
      : "Remaining and the bar are today's (pools reset daily); the Used column follows the selected range.";
    $("quota-list").innerHTML = list.length === 0
      ? '<tr><td colspan="5" class="muted">no token pools configured — add token_pools to meguri.yaml</td></tr>'
      : list.map((pl) => {
        const usedToday = pl.limit - (pl.remaining ?? 0);
        return '<tr><td data-label="Pool"><strong>' + esc(pl.name) + "</strong></td>" +
          '<td class="mono" data-label="Models">' + pl.models.map(esc).join(", ") + "</td>" +
          '<td data-label="Limit / day">' + fmt(pl.limit) + "</td>" +
          '<td data-label="Used">' + fmt(pl.usedRange) + (range === "today" ? "" : ' <span class="muted">(' + range + ")</span>") + "</td>" +
          '<td data-label="Remaining">' + segBar(usedToday, pl.limit, 10, true) + " " + fmt(pl.remaining) + " left</td></tr>";
      }).join("");
  }

  if (page === "requests") {
    $("logs").innerHTML = logs.length === 0
      ? '<tr><td colspan="6" class="muted">no requests yet</td></tr>'
      : logs.slice().reverse().map(logRow).join("");
  }

  if (page === "playground") {
    const opts = Object.keys(cfg.aliases || {}).map((a) =>
      '<option value="' + esc(a) + '">' + esc(a) + " (alias)</option>").join("") +
      providers.flatMap((p) => p.models).map((m) =>
        '<option value="' + esc(m) + '">' + esc(m) + "</option>").join("");
    if ($("playground-model").innerHTML !== opts) $("playground-model").innerHTML = opts;
  }

  if (page === "connect") {
    const base = endpointBase();
    const aliases = Object.keys(cfg.aliases || {});
    const model = aliases.includes("auto") ? "auto" : (aliases[0] || "auto");
    $("connect-claude").textContent =
      'export ANTHROPIC_BASE_URL="' + base + '/v1"\n' +
      'export ANTHROPIC_AUTH_TOKEN="meguri-local"\n' +
      'export ANTHROPIC_MODEL="' + model + '"\n' +
      "claude";
    $("connect-opencode").textContent = JSON.stringify({
      $schema: "https://opencode.ai/config.json",
      provider: {
        meguri: {
          npm: "@ai-sdk/openai-compatible",
          name: "Meguri",
          options: { baseURL: base + "/v1", apiKey: "meguri-local" },
          models: { [model]: { name: "Meguri (" + model + ")" } },
        },
      },
    }, null, 2);
    $("connect-curl").textContent =
      "curl " + base + "/v1/chat/completions \\\n" +
      "  -H 'Content-Type: application/json' \\\n" +
      "  -d '{\"model\": \"" + model + "\", \"messages\": [{\"role\": \"user\", \"content\": \"Hello!\"}]}'";
    const allModels = providers.flatMap((p) => p.models);
    $("connect-models").textContent = "Aliases: " + (aliases.join(", ") || "none") +
      " · Models: " + (allModels.slice(0, 8).join(", ") || "none") +
      (allModels.length > 8 ? " …" : "");
  }
}

async function refresh() {
  try {
    const [prov, use, useToday, mu, muToday, lg, c, oa, ml] = await Promise.all([
      api("/api/providers"),
      api("/api/usage?range=" + range),
      api("/api/usage"),
      api("/api/model-usage?range=" + range),
      api("/api/model-usage"),
      api("/api/logs"),
      api("/api/config"),
      api("/api/oauth").catch(() => []),
      api("/v1/models").catch(() => ({ data: [] })),
    ]);
    providers = prov || [];
    usage = use || {};
    usageToday = useToday || {};
    modelUsage = mu || { day: "", models: [], providers: [], cost: null, reset_in_seconds: 0 };
    modelUsageToday = muToday || { day: "", models: [], providers: [], cost: null, reset_in_seconds: 0 };
    logs = lg || [];
    cfg = c || { listen: "", order: [], aliases: {} };
    oauthState = oa || [];
    modelList = (ml && ml.data) || [];
    render();
  } catch (err) {
    $("status").textContent = "error: " + err.message;
  }
}

// statusLine renders one provider's honest status (v0.2.1): a provider
// with a rejected key says so instead of showing an empty model list,
// and a provider with no keys says it needs one.
function statusLine(p) {
  const err = p.discovery_error ? esc(String(p.discovery_error).slice(0, 80)) : "";
  switch (p.status) {
    case "ready": return '<div class="status-line ok">Ready</div>';
    case "no-key": return '<div class="status-line warn">No key yet — add a key to load models</div>';
    case "key-rejected": return '<div class="status-line err">Key rejected — check your key</div>';
    case "no-connection": return '<div class="status-line warn">Not connected — sign in to load models</div>';
    case "discovery-failed": return '<div class="status-line err">Discovery failed' + (err ? " — " + err : "") + "</div>";
    case "no-models": return '<div class="status-line warn">No models yet</div>';
    default: return "";
  }
}

// noModelsText explains an empty model list in plain words, from the
// provider's status, instead of a bare "no models".
function noModelsText(p) {
  switch (p.status) {
    case "no-key": return "No models — add a key first, then Meguri will discover them.";
    case "key-rejected": return "The key was rejected (401). Check the key and try again — the model list stays empty until discovery succeeds.";
    case "no-connection": return "Not connected — sign in with your account below to load models.";
    case "discovery-failed": return "Model discovery failed. The provider keeps its previous list, if any.";
    default: return "no models";
  }
}

// oauthFor returns the /api/oauth entry for a provider name.
function oauthFor(name) {
  return oauthState.find((x) => x.provider === name) || { provider: name, connections: [], round_robin: false, disabled_models: [] };
}

// oauthProviderFor maps a detail page to the OAuth provider whose
// connections it shows: the Anthropic page shows the Claude Code
// connections (one family), the others show their own.
function oauthProviderFor(name) {
  return name === "anthropic" ? "claude-code" : name;
}

// --- Copy buttons, range filter, provider cards, drawer ---
async function copyText(text, btn) {
  try {
    await navigator.clipboard.writeText(text);
  } catch (_) {
    const ta = document.createElement("textarea");
    ta.value = text;
    document.body.appendChild(ta);
    ta.select();
    try { document.execCommand("copy"); } catch (_) {}
    ta.remove();
  }
  if (btn) {
    const old = btn.textContent;
    btn.textContent = "Copied";
    setTimeout(() => { btn.textContent = old; }, 1200);
  }
}

document.addEventListener("click", async (e) => {
  const copyFor = e.target.closest("[data-copy-for]");
  if (copyFor) {
    const el = $(copyFor.dataset.copyFor);
    if (el) await copyText(el.textContent, copyFor);
    return;
  }
  const copyTextBtn = e.target.closest("[data-copy-text]");
  if (copyTextBtn) {
    await copyText(copyTextBtn.dataset.copyText, copyTextBtn);
    return;
  }
  const rb = e.target.closest(".range-btn");
  if (rb) {
    range = rb.dataset.range;
    await refresh();
    return;
  }
  const card = e.target.closest(".provider-card");
  if (card) {
    location.hash = "#/providers/" + encodeURIComponent(card.dataset.provider);
    return;
  }
  if (e.target.closest(".nav-item")) {
    document.body.classList.remove("nav-open");
  }
});

$("nav-toggle").addEventListener("click", () => document.body.classList.toggle("nav-open"));
$("nav-backdrop").addEventListener("click", () => document.body.classList.remove("nav-open"));

// --- API Keys grid + modal ---
let modalProvider = null;

$("key-grid").addEventListener("click", (e) => {
  const card = e.target.closest(".key-card");
  if (!card) return;
  openKeyModal(card.dataset.provider);
});

function openKeyModal(name) {
  modalProvider = name;
  const p = providers.find((x) => x.name === name);
  $("modal-tile").innerHTML = tileForProvider(name);
  $("modal-title").textContent = name;
  $("modal-sub").textContent = p ? p.type + " · " + p.keys + " key" + (p.keys === 1 ? "" : "s") : "";
  fillModalKeys();
  $("key-modal").hidden = false;
}

function fillModalKeys() {
  const p = providers.find((x) => x.name === modalProvider);
  $("modal-keys").innerHTML = (p ? p.key_previews : []).map((k) =>
    '<div class="modal-key-row"><span class="mono">' + esc(k.preview) + "</span>" +
    '<button type="button" class="danger" data-index="' + k.index + '">Remove</button></div>'
  ).join("") || '<p class="muted">no keys</p>';
}

function closeKeyModal() {
  modalProvider = null;
  $("key-modal").hidden = true;
}

$("modal-close").addEventListener("click", closeKeyModal);
$("key-modal").addEventListener("click", (e) => {
  if (e.target === $("key-modal")) closeKeyModal();
});
document.addEventListener("keydown", (e) => {
  if (e.key === "Escape" && modalProvider) closeKeyModal();
  if (e.key === "Escape" && oauthModalProvider) closeOAuthModal();
  if (e.key === "Escape") document.body.classList.remove("nav-open");
});

async function removeKey(provider, index) {
  if (!confirm("Remove this key?")) return;
  try {
    await api("/api/keys", {
      method: "DELETE",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ provider, index: parseInt(index, 10) }),
    });
    await refresh();
  } catch (err) {
    alert("remove key failed: " + err.message);
  }
}

$("modal-keys").addEventListener("click", async (e) => {
  const btn = e.target.closest("button[data-index]");
  if (!btn || !modalProvider) return;
  await removeKey(modalProvider, btn.dataset.index);
});

$("modal-add-key").addEventListener("submit", async (e) => {
  e.preventDefault();
  if (!modalProvider) return;
  try {
    await api("/api/keys", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ provider: modalProvider, key: $("modal-key-value").value }),
    });
    $("modal-key-value").value = "";
    await refresh();
  } catch (err) {
    alert("add key failed: " + err.message);
  }
});

// Provider detail page: keys add/remove (same endpoints as the modal).
$("detail-keys").addEventListener("click", async (e) => {
  const btn = e.target.closest("button[data-index]");
  if (!btn) return;
  const name = decodeURIComponent((location.hash.replace(/^#\/?/, "").split("/")[1] || ""));
  await removeKey(name, btn.dataset.index);
});

$("detail-add-key").addEventListener("submit", async (e) => {
  e.preventDefault();
  const name = decodeURIComponent((location.hash.replace(/^#\/?/, "").split("/")[1] || ""));
  try {
    await api("/api/keys", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ provider: name, key: $("detail-key-value").value }),
    });
    $("detail-key-value").value = "";
    await refresh();
  } catch (err) {
    alert("add key failed: " + err.message);
  }
});

// --- OAuth Connections modal (v0.2.1) ---
let oauthModalProvider = null;
let oauthModalAuthURL = "";
let oauthModalPoll = null;
let oauthModalConnCount = 0;

function openOAuthModal(name) {
  oauthModalProvider = name;
  oauthModalConnCount = (oauthFor(name).connections || []).length;
  const p = providers.find((x) => x.name === name);
  $("oauth-modal-tile").innerHTML = tileForProvider(name);
  $("oauth-modal-title").textContent = "Connect " + (name === "claude-code" ? "Claude Code" : "Gemini");
  $("oauth-modal-sub").textContent = name === "claude-code"
    ? "Sign in at claude.ai — your subscription models (cc/…) appear after you approve. Read the Risk Notice on the provider page first."
    : "Sign in with Google — the Developer API is used with your account. Needs oauth_client_id in meguri.yaml.";
  $("oauth-modal-body").innerHTML = '<p class="muted">Starting the login…</p>';
  $("oauth-modal").hidden = false;
  api("/api/oauth/start", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ provider: name }),
  }).then((out) => {
    oauthModalAuthURL = out.auth_url;
    $("oauth-modal-body").innerHTML =
      '<p><b>1.</b> Open this link in your browser and log in:</p>' +
      '<div class="code-block"><pre id="oauth-auth-url">' + esc(out.auth_url) + '</pre>' +
      '<button type="button" class="ghost copy-btn" data-oauth-copy>Copy</button></div>' +
      '<p><b>2.</b> Approve the login — you will come back to Meguri automatically.</p>' +
      '<p class="hint" id="oauth-waiting">Waiting for authorization…</p>' +
      '<h3 style="margin:18px 0 6px;font-size:14px">Or paste the callback URL</h3>' +
      '<p class="hint" style="margin:0 0 8px">If the browser does not return to Meguri by itself, copy the URL from its address bar after logging in and paste it here.</p>' +
      '<form id="oauth-paste-form"><input id="oauth-paste-value" type="text" placeholder="http://localhost:8080/callback?code=…&state=…" autocomplete="off" required>' +
      '<button type="submit">Connect</button></form>' +
      '<p class="hint err" id="oauth-error" hidden></p>';
    $("oauth-paste-form").addEventListener("submit", async (e) => {
      e.preventDefault();
      const errEl = $("oauth-error");
      try {
        await api("/api/oauth/exchange", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ callback_url: $("oauth-paste-value").value }),
        });
        closeOAuthModal();
        await refresh();
      } catch (err) {
        errEl.textContent = err.message;
        errEl.hidden = false;
      }
    });
    // Poll: when a new connection appears, the login finished.
    clearInterval(oauthModalPoll);
    oauthModalPoll = setInterval(async () => {
      try {
        const list = await api("/api/oauth");
        const entry = (list || []).find((x) => x.provider === name);
        const count = (entry && entry.connections || []).length;
        if (count > oauthModalConnCount) {
          closeOAuthModal();
          await refresh();
        }
      } catch (_) { /* keep waiting */ }
    }, 2000);
  }).catch((err) => {
    $("oauth-modal-body").innerHTML = '<p class="err">Could not start the login: ' + esc(err.message) + "</p>";
  });
}

function closeOAuthModal() {
  oauthModalProvider = null;
  oauthModalAuthURL = "";
  clearInterval(oauthModalPoll);
  oauthModalPoll = null;
  $("oauth-modal").hidden = true;
}

$("oauth-modal-close").addEventListener("click", closeOAuthModal);
$("oauth-modal").addEventListener("click", (e) => {
  if (e.target === $("oauth-modal")) closeOAuthModal();
});

async function disconnectOAuth(provider, account) {
  if (!confirm("Disconnect " + account + " from " + provider + "? Its tokens are deleted.")) return;
  try {
    await api("/api/oauth/disconnect", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ provider, account }),
    });
    await refresh();
  } catch (err) {
    alert("disconnect failed: " + err.message);
  }
}

document.addEventListener("click", async (e) => {
  const connectBtn = e.target.closest("[data-oauth-connect]");
  if (connectBtn) {
    openOAuthModal(connectBtn.dataset.provider);
    return;
  }
  const disconnectBtn = e.target.closest("[data-oauth-disconnect]");
  if (disconnectBtn) {
    await disconnectOAuth(disconnectBtn.dataset.provider, disconnectBtn.dataset.account);
    return;
  }
  const copyBtn = e.target.closest("[data-oauth-copy]");
  if (copyBtn) {
    await copyText(oauthModalAuthURL, copyBtn);
    return;
  }
});

document.addEventListener("change", async (e) => {
  const rr = e.target.closest("[data-oauth-rr]");
  if (rr) {
    try {
      await api("/api/oauth/round-robin", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ provider: rr.dataset.provider, enabled: rr.checked }),
      });
      await refresh();
    } catch (err) {
      alert("round-robin failed: " + err.message);
    }
    return;
  }
  const mt = e.target.closest("[data-oauth-model]");
  if (mt) {
    // Recompute the disabled list from the checkboxes on this page.
    const boxes = document.querySelectorAll('[data-oauth-model][data-provider="' + mt.dataset.provider + '"]');
    const disabled = [];
    boxes.forEach((b) => { if (!b.checked) disabled.push(b.dataset.model); });
    try {
      await api("/api/oauth/models", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ provider: mt.dataset.provider, disabled }),
      });
      await refresh();
    } catch (err) {
      alert("model toggle failed: " + err.message);
    }
  }
});

$("playground").addEventListener("submit", async (e) => {
  e.preventDefault();
  const out = $("playground-out");
  const btn = $("playground-send");
  const meta = $("playground-meta");
  const model = $("playground-model").value;
  const prompt = $("playground-prompt").value;
  btn.disabled = true;
  out.textContent = "Thinking…";
  meta.textContent = "";
  const started = Date.now();
  try {
    const res = await api("/v1/chat/completions", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ model, messages: [{ role: "user", content: prompt }] }),
    });
    const text = res.choices?.[0]?.message?.content ?? JSON.stringify(res, null, 2);
    out.textContent = text;
    const tok = res.usage ? (res.usage.total_tokens ?? "") : "";
    meta.textContent = "model: " + (res.model || model) + " · " +
      (Date.now() - started) + " ms" + (tok !== "" ? " · " + tok + " tokens" : "");
    await refresh();
  } catch (err) {
    out.textContent = "Request failed: " + err.message;
    meta.textContent = "model: " + model + " · " + (Date.now() - started) + " ms";
  } finally {
    btn.disabled = false;
  }
});

// Quota auto-refresh toggle: off pauses the live updates while the
// Quota page is open (the global 5s refresh keeps running elsewhere).
$("quota-auto").addEventListener("change", (e) => { quotaAuto = e.target.checked; });

// Sidebar collapse, persisted locally (desktop only; phones use the drawer).
$("toggle").addEventListener("click", () => {
  document.body.classList.toggle("collapsed");
  try { localStorage.setItem("meguri-sidebar", document.body.classList.contains("collapsed") ? "collapsed" : ""); } catch (_) {}
});
try {
  if (localStorage.getItem("meguri-sidebar") === "collapsed") document.body.classList.add("collapsed");
} catch (_) {}

window.addEventListener("hashchange", () => {
  document.body.classList.remove("nav-open");
  closeKeyModal();
  closeOAuthModal();
  render();
});
loadIcons();
refresh();
setInterval(() => {
  if (currentPage === "quota" && !quotaAuto) return;
  refresh();
}, 5000);
