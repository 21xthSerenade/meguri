// Meguri dashboard — vanilla JS, no dependencies.
//
// One page per feature, hash-routed (#/overview, #/providers, #/models,
// #/keys, #/routing, #/requests, #/playground). Data is refreshed from the
// API every 5s; only the visible page is re-rendered.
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
  routing: "Routing",
  requests: "Requests",
  playground: "Playground",
};

let providers = [];
let usage = {};
let modelUsage = { day: "", models: [], providers: [] };
let logs = [];
let cfg = { order: [], aliases: {} };

function route() {
  const name = (location.hash.replace(/^#\/?/, "") || "overview").split("/")[0];
  const page = ROUTES[name] ? name : "overview";
  document.querySelectorAll(".page").forEach((el) => el.classList.remove("active"));
  $("page-" + page).classList.add("active");
  document.querySelectorAll(".nav-item").forEach((el) =>
    el.classList.toggle("active", el.dataset.route === page));
  $("page-title").textContent = ROUTES[page];
  return page;
}

function fmt(n) {
  return (n ?? 0).toLocaleString();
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

// tileColor picks a stable background for a provider's monogram tile
// from its name — our own simple letter tiles, never a trademark logo.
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

function logRow(l) {
  return "<tr><td class=\"mono\">" + esc(new Date(l.Time).toLocaleTimeString()) + "</td>" +
    "<td>" + esc(l.Provider) + "</td><td class=\"mono\">" + esc(l.Model) + "</td>" +
    "<td class=\"" + (l.Status === "ok" ? "ok" : "err") + "\">" + esc(l.Status) +
    (l.StatusCode ? " " + l.StatusCode : "") + "</td>" +
    "<td>" + l.LatencyMs + " ms</td><td class=\"muted mono\">" + esc(l.Error || "") + "</td></tr>";
}

function render() {
  const page = route();

  $("status").textContent = "listening on " + (cfg.listen || "…") + " · " + providers.length + " providers";
  $("listen-pill").textContent = cfg.listen || "";

  const total = Object.values(usage).reduce((acc, u) => ({
    requests: acc.requests + (u.requests || 0),
    errors: acc.errors + (u.errors || 0),
    tokens: acc.tokens + (u.tokens || 0),
  }), { requests: 0, errors: 0, tokens: 0 });

  if (page === "overview") {
    $("stat-providers").textContent = providers.length;
    $("stat-providers-sub").textContent = providers.map((p) => p.name).join(", ") || "none configured";
    $("stat-requests").textContent = total.requests;
    $("stat-errors").textContent = total.errors;
    $("stat-tokens").textContent = total.tokens.toLocaleString();
    const provRows = (modelUsage.providers || []).length ? modelUsage.providers :
      providers.map((p) => ({ name: p.name, ...(usage[p.name] || { requests: 0, errors: 0, tokens: 0 }), remaining: null }));
    $("overview-providers").innerHTML = provRows.map((p) =>
      "<tr><td><strong>" + esc(p.name) + "</strong></td>" +
      "<td>" + p.requests + "</td><td>" + p.errors + "</td><td>" + fmt(p.tokens) + "</td>" +
      "<td>" + (p.remaining == null ? '<span class="muted">—</span>' : fmt(p.remaining)) + "</td></tr>"
    ).join("") || '<tr><td colspan="5" class="muted">no providers configured</td></tr>';
    const usedModels = (modelUsage.models || []).filter((m) => m.requests > 0)
      .sort((a, b) => (b.tokens || 0) - (a.tokens || 0));
    $("overview-models").innerHTML = usedModels.length === 0
      ? '<tr><td colspan="5" class="muted">no requests yet today</td></tr>'
      : usedModels.map((m) =>
        "<tr><td class=\"mono\">" + esc(m.model) + "</td><td>" + esc(m.provider) + "</td>" +
        "<td>" + m.requests + "</td><td>" + fmt(m.tokens) + "</td><td>" +
        (m.limit == null ? '<span class="muted">no limit set</span>' :
          segBar(m.tokens, m.limit, 10, true) + " " + fmt(m.remaining) + " left") + "</td></tr>"
      ).join("");
    const latest = logs.slice(-5).reverse();
    $("overview-logs").innerHTML = latest.length === 0
      ? '<tr><td colspan="6" class="muted">no requests yet</td></tr>'
      : latest.map(logRow).join("");
  }

  if (page === "providers") {
    $("providers").innerHTML = providers.map((p) => {
      const u = usage[p.name] || { requests: 0, errors: 0, tokens: 0 };
      return "<tr><td><strong>" + esc(p.name) + "</strong></td><td>" + esc(p.type) + "</td>" +
        "<td>" + p.models.length + " model" + (p.models.length === 1 ? "" : "s") + "</td>" +
        "<td>" + p.keys + "</td>" +
        "<td>" + u.requests + " req · " + u.errors + " err · " + fmt(u.tokens) + " tok</td></tr>";
    }).join("") || '<tr><td colspan="5" class="muted">no providers configured</td></tr>';
  }

  if (page === "models") {
    const rows = modelUsage.models || [];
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
          return '<div class="model-card"><div class="model-left">' + tile(m.provider) +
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
      tile(p.name) + "<b>" + esc(p.name) + "</b><span class=\"key-sub\">" + p.keys + " key" +
      (p.keys === 1 ? "" : "s") + " · " + esc(p.type) + "</span></button>"
    ).join("") || '<p class="muted">no providers configured</p>';
    if (modalProvider) fillModalKeys();
  }

  if (page === "routing") {
    $("aliases").innerHTML = Object.entries(cfg.aliases || {}).map(([a, ps]) =>
      '<dl class="kv"><dt>' + esc(a) + '</dt><dd><span class="flow">' +
      ps.map((p) => '<span class="step">' + esc(p) + "</span>").join('<span class="arrow">→</span>') +
      "</span></dd></dl>").join("") || '<p class="muted">no aliases configured</p>';
    $("order").innerHTML = (cfg.order || []).map((p) => '<span class="step">' + esc(p) + "</span>")
      .join('<span class="arrow">→</span>') || '<span class="muted">no order configured</span>';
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
}

async function refresh() {
  try {
    const [prov, use, mu, lg, c] = await Promise.all([
      api("/api/providers"), api("/api/usage"), api("/api/model-usage"), api("/api/logs"), api("/api/config"),
    ]);
    providers = prov || [];
    usage = use || {};
    modelUsage = mu || { day: "", models: [], providers: [] };
    logs = lg || [];
    cfg = c || { order: [], aliases: {} };
    render();
  } catch (err) {
    $("status").textContent = "error: " + err.message;
  }
}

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
  $("modal-tile").innerHTML = tile(name);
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
});

$("modal-keys").addEventListener("click", async (e) => {
  const btn = e.target.closest("button[data-index]");
  if (!btn || !modalProvider) return;
  if (!confirm("Remove this key?")) return;
  try {
    await api("/api/keys", {
      method: "DELETE",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ provider: modalProvider, index: parseInt(btn.dataset.index, 10) }),
    });
    await refresh();
  } catch (err) {
    alert("remove key failed: " + err.message);
  }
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

// Sidebar collapse, persisted locally.
$("toggle").addEventListener("click", () => {
  document.body.classList.toggle("collapsed");
  try { localStorage.setItem("meguri-sidebar", document.body.classList.contains("collapsed") ? "collapsed" : ""); } catch (_) {}
});
try {
  if (localStorage.getItem("meguri-sidebar") === "collapsed") document.body.classList.add("collapsed");
} catch (_) {}

window.addEventListener("hashchange", render);
refresh();
setInterval(refresh, 5000);
