package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Continuous sync, as far as it is built in this slice (C24).
//
// GOAL.md asks for automatic sync after pairing: every local change
// is compressed, encrypted on-device and uploaded to the cloud tied
// to the account, on change, every few minutes, and on app close,
// with incremental sync and last-write-wins / per-chat merge. There
// is no central server in Meguri (local auth only), so there is no
// cloud endpoint to push to. What IS built here:
//
//   - Auto-backup on change (debounced): NotifyChange marks the
//     device dirty; a background loop writes a fresh encrypted
//     local backup (<data>/backups/auto-backup.json) every 5
//     minutes while dirty, and at most every 30 minutes even
//     without a dirty mark, using the backup key remembered in
//     memory from the last export/import. A restart forgets the
//     key and auto-backup pauses until the next export/import.
//   - Auto-download on the new device after pairing: pairing
//     already returns the snapshot and the import restores it; the
//     import records the peer origin + last-sync time, visible in
//     SyncStatus.
//   - Restore semantics are last-write-wins per chat row with
//     per-chat message merge (see ApplySnapshot).
//
// What is NOT built (honest LEFTOVER): true incremental push/pull
// between two live devices. That needs a long-lived sync credential
// on the old device (the pair code is single-use by design) plus a
// peer endpoint to fetch row-level deltas from — a new auth surface,
// not a bug fix to the existing one. Until it exists, syncing means:
// pair (or export) once, then carry the latest auto-backup file to
// the other device and import it; the restore merges per chat and
// never deletes local rows.

// AutoBackupInterval is how often the background loop checks whether
// an auto-backup is due (debounced: only while dirty).
const AutoBackupInterval = 5 * time.Minute

// autoBackupMaxStaleness is the longest an auto-backup may go stale
// even without a dirty mark.
const autoBackupMaxStaleness = 30 * time.Minute

// autoBackupFileName is the single rolling auto-backup file in
// <data>/backups/.
const autoBackupFileName = "auto-backup.json"

// syncNote is the honest status note SyncStatus always carries: what
// auto-sync does here, and what still needs a manual step.
const syncNote = "Automatic sync is partial: this device writes an encrypted auto-backup every 5 minutes when anything changed. There is no live incremental push/pull between devices yet — to sync, import the latest backup on the other device; restores merge per chat (last-write-wins per chat row) and never delete local data."

// SyncStatus is the /api/v3/auth/sync/status response.
type SyncStatus struct {
	Paired           bool   `json:"paired"`
	PeerOrigin       string `json:"peer_origin,omitempty"`
	LastSyncAt       string `json:"last_sync_at,omitempty"`
	LastAutoBackupAt string `json:"last_auto_backup_at,omitempty"`
	Dirty            bool   `json:"dirty"`
	AutoBackupReady  bool   `json:"auto_backup_ready"`
	Note             string `json:"note"`
}

const (
	syncPeerSetting     = "auth:sync_peer_origin"
	syncLastSyncSetting = "auth:last_sync_at"
	syncLastAutoSetting = "auth:last_auto_backup_at"
)

// RecordPeer remembers where this device last synced from: the old
// device's origin, supplied with a pair-snapshot import. It is
// metadata only — no credential is stored, so a later pull still
// needs a fresh pairing.
func (s *Service) RecordPeer(ctx context.Context, origin string) error {
	if origin == "" {
		return nil
	}
	if err := s.db.SetSetting(ctx, syncPeerSetting, origin); err != nil {
		return err
	}
	return s.db.SetSetting(ctx, syncLastSyncSetting, time.Now().UTC().Format(time.RFC3339))
}

// SyncStatus reports the pairing/auto-backup state for Settings >
// Account & Sync.
func (s *Service) SyncStatus(ctx context.Context) SyncStatus {
	st := SyncStatus{Note: syncNote}
	if v, found, _ := s.db.GetSetting(ctx, syncPeerSetting); found {
		st.PeerOrigin = v
		st.Paired = v != ""
	}
	if v, found, _ := s.db.GetSetting(ctx, syncLastSyncSetting); found {
		st.LastSyncAt = v
	}
	if v, found, _ := s.db.GetSetting(ctx, syncLastAutoSetting); found {
		st.LastAutoBackupAt = v
	}
	s.syncMu.Lock()
	st.Dirty = s.syncDirty
	s.syncMu.Unlock()
	if k, _ := s.getCachedBackupKey(); len(k) > 0 && s.backupDir() != "" {
		st.AutoBackupReady = true
	}
	return st
}

// LastAutoBackupAt reads the last auto-backup timestamp.
func (s *Service) LastAutoBackupAt(ctx context.Context) string {
	v, _, _ := s.db.GetSetting(ctx, syncLastAutoSetting)
	return v
}

// NotifyChange marks the device dirty (something changed locally)
// and starts the background auto-backup loop on first use. Callers
// are the chat/auth handlers; it never blocks and never fails.
func (s *Service) NotifyChange() {
	s.syncMu.Lock()
	s.syncDirty = true
	start := !s.syncLoopStarted
	s.syncLoopStarted = true
	s.syncMu.Unlock()
	if start {
		go s.autoBackupLoop()
	}
}

// AutoBackupNow writes an auto-backup right away (used by the
// backup-now endpoint and, in serve3, by the app-close hook). It
// returns false when there is nothing to back up with yet (no
// account, no remembered backup key, or no data directory) — the
// caller then reports auto_backup_ready=false instead of an error.
func (s *Service) AutoBackupNow(ctx context.Context) (bool, error) {
	return s.autoBackupOnce(ctx, true)
}

// autoBackupLoop ticks every AutoBackupInterval and writes an
// auto-backup while dirty, or when the last one is older than
// autoBackupMaxStaleness. It stops only when the process exits;
// serve3's shutdown hook should call AutoBackupNow once more.
func (s *Service) autoBackupLoop() {
	t := time.NewTicker(AutoBackupInterval)
	defer t.Stop()
	for range t.C {
		_, _ = s.autoBackupOnce(context.Background(), false)
	}
}

// autoBackupOnce writes <data>/backups/auto-backup.json when due.
// force ignores the dirty/staleness checks (explicit backup-now).
func (s *Service) autoBackupOnce(ctx context.Context, force bool) (bool, error) {
	dir := s.backupDir()
	if dir == "" {
		return false, nil
	}
	key, salt := s.getCachedBackupKey()
	if len(key) == 0 {
		return false, nil
	}
	if !force {
		s.syncMu.Lock()
		dirty := s.syncDirty
		s.syncMu.Unlock()
		last := s.LastAutoBackupAt(ctx)
		stale := true
		if last != "" {
			if t, err := time.Parse(time.RFC3339, last); err == nil {
				stale = time.Since(t) > autoBackupMaxStaleness
			}
		}
		if !dirty && !stale {
			return false, nil
		}
	}
	user, err := s.firstUser(ctx)
	if err != nil {
		return false, nil // no account yet: nothing to back up
	}
	data, err := s.buildSnapshotBytes(ctx, user, key, nil)
	if err != nil {
		return false, fmt.Errorf("auth: auto-backup snapshot: %w", err)
	}
	raw, err := json.Marshal(BackupFile{
		Format: "meguri-backup-file-v1",
		Salt:   base64.StdEncoding.EncodeToString(salt),
		Data:   data,
	})
	if err != nil {
		return false, fmt.Errorf("auth: auto-backup marshal: %w", err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, fmt.Errorf("auth: auto-backup dir: %w", err)
	}
	tmp := filepath.Join(dir, "."+autoBackupFileName+".tmp")
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return false, fmt.Errorf("auth: auto-backup write: %w", err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, autoBackupFileName)); err != nil {
		_ = os.Remove(tmp)
		return false, fmt.Errorf("auth: auto-backup rename: %w", err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_ = s.db.SetSetting(ctx, syncLastAutoSetting, now)
	_ = s.db.SetSetting(ctx, "auth:last_backup_at", now)
	s.syncMu.Lock()
	s.syncDirty = false
	s.syncMu.Unlock()
	return true, nil
}
