// Command meguri is the Meguri AI Router: one small local server that
// speaks the OpenAI chat-completions API and routes each request to the
// configured upstream providers, with key rotation and failover.
//
// Usage:
//
//	meguri                       chooser menu (Web UI / Terminal Chat / …)
//	meguri serve                 run the server (default config meguri.yaml)
//	meguri chat                  terminal chat (interactive)
//	meguri chat -m auto "hi"     one-shot: one prompt, one answer
//
// Then point any OpenAI-compatible client at http://localhost:8080/v1 and
// open http://localhost:8080/ for the dashboard.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/21xthSerenade/meguri/internal/app"
	"github.com/21xthSerenade/meguri/internal/cli"
	"github.com/21xthSerenade/meguri/internal/config"
	"github.com/21xthSerenade/meguri/internal/oauth"
	"github.com/21xthSerenade/meguri/internal/provider"
	"github.com/21xthSerenade/meguri/internal/router"
	"github.com/21xthSerenade/meguri/internal/server"
	"github.com/21xthSerenade/meguri/internal/store"
	"github.com/21xthSerenade/meguri/internal/ui"
)

// version is the Meguri release this binary belongs to.
const version = "0.3.0"

func main() {
	log.SetFlags(0)
	selfExe, err := os.Executable()
	if err != nil {
		selfExe = os.Args[0]
	}
	ctx := context.Background()
	args := os.Args[1:]

	// No arguments: the chooser menu.
	if len(args) == 0 {
		os.Exit(cli.RunMenuLoop(ctx, "meguri.yaml", "", version, selfExe))
	}

	switch args[0] {
	case "serve":
		fs := flag.NewFlagSet("serve", flag.ExitOnError)
		configPath := fs.String("config", "meguri.yaml", "path to the YAML config file")
		listen := fs.String("listen", "", "listen address, overrides the config file")
		showVersion := fs.Bool("version", false, "print the version and exit")
		_ = fs.Parse(args[1:])
		if *showVersion {
			fmt.Printf("meguri %s\n", version)
			os.Exit(0)
		}
		runServe(*configPath, *listen)
	case "serve3":
		configPath, listen, dataDir, allowLAN, showVersion := serve3Flags(args[1:])
		if showVersion {
			fmt.Printf("meguri %s\n", app.Version)
			os.Exit(0)
		}
		runServe3(configPath, listen, dataDir, allowLAN)
	case "mcp":
		dataDir, allowWrite := mcpFlags(args[1:])
		runMCP(dataDir, allowWrite)
	case "chat":
		fs := flag.NewFlagSet("chat", flag.ExitOnError)
		configPath := fs.String("config", "meguri.yaml", "path to the YAML config file")
		listen := fs.String("listen", "", "listen address, overrides the config file")
		model := fs.String("m", "", "model or alias (default auto)")
		showVersion := fs.Bool("version", false, "print the version and exit")
		_ = fs.Parse(args[1:])
		if *showVersion {
			fmt.Printf("meguri %s\n", version)
			os.Exit(0)
		}
		rest := fs.Args()
		os.Exit(cli.RunChat(ctx, cli.Options{
			ConfigPath: *configPath,
			Listen:     *listen,
			Model:      *model,
			OneShot:    strings.Join(rest, " "),
			OneShotSet: len(rest) > 0,
			Version:    version,
			SelfExe:    selfExe,
		}))
	case "-version", "--version":
		fmt.Printf("meguri %s\n", version)
		os.Exit(0)
	case "-h", "--help", "-help", "help":
		printUsage()
		os.Exit(0)
	default:
		if strings.HasPrefix(args[0], "-") {
			// Legacy: `meguri -config …` still starts the server.
			fs := flag.NewFlagSet("meguri", flag.ExitOnError)
			configPath := fs.String("config", "meguri.yaml", "path to the YAML config file")
			listen := fs.String("listen", "", "listen address, overrides the config file")
			showVersion := fs.Bool("version", false, "print the version and exit")
			_ = fs.Parse(args)
			if *showVersion {
				fmt.Printf("meguri %s\n", version)
				os.Exit(0)
			}
			runServe(*configPath, *listen)
		}
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", args[0])
		printUsage()
		os.Exit(2)
	}
}

func printUsage() {
	fmt.Fprintf(os.Stderr, `Usage: meguri [serve|chat] [flags]

  meguri                     chooser menu (Web UI / Terminal Chat / …)
  meguri serve               run the server (default config meguri.yaml)
  meguri serve3              run the v0.3.0 server (SQLite accounts, router, /v1)
  meguri mcp                 run the MCP server on stdio (agent tools; --allow-write enables writes/commands)
  meguri chat                terminal chat (interactive)
  meguri chat -m auto "hi"   one-shot: one prompt, one answer
  meguri -version            print the version and exit
`)
}

// runServe starts the router server. (Unchanged from 0.1.0: the server
// logic moved here verbatim when main became a dispatcher.)
func runServe(configPath, listen string) {
	log.Printf("meguri %s — lightweight, self-hosted AI router", version)

	cfg, err := config.Load(configPath)
	if err != nil {
		log.Fatalf("config: %v\n  copy configs/meguri.example.yaml to %s and fill in your keys", err, configPath)
	}
	if strings.TrimSpace(listen) != "" {
		cfg.Listen = listen
	}

	st, err := store.New("data/meguri-state.json")
	if err != nil {
		log.Fatalf("store: %v", err)
	}

	// OAuth connections (v0.2.1): tokens live in data/meguri-oauth.json
	// (mode 0600), never in the config. A corrupt file is renamed
	// aside — never deleted — and startup continues with an empty one.
	oauthStore, err := oauth.New("data/meguri-oauth.json")
	if err != nil {
		log.Printf("oauth store: %v — starting with an empty one", err)
		corrupt := fmt.Sprintf("data/meguri-oauth.json.corrupt-%d", time.Now().Unix())
		if rerr := os.Rename("data/meguri-oauth.json", corrupt); rerr == nil {
			log.Printf("oauth store: moved the corrupt file to %s", corrupt)
		}
		oauthStore, err = oauth.New("data/meguri-oauth.json")
		if err != nil {
			log.Fatalf("oauth store: %v", err)
		}
	}
	setOAuthClients(oauthStore, cfg)

	rt, providers, err := buildRouter(cfg, oauthStore)
	if err != nil {
		log.Fatalf("router: %v", err)
	}
	rt.OnAttempt = func(a router.Attempt) { st.Record(a) }

	// Discovery keeps auto-discovering providers' model lists fresh; it
	// runs in the background so a slow upstream never delays startup.
	discCtx, discCancel := context.WithCancel(context.Background())
	defer discCancel()
	startDiscovery(discCtx, cfg, providers)

	// srv is declared first so the reload closures can refer to it.
	// curCfg is the config the last rebuild used; the OAuth hook
	// rebuilds from it (a connect/disconnect changes providers, not
	// the config).
	var srv *server.Server
	curCfg := cfg
	rebuild := func(newCfg *config.Config) error {
		setOAuthClients(oauthStore, newCfg)
		newRT, newProviders, err := buildRouter(newCfg, oauthStore)
		if err != nil {
			return err
		}
		newRT.OnAttempt = func(a router.Attempt) { st.Record(a) }
		srv.SetRouter(newRT)
		srv.SetConfig(newCfg)
		curCfg = newCfg
		// The old refresh loops keep pointing at the old providers, so
		// stop them and start fresh ones for the new config.
		discCancel()
		discCtx, discCancel = context.WithCancel(context.Background())
		startDiscovery(discCtx, newCfg, newProviders)
		return nil
	}
	srv = server.New(rt, st, cfg, configPath, rebuild, ui.FS)
	srv.SetOAuth(oauthStore, func() error { return rebuild(curCfg) })

	built := make(map[string]bool, len(providers))
	for _, p := range providers {
		built[p.Name()] = true
	}
	for _, p := range cfg.Providers {
		extra := ""
		if p.Discover {
			extra = " — auto-discovering models"
		}
		if !built[p.Name] {
			extra += " — dormant (no key or connection yet)"
		}
		log.Printf("provider %-10s %-10s %d key(s), %d model(s)%s", p.Name, p.Type, len(p.Keys), len(p.Models), extra)
	}
	log.Printf("listening on %s — dashboard at http://localhost%s/", cfg.Listen, cfg.Listen)

	httpSrv := &http.Server{
		Addr:         cfg.Listen,
		Handler:      srv.Handler(),
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 0, // streaming responses must not be cut off
	}

	go func() {
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	log.Println("shutting down…")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(ctx)
}

// buildRouter turns config into providers and a router.
func buildRouter(cfg *config.Config, oauthStore *oauth.Store) (*router.Router, []provider.Provider, error) {
	providers, err := buildProviders(cfg, oauthStore)
	if err != nil {
		return nil, nil, err
	}
	return router.New(providers, cfg.Router.Order, cfg.Router.Aliases), providers, nil
}

// setOAuthClients tells the oauth store how to refresh each provider's
// tokens. The Gemini client id comes from the config and can change on
// reload, so this runs on every rebuild.
func setOAuthClients(oauthStore *oauth.Store, cfg *config.Config) {
	oauthStore.SetClient("claude-code", &oauth.TokenClient{
		TokenURL: oauth.ClaudeCodeTokenURL,
		ClientID: oauth.ClaudeCodeClientID,
	})
	if pc := cfg.ProviderByName("gemini"); pc != nil && strings.TrimSpace(pc.OAuthClientID) != "" {
		oauthStore.SetClient("gemini", &oauth.TokenClient{
			TokenURL: oauth.GoogleTokenURL,
			ClientID: pc.OAuthClientID,
		})
	}
}

// startDiscovery fetches model lists for every provider with discover: true
// and keeps them fresh. The first fetch runs right away in the background
// so a slow upstream never delays startup; later fetches run on the
// configured interval until ctx is done.
func startDiscovery(ctx context.Context, cfg *config.Config, providers []provider.Provider) {
	byName := make(map[string]provider.Provider, len(providers))
	for _, p := range providers {
		byName[p.Name()] = p
	}
	for _, pc := range cfg.Providers {
		if !pc.Discover {
			continue
		}
		p, ok := byName[pc.Name]
		if !ok {
			continue
		}
		d, ok := p.(provider.ModelDiscoverer)
		if !ok {
			log.Printf("provider %s: discover is on but this provider type cannot discover models", pc.Name)
			continue
		}
		interval, _ := pc.RefreshInterval() // validated at load
		go refreshLoop(ctx, d, interval)
	}
}

// refreshLoop fetches one provider's model list now and again every
// interval. A failed fetch never wipes the current list — the provider
// keeps serving its previous (or static fallback) models and the failure
// is logged.
func refreshLoop(ctx context.Context, p provider.ModelDiscoverer, interval time.Duration) {
	refresh := func() {
		c, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		models, err := p.DiscoverModels(c)
		if err != nil {
			log.Printf("provider %s: model discovery failed (%v) — keeping %d known model(s)", p.Name(), err, len(p.Models()))
			return
		}
		p.SetModels(models)
		log.Printf("provider %s: discovered %d model(s)", p.Name(), len(models))
	}
	refresh()
	if interval <= 0 {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			refresh()
		}
	}
}

// buildProviders constructs one Provider per configured upstream.
// Dormant providers are skipped, never constructed: a keyless API-key
// provider (the round-robin divides by len(keys)) and a claude-code
// provider with no connection yet. Gemini is built in OAuth mode when
// a connection exists (keys + the fresh OAuth token, cycled); with
// keys only it stays a plain key provider.
func buildProviders(cfg *config.Config, oauthStore *oauth.Store) ([]provider.Provider, error) {
	providers := make([]provider.Provider, 0, len(cfg.Providers))
	for _, pc := range cfg.Providers {
		var p provider.Provider
		switch pc.Type {
		case config.TypeOpenAI:
			if len(pc.Keys) == 0 {
				continue // dormant: no keys yet
			}
			p = provider.NewOpenAI(pc.Name, pc.BaseURL, pc.Keys, pc.Models)
		case config.TypeGemini:
			hasConn := oauthStore != nil && oauthStore.HasConnection(pc.Name)
			switch {
			case len(pc.Keys) == 0 && !hasConn:
				continue // dormant: no keys, no connection
			case hasConn:
				gp := provider.NewGeminiOAuth(pc.Name, pc.BaseURL, provider.GeminiOAuthKeyFunc(oauthStore, pc.Keys))
				gp.SetDisabled(oauthStore.Disabled(pc.Name))
				p = gp
			default:
				p = provider.NewGemini(pc.Name, pc.BaseURL, pc.Keys, pc.Models)
			}
		case config.TypeGroq:
			if len(pc.Keys) == 0 {
				continue // dormant: no keys yet
			}
			p = provider.NewGroq(pc.Name, pc.BaseURL, pc.Keys, pc.Models)
		case config.TypeAnthropic:
			if len(pc.Keys) == 0 {
				continue // dormant: no keys yet
			}
			p = provider.NewAnthropic(pc.Name, pc.BaseURL, pc.Keys, pc.Models)
		case config.TypeClaudeCode:
			if oauthStore == nil || !oauthStore.HasConnection(pc.Name) {
				continue // no connection yet: nothing to serve
			}
			store := oauthStore
			p = provider.NewClaudeCode(pc.Name, pc.BaseURL, func(ctx context.Context) (string, error) {
				return store.AccessToken(ctx, pc.Name)
			}, oauthStore.Disabled(pc.Name))
		default:
			return nil, fmt.Errorf("provider %q: unknown type %q", pc.Name, pc.Type)
		}
		providers = append(providers, p)
	}
	return providers, nil
}
