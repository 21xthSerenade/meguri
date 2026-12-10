package main

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/21xthSerenade/meguri/internal/accounts"
	"github.com/21xthSerenade/meguri/internal/app"
	"github.com/21xthSerenade/meguri/internal/observability"
	"github.com/21xthSerenade/meguri/internal/pricing"
	"github.com/21xthSerenade/meguri/internal/quota"
	"github.com/21xthSerenade/meguri/internal/router"
)

// loadPersistedProviderSettings restores the provider settings the
// dashboard API persists in SQLite (B04/B05/B10/B12/B13) into the
// live Engine/Selector/Tracker/Pricing service on startup, so a
// restart never resets rotation mode, provider defaults, manual
// quota limits or manual prices.
func loadPersistedProviderSettings(ctx context.Context, a *app.App, engine *router.Engine, accts *accounts.Service, tracker *quota.Tracker, priceSvc *pricing.Service) {
	if a == nil || a.DB == nil || engine == nil || engine.Selector == nil {
		return
	}
	settings, err := a.DB.ListSettings(ctx, "")
	if err != nil {
		a.Logger.Warn("load persisted provider settings failed", observability.F("err", err))
		return
	}
	for key, raw := range settings {
		switch {
		case strings.HasPrefix(key, "rotation:"):
			providerID := strings.TrimPrefix(key, "rotation:")
			cfg, err := router.UnmarshalRRConfig(providerID, raw)
			if err != nil {
				a.Logger.Warn("bad stored rotation config", observability.F("provider", providerID), observability.F("err", err))
				continue
			}
			engine.Selector.SetRRConfig(cfg)
		case strings.HasPrefix(key, "default_model:"):
			providerID := strings.TrimPrefix(key, "default_model:")
			if engine.Selector.ProviderDefaults == nil {
				engine.Selector.ProviderDefaults = map[string]string{}
			}
			engine.Selector.ProviderDefaults[providerID] = raw
		case strings.HasPrefix(key, "price:manual:"):
			rest := strings.TrimPrefix(key, "price:manual:")
			parts := strings.SplitN(rest, ":", 2)
			if len(parts) != 2 {
				continue
			}
			var p pricing.Price
			if err := json.Unmarshal([]byte(raw), &p); err != nil {
				continue
			}
			priceSvc.SetManualPrice(parts[0], parts[1], p)
		}
	}
	// Manual quota limits live on the account rows (B12): apply them
	// to the tracker so bars/warnings work from the first request.
	for _, acct := range accts.All() {
		if acct.ManualQuotaLimit > 0 {
			var reset time.Time
			if acct.ManualQuotaReset != "" {
				reset, _ = time.Parse(time.RFC3339, acct.ManualQuotaReset)
			}
			tracker.SetLimit(acct.ID, acct.ProviderID, acct.ManualQuotaLimit, reset)
		}
	}
}

// runBackgroundSyncs does one best-effort background round (B15):
// model sync for every provider (including ones with no account),
// live price refresh, and live quota refresh where a provider
// exposes a quota endpoint. Failures are logged, never fatal.
//
// Log discipline (startup "mentok" fix, 2026-12-10): this used to log
// one JSON warning per failed provider, twice (once in the engine,
// once here) — 130 lines on a fresh start with no accounts, burying
// the "listening" line and looking like startup was stuck. Now a
// round logs exactly ONE summary line; per-provider failures are
// Debug-level only. Price refresh in the background covers API and
// manual sources only: human pricing pages can never yield a price,
// so GETting ~40 of them every startup only burned minutes and
// logged 404/403 warnings. A manual refresh still checks them.
func runBackgroundSyncs(a *app.App, engine *router.Engine, accts *accounts.Service, tracker *quota.Tracker) {
	syncCtx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	modelOK, modelFailed, modelSkipped, modelSaveFailed := 0, 0, 0, 0
	for providerID, res := range engine.SyncModels(syncCtx) {
		if res.Err != nil {
			modelFailed++
			a.Logger.Debug("model sync failed", observability.F("provider", providerID), observability.F("err", res.Err))
		} else if res.FromCache {
			modelSkipped++
		} else {
			modelOK++
		}
		if res.SaveErr != nil {
			modelSaveFailed++
			a.Logger.Warn("model sync list could not be saved", observability.F("provider", providerID), observability.F("err", res.SaveErr))
		}
	}
	priceUpdated, priceUnknown, priceFailed, priceSkipped := 0, 0, 0, 0
	for _, res := range engine.Pricing.RefreshAPIsOnly(syncCtx) {
		priceUpdated += res.Updated
		priceUnknown += res.Unknown
		priceSkipped += res.Skipped
		if res.Err != nil {
			priceFailed++
			a.Logger.Debug("price refresh failed", observability.F("provider", res.ProviderID), observability.F("err", res.Err))
		}
	}
	a.Logger.Info("background sync done",
		observability.F("models_live", modelOK), observability.F("models_cached", modelSkipped),
		observability.F("models_failed", modelFailed), observability.F("models_save_failed", modelSaveFailed),
		observability.F("prices_updated", priceUpdated), observability.F("prices_unknown", priceUnknown),
		observability.F("prices_failed", priceFailed), observability.F("prices_skipped", priceSkipped))
	refreshLiveQuotas(syncCtx, a, accts, tracker)
}

// refreshLiveQuotas attempts a live quota fetch per account (B12).
// Only token limits (Units "tokens") are applied to the tracker;
// credit balances (OpenRouter) and limit-unknown results are left
// alone, and manual limits are never overwritten by a failed fetch.
func refreshLiveQuotas(ctx context.Context, a *app.App, accts *accounts.Service, tracker *quota.Tracker) {
	for _, acct := range accts.All() {
		key, err := accts.APIKeyFor(ctx, acct.ID)
		if err != nil {
			continue
		}
		live, err := quota.FetchLive(ctx, acct.ProviderID, key, nil)
		if err != nil {
			continue
		}
		if live.Units != "tokens" || !live.LimitKnown {
			continue
		}
		tracker.SetLimit(acct.ID, acct.ProviderID, live.Limit, live.ResetAt)
	}
}
