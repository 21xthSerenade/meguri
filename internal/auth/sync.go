package auth

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/21xthSerenade/meguri/internal/db"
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
//   - Incremental push/pull between paired devices (C24, see
//     delta.go): after pairing, the new device holds a long-lived
//     sync credential and periodically pulls the peer's delta
//     (rows changed since the last pull) and pushes its own delta,
//     both encrypted under the sync secret. Conflicts resolve
//     last-write-wins per row, messages merge per chat, and local
//     SQLite stays the source of truth when the peer is offline
//     (the attempt is recorded and retried on the next tick).
//
// What is NOT built (honest LEFTOVER): deletions do not propagate
// (a chat deleted on one device stays on the other — same as a
// snapshot restore, which never deletes local rows), usage_events
// do not travel (only the quota snapshots that summarise them),
// and there is still no cloud relay: both devices must be on the
// same LAN (or reachable over SSH port-forwarding) for a sync
// cycle to reach the peer.

// AutoBackupInterval is how often the background loop checks whether
// an auto-backup is due (debounced: only while dirty).
const AutoBackupInterval = 5 * time.Minute

// SyncInterval is how often the periodic peer sync runs: pull the
// peer's delta, then push the local delta, for every paired peer.
const SyncInterval = 5 * time.Minute

// syncRequestTimeout bounds one pull or push request to a peer.
const syncRequestTimeout = 30 * time.Second

// autoBackupMaxStaleness is the longest an auto-backup may go stale
// even without a dirty mark.
const autoBackupMaxStaleness = 30 * time.Minute

// autoBackupFileName is the single rolling auto-backup file in
// <data>/backups/.
const autoBackupFileName = "auto-backup.json"

// syncNote is the honest status note SyncStatus always carries: what
// automatic sync does here, and what still needs a manual step.
const syncNote = "Incremental sync is on when a peer is paired: this device pulls the peer's changed rows and pushes its own every 5 minutes (incremental deltas, not the whole file) and on demand, encrypted with the per-device sync credential issued at pairing. Deletions do not propagate and both devices must be reachable on the same network; when the peer is offline this device keeps working from its local data and retries later."

// SyncStatus is the /api/v3/auth/sync/status response.
type SyncStatus struct {
	Paired           bool   `json:"paired"`
	PeerOrigin       string `json:"peer_origin,omitempty"`
	LastSyncAt       string `json:"last_sync_at,omitempty"`
	LastAutoBackupAt string `json:"last_auto_backup_at,omitempty"`
	Dirty            bool   `json:"dirty"`
	AutoBackupReady  bool   `json:"auto_backup_ready"`
	// Incremental is true once this device holds a peer credential:
	// periodic pull/push is actually configured, not just possible.
	Incremental bool               `json:"incremental"`
	Peers       []SyncPeerInfo     `json:"peers,omitempty"`
	Issued      []IssuedCredential `json:"issued_credentials,omitempty"`
	Note        string             `json:"note"`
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
	if peers, err := s.ListPeers(ctx); err == nil && len(peers) > 0 {
		st.Peers = peers
		st.Incremental = true
		st.Paired = true
		if st.PeerOrigin == "" {
			st.PeerOrigin = peers[0].Origin
		}
		// LastSyncAt is the newest successful peer sync, when the
		// legacy pair timestamp does not already say more.
		newest := st.LastSyncAt
		for _, p := range peers {
			if p.LastSyncAt > newest {
				newest = p.LastSyncAt
			}
		}
		st.LastSyncAt = newest
	}
	if user, err := s.firstUser(ctx); err == nil {
		if issued, err := s.ListIssuedCredentials(ctx, user.ID); err == nil && len(issued) > 0 {
			st.Issued = issued
		}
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
	data, err := s.buildSnapshotBytes(ctx, user, key, nil, nil)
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

// --- incremental peer sync client (C24) ---

// SyncPeerReport is one peer's result inside a SyncReport.
type SyncPeerReport struct {
	CredentialID string      `json:"credential_id"`
	Origin       string      `json:"origin"`
	Pulled       DeltaResult `json:"pulled"`
	Pushed       DeltaResult `json:"pushed"`
	Error        string      `json:"error,omitempty"`
}

// SyncReport is what SyncNow returns (and the sync-now endpoint
// answers with): one entry per paired peer.
type SyncReport struct {
	Peers []SyncPeerReport `json:"peers"`
}

// DeltaEnvelope is the wire form of a delta in both directions:
// the encrypted blob plus the sender's export time (the receiver's
// next pull watermark is derived from it).
type DeltaEnvelope struct {
	Format     string `json:"format"`
	Data       string `json:"data"`
	ExportedAt string `json:"exported_at"`
}

// StartSyncLoop starts the periodic peer-sync loop (once): an
// immediate sync attempt, then one every SyncInterval. A peer that
// is offline just records its last error and is retried next tick;
// local data stays the source of truth meanwhile. The loop stops
// when ctx is cancelled (serve3 shutdown).
func (s *Service) StartSyncLoop(ctx context.Context) {
	s.syncMu.Lock()
	if s.syncClientLoopStarted {
		s.syncMu.Unlock()
		return
	}
	s.syncClientLoopStarted = true
	s.syncMu.Unlock()
	go func() {
		_, _ = s.SyncNow(ctx)
		t := time.NewTicker(SyncInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				_, _ = s.SyncNow(ctx)
			}
		}
	}()
}

// SyncNow runs one pull+push cycle for every paired peer: pull the
// peer's delta since the last pull, apply it, then push the local
// delta since the last push. A cycle never runs twice at once; a
// second caller gets an error instead of interleaving with the
// first. One peer failing never blocks the others, and a failed
// phase never advances that phase's watermark, so the next cycle
// retries exactly the rows it missed.
func (s *Service) SyncNow(ctx context.Context) (SyncReport, error) {
	s.syncMu.Lock()
	if s.syncRunning {
		s.syncMu.Unlock()
		return SyncReport{}, ErrSyncBusy
	}
	s.syncRunning = true
	s.syncMu.Unlock()
	defer func() {
		s.syncMu.Lock()
		s.syncRunning = false
		s.syncMu.Unlock()
	}()
	peers, err := s.db.ListSyncPeers(ctx)
	if err != nil {
		return SyncReport{}, err
	}
	report := SyncReport{Peers: []SyncPeerReport{}}
	for _, peer := range peers {
		pr := SyncPeerReport{CredentialID: peer.CredentialID, Origin: peer.Origin}
		secret, err := s.peerSecret(peer)
		if err != nil {
			pr.Error = err.Error()
			report.Peers = append(report.Peers, pr)
			_ = s.recordPeerSyncResult(ctx, peer, time.Time{}, time.Time{}, time.Time{}, pr.Error)
			continue
		}
		pulled, exportedAt, pullErr := s.pullFromPeer(ctx, peer, secret)
		if pullErr != nil {
			pr.Error = pullErr.Error()
			report.Peers = append(report.Peers, pr)
			_ = s.recordPeerSyncResult(ctx, peer, time.Time{}, time.Time{}, time.Time{}, pr.Error)
			continue
		}
		pr.Pulled = pulled
		// The pull succeeded: advance the pull watermark to the
		// peer's export time minus the overlap (never past it, so
		// rows edited in the same second are re-sent, not lost).
		lastPull := exportedAt.Add(-watermarkOverlap)
		_ = s.recordPeerSyncResult(ctx, peer, lastPull, time.Time{}, time.Now().UTC(), "")
		pushed, pushErr := s.pushToPeer(ctx, peer, secret)
		if pushErr != nil {
			pr.Error = pushErr.Error()
			report.Peers = append(report.Peers, pr)
			continue
		}
		pr.Pushed = pushed
		_ = s.RecordPeer(ctx, peer.Origin)
		report.Peers = append(report.Peers, pr)
	}
	return report, nil
}

var ErrSyncBusy = fmt.Errorf("auth: a sync cycle is already running — try again in a moment")

// recordPeerSyncResult persists one peer's progress. Zero times mean
// "keep the stored value"; a non-empty error is stored as last_error
// and clears last_sync_at's claim of success only when nothing
// succeeded (the caller passes a zero lastSync in that case).
func (s *Service) recordPeerSyncResult(ctx context.Context, peer db.SyncPeer, lastPull, lastPush, lastSync time.Time, lastError string) error {
	current, err := s.db.GetSyncPeer(ctx, peer.CredentialID)
	if err != nil {
		return err
	}
	if lastPull.IsZero() {
		lastPull = current.LastPullAt
	}
	if lastPush.IsZero() {
		lastPush = current.LastPushAt
	}
	if lastSync.IsZero() {
		lastSync = current.LastSyncAt
	}
	return s.db.UpdateSyncPeerProgress(ctx, peer.CredentialID, lastPull, lastPush, lastSync, lastError)
}

// pullFromPeer fetches the peer's delta since the last pull and
// applies it. It returns the apply counts and the peer's export
// time (the next pull watermark is derived from it).
func (s *Service) pullFromPeer(ctx context.Context, peer db.SyncPeer, secret []byte) (DeltaResult, time.Time, error) {
	origin, err := syncPeerOrigin(peer.Origin)
	if err != nil {
		return DeltaResult{}, time.Time{}, err
	}
	u := origin + "/api/v3/auth/sync/delta"
	if !peer.LastPullAt.IsZero() {
		u += "?since=" + url.QueryEscape(peer.LastPullAt.UTC().Format(time.RFC3339))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return DeltaResult{}, time.Time{}, fmt.Errorf("auth: sync pull request: %w", err)
	}
	req.Header.Set(SyncCredentialHeader, peer.CredentialID+":"+hex.EncodeToString(secret))
	client := &http.Client{Timeout: syncRequestTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return DeltaResult{}, time.Time{}, fmt.Errorf("auth: sync pull from %s: %w", peer.Origin, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return DeltaResult{}, time.Time{}, fmt.Errorf("auth: sync pull read: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return DeltaResult{}, time.Time{}, fmt.Errorf("auth: sync pull from %s: %s", peer.Origin, syncErrorBody(resp.StatusCode, raw))
	}
	var env DeltaEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return DeltaResult{}, time.Time{}, fmt.Errorf("auth: sync pull: invalid response from %s", peer.Origin)
	}
	if env.Format != DeltaFormat {
		return DeltaResult{}, time.Time{}, fmt.Errorf("auth: sync pull: peer %s answered with format %q", peer.Origin, env.Format)
	}
	delta, err := s.DecryptDelta(env.Data, secret)
	if err != nil {
		return DeltaResult{}, time.Time{}, err
	}
	res, err := s.ApplyDelta(ctx, delta, secret)
	if err != nil {
		return DeltaResult{}, time.Time{}, fmt.Errorf("auth: sync pull apply: %w", err)
	}
	exportedAt, _ := time.Parse(time.RFC3339, env.ExportedAt)
	if exportedAt.IsZero() {
		exportedAt = delta.ExportedAt
	}
	if exportedAt.IsZero() {
		exportedAt = time.Now().UTC()
	}
	return res, exportedAt, nil
}

// pushToPeer builds the local delta since the last push and sends it
// to the peer. It returns the peer's apply counts.
func (s *Service) pushToPeer(ctx context.Context, peer db.SyncPeer, secret []byte) (DeltaResult, error) {
	origin, err := syncPeerOrigin(peer.Origin)
	if err != nil {
		return DeltaResult{}, err
	}
	data, exportedAt, err := s.BuildDelta(ctx, peer.LastPushAt, secret)
	if err != nil {
		return DeltaResult{}, fmt.Errorf("auth: sync push build: %w", err)
	}
	body, err := json.Marshal(DeltaEnvelope{Format: DeltaFormat, Data: data, ExportedAt: exportedAt.Format(time.RFC3339)})
	if err != nil {
		return DeltaResult{}, fmt.Errorf("auth: sync push marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/api/v3/auth/sync/delta", bytes.NewReader(body))
	if err != nil {
		return DeltaResult{}, fmt.Errorf("auth: sync push request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(SyncCredentialHeader, peer.CredentialID+":"+hex.EncodeToString(secret))
	client := &http.Client{Timeout: syncRequestTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return DeltaResult{}, fmt.Errorf("auth: sync push to %s: %w", peer.Origin, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return DeltaResult{}, fmt.Errorf("auth: sync push read: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return DeltaResult{}, fmt.Errorf("auth: sync push to %s: %s", peer.Origin, syncErrorBody(resp.StatusCode, raw))
	}
	var out struct {
		Applied DeltaResult `json:"applied"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return DeltaResult{}, fmt.Errorf("auth: sync push: invalid response from %s", peer.Origin)
	}
	// The push succeeded: advance the push watermark to the build
	// time minus the overlap (rows edited while building are
	// re-sent next time, not lost).
	lastPush := exportedAt.Add(-watermarkOverlap)
	_ = s.recordPeerSyncResult(ctx, peer, time.Time{}, lastPush, time.Now().UTC(), "")
	return out.Applied, nil
}

// syncPeerOrigin validates a stored peer origin: http(s) only, no
// credentials in the URL, no trailing slash. A stored origin is
// user-supplied at pairing time, so it is checked on every use.
func syncPeerOrigin(origin string) (string, error) {
	origin = strings.TrimSpace(origin)
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return "", fmt.Errorf("auth: peer origin %q is not a usable http(s) address — pair again with the peer's address", origin)
	}
	return strings.TrimSuffix(u.String(), "/"), nil
}

// syncErrorBody turns a peer error response into a short message.
func syncErrorBody(status int, raw []byte) string {
	var body struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &body); err == nil && body.Error.Message != "" {
		return fmt.Sprintf("HTTP %d: %s", status, body.Error.Message)
	}
	msg := strings.TrimSpace(string(raw))
	if len(msg) > 200 {
		msg = msg[:200]
	}
	if msg == "" {
		return fmt.Sprintf("HTTP %d", status)
	}
	return fmt.Sprintf("HTTP %d: %s", status, msg)
}
