package memory

import (
	"context"
	"fmt"
	"strconv"

	"github.com/21xthSerenade/meguri/internal/db"
)

// Settings are the memory slice's persisted options (db settings
// keys memory.*). Defaults: enabled=true, budget 800 tokens,
// keeper LLM off, model "auto".
type Settings struct {
	Enabled             bool   `json:"enabled"`
	ContextBudgetTokens int    `json:"context_budget_tokens"`
	KeeperLLMEnabled    bool   `json:"keeper_llm_enabled"`
	KeeperModel         string `json:"keeper_model"`
}

// DefaultSettings returns the defaults used when no keys are stored.
func DefaultSettings() Settings {
	return Settings{
		Enabled:             true,
		ContextBudgetTokens: DefaultContextBudgetTokens,
		KeeperLLMEnabled:    false,
		KeeperModel:         "auto",
	}
}

const (
	settingEnabled   = "memory.enabled"
	settingBudget    = "memory.context_budget_tokens"
	settingKeeperLLM = "memory.keeper_llm_enabled"
	settingKeeperMod = "memory.keeper_model"
)

// Service is the memory slice's facade: store + context builder +
// keeper + settings. The API server holds one of these.
type Service struct {
	Store   *Store
	Keeper  *Keeper
	Builder *ContextBuilder
	db      *db.DB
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
	return out, nil
}

// SaveSettings persists all four settings keys.
func (s *Service) SaveSettings(ctx context.Context, st Settings) error {
	if st.ContextBudgetTokens <= 0 {
		st.ContextBudgetTokens = DefaultContextBudgetTokens
	}
	if st.KeeperModel == "" {
		st.KeeperModel = "auto"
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
