// Command meguri serve3: the v0.3.0 server (Core Go slice).
//
// Wiring order: config -> App (SQLite + migrations) -> device key ->
// accounts -> quota/budget -> pricing/FX -> modelsync -> selector ->
// Engine -> API handler -> localhost-only HTTP server.
//
// The v0.2.1 paths (serve, chat, menu) are untouched; serve3 is a new
// subcommand, and the old server keeps working exactly as before.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/21xthSerenade/meguri/internal/accounts"
	"github.com/21xthSerenade/meguri/internal/agent"
	"github.com/21xthSerenade/meguri/internal/api"
	"github.com/21xthSerenade/meguri/internal/app"
	"github.com/21xthSerenade/meguri/internal/auth"
	"github.com/21xthSerenade/meguri/internal/budget"
	"github.com/21xthSerenade/meguri/internal/chat"
	"github.com/21xthSerenade/meguri/internal/config"
	"github.com/21xthSerenade/meguri/internal/crypto"
	"github.com/21xthSerenade/meguri/internal/mdns"
	"github.com/21xthSerenade/meguri/internal/memory"
	"github.com/21xthSerenade/meguri/internal/mitm"
	"github.com/21xthSerenade/meguri/internal/modelsync"
	"github.com/21xthSerenade/meguri/internal/oauth"
	"github.com/21xthSerenade/meguri/internal/observability"
	"github.com/21xthSerenade/meguri/internal/pricing"
	"github.com/21xthSerenade/meguri/internal/pricing/fx"
	"github.com/21xthSerenade/meguri/internal/providers"
	"github.com/21xthSerenade/meguri/internal/providers/httpx"
	"github.com/21xthSerenade/meguri/internal/proxy"
	"github.com/21xthSerenade/meguri/internal/quota"
	"github.com/21xthSerenade/meguri/internal/router"
	"github.com/21xthSerenade/meguri/internal/ui"
)

func runServe3(configPath, listen, dataDir string, allowLAN bool) {
	log.Printf("meguri %s — localhost AI router, Core Go", app.Version)
	ctx := context.Background()

	// 1. Config (v0.2.1 YAML: listen + aliases). Missing file is fine:
	// v0.3.0 keeps its state in SQLite and starts with sane defaults.
	// The default keeps one dormant provider entry so the shared
	// validation passes; real providers come from SQLite, not YAML.
	cfg, err := config.Load(configPath)
	if err != nil {
		// NOTE (UI slice smoke test, 2026-12-09): config.Load wraps the
		// os.ReadFile error with fmt.Errorf %w, and os.IsNotExist does
		// NOT unwrap fmt.wrapError, so a missing meguri.yaml used to
		// kill serve3 here instead of falling back to defaults.
		// errors.Is unwraps %w chains, so use it.
		if !errors.Is(err, os.ErrNotExist) {
			log.Fatalf("load config: %v", err)
		}
		cfg = &config.Config{
			Version: 1,
			Listen:  "127.0.0.1:8080",
			Providers: []config.ProviderConfig{
				{Name: "openai", Type: "openai", Kind: config.KindAPIKey},
			},
		}
	}
	if listen != "" {
		cfg.Listen = listen
	}
	if err := config.ValidateConfig(cfg); err != nil {
		log.Fatalf("config: %v", err)
	}
	if err := requireLoopbackListen(cfg.Listen, allowLAN); err != nil {
		log.Fatalf("v0.3.0 serves localhost only: %v", err)
	}
	if allowLAN {
		log.Printf("WARNING: --allow-lan is on: the dashboard is reachable from your local network (%s). Anyone on the same Wi-Fi can reach the login page; the dashboard API still requires a session once a local account exists, and /v1 stays reachable from the LAN too. Turn it off (drop --allow-lan) when pairing is done.", cfg.Listen)
	}

	// 2. App: data dirs + SQLite + migrations.
	if dataDir == "" {
		dataDir, err = config.DefaultDataDir()
		if err != nil {
			log.Fatalf("data dir: %v", err)
		}
	}
	paths := config.PathsForDir(dataDir)
	a, err := app.New(app.Options{Config: cfg, Paths: paths, LogLevel: observability.LevelInfo})
	if err != nil {
		log.Fatalf("app: %v", err)
	}
	defer a.Shutdown(ctx)
	if err := a.Start(ctx); err != nil {
		log.Fatalf("app start: %v", err)
	}
	// Seed the providers table from the registry (FK root for the
	// models -> model_pricing chain). Without this the table stays
	// empty on a fresh start and no model or price row can ever be
	// stored. Idempotent; user edits to a provider row survive
	// because UpsertProvider only refreshes registration fields.
	seedRegistryProviders(ctx, a, providers.DefaultRegistry())

	// 3. Device key (encrypts API keys / OAuth tokens at rest).
	deviceKey, err := crypto.LoadOrCreateDeviceKey(filepath.Join(paths.DataDir, "device.key"))
	if err != nil {
		log.Fatalf("device key: %v", err)
	}

	// 4. Accounts (one provider instance per account).
	accts, err := accounts.New(a.DB, providers.DefaultRegistry(), deviceKey)
	if err != nil {
		log.Fatalf("accounts: %v", err)
	}
	if err := accts.Load(ctx); err != nil {
		log.Fatalf("accounts load: %v", err)
	}
	log.Printf("loaded %d account(s) across %d provider(s)", len(accts.All()), len(providers.DefaultRegistry().IDs()))

	// 5. Quota tracker + budget (monthly cap + per-provider sub-budgets
	// from the budgets table; none stored means no cap).
	tracker := quota.NewTracker()
	ledger := budget.NewLedger()
	var monthly *budget.Budget
	subBudgets := budget.NewSubBudgets()
	if rows, err := a.DB.ListBudgets(ctx); err == nil {
		for _, row := range rows {
			switch row.Scope {
			case "monthly":
				b := budget.NewBudget(row.Amount, row.Currency)
				monthly = &b
			case "provider":
				subBudgets.Set(row.ProviderID, row.Amount)
			}
		}
	} else {
		a.Logger.Warn("list budgets failed, running without caps", observability.F("err", err))
	}

	// 6. Live pricing (official sources only; unknown stays unknown)
	// and live FX (cached in SQLite, stale-marked when offline).
	priceStore, err := pricing.NewSQLiteStore(a.DB)
	if err != nil {
		log.Fatalf("pricing store: %v", err)
	}
	var priceSources []pricing.Source
	for _, id := range providers.DefaultRegistry().IDs() {
		// B13/A17: OpenRouter has a real machine-readable pricing
		// API (GET /api/v1/models, pricing.prompt/completion per
		// token) — verified live 2026-12-09 — so it gets a JSON
		// source instead of the page source that can never yield a
		// price. Muse has no verified pricing API/page, so its
		// GOAL.md-documented price ($1.25/$0.15/$4.25 per 1M for
		// muse-spark-1.3) is wired as a labelled manual/default
		// source, never as a live fetch.
		if id == "openrouter" {
			priceSources = append(priceSources, pricing.NewOpenRouterSource(id))
			continue
		}
		if id == "muse" {
			priceSources = append(priceSources, pricing.MuseDefaultSource())
			continue
		}
		inst, err := providers.DefaultRegistry().BuildFresh(id, providers.Config{})
		if err != nil {
			continue
		}
		meta := inst.Metadata()
		if meta.PricingURL == "" {
			continue
		}
		if meta.PricingAPI {
			priceSources = append(priceSources, pricing.NewJSONSource(id, meta.PricingURL))
		} else {
			priceSources = append(priceSources, pricing.NewPageSource(id, meta.PricingURL))
		}
	}
	priceSvc := pricing.NewService(priceStore, priceSources...)
	fxStore, err := fx.NewSQLiteStore(a.DB)
	if err != nil {
		log.Fatalf("fx store: %v", err)
	}
	fxSvc := fx.DefaultService(fxStore)

	// 7. Model sync (SQLite cache).
	modelStore, err := modelsync.NewSQLiteStore(a.DB)
	if err != nil {
		log.Fatalf("modelsync store: %v", err)
	}
	modelSync := modelsync.NewService(modelStore)

	// 8. Selector + Engine.
	sel := &router.Selector{
		Aliases: cfg.Router.Aliases,
		Quota:   tracker,
		Budget:  monthly,
		Spent:   func() float64 { return ledger.Total() },
	}
	engine, err := router.NewEngine(accts, tracker, ledger, sel, a.Logger)
	if err != nil {
		log.Fatalf("engine: %v", err)
	}
	engine.DB = a.DB
	engine.Budget = monthly
	engine.Pricing = priceSvc
	engine.ModelSync = modelSync
	engine.FX = fxSvc
	engine.Registry = providers.DefaultRegistry()
	if err := engine.HydrateQuota(ctx); err != nil {
		a.Logger.Warn("hydrate quota failed", observability.F("err", err))
	}
	// B04/B05/B10/B12/B13: load persisted provider settings from
	// SQLite so a restart keeps them (rotation mode/order, provider
	// default models, manual quota limits, manual price overrides).
	loadPersistedProviderSettings(ctx, a, engine, accts, tracker, priceSvc)

	// 9. Best-effort background syncs on start (never block startup),
	// then periodically every 6h (B15): model sync + price refresh +
	// live quota refresh, so new models/prices appear without a
	// restart and providers without accounts get synced too.
	go func() {
		// Let the "listening" line land first: the first round used
		// to start instantly and flood the foreground terminal with
		// a wall of sync warnings before the user ever saw the
		// server was up, which looked like startup was stuck.
		time.Sleep(10 * time.Second)
		runBackgroundSyncs(a, engine, accts, tracker)
		ticker := time.NewTicker(6 * time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			runBackgroundSyncs(a, engine, accts, tracker)
		}
	}()

	// 10. HTTP server (localhost-only middleware inside the handler).
	srv, err := api.NewServer(engine, accts, a, a.Logger)
	if err != nil {
		log.Fatalf("api: %v", err)
	}
	// --allow-lan (Gap 3): the API middleware must accept private-LAN
	// remotes too, or a second phone could bind the port but never get
	// a reply. Public (non-private) remotes are still rejected.
	srv.SetAllowLAN(allowLAN)
	// Shared memory (v0.3.0 Memory slice): the app starts empty, no
	// sample memories. The keeper LLM is wired through a provider so
	// a settings change re-wires it at once with no restart (C6):
	// enabling LLM keeper (or changing its model) in Settings >
	// Memori takes effect on the next keeper run.
	memSvc := memory.NewService(a.DB)
	srv.SetMemory(memSvc)
	memSvc.KeeperChatFuncProvider = func(_ context.Context, st memory.Settings) memory.ChatFunc {
		keeperModel := strings.TrimSpace(st.KeeperModel)
		if keeperModel == "" {
			keeperModel = "auto"
		}
		return func(chatCtx context.Context, model, prompt string) (string, error) {
			if strings.TrimSpace(model) == "" {
				model = keeperModel
			}
			res, err := engine.Chat(chatCtx, model, providers.ChatRequest{
				Model:    model,
				Messages: []providers.Message{{Role: "user", Content: prompt}},
			})
			if err != nil {
				return "", err
			}
			return res.Response.Content, nil
		}
	}
	// Front-AI auto-write, LLM path (C5): candidate facts are
	// extracted from each chat turn by the connected chat model
	// (model "auto" through the same rotation). It costs one extra
	// model call per chat turn; with no account connected the call
	// fails and the extractor falls back to its rules honestly.
	memSvc.LLMExtract = func(ctx context.Context, userText, assistantText string) ([]memory.Memory, error) {
		res, err := engine.Chat(ctx, "auto", providers.ChatRequest{
			Model:    "auto",
			Messages: []providers.Message{{Role: "user", Content: memory.LLMExtractPrompt(userText, assistantText)}},
		})
		if err != nil {
			return nil, err
		}
		return memory.ParseExtractedFacts(res.Response.Content)
	}
	if err := memSvc.ApplyKeeperLLMSettings(ctx); err != nil {
		a.Logger.Warn("keeper llm settings failed", observability.F("err", err))
	}
	// Keeper scheduler (C4): the rules keeper runs automatically on
	// the stored schedule (daily by default, weekly if set) and
	// records its last run, which the settings API exposes. Runs are
	// proposal-only, so a scheduled run never changes a memory
	// without approval. Stops when the server shuts down.
	schedCtx, schedCancel := context.WithCancel(context.Background())
	memory.NewScheduler(memSvc).Start(schedCtx)
	// Agent Mode (v0.3.0 Agent Mode slice): plan-and-execute runs
	// with a permission gate, local workspace under the data dir,
	// Git integrations encrypted with the device key. The model
	// adapter is installed by SetAgent (Engine.ChatStream + shared
	// memory injection, same as /v1 chat).
	agentSvc := agent.NewService(a.DB, filepath.Join(paths.DataDir, "agent-workspace"), deviceKey)
	srv.SetAgent(agentSvc)
	// Chat persistence, model comparison, attachments (v0.3.0,
	// Gap 5): the server is the source of truth for chat history;
	// attachment files live under <data>/attachments/<chat-id>/.
	chatSvc := chat.NewService(a.DB, filepath.Join(paths.DataDir, "attachments"))
	srv.SetChat(chatSvc)
	// Unlinked-upload cleanup (C32): orphaned attachment rows/files
	// older than 24h are removed on a loop; handlers also call it.
	go chatSvc.StartCleanupLoop(schedCtx)
	// Local auth + sync (v0.3.0 Auth/Sync slice): register/login with
	// a password hashed in SQLite, seed-phrase recovery, manual
	// pairing tokens, encrypted backup/restore. Login stays optional:
	// with no local account the dashboard gate stays open.
	authSvc, err := auth.New(a.DB, deviceKey)
	if err != nil {
		log.Fatalf("auth: %v", err)
	}
	// OAuth auto-refresh: expired provider tokens refresh where the
	// provider supports it (Claude Code + Gemini + Qwen have known
	// token endpoints and public clients; Muse re-mints its chat
	// key from the stored Meta identity token); every other
	// provider reports an honest "log in again" through
	// accounts.ErrReauthRequired. The provider id here is the
	// registry id ("claudecode", not the config name "claude-code").
	accts.SetRefresher(func(ctx context.Context, providerID string) (*oauth.TokenClient, error) {
		switch providerID {
		case "claudecode":
			return &oauth.TokenClient{TokenURL: oauth.ClaudeCodeTokenURL, ClientID: oauth.ClaudeCodeClientID}, nil
		case "gemini":
			pc := cfg.ProviderByName("gemini")
			if pc != nil && strings.TrimSpace(pc.OAuthClientID) != "" {
				return &oauth.TokenClient{TokenURL: oauth.GoogleTokenURL, ClientID: pc.OAuthClientID, ClientSecret: pc.OAuthClientSecret}, nil
			}
			// Dashboard-saved BYO client (Add Account > OAuth >
			// Google OAuth setup) when meguri.yaml has none.
			if byo, err := accts.GetOAuthClientConfig(ctx, "gemini"); err == nil && byo.Configured {
				secret, _ := accts.OAuthClientSecret(ctx, "gemini")
				return &oauth.TokenClient{TokenURL: oauth.GoogleTokenURL, ClientID: byo.ClientID, ClientSecret: secret}, nil
			}
			return nil, fmt.Errorf("Gemini OAuth is not set up yet: add oauth_client_id to the gemini provider in meguri.yaml (see README)")
		case "qwen":
			return &oauth.TokenClient{TokenURL: oauth.QwenTokenURL, ClientID: oauth.QwenClientID, UserAgent: "node"}, nil
		case "muse":
			// Refresh-mint: the stored "refresh token" is the Meta
			// identity token; Refresh mints a fresh LLM|... key.
			// A rejected mint surfaces as invalid_grant, so the
			// account reports "log in again".
			return &oauth.TokenClient{MintKeyURL: oauth.MetaKeyURL, ClientID: oauth.MetaClientID}, nil
		default:
			return nil, fmt.Errorf("provider %q has no known token endpoint for automatic refresh", providerID)
		}
	})
	// OAuth login flows (v0.3.0, Gap 2): the dashboard's Add Account
	// > OAuth tab starts browser/device logins through the API.
	// The redirect base is this server's own localhost address, so
	// the provider returns the browser to /oauth/callback here.
	_, listenPort, err := net.SplitHostPort(cfg.Listen)
	if err != nil || listenPort == "" {
		listenPort = "8080"
	}
	oauthCfg := &api.OAuthFlowConfig{RedirectBase: "http://localhost:" + listenPort}
	if pc := cfg.ProviderByName("gemini"); pc != nil {
		oauthCfg.GoogleClientID = pc.OAuthClientID
		oauthCfg.GoogleClientSecret = pc.OAuthClientSecret
	}
	// Dashboard-saved BYO clients (Add Account > OAuth setup, stored
	// encrypted in SQLite) fill in where meguri.yaml has none, so a
	// login set up from the dashboard survives a restart.
	if byo, err := accts.GetOAuthClientConfig(context.Background(), "gemini"); err == nil && byo.Configured {
		if oauthCfg.GoogleClientID == "" {
			oauthCfg.GoogleClientID = byo.ClientID
		}
		if oauthCfg.GoogleClientSecret == "" {
			oauthCfg.GoogleClientSecret, _ = accts.OAuthClientSecret(context.Background(), "gemini")
		}
	}
	// "github-models" is the meguri.yaml provider name; the
	// registry id the API uses is "githubmodels".
	if pc := cfg.ProviderByName("github-models"); pc != nil {
		oauthCfg.GitHubClientID = pc.OAuthClientID
	}
	if byo, err := accts.GetOAuthClientConfig(context.Background(), "githubmodels"); err == nil && byo.Configured && oauthCfg.GitHubClientID == "" {
		oauthCfg.GitHubClientID = byo.ClientID
	}
	srv.SetOAuthFlowConfig(oauthCfg)
	srv.SetAuth(authSvc)
	// mDNS discovery (C27, v0.3.1): the dashboard can scan the Wi-Fi
	// for other Meguri devices, and — only with --allow-lan on a
	// LAN-reachable listen address — announces this device as
	// _meguri._tcp so other devices can find it. Browsing never
	// advertises anything. A failed advertisement (e.g. no multicast
	// interface on this device) is a warning, not fatal: pairing
	// still works with a manual LAN address (see /api/v3/auth/pair/lan).
	mdnsSvc := mdns.New()
	srv.SetDiscovery(mdnsSvc)
	if allowLAN {
		if lanReachableListen(cfg.Listen) {
			_, portStr, splitErr := net.SplitHostPort(cfg.Listen)
			if port, convErr := strconv.Atoi(portStr); splitErr == nil && convErr == nil && port > 0 {
				hostname, _ := os.Hostname()
				deviceID := mdns.DeviceID(deviceKey)
				instance := mdns.InstanceName(hostname, deviceID)
				if err := mdnsSvc.Advertise(instance, port, deviceID, app.Version); err != nil {
					log.Printf("mDNS advertise failed: %v (pairing still works with a manual LAN address)", err)
				} else {
					log.Printf("mDNS advertising %q as _meguri._tcp on port %d; other Meguri devices on this Wi-Fi can discover this one", instance, port)
				}
			}
		} else {
			log.Printf("mDNS advertising off: the server listens on %s (localhost-only). Pass --listen 0.0.0.0:PORT with --allow-lan to be discoverable on the LAN.", cfg.Listen)
		}
	}
	// Incremental peer sync (C24): after pairing, this device pulls
	// the peer's delta and pushes its own every 5 minutes (plus on
	// demand and at shutdown). No peer configured means no-op.
	authSvc.StartSyncLoop(schedCtx)
	// Proxy Pools (v0.3.1): load the persisted config and install
	// it as the upstream proxy function, so enabling a pool takes
	// effect on the next upstream request without rebuilding
	// provider instances. OFF by default; with no pools enabled
	// the transport falls back to the environment proxy, exactly
	// as before.
	proxySvc := proxy.NewService(proxy.Load(ctx, a.DB))
	httpx.SetProxyFunc(proxySvc.ProxyFunc)
	srv.SetProxy(proxySvc)
	// MITM Bridge (v0.3.1): per-device local CA under the data dir,
	// OFF by default. It only starts when the persisted config says
	// enabled AND acknowledged; otherwise it stays off and the
	// dashboard explains why.
	mitmSvc := mitm.NewService(filepath.Join(paths.DataDir, "mitm"), mitm.Load(ctx, a.DB))
	srv.SetMITM(mitmSvc)
	if mitmSvc.Config().Enabled {
		if err := mitmSvc.Start(); err != nil {
			log.Printf("MITM Bridge could not start: %v (bridge stays off)", err)
		}
	} else {
		log.Printf("MITM Bridge off (default). Enable it only from Settings > Proxy & Bridge, after reading the Risk Notice.")
	}
	// v0.3.0 UI (internal/ui, embedded): the chat-first dashboard at /,
	// the /v1 + /api/v3 APIs under their own prefixes. The UI is static
	// files only; the server still listens on loopback only.
	root := http.NewServeMux()
	root.Handle("/v1/", srv.Handler())
	root.Handle("/v1beta/", srv.Handler())
	root.Handle("/api/v3/", srv.Handler())
	root.Handle("/oauth/callback", srv.OAuthCallbackHandler())
	root.Handle("/", http.FileServer(http.FS(ui.FS)))
	httpServer := &http.Server{
		Addr:         cfg.Listen,
		Handler:      root,
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 0, // streaming responses must not be cut off
	}
	go func() {
		log.Printf("meguri v0.3.0 listening on http://%s/ (dashboard) and http://%s/v1 (localhost only)", displayListen(cfg.Listen), displayListen(cfg.Listen))
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("serve: %v", err)
		}
	}()

	// 11. Graceful shutdown on SIGINT/SIGTERM.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	log.Println("shutting down…")
	// App-close auto-backup (C24): flush any dirty changes to the
	// local auto-backup before the process exits.
	if authSvc != nil {
		_, _ = authSvc.AutoBackupNow(context.Background())
		// App-close incremental sync (C24): one last pull+push so
		// changes made since the last 5-minute tick still reach
		// the peer. Best effort with a short timeout — shutdown
		// must not hang on an unreachable peer.
		syncCtx, syncCancel := context.WithTimeout(context.Background(), 8*time.Second)
		_, _ = authSvc.SyncNow(syncCtx)
		syncCancel()
	}
	schedCancel()
	_ = mitmSvc.Stop()
	mdnsSvc.Close()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdownCtx)
	a.Shutdown(ctx)
}

// requireLoopbackListen refuses any listen address that is not
// localhost, unless allowLAN is set: with --allow-lan a LAN address
// (0.0.0.0 or a private IP) is accepted so a second physical phone
// can reach the server for pairing/sync. Without the flag the old
// loopback-only refusal stays exactly as before.
func requireLoopbackListen(listen string, allowLAN bool) error {
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return fmt.Errorf("invalid listen address %q: %w", listen, err)
	}
	if host == "" {
		// ":8080" binds all interfaces.
		if allowLAN {
			return nil
		}
		return fmt.Errorf("listen %q binds all interfaces; use 127.0.0.1:PORT, or pass --allow-lan to bind the LAN", listen)
	}
	ip := net.ParseIP(host)
	if ip == nil {
		if strings.EqualFold(host, "localhost") {
			return nil
		}
		return fmt.Errorf("listen host %q is not a loopback address", host)
	}
	if ip.IsLoopback() {
		return nil
	}
	if allowLAN && (ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified()) {
		return nil
	}
	if allowLAN {
		return fmt.Errorf("listen host %q is not a loopback or private-LAN address; --allow-lan only opens the local network, never the public internet", host)
	}
	return fmt.Errorf("listen host %q is not a loopback address; pass --allow-lan to bind the LAN", host)
}

// lanReachableListen reports whether the listen address is reachable
// from the LAN (all interfaces, or a private/link-local IP), so
// serve3 only advertises itself over mDNS when another device could
// actually reach the advertised port. A loopback listen is not:
// announcing it would send other devices to an address that points
// at themselves.
func lanReachableListen(listen string) bool {
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return false
	}
	if host == "" {
		return true // ":8080" binds all interfaces
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false // a hostname here can only be "localhost"
	}
	if ip.IsLoopback() {
		return false
	}
	return ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified()
}

func displayListen(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return listen
	}
	if host == "" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

// serve3Flags parses `meguri serve3` flags.
func serve3Flags(args []string) (configPath, listen, dataDir string, allowLAN, showVersion bool) {
	fs := flag.NewFlagSet("serve3", flag.ExitOnError)
	configPathPtr := fs.String("config", "meguri.yaml", "path to the YAML config file")
	listenPtr := fs.String("listen", "", "listen address (localhost by default; a LAN address needs --allow-lan, overrides config)")
	dataDirPtr := fs.String("data-dir", "", "data directory (default per-OS app data dir)")
	allowLANPtr := fs.Bool("allow-lan", false, "allow the server to bind a LAN address and accept requests from private-LAN devices (for pairing/sync with a second phone); off by default, localhost-only")
	showVersionPtr := fs.Bool("version", false, "print the version and exit")
	_ = fs.Parse(args)
	return *configPathPtr, *listenPtr, *dataDirPtr, *allowLANPtr, *showVersionPtr
}
