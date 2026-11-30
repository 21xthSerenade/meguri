// Command meguri is the Meguri AI Router: one small local server that
// speaks the OpenAI chat-completions API and routes each request to the
// configured upstream providers, with key rotation and failover.
//
// Usage:
//
//	meguri -config meguri.yaml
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

	"github.com/21xthSerenade/meguri/internal/config"
	"github.com/21xthSerenade/meguri/internal/provider"
	"github.com/21xthSerenade/meguri/internal/router"
	"github.com/21xthSerenade/meguri/internal/server"
	"github.com/21xthSerenade/meguri/internal/store"
	"github.com/21xthSerenade/meguri/internal/ui"
)

// version is the Meguri release this binary belongs to.
const version = "0.1.0"

func main() {
	configPath := flag.String("config", "meguri.yaml", "path to the YAML config file")
	listen := flag.String("listen", "", "listen address, overrides the config file")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Printf("meguri %s\n", version)
		os.Exit(0)
	}

	log.SetFlags(0)
	log.Printf("meguri %s — lightweight, self-hosted AI router", version)

	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Fatalf("config: %v\n  copy configs/meguri.example.yaml to %s and fill in your keys", err, *configPath)
	}
	if strings.TrimSpace(*listen) != "" {
		cfg.Listen = *listen
	}

	st, err := store.New("data/meguri-state.json")
	if err != nil {
		log.Fatalf("store: %v", err)
	}

	rt, providers, err := buildRouter(cfg)
	if err != nil {
		log.Fatalf("router: %v", err)
	}
	rt.OnAttempt = func(a router.Attempt) { st.Record(a, 0) }

	// Discovery keeps auto-discovering providers' model lists fresh; it
	// runs in the background so a slow upstream never delays startup.
	discCtx, discCancel := context.WithCancel(context.Background())
	defer discCancel()
	startDiscovery(discCtx, cfg, providers)

	// srv is declared first so the reload closure can refer to it.
	var srv *server.Server
	srv = server.New(rt, st, cfg, *configPath, func(newCfg *config.Config) error {
		newRT, newProviders, err := buildRouter(newCfg)
		if err != nil {
			return err
		}
		newRT.OnAttempt = func(a router.Attempt) { st.Record(a, 0) }
		srv.SetRouter(newRT)
		srv.SetConfig(newCfg)
		// The old refresh loops keep pointing at the old providers, so
		// stop them and start fresh ones for the new config.
		discCancel()
		discCtx, discCancel = context.WithCancel(context.Background())
		startDiscovery(discCtx, newCfg, newProviders)
		return nil
	}, ui.FS)

	for _, p := range cfg.Providers {
		extra := ""
		if p.Discover {
			extra = " — auto-discovering models"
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
func buildRouter(cfg *config.Config) (*router.Router, []provider.Provider, error) {
	providers, err := buildProviders(cfg)
	if err != nil {
		return nil, nil, err
	}
	return router.New(providers, cfg.Router.Order, cfg.Router.Aliases), providers, nil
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
func buildProviders(cfg *config.Config) ([]provider.Provider, error) {
	providers := make([]provider.Provider, 0, len(cfg.Providers))
	for _, pc := range cfg.Providers {
		var p provider.Provider
		switch pc.Type {
		case config.TypeOpenAI:
			p = provider.NewOpenAI(pc.Name, pc.BaseURL, pc.Keys, pc.Models)
		case config.TypeGemini:
			p = provider.NewGemini(pc.Name, pc.BaseURL, pc.Keys, pc.Models)
		case config.TypeGroq:
			p = provider.NewGroq(pc.Name, pc.BaseURL, pc.Keys, pc.Models)
		case config.TypeAnthropic:
			p = provider.NewAnthropic(pc.Name, pc.BaseURL, pc.Keys, pc.Models)
		default:
			return nil, fmt.Errorf("provider %q: unknown type %q", pc.Name, pc.Type)
		}
		providers = append(providers, p)
	}
	return providers, nil
}
