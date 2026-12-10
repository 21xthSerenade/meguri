package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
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
// SkippedChats) instead of failing the backup.
const BackupMaxChatBytes = 1 << 20

// BackupAttachmentsMaxBytes is the TOTAL cap for attachment files in
// one snapshot (C25): 10 MB across all attachments. Files that do
// not fit — or whose file is missing on disk — are left out and
// listed in SkippedAttachments, never silently dropped: a restored
// message that still references one shows a "file not transferred"
// marker in the chat view instead of losing the attachment quietly.
const BackupAttachmentsMaxBytes = 10 << 20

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
	// Attachments carries the attachment FILES (C25), base64, up to
	// BackupAttachmentsMaxBytes in total. SkippedAttachments lists
	// the ids that did not travel (over the cap, or file missing on
	// disk): their messages still carry the id, and the chat view
	// marks them "file not transferred" instead of dropping them.
	Attachments        []SnapshotAttachment `json:"attachments,omitempty"`
	SkippedAttachments []string             `json:"skipped_attachments,omitempty"`
	// Client is the browser-side half (offline draft chats from
	// localStorage, UI prefs). The server never reads it; the UI
	// restores it on import. A sync snapshot from RedeemPair has
	// Client=nil: the browser-side half is not part of a pair sync
	// (server chats move in Chats above instead).
	Client json.RawMessage `json:"client,omitempty"`
	// SyncCredential is the long-lived sync grant for the new device
	// (C24). It is set ONLY on pair snapshots built by RedeemPair —
	// never on file exports or auto-backups, which must not hand out
	// a credential to whoever holds the file. The snapshot is
	// encrypted with the pair key, so only the device that typed
	// the code can read the grant inside it.
	SyncCredential *SyncCredentialGrant `json:"sync_credential,omitempty"`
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

// SnapshotAttachment is one attachment file inside a snapshot: the
// row metadata plus the file bytes, base64. TextExtract travels too,
// so a restored file never needs re-extraction.
type SnapshotAttachment struct {
	ID          string `json:"id"`
	ChatID      string `json:"chat_id"`
	MessageID   string `json:"message_id"`
	Filename    string `json:"filename"`
	MIME        string `json:"mime"`
	Size        int64  `json:"size"`
	Data        string `json:"data"` // base64 file bytes
	TextExtract string `json:"text_extract"`
	CreatedAt   string `json:"created_at"`
}

// SnapshotMessage is one messages row in a snapshot. Usage carries
// the real token counts + serving quota percent (A5); empty/zero in
// snapshots written before v0.3.1.
type SnapshotMessage struct {
	ID               string   `json:"id"`
	ChatID           string   `json:"chat_id"`
	Role             string   `json:"role"`
	Content          string   `json:"content"`
	Provider         string   `json:"provider"`
	AccountID        string   `json:"account_id"`
	Model            string   `json:"model"`
	Attachments      []string `json:"attachments"`
	Pinned           bool     `json:"pinned"`
	PromptTokens     int      `json:"prompt_tokens,omitempty"`
	CompletionTokens int      `json:"completion_tokens,omitempty"`
	TotalTokens      int      `json:"total_tokens,omitempty"`
	QuotaPercent     float64  `json:"quota_percent,omitempty"`
	CreatedAt        string   `json:"created_at"`
}

// SnapshotUser is the local account inside a snapshot.
type SnapshotUser struct {
	ID                  string `json:"id"`
	Name                string `json:"name"`
	Email               string `json:"email"`
	PasswordHash        string `json:"password_hash"`
	SeedPhraseEncrypted string `json:"seed_phrase_encrypted"` // base64, backup-key encrypted
	CreatedAt           string `json:"created_at"`
	// UpdatedAt is the last profile/password change (C24 delta LWW);
	// empty in snapshots written before v0.3.1, where it is ignored.
	UpdatedAt string `json:"updated_at,omitempty"`
}

// SnapshotAccount is one provider account; the API key is base64 of
// the backup-key-encrypted key, "" when the account uses OAuth.
// DefaultModel / ThinkingLevel / ManualQuota* travel too (C24): a
// delta that carried an account without them would wipe the peer's
// per-account defaults. They are empty/zero in snapshots written
// before v0.3.1, where the restore keeps today's behaviour (unset).
type SnapshotAccount struct {
	ID               string `json:"id"`
	ProviderID       string `json:"provider_id"`
	Name             string `json:"name"`
	Email            string `json:"email"`
	Nickname         string `json:"nickname"`
	AuthKind         string `json:"auth_kind"`
	APIKeyEncrypted  string `json:"api_key_encrypted"`
	Enabled          bool   `json:"enabled"`
	RoundRobinOrder  int    `json:"round_robin_order"`
	DefaultModel     string `json:"default_model,omitempty"`
	ThinkingLevel    string `json:"thinking_level,omitempty"`
	ManualQuotaLimit int64  `json:"manual_quota_limit,omitempty"`
	ManualQuotaReset string `json:"manual_quota_reset,omitempty"`
	CreatedAt        string `json:"created_at"`
	UpdatedAt        string `json:"updated_at"`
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
	// CreatedAt / UpdatedAt are the token row's clocks (C24 delta
	// LWW); empty in snapshots written before v0.3.1.
	CreatedAt string `json:"created_at,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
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
// client is embedded as-is (file export only). grant, when non-nil,
// is the C24 sync grant embedded for the new device (pair snapshots
// only — file exports and auto-backups pass nil).
func (s *Service) buildSnapshotBytes(ctx context.Context, user db.LocalUser, backupKey []byte, client json.RawMessage, grant *SyncCredentialGrant) (string, error) {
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
			UpdatedAt:           user.UpdatedAt.Format(time.RFC3339),
		},
		Client:         client,
		SyncCredential: grant,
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
			DefaultModel: a.DefaultModel, ThinkingLevel: a.ThinkingLevel,
			ManualQuotaLimit: a.ManualQuotaLimit, ManualQuotaReset: a.ManualQuotaReset,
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
			CreatedAt: t.CreatedAt.Format(time.RFC3339), UpdatedAt: t.UpdatedAt.Format(time.RFC3339),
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
	var includedChatIDs []string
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
		includedChatIDs = append(includedChatIDs, c.ID)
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
				PromptTokens: m.PromptTokens, CompletionTokens: m.CompletionTokens,
				TotalTokens: m.TotalTokens, QuotaPercent: m.QuotaPercent,
				CreatedAt: m.CreatedAt.Format(time.RFC3339),
			})
		}
		snap.Chats = append(snap.Chats, sc)
	}
	// Attachment files (C25), for the chats that made it into the
	// snapshot, up to BackupAttachmentsMaxBytes in total. A file
	// that is missing on disk or does not fit is listed in
	// SkippedAttachments — its message still references the id, so
	// the restore side can mark it "file not transferred".
	var attTotal int64
	for _, chatID := range includedChatIDs {
		atts, err := s.db.ListAttachments(ctx, chatID)
		if err != nil {
			return "", err
		}
		for _, a := range atts {
			raw, err := readAttachmentFile(a.Path)
			if err != nil {
				snap.SkippedAttachments = append(snap.SkippedAttachments, a.ID)
				continue
			}
			if attTotal+int64(len(raw)) > BackupAttachmentsMaxBytes {
				snap.SkippedAttachments = append(snap.SkippedAttachments, a.ID)
				continue
			}
			attTotal += int64(len(raw))
			created := ""
			if !a.CreatedAt.IsZero() {
				created = a.CreatedAt.Format(time.RFC3339)
			}
			snap.Attachments = append(snap.Attachments, SnapshotAttachment{
				ID: a.ID, ChatID: a.ChatID, MessageID: a.MessageID,
				Filename: a.Filename, MIME: a.MIME, Size: int64(len(raw)),
				Data:        base64.StdEncoding.EncodeToString(raw),
				TextExtract: a.TextExtract, CreatedAt: created,
			})
		}
	}
	return encryptSnapshotBytes(snap, backupKey)
}

// readAttachmentFile reads one attachment file, refusing an empty or
// relative path (a row must never pull an arbitrary file into a
// backup).
func readAttachmentFile(path string) ([]byte, error) {
	if strings.TrimSpace(path) == "" || !filepath.IsAbs(path) {
		return nil, fmt.Errorf("auth: attachment has no usable file path")
	}
	return os.ReadFile(path)
}

// encryptSnapshotBytes marshals a snapshot and encrypts it under key,
// returning base64 nonce||ciphertext — the same encoding
// buildSnapshotBytes / ExportBackup / re-encryption all share.
func encryptSnapshotBytes(snap Snapshot, key []byte) (string, error) {
	raw, err := json.Marshal(snap)
	if err != nil {
		return "", fmt.Errorf("auth: marshal snapshot: %w", err)
	}
	enc, err := crypto.Encrypt(key, raw)
	if err != nil {
		return "", fmt.Errorf("auth: encrypt snapshot: %w", err)
	}
	return base64.StdEncoding.EncodeToString(enc), nil
}

// buildSnapshot is the pair-sync variant: same snapshot, key derived
// from the pairing code, no browser-side client data. grant is the
// C24 sync credential issued for the new device at redeem time.
func (s *Service) buildSnapshot(ctx context.Context, user db.LocalUser, backupKey []byte, client json.RawMessage, grant *SyncCredentialGrant) (string, error) {
	return s.buildSnapshotBytes(ctx, user, backupKey, client, grant)
}

// ExportBackup builds the encrypted backup file for the signed-in
// user. The key is PBKDF2(password, fresh salt); the password is the
// only thing that opens the file again, so losing it loses the backup.
// client is the browser-side half (chats, prefs) the UI supplies.
//
// The file is ALSO written to <data>/backups/ (when this device has
// a data directory), so a password change can actually re-encrypt
// it (C19) and the debounced auto-backup (C24) has something to
// refresh. The derived key is remembered in memory only, so the
// auto-backup can run without asking for the password again.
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
	data, err := s.buildSnapshotBytes(ctx, user, key, client, nil)
	if err != nil {
		return BackupFile{}, err
	}
	s.setCachedBackupKey(key, salt)
	_ = s.db.SetSetting(ctx, "auth:last_backup_at", time.Now().UTC().Format(time.RFC3339))
	file := BackupFile{
		Format: "meguri-backup-file-v1",
		Salt:   base64.StdEncoding.EncodeToString(salt),
		Data:   data,
	}
	s.writeLocalBackupCopy(file)
	return file, nil
}

// writeLocalBackupCopy stores one exported backup file under
// <data>/backups/ (best effort: a failure here never fails the
// export itself — the caller still gets the file to download).
func (s *Service) writeLocalBackupCopy(file BackupFile) {
	dir := s.backupDir()
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	raw, err := json.Marshal(file)
	if err != nil {
		return
	}
	name := "meguri-backup-" + time.Now().UTC().Format("20060102-150405") + ".json"
	tmp := filepath.Join(dir, "."+name+".tmp")
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, filepath.Join(dir, name))
}

// LocalBackupInfo is one backup file found in <data>/backups/.
type LocalBackupInfo struct {
	Name       string    `json:"name"`
	Size       int64     `json:"size"`
	ModifiedAt time.Time `json:"modified_at"`
}

// ListLocalBackups lists the backup files kept in <data>/backups/,
// newest first. Empty (not an error) when the device has no data
// directory or no local copies yet.
func (s *Service) ListLocalBackups() ([]LocalBackupInfo, error) {
	out := []LocalBackupInfo{}
	dir := s.backupDir()
	if dir == "" {
		return out, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return nil, fmt.Errorf("auth: list local backups: %w", err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, LocalBackupInfo{Name: e.Name(), Size: info.Size(), ModifiedAt: info.ModTime().UTC()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ModifiedAt.After(out[j].ModifiedAt) })
	return out, nil
}

// ReencryptResult counts what a backup re-encryption run did.
type ReencryptResult struct {
	Files       int      `json:"files"`
	Reencrypted int      `json:"reencrypted"`
	Failed      int      `json:"failed"`
	FailedFiles []string `json:"failed_files,omitempty"`
}

// ReencryptLocalBackups rewrites every local backup file in
// <data>/backups/ under a new password-derived key (C19): each file
// is decrypted with oldPassword and re-encrypted with newPassword
// under a fresh salt, written atomically (temp file + rename) so a
// crash cannot leave a half-written backup. Files the old password
// does not open are left untouched and counted in Failed. When
// backup files exist but none could be opened, the old password is
// wrong and an error is returned; when there are no local files at
// all the result is empty and nil — there is simply nothing to
// re-encrypt, and the caller keeps the old-backups warning.
func (s *Service) ReencryptLocalBackups(ctx context.Context, oldPassword, newPassword string) (ReencryptResult, error) {
	var res ReencryptResult
	dir := s.backupDir()
	if dir == "" {
		return res, nil
	}
	if err := validPassword(newPassword); err != nil {
		return res, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return res, nil
		}
		return res, fmt.Errorf("auth: list local backups: %w", err)
	}
	var newKey, newSalt []byte
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		res.Files++
		path := filepath.Join(dir, e.Name())
		raw, err := os.ReadFile(path)
		if err != nil {
			res.Failed++
			res.FailedFiles = append(res.FailedFiles, e.Name())
			continue
		}
		var file BackupFile
		if err := json.Unmarshal(raw, &file); err != nil {
			res.Failed++
			res.FailedFiles = append(res.FailedFiles, e.Name())
			continue
		}
		snap, _, err := s.DecryptBackupFile(file, oldPassword)
		if err != nil {
			res.Failed++
			res.FailedFiles = append(res.FailedFiles, e.Name())
			continue
		}
		if newKey == nil {
			newSalt, err = crypto.GenerateSalt(16)
			if err != nil {
				return res, fmt.Errorf("auth: backup salt: %w", err)
			}
			newKey, err = crypto.DeriveKey([]byte(newPassword), newSalt, crypto.DefaultIterations)
			if err != nil {
				return res, fmt.Errorf("auth: derive backup key: %w", err)
			}
		}
		data, err := encryptSnapshotBytes(snap, newKey)
		if err != nil {
			res.Failed++
			res.FailedFiles = append(res.FailedFiles, e.Name())
			continue
		}
		out, err := json.Marshal(BackupFile{
			Format: "meguri-backup-file-v1",
			Salt:   base64.StdEncoding.EncodeToString(newSalt),
			Data:   data,
		})
		if err != nil {
			res.Failed++
			res.FailedFiles = append(res.FailedFiles, e.Name())
			continue
		}
		tmp := filepath.Join(dir, "."+e.Name()+".tmp")
		if err := os.WriteFile(tmp, out, 0o600); err != nil {
			res.Failed++
			res.FailedFiles = append(res.FailedFiles, e.Name())
			continue
		}
		if err := os.Rename(tmp, path); err != nil {
			_ = os.Remove(tmp)
			res.Failed++
			res.FailedFiles = append(res.FailedFiles, e.Name())
			continue
		}
		res.Reencrypted++
	}
	if res.Files > 0 && res.Reencrypted == 0 {
		return res, errors.New("auth: the old password does not open the stored backups — check the old password and try again")
	}
	if res.Reencrypted > 0 {
		// The rewritten files now open with the new password: the
		// remembered key must follow, or the auto-backup would keep
		// writing files under the old key.
		s.setCachedBackupKey(newKey, newSalt)
		_ = s.db.SetSetting(ctx, "auth:last_backup_at", time.Now().UTC().Format(time.RFC3339))
	}
	return res, nil
}

// ReencryptBackups is the endpoint-facing re-encryption (C19): the
// caller proves the new password is the CURRENT login password
// (so rewritten backups open with the password the user logs in
// with now), then every local backup file is re-encrypted from the
// old password to it. Use it after a seed recovery, where the old
// password was never supplied and ChangePassword could not
// re-encrypt anything.
func (s *Service) ReencryptBackups(ctx context.Context, token, oldPassword, newPassword string) (ReencryptResult, error) {
	user, err := s.userForSession(ctx, token)
	if err != nil {
		return ReencryptResult{}, err
	}
	if !VerifyPassword(newPassword, user.PasswordHash) {
		return ReencryptResult{}, ErrInvalidCredentials
	}
	return s.ReencryptLocalBackups(ctx, oldPassword, newPassword)
}

// DecryptBackupFile opens a backup file with its password and returns
// the plaintext snapshot plus the derived key (needed to re-encrypt
// the snapshot's secrets for this device on import). The key is also
// remembered in memory only, so the auto-backup (C24) can keep
// working after an import without asking for the password again.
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
	s.setCachedBackupKey(key, salt)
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
	UserID    string `json:"user_id"`
	Providers int    `json:"providers"`
	Accounts  int    `json:"accounts"`
	Tokens    int    `json:"tokens"`
	Settings  int    `json:"settings"`
	Budgets   int    `json:"budgets"`
	Memories  int    `json:"memories"`
	Quotas    int    `json:"quotas"`
	Usage     int    `json:"usage_events"`
	Chats     int    `json:"chats"`
	Messages  int    `json:"messages"`
	// Attachments counts the attachment files restored (C25);
	// SkippedAttachments lists attachment ids whose file did not
	// travel (over the snapshot cap, missing on the source device,
	// or unrestorable here) — their messages still reference the
	// id, and the chat view marks them "file not transferred".
	Attachments        int             `json:"attachments"`
	SkippedAttachments []string        `json:"skipped_attachments,omitempty"`
	Client             json.RawMessage `json:"client,omitempty"`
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
			DefaultModel: a.DefaultModel, ThinkingLevel: a.ThinkingLevel,
			ManualQuotaLimit: a.ManualQuotaLimit, ManualQuotaReset: a.ManualQuotaReset,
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
	// Chats + messages (C24 sync semantics): last-write-wins per
	// chat row, per-chat merge for messages. A chat row is replaced
	// only when the incoming copy is newer (updated_at); when the
	// local copy is newer or equal it is kept — but the messages
	// still merge either way (INSERT OR IGNORE by id), so a chat
	// that grew on both devices keeps both sides' messages instead
	// of losing one side.
	for _, sc := range snap.Chats {
		created, _ := time.Parse(time.RFC3339, sc.CreatedAt)
		updated, _ := time.Parse(time.RFC3339, sc.UpdatedAt)
		agentMode := sc.AgentMode
		if agentMode == "" {
			agentMode = "auto"
		}
		if existing, err := s.db.GetChat(ctx, sc.ID); err == nil {
			if updated.After(existing.UpdatedAt) {
				if err := s.db.UpdateChat(ctx, db.Chat{
					ID: sc.ID, Title: sc.Title, Folder: sc.Folder, Model: sc.Model,
					AgentMode: agentMode, Incognito: sc.Incognito,
				}); err != nil {
					return ApplyResult{}, fmt.Errorf("auth: restore chat %q: %w", sc.ID, err)
				}
			}
			// else: local row is newer — keep it, merge messages below.
		} else if err := s.db.RestoreChat(ctx, db.Chat{
			ID: sc.ID, Title: sc.Title, Folder: sc.Folder, Model: sc.Model,
			AgentMode: agentMode, Incognito: sc.Incognito,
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
				Attachments: sm.Attachments, Pinned: sm.Pinned,
				PromptTokens: sm.PromptTokens, CompletionTokens: sm.CompletionTokens,
				TotalTokens: sm.TotalTokens, QuotaPercent: sm.QuotaPercent, CreatedAt: mcreated,
			}); err != nil {
				return ApplyResult{}, fmt.Errorf("auth: restore message %q: %w", sm.ID, err)
			}
			res.Messages++
		}
	}
	// Attachment files (C25): write each snapshot attachment back
	// under <data>/attachments/<chat-id>/ and restore its row, so
	// the restored message's file actually opens. A file that
	// cannot be restored is listed in SkippedAttachments — the
	// message keeps the id, and the chat view marks it "file not
	// transferred" instead of dropping it silently. Attachments the
	// snapshot itself skipped (snap.SkippedAttachments) are carried
	// into the result the same way.
	seenSkipped := map[string]bool{}
	for _, sa := range snap.Attachments {
		if !s.restoreSnapshotAttachment(ctx, sa) {
			if !seenSkipped[sa.ID] {
				seenSkipped[sa.ID] = true
				res.SkippedAttachments = append(res.SkippedAttachments, sa.ID)
			}
		} else {
			res.Attachments++
		}
	}
	for _, id := range snap.SkippedAttachments {
		if !seenSkipped[id] {
			seenSkipped[id] = true
			res.SkippedAttachments = append(res.SkippedAttachments, id)
		}
	}
	_ = s.db.SetSetting(ctx, "auth:last_restore_at", time.Now().UTC().Format(time.RFC3339))
	return res, nil
}

// restoreSnapshotAttachment writes one snapshot attachment's file
// and row. It returns false when the file could not be restored
// (bad data, no attachment directory, unwritable disk); the caller
// lists the id as skipped and counts the success itself. A row that
// already exists is kept (INSERT OR IGNORE) — but only after the file
// is written, so the row never points at a file that is not there.
func (s *Service) restoreSnapshotAttachment(ctx context.Context, sa SnapshotAttachment) bool {
	raw, err := base64.StdEncoding.DecodeString(sa.Data)
	if err != nil || len(raw) == 0 {
		return false
	}
	dir := s.attachDir()
	if dir == "" {
		return false
	}
	chatDir := filepath.Join(dir, sa.ChatID)
	if err := os.MkdirAll(chatDir, 0o755); err != nil {
		return false
	}
	filename := sanitizeSnapshotFilename(sa.Filename)
	path := filepath.Join(chatDir, sa.ID+"-"+filename)
	if _, err := s.db.GetAttachment(ctx, sa.ID); err != nil {
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			return false
		}
	} else if _, err := os.Stat(path); err != nil {
		// Row exists but its file is gone (e.g. an earlier partial
		// restore): rewrite the file so the row is usable again.
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			return false
		}
	}
	created, _ := time.Parse(time.RFC3339, sa.CreatedAt)
	if err := s.db.RestoreAttachment(ctx, db.Attachment{
		ID: sa.ID, ChatID: sa.ChatID, MessageID: sa.MessageID,
		Filename: filename, MIME: sa.MIME, Size: int64(len(raw)),
		Path: path, TextExtract: sa.TextExtract, CreatedAt: created,
	}); err != nil {
		_ = os.Remove(path)
		return false
	}
	return true
}

// sanitizeSnapshotFilename strips directories and unsafe characters
// from a filename that arrived in a backup, so a crafted snapshot
// can never write outside its chat's attachment directory.
func sanitizeSnapshotFilename(name string) string {
	name = filepath.Base(name)
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" || out == "." || out == ".." {
		out = "file"
	}
	if len(out) > 100 {
		out = out[:100]
	}
	return out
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
