package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/21xthSerenade/meguri/internal/crypto"
	"github.com/21xthSerenade/meguri/internal/db"
)

// testFileService is testService with a real database file under a
// temp data dir, so the file-backed features (local backup copies,
// attachment restore) have a <data>/backups + <data>/attachments
// to work with. The third return is the data dir.
func testFileService(t *testing.T) (*Service, *db.DB, string) {
	t.Helper()
	dir := t.TempDir()
	database, err := db.Open(filepath.Join(dir, "meguri.db"))
	if err != nil {
		t.Fatalf("open file db: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	svc, err := New(database, key)
	if err != nil {
		t.Fatalf("new auth service: %v", err)
	}
	return svc, database, dir
}

func testService(t *testing.T) (*Service, *db.DB) {
	t.Helper()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatalf("open memory db: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	svc, err := New(database, key)
	if err != nil {
		t.Fatalf("new auth service: %v", err)
	}
	return svc, database
}

func TestHashPasswordRoundtrip(t *testing.T) {
	hash, err := HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if !strings.HasPrefix(hash, "pbkdf2-sha256$600000$") {
		t.Fatalf("hash format: %q", hash)
	}
	if !VerifyPassword("correct horse battery staple", hash) {
		t.Fatal("correct password did not verify")
	}
	if VerifyPassword("wrong password", hash) {
		t.Fatal("wrong password verified")
	}
	if VerifyPassword("", hash) || VerifyPassword("x", "garbage") {
		t.Fatal("empty/malformed input verified")
	}
	if _, err := HashPassword("short"); err == nil {
		t.Fatal("short password was accepted")
	}
}

func TestSeedPhrase(t *testing.T) {
	seed, err := NewSeedPhrase()
	if err != nil {
		t.Fatalf("new seed: %v", err)
	}
	if words := strings.Fields(seed); len(words) != 12 {
		t.Fatalf("seed has %d words, want 12: %q", len(words), seed)
	}
	if !ValidSeedPhrase(seed) {
		t.Fatalf("generated seed is not valid: %q", seed)
	}
	if !ValidSeedPhrase("  " + strings.ToUpper(seed) + " \n") {
		t.Fatal("seed with case/whitespace did not validate")
	}
	if ValidSeedPhrase("word word word") {
		t.Fatal("3-word phrase validated")
	}
}

func TestRegisterLoginLogout(t *testing.T) {
	ctx := context.Background()
	svc, _ := testService(t)

	has, err := svc.HasUser(ctx)
	if err != nil || has {
		t.Fatalf("has user before register: %v %v", has, err)
	}
	user, seed, token, err := svc.Register(ctx, "Arief", "arief@example.com", "password123", "Test")
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	if user.Email != "arief@example.com" || token == "" {
		t.Fatalf("register result: %+v token=%q", user, token)
	}
	if words := strings.Fields(seed); len(words) != 12 {
		t.Fatalf("register seed has %d words", len(words))
	}
	if _, _, _, err := svc.Register(ctx, "Other", "other@example.com", "password123", "Test"); err != ErrAccountExists {
		t.Fatalf("second register: err=%v, want ErrAccountExists", err)
	}

	me, err := svc.ValidateSession(ctx, token)
	if err != nil {
		t.Fatalf("validate session: %v", err)
	}
	if me.Email != "arief@example.com" {
		t.Fatalf("session user: %+v", me)
	}
	if _, err := svc.ValidateSession(ctx, "bogus"); err == nil {
		t.Fatal("bogus session validated")
	}

	if _, _, err := svc.Login(ctx, "arief@example.com", "wrongpassword", "Test"); err != ErrInvalidCredentials {
		t.Fatalf("wrong password login: err=%v", err)
	}
	u2, token2, err := svc.Login(ctx, "ARIEF@example.com", "password123", "Test")
	if err != nil {
		t.Fatalf("login (case-insensitive email): %v", err)
	}
	if u2.ID != user.ID || token2 == token {
		t.Fatalf("login returned same/different user: %+v same token=%v", u2, token2 == token)
	}

	if err := svc.Logout(ctx, token2); err != nil {
		t.Fatalf("logout: %v", err)
	}
	if _, err := svc.ValidateSession(ctx, token2); err == nil {
		t.Fatal("session still valid after logout")
	}
	if _, err := svc.ValidateSession(ctx, token); err != nil {
		t.Fatal("first session should still be valid after logging out the second")
	}
}

func TestLoginRateLimit(t *testing.T) {
	ctx := context.Background()
	svc, _ := testService(t)
	if _, _, _, err := svc.Register(ctx, "A", "a@example.com", "password123", "T"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, _, err := svc.Login(ctx, "a@example.com", "wrong", "T"); err != ErrInvalidCredentials {
			t.Fatalf("attempt %d: err=%v", i, err)
		}
	}
	if _, _, err := svc.Login(ctx, "a@example.com", "wrong", "T"); err == nil || !strings.Contains(err.Error(), "too many") {
		t.Fatalf("6th attempt: err=%v, want rate limit", err)
	}
}

func TestChangePasswordAndSeedRecovery(t *testing.T) {
	ctx := context.Background()
	svc, _ := testService(t)
	_, seed, token, err := svc.Register(ctx, "A", "a@example.com", "password123", "T")
	if err != nil {
		t.Fatal(err)
	}
	shown, err := svc.SeedPhrase(ctx, token, "password123")
	if err != nil {
		t.Fatalf("show seed: %v", err)
	}
	if shown != seed {
		t.Fatal("shown seed differs from register seed")
	}
	if _, err := svc.SeedPhrase(ctx, token, "wrong"); err != ErrInvalidCredentials {
		t.Fatalf("show seed with wrong password: %v", err)
	}
	newSeed, err := svc.RegenerateSeed(ctx, token, "password123")
	if err != nil {
		t.Fatalf("regenerate seed: %v", err)
	}
	if newSeed == seed {
		t.Fatal("regenerated seed is identical")
	}

	res, err := svc.ChangePassword(ctx, token, "password123", "newpassword456")
	if err != nil {
		t.Fatalf("change password: %v", err)
	}
	// The change warns that old backups still need the old password:
	// there is no stored backup key material to re-encrypt, so the
	// warning must be returned, never silently dropped.
	if res.Warning == "" {
		t.Fatal("password change returned no old-backups warning")
	}
	if _, err := svc.ValidateSession(ctx, token); err != nil {
		t.Fatalf("own session should survive password change: %v", err)
	}
	if _, _, err := svc.Login(ctx, "a@example.com", "password123", "T"); err != ErrInvalidCredentials {
		t.Fatalf("old password still works: %v", err)
	}
	if _, _, err := svc.Login(ctx, "a@example.com", "newpassword456", "T"); err != nil {
		t.Fatalf("new password login: %v", err)
	}

	// Recovery with the OLD seed must fail now (it was regenerated).
	if _, err := svc.RecoverWithSeed(ctx, "a@example.com", seed, "recovered789"); err != ErrSeedMismatch {
		t.Fatalf("recover with old seed: %v", err)
	}
	// Recovery with the CURRENT seed works and logs every session out.
	recRes, err := svc.RecoverWithSeed(ctx, "a@example.com", newSeed, "recovered789")
	if err != nil {
		t.Fatalf("recover with current seed: %v", err)
	}
	if recRes.Warning == "" {
		t.Fatal("seed recovery returned no old-backups warning")
	}
	if _, err := svc.ValidateSession(ctx, token); err == nil {
		t.Fatal("session survived seed recovery")
	}
	if _, _, err := svc.Login(ctx, "a@example.com", "recovered789", "T"); err != nil {
		t.Fatalf("login after recovery: %v", err)
	}
}

func TestPairGenerateStatusRedeem(t *testing.T) {
	ctx := context.Background()
	svc, _ := testService(t)
	if _, _, _, err := svc.Register(ctx, "A", "a@example.com", "password123", "T"); err != nil {
		t.Fatal(err)
	}
	token := mustLogin(t, ctx, svc)

	info, err := svc.GeneratePair(ctx, token)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if !info.Active || len(info.Code) != 6 || info.ExpiresIn <= 0 || info.ExpiresIn > 300 {
		t.Fatalf("pair info: %+v", info)
	}
	if QRPayload(info.Code) != "meguri://pair?code="+info.Code {
		t.Fatalf("qr payload: %q", QRPayload(info.Code))
	}
	st, err := svc.PairStatus(ctx, token)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !st.Active || st.Code != info.Code {
		t.Fatalf("status code %q, want %q (regenerated=%v)", st.Code, info.Code, st.Regenerated)
	}

	// Wrong code: burns the token and auto-generates a fresh one.
	if _, err := svc.RedeemPair(ctx, "000000", "", ""); err != ErrWrongCode {
		t.Fatalf("wrong code redeem: err=%v, want ErrWrongCode", err)
	}
	// The old code is dead now.
	if _, err := svc.RedeemPair(ctx, info.Code, "", ""); err != ErrWrongCode {
		t.Fatalf("old code after burn: err=%v, want ErrWrongCode", err)
	}
	st2, err := svc.PairStatus(ctx, token)
	if err != nil {
		t.Fatalf("status after burn: %v", err)
	}
	if !st2.Active || st2.Code == info.Code || len(st2.Code) != 6 {
		t.Fatalf("status after burn: %+v", st2)
	}

	// Wrong account email: rejected, token NOT burned.
	if _, err := svc.RedeemPair(ctx, st2.Code, "someone-else@example.com", ""); err != ErrWrongAccount {
		t.Fatalf("wrong email redeem: err=%v, want ErrWrongAccount", err)
	}
	st3, _ := svc.PairStatus(ctx, token)
	if !st3.Active || st3.Code != st2.Code {
		t.Fatalf("token burned by email mismatch: %+v", st3)
	}

	// Correct code, empty email: works once.
	res, err := svc.RedeemPair(ctx, st2.Code, "", "")
	if err != nil {
		t.Fatalf("redeem: %v", err)
	}
	if res.User.Email != "a@example.com" || res.Snapshot == "" {
		t.Fatalf("redeem result: %+v", res)
	}
	// Second use of the same code: no active token left.
	if _, err := svc.RedeemPair(ctx, st2.Code, "", ""); err != ErrNoActiveToken {
		t.Fatalf("second redeem: err=%v, want ErrNoActiveToken", err)
	}
	// The redeem snapshot opens with the code and restores the account.
	snap, _, err := svc.DecryptPairSnapshot(res.Snapshot, st2.Code)
	if err != nil {
		t.Fatalf("decrypt pair snapshot: %v", err)
	}
	if snap.User.Email != "a@example.com" {
		t.Fatalf("snapshot user: %+v", snap.User)
	}
}

func TestPairStatusAfterRestartKeepsCode(t *testing.T) {
	ctx := context.Background()
	svc, database := testService(t)
	if _, _, _, err := svc.Register(ctx, "A", "a@example.com", "password123", "T"); err != nil {
		t.Fatal(err)
	}
	token := mustLogin(t, ctx, svc)
	info, err := svc.GeneratePair(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a server restart: the in-memory code is forgotten.
	active, err := database.ListActivePairTokens(ctx, mustUserID(t, ctx, svc))
	if err != nil || len(active) != 1 {
		t.Fatalf("active tokens: %v %v", active, err)
	}
	pairCodes.del(active[0].ID)
	st, err := svc.PairStatus(ctx, token)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	// Same code + same countdown, not a regenerated one: the
	// encrypted copy in the settings table survives the restart.
	if !st.Active || st.Regenerated || st.Code != info.Code {
		t.Fatalf("status after restart: %+v (old code %q)", st, info.Code)
	}
	// The DB stores expiry at second precision, so compare truncated.
	if !st.ExpiresAt.Truncate(time.Second).Equal(info.ExpiresAt.Truncate(time.Second)) {
		t.Fatalf("expires after restart: %v, want %v", st.ExpiresAt, info.ExpiresAt)
	}
	// The kept code still redeems after the "restart".
	if _, err := svc.RedeemPair(ctx, info.Code, "", ""); err != nil {
		t.Fatalf("redeem after restart: %v", err)
	}
}

func TestPairStatusRegeneratesWhenStoredCopyIsGone(t *testing.T) {
	ctx := context.Background()
	svc, database := testService(t)
	if _, _, _, err := svc.Register(ctx, "A", "a@example.com", "password123", "T"); err != nil {
		t.Fatal(err)
	}
	token := mustLogin(t, ctx, svc)
	info, err := svc.GeneratePair(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a restart AND a lost stored copy (corrupt setting).
	active, err := database.ListActivePairTokens(ctx, mustUserID(t, ctx, svc))
	if err != nil || len(active) != 1 {
		t.Fatalf("active tokens: %v %v", active, err)
	}
	pairCodes.del(active[0].ID)
	if err := database.SetSetting(ctx, pairCodeSetting, "not-json"); err != nil {
		t.Fatal(err)
	}
	st, err := svc.PairStatus(ctx, token)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !st.Active || !st.Regenerated || st.Code == info.Code {
		t.Fatalf("status with lost copy: %+v (old code %q)", st, info.Code)
	}
}

func mustLogin(t *testing.T, ctx context.Context, svc *Service) string {
	t.Helper()
	_, token, err := svc.Login(ctx, "a@example.com", "password123", "T")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	return token
}

func mustUserID(t *testing.T, ctx context.Context, svc *Service) string {
	t.Helper()
	users, err := svc.db.ListLocalUsers(ctx)
	if err != nil || len(users) != 1 {
		t.Fatalf("users: %v %v", users, err)
	}
	return users[0].ID
}

func TestBackupExportImport(t *testing.T) {
	ctx := context.Background()
	svc, database := testService(t)
	_, _, _, err := svc.Register(ctx, "A", "a@example.com", "password123", "T")
	if err != nil {
		t.Fatal(err)
	}
	token := mustLogin(t, ctx, svc)

	// One provider account with a real secret, to prove the
	// re-encryption roundtrip (device key -> backup key -> device key).
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	enc, err := crypto.Encrypt(key, []byte("sk-test-secret"))
	if err != nil {
		t.Fatal(err)
	}
	if err := database.CreateProvider(ctx, db.Provider{ID: "openai", Name: "OpenAI", Tier: "paid", AuthKind: "api_key"}); err != nil {
		t.Fatal(err)
	}
	if err := database.CreateAccount(ctx, db.ProviderAccount{
		ID: "acc-1", ProviderID: "openai", Name: "Main", AuthKind: "api_key", APIKeyEncrypted: enc, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	client := json.RawMessage(`{"chats":[{"id":"c1","title":"hello"}],"lang":"id"}`)
	file, err := svc.ExportBackup(ctx, token, "backup-password", client)
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	if file.Format != "meguri-backup-file-v1" || file.Salt == "" || file.Data == "" {
		t.Fatalf("backup file: %+v", file)
	}
	if _, _, err := svc.DecryptBackupFile(file, "wrong-password"); err == nil {
		t.Fatal("backup opened with wrong password")
	}
	snap, _, err := svc.DecryptBackupFile(file, "backup-password")
	if err != nil {
		t.Fatalf("decrypt backup: %v", err)
	}
	if snap.User.Email != "a@example.com" || len(snap.Accounts) != 1 {
		t.Fatalf("snapshot: %+v", snap.User)
	}
	if string(snap.Client) != string(client) {
		t.Fatalf("snapshot client: %s", snap.Client)
	}

	// Restore into a FRESH device: user created, same password works,
	// secret survives the re-encryption.
	svc2, database2 := testService(t)
	res, err := svc2.ApplySnapshot(ctx, snap, mustBackupKey(t, file, "backup-password"))
	if err != nil {
		t.Fatalf("apply snapshot: %v", err)
	}
	if res.Accounts != 1 || res.UserID == "" {
		t.Fatalf("apply result: %+v", res)
	}
	if _, _, err := svc2.Login(ctx, "a@example.com", "password123", "T"); err != nil {
		t.Fatalf("login on restored device: %v", err)
	}
	acc, err := database2.GetAccount(ctx, "acc-1")
	if err != nil {
		t.Fatal(err)
	}
	plain, err := crypto.Decrypt(key, acc.APIKeyEncrypted)
	if err != nil || string(plain) != "sk-test-secret" {
		t.Fatalf("restored secret: %q err=%v", plain, err)
	}
	if string(res.Client) != string(client) {
		t.Fatalf("restored client: %s", res.Client)
	}

	// A backup from a different account is rejected on a device that
	// already has an account.
	if _, err := svc.ApplySnapshot(ctx, snap, mustBackupKey(t, file, "backup-password")); err != nil {
		// Same account id: allowed (re-restore is an update, not an error).
		t.Fatalf("re-apply same-account snapshot: %v", err)
	}
	other := snap
	other.User.ID = "different-user-id"
	if _, err := svc2.ApplySnapshot(ctx, other, mustBackupKey(t, file, "backup-password")); err == nil {
		t.Fatal("foreign-account snapshot was accepted")
	}
}

func mustBackupKey(t *testing.T, file BackupFile, password string) []byte {
	t.Helper()
	salt, err := base64.StdEncoding.DecodeString(file.Salt)
	if err != nil {
		t.Fatal(err)
	}
	key, err := crypto.DeriveKey([]byte(password), salt, crypto.DefaultIterations)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestPairSnapshotRestoresOnFreshDevice(t *testing.T) {
	ctx := context.Background()
	svc, _ := testService(t)
	if _, _, _, err := svc.Register(ctx, "A", "a@example.com", "password123", "T"); err != nil {
		t.Fatal(err)
	}
	token := mustLogin(t, ctx, svc)
	info, err := svc.GeneratePair(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	res, err := svc.RedeemPair(ctx, info.Code, "", "")
	if err != nil {
		t.Fatalf("redeem: %v", err)
	}
	svc2, _ := testService(t)
	snap, _, err := svc2.DecryptPairSnapshot(res.Snapshot, info.Code)
	if err != nil {
		t.Fatalf("decrypt pair snapshot on new device: %v", err)
	}
	if _, err := svc2.ApplySnapshot(ctx, snap, pairKey(info.Code)); err != nil {
		t.Fatalf("apply pair snapshot: %v", err)
	}
	if _, _, err := svc2.Login(ctx, "a@example.com", "password123", "T"); err != nil {
		t.Fatalf("login on new device after sync: %v", err)
	}
	// A wrong code cannot open the snapshot.
	if _, _, err := svc2.DecryptPairSnapshot(res.Snapshot, "000000"); err == nil {
		t.Fatal("pair snapshot opened with wrong code")
	}
}

func TestSessionExpiry(t *testing.T) {
	ctx := context.Background()
	svc, database := testService(t)
	if _, _, _, err := svc.Register(ctx, "A", "a@example.com", "password123", "T"); err != nil {
		t.Fatal(err)
	}
	token := mustLogin(t, ctx, svc)
	// Push the session into the past by hand (no update method exists;
	// delete + recreate expired).
	sumBytes := sha256.Sum256([]byte(token))
	sum := hex.EncodeToString(sumBytes[:])
	sess, err := database.GetAuthSessionByTokenHash(ctx, sum)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.DeleteAuthSession(ctx, sess.ID); err != nil {
		t.Fatal(err)
	}
	expired := sess
	expired.ExpiresAt = time.Now().Add(-time.Hour)
	if err := database.CreateAuthSession(ctx, expired); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ValidateSession(ctx, token); err == nil {
		t.Fatal("expired session validated")
	}
}

func TestBackupIncludesUsageAndChats(t *testing.T) {
	ctx := context.Background()
	svc, database := testService(t)
	_, _, _, err := svc.Register(ctx, "A", "a@example.com", "password123", "T")
	if err != nil {
		t.Fatal(err)
	}
	_, sessToken, err := svc.Login(ctx, "a@example.com", "password123", "T")
	if err != nil {
		t.Fatal(err)
	}
	// One recent usage event (in the snapshot) and one 100 days old
	// (outside the 90-day window, left out).
	if _, err := database.RecordUsage(ctx, db.UsageEvent{
		AccountID: "acc-1", ProviderID: "openai", Model: "gpt-4o",
		PromptTokens: 10, CompletionTokens: 5, LatencyMs: 120, Success: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := database.RestoreUsageEvent(ctx, db.UsageEvent{
		AccountID: "acc-1", ProviderID: "openai", Model: "gpt-4o",
		PromptTokens: 99, CompletionTokens: 99, TotalTokens: 198,
		Success: true, CreatedAt: time.Now().AddDate(0, 0, -100),
	}); err != nil {
		t.Fatal(err)
	}
	// One normal chat (in the snapshot) and one over the size guard
	// (skipped, listed, backup still succeeds).
	chat, err := database.CreateChat(ctx, db.Chat{Title: "What is 2+2?", Model: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.CreateMessage(ctx, db.ChatMessage{ChatID: chat.ID, Role: "user", Content: "What is 2+2?"}); err != nil {
		t.Fatal(err)
	}
	if _, err := database.CreateMessage(ctx, db.ChatMessage{ChatID: chat.ID, Role: "assistant", Content: "4", Model: "gpt-4o"}); err != nil {
		t.Fatal(err)
	}
	big, err := database.CreateChat(ctx, db.Chat{Title: "huge"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.CreateMessage(ctx, db.ChatMessage{ChatID: big.ID, Role: "user", Content: strings.Repeat("x", BackupMaxChatBytes+1)}); err != nil {
		t.Fatal(err)
	}

	file, err := svc.ExportBackup(ctx, sessToken, "backup-password", nil)
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	snap, _, err := svc.DecryptBackupFile(file, "backup-password")
	if err != nil {
		t.Fatalf("decrypt backup: %v", err)
	}
	if len(snap.Usage) != 1 || snap.Usage[0].TotalTokens != 15 {
		t.Fatalf("snapshot usage = %+v, want the one recent event (15 tokens)", snap.Usage)
	}
	if len(snap.Chats) != 1 || snap.Chats[0].ID != chat.ID || len(snap.Chats[0].Messages) != 2 {
		t.Fatalf("snapshot chats = %d, want 1 chat with 2 messages", len(snap.Chats))
	}
	if len(snap.SkippedChats) != 1 || snap.SkippedChats[0] != big.ID {
		t.Fatalf("skipped chats = %v, want [%s]", snap.SkippedChats, big.ID)
	}

	// Restore on a fresh device: usage + chat + messages arrive.
	svc2, database2 := testService(t)
	res, err := svc2.ApplySnapshot(ctx, snap, mustBackupKey(t, file, "backup-password"))
	if err != nil {
		t.Fatalf("apply snapshot: %v", err)
	}
	if res.Usage != 1 || res.Chats != 1 || res.Messages != 2 {
		t.Fatalf("apply result = %+v, want usage 1 / chats 1 / messages 2", res)
	}
	if got, err := database2.GetChat(ctx, chat.ID); err != nil || got.Title != "What is 2+2?" {
		t.Fatalf("restored chat: %+v err=%v", got, err)
	}
	msgs, err := database2.ListMessages(ctx, chat.ID)
	if err != nil || len(msgs) != 2 || msgs[1].Content != "4" {
		t.Fatalf("restored messages = %d err=%v", len(msgs), err)
	}
	// Restoring the same snapshot again does not double the usage.
	if _, err := svc2.ApplySnapshot(ctx, snap, mustBackupKey(t, file, "backup-password")); err != nil {
		t.Fatalf("re-apply: %v", err)
	}
	events, err := database2.UsageSince(ctx, "", time.Now().AddDate(0, 0, -90))
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("usage events after double restore = %d, want 1", len(events))
	}
}

func TestPairStatusAutoRegeneratesAfterExpiry(t *testing.T) {
	ctx := context.Background()
	svc, database := testService(t)
	if _, _, _, err := svc.Register(ctx, "A", "a@example.com", "password123", "T"); err != nil {
		t.Fatal(err)
	}
	token := mustLogin(t, ctx, svc)

	// Never generated: status stays inactive (Generate is manual-only).
	st, err := svc.PairStatus(ctx, token)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if st.Active {
		t.Fatalf("status with no token generated: %+v, want inactive", st)
	}

	info, err := svc.GeneratePair(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	// Expire the token: drop the active row, insert an expired one.
	userID := mustUserID(t, ctx, svc)
	if err := database.DeleteActivePairTokensForUser(ctx, userID); err != nil {
		t.Fatal(err)
	}
	if err := database.CreateAuthPairToken(ctx, db.AuthPairToken{
		ID: "expired-1", UserID: userID, CodeHash: sha256Hex("123456"),
		Token: "tok-expired", ExpiresAt: time.Now().Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	// C18: PairStatus must auto-generate a fresh token, not return
	// Active:false — "after 5 minutes it changes by itself".
	st2, err := svc.PairStatus(ctx, token)
	if err != nil {
		t.Fatalf("status after expiry: %v", err)
	}
	if !st2.Active || !st2.Regenerated || st2.Code == info.Code || len(st2.Code) != 6 {
		t.Fatalf("status after expiry: %+v (old code %q)", st2, info.Code)
	}
	// And the regenerated code actually redeems (single use, as usual).
	if _, err := svc.RedeemPair(ctx, st2.Code, "", ""); err != nil {
		t.Fatalf("redeem regenerated code: %v", err)
	}
}

func TestRegisterSecondAccountExplainsOnePerDevice(t *testing.T) {
	ctx := context.Background()
	svc, _ := testService(t)
	if _, _, _, err := svc.Register(ctx, "A", "a@example.com", "password123", "T"); err != nil {
		t.Fatal(err)
	}
	_, _, _, err := svc.Register(ctx, "Other", "other@example.com", "password123", "T")
	if err != ErrAccountExists {
		t.Fatalf("second register: err=%v, want ErrAccountExists", err)
	}
	if !strings.Contains(err.Error(), "one local account per device") {
		t.Fatalf("second register error %q does not explain the one-account-per-device limit", err.Error())
	}
}

func TestChangePasswordReencryptsLocalBackups(t *testing.T) {
	ctx := context.Background()
	svc, _, dir := testFileService(t)
	if _, _, _, err := svc.Register(ctx, "A", "a@example.com", "password123", "T"); err != nil {
		t.Fatal(err)
	}
	token := mustLogin(t, ctx, svc)

	// Export with the login password, so the local copy in
	// <data>/backups/ is openable with the old password.
	file, err := svc.ExportBackup(ctx, token, "password123", nil)
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	backups, err := svc.ListLocalBackups()
	if err != nil || len(backups) != 1 {
		t.Fatalf("local backups = %v err=%v, want 1", backups, err)
	}
	res, err := svc.ChangePassword(ctx, token, "password123", "newpassword456")
	if err != nil {
		t.Fatalf("change password: %v", err)
	}
	if res.Reencrypted != 1 || res.Failed != 0 || res.Warning != "" {
		t.Fatalf("change password result = %+v, want 1 re-encrypted, no warning", res)
	}
	// The LOCAL copy now opens with the new password, not the old.
	raw, err := os.ReadFile(filepath.Join(dir, "backups", backups[0].Name))
	if err != nil {
		t.Fatal(err)
	}
	var local BackupFile
	if err := json.Unmarshal(raw, &local); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.DecryptBackupFile(local, "password123"); err == nil {
		t.Fatal("re-encrypted local backup still opens with the old password")
	}
	if _, _, err := svc.DecryptBackupFile(local, "newpassword456"); err != nil {
		t.Fatalf("re-encrypted local backup does not open with the new password: %v", err)
	}
	// The DOWNLOADED copy the user already has is untouched — only
	// local files are rewritten, and that is honest, not magic.
	if _, _, err := svc.DecryptBackupFile(file, "password123"); err != nil {
		t.Fatalf("downloaded copy should still open with the old password: %v", err)
	}
}

func TestReencryptBackupsEndpointLogic(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := testFileService(t)
	if _, _, _, err := svc.Register(ctx, "A", "a@example.com", "password123", "T"); err != nil {
		t.Fatal(err)
	}
	token := mustLogin(t, ctx, svc)
	if _, err := svc.ExportBackup(ctx, token, "password123", nil); err != nil {
		t.Fatal(err)
	}
	// New password must be the current login password.
	if _, err := svc.ReencryptBackups(ctx, token, "password123", "not-the-login-password"); err != ErrInvalidCredentials {
		t.Fatalf("re-encrypt with a non-login new password: err=%v, want ErrInvalidCredentials", err)
	}
	// Wrong old password: nothing re-encrypted, clear error.
	if _, err := svc.ReencryptBackups(ctx, token, "wrong-old-password", "password123"); err == nil || !strings.Contains(err.Error(), "old password") {
		t.Fatalf("re-encrypt with wrong old password: err=%v", err)
	}
	// Right pair: works (same password both sides is a fresh-salt rewrite).
	res, err := svc.ReencryptBackups(ctx, token, "password123", "password123")
	if err != nil {
		t.Fatalf("re-encrypt: %v", err)
	}
	if res.Reencrypted != 1 {
		t.Fatalf("re-encrypt result = %+v, want 1", res)
	}
}

func TestBackupIncludesAttachmentsAndRestores(t *testing.T) {
	ctx := context.Background()
	svc, database, dir := testFileService(t)
	if _, _, _, err := svc.Register(ctx, "A", "a@example.com", "password123", "T"); err != nil {
		t.Fatal(err)
	}
	token := mustLogin(t, ctx, svc)

	// Chat 1: a small attachment that must travel.
	chat1, err := database.CreateChat(ctx, db.Chat{Title: "with file"})
	if err != nil {
		t.Fatal(err)
	}
	attDir1 := filepath.Join(dir, "attachments", chat1.ID)
	if err := os.MkdirAll(attDir1, 0o755); err != nil {
		t.Fatal(err)
	}
	smallID := db.NewID("att_")
	smallPath := filepath.Join(attDir1, smallID+"-note.txt")
	if err := os.WriteFile(smallPath, []byte("hello attachment"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := database.CreateAttachment(ctx, db.Attachment{
		ID: smallID, ChatID: chat1.ID, Filename: "note.txt", MIME: "text/plain",
		Size: 16, Path: smallPath, TextExtract: "hello attachment",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := database.CreateMessage(ctx, db.ChatMessage{
		ChatID: chat1.ID, Role: "user", Content: "see file", Attachments: []string{smallID},
	}); err != nil {
		t.Fatal(err)
	}
	// Chat 2: attachment row whose file is missing on disk — skipped, listed.
	chat2, err := database.CreateChat(ctx, db.Chat{Title: "missing file"})
	if err != nil {
		t.Fatal(err)
	}
	missingID := db.NewID("att_")
	if _, err := database.CreateAttachment(ctx, db.Attachment{
		ID: missingID, ChatID: chat2.ID, Filename: "gone.txt", MIME: "text/plain",
		Size: 10, Path: filepath.Join(dir, "attachments", chat2.ID, "nope.txt"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := database.CreateMessage(ctx, db.ChatMessage{
		ChatID: chat2.ID, Role: "user", Content: "gone file", Attachments: []string{missingID},
	}); err != nil {
		t.Fatal(err)
	}
	// Chat 3: an oversize attachment — over the 10 MB total cap, skipped, listed.
	chat3, err := database.CreateChat(ctx, db.Chat{Title: "oversize"})
	if err != nil {
		t.Fatal(err)
	}
	attDir3 := filepath.Join(dir, "attachments", chat3.ID)
	if err := os.MkdirAll(attDir3, 0o755); err != nil {
		t.Fatal(err)
	}
	bigID := db.NewID("att_")
	bigPath := filepath.Join(attDir3, bigID+"-big.bin")
	if err := os.WriteFile(bigPath, make([]byte, BackupAttachmentsMaxBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := database.CreateAttachment(ctx, db.Attachment{
		ID: bigID, ChatID: chat3.ID, Filename: "big.bin", MIME: "text/plain",
		Size: BackupAttachmentsMaxBytes + 1, Path: bigPath,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := database.CreateMessage(ctx, db.ChatMessage{
		ChatID: chat3.ID, Role: "user", Content: "big file", Attachments: []string{bigID},
	}); err != nil {
		t.Fatal(err)
	}

	file, err := svc.ExportBackup(ctx, token, "backup-password", nil)
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	snap, _, err := svc.DecryptBackupFile(file, "backup-password")
	if err != nil {
		t.Fatalf("decrypt backup: %v", err)
	}
	if len(snap.Attachments) != 1 || snap.Attachments[0].ID != smallID {
		t.Fatalf("snapshot attachments = %d, want the 1 small file", len(snap.Attachments))
	}
	raw, err := base64.StdEncoding.DecodeString(snap.Attachments[0].Data)
	if err != nil || string(raw) != "hello attachment" {
		t.Fatalf("snapshot attachment data = %q err=%v", raw, err)
	}
	skipped := map[string]bool{}
	for _, id := range snap.SkippedAttachments {
		skipped[id] = true
	}
	if !skipped[missingID] || !skipped[bigID] {
		t.Fatalf("skipped attachments = %v, want missing + oversize ids", snap.SkippedAttachments)
	}

	// Restore on a fresh device: the small file arrives with its
	// bytes; the skipped ones stay referenced by their messages
	// (so the UI can mark them "file not transferred").
	svc2, database2, _ := testFileService(t)
	res, err := svc2.ApplySnapshot(ctx, snap, mustBackupKey(t, file, "backup-password"))
	if err != nil {
		t.Fatalf("apply snapshot: %v", err)
	}
	if res.Attachments != 1 {
		t.Fatalf("apply result attachments = %d, want 1", res.Attachments)
	}
	got, err := database2.GetAttachment(ctx, smallID)
	if err != nil {
		t.Fatalf("restored attachment row: %v", err)
	}
	restored, err := os.ReadFile(got.Path)
	if err != nil || string(restored) != "hello attachment" {
		t.Fatalf("restored file = %q err=%v", restored, err)
	}
	msgs, err := database2.ListMessages(ctx, chat2.ID)
	if err != nil || len(msgs) != 1 || len(msgs[0].Attachments) != 1 || msgs[0].Attachments[0] != missingID {
		t.Fatalf("restored message for the missing file lost its attachment id: %+v err=%v", msgs, err)
	}
}

func TestAutoBackupOnChange(t *testing.T) {
	ctx := context.Background()
	svc, database, dir := testFileService(t)
	if _, _, _, err := svc.Register(ctx, "A", "a@example.com", "password123", "T"); err != nil {
		t.Fatal(err)
	}
	token := mustLogin(t, ctx, svc)

	// No remembered backup key yet: nothing to back up with.
	if ok, err := svc.AutoBackupNow(ctx); ok || err != nil {
		t.Fatalf("auto-backup without a key: ok=%v err=%v", ok, err)
	}
	if _, err := svc.ExportBackup(ctx, token, "backup-password", nil); err != nil {
		t.Fatal(err)
	}
	chat, err := database.CreateChat(ctx, db.Chat{Title: "after export"})
	if err != nil {
		t.Fatal(err)
	}
	svc.NotifyChange()
	st := svc.SyncStatus(ctx)
	if !st.Dirty || !st.AutoBackupReady {
		t.Fatalf("sync status = %+v, want dirty + auto-backup ready", st)
	}
	if !strings.Contains(st.Note, "incremental") {
		t.Fatalf("sync status note %q does not say what incremental sync still lacks", st.Note)
	}
	ok, err := svc.AutoBackupNow(ctx)
	if !ok || err != nil {
		t.Fatalf("auto-backup now: ok=%v err=%v", ok, err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "backups", "auto-backup.json"))
	if err != nil {
		t.Fatal(err)
	}
	var bf BackupFile
	if err := json.Unmarshal(raw, &bf); err != nil {
		t.Fatal(err)
	}
	snap, _, err := svc.DecryptBackupFile(bf, "backup-password")
	if err != nil {
		t.Fatalf("decrypt auto-backup: %v", err)
	}
	found := false
	for _, c := range snap.Chats {
		if c.ID == chat.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("auto-backup snapshot does not contain the chat created after the export")
	}
	if svc.LastAutoBackupAt(ctx) == "" {
		t.Fatal("last auto-backup timestamp was not recorded")
	}
	if st := svc.SyncStatus(ctx); st.Dirty {
		t.Fatal("device is still dirty after a successful auto-backup")
	}
}

func TestEmailSettingsRoundtripAndTestSend(t *testing.T) {
	ctx := context.Background()
	svc, _ := testService(t)
	if _, _, _, err := svc.Register(ctx, "A", "a@example.com", "password123", "T"); err != nil {
		t.Fatal(err)
	}
	token := mustLogin(t, ctx, svc)

	if _, found, _ := svc.GetEmailSettings(ctx); found {
		t.Fatal("email settings found before anything was saved")
	}
	if err := svc.SendTestEmail(ctx, token, "to@example.com"); err == nil || !strings.Contains(err.Error(), "no email provider") {
		t.Fatalf("test send with no config: err=%v", err)
	}
	if err := svc.SaveEmailSettings(ctx, token, EmailSettings{Provider: "pigeon"}, "secret"); err == nil {
		t.Fatal("unknown email provider was accepted")
	}
	if err := svc.SaveEmailSettings(ctx, token, EmailSettings{Provider: EmailProviderSMTP, Port: 587, From: "me@example.com"}, "secret"); err == nil {
		t.Fatal("SMTP without a host was accepted")
	}
	if err := svc.SaveEmailSettings(ctx, token, EmailSettings{
		Provider: EmailProviderSMTP, Host: "127.0.0.1", Port: 1,
		Username: "u", From: "me@example.com",
	}, "s3cret-password"); err != nil {
		t.Fatalf("save SMTP settings: %v", err)
	}
	cfg, found, err := svc.GetEmailSettings(ctx)
	if err != nil || !found || !cfg.HasSecret || cfg.Host != "127.0.0.1" {
		t.Fatalf("stored email settings = %+v found=%v err=%v", cfg, found, err)
	}
	// The test send fails fast (port 1 refuses the connection) and
	// never leaks the secret in its error.
	if err := svc.SendTestEmail(ctx, token, "to@example.com"); err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Fatalf("SMTP test send: err=%v", err)
	}
	// Supabase: the OTP endpoint is called against a local fake
	// Supabase server, which must see the apikey + Bearer headers
	// and the email, and answer 200.
	var gotKey, gotEmail string
	fakeSupabase := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auth/v1/otp" || r.Method != http.MethodPost {
			t.Errorf("supabase: unexpected request %s %s", r.Method, r.URL.Path)
		}
		gotKey = r.Header.Get("apikey")
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotEmail, _ = body["email"].(string)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer fakeSupabase.Close()
	if err := svc.SaveEmailSettings(ctx, token, EmailSettings{
		Provider: EmailProviderSupabase, SupabaseURL: fakeSupabase.URL,
	}, "svc-key"); err != nil {
		t.Fatalf("save Supabase settings: %v", err)
	}
	if err := svc.SendTestEmail(ctx, token, "to@example.com"); err != nil {
		t.Fatalf("Supabase test send: err=%v", err)
	}
	if gotKey != "svc-key" || gotEmail != "to@example.com" {
		t.Errorf("supabase request wrong: key=%q email=%q", gotKey, gotEmail)
	}
	// A Supabase that rejects the OTP is reported honestly.
	badSupabase := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"msg":"invalid email"}`))
	}))
	defer badSupabase.Close()
	if err := svc.SaveEmailSettings(ctx, token, EmailSettings{
		Provider: EmailProviderSupabase, SupabaseURL: badSupabase.URL,
	}, "svc-key"); err != nil {
		t.Fatalf("save Supabase settings (bad): %v", err)
	}
	if err := svc.SendTestEmail(ctx, token, "to@example.com"); err == nil || !strings.Contains(err.Error(), "invalid email") {
		t.Fatalf("Supabase rejection should surface its message: err=%v", err)
	}
}
