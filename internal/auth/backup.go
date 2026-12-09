package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/21xthSerenade/meguri/internal/crypto"
	"github.com/21xthSerenade/meguri/internal/db"
)

// SnapshotFormat is the version stamp inside every backup snapshot.
// A future format bumps this and the importer rejects (or migrates)
// anything older.
const SnapshotFormat = "meguri-backup-v1"

// BackupMaxChatBytes is the per-chat size guard for snapshots: a
// chat whose messages total more than this is skipped (listed in
// SkippedChats) instead of failing the backup. Attachment files
// themselves never travel in a snapshot — only the chat/message
// rows; a restored message keeps its attachment ids, the files stay
// on the device that uploaded them.
const BackupMaxChatBytes = 1 << 20

// Snapshot is everything a backup carries. Secrets (API keys, OAuth
// tokens, the seed phrase) are stored encrypted under the BACKUP key
// (password-derived for a file backup, pair-code-derived for a sync
// snapshot), never under the device key and never in plaintext. The
// password hash travels as-is: it is a hash, and the new device needs
// it so the same password keeps working there.
type Snapshot struct {
	Format     string             `json:"format"`
	ExportedAt time.Time          `json:"exported_at"`
	User       SnapshotUser       `json:"user"`
	Providers  []db.Provider      `json:"providers"`
	Accounts   []SnapshotAccount  `json:"accounts"`
	Tokens     []SnapshotToken    `json:"tokens"`
	Settings   []db.Setting       `json:"settings"`
	Budgets    []db.Budget        `json:"budgets"`
	Memories   []db.MemoryRow     `json:"memories"`
	Quotas     []db.QuotaSnapshot `json:"quotas"`
	// Usage is the usage_events log for the last 90 days (Gap 6):
	// the history the daily counters are computed from.
	Usage []SnapshotUsageEvent `json:"usage_events"`
	// Chats carries chats + messages (Gap 6), so a pair snapshot
	// moves chats too — the old "chats do not move in a pair
	// snapshot, only in file backups" gap is closed. Client is
	// still the browser-side half only (file export).
	Chats        []SnapshotChat `json:"chats"`
	SkippedChats []string       `json:"skipped_chats,omitempty"`
	// Client is the browser-side half (offline draft chats from
	// localStorage, UI prefs). The server never reads it; the UI
	// restores it on import. A sync snapshot from RedeemPair has
	// Client=nil: the browser-side half is not part of a pair sync
	// (server chats move in Chats above instead).
	Client json.RawMessage `json:"client,omitempty"`
}

// SnapshotUsageEvent is one usage_events row in a snapshot.
type SnapshotUsageEvent struct {
	AccountID        string `json:"account_id"`
	ProviderID       string `json:"provider_id"`
	Model            string `json:"model"`
	PromptTokens     int    `json:"prompt_tokens"`
	CompletionTokens int    `json:"completion_tokens"`
	TotalTokens      int    `json:"total_tokens"`
	LatencyMs        int64  `json:"latency_ms"`
	Success          bool   `json:"success"`
	Error            string `json:"error"`
	CreatedAt        string `json:"created_at"`
}

// SnapshotChat is one chat with its messages in a snapshot.
type SnapshotChat struct {
	ID        string            `json:"id"`
	Title     string            `json:"title"`
	Folder    string            `json:"folder"`
	Model     string            `json:"model"`
	AgentMode string            `json:"agent_mode"`
	Incognito bool              `json:"incognito"`
	CreatedAt string            `json:"created_at"`
	UpdatedAt string            `json:"updated_at"`
	Messages  []SnapshotMessage `json:"messages"`
}

// SnapshotMessage is one messages row in a snapshot.
type SnapshotMessage struct {
	ID          string   `json:"id"`
	ChatID      string   `json:"chat_id"`
	Role        string   `json:"role"`
	Content     string   `json:"content"`
	Provider    string   `json:"provider"`
	AccountID   string   `json:"account_id"`
	Model       string   `json:"model"`
	Attachments []string `json:"attachments"`
	Pinned      bool     `json:"pinned"`
	CreatedAt   string   `json:"created_at"`
}

// SnapshotUser is the local account inside a snapshot.
type SnapshotUser struct {
	ID                  string `json:"id"`
	Name                string `json:"name"`
	Email               string `json:"email"`
	PasswordHash        string `json:"password_hash"`
	SeedPhraseEncrypted string `json:"seed_phrase_encrypted"` // base64, backup-key encrypted
	CreatedAt           string `json:"created_at"`
}

// SnapshotAccount is one provider account; the API key is base64 of
// the backup-key-encrypted key, "" when the account uses OAuth.
type SnapshotAccount struct {
	ID              string `json:"id"`
	ProviderID      string `json:"provider_id"`
	Name            string `json:"name"`
	Email           string `json:"email"`
	Nickname        string `json:"nickname"`
	AuthKind        string `json:"auth_kind"`
	APIKeyEncrypted string `json:"api_key_encrypted"`
	Enabled         bool   `json:"enabled"`
	RoundRobinOrder int    `json:"round_robin_order"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
}

// SnapshotToken is one OAuth token pair, both tokens base64 of
// backup-key-encrypted values.
type SnapshotToken struct {
	AccountID             string `json:"account_id"`
	ProviderID            string `json:"provider_id"`
	AccessTokenEncrypted  string `json:"access_token_encrypted"`
	RefreshTokenEncrypted string `json:"refresh_token_encrypted"`
	ExpiresAt             string `json:"expires_at"`
	TokenType             string `json:"token_type"`
	Scope                 string `json:"scope"`
}

// BackupFile is the downloadable file: the snapshot encrypted with a
// password-derived key, plus the salt that key was derived from.
type BackupFile struct {
	Format string `json:"format"` // meguri-backup-file-v1
	Salt   string `json:"salt"`   // base64, 16 random bytes
	Data   string `json:"data"`   // base64 nonce||ciphertext of the Snapshot JSON
}

// reencrypt moves one secret from the device key to the backup key
// (export) — or the reverse on import. Empty input stays empty.
func (s *Service) reencryptForBackup(backupKey, deviceCiphertext []byte) (string, error) {
	if len(deviceCiphertext) == 0 {
		return "", nil
	}
	plain, err := crypto.Decrypt(s.deviceKey, deviceCiphertext)
	if err != nil {
		return "", fmt.Errorf("auth: decrypt secret for backup: %w", err)
	}
	enc, err := crypto.Encrypt(backupKey, plain)
	if err != nil {
		return "", fmt.Errorf("auth: encrypt secret for backup: %w", err)
	}
	return base64.StdEncoding.EncodeToString(enc), nil
}

func (s *Service) reencryptFromBackup(backupKey []byte, b64 string) ([]byte, error) {
	if b64 == "" {
		return nil, nil
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, fmt.Errorf("auth: backup secret is not base64: %w", err)
	}
	plain, err := crypto.Decrypt(backupKey, raw)
	if err != nil {
		return nil, fmt.Errorf("auth: decrypt backup secret: %w", err)
	}
	enc, err := crypto.Encrypt(s.deviceKey, plain)
	if err != nil {
		return nil, fmt.Errorf("auth: encrypt secret for this device: %w", err)
	}
	return enc, nil
}

// buildSnapshotBytes gathers the device's rows into a Snapshot and
// encrypts it under backupKey, returning base64 nonce||ciphertext.
// client is embedded as-is (file export only).
func (s *Service) buildSnapshotBytes(ctx context.Context, user db.LocalUser, backupKey []byte, client json.RawMessage) (string, error) {
	seedB64, err := s.reencryptForBackup(backupKey, user.SeedPhraseEncrypted)
	if err != nil {
		return "", err
	}
	snap := Snapshot{
		Format:     SnapshotFormat,
		ExportedAt: time.Now().UTC(),
		User: SnapshotUser{
			ID:                  user.ID,
			Name:                user.Name,
			Email:               user.Email,
			PasswordHash:        user.PasswordHash,
			SeedPhraseEncrypted: seedB64,
			CreatedAt:           user.CreatedAt.Format(time.RFC3339),
		},
		Client: client,
	}
	providers, err := s.db.ListProviders(ctx)
	if err != nil {
		return "", err
	}
	snap.Providers = providers
	accounts, err := s.db.ListAllAccounts(ctx)
	if err != nil {
		return "", err
	}
	for _, a := range accounts {
		keyB64, err := s.reencryptForBackup(backupKey, a.APIKeyEncrypted)
		if err != nil {
			return "", err
		}
		snap.Accounts = append(snap.Accounts, SnapshotAccount{
			ID: a.ID, ProviderID: a.ProviderID, Name: a.Name, Email: a.Email,
			Nickname: a.Nickname, AuthKind: a.AuthKind, APIKeyEncrypted: keyB64,
			Enabled: a.Enabled, RoundRobinOrder: a.RoundRobinOrder,
			CreatedAt: a.CreatedAt.Format(time.RFC3339), UpdatedAt: a.UpdatedAt.Format(time.RFC3339),
		})
	}
	tokens, err := s.db.ListAllOAuthTokens(ctx)
	if err != nil {
		return "", err
	}
	for _, t := range tokens {
		accB64, err := s.reencryptForBackup(backupKey, t.AccessTokenEncrypted)
		if err != nil {
			return "", err
		}
		refB64, err := s.reencryptForBackup(backupKey, t.RefreshTokenEncrypted)
		if err != nil {
			return "", err
		}
		expires := ""
		if !t.ExpiresAt.IsZero() {
			expires = t.ExpiresAt.Format(time.RFC3339)
		}
		snap.Tokens = append(snap.Tokens, SnapshotToken{
			AccountID: t.AccountID, ProviderID: t.ProviderID,
			AccessTokenEncrypted: accB64, RefreshTokenEncrypted: refB64,
			ExpiresAt: expires, TokenType: t.TokenType, Scope: t.Scope,
		})
	}
	settings, err := s.db.ListAllSettings(ctx)
	if err != nil {
		return "", err
	}
	snap.Settings = settings
	budgets, err := s.db.ListBudgets(ctx)
	if err != nil {
		return "", err
	}
	snap.Budgets = budgets
	memories, err := s.db.ListMemoryRows(ctx)
	if err != nil {
		return "", err
	}
	snap.Memories = memories
	quotas, err := s.db.ListQuotaSnapshots(ctx)
	if err != nil {
		return "", err
	}
	snap.Quotas = quotas
	// usage_events, last 90 days: the log is unbounded, so the
	// snapshot caps it by time instead of skipping it entirely.
	usage, err := s.db.UsageSince(ctx, "", time.Now().AddDate(0, 0, -90))
	if err != nil {
		return "", err
	}
	for _, u := range usage {
		created := ""
		if !u.CreatedAt.IsZero() {
			created = u.CreatedAt.Format(time.RFC3339)
		}
		snap.Usage = append(snap.Usage, SnapshotUsageEvent{
			AccountID: u.AccountID, ProviderID: u.ProviderID, Model: u.Model,
			PromptTokens: u.PromptTokens, CompletionTokens: u.CompletionTokens,
			TotalTokens: u.TotalTokens, LatencyMs: u.LatencyMs,
			Success: u.Success, Error: u.Error, CreatedAt: created,
		})
	}
	// Chats + messages, with a per-chat size guard: a chat over the
	// guard is skipped and listed, never fails the backup.
	chats, err := s.db.ListChats(ctx)
	if err != nil {
		return "", err
	}
	for _, c := range chats {
		msgs, err := s.db.ListMessages(ctx, c.ID)
		if err != nil {
			return "", err
		}
		size := 0
		for _, m := range msgs {
			size += len(m.Content)
		}
		if size > BackupMaxChatBytes {
			snap.SkippedChats = append(snap.SkippedChats, c.ID)
			continue
		}
		sc := SnapshotChat{
			ID: c.ID, Title: c.Title, Folder: c.Folder, Model: c.Model,
			AgentMode: c.AgentMode, Incognito: c.Incognito,
			CreatedAt: c.CreatedAt.Format(time.RFC3339), UpdatedAt: c.UpdatedAt.Format(time.RFC3339),
		}
		for _, m := range msgs {
			sc.Messages = append(sc.Messages, SnapshotMessage{
				ID: m.ID, ChatID: m.ChatID, Role: m.Role, Content: m.Content,
				Provider: m.Provider, AccountID: m.AccountID, Model: m.Model,
				Attachments: m.Attachments, Pinned: m.Pinned,
				CreatedAt: m.CreatedAt.Format(time.RFC3339),
			})
		}
		snap.Chats = append(snap.Chats, sc)
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		return "", fmt.Errorf("auth: marshal snapshot: %w", err)
	}
	enc, err := crypto.Encrypt(backupKey, raw)
	if err != nil {
		return "", fmt.Errorf("auth: encrypt snapshot: %w", err)
	}
	return base64.StdEncoding.EncodeToString(enc), nil
}

// buildSnapshot is the pair-sync variant: same snapshot, key derived
// from the pairing code, no browser-side client data.
func (s *Service) buildSnapshot(ctx context.Context, user db.LocalUser, backupKey []byte, client json.RawMessage) (string, error) {
	return s.buildSnapshotBytes(ctx, user, backupKey, client)
}

// ExportBackup builds the encrypted backup file for the signed-in
// user. The key is PBKDF2(password, fresh salt); the password is the
// only thing that opens the file again, so losing it loses the backup.
// client is the browser-side half (chats, prefs) the UI supplies.
func (s *Service) ExportBackup(ctx context.Context, token, password string, client json.RawMessage) (BackupFile, error) {
	user, err := s.userForSession(ctx, token)
	if err != nil {
		return BackupFile{}, err
	}
	if err := validPassword(password); err != nil {
		return BackupFile{}, errors.New("auth: backup password must be at least 8 characters")
	}
	salt, err := crypto.GenerateSalt(16)
	if err != nil {
		return BackupFile{}, fmt.Errorf("auth: backup salt: %w", err)
	}
	key, err := crypto.DeriveKey([]byte(password), salt, crypto.DefaultIterations)
	if err != nil {
		return BackupFile{}, fmt.Errorf("auth: derive backup key: %w", err)
	}
	data, err := s.buildSnapshotBytes(ctx, user, key, client)
	if err != nil {
		return BackupFile{}, err
	}
	_ = s.db.SetSetting(ctx, "auth:last_backup_at", time.Now().UTC().Format(time.RFC3339))
	return BackupFile{
		Format: "meguri-backup-file-v1",
		Salt:   base64.StdEncoding.EncodeToString(salt),
		Data:   data,
	}, nil
}

// DecryptBackupFile opens a backup file with its password and returns
// the plaintext snapshot plus the derived key (needed to re-encrypt
// the snapshot's secrets for this device on import).
func (s *Service) DecryptBackupFile(file BackupFile, password string) (Snapshot, []byte, error) {
	if file.Format != "meguri-backup-file-v1" {
		return Snapshot{}, nil, errors.New("auth: not a Meguri backup file")
	}
	salt, err := base64.StdEncoding.DecodeString(file.Salt)
	if err != nil {
		return Snapshot{}, nil, errors.New("auth: backup file has a bad salt")
	}
	key, err := crypto.DeriveKey([]byte(password), salt, crypto.DefaultIterations)
	if err != nil {
		return Snapshot{}, nil, fmt.Errorf("auth: derive backup key: %w", err)
	}
	snap, err := s.decryptSnapshot(file.Data, key)
	if err != nil {
		return Snapshot{}, nil, err
	}
	return snap, key, nil
}

// DecryptPairSnapshot opens a redeem snapshot with the key derived
// from the pairing code (see pairKey). It also returns the key, so the
// handler can apply the snapshot without re-deriving it.
func (s *Service) DecryptPairSnapshot(data, code string) (Snapshot, []byte, error) {
	key := pairKey(code)
	snap, err := s.decryptSnapshot(data, key)
	if err != nil {
		return Snapshot{}, nil, err
	}
	return snap, key, nil
}

// DecryptSnapshot opens an encrypted snapshot blob with an explicit
// key (the import endpoint's snapshot+key form, where the browser
// derived the key from the pairing code with SHA-256).
func (s *Service) DecryptSnapshot(data string, key []byte) (Snapshot, error) {
	return s.decryptSnapshot(data, key)
}

func (s *Service) decryptSnapshot(data string, key []byte) (Snapshot, error) {
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return Snapshot{}, errors.New("auth: backup data is not base64")
	}
	plain, err := crypto.Decrypt(key, raw)
	if err != nil {
		return Snapshot{}, errors.New("auth: cannot open this backup — wrong password or code, or the file is damaged")
	}
	var snap Snapshot
	if err := json.Unmarshal(plain, &snap); err != nil {
		return Snapshot{}, errors.New("auth: backup data is not a valid snapshot")
	}
	if snap.Format != SnapshotFormat {
		return Snapshot{}, fmt.Errorf("auth: unsupported backup format %q", snap.Format)
	}
	return snap, nil
}

// ApplyResult counts what a restore applied.
type ApplyResult struct {
	UserID    string          `json:"user_id"`
	Providers int             `json:"providers"`
	Accounts  int             `json:"accounts"`
	Tokens    int             `json:"tokens"`
	Settings  int             `json:"settings"`
	Budgets   int             `json:"budgets"`
	Memories  int             `json:"memories"`
	Quotas    int             `json:"quotas"`
	Usage     int             `json:"usage_events"`
	Chats     int             `json:"chats"`
	Messages  int             `json:"messages"`
	Client    json.RawMessage `json:"client,omitempty"`
}

// ApplySnapshot restores a decrypted snapshot into this device's
// SQLite. The backupKey is the key the snapshot's secrets are
// encrypted under (password-derived or pair-derived); secrets are
// re-encrypted with this device's device key on the way in. Restore
// is last-write-wins per row id; nothing is deleted.
//
// The account rule: when this device has no local account, the
// snapshot's account is created and the caller must start a session
// for it (the handler does). When an account already exists, the
// snapshot must belong to the same account id, otherwise it is
// rejected — one account never sees another account's data.
func (s *Service) ApplySnapshot(ctx context.Context, snap Snapshot, backupKey []byte) (ApplyResult, error) {
	if snap.Format != SnapshotFormat {
		return ApplyResult{}, fmt.Errorf("auth: unsupported backup format %q", snap.Format)
	}
	if snap.User.ID == "" || snap.User.Email == "" || snap.User.PasswordHash == "" {
		return ApplyResult{}, errors.New("auth: backup has no account")
	}
	res := ApplyResult{UserID: snap.User.ID, Client: snap.Client}
	users, err := s.db.ListLocalUsers(ctx)
	if err != nil {
		return ApplyResult{}, err
	}
	if len(users) == 0 {
		seed, err := s.reencryptFromBackup(backupKey, snap.User.SeedPhraseEncrypted)
		if err != nil {
			return ApplyResult{}, err
		}
		created, _ := time.Parse(time.RFC3339, snap.User.CreatedAt)
		if err := s.db.CreateLocalUser(ctx, db.LocalUser{
			ID: snap.User.ID, Name: snap.User.Name, Email: snap.User.Email,
			PasswordHash: snap.User.PasswordHash, SeedPhraseEncrypted: seed,
			CreatedAt: created,
		}); err != nil {
			return ApplyResult{}, fmt.Errorf("auth: restore account: %w", err)
		}
	} else if users[0].ID != snap.User.ID {
		return ApplyResult{}, errors.New("auth: this backup belongs to a different account — sign in to that account first, or restore it on a fresh device")
	}
	for _, p := range snap.Providers {
		if _, err := s.db.GetProvider(ctx, p.ID); err != nil {
			if err := s.db.CreateProvider(ctx, p); err != nil {
				return ApplyResult{}, fmt.Errorf("auth: restore provider %q: %w", p.ID, err)
			}
		} else if err := s.db.UpdateProvider(ctx, p); err != nil {
			return ApplyResult{}, fmt.Errorf("auth: restore provider %q: %w", p.ID, err)
		}
		res.Providers++
	}
	for _, a := range snap.Accounts {
		key, err := s.reencryptFromBackup(backupKey, a.APIKeyEncrypted)
		if err != nil {
			return ApplyResult{}, err
		}
		created, _ := time.Parse(time.RFC3339, a.CreatedAt)
		updated, _ := time.Parse(time.RFC3339, a.UpdatedAt)
		row := db.ProviderAccount{
			ID: a.ID, ProviderID: a.ProviderID, Name: a.Name, Email: a.Email,
			Nickname: a.Nickname, AuthKind: a.AuthKind, APIKeyEncrypted: key,
			Enabled: a.Enabled, RoundRobinOrder: a.RoundRobinOrder,
			CreatedAt: created, UpdatedAt: updated,
		}
		if _, err := s.db.GetAccount(ctx, a.ID); err != nil {
			if err := s.db.CreateAccount(ctx, row); err != nil {
				return ApplyResult{}, fmt.Errorf("auth: restore account %q: %w", a.ID, err)
			}
		} else if err := s.db.UpdateAccount(ctx, row); err != nil {
			return ApplyResult{}, fmt.Errorf("auth: restore account %q: %w", a.ID, err)
		}
		res.Accounts++
	}
	for _, t := range snap.Tokens {
		acc, err := s.reencryptFromBackup(backupKey, t.AccessTokenEncrypted)
		if err != nil {
			return ApplyResult{}, err
		}
		ref, err := s.reencryptFromBackup(backupKey, t.RefreshTokenEncrypted)
		if err != nil {
			return ApplyResult{}, err
		}
		expires, _ := time.Parse(time.RFC3339, t.ExpiresAt)
		if err := s.db.UpsertOAuthToken(ctx, db.OAuthToken{
			ID: t.AccountID, AccountID: t.AccountID, ProviderID: t.ProviderID,
			AccessTokenEncrypted: acc, RefreshTokenEncrypted: ref,
			ExpiresAt: expires, TokenType: t.TokenType, Scope: t.Scope,
		}); err != nil {
			return ApplyResult{}, fmt.Errorf("auth: restore token for %q: %w", t.AccountID, err)
		}
		res.Tokens++
	}
	for _, st := range snap.Settings {
		if err := s.db.SetSetting(ctx, st.Key, st.Value); err != nil {
			return ApplyResult{}, fmt.Errorf("auth: restore setting %q: %w", st.Key, err)
		}
		res.Settings++
	}
	for _, b := range snap.Budgets {
		if _, err := s.db.GetBudget(ctx, b.ID); err != nil {
			if err := s.db.CreateBudget(ctx, b); err != nil {
				return ApplyResult{}, fmt.Errorf("auth: restore budget %q: %w", b.ID, err)
			}
		} else if err := s.db.UpdateBudget(ctx, b); err != nil {
			return ApplyResult{}, fmt.Errorf("auth: restore budget %q: %w", b.ID, err)
		}
		res.Budgets++
	}
	for _, m := range snap.Memories {
		if err := s.db.UpsertMemoryRow(ctx, m); err != nil {
			return ApplyResult{}, fmt.Errorf("auth: restore memory %q: %w", m.ID, err)
		}
		res.Memories++
	}
	for _, q := range snap.Quotas {
		if err := s.db.UpsertQuotaSnapshot(ctx, q); err != nil {
			return ApplyResult{}, fmt.Errorf("auth: restore quota for %q: %w", q.AccountID, err)
		}
		res.Quotas++
	}
	for _, u := range snap.Usage {
		created, _ := time.Parse(time.RFC3339, u.CreatedAt)
		if err := s.db.RestoreUsageEvent(ctx, db.UsageEvent{
			AccountID: u.AccountID, ProviderID: u.ProviderID, Model: u.Model,
			PromptTokens: u.PromptTokens, CompletionTokens: u.CompletionTokens,
			TotalTokens: u.TotalTokens, LatencyMs: u.LatencyMs,
			Success: u.Success, Error: u.Error, CreatedAt: created,
		}); err != nil {
			return ApplyResult{}, fmt.Errorf("auth: restore usage event: %w", err)
		}
		res.Usage++
	}
	for _, sc := range snap.Chats {
		created, _ := time.Parse(time.RFC3339, sc.CreatedAt)
		updated, _ := time.Parse(time.RFC3339, sc.UpdatedAt)
		if err := s.db.RestoreChat(ctx, db.Chat{
			ID: sc.ID, Title: sc.Title, Folder: sc.Folder, Model: sc.Model,
			AgentMode: sc.AgentMode, Incognito: sc.Incognito,
			CreatedAt: created, UpdatedAt: updated,
		}); err != nil {
			return ApplyResult{}, fmt.Errorf("auth: restore chat %q: %w", sc.ID, err)
		}
		res.Chats++
		for _, sm := range sc.Messages {
			mcreated, _ := time.Parse(time.RFC3339, sm.CreatedAt)
			if err := s.db.RestoreMessage(ctx, db.ChatMessage{
				ID: sm.ID, ChatID: sm.ChatID, Role: sm.Role, Content: sm.Content,
				Provider: sm.Provider, AccountID: sm.AccountID, Model: sm.Model,
				Attachments: sm.Attachments, Pinned: sm.Pinned, CreatedAt: mcreated,
			}); err != nil {
				return ApplyResult{}, fmt.Errorf("auth: restore message %q: %w", sm.ID, err)
			}
			res.Messages++
		}
	}
	_ = s.db.SetSetting(ctx, "auth:last_restore_at", time.Now().UTC().Format(time.RFC3339))
	return res, nil
}

// LastBackupAt / LastRestoreAt read the timestamps the UI shows in
// Settings > Account & Sync ("last backup …", "last restore …").
func (s *Service) LastBackupAt(ctx context.Context) string {
	v, _, _ := s.db.GetSetting(ctx, "auth:last_backup_at")
	return v
}

// LastRestoreAt reads the last-restore timestamp.
func (s *Service) LastRestoreAt(ctx context.Context) string {
	v, _, _ := s.db.GetSetting(ctx, "auth:last_restore_at")
	return v
}
