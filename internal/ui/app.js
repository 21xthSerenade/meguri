/* Meguri v0.3.0 UI — vanilla JS, no dependencies.
   Chat-first SPA over the Core /api/v3 dashboard API and /v1 chat API.
   Chats live on the server (/api/v3/chats, SQLite) in this slice;
   browser localStorage keeps only an offline draft copy
   (meguri.chats.draft.v1), labelled as such, plus the active chat id
   and UI prefs. Incognito chats live in memory only and are never
   sent to the server. Accounts, quota, budget, pricing and models
   come from the server. Nothing is faked: a feature with no backend
   renders disabled with an honest note, never as working. */
(function () {
  "use strict";
  var $ = function (id) { return document.getElementById(id); };
  var t = window.MEGURI_T;
  var esc = function (s) {
    return String(s == null ? "" : s).replace(/[&<>"']/g, function (c) {
      return { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c];
    });
  };
  var LS = {
    get: function (k, d) { try { var v = localStorage.getItem(k); return v == null ? d : JSON.parse(v); } catch (e) { return d; } },
    set: function (k, v) { try { localStorage.setItem(k, JSON.stringify(v)); } catch (e) { /* storage full/blocked: prefs just don't persist */ } }
  };

  /* ---------------- state ---------------- */
  var S = {
    lang: LS.get("meguri.lang", "en"),
    theme: LS.get("meguri.theme", "system"),       // sakura | yozakura | system | custom:<name>
    palette: LS.get("meguri.palette", null),       // hex accent or null = theme default
    glass: LS.get("meguri.glass", false),
    rail: LS.get("meguri.sidebar.rail", null), // null = default: collapsed rail on desktop
    sideSearch: "", folders: LS.get("meguri.folders.v1", []),
    folderOpen: LS.get("meguri.folders.open.v1", {}),
    showChips: LS.get("meguri.chips", true),
    chatVoice: LS.get("meguri.chatVoice", "sakura"),
    customThemes: LS.get("meguri.themes.custom.v1", []),
    model: LS.get("meguri.model", "auto"),
    apiMode: LS.get("meguri.apiMode", "chat"),     // chat | responses
    // Draft copy only (see saveChats): the server is the source of
    // truth; this is what the UI shows before / while the server
    // list loads, and when the server is unreachable.
    chats: LS.get("meguri.chats.draft.v1", []),
    activeChatId: LS.get("meguri.activeChat", null),
    health: null, providers: [], providerCount: null, accounts: [], quota: null, budget: null,
    pricing: {}, rotation: null, combos: [], models: [], integrations: null,
    view: "chat", page: null, pageArg: null,
    provFilter: "all", provQuery: "", modelQuery: "",
    chatSearch: "", pinnedOnly: false,
    mem: { q: "", kind: "all", list: [], events: [], runs: [], settings: null, lastRun: null, keeperMode: "rules", error: "", eventsError: "", runsError: "", settingsError: "", editId: null, loading: false },
    sending: false, loaded: false, loadError: false,
    chatsFromDraft: false, // true when /api/v3/chats failed and the draft copy is shown
    pendingAttachments: [], // {id, filename, mime, size} uploaded for the next send
    compare: { prompt: "", models: ["", "", ""], results: null, running: false, error: "" },
    lastAcctTest: null, lastProvTest: null, lastTokenSaver: null,
    // Local auth (Auth/Sync slice): status from /api/v3/auth/status,
    // gate view while no session, live pairing token in Settings.
    auth: null, gateVisible: false, gateView: "login", gateSeed: null,
    gateSyncTab: "qr", pair: null, pairTimer: null, accountMe: null
  };
  window.MEGURI_LANG = S.lang;
  document.documentElement.lang = S.lang;

  /* ---------------- API client ---------------- */
  function api(path, opts) {
    return fetch(path, opts).then(function (res) {
      return res.json().catch(function () { return {}; }).then(function (body) {
        if (!res.ok) {
          // A lost/expired session closes the dashboard: show the
          // login gate instead of leaving empty lists behind.
          if (res.status === 401 && body && body.error && body.error.code === "auth_required" && !S.gateVisible) {
            showAuthGate("login");
          }
          var err = new Error((body && body.error && body.error.message) || res.statusText);
          err.code = body && body.error && body.error.code;
          err.status = res.status;
          throw err;
        }
        return body;
      });
    });
  }
  function apiPost(path, data) {
    return api(path, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(data || {}) });
  }
  function refreshAll() {
    return Promise.all([
      api("/api/v3/health").then(function (r) { S.health = r; }).catch(function () { S.health = null; }),
      api("/api/v3/providers").then(function (r) { S.providers = r.providers || []; S.providerCount = r.count || null; }).catch(function () { S.providers = []; S.providerCount = null; }),
      api("/api/v3/accounts").then(function (r) { S.accounts = r.accounts || []; }).catch(function () { S.accounts = []; }),
      api("/api/v3/quota").then(function (r) { S.quota = r; }).catch(function () { S.quota = null; }),
      api("/api/v3/budget").then(function (r) { S.budget = r; }).catch(function () { S.budget = null; }),
      api("/api/v3/pricing").then(function (r) {
        S.pricing = {};
        (r.providers || []).forEach(function (p) { S.pricing[p.provider_id] = p.models || {}; });
      }).catch(function () { S.pricing = {}; }),
      api("/api/v3/rotation").then(function (r) { S.rotation = r; }).catch(function () { S.rotation = null; }),
      api("/api/v3/combos").then(function (r) { S.combos = r.combos || []; }).catch(function () { S.combos = []; }),
      api("/v1/models").then(function (r) { S.models = r.data || []; }).catch(function () { S.models = []; }),
      // Chats come from the server; on failure the draft copy already
      // in S.chats stays, flagged so the sidebar says so.
      api("/api/v3/chats").then(function (r) {
        S.chatsFromDraft = false;
        var server = (r.chats || []).map(function (c) {
          return { id: c.id, title: c.title || "", folder: c.folder || "", model: c.model || "", agentMode: c.agent_mode || "auto", systemPrompt: c.system_prompt || "", templateName: c.template_name || "", incognito: false, messages: [], created: Date.parse(c.created_at) || Date.now(), updated: Date.parse(c.updated_at) || Date.parse(c.created_at) || Date.now(), _server: true, _loaded: false };
        });
        var byId = {};
        server.forEach(function (c) { byId[c.id] = true; });
        // Keep what the server does not have: incognito chats (memory
        // only) and drafts created while offline, still unsynced.
        // They stay first: they are the user's current work.
        var kept = S.chats.filter(function (c) { return c.incognito || !byId[c.id]; });
        S.chats = kept.concat(server);
        if (!S.activeChatId && S.chats.length) S.activeChatId = S.chats[0].id;
        if (S.activeChatId && !S.chats.some(function (c) { return c.id === S.activeChatId; })) S.activeChatId = S.chats.length ? S.chats[0].id : null;
        saveChats();
      }).catch(function () { S.chatsFromDraft = true; }),
      api("/api/v3/agent/integrations").then(function (r) { S.integrations = r; }).catch(function () { S.integrations = null; }),
      api("/api/v3/auth/status").then(function (st) { S.auth = st; renderSideFoot(); }).catch(function () {})
    ]);
  }
  function refreshLive() {
    return Promise.all([
      api("/api/v3/quota").then(function (r) { S.quota = r; }).catch(function () {}),
      api("/api/v3/budget").then(function (r) { S.budget = r; }).catch(function () {}),
      api("/v1/models").then(function (r) { S.models = r.data || []; }).catch(function () {})
    ]).then(function () { renderTopbar(); if (S.view === "page") renderPage(); });
  }

  /* ---------------- money: ONE nominal, converted to the active language currency ---------------- */
  function fx() { return (S.budget && S.budget.fx) || null; }
  function money(usd) {
    if (usd == null || isNaN(usd)) return t("priceUnknown");
    var cur = window.MEGURI_CURRENCY[S.lang] || "USD";
    var loc = window.MEGURI_LOCALES[S.lang] || "en-US";
    var val = usd, rate = fx();
    // Never silently fall back to USD for ID/JA users: without a live
    // rate the amount cannot be shown in their currency, so show an
    // explicit unknown-rate marker instead of a wrong-currency number.
    if (cur === "IDR" && rate && rate.usd_idr) val = usd * rate.usd_idr;
    else if (cur === "JPY" && rate && rate.usd_jpy) val = usd * rate.usd_jpy;
    else if (cur !== "USD") return t("fxRateUnknown");
    try {
      return new Intl.NumberFormat(loc, { style: "currency", currency: cur, maximumFractionDigits: cur === "IDR" || cur === "JPY" ? 0 : 2 }).format(val);
    } catch (e) { return t("fxRateUnknown"); }
  }
  function fmtNum(n) {
    try { return new Intl.NumberFormat(window.MEGURI_LOCALES[S.lang] || "en-US").format(n); }
    catch (e) { return String(n); }
  }
  function fmtDate(d) {
    if (!d) return "—";
    try { return new Date(d).toLocaleString(window.MEGURI_LOCALES[S.lang] || "en-US"); }
    catch (e) { return String(d); }
  }
  function priceOf(providerId, modelId) {
    var p = (S.pricing[providerId] || {})[modelId];
    if (!p || !p.known) return null;
    return p;
  }
  function priceText(providerId, modelId) {
    var p = priceOf(providerId, modelId);
    if (!p) return t("priceUnknown");
    var inp = p.input_per_1m, out = p.output_per_1m;
    if (inp == null || out == null) return t("priceUnknown");
    return t("pricePer1M", { p: money(inp) + " in · " + money(out) + " out" });
  }

  /* ---------------- themes ---------------- */
  var PALETTES = [
    { id: "sakura", color: "#b8326a" }, { id: "matcha", color: "#4a7c59" },
    { id: "sora", color: "#2f6fb2" }, { id: "fuji", color: "#7c5cbf" },
    { id: "yuzu", color: "#a87400" }
  ];
  var BUILTIN_THEMES = {
    sakura: { bg: "#fff8f6", surface: "#ffffff", accent: "#b8326a", text: "#331c26" },
    yozakura: { bg: "#17101a", surface: "#221826", accent: "#ff8fb3", text: "#f7e8ee" }
  };
  function hexToRgba(hex, a) {
    var m = /^#?([0-9a-f]{6})$/i.exec(hex || "");
    if (!m) return "rgba(184,50,106," + a + ")";
    var n = parseInt(m[1], 16);
    return "rgba(" + ((n >> 16) & 255) + "," + ((n >> 8) & 255) + "," + (n & 255) + "," + a + ")";
  }
  function effectiveTheme() {
    if (S.theme === "system") {
      return window.matchMedia("(prefers-color-scheme: dark)").matches ? "yozakura" : "sakura";
    }
    if (S.theme.indexOf("custom:") === 0) {
      var name = S.theme.slice(7);
      var th = null;
      S.customThemes.forEach(function (x) { if (x.name === name) th = x; });
      if (!th) return "sakura";
      // Paired light/dark variants: the dark variant is actually used
      // when the system is dark, the light variant otherwise. The
      // theme's "base" only decides which variant the builder edits
      // first, not which one is applied.
      var dark = window.matchMedia("(prefers-color-scheme: dark)").matches;
      return dark ? "yozakura" : "sakura";
    }
    return S.theme;
  }
  function applyTheme() {
    var root = document.documentElement;
    var eff = effectiveTheme();
    root.setAttribute("data-theme", eff);
    var vars = null;
    if (S.theme.indexOf("custom:") === 0) {
      var name = S.theme.slice(7);
      S.customThemes.forEach(function (x) { if (x.name === name) vars = x; });
    }
    ["--mg-bg", "--mg-surface", "--mg-accent", "--mg-text"].forEach(function (v) { root.style.removeProperty(v); });
    ["--bg", "--surface", "--accent", "--accent-soft", "--accent-text", "--text"].forEach(function (v) { root.style.removeProperty(v); });
    if (vars) {
      var v = eff === "yozakura" ? vars.dark : vars.light;
      root.style.setProperty("--bg", v.bg);
      root.style.setProperty("--surface", v.surface);
      root.style.setProperty("--accent", v.accent);
      root.style.setProperty("--accent-soft", hexToRgba(v.accent, 0.12));
      root.style.setProperty("--text", v.text);
      root.style.setProperty("--accent-text", eff === "yozakura" ? "#2b0a1a" : "#ffffff");
    } else if (S.palette) {
      root.style.setProperty("--accent", S.palette);
      root.style.setProperty("--accent-soft", hexToRgba(S.palette, 0.12));
      root.style.setProperty("--accent-text", eff === "yozakura" ? "#2b0a1a" : "#ffffff");
    }
    var bgEl = $("customBg");
    if (bgEl) {
      var bgImg = (vars && vars.bgImage) || null;
      bgEl.style.backgroundImage = bgImg ? "url(" + JSON.stringify(bgImg).replace(/"/g, "") + ")" : "";
      bgEl.hidden = !bgImg;
    }
    document.body.classList.toggle("glass", !!S.glass);
    document.querySelectorAll("[data-logo-light]").forEach(function (img) {
      img.src = eff === "yozakura" ? img.getAttribute("data-logo-dark") : img.getAttribute("data-logo-light");
    });
    LS.set("meguri.theme", S.theme); LS.set("meguri.palette", S.palette); LS.set("meguri.glass", S.glass);
  }
  function setLang(lang) {
    if (!window.MEGURI_STR[lang]) lang = "en";
    S.lang = lang; window.MEGURI_LANG = lang;
    document.documentElement.lang = lang;
    LS.set("meguri.lang", lang);
    renderChrome(); renderView();
    if (S.gateVisible) renderAuthGate();
  }
  function cycleLang() {
    var order = ["en", "id", "ja"];
    setLang(order[(order.indexOf(S.lang) + 1) % order.length]);
    toast({ en: "Language: English", id: "Bahasa: Indonesia", ja: "言語：日本語" }[S.lang]);
  }
  function cycleTheme() {
    var order = ["sakura", "yozakura", "system"];
    var next = order[(order.indexOf(S.theme) + 1) % order.length];
    S.theme = next; applyTheme(); renderChrome(); if (S.view === "page") renderPage();
    if (S.gateVisible) renderAuthGate();
  }

  /* ---------------- helpers ---------------- */
  function toast(msg) {
    var el = $("toast"); el.textContent = msg; el.hidden = false;
    clearTimeout(toast._t); toast._t = setTimeout(function () { el.hidden = true; }, 2600);
  }
  function uid(prefix) { return prefix + Date.now().toString(36) + Math.floor(Math.random() * 1296).toString(36); }
  function providerById(id) {
    var found = null;
    S.providers.forEach(function (p) { if (p.id === id) found = p; });
    return found;
  }
  function accountsFor(providerId) { return S.accounts.filter(function (a) { return a.provider_id === providerId; }); }
  // providerCount is the mockup count (65) from the API, not the
  // registry length (67: anthropic + custom are extra, not mockup
  // tiles). Falls back to the list length when the API is old.
  function providerCount() { return (S.providerCount && S.providerCount.mockup) || S.providers.length; }
  function quotaFor(accountId) {
    if (!S.quota) return null;
    var found = null;
    (S.quota.accounts || []).forEach(function (q) { if (q.account_id === accountId) found = q; });
    return found;
  }
  function modelProvider(modelId) {
    var found = null;
    S.models.forEach(function (m) { if (m.id === modelId) found = m; });
    return found ? found.owned_by : null;
  }
  function modelInfo(modelId) {
    var found = null;
    S.models.forEach(function (m) { if (m.id === modelId) found = m; });
    return found;
  }
  function logoHtml(providerId, cls) {
    var has = ["ai21", "aleph", "amazonq", "anthropic", "antigravity", "anyscale", "aya", "azure", "bedrock", "blackbox", "cerebras", "claudecode", "cloudflare", "codeium", "cody", "cohere", "commandr", "cursor", "dashscope", "deepinfra", "deepseek", "doubao", "elevenlabs", "ernie", "falcon", "fireworks", "gemini", "gemma", "githubmodels", "glm", "grok", "groq", "huggingface", "hunyuan", "hyperbolic", "jetbrains", "kilo", "kimi", "lepton", "llama", "metaai", "midjourney", "minimax", "mistral", "mixtral", "muse", "novita", "nvidia", "octoai", "ollama", "openai", "openrouter", "perplexity", "phi", "qwen", "replicate", "runway", "sambanova", "solar", "stability", "stepfun", "tabnine", "together", "vertex", "windsurf", "yi"].indexOf(providerId) >= 0;
    var c = "logo-tile" + (cls ? " " + cls : "");
    if (has) return '<span class="' + c + '"><img src="icons/' + providerId + '.svg" alt="" loading="lazy"></span>';
    var p = providerById(providerId);
    var initial = esc(((p && p.name) || providerId || "?").trim().charAt(0).toUpperCase());
    return '<span class="' + c + '"><span class="init">' + initial + "</span></span>";
  }
  function healthPill(p) {
    var h = p.health || "not_connected";
    var map = { ready: ["ok", t("healthReady")], no_key: ["mut", t("healthNoKey")], key_rejected: ["bad", t("healthRejected")], not_connected: ["mut", t("healthNotConnected")], disabled: ["mut", t("healthDisabled")] };
    var m = map[h] || ["mut", h];
    return '<span class="pill ' + m[0] + '">' + esc(m[1]) + "</span>";
  }
  function tierPill(tier) {
    // Mockup: tier is a plain grey pill, not a coloured one.
    return '<span class="pill tier">' + esc(tier || "?") + "</span>";
  }
  function download(filename, text, mime) {
    var blob = new Blob([text], { type: mime || "text/plain" });
    var a = document.createElement("a");
    a.href = URL.createObjectURL(blob); a.download = filename; a.click();
    setTimeout(function () { URL.revokeObjectURL(a.href); }, 1000);
  }

  /* ---------------- chats (server is the source of truth) ---------------- */
  // Mockup: no per-chat model — the model comes from the global topbar
  // picker only. (The "Model for this chat" bar was removed 2026-12-10.)
  function patchChat(chat, patch) {
    if (!chat || chat.incognito || !chat._server) return Promise.resolve(chat);
    return api("/api/v3/chats/" + encodeURIComponent(chat.id), { method: "PATCH", headers: { "Content-Type": "application/json" }, body: JSON.stringify(patch) }).then(function () { return chat; });
  }
  function activeChat() {
    var found = null;
    S.chats.forEach(function (c) { if (c.id === S.activeChatId) found = c; });
    return found;
  }
  // saveChats writes the OFFLINE DRAFT CACHE only (key labelled
  // draft): the server owns saved chats. Incognito chats never
  // leave memory, so they are excluded here too.
  function saveChats() {
    var draft = S.chats.filter(function (c) { return !c.incognito; });
    LS.set("meguri.chats.draft.v1", draft);
    LS.set("meguri.activeChat", S.activeChatId);
  }
  function newChat(isTask, incognito) {
    var c = { id: uid("chat-"), title: "", task: !!isTask, messages: [], created: Date.now(), updated: Date.now(), agentMode: "auto", systemPrompt: "", templateName: "", incognito: !!incognito, _server: false, _loaded: true };
    S.chats.unshift(c); S.activeChatId = c.id; saveChats();
    showView("chat"); renderAll();
    if (!incognito) syncChatToServer(c);
    return c;
  }
  // syncChatToServer creates the chat on the server (client-generated
  // id, so the local and server rows are the same chat). Concurrent
  // syncs share one in-flight request; a POST that loses a race with
  // an earlier create is healed by re-reading the chat.
  function syncChatToServer(chat) {
    if (chat.incognito || chat._server) return Promise.resolve(chat);
    if (chat._syncing) return chat._syncing;
    var model = (S.model && S.model !== "auto" && S.model !== "fast" && S.model !== "smart") ? S.model : "";
    chat._syncing = apiPost("/api/v3/chats", { id: chat.id, title: chat.title || "", folder: chat.folder || "", model: model, agent_mode: chat.agentMode || "auto", system_prompt: chat.systemPrompt || "", template_name: chat.templateName || "" }).then(function (saved) {
      chat._server = true; chat.title = saved.title || chat.title; chat._syncing = null;
      saveChats(); renderSidebar();
      return chat;
    }).catch(function (err) {
      return api("/api/v3/chats/" + encodeURIComponent(chat.id)).then(function (saved) {
        chat._server = true; chat.title = saved.title || chat.title; chat._syncing = null;
        saveChats(); renderSidebar();
        return chat;
      }).catch(function () {
        chat._syncing = null;
        toast(t("chatCreateFailed", { e: err.message }));
        return chat;
      });
    });
    return chat._syncing;
  }
  function deleteChat(id) {
    var chat = null;
    S.chats.forEach(function (c) { if (c.id === id) chat = c; });
    var removeLocal = function () {
      S.chats = S.chats.filter(function (c) { return c.id !== id; });
      if (S.activeChatId === id) S.activeChatId = S.chats.length ? S.chats[0].id : null;
      saveChats(); renderAll(); toast(t("msgDeleted"));
    };
    if (!chat || chat.incognito || !chat._server) { removeLocal(); return; }
    api("/api/v3/chats/" + encodeURIComponent(id), { method: "DELETE" }).then(removeLocal).catch(function (err) {
      toast(t("errSend", { e: err.message }));
    });
  }
  // serverMessageToLocal maps one API message to the shape the chat
  // view renders (account id -> display name, attachments as
  // {id, filename, mime} objects).
  function serverMessageToLocal(m) {
    return {
      id: m.id, role: m.role, content: m.content || "",
      provider: m.provider || "", model: m.model || "",
      accountName: m.account_id ? accountNameFor(m.account_id) : null,
      accountId: m.account_id || "",
      // The server does not persist usage/quota_percent on messages
      // yet (backend gap): when it does, these fields are honoured.
      // Until then, mergeLocalUsage below re-attaches the values the
      // live send captured, so a reload does not lose the warning.
      usage: m.usage || null,
      quotaPercent: m.quota_percent != null ? m.quota_percent : (m.quotaPercent != null ? m.quotaPercent : null),
      fallback: !!m.fallback,
      attachments: (m.attachments || []).map(function (a) { return typeof a === "string" ? { id: a } : a; }),
      pinned: !!m.pinned, ts: Date.parse(m.created_at) || Date.now()
    };
  }
  // mergeLocalUsage copies usage/quota/account info the live send
  // captured onto freshly loaded server rows (same id, or same
  // role+content when the server gave the message a new id), so the
  // quota warning and token counts survive a reload / refresh.
  function mergeLocalUsage(chat, fresh) {
    var old = chat.messages || [];
    fresh.forEach(function (nm) {
      if (nm.usage || nm.quotaPercent != null) return;
      var src = null;
      old.forEach(function (om) { if (!src && om.id === nm.id) src = om; });
      if (!src) old.forEach(function (om) {
        if (!src && om.role === nm.role && String(om.content || "").trim() === String(nm.content || "").trim() && (om.usage || om.quotaPercent != null)) src = om;
      });
      if (src) {
        if (src.usage) nm.usage = src.usage;
        if (src.quotaPercent != null) nm.quotaPercent = src.quotaPercent;
        if (src.accountName && !nm.accountName) nm.accountName = src.accountName;
        if (src.provider && !nm.provider) nm.provider = src.provider;
      }
    });
    return fresh;
  }
  // loadChatMessages fills a server chat's messages on first open.
  function loadChatMessages(chat) {
    if (!chat || chat.incognito || chat._loaded || chat._loading) return;
    chat._loading = true;
    api("/api/v3/chats/" + encodeURIComponent(chat.id) + "/messages").then(function (r) {
      chat._loading = false; chat._loaded = true;
      chat.messages = mergeLocalUsage(chat, (r.messages || []).map(serverMessageToLocal));
      saveChats();
      if (S.activeChatId === chat.id) renderMessages();
    }).catch(function () {
      chat._loading = false;
      // Offline: keep whatever the draft cache had.
      if (S.activeChatId === chat.id) renderMessages();
    });
  }
  // refreshChatMessages re-reads a chat after a send, so local
  // streaming messages are replaced by the server rows (real ids,
  // which pinning needs). A newer local turn started meanwhile
  // cancels the refresh instead of clobbering it.
  function refreshChatMessages(chat) {
    if (!chat || chat.incognito || !chat._server) return;
    var before = chat.messages.length;
    api("/api/v3/chats/" + encodeURIComponent(chat.id) + "/messages").then(function (r) {
      if (chat.messages.length !== before) return;
      chat.messages = mergeLocalUsage(chat, (r.messages || []).map(serverMessageToLocal));
      chat._loaded = true; saveChats();
      if (S.activeChatId === chat.id) { renderMessages(); renderSidebar(); }
    }).catch(function () { /* keep the local copy */ });
  }
  // persistAgentTurn saves an agent-mode turn: the /v1 path never
  // sees it, so the user prompt + the agent result are posted as
  // messages. The agent run itself is already stored server-side.
  function persistAgentTurn(chat, text, aiMsg) {
    var agentContent = "";
    if (aiMsg.agentRun) agentContent = aiMsg.agentRun.result || aiMsg.content || "";
    else agentContent = aiMsg.content || "";
    apiPost("/api/v3/chats/" + encodeURIComponent(chat.id) + "/messages", { role: "user", content: text }).catch(function () {}).then(function () {
      return apiPost("/api/v3/chats/" + encodeURIComponent(chat.id) + "/messages", { role: aiMsg.role === "error" ? "error" : "agent", content: agentContent, model: S.model });
    }).catch(function () {});
  }
  function chatTitle(chat) {
    if (chat.messages.length) {
      var first = chat.messages[0];
      return first.content.length > 42 ? first.content.slice(0, 42) + "…" : first.content;
    }
    return chat.title || t("newChatTitle");
  }

  /* ---------------- chrome: sidebar, topbar, model menu ---------------- */
  var voiceRec = null;
  function speakText(text) {
    if (!text || !("speechSynthesis" in window)) return;
    window.speechSynthesis.cancel();
    var u = new SpeechSynthesisUtterance(text);
    u.lang = { en: "en-US", id: "id-ID", ja: "ja-JP" }[S.lang] || "en-US";
    var voices = window.speechSynthesis.getVoices() || [];
    var want = { sakura: ["Sakura", "Samantha", "Google US English"], yoru: ["Yoru", "Daniel", "Google UK English Male"], sora: ["Sora", "Karen", "Google UK English Female"] }[S.chatVoice] || [];
    var pick = null;
    voices.forEach(function (v) {
      if (pick) return;
      want.forEach(function (w) { if (!pick && v.name.indexOf(w) >= 0) pick = v; });
    });
    if (!pick) voices.forEach(function (v) { if (!pick && v.lang && v.lang.indexOf(u.lang.slice(0, 2)) === 0) pick = v; });
    if (pick) u.voice = pick;
    window.speechSynthesis.speak(u);
  }
  function stopDictation() {
    if (voiceRec) { try { voiceRec.stop(); } catch (e) {} voiceRec = null; }
    var b = $("btnVoice"); if (b) b.classList.remove("listening");
  }
  function startDictation(btn) {
    var SR = window.SpeechRecognition || window.webkitSpeechRecognition;
    if (!SR) { toast(t("voiceUnsupported")); return; }
    if (voiceRec) { stopDictation(); return; }
    var rec = new SR();
    rec.lang = { en: "en-US", id: "id-ID", ja: "ja-JP" }[S.lang] || "en-US";
    rec.interimResults = true;
    rec.continuous = false;
    voiceRec = rec;
    if (btn) btn.classList.add("listening");
    rec.onresult = function (e) {
      var finalTxt = "";
      for (var i = 0; i < e.results.length; i++) {
        if (e.results[i].isFinal) finalTxt += e.results[i][0].transcript;
      }
      if (finalTxt) {
        var input = $("composerInput");
        input.value = finalTxt;
        input.dispatchEvent(new Event("input", { bubbles: true }));
      }
    };
    rec.onend = function () { voiceRec = null; if (btn) btn.classList.remove("listening"); closeVoiceOverlay(); };
    rec.onerror = function () { voiceRec = null; if (btn) btn.classList.remove("listening"); closeVoiceOverlay(); toast(t("voiceUnsupported")); };
    try { rec.start(); } catch (e) { voiceRec = null; if (btn) btn.classList.remove("listening"); }
  }
  function openVoiceOverlay() {
    var ov = $("voiceOverlay");
    if (!ov) return;
    $("voiceListeningTxt").textContent = t("voiceListening");
    $("voiceChatSubTxt").textContent = t("voiceChatSub");
    ov.hidden = false; ov.classList.add("open");
    startDictation($("btnVoice"));
  }
  function closeVoiceOverlay() {
    var ov = $("voiceOverlay");
    if (ov) { ov.hidden = true; ov.classList.remove("open"); }
    stopDictation();
  }
  function renderChrome() {
    document.title = "Meguri";
    $("btnNewChat").innerHTML = '<span class="sa-ic">＋</span> <span class="sa-tx">' + esc(t("newChat")) + "</span>";
    $("btnNewTask").innerHTML = '<span class="sa-ic">✓</span> <span class="sa-tx">' + esc(t("newTask")) + '</span> <span class="tag">' + esc(t("ctxOne")) + "</span>";
    $("brandSub").textContent = t("brandSub");
    renderSideFoot();
    $("greetTitle").textContent = t("greetTitle");
    $("greetAccent").textContent = t("greetAccent");
    $("ctxOne").textContent = t("ctxOne");
    $("btnCompareComposer").textContent = t("ctxCompare");
    $("greetSub").textContent = t("greetSub");
    $("greetStart").textContent = t("startWith");
    $("composerInput").placeholder = t("composerPh");
    $("btnSend").setAttribute("aria-label", t("send"));
    $("btnAttach").setAttribute("aria-label", t("attach"));
    $("fineprint").textContent = t("fineprint");
    $("chatSearch").placeholder = t("searchChat");
    $("sideSearch").placeholder = t("sideSearchPh");
    $("pinnedOnlyLabel").textContent = t("pinnedOnly");
    $("btnExportMd").textContent = t("exportMd");
    $("backLabel").textContent = t("back");
    renderSidebar(); renderTopbar();
  }
  // A3: sidebar footer is the account (avatar + name/email from the
  // real local account) with the Settings icon beside it, as in the
  // mockup. No account signed in: an honest empty state that opens
  // Account & Sync. The theme/language quick row is gone (A18).
  function renderSideFoot() {
    var foot = $("sideFoot");
    if (!foot) return;
    var user = (S.auth && S.auth.logged_in && S.auth.user) || null;
    var name = user ? (user.name || "") : "";
    var email = user ? (user.email || "") : "";
    var initial = esc(((name || email || "G").trim().charAt(0) || "G").toUpperCase());
    var who = user
      ? '<span class="who"><b>' + esc(name || email) + "</b>" + (name && email ? "<span>" + esc(email) + "</span>" : "") + "</span>"
      : '<span class="who"><b>' + esc(t("accountNoAccount")) + "</b><span>" + esc(t("accountOpenSettings")) + "</span></span>";
    foot.innerHTML =
      '<button id="sideAccount" class="side-account" type="button" aria-label="' + esc(t("secAccount")) + '">' +
      '<span class="avatar">' + initial + "</span>" + who + "</button>" +
      '<button id="btnSettings" class="icon-btn side-settings" type="button" aria-label="' + esc(t("settings")) + '">⚙</button>';
    $("sideAccount").addEventListener("click", function () { goSettings("account"); closeDrawer(); });
    $("btnSettings").addEventListener("click", function () { goSettings(); closeDrawer(); });
  }
  // A4 folder helpers: folder lives on the chat (PATCH /api/v3/chats),
  // folder names the user created are kept locally so an empty folder
  // still shows.
  function folderNames() {
    var out = S.folders.slice();
    S.chats.forEach(function (c) { if (c.folder && out.indexOf(c.folder) < 0) out.push(c.folder); });
    return out;
  }
  function saveFolders() { LS.set("meguri.folders.v1", S.folders); LS.set("meguri.folders.open.v1", S.folderOpen); }
  function patchChatFolder(chat, folder) {
    chat.folder = folder; saveChats();
    if (chat._server && !chat.incognito) {
      patchChat(chat, { folder: folder }).catch(function (err) { toast(t("errSend", { e: err.message })); });
    }
    renderSidebar();
  }
  function createFolder() {
    var name = window.prompt(t("folderCreatePrompt"), "");
    if (name == null) return;
    name = name.trim();
    if (!name) return;
    if (S.folders.indexOf(name) < 0) S.folders.push(name);
    S.folderOpen[name] = true; saveFolders(); renderSidebar();
  }
  function renameFolder(oldName) {
    var name = window.prompt(t("folderRenamePrompt"), oldName);
    if (name == null) return;
    name = name.trim();
    if (!name || name === oldName) return;
    S.chats.forEach(function (c) {
      if (c.folder === oldName) {
        c.folder = name;
        if (c._server && !c.incognito) patchChat(c, { folder: name }).catch(function () {});
      }
    });
    var i = S.folders.indexOf(oldName);
    if (i >= 0) S.folders[i] = name;
    if (S.folderOpen[oldName] !== undefined) { S.folderOpen[name] = S.folderOpen[oldName]; delete S.folderOpen[oldName]; }
    saveChats(); saveFolders(); renderSidebar();
  }
  function moveChatToFolder(chat) {
    var folders = folderNames();
    var name = window.prompt(t("folderMovePrompt", { f: folders.length ? folders.join(", ") : "—" }), chat.folder || "");
    if (name == null) return;
    patchChatFolder(chat, name.trim());
  }
  function renderSidebar() {
    var list = $("chatList");
    var html = "";
    if (S.chatsFromDraft) {
      html += '<p class="notice">' + esc(t("chatsOffline")) + "</p>";
    }
    var q = (S.sideSearch || "").trim().toLowerCase();
    var matches = function (c) {
      if (!q) return true;
      return chatTitle(c).toLowerCase().indexOf(q) >= 0;
    };
    var pinned = S.chats.filter(function (c) { return c.pinned && matches(c); });
    var folders = folderNames();
    var inFolder = function (c) { return c.folder && matches(c); };
    var recent = S.chats.filter(function (c) { return !c.pinned && !c.folder && matches(c); });
    if (!S.chats.length) {
      html += '<p class="empty">' + esc(t("chatEmpty")) + "</p>";
    } else {
      if (pinned.length) {
        html += '<div class="group">' + esc(t("pinned")) + "</div>";
        pinned.forEach(function (c) { html += chatItemHtml(c); });
      }
      if (folders.length || S.chats.some(inFolder)) {
        html += '<div class="group">' + esc(t("foldersTitle")) + "</div>";
        folders.forEach(function (f) {
          var kids = S.chats.filter(function (c) { return c.folder === f && matches(c); });
          var open = S.folderOpen[f] !== false;
          html += '<div class="folder-row"><button class="folder-toggle" type="button" data-folder-toggle="' + esc(f) + '" aria-expanded="' + open + '">' +
            '<span class="folder-ic"><svg class="ic sm" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7Z"/></svg></span><span class="folder-name">' + esc(f) + '</span>' +
            '<span class="count">' + kids.length + "</span>" +
            '<span class="folder-chev">' + (open ? "▾" : "▸") + "</span></button>" +
            '<button class="folder-rename" type="button" data-folder-rename="' + esc(f) + '" aria-label="' + esc(t("folderRename")) + '">✎</button></div>';
          if (open) {
            if (!kids.length) html += '<p class="folder-empty">' + esc(t("folderEmpty")) + "</p>";
            kids.forEach(function (c) { html += chatItemHtml(c, true); });
          }
        });
        html += '<button class="btn small block" type="button" id="btnNewFolder">＋ ' + esc(t("folderNew")) + "</button>";
      }
      if (recent.length) {
        html += '<div class="group">' + esc(t("recentChats")) + "</div>";
        recent.forEach(function (c) { html += chatItemHtml(c); });
      }
      if (q && !pinned.length && !recent.length && !S.chats.some(inFolder)) {
        html += '<p class="empty">' + esc(t("searchNoMatch", { q: S.sideSearch })) + "</p>";
      }
    }
    list.innerHTML = html;
    list.querySelectorAll("[data-chat]").forEach(function (el) {
      el.addEventListener("click", function () {
        S.activeChatId = el.getAttribute("data-chat"); saveChats();
        showView("chat"); renderAll(); closeDrawer();
        loadChatMessages(activeChat());
      });
    });
    list.querySelectorAll("[data-del]").forEach(function (el) {
      el.addEventListener("click", function (ev) { ev.stopPropagation(); deleteChat(el.getAttribute("data-del")); });
    });
    list.querySelectorAll("[data-move]").forEach(function (el) {
      el.addEventListener("click", function (ev) {
        ev.stopPropagation();
        var chat = null;
        S.chats.forEach(function (c) { if (c.id === el.getAttribute("data-move")) chat = c; });
        if (chat) moveChatToFolder(chat);
      });
    });
    list.querySelectorAll("[data-folder-toggle]").forEach(function (el) {
      el.addEventListener("click", function () {
        var f = el.getAttribute("data-folder-toggle");
        S.folderOpen[f] = S.folderOpen[f] === false ? true : false;
        saveFolders(); renderSidebar();
      });
    });
    list.querySelectorAll("[data-folder-rename]").forEach(function (el) {
      el.addEventListener("click", function (ev) { ev.stopPropagation(); renameFolder(el.getAttribute("data-folder-rename")); });
    });
    var nf = $("btnNewFolder");
    if (nf) nf.addEventListener("click", createFolder);
  }
  // Mockup sidebar: each chat shows a short day label (Sen, Sel,
  // ..., Kemarin) from its last activity, like the mockup .when span.
  function chatWhen(c) {
    var d = new Date(c.updated || c.created || Date.now());
    if (isNaN(d.getTime())) return "";
    var now = new Date();
    var dayStart = function (x) { return new Date(x.getFullYear(), x.getMonth(), x.getDate()).getTime(); };
    if (dayStart(d) === dayStart(now)) return t("dayToday");
    if (dayStart(d) === dayStart(now) - 86400000) return t("dayYesterday");
    var days = ["daySun", "dayMon", "dayTue", "dayWed", "dayThu", "dayFri", "daySat"];
    return t(days[d.getDay()]);
  }
  function chatItemHtml(c, inFolder) {
    var active = c.id === S.activeChatId ? " active" : "";
    var badge = c.task ? ' <span class="badge">' + esc(t("taskBadge")) + "</span>" : "";
    if (c.incognito) badge += ' <span class="badge">' + esc(t("incognitoBadge")) + "</span>";
    return '<button class="chat-item' + active + (inFolder ? " in-folder" : "") + '" type="button" data-chat="' + esc(c.id) + '">' +
      '<span class="t">' + esc(chatTitle(c)) + badge + "</span>" +
      '<span class="when">' + esc(chatWhen(c)) + "</span>" +
      '<span class="x" data-move="' + esc(c.id) + '" role="button" tabindex="0" aria-label="' + esc(t("folderMove")) + '">📁</span>' +
      '<span class="x" data-del="' + esc(c.id) + '" role="button" tabindex="0" aria-label="Delete">✕</span></button>';
  }
  function quotaChipText() {
    if (!S.accounts.length) return { text: t("quotaChipNone"), cls: "" };
    var model = S.model, providerId = null;
    if (model === "auto" || model === "fast" || model === "smart") {
      var aliases = (S.rotation && S.rotation.aliases) || {};
      var list = aliases[model] || [];
      providerId = list.length ? list[0] : null;
      if (!providerId && S.quota) return { text: t("quotaChipTokens", { n: fmtNum(S.quota.total_used || 0) }), cls: "" };
    } else {
      providerId = modelProvider(model);
    }
    if (!providerId) return { text: t("quotaChipNone"), cls: "" };
    var accts = accountsFor(providerId);
    if (!accts.length) return { text: t("quotaChipNone"), cls: "" };
    var worst = 0, used = 0;
    accts.forEach(function (a) {
      var q = quotaFor(a.id);
      if (q) { used += q.used || 0; if (q.percent > worst) worst = q.percent; }
    });
    if (worst > 0) {
      var cls = worst >= 90 ? "bad" : worst >= 80 ? "warn" : "";
      return { text: t("quotaChipUsed", { n: Math.round(worst) }), cls: cls };
    }
    return { text: t("quotaChipTokens", { n: fmtNum(used) }), cls: "" };
  }
  function renderTopbar() {
    $("modelBtnName").textContent = "Meguri";
    // Mockup model names for the built-in aliases; real model ids keep
    // their short id. Never show a "No account" chip in the model button.
    var sub = S.model === "auto" ? t("modelFlash") : S.model === "fast" ? t("modelPro") : S.model === "smart" ? t("modelSmart") : (S.model || "").split("/").pop();
    $("modelBtnSub").textContent = sub;
    var chip = quotaChipText();
    var chipEl = $("quotaChip");
    chipEl.textContent = chip.text; chipEl.className = "quota-chip" + (chip.cls ? " " + chip.cls : "");
    chipEl.hidden = !S.accounts.length;
    $("btnLangTop").innerHTML = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><circle cx="12" cy="12" r="9"/><path d="M3 12h18M12 3c2.5 2.6 3.8 5.7 3.8 9s-1.3 6.4-3.8 9c-2.5-2.6-3.8-5.7-3.8-9S9.5 5.6 12 3Z"/></svg><span>' + esc({ en: "EN", id: "ID", ja: "JA" }[S.lang]) + "</span>";
    var dark = document.documentElement.getAttribute("data-theme") === "yozakura";
    $("btnThemeTop").innerHTML = dark ? '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8Z"/></svg>' : '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><circle cx="12" cy="12" r="4"/><path d="M12 2v2m0 16v2M4.9 4.9l1.4 1.4m11.4 11.4 1.4 1.4M2 12h2m16 0h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4"/></svg>';
    $("btnNewChatTop").innerHTML = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M17 3a2.8 2.8 0 1 1 4 4L7.5 20.5 2 22l1.5-5.5L17 3Z"/></svg>';
    var user = (S.auth && S.auth.logged_in && S.auth.user) || null;
    $("btnTopAvatar").textContent = user ? ((user.name || user.email || "G").trim().charAt(0) || "G").toUpperCase() : "G";
  }
  function renderModelMenu() {
    var menu = $("modelMenu");
    var html = "";
    // Mockup model menu: MODEL — Meguri Flash / Pro / Ringan with
    // subtitles, Compare models, then a ROUTER · 9ROUTER status card.
    var aliasNames = [["auto", "Meguri " + t("modelFlash"), t("aliasFlashSub")], ["fast", "Meguri " + t("modelPro"), t("aliasProSub")], ["smart", "Meguri " + t("modelSmart"), t("aliasLightSub")]];
    html += '<div class="mm-group">' + esc(t("modelsTitle")) + "</div>";
    aliasNames.forEach(function (a) {
      var on = S.model === a[0] ? " active" : "";
      html += '<button class="mm-item' + on + '" type="button" data-model="' + esc(a[0]) + '">' +
        '<span class="nm"><b>' + esc(a[1]) + "</b><span>" + esc(a[2]) + "</span></span></button>";
    });
    html += '<button class="mm-item" type="button" id="mmCompare"><span class="nm"><b>' + esc(t("ctxCompare")) + "</b><span>" + esc(t("chatMenuCompareDesc")) + "</span></span></button>";
    var activeProv = "—", tokensToday = 0;
    if (S.quota && S.quota.accounts) S.quota.accounts.forEach(function (q) { tokensToday += q.used || 0; });
    if (S.accounts.length) {
      var first = S.accounts.filter(function (a) { return a.enabled; })[0] || S.accounts[0];
      var fp = providerById(first.provider_id);
      activeProv = fp ? fp.name : first.provider_id;
    }
    html += '<div class="mm-group">' + esc(t("modelMenuRouter")) + "</div>" +
      '<div class="mm-router"><div class="row"><span>' + esc(t("routerActiveProvider")) + "</span><b>" + esc(activeProv) + "</b></div>" +
      '<div class="row"><span>' + esc(t("routerTokensToday")) + "</span><b>" + esc(fmtNum(tokensToday)) + "</b></div>" +
      '<div class="row"><span>' + esc(t("routerFallback")) + "</span><b>" + esc(t("fallbackAuto")) + "</b></div>" +
      '<button class="btn small" type="button" id="mmRouterSettings">' + esc(t("routerConfigure")) + "</button></div>";
    html += '<div class="mm-group">' + esc(t("modelsTitle")) + "</div>";
    if (!S.models.length) {
      html += '<div class="empty">' + esc(t("provModelsEmpty")) + "</div>";
    } else {
      var byProv = {};
      S.models.forEach(function (m) { (byProv[m.owned_by] = byProv[m.owned_by] || []).push(m); });
      Object.keys(byProv).sort().forEach(function (pid) {
        var p = providerById(pid);
        html += '<div class="mm-group">' + esc(p ? p.name : pid) + "</div>";
        byProv[pid].forEach(function (m) {
          if (m.enabled === false) return;
          var on = S.model === m.id ? " active" : "";
          html += '<button class="mm-item' + on + '" type="button" data-model="' + esc(m.id) + '">' +
            logoHtml(pid, "sm") +
            '<span class="nm"><b>' + esc(m.id) + "</b><span>" + esc(m.free ? t("free") : t("paid")) + " · " + esc(m.tier || "") + "</span></span></button>";
        });
      });
    }
    html += '<div class="mm-group">' + esc(t("apiMode")) + "</div>";
    html += '<div class="row" style="padding:6px 10px 10px"><div class="seg" role="group">' +
      '<button type="button" data-apimode="chat"' + (S.apiMode === "chat" ? ' class="on"' : "") + ">" + esc(t("apiModeChat")) + "</button>" +
      '<button type="button" data-apimode="responses"' + (S.apiMode === "responses" ? ' class="on"' : "") + ">" + esc(t("apiModeResponses")) + "</button></div></div>";
    menu.innerHTML = html;
    menu.querySelectorAll("[data-model]").forEach(function (el) {
      el.addEventListener("click", function () {
        S.model = el.getAttribute("data-model"); LS.set("meguri.model", S.model);
        menu.hidden = true; $("modelBtn").setAttribute("aria-expanded", "false");
        renderTopbar();
      });
    });
    var mmC = $("mmCompare");
    if (mmC) mmC.addEventListener("click", function () { menu.hidden = true; location.hash = "#/compare"; });
    var mmR = $("mmRouterSettings");
    if (mmR) mmR.addEventListener("click", function () { menu.hidden = true; location.hash = "#/settings/rotation"; });
    menu.querySelectorAll("[data-apimode]").forEach(function (el) {
      el.addEventListener("click", function () {
        S.apiMode = el.getAttribute("data-apimode"); LS.set("meguri.apiMode", S.apiMode);
        renderModelMenu();
      });
    });
  }

  /* ---------------- chat view ---------------- */
  function showView(view) {
    S.view = view;
    $("viewChat").hidden = view !== "chat";
    $("viewPage").hidden = view !== "page";
    if (view === "chat") renderChat();
  }
  function renderChat() {
    var chat = activeChat();
    if (chat && !chat.incognito && !chat._loaded) loadChatMessages(chat);
    var msgs = chat ? chat.messages : [];
    var empty = !msgs.length;
    $("greeting").hidden = !empty;
    document.querySelector(".app").classList.toggle("chatting", !empty);
    // A11: the custom theme background image shows on the greeting
    // screen only (and only when a custom theme with an image is on).
    var bgEl = $("customBg");
    if (bgEl) bgEl.hidden = empty || !bgEl.style.backgroundImage;
    $("greetSub").textContent = chat && chat.incognito ? t("incognitoNote") : t("greetSub");
    $("messages").classList.toggle("has-content", !empty);
    $("chatTools").hidden = empty;
    renderChips();
    renderAgentChrome();
    renderTplBanner();
    renderAttachChips();
    renderMessages();
    $("sendError").hidden = true;
  }
  // renderAttachChips shows the files uploaded for the next send,
  // each removable before sending.
  function renderAttachChips() {
    var box = $("attachChips");
    if (!box) return;
    if (!S.pendingAttachments.length) { box.hidden = true; box.innerHTML = ""; return; }
    box.hidden = false;
    box.innerHTML = S.pendingAttachments.map(function (a) {
      return '<span class="attach-chip">📎 ' + esc(a.filename) + ' <button type="button" data-unattach="' + esc(a.id) + '" aria-label="' + esc(t("attachRemove")) + '">✕</button></span>';
    }).join("");
    box.querySelectorAll("[data-unattach]").forEach(function (el) {
      el.addEventListener("click", function () {
        var id = el.getAttribute("data-unattach");
        S.pendingAttachments = S.pendingAttachments.filter(function (a) { return a.id !== id; });
        renderAttachChips();
      });
    });
  }
  function renderChips() {
    var chips = $("chips");
    if (!chips) return;
    if (!S.showChips) { chips.innerHTML = ""; return; }
    // Mockup: 7 chips, including Translate. A chip sends the full
    // prompt text, not the short label.
    var ICONS = {
      chipImage: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="3" width="18" height="18" rx="3"/><circle cx="9" cy="9" r="2"/><path d="m21 15-3.5-3.5L6 23"/></svg>',
      chipStory: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M17 3a2.8 2.8 0 1 1 4 4L7.5 20.5 2 22l1.5-5.5L17 3Z"/></svg>',
      chipStudy: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M4 19.5A2.5 2.5 0 0 1 6.5 17H20"/><path d="M6.5 2H20v20H6.5A2.5 2.5 0 0 1 4 19.5v-15A2.5 2.5 0 0 1 6.5 2Z"/></svg>',
      chipPlan: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M9 20l-5.5-2.5v-13L9 7l6-2.5L20.5 7v13L15 17.5 9 20Z"/><path d="M9 7v13M15 4.5v13"/></svg>',
      chipMockup: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="4" width="18" height="14" rx="2"/><path d="M3 9h18M7 21h10"/></svg>',
      chipBrainstorm: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M9 18h6M10 22h4"/><path d="M12 2a7 7 0 0 0-4 12.7c.6.5 1 1.4 1 2.3h6c0-.9.4-1.8 1-2.3A7 7 0 0 0 12 2Z"/></svg>',
      chipTranslate: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="m5 8 6 6M4 14l6-6 2-2M2 5h12M7 2h1M22 22l-5-10-5 10M14 18h6"/></svg>'
    };
    var defs = [["chipImage", "chipPromptImage"], ["chipStory", "chipPromptStory"], ["chipStudy", "chipPromptStudy"], ["chipPlan", "chipPromptPlan"], ["chipMockup", "chipPromptMockup"], ["chipBrainstorm", "chipPromptBrainstorm"], ["chipTranslate", "chipPromptTranslate"]];
    chips.innerHTML = defs.map(function (d) {
      return '<button class="chip" type="button" data-chip="' + esc(t(d[1])) + '">' + (ICONS[d[0]] || "") + esc(t(d[0])) + "</button>";
    }).join("");
    chips.querySelectorAll("[data-chip]").forEach(function (el) {
      el.addEventListener("click", function () {
        $("composerInput").value = el.getAttribute("data-chip");
        sendMessage();
      });
    });
  }
  function highlight(text, q) {
    var e = esc(text);
    if (!q) return e;
    var qe = esc(q).replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
    try { return e.replace(new RegExp("(" + qe + ")", "gi"), "<mark>$1</mark>"); } catch (err) { return e; }
  }
  function renderMessages() {
    var chat = activeChat();
    var box = $("messages");
    if (!chat || !chat.messages.length) { box.innerHTML = ""; return; }
    var q = (S.chatSearch || "").trim();
    var html = "";
    var shown = 0;
    chat.messages.forEach(function (m) {
      if (S.pinnedOnly && !m.pinned) return;
      if (q && (m.content || "").toLowerCase().indexOf(q.toLowerCase()) < 0) return;
      shown++;
      if (m.role === "agent") {
        html += renderAgentCard(m);
      } else if (m.role === "user") {
        var atts = "";
        if (m.attachments && m.attachments.length) {
          atts = '<div class="attach-chips">' + m.attachments.map(function (a) {
            var name = a && a.filename ? a.filename : (a && a.id ? a.id : "");
            return '<span class="attach-chip">📎 ' + esc(name) + "</span>";
          }).join("") + "</div>";
        }
        html += '<div class="msg msg-user"><div class="msg-text">' + highlight(m.content, q) + "</div>" + atts + "</div>";
      } else if (m.role === "error") {
        html += '<div class="msg msg-ai msg-err"><div class="msg-text">' + highlight(m.content, q) + "</div></div>";
      } else {
        var label = "";
        if (m.provider || m.model) {
          var who = m.accountName || t("unknownAccount");
          label = '<div class="msg-label"><span class="who">' + esc(t("answeredBy") + " " + who) + "</span>" +
            (m.model ? "<span>· " + esc(m.model) + "</span>" : "") +
            (m.fallback ? "<span>· " + esc(t("fallbackTag")) + "</span>" : "") + "</div>";
        }
        var warn = "";
        if (m.quotaPercent != null && m.quotaPercent >= 80) {
          warn = '<div class="msg-warn">' + esc(m.quotaPercent >= 100 ? t("quotaGone") : t("quotaLeft", { n: Math.round(100 - m.quotaPercent) })) + "</div>";
        }
        var meta = '<div class="msg-meta">' +
          (m.usage ? "<span>" + esc(t("usageTokens", { p: fmtNum(m.usage.prompt_tokens || 0), c: fmtNum(m.usage.completion_tokens || 0), t: fmtNum(m.usage.total_tokens || 0) })) + "</span>" : "") +
          '<button type="button" data-pin="' + esc(m.id) + '">' + (m.pinned ? "📌 " + esc(t("unpin")) : "📌 " + esc(t("pin"))) + "</button>" +
          '<button type="button" data-copy="' + esc(m.id) + '">' + esc(t("copy")) + "</button>" +
          '<button type="button" data-speak="' + esc(m.id) + '">🔊 ' + esc(t("voiceReadAloud")) + "</button>" +
          '<button type="button" data-save-mem="' + esc(m.id) + '">🧠 ' + esc(t("memSaveToMemory")) + "</button>" +
          (m.tokensaver && m.tokensaver.applied ? '<span>' + esc(t("tokenStats", { n: fmtNum(m.tokensaver.saved_tokens_estimate || 0), p: m.tokensaver.saved_percent_estimate || 0 })) + "</span>" : "") + "</div>";
        html += '<div class="msg msg-ai">' + warn + label + '<div class="msg-text">' + highlight(m.content, q) + "</div>" + meta + "</div>";
      }
    });
    if (q && !shown) html = '<p class="empty">' + esc(t("searchNoMatch", { q: q })) + "</p>";
    box.innerHTML = html;
    box.querySelectorAll("[data-pin]").forEach(function (el) {
      el.addEventListener("click", function () {
        var id = el.getAttribute("data-pin");
        var m = null;
        chat.messages.forEach(function (x) { if (x.id === id) m = x; });
        if (!m) return;
        var next = !m.pinned;
        // Local-only messages (incognito, unsynced, or just sent and
        // not yet re-read from the server) flip locally; server
        // messages persist the pin.
        if (chat.incognito || !chat._server || String(id).indexOf("m-") === 0) {
          m.pinned = next; saveChats(); renderMessages(); return;
        }
        api("/api/v3/chats/" + encodeURIComponent(chat.id) + "/messages/" + encodeURIComponent(id), { method: "PATCH", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ pinned: next }) }).then(function () {
          m.pinned = next; saveChats(); renderMessages();
        }).catch(function (err) { toast(t("errSend", { e: err.message })); });
      });
    });
    box.querySelectorAll("[data-copy]").forEach(function (el) {
      el.addEventListener("click", function () {
        var id = el.getAttribute("data-copy");
        var m = null;
        chat.messages.forEach(function (x) { if (x.id === id) m = x; });
        if (m && navigator.clipboard) navigator.clipboard.writeText(m.content).then(function () { toast(t("copied")); });
      });
    });
    box.querySelectorAll("[data-agent-perm]").forEach(function (el) {
      el.addEventListener("click", function () {
        var id = el.getAttribute("data-agent-msg");
        var m = null;
        chat.messages.forEach(function (x) { if (x.id === id) m = x; });
        if (!m) return;
        el.disabled = true;
        agentPermission(m, el.getAttribute("data-agent-perm") === "allow", el.getAttribute("data-agent-scope") || "execute");
      });
    });
    box.querySelectorAll("[data-speak]").forEach(function (el) {
      el.addEventListener("click", function () {
        var id = el.getAttribute("data-speak");
        var m = null;
        chat.messages.forEach(function (x) { if (x.id === id) m = x; });
        if (m) speakText(m.content || "");
      });
    });
    box.querySelectorAll("[data-save-mem]").forEach(function (el) {
      el.addEventListener("click", function () {
        var id = el.getAttribute("data-save-mem");
        var m = null;
        chat.messages.forEach(function (x) { if (x.id === id) m = x; });
        if (!m || !m.content.trim()) return;
        el.disabled = true;
        // Manual save only: chat is never auto-saved to memory.
        apiPost("/api/v3/memory", { kind: "fact", content: m.content, importance: 3 }).then(function () {
          toast(t("memSaved"));
        }).catch(function (err) {
          toast(t("errSend", { e: err.message }));
        }).then(function () { el.disabled = false; });
      });
    });
    box.scrollTop = box.scrollHeight;
  }
  function accountNameFor(id) {
    var found = null;
    S.accounts.forEach(function (a) { if (a.id === id) found = a; });
    return found ? (found.nickname || found.name || found.email || found.id) : null;
  }
  function sendMessage() {
    var input = $("composerInput");
    var text = input.value.trim();
    if (!text || S.sending) return;
    if (!S.accounts.length) {
      var err = $("sendError");
      err.innerHTML = "<b>" + esc(t("noAccountTitle")) + "</b><br>" + esc(t("noAccountBody")) +
        ' <button class="btn small" type="button" id="errGoProv">' + esc(t("goProviders")) + "</button>";
      err.hidden = false;
      $("errGoProv").addEventListener("click", function () { location.hash = "#/settings/providers"; });
      return;
    }
    var chat = activeChat();
    if (!chat) { newChat(false); chat = activeChat(); }
    // A saved chat must exist on the server before the first send,
    // so the /v1 handler can persist the turn; incognito sends
    // straight away and is never persisted.
    if (chat.incognito) { sendMessageNow(chat, text); return; }
    syncChatToServer(chat).then(function () { sendMessageNow(chat, text); });
  }
  function sendMessageNow(chat, text) {
    if (S.sending) return;
    var input = $("composerInput");
    $("sendError").hidden = true;
    var attachmentIds = S.pendingAttachments.map(function (a) { return a.id; });
    chat.messages.push({ id: uid("m-"), role: "user", content: text, ts: Date.now(), attachments: S.pendingAttachments.slice() });
    input.value = ""; input.style.height = "auto";
    var aiMsg = { id: uid("m-"), role: "assistant", content: "", model: S.model, ts: Date.now() };
    chat.messages.push(aiMsg);
    saveChats(); renderChat();
    S.sending = true;
    var history = chat.messages.filter(function (m) { return m.role !== "error"; }).slice(0, -1).map(function (m) {
      return { role: m.role, content: m.content };
    });
    // Template & persona (mockup): the chat's system prompt goes first,
    // only in this chat. The server never invents one.
    if (chat.systemPrompt) history.unshift({ role: "system", content: chat.systemPrompt });
    var agentTurn = false;
    var done = function () {
      S.sending = false;
      // Only the attachments this send carried are cleared, so files
      // attached mid-send survive for the next message.
      S.pendingAttachments = S.pendingAttachments.filter(function (a) { return attachmentIds.indexOf(a.id) < 0; });
      renderAttachChips();
      if (agentTurn) {
        if (chat && !chat.incognito && chat._server) persistAgentTurn(chat, text, aiMsg);
      } else if (chat && !chat.incognito && chat._server) {
        refreshChatMessages(chat);
      }
      saveChats(); renderMessages(); renderSidebar(); refreshLive();
    };
    var mode = agentModeOf(chat);
    if (mode !== "off" && (mode === "on" || isAgentIntent(text))) {
      agentTurn = true;
      aiMsg.role = "agent"; aiMsg.agentRun = null; aiMsg._done = done;
      renderMessages(); renderAgentChrome();
      startAgentRun(text, chat, aiMsg, mode);
      return;
    }
    var sendModel = S.model;
    var chatBody = chat.incognito ? {} : { chat_id: chat.id, attachment_ids: attachmentIds };
    if (S.apiMode === "responses") {
      var respBody = { model: sendModel, input: text };
      if (chatBody.chat_id) { respBody.chat_id = chatBody.chat_id; respBody.attachment_ids = chatBody.attachment_ids; }
      apiPost("/v1/responses", respBody).then(function (res) {
        var out = "";
        try { out = res.output[0].content[0].text || ""; } catch (e) { out = ""; }
        aiMsg.content = out || t("emptyResponse");
        aiMsg.model = res.model || sendModel;
        aiMsg.provider = modelProvider(aiMsg.model);
        aiMsg.usage = res.usage || null;
        // Quota warning for /v1/responses: the server returns no account
        // id here, so only attribute it when the provider has exactly one
        // enabled account (otherwise it would be a guess).
        var pid = aiMsg.provider;
        if (pid) {
          var accts = accountsFor(pid).filter(function (a) { return a.enabled; });
          if (accts.length === 1) {
            var q = quotaFor(accts[0].id);
            if (q) { aiMsg.accountName = accountNameFor(accts[0].id); aiMsg.quotaPercent = q.percent; }
          }
        }
        done();
      }).catch(function (err) {
        aiMsg.role = "error"; aiMsg.content = t("errSend", { e: err.message }); done();
      });
      return;
    }
    var chatPayload = { model: sendModel, messages: history, stream: true };
    if (chatBody.chat_id) { chatPayload.chat_id = chatBody.chat_id; chatPayload.attachment_ids = chatBody.attachment_ids; }
    fetch("/v1/chat/completions", {
      method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify(chatPayload)
    }).then(function (res) {
      if (!res.ok) {
        return res.json().catch(function () { return {}; }).then(function (b) {
          throw new Error((b.error && b.error.message) || res.statusText);
        });
      }
      if (!res.body || !res.body.getReader) {
        // No streaming support in this environment: fall back to a
        // non-streaming call so the user still gets an answer.
        var fallbackPayload = { model: sendModel, messages: history, stream: false };
        if (chatBody.chat_id) { fallbackPayload.chat_id = chatBody.chat_id; fallbackPayload.attachment_ids = chatBody.attachment_ids; }
        return apiPost("/v1/chat/completions", fallbackPayload).then(function (r) {
          aiMsg.content = (r.choices && r.choices[0] && r.choices[0].message && r.choices[0].message.content) || "";
          aiMsg.model = r.model || sendModel;
          aiMsg.usage = r.usage || null;
          if (r.meguri) {
            aiMsg.provider = r.meguri.provider || aiMsg.provider;
            if (r.meguri.account_id) aiMsg.accountName = accountNameFor(r.meguri.account_id);
            if (r.meguri.quota_percent != null) aiMsg.quotaPercent = r.meguri.quota_percent;
            aiMsg.fallback = !!r.meguri.fallback_model;
            if (r.meguri.tokensaver) { aiMsg.tokensaver = r.meguri.tokensaver; S.lastTokenSaver = r.meguri.tokensaver; }
          }
          done();
        });
      }
      var reader = res.body.getReader();
      var decoder = new TextDecoder();
      var buf = "";
      var pump = function () {
        return reader.read().then(function (r) {
          if (r.done) { done(); return; }
          buf += decoder.decode(r.value, { stream: true });
          var parts = buf.split("\n\n");
          buf = parts.pop();
          parts.forEach(function (part) {
            part.split("\n").forEach(function (line) {
              if (line.indexOf("data:") !== 0) return;
              var data = line.slice(5).trim();
              if (data === "[DONE]") return;
              try {
                var ev = JSON.parse(data);
                if (ev.error) { aiMsg.role = "error"; aiMsg.content = t("errSend", { e: ev.error.message || "upstream error" }); renderMessages(); return; }
                if (ev.meguri) {
                  aiMsg.provider = ev.meguri.provider || aiMsg.provider;
                  if (ev.meguri.account_id) aiMsg.accountName = accountNameFor(ev.meguri.account_id);
                  if (ev.meguri.quota_percent != null) aiMsg.quotaPercent = ev.meguri.quota_percent;
                  if (ev.meguri.usage) aiMsg.usage = ev.meguri.usage;
                  if (ev.meguri.tokensaver) { aiMsg.tokensaver = ev.meguri.tokensaver; S.lastTokenSaver = ev.meguri.tokensaver; }
                  aiMsg.fallback = !!ev.meguri.fallback_model;
                  return;
                }
                var delta = ev.choices && ev.choices[0] && ev.choices[0].delta && ev.choices[0].delta.content;
                if (delta) aiMsg.content += delta;
                if (ev.model) aiMsg.model = ev.model;
                if (ev.usage) aiMsg.usage = ev.usage;
              } catch (e) { /* ignore a malformed chunk */ }
            });
          });
          renderMessages();
          return pump();
        });
      };
      return pump().catch(function (err) {
        if (aiMsg.role !== "error") { aiMsg.role = "error"; aiMsg.content = t("errSend", { e: err.message }); }
        done();
      });
    }).catch(function (err) {
      aiMsg.role = "error"; aiMsg.content = t("errSend", { e: err.message }); done();
    });
  }

  /* ---------------- agent mode ---------------- */
  function agentModeOf(chat) { return (chat && chat.agentMode) || "auto"; }
  function integConnectedCount() {
    if (!S.integrations || !S.integrations.hosts) return 0;
    return S.integrations.hosts.filter(function (h) { return h.connected; }).length;
  }
  function isAgentIntent(text) {
    var t = " " + String(text || "").toLowerCase() + " ";
    var keys = ["mockup", "website", "landing page", " game", "edit file", "ubah file", "tulis file",
      "jalankan perintah", "jalanin perintah", "jalankan command", "run command", "perbaiki error",
      "benerin error", "fix error", "perbaiki bug", "coding", "buatkan aplikasi", "bikin aplikasi",
      "buatkan web", "bikin web", "buatkan halaman", "bikin halaman", "github", "gitlab",
      "bitbucket", "gitea", "codeberg", "repo", "pull request", "clone", "branch",
      "buatkan project", "bikin project", "buat project", "project baru",
      "buatkan game", "bikin game", "buatkan ", "bikin ", "jalankan ", "jalanin ",
      "モックアップ", "ウェブサイトを作", "ゲームを作", "エラーを修正", "ファイルを編集", "プロジェクトを作"];
    for (var i = 0; i < keys.length; i++) if (t.indexOf(keys[i]) > -1) return true;
    return false;
  }
  function renderAgentChrome() {
    var chat = activeChat();
    var btn = $("btnAgent");
    if (!btn) return;
    var mode = agentModeOf(chat);
    btn.textContent = t("agentToggle") + " · " + t(mode === "on" ? "agentModeOn" : mode === "off" ? "agentModeOff" : "agentModeAuto");
    btn.classList.toggle("on", mode === "on");
    btn.setAttribute("aria-pressed", mode === "on" ? "true" : "false");
    var active = false;
    if (chat) {
      if (mode === "on") active = true;
      else chat.messages.forEach(function (m) {
        if (m.role === "agent" && m.agentRun && ["awaiting_permission", "approved", "running", "awaiting_push"].indexOf(m.agentRun.status) > -1) active = true;
      });
    }
    $("agentBanner").hidden = !active;
    $("agentBannerText").textContent = t("agentBanner");
    $("btnAgentOff").textContent = t("agentTurnOff");
  }
  function startAgentRun(text, chat, aiMsg, mode) {
    apiPost("/api/v3/agent/runs", { prompt: text, model: S.model, chat_id: chat.id, agent_mode: mode }).then(function (run) {
      aiMsg.agentRun = run; saveChats(); renderMessages(); renderAgentChrome();
    }).catch(function (err) {
      aiMsg.role = "error"; aiMsg.content = err.message;
      if (aiMsg._done) aiMsg._done();
    });
  }
  function agentPermission(msg, allow, scope) {
    var run = msg.agentRun;
    if (!run) return;
    apiPost("/api/v3/agent/runs/" + run.id + "/permission", { allow: allow, scope: scope }).then(function (updated) {
      msg.agentRun = updated; saveChats(); renderMessages(); renderAgentChrome();
      if (allow) executeAgentRun(msg);
      else if (msg._done) msg._done();
    }).catch(function (err) {
      msg.role = "error"; msg.content = err.message;
      if (msg._done) msg._done();
    });
  }
  function executeAgentRun(msg) {
    var run = msg.agentRun;
    if (!run) return;
    fetch("/api/v3/agent/runs/" + run.id + "/execute", { method: "POST" }).then(function (res) {
      if (!res.ok) throw new Error(res.statusText);
      if (!res.body || !res.body.getReader) {
        // No streaming support: fall back to polling the run once.
        return api("/api/v3/agent/runs/" + run.id).then(function (fresh) { msg.agentRun = fresh; });
      }
      var reader = res.body.getReader();
      var decoder = new TextDecoder();
      var buf = "";
      var pump = function () {
        return reader.read().then(function (r) {
          if (r.done) return;
          buf += decoder.decode(r.value, { stream: true });
          var parts = buf.split("\n\n");
          buf = parts.pop();
          parts.forEach(function (part) {
            part.split("\n").forEach(function (line) {
              if (line.indexOf("data:") !== 0) return;
              var data = line.slice(5).trim();
              if (data === "[DONE]") return;
              try {
                var ev = JSON.parse(data);
                if (ev.type === "run" && ev.run) { msg.agentRun = ev.run; }
                else if (ev.type === "step" && msg.agentRun && msg.agentRun.steps[ev.step]) {
                  msg.agentRun.steps[ev.step].status = ev.status || msg.agentRun.steps[ev.step].status;
                  if (ev.note) msg.agentRun.steps[ev.step].note = ev.note;
                } else if (ev.type === "file" && msg.agentRun && ev.file && ev.file.path) {
                  var exists = false;
                  msg.agentRun.files.forEach(function (f) { if (f.path === ev.file.path) exists = true; });
                  if (!exists) msg.agentRun.files.push(ev.file);
                } else if (ev.type === "result" && msg.agentRun) { msg.agentRun.result = ev.text; }
                else if (ev.type === "awaiting_push" && msg.agentRun) { msg.agentRun.status = "awaiting_push"; }
                else if (ev.type === "error" && msg.agentRun) { msg.agentRun.error = ev.text; }
              } catch (e) { /* ignore a malformed chunk */ }
            });
          });
          renderMessages(); renderAgentChrome();
          return pump();
        });
      };
      return pump().then(function () {
        return api("/api/v3/agent/runs/" + run.id).then(function (fresh) { msg.agentRun = fresh; });
      });
    }).then(function () {
      saveChats(); renderMessages(); renderAgentChrome();
      if (msg._done) { var d = msg._done; msg._done = null; d(); }
    }).catch(function (err) {
      msg.role = "error"; msg.content = t("agentRunFailed", { e: err.message });
      if (msg._done) { var d2 = msg._done; msg._done = null; d2(); }
    });
  }
  function renderAgentCard(m) {
    var run = m.agentRun;
    if (!run) {
      return '<div class="msg msg-ai"><div class="agent-card"><div class="agent-head">' + esc(t("agentMode")) + '</div><p class="agent-done-txt">' + esc(t("agentRunning")) + "</p></div></div>";
    }
    var intro = run.auto_activated ? t("agentAutoOn") : t("agentManualOn");
    // Plan/step titles come from the server in Indonesian with a
    // title_key into the i18n dictionary: render the translated
    // title when the key exists, fall back to the stored title for
    // old runs. {host} interpolates the Git host's display name.
    var hostNames = { github: "GitHub", gitlab: "GitLab", bitbucket: "Bitbucket", gitea: "Gitea", codeberg: "Codeberg" };
    var hostName = hostNames[run.git_host] || run.git_host || "Git";
    var planTitle = (run.plan && run.plan.title_key) ? t(run.plan.title_key, { host: hostName }) : run.title;
    var html = '<div class="msg msg-ai"><div class="msg-text">' + esc(intro) + "</div>";
    html += '<div class="agent-card"><div class="agent-head">' + esc(t("agentMode")) + " · " + esc(planTitle) +
      '<span class="pill ' + (run.auto_activated ? "sub" : "ok") + '">' + esc(run.auto_activated ? t("agentModeAuto") : t("agentModeOn")) + "</span></div>";
    if (run.suspicious) {
      html += '<p class="notice" style="margin-top:10px">⚠ ' + esc(t("agentSuspicious")) + "</p>";
    }
    html += '<ol class="agent-steps">' + run.steps.map(function (st) {
      var cls = st.status === "done" ? "done" : st.status === "running" ? "running" : (st.status === "failed" || st.status === "blocked") ? "failed" : st.status === "skipped" ? "skipped" : "pending";
      var mark = st.status === "done" ? "✓" : st.status === "failed" ? "✕" : "";
      var stTitle = st.title_key ? t(st.title_key, { host: hostName }) : st.title;
      return '<li class="' + cls + '"><span class="st-ic">' + esc(mark) + '</span><span class="st-txt"><b>' + esc(stTitle) + "</b><span>" + esc(st.detail || st.note || "") + "</span></span></li>";
    }).join("") + "</ol>";
    if (run.status === "awaiting_permission") {
      html += '<div class="agent-perm"><b>' + esc(t("agentPermTitle")) + "</b><p>" +
        esc(t("agentPermText", { w: run.plan.write_summary || "", c: run.plan.cmd_summary || "" })) + "</p>" +
        '<div class="agent-perm-btns"><button type="button" class="btn primary small" data-agent-perm="allow" data-agent-scope="execute" data-agent-msg="' + esc(m.id) + '">' + esc(t("agentAllowRun")) + '</button>' +
        '<button type="button" class="btn small" data-agent-perm="deny" data-agent-scope="execute" data-agent-msg="' + esc(m.id) + '">' + esc(t("agentDeny")) + "</button></div></div>";
    }
    if (run.status === "awaiting_push") {
      html += '<div class="agent-perm"><b>' + esc(t("agentPushTitle", { h: hostName })) + "</b><p>" + esc(t("agentPushText")) + "</p>" +
        '<div class="agent-perm-btns"><button type="button" class="btn primary small" data-agent-perm="allow" data-agent-scope="push" data-agent-msg="' + esc(m.id) + '">' + esc(t("agentAllowPush")) + '</button>' +
        '<button type="button" class="btn small" data-agent-perm="deny" data-agent-scope="push" data-agent-msg="' + esc(m.id) + '">' + esc(t("agentDenyPush")) + "</button></div></div>";
    }
    if (run.status === "running" || run.status === "approved") {
      html += '<p class="agent-done-txt">' + esc(t("agentRunning")) + "</p>";
    }
    if (run.status === "completed" || run.status === "denied" || run.status === "blocked" || run.status === "failed") {
      var doneTxt = run.status === "denied" ? t("agentStopped") : (run.result || "");
      html += '<div class="agent-result">' +
        (run.files && run.files.length ? '<p class="agent-files">' + esc(t("agentFiles")) + ": " + run.files.map(function (f) { return esc(f.path); }).join(" · ") + "</p>" : "") +
        (doneTxt ? '<p class="agent-done-txt">' + esc(doneTxt) + "</p>" : "") +
        (run.error ? '<p class="agent-done-txt" style="color:var(--bad)">' + esc(run.error) + "</p>" : "");
      var preview = null;
      (run.files || []).forEach(function (f) { if (!preview && f.path.slice(-5) === ".html") preview = f.path; });
      if (preview) {
        html += '<div class="agent-perm-btns"><a class="btn primary small" href="/api/v3/agent/runs/' + esc(run.id) + "/preview?path=" + encodeURIComponent(preview) + '" target="_blank" rel="noopener">' + esc(t("agentPreview")) + "</a></div>";
      }
      html += "</div>";
    }
    html += "</div></div>";
    return html;
  }

  function exportChatMd() {
    var chat = activeChat();
    if (!chat) return;
    var lines = ["# " + chatTitle(chat), ""];
    chat.messages.forEach(function (m) {
      if (m.role === "agent") {
        var run = m.agentRun;
        lines.push("## " + t("agentMode") + (run ? " · " + run.title : ""), "", run ? (run.result || run.status) : "", "");
      } else if (m.role === "user") lines.push("## " + t("you"), "", m.content, "");
      else if (m.role === "error") lines.push("## " + t("answeredBy") + " (error)", "", m.content, "");
      else {
        var who = m.accountName || m.provider || "";
        lines.push("## " + t("answeredBy") + (who ? " " + who : "") + (m.model ? " · " + m.model : ""), "", m.content, "");
        if (m.usage) lines.push("_" + t("usageTokens", { p: m.usage.prompt_tokens || 0, c: m.usage.completion_tokens || 0, t: m.usage.total_tokens || 0 }) + "_", "");
      }
    });
    download((chatTitle(chat) || "meguri-chat").replace(/[^\w\-]+/g, "-").slice(0, 40) + ".md", lines.join("\n"), "text/markdown");
    toast(t("exportDone"));
  }

  // Template & persona (mockup #chatSheet): 4 presets + a custom
  // system prompt, stored on the chat (server PATCH) and prepended
  // as a system message on send. "Tanpa template" clears it.
  function tplPresets() {
    return [
      { name: t("tplP1Name"), prompt: t("tplP1Prompt") },
      { name: t("tplP2Name"), prompt: t("tplP2Prompt") },
      { name: t("tplP3Name"), prompt: t("tplP3Prompt") },
      { name: t("tplP4Name"), prompt: t("tplP4Prompt") }
    ];
  }
  function renderTplBanner() {
    var b = $("tplBanner");
    if (!b) return;
    var chat = activeChat();
    var on = !!(chat && chat.systemPrompt);
    b.hidden = !on;
    if (on) {
      $("tplBannerText").textContent = t("tplBanner", { n: chat.templateName || t("tplCustom") });
      $("btnTplOff").textContent = t("tplRemove");
    }
  }
  function saveTpl(chat, name, prompt) {
    chat.templateName = name || "";
    chat.systemPrompt = prompt || "";
    saveChats(); renderTplBanner(); renderChat();
    if (!chat.incognito && chat._server) patchChat(chat, { system_prompt: chat.systemPrompt, template_name: chat.templateName }).catch(function () {});
    toast(prompt ? t("tplSaved") : t("tplRemoved"));
  }
  function openTplSheet() {
    var chat = activeChat();
    if (!chat) return;
    var sheet = $("tplSheet");
    var presets = tplPresets();
    var rows = '<button class="tpl-row' + (!chat.systemPrompt ? " sel" : "") + '" type="button" data-tpl="none"><span class="txt"><b>' + esc(t("tplNoTemplate")) + "</b></span></button>" +
      presets.map(function (pr, i) {
        var sel = chat.templateName === pr.name && chat.systemPrompt === pr.prompt;
        return '<button class="tpl-row' + (sel ? " sel" : "") + '" type="button" data-tpl="' + i + '"><span class="txt"><b>' + esc(pr.name) + "</b> " + esc(pr.prompt) + "</span></button>";
      }).join("");
    sheet.innerHTML =
      '<div class="grab"></div>' +
      '<h3 class="sheet-title">' + esc(t("tplTitle")) + "</h3>" +
      '<p class="sheet-sub">' + esc(t("tplSub")) + "</p>" +
      '<div class="tpl-list">' + rows + "</div>" +
      '<p class="fld-label">' + esc(t("tplCustom")) + "</p>" +
      '<textarea id="tplCustomInput" class="input" rows="3">' + esc(chat.systemPrompt || "") + "</textarea>" +
      '<div class="git-foot"><button id="btnTplSave" class="btn-primary-sm" type="button">' + esc(t("tplSaveUse")) + '</button>' +
      '<button id="btnTplClose" class="btn-ghost-full" type="button">' + esc(t("tplClose")) + "</button></div>";
    sheet.hidden = false;
    var picked = null;
    sheet.querySelectorAll("[data-tpl]").forEach(function (el) {
      el.addEventListener("click", function () {
        sheet.querySelectorAll("[data-tpl]").forEach(function (x) { x.classList.remove("sel"); });
        el.classList.add("sel");
        var k = el.getAttribute("data-tpl");
        picked = k === "none" ? { name: "", prompt: "" } : presets[parseInt(k, 10)];
        $("tplCustomInput").value = picked.prompt;
      });
    });
    $("btnTplSave").addEventListener("click", function () {
      var custom = $("tplCustomInput").value.trim();
      if (picked) saveTpl(chat, picked.name, picked.prompt);
      else saveTpl(chat, "", custom);
      sheet.hidden = true;
    });
    $("btnTplClose").addEventListener("click", function () { sheet.hidden = true; });
  }
  // Export to PDF (mockup): render the chat as a clean print page
  // and open the browser print dialog, where the user saves it as
  // PDF. No fake PDF bytes are generated.
  function exportChatPdf() {
    var chat = activeChat();
    if (!chat) return;
    var body = chat.messages.map(function (m) {
      var who = m.role === "user" ? t("you") : (m.role === "assistant" ? t("answeredBy") : m.role);
      return "<h2>" + esc(who) + "</h2><p>" + esc(m.content || "").replace(/\n/g, "<br>") + "</p>";
    }).join("");
    var w = window.open("", "_blank");
    if (!w) { toast(t("exportDone")); return; }
    w.document.write("<!DOCTYPE html><html><head><meta charset=\"utf-8\"><title>" + esc(chatTitle(chat) || "Meguri") + "</title><style>body{font-family:sans-serif;max-width:700px;margin:32px auto;padding:0 16px;line-height:1.6}h1{font-size:20px}h2{font-size:14px;margin:24px 0 4px}p{white-space:pre-wrap}</style></head><body><h1>" + esc(chatTitle(chat) || "Meguri") + "</h1>" + body + "</body></html>");
    w.document.close();
    w.focus();
    w.print();
  }

  /* ---------------- local auth gate ----------------
     Shown instead of the app while a local account exists and this
     browser has no session. Views: login / register / seed (shown
     once after register) / forgot (seed recovery) / sync (QR or
     6-digit code from a signed-in device). Generate never appears
     here: tokens are created only in Settings > Account & Sync. */
  function showAuthGate(view) {
    S.gateVisible = true; S.gateView = view || "login";
    stopQrScan();
    $("authGate").hidden = false;
    $("app").hidden = true;
    renderAuthGate();
  }
  function hideAuthGate() {
    S.gateVisible = false; S.gateSeed = null; S._gatePw = null;
    stopQrScan(); stopPairTimer();
    $("authGate").hidden = true;
    $("app").hidden = false;
  }
  function enterApp() {
    hideAuthGate();
    api("/api/v3/auth/status").then(function (st) { S.auth = st; }).catch(function () {});
    loadDashboard();
  }
  function copyText(txt) {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      return navigator.clipboard.writeText(txt).then(function () { toast(t("copied")); })
        .catch(function () { toast(t("copied")); });
    }
    var ta = document.createElement("textarea");
    ta.value = txt; document.body.appendChild(ta); ta.select();
    try { document.execCommand("copy"); } catch (e) {}
    document.body.removeChild(ta);
    toast(t("copied"));
    return Promise.resolve();
  }
  function downloadFile(name, text) {
    var blob = new Blob([text], { type: "application/json" });
    var url = URL.createObjectURL(blob);
    var a = document.createElement("a");
    a.href = url; a.download = name; document.body.appendChild(a); a.click();
    document.body.removeChild(a);
    setTimeout(function () { URL.revokeObjectURL(url); }, 1000);
  }
  function sha256Hex(str) {
    if (!window.crypto || !crypto.subtle) return Promise.reject(new Error("SHA-256 is not available in this browser"));
    return crypto.subtle.digest("SHA-256", new TextEncoder().encode(str)).then(function (buf) {
      return Array.prototype.map.call(new Uint8Array(buf), function (b) { return ("0" + b.toString(16)).slice(-2); }).join("");
    });
  }
  function hexToBase64(hex) {
    var bin = "";
    for (var i = 0; i < hex.length; i += 2) bin += String.fromCharCode(parseInt(hex.substr(i, 2), 16));
    return btoa(bin);
  }
  function setGateMsg(msg, kind) {
    var el = $("authMsg");
    if (!el) return;
    el.textContent = msg || "";
    el.className = "auth-msg" + (kind ? " " + kind : "");
  }
  function gateErr(e) {
    if (e && e.code === "invalid_credentials") return t("authInvalidCreds");
    if (e && e.code === "wrong_code") return t("authWrongCode");
    if (e && e.code === "wrong_account") return t("authWrongAccount");
    if (e && e.code === "no_active_token") return t("authSyncNoToken");
    return (e && e.message) || t("errSend", { e: "" });
  }
  function seedGridHtml(seed) {
    return '<div class="seed-grid">' + seed.split(" ").map(function (w, i) {
      return '<span class="seed-word"><i>' + (i + 1) + "</i>" + esc(w) + "</span>";
    }).join("") + "</div>";
  }
  function renderAuthGate() {
    var gate = $("authGate");
    var view = S.gateView;
    var logo = '<img class="brand-logo" src="icons/meguri-logo-light.webp" alt="Meguri logo" data-logo-light="icons/meguri-logo-light.webp" data-logo-dark="icons/meguri-logo-dark.webp">';
    var top = '<div class="auth-gate-top">' +
      '<button class="icon-btn" type="button" id="gateLang" aria-label="Language">🌐</button>' +
      '<button class="icon-btn" type="button" id="gateTheme" aria-label="Theme">◐</button></div>';
    var head = '<div class="auth-logo">' + logo + "<h1>" + esc(t("authGateTitle")) + "</h1><p>" + esc(t("authGateSub")) + "</p></div>";
    var notice = '<p class="notice info">' + esc(t("authNotice")) + "</p>";
    var body = "";
    if (view === "register") {
      body =
        '<form class="auth-form" id="gateForm">' +
        '<label class="fld"><span>' + esc(t("authName")) + '</span><input class="input" id="gName" type="text" autocomplete="name"></label>' +
        '<label class="fld"><span>' + esc(t("authEmail")) + '</span><input class="input" id="gEmail" type="email" autocomplete="email" required></label>' +
        '<label class="fld"><span>' + esc(t("authPassword")) + '</span><input class="input" id="gPass" type="password" autocomplete="new-password" required></label>' +
        '<label class="fld"><span>' + esc(t("authPasswordConfirm")) + '</span><input class="input" id="gPass2" type="password" autocomplete="new-password" required></label>' +
        '<p class="auth-msg" id="authMsg"></p>' +
        '<button class="btn primary" type="submit">' + esc(t("authRegisterBtn")) + "</button></form>" +
        '<div class="auth-links"><button type="button" data-gate="login">' + esc(t("authToLogin")) + "</button></div>";
    } else if (view === "seed") {
      body =
        "<h2 style=\"text-align:center;margin:0\">" + esc(t("authSeedTitle")) + "</h2>" +
        '<p class="auth-hint" style="text-align:center">' + esc(t("authSeedSub")) + "</p>" +
        seedGridHtml(S.gateSeed || "") +
        '<p class="notice">' + esc(t("authSeedWarn")) + "</p>" +
        '<div class="row"><button class="btn" type="button" id="gCopySeed">' + esc(t("authSeedCopy")) + "</button>" +
        '<button class="btn" type="button" id="gNewSeed">' + esc(t("authSeedNew")) + "</button></div>" +
        '<p class="auth-msg" id="authMsg"></p>' +
        '<button class="btn primary" type="button" id="gSeedDone" style="width:100%;min-height:46px">' + esc(t("authSeedSaved")) + "</button>";
    } else if (view === "forgot") {
      body =
        "<h2 style=\"text-align:center;margin:0\">" + esc(t("authForgotTitle")) + "</h2>" +
        '<p class="auth-hint" style="text-align:center">' + esc(t("authForgotSub")) + "</p>" +
        '<form class="auth-form" id="gateForm">' +
        '<label class="fld"><span>' + esc(t("authEmail")) + '</span><input class="input" id="gEmail" type="email" autocomplete="email" required></label>' +
        '<label class="fld"><span>' + esc(t("authForgotSeedPh")) + '</span><textarea class="input" id="gSeed" rows="2" autocomplete="off" required></textarea></label>' +
        '<label class="fld"><span>' + esc(t("authNewPassword")) + '</span><input class="input" id="gPass" type="password" autocomplete="new-password" required></label>' +
        '<p class="auth-msg" id="authMsg"></p>' +
        '<button class="btn primary" type="submit">' + esc(t("authResetBtn")) + "</button></form>" +
        '<div class="auth-links"><button type="button" data-gate="login">' + esc(t("authBackLogin")) + "</button></div>";
    } else if (view === "sync") {
      body = renderGateSync();
    } else {
      body =
        '<form class="auth-form" id="gateForm">' +
        '<label class="fld"><span>' + esc(t("authEmail")) + '</span><input class="input" id="gEmail" type="email" autocomplete="email" required></label>' +
        '<label class="fld"><span>' + esc(t("authPassword")) + '</span><input class="input" id="gPass" type="password" autocomplete="current-password" required></label>' +
        '<p class="auth-msg" id="authMsg"></p>' +
        '<button class="btn primary" type="submit">' + esc(t("authLoginBtn")) + "</button></form>" +
        '<div class="auth-links"><button type="button" data-gate="register">' + esc(t("authToRegister")) + "</button>" +
        '<button type="button" data-gate="forgot">' + esc(t("authForgot")) + "</button>" +
        '<button type="button" data-gate="sync">' + esc(t("authSyncLink")) + "</button></div>";
    }
    gate.innerHTML = top + '<div class="auth-card">' + head + notice + body + "</div>";
    $("gateLang").addEventListener("click", cycleLang);
    $("gateTheme").addEventListener("click", cycleTheme);
    applyTheme();
    gate.querySelectorAll("[data-gate]").forEach(function (b) {
      b.addEventListener("click", function () { S.gateView = b.getAttribute("data-gate"); renderAuthGate(); });
    });
    wireGateView(view);
  }
  function renderGateSync() {
    var tab = S.gateSyncTab;
    var seg = '<div class="seg" role="tablist">' +
      '<button type="button" data-synctab="qr"' + (tab === "qr" ? ' class="on"' : "") + ">" + esc(t("authSyncTabQr")) + "</button>" +
      '<button type="button" data-synctab="code"' + (tab === "code" ? ' class="on"' : "") + ">" + esc(t("authSyncTabCode")) + "</button>" +
      '<button type="button" data-synctab="email"' + (tab === "email" ? ' class="on"' : "") + ">" + esc(t("authSyncTabEmail")) + "</button></div>";
    var panel = "";
    if (tab === "email") {
      panel = '<div class="qr-box"><span>' + esc(t("authSyncEmailInfo")) + "</span></div>";
    } else if (tab === "qr") {
      panel =
        '<div class="qr-box"><b>' + esc(t("authSyncTabQr")) + "</b><span>" + esc(t("authSyncQrNote")) + "</span>" +
        '<button class="btn primary" type="button" id="gScanQr">' + esc(t("authSyncScanBtn")) + "</button>" +
        '<video id="gScanVideo" class="auth-video" hidden playsinline></video>' +
        '<button class="btn" type="button" id="gStopScan" hidden>' + esc(t("cancel")) + "</button>" +
        '<span id="gScanHint">' + esc(t("authSyncScanUnsupported")) + "</span>" +
        '<input class="input" id="gQrPaste" type="text" autocomplete="off" placeholder="' + esc(t("authSyncQrPastePh")) + '" style="width:100%"></div>';
    } else {
      panel =
        '<form class="auth-form" id="gateForm">' +
        '<label class="fld"><span>' + esc(t("authSyncCodeLabel")) + '</span><input class="input" id="gCode" type="text" inputmode="numeric" autocomplete="one-time-code" maxlength="6" placeholder="••••••" required></label>' +
        '<p class="auth-hint">' + esc(t("authSyncCodeHint")) + "</p>" +
        '<label class="fld"><span>' + esc(t("authSyncEmailLabel")) + '</span><input class="input" id="gSyncEmail" type="email" autocomplete="email"></label>' +
        '<label class="fld"><span>' + esc(t("authSyncOldAddr")) + '</span><input class="input" id="gOrigin" type="text" autocomplete="off" value="' + esc(window.location.origin) + '"></label>' +
        '<p class="auth-hint">' + esc(t("authSyncOldAddrHint")) + "</p>" +
        '<p class="auth-msg" id="authMsg"></p>' +
        '<button class="btn primary" type="submit">' + esc(t("authSyncConnectBtn")) + "</button></form>";
    }
    return "<h2 style=\"text-align:center;margin:0\">" + esc(t("authSyncTitle")) + "</h2>" +
      '<p class="auth-hint" style="text-align:center">' + esc(t("authSyncSub")) + "</p>" + seg +
      '<div style="margin-top:14px">' + panel + "</div>" +
      (tab === "code" ? "" : '<p class="auth-msg" id="authMsg"></p>') +
      '<div class="auth-links"><button type="button" data-gate="login">' + esc(t("authBackLogin")) + "</button></div>";
  }
  function wireGateView(view) {
    var form = $("gateForm");
    if (view === "login" && form) {
      form.addEventListener("submit", function (e) {
        e.preventDefault();
        setGateMsg(t("loading"));
        apiPost("/api/v3/auth/login", { email: $("gEmail").value.trim(), password: $("gPass").value }).then(function () {
          S._gatePw = $("gPass").value;
          enterApp();
        }).catch(function (err) { setGateMsg(gateErr(err), "err"); });
      });
    }
    if (view === "register" && form) {
      form.addEventListener("submit", function (e) {
        e.preventDefault();
        var email = $("gEmail").value.trim(), pass = $("gPass").value, pass2 = $("gPass2").value;
        if (email.indexOf("@") < 1) { setGateMsg(t("authEmailInvalid"), "err"); return; }
        if (pass.length < 8) { setGateMsg(t("authPasswordMin"), "err"); return; }
        if (pass !== pass2) { setGateMsg(t("authPasswordsNoMatch"), "err"); return; }
        setGateMsg(t("loading"));
        apiPost("/api/v3/auth/register", { name: $("gName").value.trim(), email: email, password: pass }).then(function (r) {
          S._gatePw = pass;
          S.gateSeed = r.seed_phrase || "";
          S.gateView = "seed";
          renderAuthGate();
        }).catch(function (err) { setGateMsg(gateErr(err), "err"); });
      });
    }
    if (view === "seed") {
      $("gCopySeed").addEventListener("click", function () { copyText(S.gateSeed || ""); });
      $("gNewSeed").addEventListener("click", function () {
        if (!S._gatePw) { setGateMsg(t("authInvalidCreds"), "err"); return; }
        apiPost("/api/v3/auth/seed/regenerate", { password: S._gatePw }).then(function (r) {
          S.gateSeed = r.seed_phrase || "";
          renderAuthGate();
        }).catch(function (err) { setGateMsg(gateErr(err), "err"); });
      });
      $("gSeedDone").addEventListener("click", function () { enterApp(); });
    }
    if (view === "forgot" && form) {
      form.addEventListener("submit", function (e) {
        e.preventDefault();
        var pass = $("gPass").value;
        if (pass.length < 8) { setGateMsg(t("authPasswordMin"), "err"); return; }
        setGateMsg(t("loading"));
        apiPost("/api/v3/auth/recover", {
          email: $("gEmail").value.trim(), seed_phrase: $("gSeed").value, new_password: pass
        }).then(function (r) {
          setGateMsg(t("authResetDone") + ((r && r.warning) ? " " + t("accountPwOldBackup") : ""), "ok");
          setTimeout(function () { S.gateView = "login"; renderAuthGate(); }, 1600);
        }).catch(function (err) { setGateMsg(gateErr(err), "err"); });
      });
    }
    if (view === "sync") {
      $("authGate").querySelectorAll("[data-synctab]").forEach(function (b) {
        b.addEventListener("click", function () { S.gateSyncTab = b.getAttribute("data-synctab"); renderAuthGate(); });
      });
      var scanBtn = $("gScanQr");
      if (scanBtn) {
        if (window.BarcodeDetector) { var hint = $("gScanHint"); if (hint) hint.hidden = true; }
        scanBtn.addEventListener("click", function () { startQrScan(); });
        $("gStopScan").addEventListener("click", function () { stopQrScan(); renderAuthGate(); });
        $("gQrPaste").addEventListener("change", function () {
          var m = /code=(\d{6})/.exec($("gQrPaste").value || "");
          if (m) redeemFromGate(m[1], "");
        });
      }
      if (form) {
        form.addEventListener("submit", function (e) {
          e.preventDefault();
          var code = ($("gCode").value || "").replace(/[\s-]/g, "");
          redeemFromGate(code, $("gSyncEmail").value.trim());
        });
      }
    }
  }
  function redeemFromGate(code, email) {
    if (!/^\d{6}$/.test(code)) { setGateMsg(t("authWrongCode"), "err"); return; }
    var origin = ($("gOrigin") && $("gOrigin").value.trim()) || window.location.origin;
    setGateMsg(t("loading"));
    redeemOnOldDevice(origin, code, email).then(function () {
      setGateMsg(t("authSyncDone"), "ok");
      setTimeout(enterApp, 1200);
    }).catch(function (err) { setGateMsg(gateErr(err), "err"); });
  }
  // Redeem on the OLD device's server, then restore the encrypted
  // snapshot on THIS device's server. The redeem call is cross-origin
  // on a real second device (same Wi-Fi); the server answers it with
  // CORS headers because the 6-digit code is the credential and the
  // snapshot is encrypted with a key derived from that code.
  function redeemOnOldDevice(origin, code, email) {
    var base = origin.replace(/\/$/, "");
    return fetch(base + "/api/v3/auth/pair/redeem", {
      method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ code: code, email: email || "" })
    }).then(function (res) {
      return res.json().catch(function () { return {}; }).then(function (body) {
        if (!res.ok) {
          var e = new Error((body.error && body.error.message) || res.statusText);
          e.code = body.error && body.error.code;
          throw e;
        }
        return body;
      });
    }).then(function (body) {
      if (!body.snapshot) throw new Error("no snapshot in redeem response");
      return sha256Hex("meguri-pair-v1:" + code).then(function (hex) {
        // C24: pass the old device's origin so this device stores
        // the sync credential from the snapshot and can pull/push
        // incremental deltas from it afterwards without re-pairing.
        return apiPost("/api/v3/auth/backup/import", { snapshot: body.snapshot, key: hexToBase64(hex), peer_origin: base });
      });
    });
  }
  var _scanStream = null, _scanRaf = 0;
  function stopQrScan() {
    if (_scanRaf) { cancelAnimationFrame(_scanRaf); _scanRaf = 0; }
    if (_scanStream) { _scanStream.getTracks().forEach(function (tr) { tr.stop(); }); _scanStream = null; }
  }
  function startQrScan() {
    var video = $("gScanVideo");
    if (!video || !window.BarcodeDetector || !navigator.mediaDevices || !navigator.mediaDevices.getUserMedia) {
      setGateMsg(t("authSyncScanUnsupported"), "err");
      return;
    }
    setGateMsg(t("loading"));
    navigator.mediaDevices.getUserMedia({ video: { facingMode: "environment" } }).then(function (stream) {
      _scanStream = stream;
      video.srcObject = stream;
      video.hidden = false;
      $("gStopScan").hidden = false;
      video.play();
      var detector = new BarcodeDetector({ formats: ["qr_code"] });
      var tick = function () {
        if (!_scanStream) return;
        detector.detect(video).then(function (codes) {
          if (!_scanStream) return;
          if (codes && codes.length) {
            var raw = codes[0].rawValue || "";
            var m = /code=(\d{6})/.exec(raw);
            if (m) { stopQrScan(); redeemFromGate(m[1], ""); return; }
            setGateMsg(t("authWrongCode"), "err");
            stopQrScan();
            return;
          }
          _scanRaf = requestAnimationFrame(tick);
        }).catch(function () { _scanRaf = requestAnimationFrame(tick); });
      };
      _scanRaf = requestAnimationFrame(tick);
    }).catch(function () { setGateMsg(t("authSyncScanUnsupported"), "err"); });
  }

  /* ---------------- settings: router ---------------- */
  function goSettings(sub, arg) {
    location.hash = "#/settings" + (sub ? "/" + sub : "") + (arg ? "/" + encodeURIComponent(arg) : "");
  }
  function parseHash() {
    var h = location.hash || "#/";
    var parts = h.replace(/^#\//, "").split("/").filter(function (x) { return x !== ""; });
    if (parts[0] === "settings") {
      S.view = "page"; S.page = parts[1] || "menu"; S.pageArg = parts[2] ? decodeURIComponent(parts[2]) : null;
      // #/settings/provider/<id>/add is the add-account page, not the detail.
      if (S.page === "provider" && parts[3] === "add") S.page = "addaccount";
    } else if (parts[0] === "compare") {
      S.view = "page"; S.page = "compare"; S.pageArg = null;
    } else {
      S.view = "chat"; S.page = null; S.pageArg = null;
    }
  }
  function renderView() {
    parseHash();
    showView(S.view);
    if (S.view === "page") renderPage();
    else renderChat();
  }
  function renderAll() { renderChrome(); renderView(); }
  function menuItem(icon, title, sub, hash, color) {
    return '<button class="menu-item" type="button" data-go="' + esc(hash) + '">' +
      '<span class="mi-ic"' + (color ? ' style="background:' + esc(color) + '"' : "") + ">" + icon + "</span>" +
      '<span class="mi-tx"><b>' + esc(title) + "</b><span>" + esc(sub) + "</span></span>" +
      '<span class="mi-go">›</span></button>';
  }
  function renderPage() {
    var body = $("pageBody");
    var title = $("pageTitle");
    var back = $("btnBack");
    var pages = {
      menu: [t("settingsTitle"), renderSettingsMenu],
      providers: [t("providersTitle"), renderProvidersPage],
      provider: [t("providersTitle"), renderProviderDetail],
      addaccount: [t("addAccountTitle"), renderAddAccount],
      custom: [t("addCustomProvider"), renderCustomProvider],
      quota: [t("quotaTitle"), renderQuotaPage],
      budget: [t("budgetTitle"), renderBudgetPage],
      rotation: [t("rotationTitle"), renderRotationPage],
      memory: [t("memoryTitle"), renderMemoryPage],
      appearance: [t("appearanceTitle"), renderAppearancePage],
      data: [t("dataTitle"), renderDataPage],
      about: [t("aboutTitle"), renderAboutPage],
      tokensaver: [t("tokenSaverTitle"), renderTokenSaverPage],
      integrations: [t("integTitle"), renderIntegrationsPage],
      account: [t("accountTitle"), renderAccountPage],
      translator: [t("translatorTitle"), renderTranslatorPage],
      conversation: [t("secConversation"), renderConversationPage],
      proxy: [t("proxyTitle"), renderProxyPage],
      compare: [t("compareTitle"), renderComparePage]
    };
    var p = pages[S.page] || pages.menu;
    if (S.page === "menu") {
      title.innerHTML = esc(p[0]) + '<span class="jp-accent">設定</span>';
      back.innerHTML = "✕";
      back.style.visibility = "visible";
    } else {
      // Mockup sub-page header: a plain chevron ‹, no "Back" text/button.
      title.textContent = p[0];
      back.innerHTML = "‹";
      back.style.visibility = "visible";
    }
    body.innerHTML = "";
    p[1](body);
    // Issue 5: every Settings / sub-menu entry starts at the top.
    // .page-body keeps its scrollTop when innerHTML is replaced, so
    // entering a new page landed mid-page and had to be scrolled up
    // by hand. Scroll only on navigation (page/arg changed), not on
    // re-renders of the same page (toggles, refreshes).
    var pageKey = (S.page || "") + "/" + (S.pageArg || "");
    if (S._lastPageKey !== pageKey) {
      S._lastPageKey = pageKey;
      body.scrollTop = 0;
      window.scrollTo(0, 0);
      var main = document.querySelector(".main");
      if (main) main.scrollTop = 0;
    }
    body.querySelectorAll("[data-go]").forEach(function (el) {
      el.addEventListener("click", function () { location.hash = el.getAttribute("data-go"); });
    });
  }
  /* ---------------- model comparison ---------------- */
  function renderComparePage(body) {
    var c = S.compare;
    var enabledModels = S.models.filter(function (m) { return m.enabled !== false; });
    var options = function (sel) {
      var html = '<option value="">' + esc(t("compareNoModel")) + "</option>";
      enabledModels.forEach(function (m) {
        html += '<option value="' + esc(m.id) + '"' + (m.id === sel ? " selected" : "") + ">" + esc(m.owned_by + " / " + m.id) + "</option>";
      });
      return html;
    };
    body.innerHTML = '<div class="card"><p>' + esc(t("compareSub")) + "</p>" +
      '<textarea id="cmpPrompt" class="input" rows="3" placeholder="' + esc(t("comparePromptPh")) + '">' + esc(c.prompt) + "</textarea>" +
      '<div class="row"><label>' + esc(t("compareModel", { n: 1 })) + ' <select id="cmpModel0" class="input">' + options(c.models[0]) + "</select></label></div>" +
      '<div class="row"><label>' + esc(t("compareModel", { n: 2 })) + ' <select id="cmpModel1" class="input">' + options(c.models[1]) + "</select></label></div>" +
      '<div class="row"><label>' + esc(t("compareModel", { n: 3 })) + ' <select id="cmpModel2" class="input">' + options(c.models[2] || "") + "</select></label></div>" +
      '<div class="row"><button id="cmpRun" class="btn primary" type="button"' + (c.running ? " disabled" : "") + ">" + esc(c.running ? t("compareRunning") : t("compareRun")) + "</button></div>" +
      (c.error ? '<p class="notice bad">' + esc(c.error) + "</p>" : "") +
      '</div><div id="cmpResults">' + compareResultsHtml() + "</div>";
    $("cmpPrompt").addEventListener("input", function (e) { c.prompt = e.target.value; });
    ["cmpModel0", "cmpModel1", "cmpModel2"].forEach(function (id, i) {
      $(id).addEventListener("change", function (e) { c.models[i] = e.target.value; });
    });
    $("cmpRun").addEventListener("click", runCompare);
    body.querySelectorAll("[data-continue]").forEach(function (b) {
      b.addEventListener("click", function () { continueWithResult(parseInt(b.getAttribute("data-continue"), 10)); });
    });
  }
  function compareResultsHtml() {
    var c = S.compare;
    if (!c.results) return '<p class="empty">' + esc(t("compareEmpty")) + "</p>";
    return '<div class="compare-grid">' + c.results.map(function (r, i) {
      var inner = "";
      if (r.error) inner = '<p class="notice bad">' + esc(t("compareFailed")) + ": " + esc(r.error) + "</p>";
      else inner = '<div class="msg-text">' + esc(r.content || "") + "</div>";
      return '<div class="compare-col card"><div class="row between"><b>' + esc(r.model) + "</b><span>" + esc(r.provider || "") + " · " + esc(t("compareLatency", { n: r.latency_ms || 0 })) + "</span></div>" +
        inner +
        (r.error ? "" : '<div class="row"><button class="btn small primary" type="button" data-continue="' + i + '">' + esc(t("compareContinue")) + "</button></div>") +
        "</div>";
    }).join("") + "</div>";
  }
  function runCompare() {
    var c = S.compare;
    var models = [];
    c.models.forEach(function (m) { if (m && models.indexOf(m) < 0) models.push(m); });
    if (models.length < 2) { c.error = t("compareNeedModels"); renderPage(); return; }
    if (!c.prompt.trim()) { c.error = t("comparePromptPh"); renderPage(); return; }
    c.running = true; c.error = ""; c.results = null; renderPage();
    var payload = { prompt: c.prompt, models: models };
    var chat = activeChat();
    if (chat && !chat.incognito && chat._server) payload.chat_id = chat.id;
    apiPost("/api/v3/compare", payload).then(function (r) {
      c.results = r.results || []; c.running = false; renderPage();
    }).catch(function (err) {
      c.running = false; c.error = err.message; renderPage();
    });
  }
  // continueWithResult starts (or continues) a chat with the chosen
  // answer: the prompt + the chosen reply are saved as messages,
  // the model switches to the winner, and the chat view opens.
  function continueWithResult(i) {
    var c = S.compare;
    var r = c.results && c.results[i];
    if (!r) return;
    S.model = r.model; LS.set("meguri.model", S.model);
    var chat = activeChat();
    if (!chat || chat.incognito) { newChat(false); chat = activeChat(); }
    var save = function () {
      return apiPost("/api/v3/chats/" + encodeURIComponent(chat.id) + "/messages", { role: "user", content: c.prompt }).then(function () {
        return apiPost("/api/v3/chats/" + encodeURIComponent(chat.id) + "/messages", { role: "assistant", content: r.content || "", provider: r.provider || "", account_id: r.account_id || "", model: r.model });
      });
    };
    var go = function () {
      chat._loaded = false;
      location.hash = "#/";
      toast(t("compareSaved", { m: r.model }));
      loadChatMessages(chat);
      renderAll();
    };
    var p = chat._server ? save() : syncChatToServer(chat).then(save);
    p.then(go).catch(function (err) { toast(t("errSend", { e: err.message })); });
  }

  // A7: mockup groups — Akun (1), Provider (provider, kuota, biaya,
  // fallback, translator), Koneksi (integrasi, jaringan), Chat
  // (percakapan, memori, hemat), Aplikasi (tampilan, data, tentang).
  // A8: the Remaining Quota tile shows remaining tokens, not used.
  function renderSettingsMenu(body) {
    var spent = S.budget ? (S.budget.spent || 0) : 0;
    var langName = { en: "English", id: "Bahasa Indonesia", ja: "日本語" }[S.lang];
    var ver = S.health ? (S.health.version || "v0.3.0-dev") : "v0.3.0-dev";
    var quotaSub;
    if (S.quota && (S.quota.total_limit || 0) > 0) {
      quotaSub = t("secQuotaSub", { n: fmtNum(Math.max(0, S.quota.total_limit - (S.quota.total_used || 0))) });
    } else {
      quotaSub = t("secQuotaSubUnknown");
    }
    var group = function (title, items) {
      return '<p class="menu-group">' + esc(title) + '</p><div class="menu-card">' + items.join("") + "</div>";
    };
    // Mockup menu icons: line SVGs in coloured tiles (same paths as the
    // mockup), not emoji. Colours match the mockup per row.
    var ic = function (paths) { return '<svg viewBox="0 0 24 24">' + paths + "</svg>"; };
    body.innerHTML =
      group(t("groupAccounts"), [
        menuItem(ic('<circle cx="12" cy="8" r="3.6"/><path d="M5 20c.8-3.2 3.6-5 7-5s6.2 1.8 7 5"/>'), t("secAccount"), t("secAccountSub"), "#/settings/account", "#5856d6")
      ]) +
      group(t("groupProvider"), [
        menuItem(ic('<path d="M9 2.5V8M15 2.5V8"/><path d="M6.5 8h11V11a5.5 5.5 0 0 1-11 0Z"/><path d="M12 16.5V21"/>'), t("secProviders"), t("secProvidersSub", { n: providerCount() }), "#/settings/providers", "#007aff"),
        menuItem(ic('<path d="M4 20v-6M10 20V5M16 20v-9M21 20H3"/>'), t("secQuota"), quotaSub, "#/settings/quota", "#ff9500"),
        menuItem(ic('<rect x="3" y="6" width="18" height="13" rx="3"/><path d="M3 10h18M7 15h4"/>'), t("secBudget"), t("secBudgetSub", { n: money(spent) }), "#/settings/budget", "#34c759"),
        menuItem(ic('<path d="m17 2 4 4-4 4"/><path d="M3 11v-1a4 4 0 0 1 4-4h14"/><path d="m7 22-4-4 4-4"/><path d="M21 13v1a4 4 0 0 1-4 4H3"/>'), t("secRotation"), t("secRotationSub", { n: providerCount() }), "#/settings/rotation", "#5ac8fa"),
        menuItem(ic('<path d="M5 8l6 6M4 14l6-6 2-3M2 5h12M7 2v3"/><path d="m12 21 4.5-10L21 21M13.8 17h5.4"/>'), t("secTranslator"), t("secTranslatorSub"), "#/settings/translator", "#af52de")
      ]) +
      group(t("groupConnections"), [
        menuItem(ic('<path d="M6 3v12"/><circle cx="18" cy="6" r="3"/><circle cx="6" cy="18" r="3"/><path d="M18 9a9 9 0 0 1-9 9"/>'), t("secIntegrations"), t("secIntegrationsSub", { n: integConnectedCount() }), "#/settings/integrations", "#3a3a3c"),
        menuItem(ic('<circle cx="12" cy="12" r="9"/><path d="M3 12h18M12 3c2.5 2.6 3.8 5.7 3.8 9S14.5 18.4 12 21c-2.5-2.6-3.8-5.7-3.8-9S9.5 5.6 12 3Z"/>'), t("secProxy"), t("secProxySub"), "#/settings/proxy", "#0a84ff")
      ]) +
      group(t("groupChat"), [
        menuItem(ic('<path d="M21 11.5a8.5 8.5 0 0 1-8.5 8.5c-1.3 0-2.5-.3-3.6-.8L3 20l1.8-5.9a8.5 8.5 0 1 1 16.2-2.6Z"/>'), t("secConversation"), t("secConversationSub"), "#/settings/conversation", "#ff2d55"),
        menuItem(ic('<rect x="6" y="6" width="12" height="12" rx="2.5"/><path d="M9 2.5V6m6-3.5V6M9 18v3.5m6-3.5v3.5M2.5 9H6m-3.5 6H6M18 9h3.5M18 15h3.5"/>'), t("secMemory"), t("secMemorySub"), "#/settings/memory", "#bf5af2"),
        menuItem(ic('<path d="m14 10 7-7"/><path d="M20 10h-6V4"/><path d="m3 21 7-7"/><path d="M4 14h6v6"/>'), t("secTokenSaver"), t("secTokenSaverSub"), "#/settings/tokensaver", "#00c7be")
      ]) +
      group(t("groupApp"), [
        menuItem(ic('<path d="M12 3s6.2 6.5 6.2 10.7a6.2 6.2 0 1 1-12.4 0C5.8 9.5 12 3 12 3Z"/>'), t("secAppearance"), t("secAppearanceSub", { l: langName }), "#/settings/appearance", "#64d2ff"),
        menuItem(ic('<ellipse cx="12" cy="5.5" rx="8" ry="3"/><path d="M4 5.5V12c0 1.7 3.6 3 8 3s8-1.3 8-3V5.5"/><path d="M4 12v6.5c0 1.7 3.6 3 8 3s8-1.3 8-3V12"/>'), t("secData"), t("secDataSub"), "#/settings/data", "#8e8e93"),
        menuItem(ic('<circle cx="12" cy="12" r="9"/><path d="M12 11v5M12 8h.01"/>'), t("secAbout"), t("secAboutSub", { v: ver }), "#/settings/about", "#5856d6")
      ]);
  }
  // A7: Conversation page (mockup "Percakapan"): suggestions toggle
  // (real, local), voice choice (stored locally, honestly noted as
  // not wired yet), language shortcut to the same setting as
  // Appearance & Language.
  function renderConversationPage(body) {
    var langName = { en: "English", id: "Bahasa Indonesia", ja: "日本語" };
    body.innerHTML =
      '<div class="set-card">' +
      '<div class="set-row"><span class="txt"><b>' + esc(t("suggestionsTitle")) + '</b><span>' + esc(t("suggestionsSub")) + '</span></span>' +
      '<label class="switch"><input type="checkbox" id="convChips"' + (S.showChips ? " checked" : "") + '><span class="tr"></span></label></div>' +
      '<div class="set-row"><span class="txt"><b>' + esc(t("convVoice")) + '</b><span>' + esc(t("convVoiceSub")) + '</span></span>' +
      '<span class="row" style="gap:6px"><button class="mini-btn" type="button" id="convVoiceTest">' + esc(t("voiceTest")) + '</button>' +
      '<select class="model-select" id="convVoiceSel">' +
      [["sakura", t("convVoiceSakura")], ["yoru", t("convVoiceYoru")], ["sora", t("convVoiceSora")]].map(function (v) {
        return '<option value="' + v[0] + '"' + (S.chatVoice === v[0] ? " selected" : "") + ">" + esc(v[1]) + "</option>";
      }).join("") + '</select></span></div>' +
      '<div class="set-row"><span class="txt"><b>' + esc(t("langTitle")) + '</b><span>' + esc(t("convLangNote")) + '</span></span>' +
      '<select class="model-select" id="convLangSelect">' +
      ["en", "id", "ja"].map(function (l) {
        return '<option value="' + l + '"' + (S.lang === l ? " selected" : "") + ">" + esc(langName[l]) + "</option>";
      }).join("") + '</select></div></div>';
    $("convChips").addEventListener("change", function (e) {
      S.showChips = e.target.checked; LS.set("meguri.chips", S.showChips); renderChips();
    });
    $("convVoiceSel").addEventListener("change", function (e) { S.chatVoice = e.target.value; LS.set("meguri.chatVoice", S.chatVoice); });
    $("convVoiceTest").addEventListener("click", function () { speakText(t("greetSub")); });
    $("convLangSelect").addEventListener("change", function (e) { setLang(e.target.value); });
  }

  /* ---------------- providers list ---------------- */
  // Mockup provider order: 10 featured providers first, then the rest
  // in mockup order (MORE_PROVIDERS), extras (anthropic, custom) last.
  var MOCKUP_PROVIDER_ORDER = ["gemini", "antigravity", "openai", "claudecode", "muse", "openrouter", "ollama", "groq", "qwen", "githubmodels", "deepseek", "mistral", "kimi", "cohere", "perplexity", "together", "fireworks", "cerebras", "sambanova", "grok", "metaai", "huggingface", "replicate", "azure", "bedrock", "vertex", "cloudflare", "nvidia", "blackbox", "kilo", "cursor", "windsurf", "codeium", "cody", "amazonq", "glm", "ernie", "dashscope", "doubao", "hunyuan", "minimax", "stepfun", "yi", "phi", "gemma", "llama", "falcon", "solar", "hyperbolic", "lepton", "novita", "deepinfra", "octoai", "ai21", "stability", "tabnine", "jetbrains", "mixtral", "commandr", "aya", "aleph", "anyscale", "runway", "elevenlabs", "midjourney"];
  function mockupProviderOrder(a, b) {
    var ia = MOCKUP_PROVIDER_ORDER.indexOf(a.id), ib = MOCKUP_PROVIDER_ORDER.indexOf(b.id);
    if (ia < 0) ia = 1000; if (ib < 0) ib = 1000;
    return ia - ib || (a.name < b.name ? -1 : a.name > b.name ? 1 : 0);
  }
  function renderProvidersPage(body) {
    var html = '<label class="prov-search-wrap"><span class="prov-search-ic">\u2315</span>' +
      '<input id="provSearch" class="prov-search" type="search" placeholder="' + esc(t("providersSearch")) + '" value="' + esc(S.provQuery) + '"></label>' +
      '<div class="prov-filters" role="group" aria-label="Filter">' +
      [["all", "filterAll"], ["connected", "filterConnected"], ["free", "filterFree"], ["sub", "filterSub"], ["cheap", "filterCheap"], ["paid", "filterPaid"]].map(function (f) {
        return '<button type="button" data-filter="' + f[0] + '"' + (S.provFilter === f[0] ? ' class="sel"' : "") + ">" + esc(t(f[1])) + "</button>";
      }).join("") + "</div>" +
      '<p class="prov-count" id="provCount"></p>' +
      '<div class="menu-card prov-list" id="provList"></div>' +
      '<button class="btn primary block" type="button" data-go="#/settings/custom" style="margin-top:10px">\uff0b ' + esc(t("addCustomProvider")) + "</button>" +
      '<p class="fld-note">' + esc(t("customProviderSub")) + "</p>" +
      '<div class="card"><div class="row between"><span><b>' + esc(t("provAutoSync")) + '</b><br><span style="font-size:12.5px;color:var(--muted)">' + esc(t("provAutoSyncSub")) + '</span></span>' +
      '<label class="switch"><input type="checkbox" id="provAutoSyncToggle" checked><span class="tr"></span></label></div>' +
      '<div class="row"><button class="btn" type="button" id="provRefreshAllBtn">' + esc(t("provRefreshAll")) + "</button></div></div>" +
      '<div class="card"><div class="row between"><span><b>' + esc(t("provDefaultModel")) + '</b><br><span style="font-size:12.5px;color:var(--muted)">' + esc(t("provDefaultModelSub")) + '</span></span>' +
      '<select class="input" id="provDefaultModelSel" style="width:auto">' +
      ["auto", "fast", "smart"].map(function (v) { return '<option value="' + v + '"' + (S.model === v ? " selected" : "") + ">" + esc(v === "auto" ? "Meguri Flash" : v === "fast" ? "Meguri Pro" : "Meguri Ringan") + "</option>"; }).join("") +
      "</select></div></div>" +
      '<div class="card"><p>' + esc(t("provRRNote")) + "</p></div>" +
      '<p class="fld-note">' + esc(t("provFootnote")) + "</p>";
    body.innerHTML = html;
    var draw = function () {
      var q = (S.provQuery || "").toLowerCase();
      var list = S.providers.filter(function (p) {
        if (q && (p.name + " " + p.id + " " + (p.description || "")).toLowerCase().indexOf(q) < 0) return false;
        var n = accountsFor(p.id).length;
        if (S.provFilter === "connected" && !n) return false;
        if (S.provFilter === "free" && p.tier !== "FREE") return false;
        if (S.provFilter === "sub" && p.tier !== "Subscription") return false;
        if (S.provFilter === "cheap" && p.tier !== "Cheap") return false;
        if (S.provFilter === "paid" && p.tier !== "Paid") return false;
        return true;
      }).sort(mockupProviderOrder);
      var totalAccounts = 0, connected = 0;
      S.providers.forEach(function (p) { var n = accountsFor(p.id).length; totalAccounts += n; if (n) connected++; });
      $("provCount").textContent = t("provShowing", { s: list.length, t: S.providers.length, c: connected, a: totalAccounts });
      var el = $("provList");
      if (!list.length) { el.innerHTML = '<p class="empty">' + esc(t("provModelsEmpty")) + "</p>"; return; }
      el.innerHTML = list.map(function (p) {
        var n = accountsFor(p.id).length;
        var rr = S.rotation && S.rotation.round_robin && S.rotation.round_robin[p.id];
        var firstModel = "";
        S.models.forEach(function (m) { if (!firstModel && m.owned_by === p.id) firstModel = m.id; });
        var sub = n ? t("accountsCount", { n: n }) + " \u00b7 " + esc(firstModel || "") : esc(t("provNoAccount"));
        var badges = '<span class="meta"><span class="pill tier">' + esc(p.tier) + "</span>" +
          ((p.risk_warning || "").indexOf("Deprecated") === 0 ? '<span class="pill deprecated">' + esc(t("provDeprecated")) + "</span>" : "") +
          ((p.risk_warning || "").indexOf("Unofficial") >= 0 ? '<span class="pill warn">' + esc(t("provUnofficialBan")) + "</span>" : "") +
          (n && rr ? '<span class="pill rr">' + esc(t("rrOn")) + "</span>" : "") +
          ((p.oauth_wired) ? '<span class="pill tier">' + esc(t("provAuthBoth")) + "</span>" : '<span class="pill tier">' + esc(t("provAuthKeyOnly")) + "</span>") +
          "</span>";
        return '<button class="menu-item prov-row" type="button" data-go="#/settings/provider/' + esc(p.id) + '">' +
          '<span class="prov-logo">' + logoHtml(p.id) + "</span>" +
          '<span class="mi-tx"><b>' + esc(p.name) + "</b><span>" + sub + "</span>" + badges + "</span>" +
          (n ? '<span class="pill ok">' + esc(t("provConnected")) + "</span>" : '<span class="pill off">' + esc(t("provNotYet")) + "</span>") +
          '<span class="mi-go">\u203a</span></button>';
      }).join("");
      el.querySelectorAll("[data-go]").forEach(function (b) {
        b.addEventListener("click", function () { location.hash = b.getAttribute("data-go"); });
      });
    };
    draw();
    $("provSearch").addEventListener("input", function (e) { S.provQuery = e.target.value; draw(); });
    body.querySelectorAll("[data-filter]").forEach(function (b) {
      b.addEventListener("click", function () { S.provFilter = b.getAttribute("data-filter"); renderPage(); });
    });
    body.querySelectorAll("[data-go]").forEach(function (b) {
      b.addEventListener("click", function () { location.hash = b.getAttribute("data-go"); });
    });
    var syncT = $("provAutoSyncToggle");
    if (syncT) syncT.addEventListener("change", function () {
      apiPost("/api/v3/models/sync", {}).then(function () { toast(t("refreshModels")); }).catch(function (e) { toast(t("errSend", { e: e.message })); });
    });
    var refBtn = $("provRefreshAllBtn");
    if (refBtn) refBtn.addEventListener("click", function () {
      apiPost("/api/v3/models/sync", {}).then(function () { return refreshAll(); }).then(function () { renderPage(); toast(t("refreshModels")); });
    });
    var sel = $("provDefaultModelSel");
    if (sel) sel.addEventListener("change", function (e) { S.model = e.target.value; LS.set("meguri.model", S.model); });
  }

  /* ---------------- provider detail ---------------- */
  function renderProviderDetail(body) {
    var p = providerById(S.pageArg);
    if (!p) { body.innerHTML = '<p class="empty">' + esc(t("provModelsEmpty")) + "</p>"; return; }
    var accts = accountsFor(p.id);
    var models = S.models.filter(function (m) { return m.owned_by === p.id; });
    var rrCfg = (S.rotation && S.rotation.configs && S.rotation.configs[p.id]) || null;
    var rrMode = (rrCfg && rrCfg.mode) || (S.rotation && S.rotation.round_robin && S.rotation.round_robin[p.id]) || "sequential";
    var rr = rrCfg ? !!rrCfg.enabled : !!(S.rotation && S.rotation.round_robin && S.rotation.round_robin[p.id]);
    var refreshSvg = '<svg class="ic sm" viewBox="0 0 24 24"><path d="M21 12a9 9 0 1 1-2.64-6.36"/><path d="M21 3v6h-6"/></svg>';
    var priceUpdated = "—";
    Object.keys(S.pricing[p.id] || {}).forEach(function (mid) {
      var u = (S.pricing[p.id][mid] || {}).updated_at;
      if (u && (priceUpdated === "—" || u > priceUpdated)) priceUpdated = fmtDate(u);
    });
    var html = "";
    html += '<div class="set-card"><div class="pd-head"><span class="p-logo">' + logoHtml(p.id) + '</span>' +
      '<span class="txt"><b>' + esc(p.name) + '</b><span>' + esc(p.description || "") + '</span></span></div>' +
      '<div class="meta" style="display:flex;gap:6px;flex-wrap:wrap;margin-top:10px">' +
      healthPill(p) + tierPill(p.tier) +
      (rr ? '<span class="pill rr">' + esc(t("rrOn")) + '</span>' : '') + '</div>' +
      (p.disabled ? '<p class="notice bad">' + esc(t("providerDisabled", { r: p.disabled_reason || "" })) + "</p>" : "") +
      '<div class="btn-row"><button class="btn-primary-sm" type="button" id="provTestBtn"' + (accts.length ? "" : " disabled") + '><svg class="ic" viewBox="0 0 24 24"><path d="M13 2 4.5 13.5H11L9.5 22 19 10h-6.5Z"/></svg>' + esc(t("provTest")) + "</button>" +
      '<button class="btn-ghost-full" type="button" id="provDisableAllBtn" style="width:auto;height:40px;padding:0 16px;font-size:.84rem">' + esc(p.disabled ? t("provEnableProvider") : t("pdDisableAll")) + "</button></div>" +
      '<p id="provTestResult">' + esc(S.lastProvTest || "") + "</p></div>";
    if (p.risk_warning) {
      html += '<div class="risk-note danger">' + warnSvg() + '<span>' + esc(p.risk_warning) + "</span></div>";
    }
    html += '<div class="sec-head"><p class="fld-label"><span>' + esc(t("provAccounts")) + '</span></p>' +
      '<button class="btn-primary-sm" type="button" data-go="#/settings/provider/' + esc(p.id) + '/add" style="height:36px"><svg class="ic" viewBox="0 0 24 24"><path d="M12 5v14M5 12h14"/></svg>' + esc(t("provAddAccount")) + "</button></div>" +
      '<div id="pdAccounts">';
    if (!accts.length) {
      html += '<div class="set-card"><p class="empty"><b>' + esc(t("provNoAccounts")) + "</b>" + esc(t("provNoAccountsSub")) + "</p></div>";
    } else {
      accts.forEach(function (a) { html += accountCardHtml(a); });
    }
    html += "</div>";
    html += '<p class="fld-label"><span>' + esc(t("provRr")) + '</span></p><div class="set-card">' +
      '<div class="set-row"><span class="txt"><b>' + esc(t("provRr")) + '</b><span>' + esc(t("provRrSub")) + '</span></span>' +
      '<label class="switch"><input type="checkbox" id="rrToggle"' + (rr ? " checked" : "") + '><span class="tr"></span></label></div>' +
      '<div class="set-row stack"><span class="txt"><b>' + esc(t("provRrMode")) + '</b><span>' + esc(t("provRrModeSub")) + '</span></span>' +
      '<span class="seg seg-wide seg-auto">' +
      [["sequential", t("provRrSeq")], ["random", t("provRrRand")], ["most-quota-first", t("provRrQuota")]].map(function (x) {
        return '<button type="button" data-rr-mode="' + x[0] + '"' + (rrMode === x[0] ? ' class="sel"' : "") + ">" + esc(x[1]) + "</button>";
      }).join("") + '</span></div>' +
      (accts.length ? accts.slice().sort(function (a, b) { return (a.round_robin || 0) - (b.round_robin || 0); }).map(function (a, k) {
        return '<div class="chain-row"><span class="ord">' + (k + 1) + '</span><span class="txt"><b>' + esc(a.nickname || a.name || a.email || a.id) + '</b><span>' + esc(a.email || a.auth_kind || "") + '</span></span></div>';
      }).join("") : "") +
      '<p class="fld-note" style="margin-bottom:8px">' + esc(t("pdRrNote")) + "</p></div>";
    html += '<div class="live-bar" style="margin-top:14px;margin-bottom:0"><span class="pill live"><i class="live-dot"></i>' + esc(t("pdLivePrice")) + '</span>' +
      '<span class="live-updated">' + esc(t("pdPriceNote", { d: priceUpdated })) + '</span>' +
      '<button type="button" class="mini-btn live-refresh" id="provPriceBtn">' + refreshSvg + esc(t("refreshPrices")) + '</button></div>';
    html += '<div class="sec-head"><p class="fld-label"><span>' + esc(t("provModelsAutoSync")) + '</span></p>' +
      '<button class="btn-primary-sm" type="button" id="provSyncBtn" style="height:36px">' + refreshSvg + esc(t("refreshModels")) + '</button></div>' +
      '<div class="set-card" style="margin-bottom:10px">' +
      '<div class="set-row"><span class="txt"><b>' + esc(t("pdAutoSync")) + '</b><span>' + esc(t("pdAutoSyncSub")) + '</span></span>' +
      '<label class="switch"><input type="checkbox" id="pdAutoSyncToggle" checked><span class="tr"></span></label></div>' +
      '<div class="sync-status">' + refreshSvg + '<span id="pdSyncText">' + esc(t("provModelsCount", { n: models.length })) + '</span></div></div>' +
      '<div class="set-card"><div class="row"><input id="modelSearch" class="input" type="search" placeholder="' + esc(t("provModelsSearch")) + '" value="' + esc(S.modelQuery) + '"></div>' +
      '<div id="modelGrid"></div></div>';
    var advThinking = p.thinking_level || "medium";
    var advHeaders = "";
    try { var hobj = JSON.parse(p.custom_headers || "{}"); advHeaders = Object.keys(hobj).map(function (k) { return k + ": " + hobj[k]; }).join("\n"); } catch (e) { advHeaders = ""; }
    html += '<p class="fld-label"><span>' + esc(t("pdAdvanced")) + '</span></p><div class="set-card">' +
      '<div class="set-row stack"><span class="txt"><b>' + esc(t("provCustomEndpoint")) + '</b><span>' + esc(t("provCustomEndpointSub")) + '</span></span>' +
      '<input class="adv-field" type="url" id="advEndpoint" placeholder="https://" value="' + esc(p.custom_endpoint || "") + '"></div>' +
      '<div class="set-row stack"><span class="txt"><b>' + esc(t("provCustomHeaders")) + '</b><span>' + esc(t("provCustomHeadersSub")) + '</span></span>' +
      '<textarea class="adv-field" id="advHeaders" rows="2" placeholder="Name: value">' + esc(advHeaders) + '</textarea></div>' +
      '<div class="set-row stack"><span class="txt"><b>' + esc(t("provThinking")) + '</b><span>' + esc(t("provThinkingSub")) + '</span></span>' +
      '<span class="seg seg-wide seg-auto">' +
      [["low", t("provThinkingLow")], ["medium", t("provThinkingMed")], ["high", t("provThinkingHigh")]].map(function (x) {
        return '<button type="button" data-adv-thinking="' + x[0] + '"' + (advThinking === x[0] ? ' class="sel"' : "") + ">" + esc(x[1]) + "</button>";
      }).join("") + '</span></div>' +
      '<div class="set-row"><span class="txt"><b>' + esc(t("provDisableProvider")) + '</b><span>' + esc(t("provDisableProviderSub")) + '</span></span>' +
      '<label class="switch"><input type="checkbox" id="advDisableProv"' + (p.disabled ? " checked" : "") + '><span class="tr"></span></label></div>' +
      '<div class="row"><button class="btn primary" type="button" id="advSave">' + esc(t("save")) + '</button><span id="advMsg" style="font-size:13px"></span></div></div>';
    html += '<p class="fld-label"><span>' + esc(t("pdActivity")) + '</span></p><div class="set-card" id="pdActivity"><p class="empty">' + esc(t("provActivityEmpty")) + '</p></div>';
    body.innerHTML = html;
    body.querySelectorAll("[data-go]").forEach(function (el) {
      el.addEventListener("click", function () { location.hash = el.getAttribute("data-go"); });
    });
    var testBtn = $("provTestBtn");
    if (testBtn) testBtn.addEventListener("click", function () {
      var a = accts.filter(function (x) { return x.enabled; })[0] || accts[0];
      if (!a) return;
      $("provTestResult").textContent = t("loading");
      apiPost("/api/v3/accounts/" + encodeURIComponent(a.id) + "/test", {}).then(function (r) {
        var txt = r.ok ? t("testOk") : t("testFail", { e: r.error || r.health || "" });
        S.lastProvTest = txt;
        $("provTestResult").textContent = txt;
        refreshAll().then(renderPage);
      }).catch(function (e) { S.lastProvTest = t("testFail", { e: e.message }); $("provTestResult").textContent = S.lastProvTest; });
    });
    // Disable-all / enable provider (mockup "Nonaktifkan semua
    // akun"): PATCH provider disabled flips the provider row and
    // every account on it (SetProviderDisabled, B05).
    var disBtn = $("provDisableAllBtn");
    if (disBtn) disBtn.addEventListener("click", function () {
      api("/api/v3/providers/" + encodeURIComponent(p.id), { method: "PATCH", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ disabled: !p.disabled }) })
        .then(function () { return refreshAll(); }).then(renderPage)
        .catch(function (e) { toast(t("errSend", { e: e.message })); });
    });
    // Round Robin on/off + mode (mockup card): POST /api/v3/rotation.
    var rrT = $("rrToggle");
    if (rrT) rrT.addEventListener("change", function () {
      apiPost("/api/v3/rotation", { provider_id: p.id, enabled: rrT.checked }).then(function () { return refreshAll(); }).then(renderPage)
        .catch(function (e) { toast(t("errSend", { e: e.message })); renderPage(); });
    });
    body.querySelectorAll("[data-rr-mode]").forEach(function (b) {
      b.addEventListener("click", function () {
        apiPost("/api/v3/rotation", { provider_id: p.id, mode: b.getAttribute("data-rr-mode") }).then(function () { return refreshAll(); }).then(renderPage)
          .catch(function (e) { toast(t("errSend", { e: e.message })); });
      });
    });
    // Advanced (mockup "Lanjutan"): endpoint + headers + thinking
    // level, saved in one PATCH /advanced call; the disable toggle
    // is the same provider-disabled switch as the header button.
    var advThinking = p.thinking_level || "medium";
    body.querySelectorAll("[data-adv-thinking]").forEach(function (b) {
      b.addEventListener("click", function () {
        advThinking = b.getAttribute("data-adv-thinking");
        body.querySelectorAll("[data-adv-thinking]").forEach(function (x) { x.classList.toggle("sel", x === b); });
      });
    });
    var advSaveBtn = $("advSave");
    if (advSaveBtn) advSaveBtn.addEventListener("click", function () {
      var headers = {};
      var bad = false;
      ($("advHeaders").value || "").split("\n").forEach(function (line) {
        var i = line.indexOf(":");
        if (i < 0) { if (line.trim()) bad = true; return; }
        var k = line.slice(0, i).trim(), v = line.slice(i + 1).trim();
        if (k) headers[k] = v;
      });
      if (bad) { $("advMsg").textContent = t("advHeadersBad"); return; }
      $("advMsg").textContent = t("loading");
      api("/api/v3/providers/" + encodeURIComponent(p.id) + "/advanced", { method: "PATCH", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ custom_endpoint: $("advEndpoint").value.trim(), custom_headers: headers, thinking_level: advThinking }) })
        .then(function () { return refreshAll(); }).then(function () { $("advMsg").textContent = t("saved"); renderPage(); })
        .catch(function (e) { $("advMsg").textContent = t("errSend", { e: e.message }); });
    });
    var advDis = $("advDisableProv");
    if (advDis) advDis.addEventListener("change", function () {
      api("/api/v3/providers/" + encodeURIComponent(p.id), { method: "PATCH", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ disabled: advDis.checked }) })
        .then(function () { return refreshAll(); }).then(renderPage)
        .catch(function (e) { toast(t("errSend", { e: e.message })); renderPage(); });
    });
    // Activity (mockup "Aktivitas terakhir"): real usage events
    // from GET /api/v3/activity, not a static empty line.
    api("/api/v3/activity?provider_id=" + encodeURIComponent(p.id) + "&limit=10").then(function (r) {
      var box = $("pdActivity");
      if (!box) return;
      S.lastUsed = r.last_used || {};
      var evs = r.events || [];
      if (!evs.length) { box.innerHTML = '<p class="empty">' + esc(t("provActivityEmpty")) + "</p>"; return; }
      box.innerHTML = evs.map(function (e) {
        var ok = e.success ? "✓" : "✕";
        return '<div class="set-row"><span class="txt"><b>' + esc(e.model || "") + '</b><span>' + esc(ok + " · " + (e.total_tokens || 0) + " tokens · " + (e.latency_ms || 0) + " ms" + (e.error ? " · " + e.error : "")) + '</span></span><span style="font-size:12px;color:var(--muted)">' + esc(fmtDate(new Date(e.created_at))) + "</span></div>";
      }).join("");
      // Re-render account cards so the real last-used shows.
      var accBox = $("pdAccounts");
      if (accBox) { accBox.innerHTML = accts.map(function (a) { return accountCardHtml(a); }).join(""); accts.forEach(function (a) { wireAccountCard(a); }); }
    }).catch(function () {});
    $("provSyncBtn").addEventListener("click", function () {
      apiPost("/api/v3/models/sync", {}).then(function () { return refreshAll(); }).then(function () { renderPage(); toast(t("refreshModels")); });
    });
    $("provPriceBtn").addEventListener("click", function () {
      apiPost("/api/v3/pricing/refresh", {}).then(function () { return refreshAll(); }).then(function () { renderPage(); toast(t("refreshPrices")); });
    });
    var pdSyncT = $("pdAutoSyncToggle");
    if (pdSyncT) pdSyncT.addEventListener("change", function () {
      apiPost("/api/v3/models/sync", {}).then(function () { toast(t("refreshModels")); }).catch(function (e) { toast(t("errSend", { e: e.message })); });
    });
    var drawModels = function () {
      var q = (S.modelQuery || "").toLowerCase();
      var grid = $("modelGrid");
      var list = models.filter(function (m) { return !q || m.id.toLowerCase().indexOf(q) >= 0; });
      if (!list.length) { grid.innerHTML = '<p class="empty">' + esc(t("provModelsEmpty")) + "</p>"; return; }
      var firstAcct = accts[0];
      grid.innerHTML = '<div class="grid-models">' + list.map(function (m) {
        var off = m.enabled === false;
        var price = priceText(p.id, m.id);
        return '<div class="model-card' + (off ? " off" : "") + '"><b>' + esc(m.id) + "</b>" +
          '<span class="row">' + (m.free ? '<span class="pill free">' + esc(t("free")) + "</span>" : '<span class="pill paid">' + esc(t("paid")) + "</span>") +
          '<span class="pill mut">' + esc(m.tier || "") + "</span></span>" +
          '<span style="font-size:12.5px;color:var(--muted)">' + esc(price) + "</span>" +
          '<span class="row between"><span style="font-size:12.5px">' + esc(off ? t("disabled") : t("enabled")) + "</span>" +
          '<label class="switch" title="' + esc(firstAcct ? "" : t("provNoAccounts")) + '"><input type="checkbox" data-model-toggle="' + esc(m.id) + '"' + (off ? "" : " checked") + (firstAcct ? "" : " disabled") + '><span class="tr"></span></label></span>' +
          '<span class="row"><button class="btn small" type="button" data-model-default="' + esc(m.id) + '"' + ((p.default_model || "") === m.id ? " disabled" : "") + '>' + esc((p.default_model || "") === m.id ? t("provDefaultSet") : t("provSetDefault")) + "</button></span></div>";
      }).join("") + "</div>" +
        (accts.length > 1 ? '<p class="notice info">' + esc(t("provModels") + " — " + (firstAcct ? (firstAcct.nickname || firstAcct.name || firstAcct.id) : "")) + "</p>" : "");
      grid.querySelectorAll("[data-model-default]").forEach(function (el) {
        el.addEventListener("click", function () {
          api("/api/v3/providers/" + encodeURIComponent(p.id), { method: "PATCH", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ default_model: el.getAttribute("data-model-default") }) })
            .then(function () { return refreshAll(); }).then(renderPage)
            .catch(function (e) { toast(t("errSend", { e: e.message })); });
        });
      });
      grid.querySelectorAll("[data-model-toggle]").forEach(function (el) {
        el.addEventListener("change", function () {
          if (!firstAcct) return;
          apiPost("/api/v3/accounts/" + encodeURIComponent(firstAcct.id) + "/models", { model: el.getAttribute("data-model-toggle"), enabled: el.checked })
            .then(function () { return refreshAll(); }).then(renderPage)
            .catch(function (e) { toast(t("errSend", { e: e.message })); renderPage(); });
        });
      });
    };
    drawModels();
    $("modelSearch").addEventListener("input", function (e) { S.modelQuery = e.target.value; drawModels(); });
    accts.forEach(function (a) { wireAccountCard(a); });
  }
  // Last-used per account, from GET /api/v3/activity (B06).
  // Loaded into S.lastUsed when the provider detail page renders.
  function acctLastUsed(id) {
    var v = S.lastUsed && S.lastUsed[id];
    if (!v) return t("acctNotTracked");
    var d = new Date(v);
    return isNaN(d.getTime()) ? t("acctNotTracked") : fmtDate(d);
  }
  function accountCardHtml(a) {
    var q = quotaFor(a.id);
    var used = q ? (q.used || 0) : 0;
    var pct = q ? Math.round(q.percent || 0) : 0;
    var limitTxt = q && q.limit > 0 ? fmtNum(q.limit) : t("acctNoLimit");
    var name = a.nickname || a.name || a.email || a.id;
    return '<div class="set-card" data-acct="' + esc(a.id) + '" style="margin-top:10px">' +
      '<div class="set-row"><span class="txt"><b>' + esc(name) + '</b><span>' +
      (a.email && a.email !== name ? esc(a.email) + " · " : "") + esc(a.auth_kind || "") + " · " + esc(t(a.enabled ? "acctEnabled" : "acctDisabled")) + '</span></span>' +
      '<span class="pill ' + (a.health === "ready" ? "ok" : "mut") + '">' + esc(a.health || "") + "</span></div>" +
      '<div class="q-row"><div class="q-top"><span class="q-num">' + esc(fmtNum(used)) + " / " + esc(limitTxt) + '</span><span class="q-sub">' + esc(t("acctUsageToday")) + " · " + esc(t("acctLastUsed")) + ": " + esc(acctLastUsed(a.id)) + '</span></div>' +
      '<div class="q-bar"><i class="q-fill' + (pct >= 80 ? " warn" : "") + '" style="width:' + Math.min(100, pct) + '%"></i></div></div>' +
      '<div class="row" style="margin-top:10px">' +
      '<label class="switch"><input type="checkbox" data-acct-enabled="' + esc(a.id) + '"' + (a.enabled ? " checked" : "") + '><span class="tr"></span></label>' +
      '<button class="mini-btn" type="button" data-acct-test="' + esc(a.id) + '">' + esc(t("test")) + "</button>" +
      '<button class="mini-btn" type="button" data-acct-nick="' + esc(a.id) + '">' + esc(t("edit")) + "</button>" +
      '<button class="mini-btn danger" type="button" data-acct-del="' + esc(a.id) + '">' + esc(t("disconnect")) + "</button>" +
      '<span data-acct-msg="' + esc(a.id) + '" style="font-size:12.5px">' + esc(S.lastAcctTest && S.lastAcctTest.id === a.id ? S.lastAcctTest.text : "") + "</span></div></div>";
  }
  function wireAccountCard(a) {
    document.querySelectorAll('[data-acct-enabled="' + a.id + '"]').forEach(function (el) {
      el.addEventListener("change", function () {
        api("/api/v3/accounts/" + encodeURIComponent(a.id), { method: "PATCH", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ enabled: el.checked }) })
          .then(function () { return refreshAll(); }).then(renderPage)
          .catch(function (e) { toast(t("errSend", { e: e.message })); renderPage(); });
      });
    });
    document.querySelectorAll('[data-acct-nick="' + a.id + '"]').forEach(function (b) {
      b.addEventListener("click", function () {
        var name = window.prompt(t("nickPrompt"), a.nickname || a.name || "");
        if (name == null) return;
        api("/api/v3/accounts/" + encodeURIComponent(a.id), { method: "PATCH", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ nickname: name.trim() }) })
          .then(function () { return refreshAll(); }).then(renderPage)
          .catch(function (e) { toast(t("errSend", { e: e.message })); });
      });
    });
    document.querySelectorAll('[data-acct-test="' + a.id + '"]').forEach(function (b) {
      b.addEventListener("click", function () {
        var msg = document.querySelector('[data-acct-msg="' + a.id + '"]');
        if (msg) msg.textContent = t("loading");
        apiPost("/api/v3/accounts/" + encodeURIComponent(a.id) + "/test", {}).then(function (r) {
          var txt = r.ok ? t("testOk") : t("testFail", { e: r.error || r.health || "" });
          S.lastAcctTest = { id: a.id, text: txt };
          if (msg) msg.textContent = txt;
          refreshAll().then(renderPage);
        }).catch(function (e) {
          S.lastAcctTest = { id: a.id, text: t("testFail", { e: e.message }) };
          if (msg) msg.textContent = S.lastAcctTest.text;
        });
      });
    });
    document.querySelectorAll('[data-acct-del="' + a.id + '"]').forEach(function (b) {
      b.addEventListener("click", function () {
        if (!window.confirm(t("confirmDisconnect"))) return;
        api("/api/v3/accounts/" + encodeURIComponent(a.id), { method: "DELETE" }).then(function () {
          toast(t("accountRemoved")); return refreshAll();
        }).then(renderPage).catch(function (e) { toast(t("errSend", { e: e.message })); });
      });
    });
  }

  /* ---------------- add account / custom provider ---------------- */
  function renderAddAccount(body) {
    var p = providerById(S.pageArg);
    if (!p) { body.innerHTML = '<p class="empty">' + esc(t("provModelsEmpty")) + "</p>"; return; }
    // Mockup tab order, default OAuth: OAuth / API Key / Cookie.
    var oauthSvc = { gemini: ["Google", "accounts.google.com", "Gemini CLI"], claudecode: ["Claude", "claude.ai", "Claude Code"], githubmodels: ["GitHub", "github.com", "GitHub"], qwen: ["Qwen", "chat.qwen.ai", "Qwen Code"], amazonq: ["Amazon", "profile.aws.amazon.com", "Amazon Q"], muse: ["Meta", "auth.meta.com", "Muse"] }[p.id] || [p.name, "", p.name];
    var html = '<div class="card"><div class="row">' + logoHtml(p.id) + "<div><h2>" + esc(p.name) + "</h2><p>" + esc(t("addAccountSub")) + "</p></div></div></div>" +
      '<div class="card"><div class="seg" role="tablist">' +
      (p.oauth_wired ? '<button type="button" data-tab="oauth">' + esc(t("authOAuth")) + "</button>" : "") +
      '<button type="button" data-tab="apikey">' + esc(t("authApiKey")) + "</button>" +
      '<button type="button" data-tab="cookie" title="' + esc(t("cookieNotWired")) + '">' + esc(t("authCookie")) + "</button></div>" +
      '<div id="addBody" style="margin-top:14px"></div></div>';
    body.innerHTML = html;
    var oauthTimer = null;
    var stopOAuthPolling = function () { if (oauthTimer) { clearTimeout(oauthTimer); oauthTimer = null; } };
    var drawTab = function (tab) {
      var box = $("addBody");
      stopOAuthPolling();
      body.querySelectorAll("[data-tab]").forEach(function (b) { b.classList.toggle("on", b.getAttribute("data-tab") === tab); });
      if (tab === "oauth") {
        // OAuth login (Gap 2): start the flow, open the provider in
        // a new tab, and poll /api/v3/accounts until the new account
        // appears (the callback lands on /oauth/callback). The paste
        // box is the fallback when the browser does not return.
        box.innerHTML = '<p class="fld-label">' + esc(t("oauthStepSignIn", { s: oauthSvc[2] })) + "</p>" +
          '<div id="oauthRisk"></div>' +
          '<div class="row"><button class="btn primary" type="button" id="oauthStart">' + esc(t("oauthSignIn", { name: oauthSvc[0] })) + "</button>" +
          (p.oauth_url ? '<a class="btn" href="' + esc(p.oauth_url) + '" target="_blank" rel="noopener">' + esc(t("oauthOpen")) + "</a>" : "") + "</div>" +
          (oauthSvc[1] ? '<p style="font-size:13px;color:var(--muted)">' + esc(oauthSvc[1]) + "</p>" : "") +
          '<div id="oauthSetup" style="margin-top:14px"></div>' +
          '<div id="oauthArea" style="margin-top:14px"></div>' +
          '<label class="fld" style="margin-top:14px"><span id="oauthPasteLabel">' + esc(t("oauthStepPaste")) + '</span><input class="input" id="oauthCbUrl" type="url" autocomplete="off" placeholder="http://localhost:20128/callback?code=…"></label>' +
          '<p style="font-size:13px;color:var(--muted)">' + esc(t("oauthPasteHintFull")) + "</p>" +
          '<div class="row"><button class="btn" type="button" id="oauthPasteGo">' + esc(t("oauthComplete")) + "</button></div>" +
          '<p class="notice info">' + esc(t("oauthAutoRefreshNote")) + "</p>" +
          '<p id="oauthMsg" style="font-size:13px"></p>' +
          '<p class="notice">⚠ ' + esc(t("riskOAuth")) + "</p>" +
          '<p class="notice info">' + esc(t("riskOAuthNoRefresh")) + "</p>";
        // BYO OAuth setup (Gemini, GitHub Models): the login needs a
        // client the user registers themselves. The form stores it
        // (id in the clear, secret encrypted) so no meguri.yaml
        // edit is needed; the status is read back on every open.
        if (p.id === "gemini" || p.id === "githubmodels") {
          var setupBox = $("oauthSetup");
          var drawSetup = function (cfg) {
            setupBox.innerHTML = '<div class="oauth-note"><b>' + esc(t("oauthSetupTitle")) + "</b><span>" + esc(t("oauthSetupHint")) + "</span>" +
              (cfg && cfg.configured ? "<span>" + esc(t("oauthSetupConfigured", { id: cfg.client_id || "" })) + "</span>" : "") + "</div>" +
              '<label class="fld"><span>' + esc(t("oauthSetupClientId")) + '</span><input class="input" id="oauthSetupId" type="text" autocomplete="off" value="' + esc(cfg && cfg.client_id ? cfg.client_id : "") + '"></label>' +
              '<label class="fld"><span>' + esc(t("oauthSetupClientSecret")) + '</span><input class="input" id="oauthSetupSecret" type="password" autocomplete="off" placeholder="••••••••"></label>' +
              '<div class="row"><button class="btn" type="button" id="oauthSetupSave">' + esc(t("oauthSetupSave")) + '</button></div><p id="oauthSetupMsg" style="font-size:13px"></p>';
            $("oauthSetupSave").addEventListener("click", function () {
              var cid = $("oauthSetupId").value.trim();
              if (!cid) { $("oauthSetupMsg").textContent = t("errSend", { e: "client_id is required" }); return; }
              $("oauthSetupMsg").textContent = t("loading");
              apiPost("/api/v3/oauth/setup", { provider: p.id, client_id: cid, client_secret: $("oauthSetupSecret").value }).then(function () {
                $("oauthSetupMsg").textContent = t("oauthSetupSaved");
                drawSetup({ configured: true, client_id: cid });
              }).catch(function (e) { $("oauthSetupMsg").textContent = t("errSend", { e: e.message }); });
            });
          };
          api("/api/v3/oauth/setup?provider=" + encodeURIComponent(p.id)).then(drawSetup).catch(function () { drawSetup(null); });
        }
        var beforeIds = {};
        S.accounts.forEach(function (a) { if (a.provider_id === p.id) beforeIds[a.id] = true; });
        var oauthDone = function () {
          stopOAuthPolling();
          toast(t("accountAdded"));
          refreshAll().then(function () {
            apiPost("/api/v3/models/sync", {}).catch(function () {});
            location.hash = "#/settings/provider/" + p.id;
          });
        };
        var oauthWatchBrowser = function () {
          var tries = 0;
          var poll = function () {
            if (!$("oauthMsg")) { stopOAuthPolling(); return; } // user left the tab
            tries++;
            if (tries > 200) { $("oauthMsg").textContent = t("oauthExpired"); return; } // 10 min at 3s
            api("/api/v3/accounts").then(function (r) {
              var found = (r.accounts || []).some(function (a) { return a.provider_id === p.id && !beforeIds[a.id]; });
              if (found) { oauthDone(); return; }
              oauthTimer = setTimeout(poll, 3000);
            }).catch(function () { oauthTimer = setTimeout(poll, 3000); });
          };
          poll();
        };
        var oauthWatchDevice = function (session, intervalSec) {
          if (!$("oauthMsg")) { stopOAuthPolling(); return; } // user left the tab
          $("oauthMsg").textContent = t("oauthDevicePolling");
          var poll = function () {
            if (!$("oauthMsg")) { stopOAuthPolling(); return; }
            apiPost("/api/v3/oauth/device/poll", { session_id: session }).then(function (r) {
              if (r.status === "complete") { oauthDone(); return; }
              if (r.status === "expired") { $("oauthMsg").textContent = t("oauthExpired"); return; }
              oauthTimer = setTimeout(poll, Math.max(5, intervalSec || 5) * 1000);
            }).catch(function (e) {
              if (e && e.status === 410) { $("oauthMsg").textContent = t("oauthExpired"); return; }
              $("oauthMsg").textContent = t("errSend", { e: e.message });
            });
          };
          oauthTimer = setTimeout(poll, Math.max(5, intervalSec || 5) * 1000);
        };
        var pasteCodeMode = false;
        var pasteGo = $("oauthPasteGo");
        if (pasteGo) pasteGo.addEventListener("click", function () {
          var url = $("oauthCbUrl").value.trim();
          if (!url) return;
          $("oauthMsg").textContent = t("loading");
          // OpenRouter shows the code on screen (its callback
          // carries no state): send the bare code, not a URL.
          var payload = pasteCodeMode ? { provider: p.id, code: url } : { callback_url: url };
          apiPost("/api/v3/oauth/callback", payload).then(function () { oauthDone(); })
            .catch(function (e) { $("oauthMsg").textContent = t("errSend", { e: e.message }); });
        });
        $("oauthStart").addEventListener("click", function () {
          $("oauthStart").disabled = true;
          $("oauthMsg").textContent = t("loading");
          apiPost("/api/v3/oauth/start", { provider: p.id }).then(function (r) {
            if (r.risk_notice) $("oauthRisk").innerHTML = '<p class="notice">⚠ ' + esc(r.risk_notice) + "</p>";
            if (r.login_via === "device") {
              $("oauthArea").innerHTML =
                '<p><b>' + esc(t("oauthDeviceTitle")) + '</b></p>' +
                '<p style="font-size:28px;letter-spacing:4px;text-align:center"><b>' + esc(r.user_code) + "</b></p>" +
                '<div style="text-align:center"><img src="' + esc(r.qr_url) + '" alt="QR" style="width:180px;height:180px"></div>' +
                '<div class="row"><a class="btn primary" href="' + esc(r.verification_uri_complete || r.verification_uri) + '" target="_blank" rel="noopener">' + esc(t("oauthOpenVerify")) + "</a>" +
                '<button class="btn" type="button" id="oauthCheck">' + esc(t("oauthDeviceCheck")) + "</button></div>";
              $("oauthCheck").addEventListener("click", function () {
                stopOAuthPolling();
                apiPost("/api/v3/oauth/device/poll", { session_id: r.session_id }).then(function (pr) {
                  if (pr.status === "complete") { oauthDone(); return; }
                  if (pr.status === "expired") { $("oauthMsg").textContent = t("oauthExpired"); return; }
                  oauthWatchDevice(r.session_id, r.interval_seconds);
                }).catch(function (e) { $("oauthMsg").textContent = t("errSend", { e: e.message }); });
              });
              oauthWatchDevice(r.session_id, r.interval_seconds);
              return;
            }
            window.open(r.authorize_url, "_blank", "noopener");
            $("oauthMsg").textContent = t("oauthWaiting");
            // OpenRouter's authorize page shows the code on screen
            // (its callback carries no state): the upfront paste
            // box takes the bare code instead of a callback URL.
            pasteCodeMode = !!r.paste_code;
            if (pasteCodeMode) {
              $("oauthPasteLabel").textContent = t("oauthPasteCodeLabel");
              $("oauthCbUrl").setAttribute("placeholder", "code");
              $("oauthCbUrl").setAttribute("type", "text");
            }
            oauthWatchBrowser();
          }).catch(function (e) {
            $("oauthStart").disabled = false;
            $("oauthMsg").textContent = t("errSend", { e: e.message });
          });
        });
        return;
      }
      if (tab === "cookie") {
        // Cookie sign-in (mockup's third Add Account method): no
        // provider has a wired cookie login in Meguri yet, so the
        // tab shows the mockup's session-label field (disabled —
        // there is nothing to save it into) and the mockup's risk
        // note, plus an honest per-provider explanation. There is
        // deliberately NO connect button here: the mockup's
        // "Hubungkan akun" would create a cookie account that
        // cannot chat. In 9Router, cookie sign-in only exists for
        // three web providers (DeepSeek Web, Gemini Web, Kimi Web),
        // and each one needs its own backend talking to the
        // provider's website instead of its public API — Meguri
        // has no such backend (see the OAuth audit doc).
        var webLane = { deepseek: "DeepSeek Web", gemini: "Gemini Web", kimi: "Kimi Web" }[p.id];
        box.innerHTML = '<p class="notice">⚠ ' + esc(t("cookieRisk")) + "</p>" +
          '<label class="fld"><span>' + esc(t("cookieLabelPh")) + '</span><input class="input" type="text" autocomplete="off" disabled></label>' +
          '<p style="font-size:13px;color:var(--muted)">' + esc(webLane ? t("cookieWhyWebLane", { lane: webLane }) : t("cookieWhy")) + "</p>";
        return;
      }
      // Mockup API Key tab: one password field + Paste button.
      // (Name/email/nickname are optional and can be edited later
      // on the account card; the mockup does not ask for them here.)
      box.innerHTML =
        '<div style="display:grid;gap:12px">' +
        (p.id === "muse" ? '<p class="notice info">' + esc(t("museApiKeyNote")) + "</p>" : "") +
        '<label class="fld"><span>' + esc(t("fApiKey")) + '</span><input class="input" id="aaKey" type="password" autocomplete="off" placeholder="' + esc(p.id === "muse" ? "MODEL_API_KEY" : t("apiKeyPh")) + '"></label>' +
        '<div class="row"><button class="btn" type="button" id="aaPaste">' + esc(t("paste")) + "</button>" +
        '<button class="btn primary" type="button" id="aaSave">' + esc(t("save")) + "</button>" +
        '<button class="btn" type="button" data-go="#/settings/provider/' + esc(p.id) + '">' + esc(t("cancel")) + "</button></div>" +
        '<p id="aaMsg" style="font-size:13px"></p></div>';
      box.querySelector("[data-go]").addEventListener("click", function () { location.hash = "#/settings/provider/" + p.id; });
      $("aaPaste").addEventListener("click", function () {
        if (navigator.clipboard && navigator.clipboard.readText) {
          navigator.clipboard.readText().then(function (txt) { $("aaKey").value = (txt || "").trim(); }).catch(function () {});
        }
      });
      $("aaSave").addEventListener("click", function () {
        var key = $("aaKey").value.trim();
        if (!key) { $("aaMsg").textContent = t("errSend", { e: "api_key is required" }); return; }
        $("aaMsg").textContent = t("loading");
        apiPost("/api/v3/accounts", {
          id: uid("acc-"), provider_id: p.id, api_key: key
        }).then(function () {
          toast(t("accountAdded"));
          return refreshAll();
        }).then(function () {
          apiPost("/api/v3/models/sync", {}).catch(function () {});
          location.hash = "#/settings/provider/" + p.id;
        }).catch(function (e) { $("aaMsg").textContent = t("errSend", { e: e.message }); });
      });
    };
    // Keep the chosen tab across re-renders: a background data
    // refresh re-renders the page, and without this the tab would
    // snap back to OAuth every time.
    drawTab(S.addTab || (p.oauth_wired ? "oauth" : "apikey"));
    body.querySelectorAll("[data-tab]").forEach(function (b) {
      if (b.disabled) return;
      b.addEventListener("click", function () { S.addTab = b.getAttribute("data-tab"); drawTab(S.addTab); });
    });
  }
  function renderCustomProvider(body) {
    var html = '<div class="card"><p>' + esc(t("customProviderSub")) + "</p>" +
      '<div class="row"><button class="btn small" type="button" data-preset="ollama">Ollama</button>' +
      '<button class="btn small" type="button" data-preset="lmstudio">LM Studio</button>' +
      '<button class="btn small" type="button" data-preset="custom">' + esc(t("fProviderName")) + "</button></div></div>" +
      '<div class="card"><div style="display:grid;gap:12px">' +
      '<label class="fld"><span>' + esc(t("fProviderName")) + '</span><input class="input" id="cpName" type="text" value="Ollama" autocomplete="off"></label>' +
      '<label class="fld"><span>' + esc(t("fEndpoint")) + '</span><input class="input" id="cpUrl" type="url" value="http://127.0.0.1:11434/v1" autocomplete="off"></label>' +
      '<label class="fld"><span>' + esc(t("fApiKey")) + '</span><input class="input" id="cpKey" type="password" autocomplete="off"></label>' +
      '<p class="notice info">Ollama (localhost, no key) — ' + esc(t("errSend", { e: "the Core add-account API requires an api_key, so a keyless local provider cannot be added yet" })) + "</p>" +
      '<div class="row"><button class="btn primary" type="button" id="cpSave">' + esc(t("save")) + "</button>" +
      '<button class="btn" type="button" data-go="#/settings/providers">' + esc(t("cancel")) + "</button></div>" +
      '<p id="cpMsg" style="font-size:13px"></p></div></div>';
    body.innerHTML = html;
    body.querySelector("[data-go]").addEventListener("click", function () { location.hash = "#/settings/providers"; });
    body.querySelectorAll("[data-preset]").forEach(function (b) {
      b.addEventListener("click", function () {
        var k = b.getAttribute("data-preset");
        if (k === "ollama") { $("cpName").value = "Ollama"; $("cpUrl").value = "http://127.0.0.1:11434/v1"; }
        if (k === "lmstudio") { $("cpName").value = "LM Studio"; $("cpUrl").value = "http://127.0.0.1:1234/v1"; }
        if (k === "custom") { $("cpName").value = ""; $("cpUrl").value = "https://"; }
      });
    });
    $("cpSave").addEventListener("click", function () {
      var key = $("cpKey").value.trim();
      var url = $("cpUrl").value.trim();
      if (!key) { $("cpMsg").textContent = t("errSend", { e: "api_key is required" }); return; }
      if (!url) { $("cpMsg").textContent = t("errSend", { e: "base_url is required" }); return; }
      $("cpMsg").textContent = t("loading");
      apiPost("/api/v3/accounts", {
        id: uid("acc-"), provider_id: "custom",
        name: $("cpName").value.trim() || "Custom Provider", api_key: key, base_url: url
      }).then(function () {
        toast(t("accountAdded"));
        return refreshAll();
      }).then(function () {
        return apiPost("/api/v3/models/sync", {}).catch(function () {});
      }).then(function () {
        return refreshAll();
      }).then(function () { location.hash = "#/settings/provider/custom"; })
      .catch(function (e) { $("cpMsg").textContent = t("errSend", { e: e.message }); });
    });
  }

  /* ---------------- quota / budget / rotation ---------------- */
  /* Mockup Settings shared helpers (structure taken from the
     Meguri Mobile Mockup: .set-card / .set-row / .note-link /
     .fld-label / .live-bar / .q-row / .chain-row). */
  function infoSvg() { return '<svg class="ic" viewBox="0 0 24 24"><circle cx="12" cy="12" r="9"/><path d="M12 11v5M12 8h.01"/></svg>'; }
  function warnSvg() { return '<svg class="ic" viewBox="0 0 24 24"><path d="M12 3 2 20h20L12 3z"/><path d="M12 10v4M12 17h.01"/></svg>'; }
  function switchHtml(id, checked) { return '<label class="switch"><input type="checkbox" id="' + id + '"' + (checked ? ' checked' : '') + '><span class="tr"></span></label>'; }
  function setRow(title, sub, right) { return '<div class="set-row"><span class="txt"><b>' + esc(title) + '</b>' + (sub ? '<span>' + esc(sub) + '</span>' : '') + '</span>' + (right || '') + '</div>'; }
  function gripSvg() { return '<svg class="ic sm grip" viewBox="0 0 24 24"><circle cx="9" cy="6" r="1.1" fill="currentColor" stroke="none"/><circle cx="15" cy="6" r="1.1" fill="currentColor" stroke="none"/><circle cx="9" cy="12" r="1.1" fill="currentColor" stroke="none"/><circle cx="15" cy="12" r="1.1" fill="currentColor" stroke="none"/><circle cx="9" cy="18" r="1.1" fill="currentColor" stroke="none"/><circle cx="15" cy="18" r="1.1" fill="currentColor" stroke="none"/></svg>'; }
  function segHtml(id, options, current) {
    return '<div class="seg seg-wide" id="' + id + '">' + options.map(function (o) {
      return '<button type="button" data-v="' + esc(o[0]) + '"' + (o[0] === current ? ' class="on"' : '') + '>' + esc(o[1]) + '</button>';
    }).join('') + '</div>';
  }
  function bindSeg(id, onPick) {
    var el = $(id); if (!el) return;
    el.querySelectorAll('button').forEach(function (b) {
      b.addEventListener('click', function () {
        el.querySelectorAll('button').forEach(function (x) { x.classList.remove('on'); });
        b.classList.add('on'); onPick(b.getAttribute('data-v'));
      });
    });
  }
  function renderQuotaPage(body) {
    var total = S.quota ? (S.quota.total_used || 0) : 0;
    var limitOn = LS.get("meguri.quota.dailyLimitOn", false);
    var warnOn = LS.get("meguri.quota.warn", true);
    var limit = 100000;
    var remaining = limitOn ? Math.max(0, limit - total) : null;
    var html = '<div class="set-card">';
    html += '<div class="q-row"><div class="q-top"><div style="flex:1;min-width:0"><div style="font-weight:700;font-size:.92rem">' + esc(t("quotaRemaining")) + '</div>' +
      '<div class="q-sub" style="margin-top:2px">' + esc(limitOn ? t("quotaUsedOf", { u: fmtNum(total), l: fmtNum(limit) }) : t("quotaNoLimit")) + '</div></div>' +
      '<div class="q-big">' + esc(fmtNum(remaining != null ? remaining : total)) + '</div></div></div>';
    var accts = S.accounts || [];
    if (!accts.length) {
      html += '<div class="q-row"><div class="q-sub">' + esc(t("quotaNoAccounts")) + '</div></div>';
    } else {
      html += accts.map(function (a) {
        var q = quotaFor(a.id);
        var used = q ? (q.used || 0) : 0;
        var pct = q ? Math.round(q.percent || 0) : 0;
        var p = providerById(a.provider_id);
        var sub;
        if (q && q.limit > 0) {
          sub = pct >= 80 ? t("quotaAlmostOut", { p: Math.max(0, 100 - pct) }) : t("quotaRemainingPct", { p: Math.max(0, 100 - pct) });
        } else if (q && q.warning) {
          sub = q.warning;
        } else {
          sub = t("quotaReset");
        }
        var barCls = pct >= 80 ? "q-fill warn" : "q-fill";
        return '<div class="q-row"><div class="q-top">' + logoHtml(a.provider_id, "sm") + '<b>' + esc((p && p.name) || a.provider_id) + '</b><span class="q-num">' + esc(fmtNum(used)) + ' ' + esc(t("tokens")) + '</span></div>' +
          '<div class="q-bar"><i class="' + barCls + '" style="width:' + Math.min(100, pct) + '%"></i></div>' +
          '<div class="q-sub">' + esc(sub) + '</div></div>';
      }).join("");
    }
    html += '</div>';
    html += '<div class="set-card">' +
      setRow(t("quotaDailyLimit"), t("quotaDailyLimitSub", { l: fmtNum(limit) }), switchHtml("qLimit", limitOn)) +
      setRow(t("quotaWarnToggle"), t("quotaWarnToggleSub"), switchHtml("qWarn", warnOn)) +
      '</div>';
    html += '<button class="btn-ghost-full" type="button" id="qGoBudget">' + esc(t("quotaSetBudget")) + '</button>';
    html += '<p class="footnote">' + esc(t("quotaFootnote")) + '</p>';
    body.innerHTML = html;
    $("qLimit").addEventListener("change", function () { LS.set("meguri.quota.dailyLimitOn", $("qLimit").checked); renderPage(); });
    $("qWarn").addEventListener("change", function () { LS.set("meguri.quota.warn", $("qWarn").checked); });
    $("qGoBudget").addEventListener("click", function () { location.hash = "#/settings/budget"; });
  }
  function renderBudgetPage(body) {
    var b = S.budget || {};
    var spent = b.spent || 0;
    var unknownTotal = b.unknown_requests || 0;
    var fxRate = fx();
    var cap = b.monthly_limit || 0;
    var cur = window.MEGURI_CURRENCY[S.lang] || "USD";
    var monthName = "";
    try { monthName = new Date().toLocaleString(window.MEGURI_LOCALES[S.lang] || "en-US", { month: "long" }); } catch (e) { monthName = ""; }
    var html = "";
    // Green live-price banner.
    var updated = fxRate && fxRate.fetched ? fmtDate(fxRate.fetched) : "—";
    html += '<div class="live-bar"><span class="pill live"><span class="live-dot"></span> ' + esc(t("budgetLivePrice")) + '</span>' +
      '<span class="live-updated">' + esc(t("budgetLiveNote", { d: updated })) + '</span>' +
      '<button class="mini-btn" type="button" id="budgetRefreshPrices">' + esc(t("budgetRefreshPrices")) + '</button></div>';
    // Monthly budget card.
    var presets = [3.15, 6.31, 9.46, 18.93, 31.55];
    var pctUsed = cap > 0 ? Math.round((b.percent_used || 0)) : 0;
    var barCls = pctUsed >= 100 ? "budget-fill bad" : pctUsed >= 80 ? "budget-fill warn" : "budget-fill";
    html += '<div class="set-card"><div class="set-row stack"><span class="txt"><b>' + esc(t("budgetMonthly")) + '</b><span>' + esc(t("budgetMonthlySub")) + '</span></span>' +
      '<span class="budget-amount"><span>' + esc(cur === "USD" ? "$" : "") + '</span><input id="budgetAmount" inputmode="decimal" value="' + esc(cap > 0 ? String(cap) : "") + '" placeholder="—"><span style="font-size:.85rem;font-weight:600;color:var(--muted)">' + esc(cur) + '</span></span>' +
      '<span class="budget-presets">' + presets.map(function (v) {
        return '<button type="button" data-budget-preset="' + v + '"' + (cap === v ? ' class="sel"' : '') + '>' + esc(money(v)) + '</button>';
      }).join("") + '</span></div>' +
      '<div class="set-row stack"><span class="txt"><b>' + esc(t("budgetUsedMonth", { m: monthName })) + '</b>' +
      (cap > 0 ? '<span>' + esc(t("budgetUsedOf", { s: money(spent), l: money(cap), p: pctUsed, r: money(b.remaining != null ? b.remaining : Math.max(0, cap - spent)) })) + '</span>' : '<span>' + esc(money(spent)) + ' · ' + esc(t("budgetSetFirst")) + '</span>') + '</span>' +
      '<span class="budget-bar"><i class="' + barCls + '" style="width:' + Math.min(100, pctUsed) + '%"></i></span>' +
      (b.projected_end != null ? '<span class="txt"><span>' + esc(t(b.projected_end > cap && cap > 0 ? "budgetProjOver" : "budgetProj", { v: money(b.projected_end) })) + '</span></span>' : '') +
      '</div></div>';
    // 80% / 100% explanation boxes (always shown, as in the mockup).
    html += '<div class="budget-alert">' + warnSvg() + '<span><b>' + esc(t("budgetWarn80").split(". ")[0]) + '.</b> ' + esc(t("budgetWarn80").split(". ").slice(1).join(". ")) + '</span></div>';
    html += '<div class="budget-alert">' + warnSvg() + '<span><b>' + esc(t("budgetAt100").split(":")[0]) + ':</b> ' + esc(t("budgetAt100").split(":").slice(1).join(":").trim()) + '</span></div>';
    // Budget rules.
    var warn80 = LS.get("meguri.budget.warn80", true);
    var auto100 = LS.get("meguri.budget.auto100", true);
    var freeModel = LS.get("meguri.budget.freeModel", "");
    var freeModels = (S.models || []).filter(function (m) { return (m.tier || "").toLowerCase() === "free"; }).slice(0, 40);
    html += '<div class="fld-label"><span>' + esc(t("budgetRules")) + '</span></div><div class="set-card">' +
      setRow(t("budgetCapActive"), t("budgetCapActiveSub"), switchHtml("bCap", cap > 0)) +
      setRow(t("budgetWarn80T"), t("budgetWarn80TSub"), switchHtml("bWarn80", warn80)) +
      setRow(t("budgetAuto100"), t("budgetAuto100Sub"), switchHtml("bAuto100", auto100)) +
      '<div class="set-row stack"><span class="txt"><b>' + esc(t("budgetFreeModel")) + '</b><span>' + esc(t("budgetFreeModelSub")) + '</span></span>' +
      '<select class="input model-select" id="bFreeModel">' + freeModels.map(function (m) {
        return '<option value="' + esc(m.id) + '"' + (m.id === freeModel ? ' selected' : '') + '>' + esc(m.id) + '</option>';
      }).join("") + '</select></div>' +
      '<p id="bMsg" style="font-size:13px"></p></div>';
    // Cost breakdown this month.
    var br = b.breakdown || [];
    html += '<div class="fld-label"><span>' + esc(t("budgetBreakdown")) + '</span></div><div class="set-card">';
    if (!br.length && !unknownTotal) {
      html += '<div class="q-row"><div class="q-sub">' + esc(t("budgetNoActivity")) + '</div></div>';
    } else {
      html += br.map(function (x) {
        var p = providerById(x.provider_id);
        var max = Math.max.apply(null, br.map(function (y) { return y.spent || 0; }).concat([1]));
        var w = Math.round(100 * (x.spent || 0) / max);
        return '<div class="q-row"><div class="q-top">' + logoHtml(x.provider_id, "sm") + '<b>' + esc((p && p.name) || x.provider_id) + '</b><span class="q-num">' + esc(money(x.spent || 0)) + '</span></div>' +
          '<div class="q-bar"><i class="q-fill" style="width:' + w + '%"></i></div>' +
          '<div class="q-sub">' + esc(t("budgetBreakdownSub", { m: x.model_id || (x.models && x.models[0]) || "" })) + (x.unknown_requests ? ' · ' + esc(t("unknownPriceCount", { n: x.unknown_requests })) : '') + '</div></div>';
      }).join("");
      if (unknownTotal) html += '<div class="q-row"><div class="q-sub">⚠ ' + esc(t("budgetUnknown", { n: fmtNum(unknownTotal) })) + ' — ' + esc(t("budgetUnknownNote")) + '</div></div>';
    }
    html += '</div>';
    html += '<p class="footnote">' + esc(t("budgetFootnote")) + '</p>';
    body.innerHTML = html;
    var saveCap = function (val) {
      if (val == null || val === "" || !(val > 0)) {
        apiPost("/api/v3/budget", { clear: true }).then(function () { $("bMsg").textContent = t("budgetCapCleared"); refreshAll().then(renderPage); }).catch(function (e) { $("bMsg").textContent = e.message; });
        return;
      }
      apiPost("/api/v3/budget", { monthly_limit: val, currency: "USD" }).then(function () { $("bMsg").textContent = t("budgetCapSaved"); refreshAll().then(renderPage); }).catch(function (e) { $("bMsg").textContent = e.message; });
    };
    $("budgetRefreshPrices").addEventListener("click", function () { apiPost("/api/v3/pricing/refresh", {}).catch(function () {}).finally(function () { refreshAll().then(renderPage); }); });
    body.querySelectorAll("[data-budget-preset]").forEach(function (btn) {
      btn.addEventListener("click", function () { saveCap(parseFloat(btn.getAttribute("data-budget-preset"))); });
    });
    $("budgetAmount").addEventListener("change", function () {
      var v = parseFloat($("budgetAmount").value);
      saveCap(isNaN(v) ? null : v);
    });
    $("bCap").addEventListener("change", function () {
      if (!$("bCap").checked) saveCap(null);
      else { var v = parseFloat($("budgetAmount").value); saveCap(isNaN(v) || v <= 0 ? 9.46 : v); }
    });
    $("bWarn80").addEventListener("change", function () { LS.set("meguri.budget.warn80", $("bWarn80").checked); });
    $("bAuto100").addEventListener("change", function () { LS.set("meguri.budget.auto100", $("bAuto100").checked); });
    $("bFreeModel").addEventListener("change", function () { LS.set("meguri.budget.freeModel", $("bFreeModel").value); });
  }
  function renderRotationPage(body) {
    var r = S.rotation || {};
    var aliases = r.aliases || {};
    var tiers = r.tier_order || ["Subscription", "Cheap", "Free", "Paid"];
    var fbOn = LS.get("meguri.rotation.fallback", true);
    var rotOn = LS.get("meguri.rotation.onQuota", true);
    var strategy = LS.get("meguri.rotation.strategy", "sequential");
    var retry = LS.get("meguri.rotation.retry", "5m");
    var html = '<div class="note-link">' + infoSvg() + '<span><b>' + esc(t("rotationIntro").split(". ")[0]) + '.</b> ' + esc(t("rotationIntro").split(". ").slice(1).join(". ")) + '</span></div>';
    html += '<button class="btn-ghost-full" type="button" id="rotOpenProviders">' + esc(t("rotationOpenProviders")) + '</button>';
    html += '<div class="set-card" style="margin-top:10px">' +
      setRow(t("fallbackAuto"), t("fallbackAutoSub"), switchHtml("rotFb", fbOn)) +
      setRow(t("rotateOnQuota"), t("rotateOnQuotaSub"), switchHtml("rotQ", rotOn)) +
      '<div class="set-row stack"><span class="txt"><b>' + esc(t("strategy")) + '</b><span>' + esc(t("strategySub")) + '</span></span>' +
      segHtml("rotStrategy", [["sequential", t("strategySeq")], ["balanced", t("strategyBalanced")]], strategy) + '</div></div>';
    // Fallback order: tier chain rows (real tier order from the server).
    var tierPills = [t("rotPrimary"), t("comboFallback1"), t("comboFallback2"), "Fallback 3"];
    html += '<div class="fld-label"><span>' + esc(t("fallbackOrder")) + '</span></div><div class="set-card">' +
      tiers.map(function (tier, i) {
        var count = (S.providers || []).filter(function (p) { return (p.tier || "").toLowerCase() === tier.toLowerCase(); }).length;
        return '<div class="chain-row"><span class="ord">' + (i + 1) + '</span><span class="txt"><b>' + esc(tier) + '</b><span>' + esc(t("rotTierSub", { n: count })) + '</span></span>' +
          '<span class="pill ' + (i === 0 ? 'ok' : 'tier') + '">' + esc(tierPills[i] || ("Fallback " + i)) + '</span>' + gripSvg() + '</div>';
      }).join("") + '</div>';
    // Retry the primary provider.
    var retryOpts = [["5m", t("retryMainEvery")], ["15m", t("retryMain15")], ["manual", t("retryMainManual")]];
    html += '<div class="set-card"><div class="set-row"><span class="txt"><b>' + esc(t("retryMain")) + '</b><span>' + esc(t("retryMainSub")) + '</span></span>' +
      '<select class="input model-select" id="rotRetry" style="max-width:170px">' + retryOpts.map(function (o) {
        return '<option value="' + o[0] + '"' + (o[0] === retry ? ' selected' : '') + '>' + esc(o[1]) + '</option>';
      }).join("") + '</select></div></div>';
    // Smart Combos (real combos from the server).
    var combos = S.combos || [];
    html += '<div class="fld-label"><span>' + esc(t("comboTitle")) + '</span><button class="mini-btn" type="button" id="comboNewBtn">+ ' + esc(t("comboNew")) + '</button></div>';
    html += '<div class="note-link">' + infoSvg() + '<span>' + esc(t("comboNote")) + '</span></div>';
    if (!combos.length) {
      html += '<div class="set-card"><div class="q-row"><div class="q-sub">' + esc(t("comboNone")) + '</div></div></div>';
    } else {
      html += combos.map(function (c) {
        var members = c.members || c.providers || [];
        return '<div class="set-card"><div class="sec-head"><span class="fld-label" style="margin:0"><span>' + esc(c.name || c.id) + '</span></span><span class="pill tier">' + esc(t("comboVirtual")) + '</span></div>' +
          members.map(function (m, i) {
            var mid = (m && m.model) || (m && m.model_id) || "";
            var pid = (m && m.provider) || (m && m.provider_id) || "";
            var p = providerById(pid);
            var pill = i === 0 ? t("comboSticky") : i === 1 ? t("comboFallback1") : t("comboFallback2");
            return '<div class="chain-row"><span class="ord">' + (i + 1) + '</span>' + logoHtml(pid, "sm") + '<span class="txt"><b>' + esc((p && p.name) || pid) + '</b><span>' + esc(mid) + '</span></span>' +
              '<span class="pill ' + (i === 0 ? 'ok' : 'tier') + '">' + esc(pill) + '</span>' + gripSvg() + '</div>';
          }).join("") +
          setRow(t("comboStickyT"), t("comboStickySub"), switchHtml("comboSticky-" + c.id, LS.get("meguri.combo.sticky." + c.id, true))) +
          setRow(t("comboFallbackT"), t("comboFallbackSub"), switchHtml("comboFb-" + c.id, LS.get("meguri.combo.fb." + c.id, true))) +
          '<div class="btn-row"><button class="btn-ghost-full" type="button" data-combo-use="' + esc(c.id) + '">' + esc(t("comboUse")) + '</button>' +
          '<button class="btn-ghost-full danger" type="button" data-combo-del="' + esc(c.id) + '">' + esc(t("comboDelete")) + '</button></div>' +
          '<p id="comboMsg-' + esc(c.id) + '" style="font-size:13px"></p></div>';
      }).join("");
    }
    // Create a combo (inline form, posts to the real API).
    html += '<div class="set-card" id="comboFormCard" hidden><div class="set-row stack"><span class="txt"><b>' + esc(t("comboNew")) + '</b></span>' +
      '<label class="fld"><span>' + esc(t("comboName")) + '</span><input class="input" id="comboNameIn" placeholder="' + esc(t("comboNamePh")) + '"></label>' +
      [0, 1, 2].map(function (i) {
        return '<div class="row"><select class="input" id="comboProv' + i + '" style="flex:1;min-width:120px">' + (S.providers || []).map(function (p) {
          return '<option value="' + esc(p.id) + '">' + esc(p.name || p.id) + '</option>';
        }).join("") + '</select><input class="input" id="comboModel' + i + '" placeholder="' + esc(t("comboModel")) + '" style="flex:1;min-width:120px"></div>';
      }).join("") +
      '<div class="btn-row"><button class="btn-new" type="button" id="comboCreateBtn">' + esc(t("comboCreate")) + '</button>' +
      '<button class="btn-ghost-full" type="button" id="comboCancelBtn">' + esc(t("comboCancel")) + '</button></div>' +
      '<p id="comboFormMsg" style="font-size:13px"></p></div></div>';
    html += '<p class="footnote">' + esc(t("comboFootnote")) + '</p>';
    body.innerHTML = html;
    $("rotOpenProviders").addEventListener("click", function () { location.hash = "#/settings/providers"; });
    $("rotFb").addEventListener("change", function () { LS.set("meguri.rotation.fallback", $("rotFb").checked); });
    $("rotQ").addEventListener("change", function () { LS.set("meguri.rotation.onQuota", $("rotQ").checked); });
    bindSeg("rotStrategy", function (v) { LS.set("meguri.rotation.strategy", v); });
    $("rotRetry").addEventListener("change", function () { LS.set("meguri.rotation.retry", $("rotRetry").value); });
    $("comboNewBtn").addEventListener("click", function () { $("comboFormCard").hidden = false; $("comboFormCard").scrollIntoView(); });
    $("comboCancelBtn").addEventListener("click", function () { $("comboFormCard").hidden = true; });
    $("comboCreateBtn").addEventListener("click", function () {
      var members = [0, 1, 2].map(function (i) {
        return { provider: $("comboProv" + i).value, model: $("comboModel" + i).value.trim() };
      }).filter(function (m) { return m.model; });
      if (!$("comboNameIn").value.trim() || !members.length) { $("comboFormMsg").textContent = t("comboNamePh"); return; }
      apiPost("/api/v3/combos", { name: $("comboNameIn").value.trim(), members: members }).then(function () {
        $("comboFormMsg").textContent = t("comboCreated"); refreshAll().then(renderPage);
      }).catch(function (e) { $("comboFormMsg").textContent = e.message; });
    });
    body.querySelectorAll("[data-combo-del]").forEach(function (btn) {
      btn.addEventListener("click", function () {
        var id = btn.getAttribute("data-combo-del");
        api("/api/v3/combos/" + encodeURIComponent(id), { method: "DELETE" }).then(function () { refreshAll().then(renderPage); }).catch(function (e) { var m = $("comboMsg-" + id); if (m) m.textContent = e.message; });
      });
    });
    body.querySelectorAll("[data-combo-use]").forEach(function (btn) {
      btn.addEventListener("click", function () {
        var id = btn.getAttribute("data-combo-use");
        apiPost("/api/v3/combos/" + encodeURIComponent(id) + "/use", {}).then(function () { location.hash = "#/"; }).catch(function (e) { var m = $("comboMsg-" + id); if (m) m.textContent = e.message; });
      });
    });
    combos.forEach(function (c) {
      var st = $("comboSticky-" + c.id), fb = $("comboFb-" + c.id);
      if (st) st.addEventListener("change", function () { LS.set("meguri.combo.sticky." + c.id, st.checked); });
      if (fb) fb.addEventListener("change", function () { LS.set("meguri.combo.fb." + c.id, fb.checked); });
    });
  }
  /* ---------------- memory (Settings > Memory) ----------------
     Real page over /api/v3/memory. Starts empty: no sample memories,
     no fake facts. Every section that the backend does not serve yet
     says so with the server's own error instead of inventing data. */
  var MEM_KINDS = ["fact", "preference", "project", "person", "decision"];
  function memKindLabel(k) {
    return { fact: t("memKindFact"), preference: t("memKindPreference"), project: t("memKindProject"), person: t("memKindPerson"), decision: t("memKindDecision") }[k] || k;
  }
  function memCall(path, method, data) {
    if (!method) return api(path);
    return api(path, { method: method, headers: { "Content-Type": "application/json" }, body: JSON.stringify(data || {}) });
  }
  function memSettingsObj() {
    var s = S.mem.settings || {};
    return {
      enabled: s.enabled !== false,
      context_budget_tokens: s.context_budget_tokens != null ? s.context_budget_tokens : 800,
      keeper_llm_enabled: !!s.keeper_llm_enabled,
      keeper_model: s.keeper_model || "auto"
    };
  }
  function memLoadAll() {
    S.mem.loading = true;
    var done = function () { S.mem.loading = false; memDrawAll(); };
    Promise.all([
      api("/api/v3/memory/settings").then(function (r) { S.mem.settings = r.settings || r; S.mem.settingsError = ""; }).catch(function (e) { S.mem.settings = null; S.mem.settingsError = e.message; }),
      api("/api/v3/memory?status=active&limit=100").then(function (r) { S.mem.list = r.memories || []; S.mem.error = ""; }).catch(function (e) { S.mem.list = []; S.mem.error = e.message; }),
      api("/api/v3/memory/events?limit=20").then(function (r) { S.mem.events = r.events || []; S.mem.eventsError = ""; }).catch(function (e) { S.mem.events = []; S.mem.eventsError = e.message; }),
      api("/api/v3/memory/keeper/runs").then(function (r) { S.mem.runs = r.runs || []; S.mem.runsError = ""; }).catch(function (e) { S.mem.runs = []; S.mem.runsError = e.message; })
    ]).then(done);
  }
  function memFiltered() {
    var q = (S.mem.q || "").toLowerCase();
    return S.mem.list.filter(function (m) {
      if (S.mem.kind !== "all" && m.kind !== S.mem.kind) return false;
      if (q && (m.content || "").toLowerCase().indexOf(q) < 0) return false;
      return true;
    }).sort(function (a, b) {
      if (!!b.pinned !== !!a.pinned) return b.pinned ? 1 : -1;
      return String(b.updated_at || b.created_at || "").localeCompare(String(a.updated_at || a.created_at || ""));
    });
  }
  function memCardHtml(m) {
    var editing = S.mem.editId === m.id;
    var head = '<div class="row between"><span class="pill">' + esc(memKindLabel(m.kind)) + "</span>" +
      '<span class="row">' + (m.pinned ? '<span class="pill ok">📌 ' + esc(t("memPinned")) + "</span>" : "") +
      '<span class="pill mut">' + esc(t("memImportance")) + " " + esc(String(m.importance == null ? "—" : m.importance)) + "</span></span></div>";
    if (editing) {
      return '<div class="set-card mem-card" style="margin-top:10px">' + head +
        '<div style="display:grid;gap:10px;margin-top:10px">' +
        '<label class="fld"><span>' + esc(t("memContent")) + '</span><textarea class="input" id="memEditContent" rows="3">' + esc(m.content || "") + "</textarea></label>" +
        '<label class="fld"><span>' + esc(t("memKind")) + '</span><select class="input" id="memEditKind">' +
        MEM_KINDS.map(function (k) { return '<option value="' + k + '"' + (m.kind === k ? " selected" : "") + ">" + esc(memKindLabel(k)) + "</option>"; }).join("") + "</select></label>" +
        '<label class="fld"><span>' + esc(t("memImportance")) + ' — <b id="memEditImpVal">' + esc(String(m.importance || 3)) + '</b></span><input type="range" id="memEditImp" min="1" max="5" step="1" value="' + esc(String(m.importance || 3)) + '"></label>' +
        '<div class="row"><button class="btn primary small" type="button" data-mem-save="' + esc(m.id) + '">' + esc(t("memSaveEdit")) + "</button>" +
        '<button class="btn small" type="button" data-mem-cancel-edit>' + esc(t("cancel")) + "</button></div></div></div>";
    }
    return '<div class="set-row mem-row"><span class="txt"><b>' + esc(m.content || "") + '</b><span>' + esc(memKindLabel(m.kind)) +
      (m.pinned ? " · 📌 " + esc(t("memPinned")) : "") + " · " + esc(t("memImportance")) + " " + esc(String(m.importance == null ? "—" : m.importance)) +
      (m.source ? " · " + esc(t("memSource", { s: m.source })) : "") + " · " + esc(fmtDate(m.created_at)) + '</span></span>' +
      '<span class="row" style="gap:4px">' +
      '<button class="mini-btn" type="button" data-mem-pin="' + esc(m.id) + '" data-pinned="' + (m.pinned ? "1" : "0") + '">' + (m.pinned ? esc(t("unpin")) : esc(t("pin"))) + "</button>" +
      '<button class="mini-btn" type="button" data-mem-edit="' + esc(m.id) + '">' + esc(t("memEdit")) + "</button>" +
      '<button class="mini-btn" type="button" data-mem-copy="' + esc(m.id) + '">' + esc(t("copy")) + "</button>" +
      '<button class="mini-btn danger" type="button" data-mem-archive="' + esc(m.id) + '">✕</button></span></div>';
  }
  function memDrawList() {
    var box = $("memList");
    if (!box) return;
    if (S.mem.loading) { box.innerHTML = '<p class="empty">' + esc(t("loading")) + "</p>"; return; }
    if (S.mem.error) {
      box.innerHTML = '<p class="notice bad">' + esc(t("memLoadFail", { e: S.mem.error })) + "</p><p>" + esc(t("memNoBackend")) + "</p>";
      return;
    }
    var list = memFiltered();
    var html = '<p style="font-size:13px;color:var(--muted)">' + esc(t("memCount", { n: list.length })) + "</p>";
    if (!S.mem.list.length) {
      html += '<p class="empty"><b>' + esc(t("memEmpty")) + "</b>" + esc(t("memEmptySub")) + "</p>";
    } else if (!list.length) {
      html += '<p class="empty">' + esc(t("searchNoMatch", { q: S.mem.q })) + "</p>";
    } else {
      html += list.map(memCardHtml).join("");
    }
    box.innerHTML = html;
    memWireList(box);
  }
  function memWireList(box) {
    box.querySelectorAll("[data-mem-pin]").forEach(function (b) {
      b.addEventListener("click", function () {
        var pinned = b.getAttribute("data-pinned") !== "1";
        memCall("/api/v3/memory/" + encodeURIComponent(b.getAttribute("data-mem-pin")), "PATCH", { pinned: pinned })
          .then(function () { memLoadAll(); }).catch(function (e) { toast(t("errSend", { e: e.message })); });
      });
    });
    box.querySelectorAll("[data-mem-edit]").forEach(function (b) {
      b.addEventListener("click", function () { S.mem.editId = b.getAttribute("data-mem-edit"); memDrawList(); });
    });
    box.querySelectorAll("[data-mem-cancel-edit]").forEach(function (b) {
      b.addEventListener("click", function () { S.mem.editId = null; memDrawList(); });
    });
    box.querySelectorAll("[data-mem-save]").forEach(function (b) {
      b.addEventListener("click", function () {
        var id = b.getAttribute("data-mem-save");
        memCall("/api/v3/memory/" + encodeURIComponent(id), "PATCH", {
          content: $("memEditContent").value.trim(),
          kind: $("memEditKind").value,
          importance: parseInt($("memEditImp").value, 10)
        }).then(function () { S.mem.editId = null; toast(t("memUpdated")); memLoadAll(); })
        .catch(function (e) { toast(t("errSend", { e: e.message })); });
      });
    });
    box.querySelectorAll("[data-mem-archive]").forEach(function (b) {
      b.addEventListener("click", function () {
        if (!window.confirm(t("memArchiveConfirm"))) return;
        memCall("/api/v3/memory/" + encodeURIComponent(b.getAttribute("data-mem-archive")), "DELETE")
          .then(function () { toast(t("memArchived")); memLoadAll(); }).catch(function (e) { toast(t("errSend", { e: e.message })); });
      });
    });
    box.querySelectorAll("[data-mem-copy]").forEach(function (b) {
      b.addEventListener("click", function () {
        var m = null;
        S.mem.list.forEach(function (x) { if (x.id === b.getAttribute("data-mem-copy")) m = x; });
        if (m && navigator.clipboard) navigator.clipboard.writeText(m.content || "").then(function () { toast(t("copied")); });
      });
    });
    var imp = $("memEditImp");
    if (imp) imp.addEventListener("input", function () { $("memEditImpVal").textContent = imp.value; });
  }
  function memDrawReview() {
    var box = $("memReview");
    if (!box) return;
    if (S.mem.eventsError) { box.innerHTML = '<p class="notice bad">' + esc(t("memLoadFail", { e: S.mem.eventsError })) + "</p>"; return; }
    var pending = S.mem.events.filter(function (e) { return e.reviewed === 0 || e.reviewed === false || e.reviewed === "0"; });
    if (!pending.length) { box.innerHTML = '<p class="empty">' + esc(t("memReviewEmpty")) + "</p>"; return; }
    var head = '<b>' + esc(pending.length === 1 ? t("memReviewCountOne") : t("memReviewCountMany", { n: pending.length })) + "</b>";
    box.innerHTML = head + pending.map(function (e) {
      return '<div class="keeper-review"><b>' + esc(e.action || "") + '</b><span class="pill mut" style="float:right">' + esc(fmtDate(e.created_at)) + "</span>" +
        (e.before_text ? '<p><b>' + esc(t("memBefore")) + ":</b> " + esc(e.before_text) + "</p>" : "") +
        (e.after_text ? '<p><b>' + esc(t("memAfter")) + ":</b> " + esc(e.after_text) + "</p>" : "") +
        (e.reason ? "<p>" + esc(t("memReason")) + ": " + esc(e.reason) + "</p>" : "") +
        '<p>' + esc(t("memKeeperReviewNote")) + '</p>' +
        '<div class="row"><button class="btn primary small" type="button" data-review="' + esc(e.id) + '" data-apply="1">' + esc(t("memApprove")) + "</button>" +
        '<button class="btn small danger" type="button" data-review="' + esc(e.id) + '" data-apply="0">' + esc(t("memReject")) + "</button></div></div>";
    }).join("");
    box.querySelectorAll("[data-review]").forEach(function (b) {
      b.addEventListener("click", function () {
        memCall("/api/v3/memory/events/" + encodeURIComponent(b.getAttribute("data-review")) + "/review", "POST",
          { reviewed: true, apply: b.getAttribute("data-apply") === "1" })
          .then(function () { toast(t("memReviewed")); memLoadAll(); })
          .catch(function (e) { toast(t("errSend", { e: e.message })); });
      });
    });
  }
  function memDrawLog() {
    var box = $("memLog");
    if (!box) return;
    if (S.mem.eventsError) { box.innerHTML = '<p class="notice bad">' + esc(t("memLoadFail", { e: S.mem.eventsError })) + "</p>"; return; }
    if (!S.mem.events.length) { box.innerHTML = '<p class="empty">' + esc(t("memLogEmpty")) + "</p>"; return; }
    box.innerHTML = S.mem.events.map(function (e) {
      var reviewed = !(e.reviewed === 0 || e.reviewed === false || e.reviewed === "0");
      return '<div class="act-row"><span class="txt"><b>' + esc(e.action || "") + "</b><span>" +
        (e.after_text ? esc(String(e.after_text).slice(0, 120)) : "") +
        (e.reason ? " — " + esc(e.reason) : "") + " · " + esc(fmtDate(e.created_at)) + "</span></span>" +
        '<span class="pill ' + (reviewed ? "ok" : "rr") + '">' + esc(reviewed ? t("memApproved") : t("memAuto")) + "</span></div>";
    }).join("");
  }
  function memDrawKeeper() {
    var schedSub = $("memKeeperSchedSub");
    if (schedSub) {
      if (S.mem.runs.length) {
        var lr = S.mem.runs[0];
        schedSub.textContent = t("memKeeperLastRun", { d: fmtDate(lr.created_at), n: (lr.merged || 0) + (lr.superseded || 0) });
      } else {
        schedSub.textContent = t("memKeeperNeverRun");
      }
    }
    var box = $("memKeeperResult");
    if (box && S.mem.lastRun) {
      var r = S.mem.lastRun;
      box.innerHTML = '<div class="kv"><div class="kv-row"><span class="kv-label">' + esc(t("memStatus")) + "</span><span>" + esc(r.status || "") + "</span></div>" +
        '<div class="kv-row"><span class="kv-label">' + esc(t("memKeeperMerged", { n: "" }).replace(/:\s*$/, "")) + "</span><span>" + esc(String(r.merged || 0)) + "</span></div>" +
        '<div class="kv-row"><span class="kv-label">' + esc(t("memKeeperSuperseded", { n: "" }).replace(/:\s*$/, "")) + "</span><span>" + esc(String(r.superseded || 0)) + "</span></div>" +
        '<div class="kv-row"><span class="kv-label">' + esc(t("memKeeperProposals", { n: "" }).replace(/:\s*$/, "")) + "</span><span>" + esc(String(r.proposals || 0)) + "</span></div></div>" +
        (r.error ? '<p class="notice bad" style="margin-top:8px">' + esc(r.error) + "</p>" : "");
    }
    var hist = $("memKeeperRuns");
    if (!hist) return;
    if (S.mem.runsError) { hist.innerHTML = '<p class="notice bad">' + esc(t("memLoadFail", { e: S.mem.runsError })) + "</p>"; return; }
    if (!S.mem.runs.length) { hist.innerHTML = '<p class="empty">' + esc(t("memKeeperRunsEmpty")) + "</p>"; return; }
    hist.innerHTML = '<div class="kv">' + S.mem.runs.map(function (r) {
      return '<div class="kv-row"><span><b>' + esc(r.mode || "") + "</b> · " + esc(r.status || "") + "</span><span style=\"text-align:right\">" +
        esc(t("memKeeperMerged", { n: r.merged || 0 })) + " · " + esc(t("memKeeperSuperseded", { n: r.superseded || 0 })) + " · " + esc(t("memKeeperProposals", { n: r.proposals || 0 })) +
        '<br><span style="font-size:12px;color:var(--muted)">' + esc(fmtDate(r.created_at)) + "</span></span></div>";
    }).join("") + "</div>";
  }
  function memDrawSettings() {
    var box = $("memSettingsBody");
    if (!box) return;
    if (S.mem.settingsError) {
      box.innerHTML = '<p class="notice bad">' + esc(t("memLoadFail", { e: S.mem.settingsError })) + "</p><p>" + esc(t("memNoBackend")) + "</p>";
      return;
    }
    var s = memSettingsObj();
    box.innerHTML =
      '<div class="set-row"><span class="txt"><b>' + esc(t("memEnabled")) + '</b><span>' + esc(t("memEnabledSub")) + '</span></span><label class="switch"><input type="checkbox" id="memSetEnabled"' + (s.enabled ? " checked" : "") + '><span class="tr"></span></label></div>' +
      '<div class="set-row stack"><span class="txt"><b>' + esc(t("memBudgetTokens")) + '</b><span>' + esc(t("memBudgetSub")) + '</span></span><input class="adv-field" id="memSetBudget" type="number" min="0" step="50" value="' + esc(String(s.context_budget_tokens)) + '"></div>' +
      '<div class="set-row"><span class="txt"><b>' + esc(t("memKeeperLlmEnabled")) + '</b><span>' + esc(t("memKeeperLlmEnabledSub")) + '</span></span><label class="switch"><input type="checkbox" id="memSetLlm"' + (s.keeper_llm_enabled ? " checked" : "") + '><span class="tr"></span></label></div>' +
      '<div class="set-row stack"><span class="txt"><b>' + esc(t("memKeeperModel")) + '</b><span>' + esc(t("memKeeperModelPh")) + '</span></span><input class="adv-field" id="memSetModel" type="text" placeholder="' + esc(t("memKeeperModelPh")) + '" value="' + esc(s.keeper_model) + '" autocomplete="off"></div>' +
      '<div class="row" style="margin-top:12px"><button class="btn primary" type="button" id="memSetSave">' + esc(t("memSaveSettings")) + "</button>" +
      '<span id="memSetMsg" style="font-size:13px"></span></div>';
    $("memSetSave").addEventListener("click", function () {
      var body = {
        enabled: $("memSetEnabled").checked,
        context_budget_tokens: parseInt($("memSetBudget").value, 10) || 800,
        keeper_llm_enabled: $("memSetLlm").checked,
        keeper_model: $("memSetModel").value.trim() || "auto"
      };
      $("memSetMsg").textContent = t("loading");
      memCall("/api/v3/memory/settings", "POST", body).then(function (r) {
        S.mem.settings = r.settings || r; toast(t("memSettingsSaved")); memDrawAll();
      }).catch(function (e) { $("memSetMsg").textContent = t("errSend", { e: e.message }); });
    });
    var pt = $("memPersonalToggle");
    if (pt) pt.checked = !!s.enabled;
    var note = $("memKeeperLlmNote");
    if (note) note.hidden = !(S.mem.keeperMode === "llm" && !s.keeper_llm_enabled);
  }
  function memDrawAll() { memDrawSettings(); memDrawList(); memDrawReview(); memDrawLog(); memDrawKeeper(); }
  function memExport(format) {
    fetch("/api/v3/memory/export?format=" + encodeURIComponent(format)).then(function (res) {
      if (!res.ok) return res.json().catch(function () { return {}; }).then(function (b) { throw new Error((b.error && b.error.message) || res.statusText); });
      return res.blob();
    }).then(function (blob) {
      var a = document.createElement("a");
      a.href = URL.createObjectURL(blob);
      a.download = format === "md" ? "meguri-memories.md" : "meguri-memories.json";
      a.click();
      setTimeout(function () { URL.revokeObjectURL(a.href); }, 1000);
      toast(t("memExported"));
    }).catch(function (e) { toast(t("errSend", { e: e.message })); });
  }
  function renderMemoryPage(body) {
    S.mem.editId = null;
    var kindOpts = '<option value="all">' + esc(t("memKindAll")) + "</option>" +
      MEM_KINDS.map(function (k) { return '<option value="' + k + '">' + esc(memKindLabel(k)) + "</option>"; }).join("");
    var memPersonalOn = S.mem.settings ? !!memSettingsObj().enabled : true;
    body.innerHTML =
      '<div class="set-card">' +
      '<div class="set-row"><span class="txt"><b>' + esc(t("memPersonal")) + '</b><span>' + esc(t("memPersonalSub")) + '</span></span>' +
      '<label class="switch"><input type="checkbox" id="memPersonalToggle"' + (memPersonalOn ? " checked" : "") + '><span class="tr"></span></label></div>' +
      '<div class="set-row"><span class="txt"><b>' + esc(t("memOneContext")) + '</b><span>' + esc(t("memOneContextSub")) + '</span></span>' +
      '<label class="switch"><input type="checkbox" id="memOneContextToggle"' + (LS.get("meguri.mem.oneContext", true) ? " checked" : "") + '><span class="tr"></span></label></div></div>' +
      '<p class="fld-label"><span>' + esc(t("memKeeper")) + '</span></p><div class="set-card">' +
      '<div class="set-row"><span class="txt"><b>' + esc(t("memKeeperAi")) + '</b><span>' + esc(t("memKeeperAiSub")) + '</span></span>' +
      '<label class="switch"><input type="checkbox" id="memKeeperAiToggle"' + (LS.get("meguri.mem.keeperAi", true) ? " checked" : "") + '><span class="tr"></span></label></div>' +
      '<div class="set-row stack"><span class="txt"><b>' + esc(t("memKeeperSched")) + '</b><span id="memKeeperSchedSub">' + esc(t("memKeeperNeverRun")) + '</span></span>' +
      '<span class="seg seg-wide seg-auto" id="memKeeperSchedSeg"><button type="button" data-keeper-sched="daily"' + (LS.get("meguri.mem.keeperSchedule", "daily") === "daily" ? ' class="sel"' : "") + '>' + esc(t("memSchedDaily")) + '</button>' +
      '<button type="button" data-keeper-sched="weekly"' + (LS.get("meguri.mem.keeperSchedule", "daily") === "weekly" ? ' class="sel"' : "") + '>' + esc(t("memSchedWeekly")) + '</button></span></div>' +
      '<div id="memReview"></div>' +
      '<div class="set-row stack"><span class="txt"><b>' + esc(t("memMode")) + '</b><span>' + esc(S.mem.keeperMode === "llm" ? t("memModeLlmSub") : t("memModeRulesSub")) + '</span></span>' +
      '<span class="seg seg-wide seg-auto"><button type="button" data-keeper-mode="rules"' + (S.mem.keeperMode === "rules" ? ' class="sel"' : "") + '>' + esc(t("memModeRules")) + '</button>' +
      '<button type="button" data-keeper-mode="llm"' + (S.mem.keeperMode === "llm" ? ' class="sel"' : "") + '>' + esc(t("memModeLlm")) + '</button></span></div>' +
      '<div class="row" style="margin-top:10px"><button class="btn primary" type="button" id="memKeeperRun">' + esc(t("memRunKeeper")) + '</button>' +
      '<span id="memKeeperMsg" style="font-size:13px"></span></div>' +
      '<div id="memKeeperResult" style="margin-top:10px"></div>' +
      '<h3 style="margin-top:14px">' + esc(t("memKeeperRuns")) + '</h3><div id="memKeeperRuns"></div></div>' +
      '<p class="fld-label"><span>' + esc(t("memLogTitle")) + '</span></p><div class="set-card"><div id="memLog"></div></div>' +
      '<p class="fld-label"><span>' + esc(t("memListTitle")) + '</span></p><div class="set-card">' +
      '<div class="row" style="margin-top:8px"><input id="memSearch" class="input" type="search" placeholder="' + esc(t("memSearchPh")) + '" value="' + esc(S.mem.q) + '" style="flex:1;min-width:160px">' +
      '<select class="input" id="memKindFilter" style="width:auto">' + kindOpts + '</select></div>' +
      '<div id="memList"></div>' +
      '<div class="row" style="margin-top:10px"><button class="btn" type="button" id="memExportJson">' + esc(t("memExportJson")) + '</button>' +
      '<button class="btn" type="button" id="memExportMd">' + esc(t("memExportMd")) + '</button></div></div>' +
      '<p class="fld-label"><span>' + esc(t("memAddTitle")) + '</span></p><div class="set-card"><div style="display:grid;gap:12px;margin-top:8px">' +
      '<label class="fld"><span>' + esc(t("memKind")) + '</span><select class="input" id="memAddKind">' +
      MEM_KINDS.map(function (k) { return '<option value="' + k + '">' + esc(memKindLabel(k)) + "</option>"; }).join("") + "</select></label>" +
      '<label class="fld"><span>' + esc(t("memContent")) + '</span><textarea class="input" id="memAddContent" rows="3" placeholder="' + esc(t("memContentPh")) + '"></textarea></label>' +
      '<label class="fld"><span>' + esc(t("memImportance")) + ' — <b id="memAddImpVal">3</b> / 5</span><input type="range" id="memAddImp" min="1" max="5" step="1" value="3"></label>' +
      '<div class="row"><button class="btn primary" type="button" id="memAddBtn">' + esc(t("memAdd")) + '</button>' +
      '<span id="memAddMsg" style="font-size:13px"></span></div></div></div>' +
      '<div class="set-card"><h2>' + esc(t("memBudget")) + '</h2><div id="memSettingsBody"></div>' +
      '<p id="memKeeperLlmNote" class="notice info" hidden>' + esc(t("memKeeperLlmOff")) + '</p></div>' +
      '<button class="btn-ghost-full danger" type="button" id="memDeleteAll" style="margin-top:14px">' + esc(t("memDeleteAll")) + '</button>';
    // Add form
    $("memAddImp").addEventListener("input", function (e) { $("memAddImpVal").textContent = e.target.value; });
    $("memAddBtn").addEventListener("click", function () {
      var content = $("memAddContent").value.trim();
      if (!content) { $("memAddMsg").textContent = t("errSend", { e: "content is required" }); return; }
      $("memAddMsg").textContent = t("loading");
      memCall("/api/v3/memory", "POST", { kind: $("memAddKind").value, content: content, importance: parseInt($("memAddImp").value, 10) })
        .then(function () {
          $("memAddContent").value = ""; $("memAddMsg").textContent = "";
          toast(t("memAdded")); memLoadAll();
        }).catch(function (e) { $("memAddMsg").textContent = t("errSend", { e: e.message }); });
    });
    // Search + kind filter (client-side over the loaded list)
    $("memSearch").addEventListener("input", function (e) { S.mem.q = e.target.value; memDrawList(); });
    var kf = $("memKindFilter");
    kf.value = S.mem.kind;
    kf.addEventListener("change", function () { S.mem.kind = kf.value; memDrawList(); });
    $("memPersonalToggle").addEventListener("change", function (e) {
      var cur = memSettingsObj();
      memCall("/api/v3/memory/settings", "POST", { enabled: e.target.checked, context_budget_tokens: cur.context_budget_tokens, keeper_llm_enabled: cur.keeper_llm_enabled, keeper_model: cur.keeper_model || "auto" })
        .then(function () { toast(t("memSettingsSaved")); memLoadAll(); })
        .catch(function (err) { toast(t("errSend", { e: err.message })); renderPage(); });
    });
    $("memOneContextToggle").addEventListener("change", function (e) { LS.set("meguri.mem.oneContext", e.target.checked); });
    $("memKeeperAiToggle").addEventListener("change", function (e) { LS.set("meguri.mem.keeperAi", e.target.checked); });
    body.querySelectorAll("[data-keeper-sched]").forEach(function (b) {
      b.addEventListener("click", function () { LS.set("meguri.mem.keeperSchedule", b.getAttribute("data-keeper-sched")); renderPage(); });
    });
    $("memDeleteAll").addEventListener("click", function () {
      if (!S.mem.list.length) return;
      if (!window.confirm(t("memDeleteAll") + "?")) return;
      var ids = S.mem.list.map(function (m) { return m.id; });
      var next = function (k) {
        if (k >= ids.length) { memLoadAll(); return; }
        memCall("/api/v3/memory/" + encodeURIComponent(ids[k]), "DELETE").then(function () { next(k + 1); }).catch(function (e) { toast(t("errSend", { e: e.message })); });
      };
      next(0);
    });
    // Keeper mode + run
    body.querySelectorAll("[data-keeper-mode]").forEach(function (b) {
      b.addEventListener("click", function () {
        S.mem.keeperMode = b.getAttribute("data-keeper-mode");
        renderPage();
      });
    });
    $("memKeeperRun").addEventListener("click", function () {
      var s = memSettingsObj();
      if (S.mem.keeperMode === "llm" && !s.keeper_llm_enabled) {
        $("memKeeperLlmNote").hidden = false;
        $("memKeeperMsg").textContent = t("memKeeperLlmOff");
        return;
      }
      $("memKeeperMsg").textContent = t("memKeeperRunning");
      var payload = { mode: S.mem.keeperMode };
      if (S.mem.keeperMode === "llm") payload.model = s.keeper_model || "auto";
      memCall("/api/v3/memory/keeper/run", "POST", payload).then(function (r) {
        S.mem.lastRun = r.run || r;
        $("memKeeperMsg").textContent = "";
        if (S.mem.lastRun.error) toast(t("errSend", { e: S.mem.lastRun.error }));
        else toast(t("memKeeperDone"));
        memLoadAll();
      }).catch(function (e) {
        // Honest backend error (e.g. no LLM account): never fake success.
        S.mem.lastRun = { mode: S.mem.keeperMode, status: "error", merged: 0, superseded: 0, proposals: 0, error: e.message };
        $("memKeeperMsg").textContent = t("errSend", { e: e.message });
        memDrawKeeper();
      });
    });
    // Export
    $("memExportJson").addEventListener("click", function () { memExport("json"); });
    $("memExportMd").addEventListener("click", function () { memExport("md"); });
    memDrawAll();
    memLoadAll();
  }

  /* ---------------- appearance ---------------- */
  var builderEdit = null;
  function renderAppearancePage(body) {
    var langName = { en: "English", id: "Bahasa Indonesia", ja: "日本語" };
    var langSub = { en: t("langRowSubEn"), id: t("langRowSubId"), ja: t("langRowSubJa") };
    var checkSvg = '<svg class="ic check" viewBox="0 0 24 24"><path d="m4.5 12.5 5 5 10-11"/></svg>';
    var html = "";
    html += '<p class="fld-label"><span>Bahasa · Language · 言語</span></p><div class="set-card">' +
      ["en", "id", "ja"].map(function (l) {
        return '<button type="button" class="lang-row' + (S.lang === l ? " sel" : "") + '" data-lang="' + l + '">' +
          '<span class="txt"><b>' + esc(langName[l]) + '</b><span>' + esc(langSub[l]) + '</span></span>' +
          (l === "en" ? '<span class="pill ok">' + esc(t("langDefault")) + '</span>' : "") + checkSvg + '</button>';
      }).join("") +
      '<div class="lang-preview"><b>' + esc(t("greetTitle")) + '</b><span>' + esc(t("langPreviewSub")) + '</span></div></div>';
    html += '<p class="fld-label"><span>' + esc(t("themeTitle")) + '</span></p><div class="set-card">' +
      '<div class="set-row stack"><span class="txt"><b>' + esc(t("themeTitle")) + '</b><span>' + esc(t("themeSub")) + '</span></span>' +
      '<span class="seg seg-wide seg-auto">' +
      [["sakura", t("themeSakura")], ["yozakura", t("themeYozakura")], ["system", t("themeSystem")]].map(function (x) {
        return '<button type="button" data-theme-pick="' + x[0] + '"' + (S.theme === x[0] ? ' class="sel"' : "") + ">" + esc(x[1]) + "</button>";
      }).join("") + '</span></div>' +
      '<div class="set-row"><span class="txt"><b>' + esc(t("glassTitle")) + '</b><span>' + esc(t("glassSub")) + '</span></span>' +
      '<label class="switch"><input type="checkbox" id="glassToggle"' + (S.glass ? " checked" : "") + '><span class="tr"></span></label></div>' +
      '<div class="set-row"><span class="txt"><b>' + esc(t("animTitle")) + '</b><span>' + esc(t("animSub")) + '</span></span>' +
      '<label class="switch"><input type="checkbox" id="animToggle"' + (LS.get("meguri.anim.bg", true) ? " checked" : "") + '><span class="tr"></span></label></div>' +
      '<div class="set-row"><span class="txt"><b>' + esc(t("petalTitle")) + '</b><span>' + esc(t("petalSub")) + '</span></span>' +
      '<label class="switch"><input type="checkbox" id="petalToggle"' + (LS.get("meguri.anim.petals", true) ? " checked" : "") + '><span class="tr"></span></label></div></div>';
    var logoPanel = function (dark) {
      var lg = dark
        ? '<span class="meguri-logo"><img class="lg-light" src="icons/meguri-logo-light.webp" alt=""><img class="lg-dark" src="icons/meguri-logo-dark.webp" alt=""></span>'
        : '<span class="meguri-logo"><img class="lg-light" src="icons/meguri-logo-light.webp" alt=""><img class="lg-dark" src="icons/meguri-logo-dark.webp" alt=""></span>';
      return '<div class="lc-panel ' + (dark ? "lc-dark" : "lc-light") + '">' + lg +
        ["openai", "gemini", "claudecode", "huggingface", "groq", "sambanova", "midjourney"].map(function (pid) { return logoHtml(pid, "sm"); }).join("") + '</div>';
    };
    html += '<p class="fld-label"><span>' + esc(t("logoThemeTitle")) + '</span></p><div class="set-card">' +
      '<div class="set-row"><span class="txt"><b>' + esc(t("logoThemeTitle")) + '</b><span>' + esc(t("logoThemeSub")) + '</span></span></div>' +
      '<div class="logo-check">' + logoPanel(false) + logoPanel(true) +
      '<div class="lc-cap"><span>' + esc(t("logoThemeLight")) + '</span><span>' + esc(t("logoThemeDark")) + '</span></div></div></div>';
    html += '<p class="fld-label"><span>' + esc(t("paletteTitle")) + '</span></p><div class="set-card"><div class="pal-grid">' +
      PALETTES.map(function (pal) {
        var grad = { sakura: "linear-gradient(135deg,#f7a8c0,#b8326a)", matcha: "linear-gradient(135deg,#a9cf8f,#4e7a3a)", sora: "linear-gradient(135deg,#93bdf0,#1f66c2)", fuji: "linear-gradient(135deg,#bda6f2,#6d3fc4)", yuzu: "linear-gradient(135deg,#f5cd7d,#a86a08)" }[pal.id] || pal.color;
        var nm = { sakura: t("paletteNameSakura"), matcha: t("paletteNameMatcha"), sora: t("paletteNameSora"), fuji: t("paletteNameFuji"), yuzu: t("paletteNameYuzu") }[pal.id] || pal.id;
        return '<button class="pal-cell' + (S.palette === pal.color ? " sel" : "") + '" type="button" data-palette="' + pal.color + '"><span class="pal-dot" style="background:' + grad + '"></span>' + esc(nm) + '</button>';
      }).join("") + '</div>' +
      '<div class="set-row"><label class="color-pick"><input type="color" id="paletteCustom" value="' + esc(S.palette || "#b8326a") + '" aria-label="' + esc(t("paletteCustom")) + '"><span class="txt"><b>' + esc(t("paletteCustom")) + '</b><span>' + esc(t("paletteNote")) + '</span></span></label>' +
      '<button class="link-btn" type="button" id="paletteReset">' + esc(t("paletteReset")) + '</button></div>' +
      '<p class="fld-note" style="margin-bottom:8px">' + esc(t("paletteNote")) + '</p></div>';
    html += '<p class="fld-label"><span>' + esc(t("customThemes")) + '</span></p><div class="set-card"><div id="themeList"></div>' +
      '<p class="fld-note" style="margin-bottom:8px">' + esc(t("customNote")) + '</p>' +
      '<button class="btn-new" type="button" id="themeNewBtn">+ ' + esc(t("customNew")) + '</button>' +
      '<div class="data-grid" style="margin-top:9px"><button class="data-btn" type="button" id="themeExportBtn">' + esc(t("customExport")) + '</button>' +
      '<label class="data-btn" style="cursor:pointer">' + esc(t("customImport")) + '<input type="file" id="themeImportFile" accept="application/json,.json" hidden></label></div>' +
      '<p id="themeIoMsg" style="font-size:13px"></p>' +
      '<div id="themeBuilder"></div></div>';
    body.innerHTML = html;
    // (A18) The dead "Start with suggestions" card lived here; the
    // working suggestions toggle is now in Settings > Conversation.
    body.innerHTML = html;
    body.querySelectorAll("[data-lang]").forEach(function (b) {
      b.addEventListener("click", function () { setLang(b.getAttribute("data-lang")); });
    });
    body.querySelectorAll("[data-theme-pick]").forEach(function (b) {
      b.addEventListener("click", function () { S.theme = b.getAttribute("data-theme-pick"); applyTheme(); renderPage(); });
    });
    $("glassToggle").addEventListener("change", function (e) { S.glass = e.target.checked; applyTheme(); });
    var applyAnimPrefs = function () {
      document.body.classList.toggle("anim-off", !LS.get("meguri.anim.bg", true));
      document.body.classList.toggle("petals-off", !LS.get("meguri.anim.petals", true));
    };
    applyAnimPrefs();
    $("animToggle").addEventListener("change", function (e) { LS.set("meguri.anim.bg", e.target.checked); applyAnimPrefs(); });
    $("petalToggle").addEventListener("change", function (e) { LS.set("meguri.anim.petals", e.target.checked); applyAnimPrefs(); });
    body.querySelectorAll("[data-palette]").forEach(function (b) {
      b.addEventListener("click", function () { S.palette = b.getAttribute("data-palette"); applyTheme(); renderPage(); });
    });
    $("paletteCustom").addEventListener("input", function (e) { S.palette = e.target.value; applyTheme(); });
    $("paletteCustom").addEventListener("change", function () { renderPage(); });
    $("paletteReset").addEventListener("click", function () { S.palette = null; applyTheme(); renderPage(); });
    renderThemeList();
    $("themeNewBtn").addEventListener("click", function () { builderEdit = null; renderThemeBuilder(); });
    $("themeExportBtn").addEventListener("click", function () {
      download("meguri-themes.json", JSON.stringify(S.customThemes, null, 2), "application/json");
      toast(t("customExported"));
    });
    $("themeImportFile").addEventListener("change", function (e) {
      var f = e.target.files && e.target.files[0];
      if (!f) return;
      var r = new FileReader();
      r.onload = function () {
        try {
          var data = JSON.parse(r.result);
          var list = Array.isArray(data) ? data : (data.themes || null);
          if (!list || !list.every(function (x) { return x && typeof x.name === "string" && x.light && x.dark; })) throw new Error("bad file");
          list.forEach(function (x) {
            var idx = -1;
            S.customThemes.forEach(function (y, i) { if (y.name === x.name) idx = i; });
            if (idx >= 0) S.customThemes[idx] = x; else S.customThemes.push(x);
          });
          LS.set("meguri.themes.custom.v1", S.customThemes);
          $("themeIoMsg").textContent = t("customImported");
          renderPage();
        } catch (err) { $("themeIoMsg").textContent = t("customImportFail"); }
      };
      r.readAsText(f);
      e.target.value = "";
    });
  }
  function renderThemeList() {
    var box = $("themeList");
    if (!box) return;
    if (!S.customThemes.length) { box.innerHTML = '<p class="empty">—</p>'; return; }
    box.innerHTML = S.customThemes.map(function (th) {
      var active = S.theme === "custom:" + th.name;
      return '<div class="row between" style="padding:8px 0;border-top:1px solid var(--border)"><span><b>' + esc(th.name) + "</b> " + (active ? '<span class="pill ok">' + esc(t("on")) + "</span>" : "") + "</span>" +
        '<span class="row"><button class="btn small" type="button" data-th-apply="' + esc(th.name) + '">' + esc(t("apply")) + "</button>" +
        '<button class="btn small" type="button" data-th-edit="' + esc(th.name) + '">' + esc(t("edit")) + "</button>" +
        '<button class="btn small danger" type="button" data-th-del="' + esc(th.name) + '">' + esc(t("delete")) + "</button></span></div>";
    }).join("");
    box.querySelectorAll("[data-th-apply]").forEach(function (b) {
      b.addEventListener("click", function () { S.theme = "custom:" + b.getAttribute("data-th-apply"); applyTheme(); renderPage(); });
    });
    box.querySelectorAll("[data-th-edit]").forEach(function (b) {
      b.addEventListener("click", function () { builderEdit = b.getAttribute("data-th-edit"); renderThemeBuilder(); });
    });
    box.querySelectorAll("[data-th-del]").forEach(function (b) {
      b.addEventListener("click", function () {
        var name = b.getAttribute("data-th-del");
        if (!window.confirm(t("confirmTitle"))) return;
        S.customThemes = S.customThemes.filter(function (x) { return x.name !== name; });
        if (S.theme === "custom:" + name) S.theme = "sakura";
        LS.set("meguri.themes.custom.v1", S.customThemes);
        applyTheme(); renderPage(); toast(t("customDeleted"));
      });
    });
  }
  function renderThemeBuilder() {
    var box = $("themeBuilder");
    if (!box) return;
    var th = null;
    if (builderEdit) S.customThemes.forEach(function (x) { if (x.name === builderEdit) th = x; });
    var base = th ? th.base : "light";
    var L = th ? th.light : { bg: "#fff8f6", surface: "#ffffff", accent: "#b8326a", text: "#331c26" };
    var D = th ? th.dark : { bg: "#17101a", surface: "#221826", accent: "#ff8fb3", text: "#f7e8ee" };
    var colorRow = function (prefix, v) {
      return [["bg", t("customBg")], ["surface", t("customSurface")], ["accent", t("customAccent")], ["text", t("customText")]].map(function (f) {
        return '<label class="fld"><span>' + esc(f[1]) + '</span><input type="color" id="' + prefix + f[0] + '" value="' + esc(v[f[0]]) + '" style="width:100%;height:40px;border:1px solid var(--border);border-radius:8px;background:var(--surface);padding:2px"></label>';
      }).join("");
    };
    box.innerHTML = '<div style="display:grid;gap:12px;margin-top:14px;border-top:1px solid var(--border);padding-top:14px">' +
      '<label class="fld"><span>' + esc(t("customName")) + '</span><input class="input" id="tbName" type="text" value="' + esc(th ? th.name : "") + '" autocomplete="off"></label>' +
      '<label class="fld"><span>' + esc(t("customBase")) + '</span><select class="input" id="tbBase"><option value="light"' + (base === "light" ? " selected" : "") + ">" + esc(t("customBaseLight")) + '</option><option value="dark"' + (base === "dark" ? " selected" : "") + ">" + esc(t("customBaseDark")) + '</option></select></label>' +
      "<p>" + esc(t("customPaired")) + "</p>" +
      "<h3>" + esc(t("customLight")) + '</h3><div style="display:grid;grid-template-columns:1fr 1fr;gap:10px">' + colorRow("tbL", L) + "</div>" +
      "<h3>" + esc(t("customDark")) + '</h3><div style="display:grid;grid-template-columns:1fr 1fr;gap:10px">' + colorRow("tbD", D) + "</div>" +
      '<label class="fld"><span>' + esc(t("customBgImage")) + '</span><input type="file" id="tbBg" accept="image/*"></label>' +
      '<p style="font-size:12.5px;color:var(--muted)">' + esc(t("customBgImageNote")) + "</p>" +
      '<div class="theme-preview" id="tbPreview"><b>' + esc(t("customPreview")) + '</b><span>' + esc(t("greetTitle")) + '</span><span class="row"><button class="btn small primary" type="button">' + esc(t("send")) + "</button></span></div>" +
      '<div class="row"><button class="btn primary" type="button" id="tbSave">' + esc(t("customSave")) + "</button>" +
      '<button class="btn" type="button" id="tbCancel">' + esc(t("cancel")) + "</button></div></div>";
    var read = function () {
      return {
        name: $("tbName").value.trim(),
        base: $("tbBase").value,
        light: { bg: $("tbLbg").value, surface: $("tbLsurface").value, accent: $("tbLaccent").value, text: $("tbLtext").value },
        dark: { bg: $("tbDbg").value, surface: $("tbDsurface").value, accent: $("tbDaccent").value, text: $("tbDtext").value }
      };
    };
    var preview = function () {
      var v = read();
      var cur = v.base === "dark" ? v.dark : v.light;
      var pv = $("tbPreview");
      pv.style.background = cur.bg; pv.style.color = cur.text;
      pv.querySelector(".btn").style.background = cur.accent;
    };
    ["tbLbg", "tbLsurface", "tbLaccent", "tbLtext", "tbDbg", "tbDsurface", "tbDaccent", "tbDtext", "tbBase"].forEach(function (id) {
      $(id).addEventListener("input", preview);
    });
    preview();
    $("tbCancel").addEventListener("click", function () { builderEdit = null; box.innerHTML = ""; });
    $("tbBg").addEventListener("change", function (e) {
      var f = e.target.files && e.target.files[0];
      if (!f) return;
      if (f.size > 500 * 1024) { toast(t("fileTooLarge", { n: 500 })); return; }
      var r = new FileReader();
      r.onload = function () { box._bgImage = r.result; toast(t("customSaved")); };
      r.readAsDataURL(f);
    });
    $("tbSave").addEventListener("click", function () {
      var v = read();
      if (!v.name) { toast(t("customName")); return; }
      if (box._bgImage) v.bgImage = box._bgImage;
      else if (th && th.bgImage) v.bgImage = th.bgImage;
      var idx = -1;
      S.customThemes.forEach(function (x, i) { if (x.name === v.name) idx = i; });
      if (idx >= 0) S.customThemes[idx] = v; else S.customThemes.push(v);
      LS.set("meguri.themes.custom.v1", S.customThemes);
      S.theme = "custom:" + v.name;
      applyTheme(); toast(t("customSaved")); renderPage();
    });
  }

  /* ---------------- data / about / token saver / integrations / account / translator / proxy ---------------- */
  function renderDataPage(body) {
    var svgExp = '<svg class="ic" viewBox="0 0 24 24"><path d="M12 3v12m0 0 4-4m-4 4-4-4"/><path d="M4 17v2a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-2"/></svg>';
    var svgImp = '<svg class="ic" viewBox="0 0 24 24"><path d="M12 15V3m0 0 4 4m-4-4L8 7"/><path d="M4 17v2a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-2"/></svg>';
    var svgBk = '<svg class="ic" viewBox="0 0 24 24"><ellipse cx="12" cy="5.5" rx="8" ry="3"/><path d="M4 5.5V12c0 1.7 3.6 3 8 3s8-1.3 8-3V5.5"/><path d="M4 12v6.5c0 1.7 3.6 3 8 3s8-1.3 8-3V12"/></svg>';
    var svgRs = '<svg class="ic" viewBox="0 0 24 24"><path d="M3 12a9 9 0 1 0 3-6.7"/><path d="M3 4v5h5"/></svg>';
    var svgDel = '<svg class="ic" viewBox="0 0 24 24"><path d="M4 7h16M9 7V5a1 1 0 0 1 1-1h4a1 1 0 0 1 1 1v2m3 0-1 13a2 2 0 0 1-2 2H9a2 2 0 0 1-2-2L6 7"/></svg>';
    body.innerHTML = '<div class="data-grid">' +
      '<button class="data-btn" type="button" id="dataExport">' + svgExp + esc(t("dataExportChats")) + '</button>' +
      '<button class="data-btn" type="button" id="dataImportBtn">' + svgImp + esc(t("dataImportChats")) + '<input type="file" id="dataImport" accept="application/json,.json" hidden></button>' +
      '<button class="data-btn" type="button" id="dataBackup">' + svgBk + esc(t("dataBackup")) + '</button>' +
      '<button class="data-btn" type="button" id="dataRestoreBtn">' + svgRs + esc(t("dataRestore")) + '<input type="file" id="dataRestore" accept="application/json,.json" hidden></button>' +
      '<button class="data-btn danger" type="button" id="dataDeleteAll">' + svgDel + esc(t("dataDeleteAll")) + '</button></div>' +
      '<p class="fld-note">' + esc(t("dataNote")) + '</p><p id="dataMsg" style="font-size:13px"></p>';
    $("dataExport").addEventListener("click", exportChatMd);
    $("dataBackup").addEventListener("click", function () {
      download("meguri-chats.json", JSON.stringify(S.chats, null, 2), "application/json");
    });
    var doImport = function (input) {
      var f = input.files && input.files[0];
      if (!f) return;
      var r = new FileReader();
      r.onload = function () {
        try {
          var data = JSON.parse(r.result);
          if (!Array.isArray(data) || (data.length && !data[0].messages)) throw new Error("bad file");
          S.chats = data.concat(S.chats); saveChats(); renderAll();
          $("dataMsg").textContent = t("dataImported");
        } catch (err) { $("dataMsg").textContent = t("dataImportFail"); }
      };
      r.readAsText(f);
      input.value = "";
    };
    $("dataImportBtn").addEventListener("click", function () { $("dataImport").click(); });
    $("dataImport").addEventListener("change", function (e) { doImport(e.target); });
    $("dataRestoreBtn").addEventListener("click", function () { $("dataRestore").click(); });
    $("dataRestore").addEventListener("change", function (e) { doImport(e.target); });
    $("dataDeleteAll").addEventListener("click", function () {
      if (!window.confirm(t("dataDeleteConfirm"))) return;
      S.chats = []; S.activeChatId = null; saveChats(); renderAll();
    });
  }
  var CHANGELOG = [
    ["v0.3.1", "2026-12-10", ["Spec fixes: Format Translator (OpenAI / Anthropic / Gemini / Codex), RTK Token Saver + Caveman Mode, Proxy Pools, MITM Bridge (local CA, loopback only), Voice (device speech), update check.",
      "Real Perplexity /v1/search, incremental encrypted sync with per-device credentials, mDNS LAN discovery, native agent tool calling (OpenAI-compatible, Anthropic, Azure).",
      "Startup stall fixed (providers seeded, keyless sync skipped, pricing FK fixed), live UI restyled to the Meguri Mobile Mockup page by page."]],
    ["v0.3.0", "2026-12-09", ["Agent Mode slice — automatic from prompt intent, plan before execution, permission before writes/commands/push, preview in chat; Git integrations in Settings › Integrations.",
      "UI slice — chat-first dashboard (Sakura / Yozakura), Settings full pages, provider detail pages.", "Custom providers (Ollama, LM Studio, own server) with automatic model detection.", "Monthly cost budget + automatic switch to free models.", "Model comparison, file attachments, and UI languages EN · ID · JA."]],
    ["v0.2.1", "2026-12-01", ["Terminal Chat CLI: pinned status bar, splash, hanging-indent wrap, popup fix.", "Dashboard: provider status lines, empty states, Connections + Risk Notice.", "Provider: disabled models for OpenAI-compatible providers."]],
    ["v0.2.0", "2026-11-30", ["OpenAI-compatible /v1 proxy with failover and key round-robin.", "Providers: OpenAI, Gemini, Groq, Anthropic, Claude Code.", "YAML config, keys local only, localhost dashboard."]],
    ["v0.1.0", "2026-11-30", ["First working Meguri: Go single binary + vanilla-JS dashboard.", "/v1 proxy, aliases auto / fast / smart."]]
  ];
  var SOCIALS = [
    ["GitHub", "21xthSerenade", "https://github.com/21xthSerenade"],
    ["Facebook", "21xthSerenade", "https://facebook.com/21xthSerenade"],
    ["Instagram", "takayuki_404", "https://instagram.com/takayuki_404"],
    ["X", "21xth_Serenade", "https://x.com/21xth_Serenade"],
    ["Telegram", "S1xthSerenade", "https://t.me/S1xthSerenade"],
    ["Line", "hoshilily.yuki", "https://line.me/ti/p/hoshilily.yuki"],
    ["Discord", "21xth_Serenade", "https://discord.com/users/789863859330351124"],
    ["LinkedIn", "0xyuki", "https://linkedin.com/in/0xyuki"]
  ];
  function renderAboutPage(body) {
    var ver = S.health ? (S.health.version || "v0.3.0-dev") : "v0.3.0-dev";
    var lastChecked = LS.get("meguri.updates.lastChecked", "");
    var autoUpd = LS.get("meguri.updates.auto", true);
    var html = '<div class="about-hero">' +
      '<span class="logo-mark meguri-logo"><img class="lg-light" src="icons/meguri-logo-light.webp" alt="" data-logo-light="icons/meguri-logo-light.webp" data-logo-dark="icons/meguri-logo-dark.webp"><img class="lg-dark" src="icons/meguri-logo-dark.webp" alt="" data-logo-light="icons/meguri-logo-light.webp" data-logo-dark="icons/meguri-logo-dark.webp"></span>' +
      '<b>Meguri</b><span class="brand-sub"><span class="jp">めぐり</span><span class="jp-i18n"> · ' + esc(t("aboutTagline")) + '</span></span>' +
      '<span class="pill ok" style="margin-top:8px" id="aboutVersionPill">Version ' + esc(ver) + '</span></div>';
    html += '<div class="set-card">' +
      '<div class="set-row"><span class="txt"><b>' + esc(t("aboutCurrent")) + '</b><span id="aboutVersionTxt">Meguri ' + esc(ver) + '</span></span>' +
      '<span class="pill off" id="aboutUpdPill">' + esc(t("aboutNotChecked")) + '</span></div>' +
      '<div class="set-row"><span class="txt"><b>' + esc(t("aboutChecked")) + '</b><span id="aboutCheckedTxt">' + esc(lastChecked || t("aboutNeverChecked")) + '</span></span></div>' +
      '<div class="set-row"><span class="txt"><b>' + esc(t("aboutAutoUpd")) + '</b><span>' + esc(t("aboutAutoUpdSub")) + '</span></span>' +
      '<label class="switch"><input type="checkbox" id="aboutAutoUpdToggle"' + (autoUpd ? " checked" : "") + '><span class="tr"></span></label></div>' +
      '<button class="btn-primary-sm" id="aboutCheck" style="margin:4px 0 10px"><svg class="ic" viewBox="0 0 24 24"><path d="M21 12a9 9 0 1 1-2.64-6.36"/><path d="M21 3v6h-6"/></svg>' + esc(t("aboutCheck")) + '</button>' +
      '<p id="aboutCheckMsg" style="font-size:13px">' + esc(t("aboutCheckNote")) + '</p></div>';
    html += '<div id="updateBox" hidden></div>';
    html += '<p class="fld-label"><span>' + esc(t("aboutChangelog")) + '</span></p><div class="set-card">' +
      CHANGELOG.map(function (v) {
        var cur = v[0] === ver;
        return '<div class="cl-item"><div class="cl-head"><b>' + esc(v[0]) + '</b>' +
          (cur ? '<span class="pill ok">' + esc(t("aboutCurrentVer")) + '</span>' : "") +
          '<span class="when">' + esc(v[1]) + '</span></div>' +
          '<ul>' + v[2].map(function (line) { return "<li>" + esc(line) + "</li>"; }).join("") + "</ul></div>";
      }).join("") + "</div>";
    html += '<p class="fld-label"><span>' + esc(t("aboutAuthTitle")) + '</span></p><div class="set-card">' +
      '<div class="set-row"><span class="txt"><b>' + esc(t("aboutAuthLocal")) + '</b><span>' + esc(t("aboutAuthLocalSub")) + '</span></span><span class="pill ok">' + esc(t("accLocal")) + '</span></div>' +
      '<div class="set-row stack"><span class="txt"><b>' + esc(t("aboutAuthFuture")) + '</b><span>' + esc(t("aboutAuthFutureSub")) + '</span></span>' +
      '<div class="future-note" style="margin-top:2px">' + infoSvg() + '<span><b>' + esc(t("note")) + ':</b> ' + esc(t("aboutAuthNote")) + '</span></div></div></div>';
    html += '<p class="fld-label"><span>' + esc(t("infoTitle")) + '</span></p><div class="set-card">' +
      '<div class="set-row"><span class="txt"><b>' + esc(t("aboutEngine")) + '</b><span>' + esc(t("aboutEngineSub")) + '</span></span></div>' +
      '<div class="set-row"><span class="txt"><b>' + esc(t("aboutCredit")) + '</b><span>' + esc(t("aboutCreditSub")) + '</span></span></div>' +
      '<div class="set-row"><span class="txt"><b>' + esc(t("aboutThemeBuiltin")) + '</b><span>' + esc(t("aboutThemeCredit")) + '</span></span></div>' +
      '<div class="set-row"><span class="txt"><b>' + esc(t("aboutLocal")) + '</b><span>' + esc(t("aboutLocalSub")) + '</span></span></div></div>';
    html += '<p class="fld-label"><span>' + esc(t("aboutSocial")) + '</span></p><div class="social-grid">' +
      SOCIALS.map(function (sl) {
        return '<a class="social-pill" href="' + esc(sl[2]) + '" target="_blank" rel="noopener"><span class="social-ic" style="--brand:#b8326a"><b>' + esc(sl[0].charAt(0)) + '</b></span><span class="social-txt"><b>' + esc(sl[0]) + '</b><span>' + esc(sl[1]) + '</span></span><svg class="ic sm social-arrow" viewBox="0 0 24 24"><path d="M7 17 17 7M8 7h9v9"/></svg></a>';
      }).join("") + "</div>";
    body.innerHTML = html;
    $("aboutAutoUpdToggle").addEventListener("change", function (e) { LS.set("meguri.updates.auto", e.target.checked); });
    $("aboutCheck").addEventListener("click", function () {
      var msg = $("aboutCheckMsg");
      msg.textContent = t("loading");
      api("/api/v3/updates").then(function (r) {
        var now = new Date().toLocaleString();
        LS.set("meguri.updates.lastChecked", now);
        $("aboutCheckedTxt").textContent = now;
        if (r.error) { msg.textContent = t("updateError", { e: r.error }); return; }
        if (!r.latest) { $("aboutUpdPill").textContent = t("updateLatest", { v: r.current }); msg.textContent = t("updateNoRelease"); return; }
        if (r.update_available) {
          $("aboutUpdPill").textContent = t("aboutNextVer") + " " + r.latest;
          $("updateBox").hidden = false;
          $("updateBox").innerHTML = '<p class="fld-label"><span>' + esc(t("updateAvailable", { v: r.latest })) + '</span><span class="upd-badge">' + esc(t("newBadge")) + '</span></p>' +
            '<div class="set-card"><div class="set-row"><span class="txt"><b>Meguri ' + esc(r.latest) + '</b><span>' + esc(t("updateAvailableNote")) + '</span></span><span class="pill new">' + esc(r.latest) + '</span></div>' +
            '<a class="btn-new" style="margin:6px 0 10px;text-decoration:none" href="' + esc(r.url || "https://github.com/21xthSerenade/meguri/releases") + '" target="_blank" rel="noopener">' + esc(t("aboutCheck")) + ' · GitHub Releases</a>' +
            '<p class="fld-note" style="margin-bottom:8px">' + esc(t("updateDownloadNote")) + '</p></div>';
          msg.textContent = t("updateAvailable", { v: r.latest });
        } else {
          $("aboutUpdPill").textContent = t("updateLatest", { v: r.current });
          msg.textContent = t("updateLatest", { v: r.current });
        }
      }).catch(function (err) { msg.textContent = t("updateError", { e: err.message }); });
    });
  }
  function renderTokenSaverPage(body) {
    var unit = S.lang === "id" ? " pesan" : S.lang === "ja" ? " 件" : " messages";
    var st = S.lastTokenSaver;
    var measured = st && st.applied;
    var orig = measured ? (st.original_tokens_estimate || 0) : 19020;
    var comp = measured ? (st.compressed_tokens_estimate || 0) : 12853;
    var saved = measured ? (st.saved_tokens_estimate || 0) : 6167;
    var pct = measured ? (st.saved_percent_estimate || 0) : 32;
    var withW = orig > 0 ? Math.round(100 * comp / orig) : 0;
    var html = "";
    // RTK Token Saver.
    html += '<div class="fld-label"><span>' + esc(t("tokenRtk")) + '</span></div><div class="set-card">' +
      setRow(t("tokenRtk"), t("tokenRtkSub"), switchHtml("tsRtk", false)) +
      '<div class="set-row stack"><span class="txt"><b>' + esc(t("tokenRtkThreshold")) + '</b><span>' + esc(t("tokenRtkThresholdSub")) + '</span></span>' +
      segHtml("tsThreshold", [[20, "20" + unit], [50, "50" + unit], [100, "100" + unit]], 50) + '</div>' +
      '<p id="tsMsg" style="font-size:13px"></p></div>';
    // Caveman Mode.
    html += '<div class="fld-label"><span>' + esc(t("tokenCaveman")) + '</span></div><div class="set-card">' +
      setRow(t("tokenCaveman"), t("tokenCavemanSub"), switchHtml("tsCaveman", false)) +
      '<div class="set-row stack"><span class="txt"><b>' + esc(t("tokenCavemanLevel")) + '</b><span>' + esc(t("tokenCavemanDesc")) + '</span></span>' +
      '<div class="seg seg-wide" id="tsLevel">' + [1, 2, 3, 4, 5].map(function (n) {
        return '<button type="button" data-ts-level="' + n + '"' + (n === 3 ? ' class="on"' : '') + '>' + n + '</button>';
      }).join("") + '</div></div></div>';
    // Saving preview.
    html += '<div class="fld-label"><span>' + esc(t("tokenPreview")) + '</span></div><div class="set-card">' +
      '<div class="q-row"><div class="q-top"><div style="flex:1;min-width:0"><div style="font-weight:700;font-size:.92rem">' + esc(t("tokenPreviewSample")) + '</div>' +
      '<div class="q-sub" style="margin-top:2px">' + esc(t("tokenPreviewSampleSub")) + (measured ? "" : " · " + esc(t("tokenPreviewNote"))) + '</div></div>' +
      '<span class="pv-save">−' + esc(String(pct)) + '%</span></div></div>' +
      '<div class="q-row"><div class="q-top"><span style="flex:1">' + esc(t("tokenPreviewWithout")) + '</span><span class="q-num">' + esc(fmtNum(orig)) + ' ' + esc(t("tokens")) + '</span></div>' +
      '<div class="q-bar"><i class="q-fill" style="width:100%;background:var(--surface-3)"></i></div></div>' +
      '<div class="q-row"><div class="q-top"><span style="flex:1">' + esc(t("tokenPreviewWith")) + '</span><span class="q-num">' + esc(fmtNum(comp)) + ' ' + esc(t("tokens")) + '</span></div>' +
      '<div class="q-bar"><i class="q-fill" style="width:' + withW + '%"></i></div></div>' +
      '<div class="q-row"><div class="q-sub" style="margin-top:0;color:var(--ok);font-weight:700">' + esc(t("tokenPreviewSave", { n: fmtNum(saved) })) + '</div></div>' +
      '</div>';
    // Example answers.
    html += '<div class="fld-label"><span>' + esc(t("tokenExample")) + '</span></div><div class="set-card">' +
      '<div class="cav-ex"><span class="cav-tag">' + esc(t("tokenExampleNormal")) + '</span><p><b>' + esc(t("tokenExampleQ")) + '</b></p><p>' + esc(t("tokenExampleNormalA")) + '</p></div>' +
      '<div class="cav-ex"><span class="cav-tag on">Caveman · 3</span><p><b>' + esc(t("tokenExampleQ")) + '</b></p><p>' + esc(t("tokenExampleCavemanA")) + '</p></div></div>';
    html += '<p class="footnote">' + esc(t("tokenFootnote")) + '</p>';
    body.innerHTML = html;
    var level = 3, threshold = 50;
    var save = function () {
      apiPost("/api/v3/tokensaver", { rtk_enabled: $("tsRtk").checked, caveman_enabled: $("tsCaveman").checked, caveman_level: level, rtk_threshold: threshold }).then(function () {
        $("tsMsg").textContent = t("tokenSaverSaved");
      }).catch(function (err) { $("tsMsg").textContent = err.message; });
    };
    api("/api/v3/tokensaver").then(function (r) {
      $("tsRtk").checked = !!r.rtk_enabled;
      $("tsCaveman").checked = !!r.caveman_enabled;
      level = r.caveman_level || 3;
      threshold = r.rtk_threshold || 50;
      body.querySelectorAll("[data-ts-level]").forEach(function (b) { b.classList.toggle("on", parseInt(b.getAttribute("data-ts-level"), 10) === level); });
      var th = $("tsThreshold");
      if (th) th.querySelectorAll("button").forEach(function (b) { b.classList.toggle("on", parseInt(b.getAttribute("data-v"), 10) === threshold); });
    }).catch(function (err) { $("tsMsg").textContent = err.message; });
    $("tsRtk").addEventListener("change", save);
    $("tsCaveman").addEventListener("change", save);
    bindSeg("tsThreshold", function (v) { threshold = parseInt(v, 10); save(); });
    body.querySelectorAll("[data-ts-level]").forEach(function (b) {
      b.addEventListener("click", function () {
        level = parseInt(b.getAttribute("data-ts-level"), 10);
        body.querySelectorAll("[data-ts-level]").forEach(function (x) { x.classList.toggle("on", parseInt(x.getAttribute("data-ts-level"), 10) === level); });
        save();
      });
    });
  }
  function renderIntegrationsPage(body) {
    var hosts = (S.integrations && S.integrations.hosts) || [];
    var gitColors = { github: "#181717", gitlab: "#fc6d26", bitbucket: "#0052cc", gitea: "#609926", codeberg: "#2185d0" };
    var gitLogo = function (h) {
      var key = (h.host || "").split(".")[0];
      var col = gitColors[key] || "#5856d6";
      return '<span class="p-logo git-logo" style="background:' + col + '">' + esc((h.name || "?").charAt(0).toUpperCase()) + '</span>';
    };
    var html = '<div class="set-card" style="margin-bottom:10px"><div class="note-link">' + infoSvg() +
      '<span>' + esc(t("integSub")).replace("Agent Mode", "<b>Agent Mode</b>") + '</span></div></div>';
    if (!S.integrations) {
      html += '<div class="set-card"><p>' + esc(t("integNotConnected")) + '</p><div class="row"><button class="btn" type="button" id="integRefresh">' + esc(t("refresh")) + '</button></div></div>';
      body.innerHTML = html;
      $("integRefresh").addEventListener("click", function () {
        api("/api/v3/agent/integrations").then(function (r) { S.integrations = r; renderPage(); }).catch(function (err) { toast(err.message); });
      });
      return;
    }
    if (!hosts.length) {
      html += '<div class="set-card"><p>' + esc(t("agentNoInteg")) + '</p></div>';
    }
    html += '<div id="gitList">' + hosts.map(function (h) {
      var card = '<div class="set-card git-card"><div class="git-top">' + gitLogo(h) +
        '<span class="txt"><b>' + esc(h.name) + '</b><span>' + esc(h.host || "") + ' · ' + esc(t("integDomain")) + '</span></span>' +
        (h.connected ? '<span class="pill ok">' + esc(t("integConnected")) + '</span>' : '<span class="pill off">' + esc(t("integNotConnected")) + '</span>') + '</div>';
      if (h.connected) {
        card += '<div class="git-acct"><span class="acct-ava">' + esc((h.account_name || "?").charAt(0).toUpperCase()) + '</span>' +
          '<span class="txt"><b>' + esc(h.account_name || "") + '</b><span>' + esc(t(h.auth_kind === "oauth" ? "integViaOAuth" : "integViaPat")) + '</span></span>' +
          '<button class="mini-btn" type="button" data-integ-test="' + esc(h.host) + '">' + esc(t("agentTest")) + '</button>' +
          '<button class="mini-btn danger" type="button" data-integ-disconnect="' + esc(h.host) + '">' + esc(t("agentDisconnect")) + '</button></div>' +
          '<p id="integMsg-' + esc(h.host) + '" style="font-size:13px"></p>';
      } else {
        card += '<div class="git-connect"><button type="button" class="btn-primary-sm" data-git-open="' + esc(h.host) + '">' + esc(t("agentConnect")) + '</button>' +
          '<div class="git-panel" data-git-panel="' + esc(h.host) + '" hidden>' +
          '<label class="fld"><span>' + esc(t("agentAccountName")) + '</span><input class="adv-field" type="text" id="integName-' + esc(h.host) + '" autocomplete="off"></label>' +
          '<label class="fld" style="margin-top:10px"><span>' + esc(t("agentToken")) + '</span><input class="adv-field" type="password" id="integToken-' + esc(h.host) + '" autocomplete="off"></label>' +
          '<p id="integMsg-' + esc(h.host) + '" style="font-size:13px"></p>' +
          '<div class="git-foot"><button class="btn-primary-sm" type="button" data-integ-connect="' + esc(h.host) + '">' + esc(t("agentConnect")) + '</button>' +
          '<button class="btn-ghost-full" type="button" style="width:auto;height:40px;padding:0 16px;font-size:.84rem" data-git-cancel="' + esc(h.host) + '">' + esc(t("cancel")) + '</button></div></div></div>';
      }
      return card + "</div>";
    }).join("") + '</div><p class="fld-note">' + esc(t("integFootnote")) + '</p>';
    body.innerHTML = html;
    body.querySelectorAll("[data-git-open]").forEach(function (el) {
      el.addEventListener("click", function () {
        var host = el.getAttribute("data-git-open");
        var panel = body.querySelector('[data-git-panel="' + host + '"]');
        if (panel) panel.hidden = false;
        el.style.display = "none";
      });
    });
    body.querySelectorAll("[data-git-cancel]").forEach(function (el) {
      el.addEventListener("click", function () { renderPage(); });
    });
    body.querySelectorAll("[data-integ-connect]").forEach(function (el) {
      el.addEventListener("click", function () {
        var host = el.getAttribute("data-integ-connect");
        var name = $("integName-" + host).value.trim();
        var token = $("integToken-" + host).value;
        if (!token) { $("integMsg-" + host).textContent = t("agentTestFail"); return; }
        el.disabled = true;
        apiPost("/api/v3/agent/integrations", { host: host, account_name: name, auth_kind: "pat", token: token }).then(function () {
          return api("/api/v3/agent/integrations");
        }).then(function (r) { S.integrations = r; renderPage(); renderAll(); }).catch(function (err) {
          $("integMsg-" + host).textContent = err.message; el.disabled = false;
        });
      });
    });
    body.querySelectorAll("[data-integ-disconnect]").forEach(function (el) {
      el.addEventListener("click", function () {
        var host = el.getAttribute("data-integ-disconnect");
        if (!window.confirm(t("agentDisconnect") + " " + host + "?")) return;
        api("/api/v3/agent/integrations/" + encodeURIComponent(host), { method: "DELETE" }).then(function () {
          return api("/api/v3/agent/integrations");
        }).then(function (r) { S.integrations = r; renderPage(); renderAll(); }).catch(function (err) { toast(err.message); });
      });
    });
    body.querySelectorAll("[data-integ-test]").forEach(function (el) {
      el.addEventListener("click", function () {
        var host = el.getAttribute("data-integ-test");
        el.disabled = true;
        apiPost("/api/v3/agent/integrations/" + encodeURIComponent(host) + "/test", {}).then(function (r) {
          $("integMsg-" + host).textContent = r.ok ? t("agentTestOk", { a: r.account || host }) : t("agentTestFail");
          el.disabled = false;
        }).catch(function (err) { $("integMsg-" + host).textContent = err.message; el.disabled = false; });
      });
    });
  }
  /* ---------------- Settings > Account & Sync (Auth/Sync slice) ----------------
     Signed in: account card, recovery phrase (password to show),
     manual pairing-token generation with countdown + QR, encrypted
     backup export / restore, change password, sign out.
     No account: login is optional — the page says so and offers to
     create one or sign in. Generate never appears on the login /
     sync screens; only here, on the signed-in device. */
  function stopPairTimer() {
    if (S.pairTimer) { clearInterval(S.pairTimer); S.pairTimer = null; }
  }
  function fmtCountdown(sec) {
    if (sec == null || sec < 0) sec = 0;
    var m = Math.floor(sec / 60), s = sec % 60;
    return m + ":" + (s < 10 ? "0" : "") + s;
  }
  function collectClientData() {
    return {
      chats: S.chats, activeChatId: S.activeChatId, lang: S.lang,
      theme: S.theme, glass: S.glass, palette: S.palette,
      customThemes: S.customThemes, model: S.model
    };
  }
  function restoreClientData(client) {
    if (!client) return;
    try {
      var c = typeof client === "string" ? JSON.parse(client) : client;
      if (Array.isArray(c.chats)) { S.chats = c.chats; saveChats(); }
      if (c.lang && window.MEGURI_STR[c.lang]) S.lang = c.lang;
      if (c.theme) S.theme = c.theme;
      if (typeof c.glass === "boolean") S.glass = c.glass;
      if (c.palette !== undefined) S.palette = c.palette;
      if (Array.isArray(c.customThemes)) S.customThemes = c.customThemes;
      if (c.model) S.model = c.model;
      if (c.activeChatId) S.activeChatId = c.activeChatId;
      LS.set("meguri.lang", S.lang); LS.set("meguri.theme", S.theme);
      LS.set("meguri.glass", S.glass); LS.set("meguri.palette", S.palette);
      LS.set("meguri.themes.custom.v1", S.customThemes); LS.set("meguri.model", S.model);
      LS.set("meguri.activeChat", S.activeChatId);
      window.MEGURI_LANG = S.lang; document.documentElement.lang = S.lang;
      applyTheme(); renderChrome();
    } catch (e) { /* a bad client half never blocks the restore */ }
  }
  function renderAccountPage(body) {
    stopPairTimer();
    var st = S.auth || { has_user: false, logged_in: false };
    if (!st.logged_in) {
      var syncOn = LS.get("meguri.acc.sync", true);
      var backupOn = LS.get("meguri.acc.backup", true);
      var restoreOn = LS.get("meguri.acc.restore", true);
      var emailOn = LS.get("meguri.acc.email", false);
      var tunnelOn = LS.get("meguri.acc.tunnel", false);
      body.innerHTML =
        '<div class="set-card"><div class="git-acct"><span class="acct-ava">G</span><span class="txt"><b>' + esc(t("accGuest")) + '</b><span>' + esc(t("accGuestSub")) + '</span></span><span class="pill tier">' + esc(t("accGuest")) + '</span></div>' +
        setRow(t("accThisDevice"), t("accThisDeviceSub"), '<span class="pill ok">' + esc(t("accPrimary")) + '</span>') +
        '<div class="btn-row"><button class="btn-ghost-full" type="button" id="accGoAuth">' + esc(t("accSignInRegister")) + '</button></div></div>' +
        '<div class="future-note">' + infoSvg() + '<span>' + esc(t("accLocalModeNote")) + '</span></div>' +
        '<div class="fld-label"><span>' + esc(t("accRecovery")) + '</span></div><div class="set-card">' +
        setRow(t("accSeedPhrase"), t("accSeedPhraseSub"), '<span class="pill tier">' + esc(t("accSeedLocal")) + '</span>') +
        setRow(t("accSeedView"), t("accSeedViewSub"), "") +
        '<div class="btn-row"><button class="btn-ghost-full" type="button" disabled>' + esc(t("accSeedView")) + '</button></div>' +
        '<p style="font-size:13px;color:var(--muted)">' + esc(t("accSeedRegisterFirst")) + '</p></div>' +
        '<div class="fld-label"><span>' + esc(t("accSyncLocal")) + '</span></div><div class="set-card">' +
        setRow(t("accSyncToggle"), t("accSyncToggleSub"), switchHtml("accSync", syncOn)) +
        setRow(t("accBackupToggle"), t("accBackupToggleSub"), switchHtml("accBackup", backupOn)) +
        setRow(t("accRestoreToggle"), t("accRestoreToggleSub"), switchHtml("accRestore", restoreOn)) +
        setRow(t("accSyncStatus"), t("accSyncStatusSub"), "") +
        '<div class="btn-row"><button class="btn-ghost-full" type="button" id="accSyncNowBtn">' + esc(t("accSyncNow")) + '</button>' +
        '<button class="btn-ghost-full" type="button" id="accBackupNowBtn">' + esc(t("accBackupNow")) + '</button></div>' +
        '<p id="accSyncMsg" style="font-size:13px"></p></div>' +
        '<div class="risk-note">' + warnSvg() + '<span>' + esc(t("accCredWarn")) + '</span></div>' +
        '<div class="fld-label"><span>' + esc(t("accPairLocal")) + '</span></div><div class="set-card">' +
        setRow(t("accPairSame"), t("accPairSameSub"), "") +
        setRow(t("accNoToken"), t("accNoTokenSub"), "") +
        '<div class="btn-row"><button class="btn-ghost-full" type="button" id="accCreateTokenBtn">' + esc(t("accCreateToken")) + '</button></div>' +
        '<p id="accPairMsg" style="font-size:13px"></p></div>' +
        '<div class="fld-label"><span>' + esc(t("accEmailTitle")) + '</span></div><div class="set-card">' +
        setRow(t("accEmailRow"), t("accEmailRowSub"), switchHtml("accEmail", emailOn)) + '</div>' +
        '<div class="fld-label"><span>' + esc(t("accTunnelTitle")) + '</span></div><div class="set-card">' +
        setRow(t("accTunnelRow"), t("accTunnelRowSub"), switchHtml("accTunnel", tunnelOn)) + '</div>' +
        '<div class="risk-note">' + warnSvg() + '<span>' + esc(t("accTunnelWarn")) + '</span></div>' +
        '<p class="footnote">' + esc(t("accOptionalNote")) + '</p>';
      $("accGoAuth").addEventListener("click", function () { showAuthGate(st.has_user ? "login" : "register"); });
      $("accSync").addEventListener("change", function () { LS.set("meguri.acc.sync", $("accSync").checked); });
      $("accBackup").addEventListener("change", function () { LS.set("meguri.acc.backup", $("accBackup").checked); });
      $("accRestore").addEventListener("change", function () { LS.set("meguri.acc.restore", $("accRestore").checked); });
      $("accEmail").addEventListener("change", function () { LS.set("meguri.acc.email", $("accEmail").checked); });
      $("accTunnel").addEventListener("change", function () { LS.set("meguri.acc.tunnel", $("accTunnel").checked); });
      $("accSyncNowBtn").addEventListener("click", function () {
        apiPost("/api/v3/auth/sync/now", {}).then(function () { $("accSyncMsg").textContent = t("accSynced"); }).catch(function (e) { $("accSyncMsg").textContent = e.message; });
      });
      $("accBackupNowBtn").addEventListener("click", function () {
        apiPost("/api/v3/auth/sync/backup-now", {}).then(function () { $("accSyncMsg").textContent = t("accSynced"); }).catch(function (e) { $("accSyncMsg").textContent = e.message; });
      });
      $("accCreateTokenBtn").addEventListener("click", function () { showAuthGate(st.has_user ? "login" : "register"); });
      return;
    }
    var user = st.user || {};
    body.innerHTML =
      '<div class="card"><h2>' + esc(t("accountLocal")) + "</h2>" +
      '<div class="kv"><div class="kv-row"><span class="kv-label">' + esc(t("accountSignedInAs")) + "</span><span><b>" + esc(user.name || user.email || "") + "</b>" + (user.name ? " · " + esc(user.email || "") : "") + "</span></div>" +
      '<div class="kv-row"><span class="kv-label">' + esc(t("accountSince")) + "</span><span>" + esc(fmtDate(user.created_at)) + "</span></div>" +
      '<div class="kv-row"><span class="kv-label">' + esc(t("accountLastBackup")) + '</span><span id="accLastBackup">—</span></div>' +
      '<div class="kv-row"><span class="kv-label">' + esc(t("accountLastRestore")) + '</span><span id="accLastRestore">—</span></div></div>' +
      '<div class="row" style="margin-top:12px"><button class="btn danger" type="button" id="accLogout">' + esc(t("accountLogout")) + "</button></div></div>" +
      '<div class="card" id="accSeedCard"><h2>' + esc(t("accountSeedTitle")) + "</h2><p>" + esc(t("accountSeedSub")) + "</p>" +
      '<div id="accSeedBox"></div>' +
      '<div class="row" style="margin-top:10px"><input class="input" id="accSeedPw" type="password" autocomplete="current-password" placeholder="' + esc(t("authPassword")) + '" style="flex:1;min-width:140px">' +
      '<button class="btn" type="button" id="accShowSeed">' + esc(t("accountShowSeed")) + "</button></div>" +
      '<p id="accSeedMsg" style="font-size:13px"></p></div>' +
      '<div class="card" id="accPairCard"><h2>' + esc(t("accountPairTitle")) + "</h2><p>" + esc(t("accountPairSub")) + "</p>" +
      '<div id="accPairBox"><p>' + esc(t("accountPairEmpty")) + '</p></div>' +
      '<div class="row" style="margin-top:10px"><button class="btn primary" type="button" id="accGenPair">' + esc(t("accountPairCreate")) + "</button></div>" +
      '<p id="accPairMsg" style="font-size:13px"></p></div>' +
      '<div class="card" id="accDiscoverCard"><h2>' + esc(t("accountDiscoverTitle")) + "</h2><p>" + esc(t("accountDiscoverSub")) + "</p>" +
      '<div id="accDiscoverStatus"></div>' +
      '<div id="accDiscoverList"></div>' +
      '<div class="row" style="margin-top:10px"><button class="btn" type="button" id="accDiscoverScan">' + esc(t("accountDiscoverScan")) + "</button></div>" +
      '<p id="accDiscoverMsg" style="font-size:13px"></p></div>' +
      '<div class="card" id="accSyncCard"><h2>' + esc(t("syncContTitle")) + "</h2><p>" + esc(t("syncContSub")) + "</p>" +
      '<div id="accSyncBox"><p>' + esc(t("loading")) + "</p></div>" +
      '<div class="row" style="margin-top:10px"><button class="btn primary" type="button" id="accSyncNow">' + esc(t("syncContNow")) + "</button></div>" +
      '<p id="accSyncMsg" style="font-size:13px"></p></div>' +
      '<div class="card"><h2>' + esc(t("accountBackupTitle")) + "</h2><p>" + esc(t("accountBackupSub")) + "</p>" +
      '<label class="fld"><span>' + esc(t("accountBackupPassword")) + '</span><input class="input" id="accBackupPw" type="password" autocomplete="off"></label>' +
      '<div class="row" style="margin-top:10px"><button class="btn primary" type="button" id="accExport">' + esc(t("accountBackupExport")) + "</button>" +
      '<button class="btn" type="button" id="accImportBtn">' + esc(t("accountBackupImport")) + '</button><input type="file" id="accImportFile" accept="application/json,.json" hidden></div>' +
      '<p id="accBackupMsg" style="font-size:13px"></p></div>' +
      '<div class="card"><h2>' + esc(t("accountChangePwTitle")) + "</h2><p>" + esc(t("accountPwChangeNote")) + "</p>" +
      '<label class="fld"><span>' + esc(t("accountCurrentPw")) + '</span><input class="input" id="accCurPw" type="password" autocomplete="current-password"></label>' +
      '<label class="fld" style="margin-top:10px"><span>' + esc(t("authNewPassword")) + '</span><input class="input" id="accNewPw" type="password" autocomplete="new-password"></label>' +
      '<div class="row" style="margin-top:10px"><button class="btn primary" type="button" id="accChangePw">' + esc(t("accountChangePwTitle")) + "</button></div>" +
      '<p id="accPwMsg" style="font-size:13px"></p></div>';
    // Last backup / restore timestamps.
    api("/api/v3/auth/me").then(function (me) {
      S.accountMe = me;
      var lb = $("accLastBackup"), lr = $("accLastRestore");
      if (lb) lb.textContent = me.last_backup_at ? fmtDate(me.last_backup_at) : t("accountNever");
      if (lr) lr.textContent = me.last_restore_at ? fmtDate(me.last_restore_at) : t("accountNever");
    }).catch(function () {});
    $("accLogout").addEventListener("click", function () {
      apiPost("/api/v3/auth/logout", {}).then(function () {
        S.auth = { has_user: true, logged_in: false, user: null };
        stopPairTimer();
        showAuthGate("login");
      }).catch(function (e) { toast(t("errSend", { e: e.message })); });
    });
    $("accShowSeed").addEventListener("click", function () {
      var pw = $("accSeedPw").value;
      if (!pw) { $("accSeedMsg").textContent = t("authPasswordMin"); return; }
      $("accSeedMsg").textContent = t("loading");
      apiPost("/api/v3/auth/seed", { password: pw }).then(function (r) {
        var seed = r.seed_phrase || "";
        $("accSeedBox").innerHTML = seedGridHtml(seed) +
          '<p class="notice" style="margin-top:10px">' + esc(t("authSeedWarn")) + "</p>" +
          '<div class="row" style="margin-top:10px"><button class="btn small" type="button" id="accCopySeed">' + esc(t("authSeedCopy")) + "</button>" +
          '<button class="btn small" type="button" id="accRegenSeed">' + esc(t("accountSeedRegen")) + "</button></div>" +
          '<p class="auth-hint" style="margin-top:8px">' + esc(t("accountSeedRegenWarn")) + "</p>";
        $("accSeedMsg").textContent = "";
        $("accCopySeed").addEventListener("click", function () { copyText(seed); });
        $("accRegenSeed").addEventListener("click", function () {
          if (!window.confirm(t("accountSeedRegenWarn"))) return;
          apiPost("/api/v3/auth/seed/regenerate", { password: pw }).then(function (r2) {
            seed = r2.seed_phrase || "";
            $("accSeedBox").querySelector(".seed-grid").outerHTML = seedGridHtml(seed);
            toast(t("copied"));
          }).catch(function (e) { $("accSeedMsg").textContent = gateErr(e); });
        });
      }).catch(function (e) { $("accSeedMsg").textContent = gateErr(e); });
    });
    // Pairing: show the current token (if any) and keep its countdown
    // live; expiry auto-regenerates on the server, so the UI just
    // re-reads the status when the countdown hits zero.
    var drawPair = function (info) {
      var box = $("accPairBox");
      if (!box) return;
      stopPairTimer();
      if (!info || !info.active) {
        box.innerHTML = "<p>" + esc(t("accountPairEmpty")) + "</p>";
        $("accGenPair").textContent = t("accountPairCreate");
        return;
      }
      S.pair = info;
      box.innerHTML =
        '<div class="qr-box"><img src="/api/v3/auth/pair/qr?t=' + Date.now() + '" alt="QR"><b>' + esc(t("accountPairQrLabel")) + "</b></div>" +
        '<div class="code-box" style="margin-top:10px"><span class="auth-hint">' + esc(t("accountPairCodeLabel")) + '</span>' +
        '<span class="code-display">' + esc(info.code) + '</span>' +
        '<span class="code-count" id="accPairCount">' + esc(t("accountPairExpires", { s: fmtCountdown(info.expires_in_seconds) })) + "</span></div>";
      $("accGenPair").textContent = t("accountPairRegen");
      var left = info.expires_in_seconds || 0;
      S.pairTimer = setInterval(function () {
        left -= 1;
        var el = $("accPairCount");
        if (!el) { stopPairTimer(); return; }
        if (left <= 0) {
          el.textContent = t("accountPairExpired");
          el.classList.add("low");
          stopPairTimer();
          setTimeout(function () { if (S.page === "account") refreshPair(); }, 1200);
          return;
        }
        el.textContent = t("accountPairExpires", { s: fmtCountdown(left) });
        el.classList.toggle("low", left <= 30);
      }, 1000);
    };
    var refreshPair = function () {
      api("/api/v3/auth/pair/status").then(drawPair).catch(function (e) {
        var m = $("accPairMsg");
        if (m) m.textContent = gateErr(e);
      });
    };
    $("accGenPair").addEventListener("click", function () {
      var m = $("accPairMsg");
      if (m) m.textContent = t("loading");
      apiPost("/api/v3/auth/pair/generate", {}).then(function (info) {
        if (m) m.textContent = "";
        drawPair(info);
      }).catch(function (e) { if (m) m.textContent = gateErr(e); });
    });
    refreshPair();
    // LAN discovery (C27, v0.3.1): other Meguri devices on this
    // Wi-Fi, found via mDNS. The list is the cached result of the
    // last scan; a tap on Scan runs a fresh 5s scan. Advertising
    // state says whether this device itself can be found (only
    // with --allow-lan on a LAN address).
    var drawDiscover = function (d) {
      var st = $("accDiscoverStatus"), list = $("accDiscoverList");
      if (!st || !list) return;
      if (!d || !d.available) {
        st.innerHTML = "<p>" + esc(t("accountDiscoverUnavailable", { r: (d && d.reason) || "?" })) + "</p>";
        list.innerHTML = "";
        return;
      }
      st.innerHTML = "<p>" + esc(d.advertising ? t("accountDiscoverOn", { i: d.instance || "" }) : t("accountDiscoverOff")) + "</p>";
      var peers = d.peers || [];
      if (peers.length === 0) {
        list.innerHTML = "<p>" + esc(t("accountDiscoverNone")) + "</p>";
        return;
      }
      list.innerHTML = peers.map(function (p) {
        var addr = (p.addresses && p.addresses[0]) || "";
        var url = p.url || (addr && p.port ? "http://" + addr + ":" + p.port : "");
        var link = url ? '<a href="' + esc(url) + '" target="_blank" rel="noopener">' + esc(url) + "</a>" : esc(addr);
        return '<div class="kv-row"><span><b>' + esc(p.instance || "") + "</b>" + (p.version ? " · " + esc(p.version) : "") + "</span><span>" + link + "</span></div>";
      }).join("") + '<p class="auth-hint" style="margin-top:8px">' + esc(t("accountDiscoverPairHint")) + "</p>";
    };
    var refreshDiscover = function () {
      api("/api/v3/auth/pair/discover").then(drawDiscover).catch(function (e) {
        var m = $("accDiscoverMsg");
        if (m) m.textContent = gateErr(e);
      });
    };
    $("accDiscoverScan").addEventListener("click", function () {
      var m = $("accDiscoverMsg");
      if (m) m.textContent = t("accountDiscoverScanning");
      apiPost("/api/v3/auth/pair/discover", { timeout_seconds: 5 }).then(function (d) {
        if (m) m.textContent = "";
        drawDiscover(d);
      }).catch(function (e) { if (m) m.textContent = gateErr(e); });
    });
    refreshDiscover();
    // Continuous sync (C24): paired peers + credentials issued by
    // this device, with Sync Now, Forget and Revoke. The status
    // endpoint carries the pull/push watermarks; the peers endpoint
    // carries the two lists.
    var drawSync = function (st, pr) {
      var box = $("accSyncBox");
      if (!box) return;
      var peers = (pr && pr.peers) || [], issued = (pr && pr.issued) || [];
      if (!peers.length && !issued.length) {
        box.innerHTML = "<p>" + esc(t("syncContNoPeer")) + "</p>";
        return;
      }
      var h = "";
      peers.forEach(function (p) {
        h += '<div class="kv"><div class="kv-row"><span class="kv-label">' + esc(t("syncContPeer")) + "</span><span><b>" + esc(p.origin || "") + "</b>" + (p.device_label ? " · " + esc(p.device_label) : "") + "</span></div>" +
          '<div class="kv-row"><span class="kv-label">' + esc(t("syncContLastSync")) + "</span><span>" + esc(p.last_sync_at ? fmtDate(p.last_sync_at) : t("accountNever")) + "</span></div>" +
          '<div class="kv-row"><span class="kv-label">' + esc(t("syncContLastPull")) + "</span><span>" + esc(p.last_pull_at ? fmtDate(p.last_pull_at) : t("accountNever")) + "</span></div>" +
          '<div class="kv-row"><span class="kv-label">' + esc(t("syncContLastPush")) + "</span><span>" + esc(p.last_push_at ? fmtDate(p.last_push_at) : t("accountNever")) + "</span></div>";
        if (p.last_error) h += '<div class="kv-row"><span class="kv-label">' + esc(t("syncContError")) + '</span><span>' + esc(p.last_error) + "</span></div>";
        h += '</div><div class="row" style="margin-top:8px"><button class="btn small" type="button" data-forget="' + esc(p.credential_id || "") + '">' + esc(t("syncContForget")) + "</button></div>";
      });
      if (issued.length) {
        h += '<h2 style="margin-top:14px">' + esc(t("syncContIssued")) + "</h2>";
        issued.forEach(function (c) {
          h += '<div class="kv"><div class="kv-row"><span class="kv-label">' + esc(c.device_label || c.id || "") + "</span><span>" + esc(c.created_at ? fmtDate(c.created_at) : "") + (c.last_used_at ? " · " + esc(fmtDate(c.last_used_at)) : "") + "</span></div></div>";
          if (c.revoked) {
            h += "<p>" + esc(t("syncContRevoked")) + "</p>";
          } else {
            h += '<div class="row" style="margin-top:8px"><button class="btn small danger" type="button" data-revoke="' + esc(c.id || "") + '">' + esc(t("syncContRevoke")) + "</button></div>";
          }
        });
      }
      box.innerHTML = h;
      box.querySelectorAll("[data-forget]").forEach(function (b) {
        b.addEventListener("click", function () {
          apiPost("/api/v3/auth/sync/peer/forget", { credential_id: b.getAttribute("data-forget") }).then(refreshSync).catch(function (e) { var m = $("accSyncMsg"); if (m) m.textContent = gateErr(e); });
        });
      });
      box.querySelectorAll("[data-revoke]").forEach(function (b) {
        b.addEventListener("click", function () {
          apiPost("/api/v3/auth/sync/peers/" + encodeURIComponent(b.getAttribute("data-revoke")) + "/revoke", {}).then(refreshSync).catch(function (e) { var m = $("accSyncMsg"); if (m) m.textContent = gateErr(e); });
        });
      });
    };
    var refreshSync = function () {
      api("/api/v3/auth/sync/status").then(function (st) {
        api("/api/v3/auth/sync/peers").then(function (pr) { drawSync(st, pr); }).catch(function () { drawSync(st, null); });
      }).catch(function (e) {
        var m = $("accSyncMsg");
        if (m) m.textContent = gateErr(e);
      });
    };
    $("accSyncNow").addEventListener("click", function () {
      var m = $("accSyncMsg");
      if (m) m.textContent = t("loading");
      apiPost("/api/v3/auth/sync/now", {}).then(function () {
        if (m) m.textContent = t("syncContSynced");
        refreshSync();
      }).catch(function (e) { if (m) m.textContent = gateErr(e); });
    });
    refreshSync();
    // Backup export / import (file).
    $("accExport").addEventListener("click", function () {
      var pw = $("accBackupPw").value;
      var m = $("accBackupMsg");
      if (!pw || pw.length < 8) { m.textContent = t("authPasswordMin"); return; }
      m.textContent = t("loading");
      apiPost("/api/v3/auth/backup/export", { password: pw, client: collectClientData() }).then(function (r) {
        var d = new Date();
        var name = "meguri-backup-" + d.getFullYear() + ("0" + (d.getMonth() + 1)).slice(-2) + ("0" + d.getDate()).slice(-2) + ".json";
        downloadFile(name, JSON.stringify(r.file, null, 2));
        m.textContent = t("accountBackupDone");
        api("/api/v3/auth/me").then(function (me) {
          var lb = $("accLastBackup");
          if (lb && me.last_backup_at) lb.textContent = fmtDate(me.last_backup_at);
        }).catch(function () {});
      }).catch(function (e) { m.textContent = gateErr(e); });
    });
    $("accImportBtn").addEventListener("click", function () { $("accImportFile").click(); });
    $("accImportFile").addEventListener("change", function () {
      var file = $("accImportFile").files[0];
      var m = $("accBackupMsg");
      if (!file) return;
      var pw = $("accBackupPw").value;
      if (!pw) { m.textContent = t("authPasswordMin"); return; }
      var reader = new FileReader();
      reader.onload = function () {
        var parsed;
        try { parsed = JSON.parse(reader.result); } catch (e) { m.textContent = t("dataImportFail"); return; }
        if (!window.confirm(t("accountRestoreConfirm"))) return;
        m.textContent = t("loading");
        apiPost("/api/v3/auth/backup/import", { password: pw, file: parsed }).then(function (r) {
          restoreClientData(r.imported && r.imported.client);
          m.textContent = t("accountRestoreDone");
          refreshAll().then(renderPage);
        }).catch(function (e) { m.textContent = gateErr(e); });
      };
      reader.readAsText(file);
      $("accImportFile").value = "";
    });
    // Change password.
    $("accChangePw").addEventListener("click", function () {
      var cur = $("accCurPw").value, nw = $("accNewPw").value;
      var m = $("accPwMsg");
      if (!nw || nw.length < 8) { m.textContent = t("authPasswordMin"); return; }
      m.textContent = t("loading");
      apiPost("/api/v3/auth/password", { current_password: cur, new_password: nw }).then(function (r) {
        // The API warns that old backups still need the old password
        // (there is no stored backup key to re-encrypt): show it
        // next to the success message, never silently.
        m.textContent = t("accountPwChanged") + ((r && r.warning) ? " " + t("accountPwOldBackup") : "");
        $("accCurPw").value = ""; $("accNewPw").value = "";
      }).catch(function (e) { m.textContent = gateErr(e); });
    });
  }
  function renderTranslatorPage(body) {
    var fmts = ["openai", "anthropic", "gemini", "codex"];
    var labels = { openai: "OpenAI", anthropic: "Claude", gemini: "Gemini", codex: "Codex" };
    var intro = esc(t("trIntro")).replace("Format Translator", "<b>Format Translator</b>");
    var sampleFor = function (fmt) {
      var sys = t("trSampleSys"), hi = t("trSampleHi");
      if (fmt === "anthropic") return { model: "claude-sonnet", system: sys, messages: [{ role: "user", content: hi }] };
      if (fmt === "gemini") return { systemInstruction: { parts: [{ text: sys }] }, contents: [{ role: "user", parts: [{ text: hi }] }] };
      if (fmt === "codex") return { model: "gpt-5-codex", instructions: sys, input: hi };
      return { model: "gpt-5-mini", messages: [{ role: "system", content: sys }, { role: "user", content: hi }] };
    };
    var from = "openai", to = "anthropic", auto = true;
    var html = '<div class="note-link">' + infoSvg() + '<span>' + intro + '</span></div>';
    html += '<div class="set-card">' +
      setRow(t("translatorAuto"), t("translatorAutoSub"), switchHtml("trAuto", true)) +
      '<div class="set-row stack"><span class="txt"><b>' + esc(t("translatorFrom")) + '</b><span>' + esc(t("trFromSub")) + '</span></span>' +
      segHtml("trFromSeg", fmts.map(function (f) { return [f, labels[f]]; }), from) + '</div>' +
      '<div class="set-row stack"><span class="txt"><b>' + esc(t("translatorTo")) + '</b><span>' + esc(t("trToSub")) + '</span></span>' +
      segHtml("trToSeg", fmts.map(function (f) { return [f, labels[f]]; }), to) + '</div>' +
      '<p id="trMsg" style="font-size:13px"></p></div>';
    html += '<div class="fld-label"><span>' + esc(t("trExample")) + '</span></div><div class="set-card">' +
      '<div class="q-row"><div class="q-sub" id="trFromLabel" style="margin-top:0;font-weight:700;color:var(--text)"></div>' +
      '<pre class="code-pre" id="trFromCode"></pre></div>' +
      '<div class="tr-arrow"><svg class="ic" viewBox="0 0 24 24"><path d="M12 5v14M5 12l7 7 7-7"/></svg></div>' +
      '<div class="q-row"><div class="q-sub" id="trToLabel" style="margin-top:0;font-weight:700;color:var(--text)"></div>' +
      '<pre class="code-pre" id="trToCode"></pre></div>' +
      '<div class="q-row"><div class="q-sub" id="trCaption" style="margin-top:0"></div></div></div>';
    var whatRows = [
      [t("trSysPrompt"), t("trSysPromptSub")], [t("trTools"), t("trToolsSub")],
      [t("trStreaming"), t("trStreamingSub")], [t("trImages"), t("trImagesSub")],
      [t("trThinking"), t("trThinkingSub")]
    ];
    html += '<div class="fld-label"><span>' + esc(t("trWhat")) + '</span></div><div class="set-card">' +
      whatRows.map(function (r) { return '<div class="act-row"><span class="txt"><b>' + esc(r[0]) + '</b><span>' + esc(r[1]) + '</span></span></div>'; }).join("") + '</div>';
    html += '<p class="footnote">' + esc(t("translatorLocal")) + '</p>';
    body.innerHTML = html;
    var drawExample = function () {
      var src = sampleFor(from);
      $("trFromLabel").textContent = t("trExampleFrom", { f: labels[from] });
      $("trToLabel").textContent = t("trExampleTo", { f: labels[to] });
      $("trFromCode").textContent = JSON.stringify(src, null, 2);
      $("trCaption").textContent = from === to ? t("trCaptionSame", { f: labels[from] }) : t("trCaptionDiff", { a: labels[from], b: labels[to] });
      apiPost("/api/v3/translator/translate", { from: from, to: to, body: src }).then(function (r) {
        $("trToCode").textContent = JSON.stringify(r.body || r, null, 2);
      }).catch(function () {
        $("trToCode").textContent = JSON.stringify(sampleFor(to), null, 2);
      });
    };
    var saveSettings = function () {
      apiPost("/api/v3/translator/settings", { auto: auto, from: from, to: to }).then(function () {
        $("trMsg").textContent = t("translatorSaved");
      }).catch(function (err) { $("trMsg").textContent = err.message; });
      drawExample();
    };
    api("/api/v3/translator/settings").then(function (r) {
      auto = !!r.auto; from = r.from || "openai"; to = r.to || "anthropic";
      $("trAuto").checked = auto;
      var fs = $("trFromSeg"), ts = $("trToSeg");
      if (fs) fs.querySelectorAll("button").forEach(function (b) { b.classList.toggle("on", b.getAttribute("data-v") === from); });
      if (ts) ts.querySelectorAll("button").forEach(function (b) { b.classList.toggle("on", b.getAttribute("data-v") === to); });
      drawExample();
    }).catch(function () { drawExample(); });
    $("trAuto").addEventListener("change", function () { auto = $("trAuto").checked; saveSettings(); });
    bindSeg("trFromSeg", function (v) { from = v; saveSettings(); });
    bindSeg("trToSeg", function (v) { to = v; saveSettings(); });
  }
  function renderProxyPage(body) {
    body.innerHTML = '<p class="fld-label" style="margin-top:2px"><span>' + esc(t("proxyPools")) + '</span></p>' +
      '<div class="set-card">' +
      '<div class="set-row"><span class="txt"><b>' + esc(t("proxyPools")) + '</b><span>' + esc(t("proxyPoolsSub")) + '</span></span>' +
      '<label class="switch"><input type="checkbox" id="pxEnabled"><span class="tr"></span></label></div>' +
      '<div id="pxPanel" hidden>' +
      '<div id="pxPools"></div>' +
      '<div class="set-row stack"><span class="txt"><b>' + esc(t("proxyScope")) + '</b><span>' + esc(t("proxyScopeSub")) + '</span></span>' +
      '<span class="seg seg-wide seg-auto" id="pxScopeSeg"><button type="button" data-px-scope="region">' + esc(t("proxyScopeRegion")) + '</button><button type="button" data-px-scope="all">' + esc(t("proxyScopeAll")) + '</button></span></div>' +
      '<div class="set-row"><span class="txt"><b>' + esc(t("proxyRotateIp")) + '</b><span>' + esc(t("proxyRotateIpSub")) + '</span></span>' +
      '<label class="switch"><input type="checkbox" id="pxRotateIp"><span class="tr"></span></label></div>' +
      '<div class="set-row stack"><span class="txt"><b>' + esc(t("proxyMode")) + '</b><span>' + esc(t("proxyModeSub")) + '</span></span>' +
      '<span class="seg seg-wide seg-auto"><button type="button" data-px-mode="sequential">' + esc(t("proxySeq")) + '</button><button type="button" data-px-mode="random">' + esc(t("proxyRand")) + '</button></span></div>' +
      '<div class="row" style="margin-top:10px"><input class="input" id="pxName" type="text" placeholder="' + esc(t("proxyNamePh")) + '" style="flex:1;min-width:120px">' +
      '<input class="input" id="pxUrl" type="text" placeholder="' + esc(t("proxyUrlPh")) + '" style="flex:2;min-width:160px">' +
      '<button class="btn" type="button" id="pxAdd">' + esc(t("proxyAdd")) + '</button></div>' +
      '<p id="pxMsg" style="font-size:13px"></p></div></div>' +
      '<div class="risk-note">' + warnSvg() + '<span><b>' + esc(t("proxyRiskTitle")) + '</b> ' + esc(t("proxyRisk")) + '</span></div>' +
      '<p class="fld-label"><span>' + esc(t("mitmTitle")) + '</span></p>' +
      '<div class="set-card">' +
      '<div class="set-row"><span class="txt"><b>' + esc(t("mitmTitle")) + '</b><span>' + esc(t("mitmSub")) + '</span></span>' +
      '<label class="switch"><input type="checkbox" id="mmToggleSw"><span class="tr"></span></label></div>' +
      '<label class="row" style="gap:8px;align-items:flex-start;padding:4px 0 8px"><input type="checkbox" id="mmAck" style="margin-top:3px"><span style="font-size:.8rem;color:var(--muted)">' + esc(t("mitmAck")) + '</span></label>' +
      '<div id="mmPanel" hidden>' +
      '<div class="sync-status">' + infoSvg() + '<span id="mmStatus"></span></div>' +
      '<p style="font-size:.8rem;color:var(--muted)">' + esc(t("mitmSetup")) + '</p>' +
      '<div class="set-row"><span class="txt"><b>' + esc(t("mitmCa")) + '</b><span>' + esc(t("mitmCaSub")) + '</span></span>' +
      '<span class="row" style="gap:6px"><button class="mini-btn" type="button" id="mmGenCA">' + esc(t("mitmGenerateCA")) + '</button>' +
      '<a class="mini-btn" id="mmDLCA" href="/api/v3/mitm/ca" download="meguri-mitm-ca.crt" style="display:none">' + esc(t("mitmDownloadCA")) + '</a></span></div>' +
      '<p id="mmCA" style="font-size:.78rem;color:var(--muted)"></p>' +
      '<p id="mmMsg" style="font-size:13px"></p></div></div>' +
      '<div class="risk-note">' + warnSvg() + '<span><b>' + esc(t("proxyRiskTitle")) + '</b> ' + esc(t("mitmRisk")) + '</span></div>' +
      '<p class="fld-note">' + esc(t("proxyOffNote")) + '</p>';
    var cfg = { enabled: false, mode: "sequential", pools: [] };
    var draw = function () {
      $("pxEnabled").checked = !!cfg.enabled;
      $("pxPanel").hidden = !cfg.enabled;
      var scope = LS.get("meguri.proxy.scope", "region");
      body.querySelectorAll("[data-px-scope]").forEach(function (b) { b.classList.toggle("sel", b.getAttribute("data-px-scope") === scope); });
      $("pxRotateIp").checked = LS.get("meguri.proxy.rotateIp", false);
      body.querySelectorAll("[data-px-mode]").forEach(function (b) { b.classList.toggle("on", b.getAttribute("data-px-mode") === (cfg.mode || "sequential")); });
      var box = $("pxPools");
      if (!cfg.pools.length) { box.innerHTML = "<p>" + esc(t("proxyNoPools")) + "</p>"; return; }
      box.innerHTML = cfg.pools.map(function (pl, i) {
        return '<div class="act-row"><span class="p-logo sm">' + esc((pl.name || "?").charAt(0).toUpperCase()) + '</span><span class="txt"><b>' + esc(pl.name || pl.url) + '</b><span>' + esc(pl.url) + ' · ' + esc(pl.enabled ? t("on") : t("off")) + '</span></span>' +
          '<span class="row" style="gap:6px"><button class="mini-btn" type="button" data-px-test="' + i + '">' + esc(t("proxyTest")) + '</button>' +
          '<button class="mini-btn" type="button" data-px-toggle="' + i + '">' + esc(pl.enabled ? t("off") : t("on")) + '</button>' +
          '<button class="mini-btn danger" type="button" data-px-del="' + i + '">' + esc(t("proxyDelete")) + "</button></span></div>";
      }).join("");
      box.querySelectorAll("[data-px-test]").forEach(function (b) {
        b.addEventListener("click", function () {
          var pl = cfg.pools[parseInt(b.getAttribute("data-px-test"), 10)];
          $("pxMsg").textContent = t("loading");
          apiPost("/api/v3/proxy/test", { url: pl.url }).then(function (r) {
            $("pxMsg").textContent = r.ok ? t("proxyTestOk", { n: r.status }) : t("proxyTestFail", { e: r.error || ("HTTP " + r.status) });
          }).catch(function (err) { $("pxMsg").textContent = t("proxyTestFail", { e: err.message }); });
        });
      });
      box.querySelectorAll("[data-px-toggle]").forEach(function (b) {
        b.addEventListener("click", function () {
          var pl = cfg.pools[parseInt(b.getAttribute("data-px-toggle"), 10)];
          pl.enabled = !pl.enabled; save();
        });
      });
      box.querySelectorAll("[data-px-del]").forEach(function (b) {
        b.addEventListener("click", function () {
          cfg.pools.splice(parseInt(b.getAttribute("data-px-del"), 10), 1); save();
        });
      });
    };
    var save = function () {
      apiPost("/api/v3/proxy", cfg).then(function (r) {
        cfg = { enabled: !!r.enabled, mode: r.mode || "sequential", pools: r.pools || [] };
        $("pxMsg").textContent = t("proxySaved"); draw();
      }).catch(function (err) { $("pxMsg").textContent = err.message; });
    };
    api("/api/v3/proxy").then(function (r) {
      cfg = { enabled: !!r.enabled, mode: r.mode || "sequential", pools: r.pools || [] };
      draw();
    }).catch(function (err) { $("pxMsg").textContent = err.message; });
    // MITM Bridge: status + acknowledgement-gated enable. The
    // toggle stays disabled until the user ticks the Risk Notice
    // acknowledgement; enabling without it is also refused by the
    // API (400), so the gate is enforced on both sides.
    var mm = { enabled: false, acknowledged: false, listening: false, listen: "", ca_exists: false, ca_fingerprint: "", intercepted: 0 };
    var mmDraw = function () {
      $("mmStatus").textContent = (mm.enabled ? t("on") : t("off")) +
        (mm.listening ? " · " + t("mitmListen", { addr: mm.listen }) : "") +
        " · " + t("mitmIntercepted", { n: mm.intercepted });
      $("mmCA").textContent = mm.ca_exists ? t("mitmCAFinger", { fp: mm.ca_fingerprint }) : t("mitmNoCA");
      $("mmDLCA").style.display = mm.ca_exists ? "" : "none";
      $("mmAck").checked = !!mm.acknowledged;
      $("mmToggleSw").checked = !!mm.enabled;
      $("mmPanel").hidden = !mm.enabled;
    };
    var mmSave = function (patch) {
      var body = { enabled: patch.enabled, acknowledged: $("mmAck").checked };
      if (patch.listen) body.listen = patch.listen;
      apiPost("/api/v3/mitm", body).then(function (r) {
        mm = { enabled: !!r.enabled, acknowledged: !!r.acknowledged, listening: !!r.listening, listen: r.listen || "", ca_exists: !!r.ca_exists, ca_fingerprint: r.ca_fingerprint || "", intercepted: r.intercepted || 0 };
        $("mmMsg").textContent = t("mitmSaved"); mmDraw();
      }).catch(function (err) { $("mmMsg").textContent = err.message; });
    };
    api("/api/v3/mitm").then(function (r) {
      mm = { enabled: !!r.enabled, acknowledged: !!r.acknowledged, listening: !!r.listening, listen: r.listen || "", ca_exists: !!r.ca_exists, ca_fingerprint: r.ca_fingerprint || "", intercepted: r.intercepted || 0 };
      mmDraw();
    }).catch(function (err) { $("mmMsg").textContent = err.message; });
    $("mmAck").addEventListener("change", function () {
      mm.acknowledged = $("mmAck").checked; mmDraw();
      if (mm.acknowledged && !mm.enabled) { $("mmMsg").textContent = ""; }
    });
    $("mmToggleSw").addEventListener("change", function (e) {
      if (e.target.checked && !$("mmAck").checked) {
        e.target.checked = false;
        $("mmMsg").textContent = t("mitmNeedAck");
        return;
      }
      mmSave({ enabled: e.target.checked });
    });
    $("mmGenCA").addEventListener("click", function () {
      apiPost("/api/v3/mitm/ca", {}).then(function (r) {
        mm.ca_exists = !!r.ca_exists; mm.ca_fingerprint = r.ca_fingerprint || ""; mmDraw();
        $("mmMsg").textContent = t("mitmSaved");
      }).catch(function (err) { $("mmMsg").textContent = err.message; });
    });
    $("pxEnabled").addEventListener("change", function () { cfg.enabled = $("pxEnabled").checked; save(); });
    body.querySelectorAll("[data-px-mode]").forEach(function (b) {
      b.addEventListener("click", function () { cfg.mode = b.getAttribute("data-px-mode"); save(); });
    });
    body.querySelectorAll("[data-px-scope]").forEach(function (b) {
      b.addEventListener("click", function () { LS.set("meguri.proxy.scope", b.getAttribute("data-px-scope")); draw(); });
    });
    $("pxRotateIp").addEventListener("change", function (e) { LS.set("meguri.proxy.rotateIp", e.target.checked); });
    $("pxAdd").addEventListener("click", function () {
      var url = $("pxUrl").value.trim();
      if (!url) return;
      cfg.pools.push({ name: $("pxName").value.trim() || url, url: url, enabled: true });
      $("pxName").value = ""; $("pxUrl").value = "";
      save();
    });
  }

  /* ---------------- drawer / events / boot ---------------- */
  // A1: desktop rail — 76px, only logo + action icons visible. The
  // sidebar starts collapsed (rail) on desktop; the choice persists
  // per device. On mobile the rail class does nothing (drawer rules).
  function isRail() { return document.querySelector(".app").classList.contains("rail"); }
  function setRail(on) {
    document.querySelector(".app").classList.toggle("rail", !!on);
    S.rail = !!on; LS.set("meguri.sidebar.rail", S.rail);
  }
  function applyRailDefault() {
    var desktop = window.matchMedia("(min-width: 861px)").matches;
    var on = S.rail !== null ? !!S.rail : desktop;
    document.querySelector(".app").classList.toggle("rail", desktop && on);
  }
  function closeDrawer() {
    document.querySelector(".app").classList.remove("side-open");
    $("scrim").hidden = true;
  }
  function openDrawer() {
    document.querySelector(".app").classList.add("side-open");
    $("scrim").hidden = false;
  }
  function wireEvents() {
    $("btnMenu").addEventListener("click", function (e) {
      e.stopPropagation();
      if (window.matchMedia("(max-width: 860px)").matches) openDrawer();
      else setRail(!isRail());
    });
    $("sideClose").addEventListener("click", closeDrawer);
    $("scrim").addEventListener("click", closeDrawer);
    $("btnNewChat").addEventListener("click", function () { newChat(false); closeDrawer(); });
    $("btnNewTask").addEventListener("click", function () { newChat(true); closeDrawer(); });
    $("btnThemeTop").addEventListener("click", cycleTheme);
    $("btnLangTop").addEventListener("click", cycleLang);
    $("btnNewChatTop").addEventListener("click", function () { newChat(false); });
    $("btnTopAvatar").addEventListener("click", function () { goSettings("account"); });
    $("btnRailHistory").addEventListener("click", function () { setRail(false); });
    $("btnCompareComposer").addEventListener("click", function () { location.hash = "#/compare"; });
    $("btnChatMenu").addEventListener("click", function (e) {
      e.stopPropagation();
      var menu = $("chatMenu");
      if (menu.hidden) {
        // Mockup #chatMenu, same order: group "Chat ini" (Template &
        // persona with state, Cari di chat, Mode incognito with state,
        // Bandingkan model), separator, group "Ekspor" (Markdown, PDF).
        var chat = activeChat();
        var tplState = (chat && chat.systemPrompt) ? ((chat.templateName || "") + " — " + esc(t("tplCustom"))) : esc(t("tplNoTemplate"));
        var incogState = (chat && chat.incognito) ? esc(t("chatMenuIncognitoOn")) : esc(t("chatMenuIncognitoOff"));
        menu.innerHTML =
          '<div class="mm-group">' + esc(t("chatMenuThisChat")) + "</div>" +
          '<button class="mm-item" type="button" data-cm="template"><span class="nm"><b>' + esc(t("chatMenuTemplate")) + "</b><span>" + tplState + "</span></span></button>" +
          '<button class="mm-item" type="button" data-cm="search"><span class="nm"><b>' + esc(t("chatMenuSearch")) + "</b><span>" + esc(t("chatMenuSearchDesc")) + "</span></span></button>" +
          '<button class="mm-item" type="button" data-cm="incognito"><span class="nm"><b>' + esc(t("chatMenuIncognito")) + "</b><span>" + incogState + "</span></span></button>" +
          '<button class="mm-item" type="button" data-cm="compare"><span class="nm"><b>' + esc(t("ctxCompare")) + "</b><span>" + esc(t("chatMenuCompareDesc")) + "</span></span></button>" +
          '<div class="cm-sep"></div>' +
          '<div class="mm-group">' + esc(t("chatMenuExportGroup")) + "</div>" +
          '<button class="mm-item" type="button" data-cm="export"><span class="nm"><b>' + esc(t("exportMd")) + "</b><span>" + esc(t("chatMenuExportMdDesc")) + "</span></span></button>" +
          '<button class="mm-item" type="button" data-cm="exportpdf"><span class="nm"><b>' + esc(t("exportPdf")) + "</b><span>" + esc(t("chatMenuExportPdfDesc")) + "</span></span></button>";
        menu.querySelectorAll("[data-cm]").forEach(function (b) {
          b.addEventListener("click", function () {
            menu.hidden = true;
            var k = b.getAttribute("data-cm");
            if (k === "template") openTplSheet();
            else if (k === "search") { $("chatTools").hidden = !$("chatTools").hidden; if (!$("chatTools").hidden) $("chatSearch").focus(); }
            else if (k === "incognito") newChat(false, true);
            else if (k === "compare") location.hash = "#/compare";
            else if (k === "export") exportChatMd();
            else if (k === "exportpdf") exportChatPdf();
          });
        });
        menu.hidden = false;
      } else menu.hidden = true;
    });
    $("sideSearch").addEventListener("input", function (e) { S.sideSearch = e.target.value; renderSidebar(); });
    $("modelBtn").addEventListener("click", function (e) {
      e.stopPropagation();
      var menu = $("modelMenu");
      if (menu.hidden) { renderModelMenu(); menu.hidden = false; $("modelBtn").setAttribute("aria-expanded", "true"); }
      else { menu.hidden = true; $("modelBtn").setAttribute("aria-expanded", "false"); }
    });
    document.addEventListener("click", function (e) {
      var menu = $("modelMenu");
      if (!menu.hidden && !menu.contains(e.target) && e.target !== $("modelBtn") && !$("modelBtn").contains(e.target)) {
        menu.hidden = true; $("modelBtn").setAttribute("aria-expanded", "false");
      }
      if (!$("attachSheet").hidden && !$("attachSheet").contains(e.target) && e.target !== $("btnAttach")) $("attachSheet").hidden = true;
      var cm = $("chatMenu");
      if (cm && !cm.hidden && !cm.contains(e.target) && e.target !== $("btnChatMenu") && !$("btnChatMenu").contains(e.target)) cm.hidden = true;
      // A2: click-outside closes the desktop sidebar (back to the rail).
      // Clicks inside the sidebar, on the menu button, or on mobile
      // (drawer + scrim) are not a click-outside.
      if (window.matchMedia("(min-width: 861px)").matches && !isRail()) {
        var inSidebar = e.target.closest && e.target.closest("#sidebar");
        var onMenuBtn = e.target.closest && e.target.closest("#btnMenu");
        if (!inSidebar && !onMenuBtn && e.target.closest && e.target.closest(".main")) setRail(true);
      }
    });
    document.addEventListener("keydown", function (e) {
      if (e.key === "Escape") { $("modelMenu").hidden = true; $("attachSheet").hidden = true; closeDrawer(); closeVoiceOverlay(); }
    });
    var input = $("composerInput");
    input.addEventListener("input", function () {
      input.style.height = "auto";
      input.style.height = Math.min(130, input.scrollHeight) + "px";
      $("composer").classList.toggle("has-text", input.value.trim().length > 0);
    });
    input.addEventListener("keydown", function (e) {
      if (e.key === "Enter" && !e.shiftKey) { e.preventDefault(); sendMessage(); }
    });
    $("btnSend").addEventListener("click", sendMessage);
    var micBtn = $("btnMic");
    if (micBtn) micBtn.addEventListener("click", function () { startDictation(micBtn); });
    var voiceBtn = $("btnVoice");
    if (voiceBtn) voiceBtn.addEventListener("click", function () { openVoiceOverlay(); });
    var voiceClose = $("btnCloseVoice");
    if (voiceClose) voiceClose.addEventListener("click", function () { closeVoiceOverlay(); });
    $("btnAgent").addEventListener("click", function () {
      var chat = activeChat();
      if (!chat) { newChat(false); chat = activeChat(); }
      var order = ["auto", "on", "off"];
      var next = order[(order.indexOf(agentModeOf(chat)) + 1) % order.length];
      chat.agentMode = next; saveChats(); renderAgentChrome();
      if (chat._server && !chat.incognito) {
        api("/api/v3/chats/" + encodeURIComponent(chat.id), { method: "PATCH", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ agent_mode: next }) }).catch(function () {});
      }
      toast(t("agentModeSet", { m: t(next === "on" ? "agentModeOn" : next === "off" ? "agentModeOff" : "agentModeAuto") }));
    });
    $("btnAgentOff").addEventListener("click", function () {
      var chat = activeChat();
      if (!chat) return;
      chat.agentMode = "off"; saveChats(); renderAgentChrome();
      if (chat._server && !chat.incognito) {
        api("/api/v3/chats/" + encodeURIComponent(chat.id), { method: "PATCH", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ agent_mode: "off" }) }).catch(function () {});
      }
      toast(t("agentModeSet", { m: t("agentModeOff") }));
    });
    $("btnTplOff").addEventListener("click", function () {
      var chat = activeChat();
      if (!chat) return;
      saveTpl(chat, "", "");
    });
    $("btnAttach").addEventListener("click", function (e) {
      e.stopPropagation();
      var chat = activeChat();
      if (chat && chat.incognito) { toast(t("attachIncognito")); return; }
      var sheet = $("attachSheet");
      if (sheet.hidden) {
        sheet.innerHTML = "<b>" + esc(t("attachTitle")) + "</b><p style=\"font-size:13px;color:var(--muted)\">" + esc(t("attachNote")) + "</p>" +
          [["attachPdf", "attachPdfSub", ".pdf,application/pdf"], ["attachImage", "attachImageSub", "image/png,image/jpeg,image/webp"], ["attachCode", "attachCodeSub", ".txt,.md,.json,.js,.mjs,.ts,.tsx,.jsx,.py,.go,.html,.htm,.css"]].map(function (x) {
            return '<div class="row between" style="padding:8px 0;border-top:1px solid var(--border)"><span><b>' + esc(t(x[0])) + '</b><br><span style="font-size:12.5px;color:var(--muted)">' + esc(t(x[1])) + "</span></span>" +
              '<button class="btn small" type="button" data-accept="' + esc(x[2]) + '">' + esc(t("attachChoose")) + "</button></div>";
          }).join("");
        sheet.querySelectorAll("[data-accept]").forEach(function (b) {
          b.addEventListener("click", function () {
            var picker = $("filePicker");
            picker.setAttribute("accept", b.getAttribute("data-accept"));
            picker.click();
          });
        });
      }
      sheet.hidden = !sheet.hidden;
    });
    $("filePicker").addEventListener("change", function () {
      var file = $("filePicker").files && $("filePicker").files[0];
      $("filePicker").value = "";
      if (!file) return;
      var chat = activeChat();
      if (!chat) { newChat(false); chat = activeChat(); }
      if (chat.incognito) { toast(t("attachIncognito")); return; }
      var upload = function () {
        $("attachSheet").hidden = true;
        var fd = new FormData();
        fd.append("file", file);
        toast(t("attachUploading"));
        fetch("/api/v3/chats/" + encodeURIComponent(chat.id) + "/attachments", { method: "POST", body: fd }).then(function (res) {
          return res.json().catch(function () { return {}; }).then(function (body) {
            if (!res.ok) throw new Error((body && body.error && body.error.message) || res.statusText);
            return body;
          });
        }).then(function (att) {
          S.pendingAttachments.push({ id: att.id, filename: att.filename, mime: att.mime, size: att.size });
          renderAttachChips();
          toast(t("attachSaved", { n: att.filename }));
        }).catch(function (err) { toast(t("errSend", { e: err.message })); });
      };
      if (chat._server) upload();
      else syncChatToServer(chat).then(upload);
    });
    $("chatSearch").addEventListener("input", function (e) { S.chatSearch = e.target.value; renderMessages(); });
    $("pinnedOnly").addEventListener("change", function (e) { S.pinnedOnly = e.target.checked; renderMessages(); });
    $("btnExportMd").addEventListener("click", exportChatMd);
    $("btnBack").addEventListener("click", function () {
      if (S.page === "menu") { location.hash = "#/"; }
      else if (S.page === "compare") { location.hash = "#/"; }
      else if (S.page === "provider" || S.page === "addaccount") { goSettings("providers"); }
      else { goSettings(); }
    });
    window.addEventListener("hashchange", renderView);
    window.matchMedia("(prefers-color-scheme: dark)").addEventListener("change", function () {
      if (S.theme === "system" || S.theme.indexOf("custom:") === 0) { applyTheme(); renderChrome(); }
    });
    setInterval(function () { if (!S.sending) refreshLive(); }, 30000);
  }
  function boot() {
    // Mockup sky: 26 twinkling stars; greeting petals total 14.
    var stars = $("stars");
    if (stars && !stars.children.length) {
      for (var i = 0; i < 26; i++) {
        var st = document.createElement("span");
        st.className = "star";
        st.style.left = (Math.random() * 96) + "%";
        st.style.top = (Math.random() * 60) + "%";
        st.style.animationDelay = (Math.random() * 3.4) + "s";
        stars.appendChild(st);
      }
    }
    var petals = document.querySelector(".petals");
    if (petals) { while (petals.children.length < 14) petals.appendChild(document.createElement("i")); }
    applyTheme();
    applyRailDefault();
    wireEvents();
    renderChrome();
    if (!S.activeChatId && S.chats.length) S.activeChatId = S.chats[0].id;
    // Local auth gate first: when a local account exists and this
    // browser has no session, the gate replaces the app until the
    // user signs in (or syncs from another device). With no account
    // the app works fully offline, exactly as before.
    api("/api/v3/auth/status").then(function (st) {
      S.auth = st;
      if (st.has_user && !st.logged_in) { showAuthGate("login"); return; }
      loadDashboard();
    }).catch(function () { loadDashboard(); });
    renderView();
  }
  function loadDashboard() {
    refreshAll().then(function () {
      S.loaded = true;
      if (!S.health) { S.loadError = true; toast(t("errLoad")); }
      renderAll();
    }).catch(function () {
      S.loadError = true; toast(t("errLoad")); renderAll();
    });
  }
  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", boot);
  else boot();
})();
