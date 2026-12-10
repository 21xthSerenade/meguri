// Auth/Sync HTTP surface (v0.3.0 Auth/Sync slice): local register /
// login / logout, seed-phrase recovery, device pairing (QR + 6-digit
// code, one token, 5 minutes, single use), and encrypted backup /
// restore. No central server, no email verification: register
// completes immediately and everything lives in local SQLite.
//
// The dashboard gate (authGate in api.go) requires a session for
// /api/v3/* once a local account exists; the /api/v3/auth/*
// endpoints themselves and /api/v3/health stay public so the UI can
// show the login gate, and /v1/* stays localhost-only as before.
package api

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/21xthSerenade/meguri/internal/auth"
	"github.com/21xthSerenade/meguri/internal/mdns"
	"github.com/skip2/go-qrcode"
)

// SetAuth wires the local-auth service after construction (same
// pattern as SetMemory/SetAgent). A nil service means auth is not
// wired: the /api/v3/auth/* endpoints answer 503 and the gate stays
// open, so existing tests and unwired builds keep working.
func (s *Server) SetAuth(svc *auth.Service) { s.Auth = svc }

func (s *Server) requireAuth(w http.ResponseWriter) bool {
	if s.Auth == nil {
		writeError(w, http.StatusServiceUnavailable, "auth_unavailable", "local auth is not configured on this server")
		return false
	}
	return true
}

// authError maps auth errors to HTTP statuses. Messages are passed
// through as-is: they are written for the user (wrong code, wrong
// account, session expired), not for a log.
func authError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, auth.ErrSyncCredential):
		writeError(w, http.StatusUnauthorized, "invalid_sync_credential", err.Error())
	case errors.Is(err, auth.ErrSyncCredentialRevoked):
		writeError(w, http.StatusUnauthorized, "sync_credential_revoked", err.Error())
	case errors.Is(err, auth.ErrSyncBusy):
		writeError(w, http.StatusConflict, "sync_busy", err.Error())
	case errors.Is(err, auth.ErrInvalidCredentials) || errors.Is(err, auth.ErrSeedMismatch):
		writeError(w, http.StatusUnauthorized, "invalid_credentials", err.Error())
	case errors.Is(err, auth.ErrAccountExists):
		writeError(w, http.StatusConflict, "account_exists", err.Error())
	case errors.Is(err, auth.ErrNoActiveToken):
		writeError(w, http.StatusNotFound, "no_active_token", err.Error())
	case errors.Is(err, auth.ErrWrongCode):
		writeError(w, http.StatusBadRequest, "wrong_code", err.Error())
	case errors.Is(err, auth.ErrWrongAccount):
		writeError(w, http.StatusBadRequest, "wrong_account", err.Error())
	case strings.Contains(err.Error(), "too many"):
		writeError(w, http.StatusTooManyRequests, "rate_limited", err.Error())
	case strings.Contains(err.Error(), "no session") || strings.Contains(err.Error(), "invalid session") || strings.Contains(err.Error(), "session expired"):
		writeError(w, http.StatusUnauthorized, "auth_required", err.Error())
	default:
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
	}
}

// sessionUser resolves the request's session cookie/header to a user,
// or writes 401.
func (s *Server) sessionUser(w http.ResponseWriter, r *http.Request) (auth.PublicUser, string, bool) {
	token := auth.SessionTokenFromRequest(r)
	if token == "" {
		writeError(w, http.StatusUnauthorized, "auth_required", "sign in first")
		return auth.PublicUser{}, "", false
	}
	user, err := s.Auth.ValidateSession(r.Context(), token)
	if err != nil {
		authError(w, err)
		return auth.PublicUser{}, "", false
	}
	return user, token, true
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body")
		return false
	}
	return true
}

// --- status / me ---

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w) {
		return
	}
	has, err := s.Auth.HasUser(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	resp := map[string]any{"has_user": has, "logged_in": false}
	if token := auth.SessionTokenFromRequest(r); token != "" {
		if user, err := s.Auth.ValidateSession(r.Context(), token); err == nil {
			resp["logged_in"] = true
			resp["user"] = user
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w) {
		return
	}
	user, _, ok := s.sessionUser(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user":            user,
		"last_backup_at":  s.Auth.LastBackupAt(r.Context()),
		"last_restore_at": s.Auth.LastRestoreAt(r.Context()),
	})
}

// --- register / login / logout ---

type registerRequest struct {
	Name     string `json:"name"`
	Email    string `json:"email"`
	Password string `json:"password"`
}

// handleAuthRegister creates the local account and returns the
// 12-word seed phrase ONCE: the UI shows it right after register and
// never again without the password. The session cookie is set so the
// user lands straight in the app.
func (s *Server) handleAuthRegister(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w) {
		return
	}
	var req registerRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	user, seed, token, err := s.Auth.Register(r.Context(), req.Name, req.Email, req.Password, auth.DeviceLabel(r))
	if err != nil {
		authError(w, err)
		return
	}
	auth.SetSessionCookie(w, token)
	writeJSON(w, http.StatusCreated, map[string]any{"user": user, "seed_phrase": seed})
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w) {
		return
	}
	var req loginRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	user, token, err := s.Auth.Login(r.Context(), req.Email, req.Password, auth.DeviceLabel(r))
	if err != nil {
		authError(w, err)
		return
	}
	auth.SetSessionCookie(w, token)
	writeJSON(w, http.StatusOK, map[string]any{"user": user})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w) {
		return
	}
	_ = s.Auth.Logout(r.Context(), auth.SessionTokenFromRequest(r))
	auth.ClearSessionCookie(w)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- password / seed ---

type changePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

func (s *Server) handleAuthPassword(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w) {
		return
	}
	_, token, ok := s.sessionUser(w, r)
	if !ok {
		return
	}
	var req changePasswordRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	res, err := s.Auth.ChangePassword(r.Context(), token, req.CurrentPassword, req.NewPassword)
	if err != nil {
		authError(w, err)
		return
	}
	// C19: report how many local backups were re-encrypted, so the
	// UI can say "your backups now open with the new password"
	// instead of only showing the warning.
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "warning": res.Warning,
		"reencrypted_backups": res.Reencrypted, "reencrypt_failed": res.Failed,
	})
}

type seedRequest struct {
	Password string `json:"password"`
}

func (s *Server) handleAuthSeed(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w) {
		return
	}
	_, token, ok := s.sessionUser(w, r)
	if !ok {
		return
	}
	var req seedRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	seed, err := s.Auth.SeedPhrase(r.Context(), token, req.Password)
	if err != nil {
		authError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"seed_phrase": seed})
}

func (s *Server) handleAuthSeedRegenerate(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w) {
		return
	}
	_, token, ok := s.sessionUser(w, r)
	if !ok {
		return
	}
	var req seedRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	seed, err := s.Auth.RegenerateSeed(r.Context(), token, req.Password)
	if err != nil {
		authError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"seed_phrase": seed})
}

type recoverRequest struct {
	Email       string `json:"email"`
	Seed        string `json:"seed_phrase"`
	NewPassword string `json:"new_password"`
}

func (s *Server) handleAuthRecover(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w) {
		return
	}
	var req recoverRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if res, err := s.Auth.RecoverWithSeed(r.Context(), req.Email, req.Seed, req.NewPassword); err != nil {
		authError(w, err)
		return
	} else {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "warning": res.Warning})
	}
}

// --- pairing ---

// handleAuthPairGenerate creates a pairing token. MANUAL only: the
// button lives in Settings > Account & Sync, on the signed-in
// device. The login / sync screens never generate and never display
// a token.
func (s *Server) handleAuthPairGenerate(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w) {
		return
	}
	_, token, ok := s.sessionUser(w, r)
	if !ok {
		return
	}
	info, err := s.Auth.GeneratePair(r.Context(), token)
	if err != nil {
		authError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pairInfoJSON(info))
}

// handleAuthPairStatus reports the active token (and auto-regenerates
// an expired one). Also manual-context only: Settings > Account &
// Sync polls it for the countdown.
func (s *Server) handleAuthPairStatus(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w) {
		return
	}
	_, token, ok := s.sessionUser(w, r)
	if !ok {
		return
	}
	info, err := s.Auth.PairStatus(r.Context(), token)
	if err != nil {
		authError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pairInfoJSON(info))
}

func pairInfoJSON(info auth.PairTokenInfo) map[string]any {
	out := map[string]any{
		"active": info.Active, "regenerated": info.Regenerated,
	}
	if info.Active {
		out["code"] = info.Code
		out["expires_at"] = info.ExpiresAt
		out["expires_in_seconds"] = info.ExpiresIn
		out["qr_url"] = "/api/v3/auth/pair/qr"
	}
	return out
}

// handleAuthPairQR renders the active token's QR code as a PNG. The
// QR encodes exactly the 6-digit code (meguri://pair?code=NNNNNN),
// so scanning it is the same as typing the code.
func (s *Server) handleAuthPairQR(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w) {
		return
	}
	_, token, ok := s.sessionUser(w, r)
	if !ok {
		return
	}
	info, err := s.Auth.PairStatus(r.Context(), token)
	if err != nil {
		authError(w, err)
		return
	}
	if !info.Active {
		writeError(w, http.StatusNotFound, "no_active_token", "no active token — tap Generate first")
		return
	}
	png, err := qrcode.Encode(auth.QRPayload(info.Code), qrcode.Medium, 256)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not render QR code")
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(png)
}

type redeemRequest struct {
	Code  string `json:"code"`
	Email string `json:"email"` // optional: empty works, matching confirms, different rejects
}

// isLoopbackBrowserOrigin reports whether the request came from a
// browser page served from localhost (C27). A redeem POST from a
// page whose Origin/Referer is localhost can only be the new device
// talking to ITSELF — the user typed localhost instead of the old
// device's LAN address — because a real cross-device redeem arrives
// from a page served by the old device's LAN address. Requests with
// no Origin/Referer at all (curl, tests, non-browser clients) are
// allowed through: the check only fires when a browser proves it is
// talking to itself.
func isLoopbackBrowserOrigin(r *http.Request) bool {
	for _, h := range []string{r.Header.Get("Origin"), r.Header.Get("Referer")} {
		if strings.TrimSpace(h) == "" {
			continue
		}
		u, err := url.Parse(h)
		if err != nil || u.Host == "" {
			continue
		}
		host, _, err := net.SplitHostPort(u.Host)
		if err != nil {
			host = u.Host
		}
		if strings.EqualFold(host, "localhost") {
			return true
		}
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return true
		}
	}
	return false
}

const redeemLocalhostMessage = "This pairing request reached this device itself (localhost), so it cannot pair with another device. On the NEW device, open the OLD device's LAN address instead — e.g. http://192.168.1.10:8080 — not localhost, and enter the code there. Start the old device with --allow-lan first; its LAN address is at GET /api/v3/auth/pair/lan."

// handleAuthPairRedeem spends a pairing token from a NEW device: it
// only takes a code (+ optional email) and never generates or shows
// one. Success returns the account and the encrypted sync snapshot;
// the new device restores it with /api/v3/auth/backup/import.
//
// Cross-origin on purpose: the new device calls the OLD device's
// server (same Wi-Fi), so this endpoint answers CORS preflights with
// Access-Control-Allow-Origin: *. That is safe here by design: the
// endpoint's credential is the single-use 6-digit code (one wrong
// guess burns the token), and the snapshot it returns is encrypted
// with a key derived from that code. (C23: kept as-is, by design.)
func (s *Server) handleAuthPairRedeem(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w) {
		return
	}
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "invalid_request", "method not allowed")
		return
	}
	// C27: a browser redeem from a localhost page is the new device
	// talking to itself. Reject it with a message that says exactly
	// what to type instead, before the code is even checked (a
	// self-hit must never burn the real token).
	if isLoopbackBrowserOrigin(r) {
		writeError(w, http.StatusBadRequest, "redeem_localhost", redeemLocalhostMessage)
		return
	}
	var req redeemRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	res, err := s.Auth.RedeemPair(r.Context(), req.Code, req.Email, auth.DeviceLabel(r))
	if err != nil {
		authError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": res.User, "snapshot": res.Snapshot})
}

// handleAuthPairLAN returns this server's LAN addresses + the
// manual pairing guide (C27). allow_lan says whether this server
// even accepts LAN remotes right now. discovery is the mDNS snapshot
// (cached peers from the last scan, if any): the manual address +
// guide stay as the fallback when discovery finds nothing.
func (s *Server) handleAuthPairLAN(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w) {
		return
	}
	addrs := auth.LANAddresses()
	if addrs == nil {
		addrs = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"lan_addresses": addrs,
		"allow_lan":     s.AllowLAN,
		"guide":         auth.LANPairGuide,
		"discovery":     s.discoverySnapshot(),
	})
}

// discoverySnapshot describes the mDNS state for the API: whether
// discovery can work on this device at all, whether this device is
// advertising itself, under which instance name, and the peers from
// the last scan (GET never scans by itself — the UI shows the cached
// list until the user taps Scan).
func (s *Server) discoverySnapshot() map[string]any {
	peers := []mdns.Peer{}
	if s.Discovery == nil {
		return map[string]any{
			"available":   false,
			"advertising": false,
			"instance":    "",
			"peers":       peers,
			"reason":      "mDNS discovery is not wired in this build",
		}
	}
	if len(mdns.MulticastInterfaces()) == 0 {
		return map[string]any{
			"available":   false,
			"advertising": s.Discovery.Advertising(),
			"instance":    s.Discovery.AdvertisedInstance(),
			"peers":       peers,
			"reason":      "no multicast-capable network interface on this device",
		}
	}
	return map[string]any{
		"available":   true,
		"advertising": s.Discovery.Advertising(),
		"instance":    s.Discovery.AdvertisedInstance(),
		"peers":       s.Discovery.Peers(),
	}
}

// handleAuthPairDiscover is the mDNS discovery endpoint (C27,
// v0.3.1). GET returns the cached snapshot (no scan). POST runs a
// fresh on-demand scan — {"timeout_seconds": 5} is optional, the
// default is 5s and anything over 15s is capped — and returns the
// snapshot with scanned:true and the scan length used. A scan that
// cannot start (no multicast interface) answers 200 with
// available:false and a reason, exactly like the snapshot: the UI
// shows the reason instead of an error page. The endpoints need a
// session like the rest of /api/v3/* once an account exists
// (authGate), plus requireAuth here; discovery itself never
// authenticates a peer — pairing still needs the 6-digit code.
func (s *Server) handleAuthPairDiscover(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.discoverySnapshot())
		return
	case http.MethodPost:
	default:
		writeError(w, http.StatusMethodNotAllowed, "invalid_request", "method not allowed")
		return
	}
	if s.Discovery == nil {
		writeJSON(w, http.StatusOK, s.discoverySnapshot())
		return
	}
	var req struct {
		TimeoutSeconds float64 `json:"timeout_seconds"`
	}
	// An empty POST body means "default scan": decodeJSON would 400
	// on EOF, so only decode when the client actually sent a body.
	if r.ContentLength != 0 {
		if !decodeJSON(w, r, &req) {
			return
		}
	}
	timeout := mdns.DefaultScanTimeout
	if req.TimeoutSeconds > 0 {
		timeout = time.Duration(req.TimeoutSeconds * float64(time.Second))
	}
	peers, err := s.Discovery.Scan(r.Context(), timeout)
	if err != nil {
		snap := s.discoverySnapshot()
		snap["available"] = false
		snap["reason"] = err.Error()
		writeJSON(w, http.StatusOK, snap)
		return
	}
	snap := s.discoverySnapshot()
	snap["peers"] = peers
	snap["scanned"] = true
	snap["scan_seconds"] = timeout.Seconds()
	writeJSON(w, http.StatusOK, snap)
}

// --- local backups: re-encrypt + list (C19) ---

type reencryptBackupsRequest struct {
	OldPassword string `json:"old_password"`
	NewPassword string `json:"new_password"`
}

// handleAuthBackupsReencrypt rewrites the local backup files under
// the current login password. The old password opens the stored
// files; the new password must be the password the user logs in
// with now (checked against the stored hash), so rewritten backups
// open with the login password. Use it after a seed recovery, where
// the password change itself never saw the old password.
func (s *Server) handleAuthBackupsReencrypt(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w) {
		return
	}
	_, token, ok := s.sessionUser(w, r)
	if !ok {
		return
	}
	var req reencryptBackupsRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	res, err := s.Auth.ReencryptBackups(r.Context(), token, req.OldPassword, req.NewPassword)
	if err != nil {
		authError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "files": res.Files,
		"reencrypted": res.Reencrypted, "failed": res.Failed,
		"failed_files": res.FailedFiles,
	})
}

// handleAuthBackupsList lists the backup files kept in
// <data>/backups/ (exports + auto-backups), newest first.
func (s *Server) handleAuthBackupsList(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w) {
		return
	}
	if _, _, ok := s.sessionUser(w, r); !ok {
		return
	}
	list, err := s.Auth.ListLocalBackups()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"backups": list})
}

// --- BYO email verification settings (C22) ---

type emailSettingsRequest struct {
	Provider    string `json:"provider"` // smtp | resend | supabase
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Username    string `json:"username"`
	From        string `json:"from"`
	UseTLS      bool   `json:"use_tls"`
	SupabaseURL string `json:"supabase_url"`
	Secret      string `json:"secret"` // SMTP password or API key; never returned
}

// handleAuthEmailSettingsGet returns the stored BYO email config
// (never the secret) and whether anything is configured.
func (s *Server) handleAuthEmailSettingsGet(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w) {
		return
	}
	if _, _, ok := s.sessionUser(w, r); !ok {
		return
	}
	cfg, found, err := s.Auth.GetEmailSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"configured": found, "settings": cfg})
}

// handleAuthEmailSettingsPost stores the BYO email config
// (SMTP/Resend/Supabase), secret encrypted with the device key.
func (s *Server) handleAuthEmailSettingsPost(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w) {
		return
	}
	_, token, ok := s.sessionUser(w, r)
	if !ok {
		return
	}
	var req emailSettingsRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	err := s.Auth.SaveEmailSettings(r.Context(), token, auth.EmailSettings{
		Provider: auth.EmailProvider(req.Provider), Host: req.Host, Port: req.Port,
		Username: req.Username, From: req.From, UseTLS: req.UseTLS,
		SupabaseURL: req.SupabaseURL,
	}, req.Secret)
	if err != nil {
		authError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type emailTestRequest struct {
	To string `json:"to"`
}

// handleAuthEmailTest sends a test verification email through the
// configured BYO provider, proving the settings work.
func (s *Server) handleAuthEmailTest(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w) {
		return
	}
	_, token, ok := s.sessionUser(w, r)
	if !ok {
		return
	}
	var req emailTestRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := s.Auth.SendTestEmail(r.Context(), token, req.To); err != nil {
		writeError(w, http.StatusBadRequest, "email_send_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- continuous sync status (C24) ---

// handleAuthSyncStatus reports pairing + auto-backup state, with
// the honest note about what incremental sync still lacks.
func (s *Server) handleAuthSyncStatus(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w) {
		return
	}
	if _, _, ok := s.sessionUser(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.Auth.SyncStatus(r.Context()))
}

// handleAuthSyncBackupNow writes an auto-backup immediately
// (Settings "Back up now", and the app-close hook in serve3).
func (s *Server) handleAuthSyncBackupNow(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w) {
		return
	}
	if _, _, ok := s.sessionUser(w, r); !ok {
		return
	}
	backedUp, err := s.Auth.AutoBackupNow(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "backed_up": backedUp,
		"last_auto_backup_at": s.Auth.LastAutoBackupAt(r.Context()),
	})
}

// --- incremental peer sync (C24) ---

// handleAuthSyncDelta serves the peer endpoints: GET pulls this
// device's delta since ?since=, POST pushes a peer's delta for this
// device to apply. Both authenticate with the long-lived sync
// credential (X-Meguri-Sync-Token), NOT with a session: the calling
// device has no session on this device. There is no CORS here — the
// caller is the other device's server-side sync client, not a
// browser — and the payload is encrypted under the credential
// secret either way.
func (s *Server) handleAuthSyncDelta(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w) {
		return
	}
	_, secret, err := s.Auth.AuthenticateSyncCredential(r.Context(), r.Header.Get(auth.SyncCredentialHeader))
	if err != nil {
		authError(w, err)
		return
	}
	switch r.Method {
	case http.MethodGet:
		var since time.Time
		if raw := strings.TrimSpace(r.URL.Query().Get("since")); raw != "" {
			t, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid_request", "since must be an RFC3339 timestamp")
				return
			}
			since = t
		}
		data, exportedAt, err := s.Auth.BuildDelta(r.Context(), since, secret)
		if err != nil {
			authError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, auth.DeltaEnvelope{
			Format: auth.DeltaFormat, Data: data,
			ExportedAt: exportedAt.UTC().Format(time.RFC3339),
		})
	case http.MethodPost:
		r.Body = http.MaxBytesReader(w, r.Body, 64<<20)
		var req struct {
			Data string `json:"data"`
		}
		if !decodeJSON(w, r, &req) {
			return
		}
		if strings.TrimSpace(req.Data) == "" {
			writeError(w, http.StatusBadRequest, "invalid_request", "data is required")
			return
		}
		delta, err := s.Auth.DecryptDelta(req.Data, secret)
		if err != nil {
			authError(w, err)
			return
		}
		applied, err := s.Auth.ApplyDelta(r.Context(), delta, secret)
		if err != nil {
			authError(w, err)
			return
		}
		s.Auth.NotifyChange()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "applied": applied})
	default:
		writeError(w, http.StatusMethodNotAllowed, "invalid_request", "method not allowed")
	}
}

// handleAuthSyncPeers lists this device's sync peers (devices it
// pulls from / pushes to) and the credentials it issued to other
// devices, so Settings can show both sides and offer revoke/forget.
func (s *Server) handleAuthSyncPeers(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w) {
		return
	}
	user, _, ok := s.sessionUser(w, r)
	if !ok {
		return
	}
	peers, err := s.Auth.ListPeers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	issued, err := s.Auth.ListIssuedCredentials(r.Context(), user.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if peers == nil {
		peers = []auth.SyncPeerInfo{}
	}
	if issued == nil {
		issued = []auth.IssuedCredential{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"peers": peers, "issued": issued})
}

// handleAuthSyncPeerRevoke revokes a credential this device issued:
// the paired device's next pull/push is rejected immediately.
func (s *Server) handleAuthSyncPeerRevoke(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w) {
		return
	}
	user, _, ok := s.sessionUser(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if strings.TrimSpace(id) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "credential id is required")
		return
	}
	if err := s.Auth.RevokeIssuedCredential(r.Context(), user.ID, id); err != nil {
		if errors.Is(err, auth.ErrSyncCredential) {
			writeError(w, http.StatusNotFound, "not_found", "no such sync credential on this device")
			return
		}
		authError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type syncForgetRequest struct {
	CredentialID string `json:"credential_id"`
}

// handleAuthSyncPeerForget forgets a peer: this device stops
// calling it. The credential on the other device stays valid until
// revoked there.
func (s *Server) handleAuthSyncPeerForget(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w) {
		return
	}
	if _, _, ok := s.sessionUser(w, r); !ok {
		return
	}
	var req syncForgetRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.CredentialID) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "credential_id is required")
		return
	}
	if err := s.Auth.ForgetPeer(r.Context(), req.CredentialID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleAuthSyncNow runs one pull+push cycle for every paired peer
// right now (Settings "Sync now", and the serve3 shutdown hook).
func (s *Server) handleAuthSyncNow(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w) {
		return
	}
	if _, _, ok := s.sessionUser(w, r); !ok {
		return
	}
	report, err := s.Auth.SyncNow(r.Context())
	if err != nil {
		authError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "sync": report})
}

// --- backup / restore ---

type backupExportRequest struct {
	Password string          `json:"password"`
	Client   json.RawMessage `json:"client"`
}

func (s *Server) handleAuthBackupExport(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w) {
		return
	}
	_, token, ok := s.sessionUser(w, r)
	if !ok {
		return
	}
	var req backupExportRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	file, err := s.Auth.ExportBackup(r.Context(), token, req.Password, req.Client)
	if err != nil {
		authError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"file": file})
}

type backupImportRequest struct {
	Password   string           `json:"password"`
	File       *auth.BackupFile `json:"file"`
	Snapshot   string           `json:"snapshot"`    // base64 encrypted snapshot (pair-sync)
	Key        string           `json:"key"`         // base64 key for Snapshot (derived from the code)
	PeerOrigin string           `json:"peer_origin"` // old device's origin, for sync status (pair-sync only)
}

// handleAuthBackupImport restores a backup. Two forms:
//   - file + password: a backup file exported from Settings;
//   - snapshot + key: a pair-sync snapshot from RedeemPair, where the
//     browser derived the key from the 6-digit code (SHA-256).
//
// When this device has no local account yet, the import creates it
// and signs it in (fresh install / new device). When an account
// already exists, a session is required and the backup must belong
// to the same account. After a successful import the in-memory
// accounts are reloaded so the restored provider accounts serve
// immediately without a restart.
func (s *Server) handleAuthBackupImport(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuth(w) {
		return
	}
	var req backupImportRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	var snap auth.Snapshot
	var key []byte
	var err error
	switch {
	case req.File != nil:
		if strings.TrimSpace(req.Password) == "" {
			writeError(w, http.StatusBadRequest, "invalid_request", "password is required to open the backup file")
			return
		}
		snap, key, err = s.Auth.DecryptBackupFile(*req.File, req.Password)
	case req.Snapshot != "" && req.Key != "":
		key, err = base64.StdEncoding.DecodeString(req.Key)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "key is not valid base64")
			return
		}
		snap, err = s.Auth.DecryptSnapshot(req.Snapshot, key)
	default:
		writeError(w, http.StatusBadRequest, "invalid_request", "send a backup file + password, or a snapshot + key")
		return
	}
	if err != nil {
		authError(w, err)
		return
	}
	hasUser, err := s.Auth.HasUser(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if hasUser {
		if _, _, ok := s.sessionUser(w, r); !ok {
			return
		}
	}
	res, err := s.Auth.ApplySnapshot(r.Context(), snap, key)
	if err != nil {
		authError(w, err)
		return
	}
	// C24: a pair-snapshot import IS the auto-download after pairing
	// — record where it came from so sync status can show it, and
	// mark the device dirty so the auto-backup picks the restored
	// data up on its next run.
	if req.Snapshot != "" && req.PeerOrigin != "" {
		_ = s.Auth.RecordPeer(r.Context(), req.PeerOrigin)
	}
	// C24: a pair snapshot carries the long-lived sync grant. Store
	// it (encrypted with this device's device key) together with
	// the peer origin, so this device can pull/push deltas from now
	// on without re-pairing. Without a peer origin there is nothing
	// to call, so the grant is not stored and the import reports
	// sync_peer_stored=false instead of pretending sync is set up.
	syncPeerStored := false
	if snap.SyncCredential != nil && req.PeerOrigin != "" {
		if err := s.Auth.StorePeer(r.Context(), req.PeerOrigin, *snap.SyncCredential); err == nil {
			syncPeerStored = true
		}
	}
	s.Auth.NotifyChange()
	if !hasUser {
		// Fresh device: sign the restored account in right away.
		if token, err := s.Auth.CreateSessionForUser(r.Context(), res.UserID, auth.DeviceLabel(r)); err == nil {
			auth.SetSessionCookie(w, token)
		}
	}
	if s.Accounts != nil {
		_ = s.Accounts.Load(r.Context())
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "imported": res, "user_id": res.UserID, "sync_peer_stored": syncPeerStored})
}
