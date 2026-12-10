package auth

import (
	"context"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/21xthSerenade/meguri/internal/db"
)

// pairDevices registers an account on oldSvc, pairs newSvc to it with
// the 6-digit code, imports the snapshot on newSvc and stores the peer
// grant there. It returns the grant + raw secret the pair issued.
func pairDevices(t *testing.T, oldSvc, newSvc *Service) (SyncCredentialGrant, []byte) {
	t.Helper()
	ctx := context.Background()
	user, _, token, err := oldSvc.Register(ctx, "Arief", "arief@example.com", "password123", "Test")
	if err != nil {
		t.Fatalf("register on old device: %v", err)
	}
	info, err := oldSvc.GeneratePair(ctx, token)
	if err != nil {
		t.Fatalf("generate pair: %v", err)
	}
	res, err := oldSvc.RedeemPair(ctx, info.Code, "", "TestDevice")
	if err != nil {
		t.Fatalf("redeem pair: %v", err)
	}
	snap, key, err := oldSvc.DecryptPairSnapshot(res.Snapshot, info.Code)
	if err != nil {
		t.Fatalf("decrypt pair snapshot: %v", err)
	}
	if snap.SyncCredential == nil {
		t.Fatal("pair snapshot has no sync credential grant")
	}
	if _, err := newSvc.ApplySnapshot(ctx, snap, key); err != nil {
		t.Fatalf("apply snapshot on new device: %v", err)
	}
	if err := newSvc.StorePeer(ctx, "http://127.0.0.1:9", *snap.SyncCredential); err != nil {
		t.Fatalf("store peer: %v", err)
	}
	secret, err := hex.DecodeString(snap.SyncCredential.Secret)
	if err != nil || len(secret) != 32 {
		t.Fatalf("grant secret is not 32 bytes: %v", err)
	}
	if snap.User.ID != user.ID {
		t.Fatalf("snapshot user %q, want %q", snap.User.ID, user.ID)
	}
	return *snap.SyncCredential, secret
}

func TestPairIssuesSyncGrant(t *testing.T) {
	ctx := context.Background()
	oldSvc, _, _ := testFileService(t)
	newSvc, _, _ := testFileService(t)
	grant, secret := pairDevices(t, oldSvc, newSvc)

	// The issuing device lists the credential (no secret in the view).
	user, err := oldSvc.firstUser(ctx)
	if err != nil {
		t.Fatalf("first user: %v", err)
	}
	issued, err := oldSvc.ListIssuedCredentials(ctx, user.ID)
	if err != nil || len(issued) != 1 {
		t.Fatalf("issued credentials = %v, err %v, want 1", issued, err)
	}
	if issued[0].ID != grant.CredentialID || issued[0].DeviceLabel != "TestDevice" || issued[0].Revoked {
		t.Fatalf("issued credential = %+v, want id %q label TestDevice not revoked", issued[0], grant.CredentialID)
	}
	// The credential authenticates, with the secret as the delta key.
	header := grant.CredentialID + ":" + hex.EncodeToString(secret)
	if _, _, err := oldSvc.AuthenticateSyncCredential(ctx, header); err != nil {
		t.Fatalf("authenticate issued credential: %v", err)
	}
	// A wrong secret fails, and the error does not say which half.
	bad := make([]byte, 32)
	copy(bad, secret)
	bad[0] ^= 0xff
	if _, _, err := oldSvc.AuthenticateSyncCredential(ctx, grant.CredentialID+":"+hex.EncodeToString(bad)); err != ErrSyncCredential {
		t.Fatalf("wrong secret error = %v, want ErrSyncCredential", err)
	}
	if _, _, err := oldSvc.AuthenticateSyncCredential(ctx, "nonsense"); err != ErrSyncCredential {
		t.Fatalf("malformed header error = %v, want ErrSyncCredential", err)
	}
	// Revocation is immediate and distinct.
	if err := oldSvc.RevokeIssuedCredential(ctx, user.ID, grant.CredentialID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if _, _, err := oldSvc.AuthenticateSyncCredential(ctx, header); err != ErrSyncCredentialRevoked {
		t.Fatalf("revoked credential error = %v, want ErrSyncCredentialRevoked", err)
	}
	// The new device holds the peer; forgetting is idempotent.
	peers, err := newSvc.ListPeers(ctx)
	if err != nil || len(peers) != 1 || peers[0].Origin != "http://127.0.0.1:9" {
		t.Fatalf("peers = %v, err %v, want 1 peer at http://127.0.0.1:9", peers, err)
	}
	if err := newSvc.ForgetPeer(ctx, grant.CredentialID); err != nil {
		t.Fatalf("forget peer: %v", err)
	}
	if err := newSvc.ForgetPeer(ctx, grant.CredentialID); err != nil {
		t.Fatalf("forget peer twice: %v", err)
	}
	if peers, _ := newSvc.ListPeers(ctx); len(peers) != 0 {
		t.Fatalf("peers after forget = %v, want none", peers)
	}
}

func TestDeltaRoundtripAndIncremental(t *testing.T) {
	ctx := context.Background()
	oldSvc, oldDB, _ := testFileService(t)
	newSvc, newDB, _ := testFileService(t)
	_, secret := pairDevices(t, oldSvc, newSvc)

	// Data on the old device after pairing: a chat + 2 messages, a
	// memory, a syncable setting, and two settings that must NOT sync.
	chat, err := oldDB.CreateChat(ctx, db.Chat{Title: "Rencana Jepang", Model: "auto"})
	if err != nil {
		t.Fatalf("create chat: %v", err)
	}
	if _, err := oldDB.CreateMessage(ctx, db.ChatMessage{ChatID: chat.ID, Role: "user", Content: "halo"}); err != nil {
		t.Fatalf("create message 1: %v", err)
	}
	if _, err := oldDB.CreateMessage(ctx, db.ChatMessage{ChatID: chat.ID, Role: "assistant", Content: "halo juga"}); err != nil {
		t.Fatalf("create message 2: %v", err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if err := oldDB.UpsertMemoryRow(ctx, db.MemoryRow{ID: "mem_1", Kind: "fact", Content: "Arief suka sakura", Status: "active", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("upsert memory: %v", err)
	}
	if err := oldDB.SetSetting(ctx, "translator:auto", "true"); err != nil {
		t.Fatalf("set syncable setting: %v", err)
	}
	if err := oldDB.SetSetting(ctx, "auth:test_excluded", "nope"); err != nil {
		t.Fatalf("set auth setting: %v", err)
	}
	if err := oldDB.SetSetting(ctx, "mitm:config", `{"enabled":true}`); err != nil {
		t.Fatalf("set mitm setting: %v", err)
	}

	// Full delta (since zero) to the new device.
	data, exportedAt, err := oldSvc.BuildDelta(ctx, time.Time{}, secret)
	if err != nil {
		t.Fatalf("build full delta: %v", err)
	}
	delta, err := newSvc.DecryptDelta(data, secret)
	if err != nil {
		t.Fatalf("decrypt delta: %v", err)
	}
	res, err := newSvc.ApplyDelta(ctx, delta, secret)
	if err != nil {
		t.Fatalf("apply full delta: %v", err)
	}
	if res.Chats != 1 || res.Messages != 2 || res.Memories != 1 {
		t.Fatalf("apply result = %+v, want chats=1 messages=2 memories=1", res)
	}
	got, err := newDB.GetChat(ctx, chat.ID)
	if err != nil || got.Title != "Rencana Jepang" {
		t.Fatalf("new device chat = %+v, err %v", got, err)
	}
	if msgs, _ := newDB.ListMessages(ctx, chat.ID); len(msgs) != 2 {
		t.Fatalf("new device messages = %d, want 2", len(msgs))
	}
	if v, found, _ := newDB.GetSetting(ctx, "translator:auto"); !found || v != "true" {
		t.Fatalf("syncable setting on new device = %q found=%v, want true", v, found)
	}
	if _, found, _ := newDB.GetSetting(ctx, "auth:test_excluded"); found {
		t.Fatal("auth: setting synced, want it excluded from deltas")
	}
	if _, found, _ := newDB.GetSetting(ctx, "mitm:config"); found {
		t.Fatal("mitm:config synced, want it excluded from deltas")
	}

	// Incremental: one more message on the old device, then a delta
	// since the last export minus the client overlap (2s).
	if _, err := oldDB.CreateMessage(ctx, db.ChatMessage{ChatID: chat.ID, Role: "user", Content: "lanjut"}); err != nil {
		t.Fatalf("create message 3: %v", err)
	}
	data2, _, err := oldSvc.BuildDelta(ctx, exportedAt.Add(-2*time.Second), secret)
	if err != nil {
		t.Fatalf("build incremental delta: %v", err)
	}
	delta2, err := newSvc.DecryptDelta(data2, secret)
	if err != nil {
		t.Fatalf("decrypt incremental delta: %v", err)
	}
	res2, err := newSvc.ApplyDelta(ctx, delta2, secret)
	if err != nil {
		t.Fatalf("apply incremental delta: %v", err)
	}
	if res2.Messages != 1 {
		t.Fatalf("incremental apply messages = %d, want exactly the 1 new message: %+v", res2.Messages, res2)
	}
	if msgs, _ := newDB.ListMessages(ctx, chat.ID); len(msgs) != 3 {
		t.Fatalf("new device messages after incremental sync = %d, want 3", len(msgs))
	}
	// An empty delta (nothing changed since now) applies nothing.
	data3, _, err := oldSvc.BuildDelta(ctx, time.Now().UTC(), secret)
	if err != nil {
		t.Fatalf("build empty delta: %v", err)
	}
	delta3, _ := newSvc.DecryptDelta(data3, secret)
	res3, err := newSvc.ApplyDelta(ctx, delta3, secret)
	if err != nil {
		t.Fatalf("apply empty delta: %v", err)
	}
	if res3.Chats != 0 || res3.Messages != 0 || res3.Settings != 0 {
		t.Fatalf("empty delta applied %+v, want all zeros", res3)
	}

	// Deletions do NOT propagate: delete the chat on the old device,
	// sync again, and the new device keeps its copy.
	if err := oldDB.DeleteChat(ctx, chat.ID); err != nil {
		t.Fatalf("delete chat on old device: %v", err)
	}
	data4, _, err := oldSvc.BuildDelta(ctx, time.Time{}, secret)
	if err != nil {
		t.Fatalf("build delta after delete: %v", err)
	}
	delta4, _ := newSvc.DecryptDelta(data4, secret)
	if _, err := newSvc.ApplyDelta(ctx, delta4, secret); err != nil {
		t.Fatalf("apply delta after delete: %v", err)
	}
	if _, err := newDB.GetChat(ctx, chat.ID); err != nil {
		t.Fatalf("new device lost the chat after the old device deleted it: %v", err)
	}
}

func TestDeltaLastWriteWins(t *testing.T) {
	ctx := context.Background()
	oldSvc, _, _ := testFileService(t)
	newSvc, newDB, _ := testFileService(t)
	_, secret := pairDevices(t, oldSvc, newSvc)

	// Same chat id on both devices, different titles and edit times:
	// the old device's copy is older.
	base := time.Now().UTC().Add(-time.Hour)
	oldChat := db.Chat{ID: "chat_lww", Title: "Judul lama", Model: "auto", AgentMode: "auto", CreatedAt: base, UpdatedAt: base}
	newChat := db.Chat{ID: "chat_lww", Title: "Judul baru", Model: "auto", AgentMode: "auto", CreatedAt: base, UpdatedAt: base.Add(10 * time.Second)}
	if err := oldSvc.db.RestoreChatRow(ctx, oldChat); err != nil {
		t.Fatalf("seed old chat: %v", err)
	}
	if err := newSvc.db.RestoreChatRow(ctx, newChat); err != nil {
		t.Fatalf("seed new chat: %v", err)
	}
	// Old -> new: the older title loses, and is reported skipped.
	data, _, err := oldSvc.BuildDelta(ctx, time.Time{}, secret)
	if err != nil {
		t.Fatalf("build delta: %v", err)
	}
	delta, _ := newSvc.DecryptDelta(data, secret)
	res, err := newSvc.ApplyDelta(ctx, delta, secret)
	if err != nil {
		t.Fatalf("apply delta: %v", err)
	}
	if res.Chats != 0 {
		t.Fatalf("older chat applied, want it skipped: %+v", res)
	}
	found := false
	for _, id := range res.SkippedOlder {
		if id == "chat:chat_lww" {
			found = true
		}
	}
	if !found {
		t.Fatalf("skipped_older = %v, want chat:chat_lww", res.SkippedOlder)
	}
	if got, _ := newDB.GetChat(ctx, "chat_lww"); got.Title != "Judul baru" {
		t.Fatalf("new device title = %q, want Judul baru", got.Title)
	}
	// New -> old: the newer title wins on the old device.
	data2, _, err := newSvc.BuildDelta(ctx, time.Time{}, secret)
	if err != nil {
		t.Fatalf("build reverse delta: %v", err)
	}
	delta2, _ := oldSvc.DecryptDelta(data2, secret)
	res2, err := oldSvc.ApplyDelta(ctx, delta2, secret)
	if err != nil {
		t.Fatalf("apply reverse delta: %v", err)
	}
	if res2.Chats != 1 {
		t.Fatalf("newer chat not applied: %+v", res2)
	}
}

func TestDeltaWrongAccountRejected(t *testing.T) {
	ctx := context.Background()
	oldSvc, _, _ := testFileService(t)
	newSvc, _, _ := testFileService(t)
	_, secret := pairDevices(t, oldSvc, newSvc)

	// A third device with a DIFFERENT account must reject the delta.
	otherSvc, _, _ := testFileService(t)
	if _, _, _, err := otherSvc.Register(ctx, "Other", "other@example.com", "password123", "Test"); err != nil {
		t.Fatalf("register third device: %v", err)
	}
	data, _, err := oldSvc.BuildDelta(ctx, time.Time{}, secret)
	if err != nil {
		t.Fatalf("build delta: %v", err)
	}
	delta, err := otherSvc.DecryptDelta(data, secret)
	if err != nil {
		t.Fatalf("decrypt delta on third device: %v", err)
	}
	if _, err := otherSvc.ApplyDelta(ctx, delta, secret); err == nil || !strings.Contains(err.Error(), "different account") {
		t.Fatalf("delta from another account applied, err = %v", err)
	}
}

func TestBuildDeltaWithoutAccount(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := testFileService(t)
	if _, _, err := svc.BuildDelta(ctx, time.Time{}, make([]byte, 32)); err != ErrNoAccount {
		t.Fatalf("build delta without account = %v, want ErrNoAccount", err)
	}
}
