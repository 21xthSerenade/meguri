package memory

import (
	"context"
	"fmt"
	"strconv"

	"github.com/21xthSerenade/meguri/internal/db"
)

// Settings are the memory slice's persisted options (db settings
// keys memory.*). Defaults: enabled=true, budget 800 tokens,
// keeper LLM off, model "auto", keeper schedule daily.
type Settings struct {
	Enabled             bool   `json:"enabled"`
	ContextBudgetTokens int    `json:"context_budget_tokens"`
	KeeperLLMEnabled    bool   `json:"keeper_llm_enabled"`
	KeeperModel         string `json:"keeper_model"`
	// KeeperSchedule is how often the keeper runs automatically:
	// "daily" or "weekly" (mockup: Harian/Mingguan). Default daily.
	KeeperSchedule string `json:"keeper_schedule"`
}

// DefaultSettings returns the defaults used when no keys are stored.
func DefaultSettings() Settings {
	return Settings{
		Enabled:             true,
		ContextBudgetTokens: DefaultContextBudgetTokens,
		KeeperLLMEnabled:    false,
		KeeperModel:         "auto",
		KeeperSchedule:      "daily",
	}
}

// ValidKeeperSchedules is the closed set for KeeperSchedule.
var ValidKeeperSchedules = []string{"daily", "weekly"}

// ValidKeeperSchedule reports whether s is a keeper schedule.
func ValidKeeperSchedule(s string) bool {
	for _, v := range ValidKeeperSchedules {
		if v == s {
			return true
		}
	}
	return false
}

const (
	settingEnabled   = "memory.enabled"
	settingBudget    = "memory.context_budget_tokens"
	settingKeeperLLM = "memory.keeper_llm_enabled"
	settingKeeperMod = "memory.keeper_model"
	settingKeeperSch = "memory.keeper_schedule"
)

// Service is the memory slice's facade: store + context builder +
// keeper + settings. The API server holds one of these.
type Service struct {
	Store   *Store
	Keeper  *Keeper
	Builder *ContextBuilder
	db      *db.DB
	// KeeperChatFuncProvider, when set by the server wiring
	// (serve3), builds the keeper LLM's ChatFunc for the current
	// settings: the connected chat model for KeeperModel, or nil
	// when no account/model can serve it. ApplyKeeperLLMSettings
	// calls it whenever settings change, so toggling the LLM keeper
	// on (or changing its model) takes effect without a restart
	// (C6). Nil means the LLM keeper can never be wired (tests,
	// or a server without a chat engine).
	KeeperChatFuncProvider func(ctx context.Context, st Settings) ChatFunc
	// LLMExtract, when set by the server wiring (serve3), extracts
	// candidate facts from a chat turn with the connected chat
	// model. Nil means extraction is rules-only. See extract.go for
	// the fallback and its honest limits (C5).
	LLMExtract func(ctx context.Context, userText, assistantText string) ([]Memory, error)
}

// NewService builds a Service over database.
func NewService(database *db.DB) *Service {
	store := NewStore(database)
	return &Service{
		Store:   store,
		Keeper:  NewKeeper(store),
		Builder: NewContextBuilder(store, DefaultContextBudgetTokens),
		db:      database,
	}
}

// SetChatFunc wires the keeper LLM's single-call function. Pass nil
// to disable LLM keeper mode again.
func (s *Service) SetChatFunc(fn ChatFunc) { s.Keeper.ChatFunc = fn }

// ApplyKeeperLLMSettings (re)wires the keeper LLM from the
// persisted settings: enabled + a provider means ChatFunc is built
// fresh (so a model change applies at once); disabled, or no
// provider, means ChatFunc is nil and LLM keeper runs fail honestly
// until an account is connected. Call it at startup and after every
// settings save (C6).
func (s *Service) ApplyKeeperLLMSettings(ctx context.Context) error {
	st, err := s.Settings(ctx)
	if err != nil {
		return err
	}
	if !st.KeeperLLMEnabled || s.KeeperChatFuncProvider == nil {
		s.Keeper.ChatFunc = nil
		return nil
	}
	s.Keeper.ChatFunc = s.KeeperChatFuncProvider(ctx, st)
	return nil
}

// KeeperLastRun returns the newest recorded keeper run, or
// found=false when the keeper has never run. The scheduler and the
// settings API use it as the "last run" timestamp (C4).
func (s *Service) KeeperLastRun(ctx context.Context) (KeeperRun, bool, error) {
	runs, err := s.Store.ListKeeperRuns(ctx, 1)
	if err != nil {
		return KeeperRun{}, false, err
	}
	if len(runs) == 0 {
		return KeeperRun{}, false, nil
	}
	return runs[0], true, nil
}

// Settings returns the persisted settings, falling back to defaults
// for keys that were never stored.
func (s *Service) Settings(ctx context.Context) (Settings, error) {
	out := DefaultSettings()
	if v, found, err := s.db.GetSetting(ctx, settingEnabled); err != nil {
		return out, err
	} else if found {
		out.Enabled = v != "0" && v != "false"
	}
	if v, found, err := s.db.GetSetting(ctx, settingBudget); err != nil {
		return out, err
	} else if found {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			out.ContextBudgetTokens = n
		}
	}
	if v, found, err := s.db.GetSetting(ctx, settingKeeperLLM); err != nil {
		return out, err
	} else if found {
		out.KeeperLLMEnabled = v == "1" || v == "true"
	}
	if v, found, err := s.db.GetSetting(ctx, settingKeeperMod); err != nil {
		return out, err
	} else if found && v != "" {
		out.KeeperModel = v
	}
	if v, found, err := s.db.GetSetting(ctx, settingKeeperSch); err != nil {
		return out, err
	} else if found && ValidKeeperSchedule(v) {
		out.KeeperSchedule = v
	}
	return out, nil
}

// SaveSettings persists all five settings keys.
func (s *Service) SaveSettings(ctx context.Context, st Settings) error {
	if st.ContextBudgetTokens <= 0 {
		st.ContextBudgetTokens = DefaultContextBudgetTokens
	}
	if st.KeeperModel == "" {
		st.KeeperModel = "auto"
	}
	if !ValidKeeperSchedule(st.KeeperSchedule) {
		st.KeeperSchedule = "daily"
	}
	boolStr := func(b bool) string {
		if b {
			return "1"
		}
		return "0"
	}
	if err := s.db.SetSetting(ctx, settingEnabled, boolStr(st.Enabled)); err != nil {
		return fmt.Errorf("memory: save setting %s: %w", settingEnabled, err)
	}
	if err := s.db.SetSetting(ctx, settingBudget, strconv.Itoa(st.ContextBudgetTokens)); err != nil {
		return fmt.Errorf("memory: save setting %s: %w", settingBudget, err)
	}
	if err := s.db.SetSetting(ctx, settingKeeperLLM, boolStr(st.KeeperLLMEnabled)); err != nil {
		return fmt.Errorf("memory: save setting %s: %w", settingKeeperLLM, err)
	}
	if err := s.db.SetSetting(ctx, settingKeeperMod, st.KeeperModel); err != nil {
		return fmt.Errorf("memory: save setting %s: %w", settingKeeperMod, err)
	}
	if err := s.db.SetSetting(ctx, settingKeeperSch, st.KeeperSchedule); err != nil {
		return fmt.Errorf("memory: save setting %s: %w", settingKeeperSch, err)
	}
	s.Builder.BudgetTokens = st.ContextBudgetTokens
	return nil
}

// ContextBlock retrieves the formatted context block for query when
// memory is enabled, or "" when it is disabled or nothing matches.
// The budget comes from persisted settings.
func (s *Service) ContextBlock(ctx context.Context, query string) (string, error) {
	st, err := s.Settings(ctx)
	if err != nil {
		return "", err
	}
	if !st.Enabled {
		return "", nil
	}
	builder := NewContextBuilder(s.Store, st.ContextBudgetTokens)
	block, _, err := builder.Retrieve(ctx, query)
	return block, err
}
