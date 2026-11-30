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
    $("overview-providers").innerHTML = providers.map((p) => {
      const u = usage[p.name] || { requests: 0, errors: 0, tokens: 0 };
      return "<tr><td><strong>" + esc(p.name) + "</strong></td>" +
        "<td>" + p.models.map((m) => '<span class="tag">' + esc(m) + "</span>").join("") + "</td>" +
        "<td>" + p.keys + "</td><td>" + u.requests + "</td><td>" + u.errors + "</td><td>" + u.tokens + "</td></tr>";
    }).join("") || '<tr><td colspan="6" class="muted">no providers configured</td></tr>';
    const latest = logs.slice(-5).reverse();
    $("overview-logs").innerHTML = latest.length === 0
      ? '<tr><td colspan="6" class="muted">no requests yet</td></tr>'
      : latest.map(logRow).join("");
  }

  if (page === "providers") {
    $("providers").innerHTML = providers.map((p) => {
      const u = usage[p.name] || { requests: 0, errors: 0, tokens: 0 };
      return "<tr><td><strong>" + esc(p.name) + "</strong></td><td>" + esc(p.type) + "</td>" +
        "<td>" + p.models.map((m) => '<span class="tag">' + esc(m) + "</span>").join("") + "</td>" +
        "<td>" + p.keys + "</td>" +
        "<td>" + u.requests + " req · " + u.errors + " err · " + u.tokens + " tok</td></tr>";
    }).join("") || '<tr><td colspan="5" class="muted">no providers configured</td></tr>';
  }

  if (page === "models") {
    $("models-list").innerHTML = providers.map((p) =>
      '<div class="panel"><h2>' + esc(p.name) + '</h2><p class="desc">' + esc(p.type) +
      ' · ' + p.keys + ' key(s)</p><p>' +
      p.models.map((m) => '<span class="tag">' + esc(m) + "</span>").join("") + "</p></div>"
    ).join("") || '<div class="panel"><p class="muted">no models configured</p></div>';
  }

  if (page === "keys") {
    const opts = providers.map((p) => '<option value="' + esc(p.name) + '">' + esc(p.name) + "</option>").join("");
    $("key-provider").innerHTML = opts;
    $("remove-provider").innerHTML = opts;
    fillRemoveKeys();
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
    const [prov, use, lg, c] = await Promise.all([
      api("/api/providers"), api("/api/usage"), api("/api/logs"), api("/api/config"),
    ]);
    providers = prov || [];
    usage = use || {};
    logs = lg || [];
    cfg = c || { order: [], aliases: {} };
    render();
  } catch (err) {
    $("status").textContent = "error: " + err.message;
  }
}

function fillRemoveKeys() {
  const name = $("remove-provider").value;
  const p = providers.find((x) => x.name === name);
  $("remove-key-select").innerHTML = (p ? p.key_previews : []).map((k) =>
    '<option value="' + k.index + '">' + esc(k.preview) + "</option>").join("");
}

$("remove-provider").addEventListener("change", fillRemoveKeys);

$("add-key").addEventListener("submit", async (e) => {
  e.preventDefault();
  try {
    await api("/api/keys", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ provider: $("key-provider").value, key: $("key-value").value }),
    });
    $("key-value").value = "";
    await refresh();
  } catch (err) {
    alert("add key failed: " + err.message);
  }
});

$("remove-key").addEventListener("submit", async (e) => {
  e.preventDefault();
  if (!confirm("Remove this key?")) return;
  try {
    await api("/api/keys", {
      method: "DELETE",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ provider: $("remove-provider").value, index: parseInt($("remove-key-select").value, 10) }),
    });
    await refresh();
  } catch (err) {
    alert("remove key failed: " + err.message);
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
