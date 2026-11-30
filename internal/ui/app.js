// Meguri dashboard — vanilla JS, no dependencies.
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

let providers = [];

async function refresh() {
  try {
    const [prov, usage, logs, cfg] = await Promise.all([
      api("/api/providers"), api("/api/usage"), api("/api/logs"), api("/api/config"),
    ]);
    providers = prov;
    $("status").textContent = "listening on " + esc(cfg.listen) + " · " + prov.length + " providers";

    $("providers").innerHTML = prov.map((p) => {
      const u = usage[p.name] || { requests: 0, errors: 0, tokens: 0 };
      return "<tr><td><strong>" + esc(p.name) + "</strong></td><td>" + esc(p.type) + "</td>" +
        "<td>" + p.models.map((m) => '<span class="tag">' + esc(m) + "</span>").join("") + "</td>" +
        "<td>" + p.keys + "</td>" +
        "<td>" + u.requests + " req · " + u.errors + " err · " + u.tokens + " tok</td></tr>";
    }).join("");

    const opts = prov.map((p) => '<option value="' + esc(p.name) + '">' + esc(p.name) + "</option>").join("");
    $("key-provider").innerHTML = opts;
    $("remove-provider").innerHTML = opts;
    fillRemoveKeys();

    $("aliases").textContent = "order: " + cfg.order.join(" → ") + "\n" +
      Object.entries(cfg.aliases || {}).map(([a, ps]) => a + ": " + ps.join(", ")).join("\n");

    $("logs").innerHTML = logs.length === 0
      ? '<tr><td colspan="6" class="muted">no requests yet</td></tr>'
      : logs.slice().reverse().map((l) => "<tr><td class=\"mono\">" + esc(new Date(l.Time).toLocaleTimeString()) + "</td>" +
        "<td>" + esc(l.Provider) + "</td><td class=\"mono\">" + esc(l.Model) + "</td>" +
        "<td class=\"" + (l.Status === "ok" ? "ok" : "err") + "\">" + esc(l.Status) +
        (l.StatusCode ? " " + l.StatusCode : "") + "</td>" +
        "<td>" + l.LatencyMs + " ms</td><td class=\"muted mono\">" + esc(l.Error || "") + "</td></tr>").join("");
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

refresh();
setInterval(refresh, 5000);
