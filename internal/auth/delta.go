// Incremental sync between devices (C24).
//
// Pairing (6-digit code, single use, 5 minutes) only bootstraps trust.
// After a successful pairing the OLD device issues a long-lived sync
// credential for the NEW device, and from then on the two devices sync
// directly over the LAN with deltas — no central server, no re-pairing:
//
//   - Credential: 32 random bytes, issued once per paired device at
//     redeem time, embedded in the pair snapshot (encrypted with the
//     pair key, so only the device that typed the code ever sees it).
//     The old device stores it encrypted with its device key (never
//     plaintext); the new device stores it encrypted with its device
//     key. The secret doubles as the delta encryption key (AES-256-GCM,
//     same as the backup key), so deltas are confidential on the LAN
//     and a stolen database file alone opens nothing. The user can
//     revoke a credential at any time from the issuing device; the
//     holding device can forget it. There is no expiry: revocation is
//     the off switch, and the credential is per-device, so losing one
//     phone never exposes the other devices' credentials.
//   - Delta: rows changed since a watermark (updated_at for mutable
//     rows, created_at for append-only messages/attachments), encrypted
//     under the sync secret. The receiver applies last-write-wins per
//     row id and merges messages per chat id, exactly like a snapshot
//     restore, and never deletes local rows. Deletions do NOT propagate
//     (same as snapshot restore); usage_events do not travel either
//     (the quota snapshots that summarise them do).
//   - Watermarks: pull uses the peer's exported_at, push uses the
//     local build time, each pulled back by watermarkOverlap (2s).
//     Timestamps are second-precision RFC3339 and the two devices'
//     clocks can disagree by a second or two, so the overlap re-sends
//     a few rows instead of ever skipping one; re-sends are harmless
//     because apply is idempotent (LWW / insert-or-ignore).
//   - Direction: the paired (new) device initiates every sync — it
//     pulls the old device's delta, then pushes its own. One cycle
//     therefore moves data both ways even though only one side ever
//     dials out. The old device never initiates; to let it initiate
//     too, pair in the other direction as well (a second credential).
//   - Settings that never sync: anything under "auth:" (pair codes,
//     email config, sync metadata — per-device by nature), plus
//     "mitm:config" and "proxy:config" (per-device network/security
//     state: syncing them could silently start a MITM bridge or route
//     another device's traffic through this device's proxy).
package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/21xthSerenade/meguri/internal/crypto"
	"github.com/21xthSerenade/meguri/internal/db"
)

// DeltaFormat is the version stamp inside every sync delta.
const DeltaFormat = "meguri-sync-delta-v1"

// SyncCredentialHeader carries the sync credential on peer requests:
// "<credential-id>:<secret-hex>".
const SyncCredentialHeader = "X-Meguri-Sync-Token"

// ErrSyncCredential is an invalid or unknown sync credential. The
// message deliberately does not say which half failed.
var ErrSyncCredential = errors.New("auth: invalid sync credential — check the pairing on the other device, or pair again")

// ErrSyncCredentialRevoked is a credential the issuing device revoked.
var ErrSyncCredentialRevoked = errors.New("auth: this sync credential was revoked on the other device — pair again to sync")

// watermarkOverlap is how far back a sync watermark is pulled (see
// the package comment): overlap re-sends, it never skips.
const watermarkOverlap = 2 * time.Second

// SyncCredentialGrant is what the old device issues at pairing time:
// the credential id + the secret itself. It only ever travels inside
// the pair snapshot (encrypted with the pair key) and is never logged.
type SyncCredentialGrant struct {
	CredentialID string `json:"credential_id"`
	UserID       string `json:"user_id"`
	Secret       string `json:"secret"` // hex of 32 random bytes
	DeviceLabel  string `json:"device_label,omitempty"`
}

// IssueSyncCredential creates a long-lived credential for userID and
// returns the grant (id + secret) the new device must store. The
// secret is stored encrypted with this device's device key.
func (s *Service) IssueSyncCredential(ctx context.Context, userID, deviceLabel string) (SyncCredentialGrant, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return SyncCredentialGrant{}, fmt.Errorf("auth: sync credential random: %w", err)
	}
	id, err := randomHex(16)
	if err != nil {
		return SyncCredentialGrant{}, err
	}
	enc, err := crypto.Encrypt(s.deviceKey, secret)
	if err != nil {
		return SyncCredentialGrant{}, fmt.Errorf("auth: encrypt sync credential: %w", err)
	}
	if err := s.db.CreateSyncCredential(ctx, db.SyncCredential{
		ID: id, UserID: userID, DeviceLabel: deviceLabel, SecretEncrypted: enc,
	}); err != nil {
		return SyncCredentialGrant{}, err
	}
	return SyncCredentialGrant{
		CredentialID: id, UserID: userID,
		Secret: hex.EncodeToString(secret), DeviceLabel: deviceLabel,
	}, nil
}

// AuthenticateSyncCredential checks a peer request's credential header
// and returns the credential row + the raw secret (the delta key).
// A revoked credential is a distinct error so the caller can say so.
func (s *Service) AuthenticateSyncCredential(ctx context.Context, headerValue string) (db.SyncCredential, []byte, error) {
	id, secretHex, ok := strings.Cut(strings.TrimSpace(headerValue), ":")
	if !ok || id == "" || secretHex == "" {
		return db.SyncCredential{}, nil, ErrSyncCredential
	}
	secret, err := hex.DecodeString(secretHex)
	if err != nil || len(secret) != 32 {
		return db.SyncCredential{}, nil, ErrSyncCredential
	}
	cred, err := s.db.GetSyncCredential(ctx, id)
	if err != nil {
		return db.SyncCredential{}, nil, ErrSyncCredential
	}
	if !cred.RevokedAt.IsZero() {
		return db.SyncCredential{}, nil, ErrSyncCredentialRevoked
	}
	stored, err := crypto.Decrypt(s.deviceKey, cred.SecretEncrypted)
	if err != nil || len(stored) != 32 || subtle.ConstantTimeCompare(stored, secret) != 1 {
		return db.SyncCredential{}, nil, ErrSyncCredential
	}
	_ = s.db.TouchSyncCredential(ctx, id)
	return cred, stored, nil
}

// IssuedCredential is the safe view of a credential this device
// issued: no secret, ever.
type IssuedCredential struct {
	ID          string `json:"id"`
	DeviceLabel string `json:"device_label"`
	CreatedAt   string `json:"created_at"`
	LastUsedAt  string `json:"last_used_at,omitempty"`
	Revoked     bool   `json:"revoked"`
}

// ListIssuedCredentials lists the credentials this device issued for
// the signed-in user, so Settings can show (and revoke) them.
func (s *Service) ListIssuedCredentials(ctx context.Context, userID string) ([]IssuedCredential, error) {
	rows, err := s.db.ListSyncCredentials(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := []IssuedCredential{}
	for _, c := range rows {
		out = append(out, IssuedCredential{
			ID: c.ID, DeviceLabel: c.DeviceLabel,
			CreatedAt:  c.CreatedAt.UTC().Format(time.RFC3339),
			LastUsedAt: formatSyncTime(c.LastUsedAt),
			Revoked:    !c.RevokedAt.IsZero(),
		})
	}
	return out, nil
}

// RevokeIssuedCredential revokes a credential this device issued.
// Only the owning user can revoke it; revoking stops every future
// pull/push with that credential immediately.
func (s *Service) RevokeIssuedCredential(ctx context.Context, userID, credentialID string) error {
	cred, err := s.db.GetSyncCredential(ctx, credentialID)
	if err != nil {
		return ErrSyncCredential
	}
	if cred.UserID != userID {
		return ErrSyncCredential
	}
	if err := s.db.RevokeSyncCredential(ctx, credentialID); err != nil {
		return err
	}
	return nil
}

func formatSyncTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// SyncPeerInfo is the safe view of a peer this device syncs with.
type SyncPeerInfo struct {
	CredentialID string `json:"credential_id"`
	Origin       string `json:"origin"`
	DeviceLabel  string `json:"device_label"`
	CreatedAt    string `json:"created_at"`
	LastPullAt   string `json:"last_pull_at,omitempty"`
	LastPushAt   string `json:"last_push_at,omitempty"`
	LastSyncAt   string `json:"last_sync_at,omitempty"`
	LastError    string `json:"last_error,omitempty"`
}

// StorePeer saves a sync grant received at pairing time, encrypted
// with this device's device key, together with the peer origin to
// call. The grant's user id must match this device's account (or be
// stored for a fresh device that is about to create it from the
// same snapshot import — the caller checks that separately).
func (s *Service) StorePeer(ctx context.Context, origin string, grant SyncCredentialGrant) error {
	secret, err := hex.DecodeString(grant.Secret)
	if err != nil || len(secret) != 32 {
		return errors.New("auth: sync grant has a bad secret")
	}
	enc, err := crypto.Encrypt(s.deviceKey, secret)
	if err != nil {
		return fmt.Errorf("auth: encrypt sync peer secret: %w", err)
	}
	return s.db.UpsertSyncPeer(ctx, db.SyncPeer{
		CredentialID: grant.CredentialID, UserID: grant.UserID, Origin: origin,
		DeviceLabel: grant.DeviceLabel, SecretEncrypted: enc,
	})
}

// ListPeers lists the peers this device syncs with (no secrets).
func (s *Service) ListPeers(ctx context.Context) ([]SyncPeerInfo, error) {
	rows, err := s.db.ListSyncPeers(ctx)
	if err != nil {
		return nil, err
	}
	out := []SyncPeerInfo{}
	for _, p := range rows {
		out = append(out, SyncPeerInfo{
			CredentialID: p.CredentialID, Origin: p.Origin, DeviceLabel: p.DeviceLabel,
			CreatedAt:  formatSyncTime(p.CreatedAt),
			LastPullAt: formatSyncTime(p.LastPullAt),
			LastPushAt: formatSyncTime(p.LastPushAt),
			LastSyncAt: formatSyncTime(p.LastSyncAt),
			LastError:  p.LastError,
		})
	}
	return out, nil
}

// ForgetPeer stops syncing with a peer: the local record (and its
// secret) is deleted. Forgetting is idempotent — forgetting a peer
// that is already gone succeeds. The credential on the other device
// stays valid until revoked there — forgetting only stops this device
// calling it.
func (s *Service) ForgetPeer(ctx context.Context, credentialID string) error {
	if err := s.db.DeleteSyncPeer(ctx, credentialID); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return nil
}

// peerSecret decrypts a peer's stored secret (the delta key + bearer).
func (s *Service) peerSecret(peer db.SyncPeer) ([]byte, error) {
	secret, err := crypto.Decrypt(s.deviceKey, peer.SecretEncrypted)
	if err != nil || len(secret) != 32 {
		return nil, errors.New("auth: cannot open the stored sync credential for this peer")
	}
	return secret, nil
}

// Delta is one incremental sync payload: every row changed since the
// caller's watermark. Secrets are re-encrypted under the sync key
// (like a snapshot under the backup key), never under the device key.
type Delta struct {
	Format     string             `json:"format"`
	ExportedAt time.Time          `json:"exported_at"`
	UserID     string             `json:"user_id"`
	User       *SnapshotUser      `json:"user,omitempty"`
	Providers  []db.Provider      `json:"providers"`
	Accounts   []SnapshotAccount  `json:"accounts"`
	Tokens     []SnapshotToken    `json:"tokens"`
	Settings   []db.SettingDelta  `json:"settings"`
	Budgets    []db.Budget        `json:"budgets"`
	Memories   []db.MemoryRow     `json:"memories"`
	Quotas     []db.QuotaSnapshot `json:"quotas"`
	Chats      []SnapshotChat     `json:"chats"`
	// SkippedChats / SkippedAttachments list rows that did not travel
	// (a chat whose new messages exceed the per-chat cap, an
	// attachment file missing or over the total cap): same semantics
	// as a snapshot, listed never silently dropped.
	SkippedChats       []string             `json:"skipped_chats,omitempty"`
	Attachments        []SnapshotAttachment `json:"attachments,omitempty"`
	SkippedAttachments []string             `json:"skipped_attachments,omitempty"`
}

// deltaExcludedSetting reports whether a settings key must never
// sync (see the package comment).
func deltaExcludedSetting(key string) bool {
	if strings.HasPrefix(key, "auth:") {
		return true
	}
	return key == "mitm:config" || key == "proxy:config"
}

// BuildDelta gathers every row changed since `since` and encrypts
// the delta under key, returning base64 nonce||ciphertext — the same
// envelope as a snapshot, so the peer decrypts it the same way — plus
// the export time stamped inside the delta, which the caller uses as
// the next watermark (never its own clock: the watermark must be the
// build's own time, or rows edited during the build could be missed).
func (s *Service) BuildDelta(ctx context.Context, since time.Time, key []byte) (string, time.Time, error) {
	user, err := s.firstUser(ctx)
	if err != nil {
		return "", time.Time{}, err
	}
	exportedAt := time.Now().UTC()
	d := Delta{Format: DeltaFormat, ExportedAt: exportedAt, UserID: user.ID}
	if since.IsZero() || user.UpdatedAt.After(since) {
		seedB64, err := s.reencryptForBackup(key, user.SeedPhraseEncrypted)
		if err != nil {
			return "", time.Time{}, err
		}
		d.User = &SnapshotUser{
			ID: user.ID, Name: user.Name, Email: user.Email,
			PasswordHash: user.PasswordHash, SeedPhraseEncrypted: seedB64,
			CreatedAt: user.CreatedAt.Format(time.RFC3339),
			UpdatedAt: user.UpdatedAt.Format(time.RFC3339),
		}
	}
	providers, err := s.db.ListProvidersSince(ctx, since)
	if err != nil {
		return "", time.Time{}, err
	}
	d.Providers = providers
	accounts, err := s.db.ListAccountsSince(ctx, since)
	if err != nil {
		return "", time.Time{}, err
	}
	for _, a := range accounts {
		keyB64, err := s.reencryptForBackup(key, a.APIKeyEncrypted)
		if err != nil {
			return "", time.Time{}, err
		}
		d.Accounts = append(d.Accounts, SnapshotAccount{
			ID: a.ID, ProviderID: a.ProviderID, Name: a.Name, Email: a.Email,
			Nickname: a.Nickname, AuthKind: a.AuthKind, APIKeyEncrypted: keyB64,
			Enabled: a.Enabled, RoundRobinOrder: a.RoundRobinOrder,
			DefaultModel: a.DefaultModel, ThinkingLevel: a.ThinkingLevel,
			ManualQuotaLimit: a.ManualQuotaLimit, ManualQuotaReset: a.ManualQuotaReset,
			CreatedAt: a.CreatedAt.Format(time.RFC3339), UpdatedAt: a.UpdatedAt.Format(time.RFC3339),
		})
	}
	tokens, err := s.db.ListTokensSince(ctx, since)
	if err != nil {
		return "", time.Time{}, err
	}
	for _, t := range tokens {
		accB64, err := s.reencryptForBackup(key, t.AccessTokenEncrypted)
		if err != nil {
			return "", time.Time{}, err
		}
		refB64, err := s.reencryptForBackup(key, t.RefreshTokenEncrypted)
		if err != nil {
			return "", time.Time{}, err
		}
		expires := ""
		if !t.ExpiresAt.IsZero() {
			expires = t.ExpiresAt.Format(time.RFC3339)
		}
		d.Tokens = append(d.Tokens, SnapshotToken{
			AccountID: t.AccountID, ProviderID: t.ProviderID,
			AccessTokenEncrypted: accB64, RefreshTokenEncrypted: refB64,
			ExpiresAt: expires, TokenType: t.TokenType, Scope: t.Scope,
			CreatedAt: t.CreatedAt.Format(time.RFC3339), UpdatedAt: t.UpdatedAt.Format(time.RFC3339),
		})
	}
	settings, err := s.db.ListSettingsSince(ctx, since)
	if err != nil {
		return "", time.Time{}, err
	}
	for _, st := range settings {
		if deltaExcludedSetting(st.Key) {
			continue
		}
		d.Settings = append(d.Settings, st)
	}
	budgets, err := s.db.ListBudgetsSince(ctx, since)
	if err != nil {
		return "", time.Time{}, err
	}
	d.Budgets = budgets
	memories, err := s.db.ListMemoryRowsSince(ctx, since)
	if err != nil {
		return "", time.Time{}, err
	}
	d.Memories = memories
	quotas, err := s.db.ListQuotaSnapshotsSince(ctx, since)
	if err != nil {
		return "", time.Time{}, err
	}
	d.Quotas = quotas
	// Chats + their new messages. A message's parent chat is always
	// included too (even when the chat row itself did not change),
	// so the receiver never has to insert a message for a chat it
	// does not know.
	chats, err := s.db.ListChatsSince(ctx, since)
	if err != nil {
		return "", time.Time{}, err
	}
	msgs, err := s.db.ListMessagesSince(ctx, since)
	if err != nil {
		return "", time.Time{}, err
	}
	byChat := map[string][]db.ChatMessage{}
	for _, m := range msgs {
		byChat[m.ChatID] = append(byChat[m.ChatID], m)
	}
	chatRows := map[string]db.Chat{}
	for _, c := range chats {
		chatRows[c.ID] = c
	}
	for chatID := range byChat {
		if _, ok := chatRows[chatID]; !ok {
			c, err := s.db.GetChat(ctx, chatID)
			if err != nil {
				return "", time.Time{}, fmt.Errorf("auth: delta chat %q for new messages: %w", chatID, err)
			}
			chatRows[chatID] = c
		}
	}
	for _, c := range chatRows {
		included := byChat[c.ID]
		size := 0
		for _, m := range included {
			size += len(m.Content)
		}
		if size > BackupMaxChatBytes {
			d.SkippedChats = append(d.SkippedChats, c.ID)
			continue
		}
		sc := SnapshotChat{
			ID: c.ID, Title: c.Title, Folder: c.Folder, Model: c.Model,
			AgentMode: c.AgentMode, Incognito: c.Incognito,
			CreatedAt: c.CreatedAt.Format(time.RFC3339), UpdatedAt: c.UpdatedAt.Format(time.RFC3339),
		}
		for _, m := range included {
			sc.Messages = append(sc.Messages, SnapshotMessage{
				ID: m.ID, ChatID: m.ChatID, Role: m.Role, Content: m.Content,
				Provider: m.Provider, AccountID: m.AccountID, Model: m.Model,
				Attachments: m.Attachments, Pinned: m.Pinned,
				PromptTokens: m.PromptTokens, CompletionTokens: m.CompletionTokens,
				TotalTokens: m.TotalTokens, QuotaPercent: m.QuotaPercent,
				CreatedAt: m.CreatedAt.Format(time.RFC3339),
			})
		}
		d.Chats = append(d.Chats, sc)
	}
	// Attachment files for the new attachments, same cap as a snapshot.
	atts, err := s.db.ListAttachmentsSince(ctx, since)
	if err != nil {
		return "", time.Time{}, err
	}
	var attTotal int64
	for _, a := range atts {
		raw, err := readAttachmentFile(a.Path)
		if err != nil {
			d.SkippedAttachments = append(d.SkippedAttachments, a.ID)
			continue
		}
		if attTotal+int64(len(raw)) > BackupAttachmentsMaxBytes {
			d.SkippedAttachments = append(d.SkippedAttachments, a.ID)
			continue
		}
		attTotal += int64(len(raw))
		created := ""
		if !a.CreatedAt.IsZero() {
			created = a.CreatedAt.Format(time.RFC3339)
		}
		d.Attachments = append(d.Attachments, SnapshotAttachment{
			ID: a.ID, ChatID: a.ChatID, MessageID: a.MessageID,
			Filename: a.Filename, MIME: a.MIME, Size: int64(len(raw)),
			Data:        base64.StdEncoding.EncodeToString(raw),
			TextExtract: a.TextExtract, CreatedAt: created,
		})
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("auth: marshal delta: %w", err)
	}
	enc, err := crypto.Encrypt(key, raw)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("auth: encrypt delta: %w", err)
	}
	return base64.StdEncoding.EncodeToString(enc), exportedAt, nil
}

// DecryptDelta opens an encrypted delta blob with the sync key.
func (s *Service) DecryptDelta(data string, key []byte) (Delta, error) {
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return Delta{}, errors.New("auth: delta data is not base64")
	}
	plain, err := crypto.Decrypt(key, raw)
	if err != nil {
		return Delta{}, errors.New("auth: cannot open this delta — wrong sync credential, or the data is damaged")
	}
	var d Delta
	if err := json.Unmarshal(plain, &d); err != nil {
		return Delta{}, errors.New("auth: delta data is not a valid delta")
	}
	if d.Format != DeltaFormat {
		return Delta{}, fmt.Errorf("auth: unsupported delta format %q", d.Format)
	}
	return d, nil
}

// DeltaResult counts what applying a delta did. SkippedOlder lists
// row ids whose incoming copy lost last-write-wins to the local copy
// (kept locally, not an error); the caller still advances its
// watermark, because the row was seen and decided.
type DeltaResult struct {
	User               int      `json:"user"`
	Providers          int      `json:"providers"`
	Accounts           int      `json:"accounts"`
	Tokens             int      `json:"tokens"`
	Settings           int      `json:"settings"`
	Budgets            int      `json:"budgets"`
	Memories           int      `json:"memories"`
	Quotas             int      `json:"quotas"`
	Chats              int      `json:"chats"`
	Messages           int      `json:"messages"`
	Attachments        int      `json:"attachments"`
	SkippedOlder       []string `json:"skipped_older,omitempty"`
	SkippedChats       []string `json:"skipped_chats,omitempty"`
	SkippedAttachments []string `json:"skipped_attachments,omitempty"`
}

func parseDeltaTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}

// ApplyDelta merges a decrypted delta into this device's SQLite.
// Last-write-wins per row id (an incoming row applies only when its
// updated_at is strictly newer than the local row's; a tie keeps the
// local row); messages merge per id (insert-or-ignore) so a chat that
// grew on both devices keeps both sides. Nothing is ever deleted.
// The delta must belong to this device's account: when a local
// account exists and the delta's user id differs, it is rejected —
// one account never sees another account's data.
func (s *Service) ApplyDelta(ctx context.Context, d Delta, key []byte) (DeltaResult, error) {
	if d.Format != DeltaFormat {
		return DeltaResult{}, fmt.Errorf("auth: unsupported delta format %q", d.Format)
	}
	if d.UserID == "" {
		return DeltaResult{}, errors.New("auth: delta has no account")
	}
	res := DeltaResult{}
	users, err := s.db.ListLocalUsers(ctx)
	if err != nil {
		return DeltaResult{}, err
	}
	if len(users) == 0 {
		if d.User == nil {
			return DeltaResult{}, errors.New("auth: this device has no account and the delta carries none — pair again to sync")
		}
		if d.User.ID != d.UserID {
			return DeltaResult{}, errors.New("auth: delta account does not match its user row")
		}
		seed, err := s.reencryptFromBackup(key, d.User.SeedPhraseEncrypted)
		if err != nil {
			return DeltaResult{}, err
		}
		created, _ := time.Parse(time.RFC3339, d.User.CreatedAt)
		if err := s.db.CreateLocalUser(ctx, db.LocalUser{
			ID: d.User.ID, Name: d.User.Name, Email: d.User.Email,
			PasswordHash: d.User.PasswordHash, SeedPhraseEncrypted: seed,
			CreatedAt: created,
		}); err != nil {
			return DeltaResult{}, fmt.Errorf("auth: restore account from delta: %w", err)
		}
		res.User++
	} else if users[0].ID != d.UserID {
		return DeltaResult{}, errors.New("auth: this delta belongs to a different account — sign in to that account first, or restore it on a fresh device")
	} else if d.User != nil {
		// Profile / password change on the peer: last-write-wins
		// on the user row's updated_at, like every other row.
		if local, err := s.db.GetLocalUser(ctx, d.UserID); err == nil {
			incoming := parseDeltaTime(d.User.UpdatedAt)
			if !incoming.IsZero() && incoming.After(local.UpdatedAt) {
				seed, err := s.reencryptFromBackup(key, d.User.SeedPhraseEncrypted)
				if err != nil {
					return DeltaResult{}, err
				}
				created, _ := time.Parse(time.RFC3339, d.User.CreatedAt)
				if err := s.db.RestoreLocalUser(ctx, db.LocalUser{
					ID: d.User.ID, Name: d.User.Name, Email: d.User.Email,
					PasswordHash: d.User.PasswordHash, SeedPhraseEncrypted: seed,
					CreatedAt: created, UpdatedAt: incoming,
				}); err != nil {
					return DeltaResult{}, fmt.Errorf("auth: restore account from delta: %w", err)
				}
				res.User++
			} else if incoming.IsZero() {
				// Deltas written before v0.3.1 carry no user
				// updated_at: apply only when something actually
				// changed, so an old delta never overwrites a
				// newer local password with a stale one.
				if local.PasswordHash != d.User.PasswordHash || local.Name != d.User.Name || local.Email != d.User.Email {
					seed, err := s.reencryptFromBackup(key, d.User.SeedPhraseEncrypted)
					if err != nil {
						return DeltaResult{}, err
					}
					created, _ := time.Parse(time.RFC3339, d.User.CreatedAt)
					if err := s.db.RestoreLocalUser(ctx, db.LocalUser{
						ID: d.User.ID, Name: d.User.Name, Email: d.User.Email,
						PasswordHash: d.User.PasswordHash, SeedPhraseEncrypted: seed,
						CreatedAt: created, UpdatedAt: local.UpdatedAt,
					}); err != nil {
						return DeltaResult{}, fmt.Errorf("auth: restore account from delta: %w", err)
					}
					res.User++
				}
			} else {
				res.SkippedOlder = append(res.SkippedOlder, "user:"+d.User.ID)
			}
		}
	}
	for _, p := range d.Providers {
		if existing, err := s.db.GetProvider(ctx, p.ID); err == nil {
			if !p.UpdatedAt.After(existing.UpdatedAt) {
				res.SkippedOlder = append(res.SkippedOlder, "provider:"+p.ID)
				continue
			}
		}
		if err := s.db.RestoreProvider(ctx, p); err != nil {
			return DeltaResult{}, fmt.Errorf("auth: delta provider %q: %w", p.ID, err)
		}
		res.Providers++
	}
	for _, a := range d.Accounts {
		updated, _ := time.Parse(time.RFC3339, a.UpdatedAt)
		created, _ := time.Parse(time.RFC3339, a.CreatedAt)
		if existing, err := s.db.GetAccount(ctx, a.ID); err == nil {
			if !updated.After(existing.UpdatedAt) {
				res.SkippedOlder = append(res.SkippedOlder, "account:"+a.ID)
				continue
			}
		}
		key, err := s.reencryptFromBackup(key, a.APIKeyEncrypted)
		if err != nil {
			return DeltaResult{}, err
		}
		if err := s.db.RestoreAccount(ctx, db.ProviderAccount{
			ID: a.ID, ProviderID: a.ProviderID, Name: a.Name, Email: a.Email,
			Nickname: a.Nickname, AuthKind: a.AuthKind, APIKeyEncrypted: key,
			Enabled: a.Enabled, RoundRobinOrder: a.RoundRobinOrder,
			DefaultModel: a.DefaultModel, ThinkingLevel: a.ThinkingLevel,
			ManualQuotaLimit: a.ManualQuotaLimit, ManualQuotaReset: a.ManualQuotaReset,
			CreatedAt: created, UpdatedAt: updated,
		}); err != nil {
			return DeltaResult{}, fmt.Errorf("auth: delta account %q: %w", a.ID, err)
		}
		res.Accounts++
	}
	for _, t := range d.Tokens {
		acc, err := s.reencryptFromBackup(key, t.AccessTokenEncrypted)
		if err != nil {
			return DeltaResult{}, err
		}
		ref, err := s.reencryptFromBackup(key, t.RefreshTokenEncrypted)
		if err != nil {
			return DeltaResult{}, err
		}
		expires, _ := time.Parse(time.RFC3339, t.ExpiresAt)
		created, _ := time.Parse(time.RFC3339, t.CreatedAt)
		updated := parseDeltaTime(t.UpdatedAt)
		if existing, err := s.db.GetOAuthToken(ctx, t.AccountID); err == nil {
			if !updated.IsZero() && !updated.After(existing.UpdatedAt) {
				res.SkippedOlder = append(res.SkippedOlder, "token:"+t.AccountID)
				continue
			}
		}
		if err := s.db.RestoreOAuthToken(ctx, db.OAuthToken{
			ID: t.AccountID, AccountID: t.AccountID, ProviderID: t.ProviderID,
			AccessTokenEncrypted: acc, RefreshTokenEncrypted: ref,
			ExpiresAt: expires, TokenType: t.TokenType, Scope: t.Scope,
			CreatedAt: created, UpdatedAt: updated,
		}); err != nil {
			return DeltaResult{}, fmt.Errorf("auth: delta token for %q: %w", t.AccountID, err)
		}
		res.Tokens++
	}
	for _, st := range d.Settings {
		if deltaExcludedSetting(st.Key) {
			continue
		}
		incoming := parseDeltaTime(st.UpdatedAt)
		if _, existingUpdated, found, err := s.db.GetSettingRow(ctx, st.Key); err != nil {
			return DeltaResult{}, err
		} else if found {
			if !incoming.After(parseDeltaTime(existingUpdated)) {
				res.SkippedOlder = append(res.SkippedOlder, "setting:"+st.Key)
				continue
			}
		}
		if err := s.db.RestoreSetting(ctx, st.Key, st.Value, st.UpdatedAt); err != nil {
			return DeltaResult{}, fmt.Errorf("auth: delta setting %q: %w", st.Key, err)
		}
		res.Settings++
	}
	for _, b := range d.Budgets {
		if existing, err := s.db.GetBudget(ctx, b.ID); err == nil {
			if !b.UpdatedAt.After(existing.UpdatedAt) {
				res.SkippedOlder = append(res.SkippedOlder, "budget:"+b.ID)
				continue
			}
		}
		if err := s.db.RestoreBudget(ctx, b); err != nil {
			return DeltaResult{}, fmt.Errorf("auth: delta budget %q: %w", b.ID, err)
		}
		res.Budgets++
	}
	for _, m := range d.Memories {
		incoming := parseDeltaTime(m.UpdatedAt)
		if existing, err := s.db.GetMemoryRow(ctx, m.ID); err == nil {
			if !incoming.After(parseDeltaTime(existing.UpdatedAt)) {
				res.SkippedOlder = append(res.SkippedOlder, "memory:"+m.ID)
				continue
			}
		}
		if err := s.db.UpsertMemoryRow(ctx, m); err != nil {
			return DeltaResult{}, fmt.Errorf("auth: delta memory %q: %w", m.ID, err)
		}
		res.Memories++
	}
	for _, q := range d.Quotas {
		if existing, err := s.db.GetQuotaSnapshot(ctx, q.AccountID); err == nil {
			if !q.CreatedAt.After(existing.CreatedAt) {
				res.SkippedOlder = append(res.SkippedOlder, "quota:"+q.AccountID)
				continue
			}
		}
		if err := s.db.RestoreQuotaSnapshot(ctx, q); err != nil {
			return DeltaResult{}, fmt.Errorf("auth: delta quota for %q: %w", q.AccountID, err)
		}
		res.Quotas++
	}
	for _, sc := range d.Chats {
		created, _ := time.Parse(time.RFC3339, sc.CreatedAt)
		updated, _ := time.Parse(time.RFC3339, sc.UpdatedAt)
		agentMode := sc.AgentMode
		if agentMode == "" {
			agentMode = "auto"
		}
		if existing, err := s.db.GetChat(ctx, sc.ID); err == nil {
			if updated.After(existing.UpdatedAt) {
				if err := s.db.RestoreChatRow(ctx, db.Chat{
					ID: sc.ID, Title: sc.Title, Folder: sc.Folder, Model: sc.Model,
					AgentMode: agentMode, Incognito: sc.Incognito,
					CreatedAt: created, UpdatedAt: updated,
				}); err != nil {
					return DeltaResult{}, fmt.Errorf("auth: delta chat %q: %w", sc.ID, err)
				}
				res.Chats++
			} else {
				res.SkippedOlder = append(res.SkippedOlder, "chat:"+sc.ID)
			}
		} else if err := s.db.RestoreChatRow(ctx, db.Chat{
			ID: sc.ID, Title: sc.Title, Folder: sc.Folder, Model: sc.Model,
			AgentMode: agentMode, Incognito: sc.Incognito,
			CreatedAt: created, UpdatedAt: updated,
		}); err != nil {
			return DeltaResult{}, fmt.Errorf("auth: delta chat %q: %w", sc.ID, err)
		} else {
			res.Chats++
		}
		// Messages merge either way (per-chat merge, C24).
		for _, sm := range sc.Messages {
			if _, err := s.db.GetMessage(ctx, sm.ID); err == nil {
				continue
			}
			mcreated, _ := time.Parse(time.RFC3339, sm.CreatedAt)
			if err := s.db.RestoreMessage(ctx, db.ChatMessage{
				ID: sm.ID, ChatID: sm.ChatID, Role: sm.Role, Content: sm.Content,
				Provider: sm.Provider, AccountID: sm.AccountID, Model: sm.Model,
				Attachments: sm.Attachments, Pinned: sm.Pinned,
				PromptTokens: sm.PromptTokens, CompletionTokens: sm.CompletionTokens,
				TotalTokens: sm.TotalTokens, QuotaPercent: sm.QuotaPercent, CreatedAt: mcreated,
			}); err != nil {
				return DeltaResult{}, fmt.Errorf("auth: delta message %q: %w", sm.ID, err)
			}
			res.Messages++
		}
	}
	seenSkipped := map[string]bool{}
	for _, sa := range d.Attachments {
		if !s.restoreSnapshotAttachment(ctx, sa) {
			if !seenSkipped[sa.ID] {
				seenSkipped[sa.ID] = true
				res.SkippedAttachments = append(res.SkippedAttachments, sa.ID)
			}
		} else {
			res.Attachments++
		}
	}
	for _, id := range d.SkippedAttachments {
		if !seenSkipped[id] {
			seenSkipped[id] = true
			res.SkippedAttachments = append(res.SkippedAttachments, id)
		}
	}
	res.SkippedChats = d.SkippedChats
	_ = s.db.SetSetting(ctx, "auth:last_restore_at", time.Now().UTC().Format(time.RFC3339))
	return res, nil
}
