package db

import (
	"context"
	"testing"
	"time"
)

func TestAuthSessions(t *testing.T) {
	ctx := context.Background()
	d, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.CreateLocalUser(ctx, LocalUser{ID: "u1", Email: "a@example.com", PasswordHash: "hash"}); err != nil {
		t.Fatal(err)
	}
	sess := AuthSession{
		ID: "s1", UserID: "u1", TokenHash: "tokhash", DeviceLabel: "Test",
		ExpiresAt: time.Now().Add(time.Hour),
	}
	if err := d.CreateAuthSession(ctx, sess); err != nil {
		t.Fatalf("create session: %v", err)
	}
	got, err := d.GetAuthSessionByTokenHash(ctx, "tokhash")
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if got.UserID != "u1" || got.DeviceLabel != "Test" {
		t.Fatalf("session: %+v", got)
	}
	if err := d.TouchAuthSession(ctx, "s1"); err != nil {
		t.Fatalf("touch: %v", err)
	}
	if err := d.DeleteAuthSession(ctx, "s1"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := d.GetAuthSessionByTokenHash(ctx, "tokhash"); err == nil {
		t.Fatal("session still there after delete")
	}
	// Expired sessions are cleaned up.
	expired := AuthSession{
		ID: "s2", UserID: "u1", TokenHash: "oldhash",
		ExpiresAt: time.Now().Add(-time.Hour),
	}
	if err := d.CreateAuthSession(ctx, expired); err != nil {
		t.Fatal(err)
	}
	if err := d.DeleteExpiredAuthSessions(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := d.GetAuthSessionByTokenHash(ctx, "oldhash"); err == nil {
		t.Fatal("expired session survived cleanup")
	}
}

func TestAuthPairTokens(t *testing.T) {
	ctx := context.Background()
	d, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.CreateLocalUser(ctx, LocalUser{ID: "u1", Email: "a@example.com", PasswordHash: "hash"}); err != nil {
		t.Fatal(err)
	}
	tok := AuthPairToken{
		ID: "p1", UserID: "u1", CodeHash: "codehash", Token: "tok-1",
		ExpiresAt: time.Now().Add(5 * time.Minute),
	}
	if err := d.CreateAuthPairToken(ctx, tok); err != nil {
		t.Fatalf("create pair token: %v", err)
	}
	active, err := d.ListActivePairTokens(ctx, "u1")
	if err != nil || len(active) != 1 {
		t.Fatalf("active: %v %v", active, err)
	}
	all, err := d.ListAllActivePairTokens(ctx)
	if err != nil || len(all) != 1 {
		t.Fatalf("all active: %v %v", all, err)
	}
	// Burn: delete active, then nothing is left.
	if err := d.DeleteActivePairTokensForUser(ctx, "u1"); err != nil {
		t.Fatal(err)
	}
	active, err = d.ListActivePairTokens(ctx, "u1")
	if err != nil || len(active) != 0 {
		t.Fatalf("active after burn: %v %v", active, err)
	}
	// Expired tokens are cleaned up.
	expired := AuthPairToken{
		ID: "p2", UserID: "u1", CodeHash: "h2", Token: "tok-2",
		ExpiresAt: time.Now().Add(-time.Minute),
	}
	if err := d.CreateAuthPairToken(ctx, expired); err != nil {
		t.Fatal(err)
	}
	if err := d.DeleteExpiredPairTokens(ctx); err != nil {
		t.Fatal(err)
	}
	if all, err := d.ListAllActivePairTokens(ctx); err != nil || len(all) != 0 {
		t.Fatalf("expired token survived: %v %v", all, err)
	}
}
