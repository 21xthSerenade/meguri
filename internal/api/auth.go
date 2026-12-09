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
	"net/http"
	"strings"

	"github.com/21xthSerenade/meguri/internal/auth"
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
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "warning": res.Warning})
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
// with a key derived from that code.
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
	var req redeemRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	res, err := s.Auth.RedeemPair(r.Context(), req.Code, req.Email)
	if err != nil {
		authError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": res.User, "snapshot": res.Snapshot})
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
	Password string           `json:"password"`
	File     *auth.BackupFile `json:"file"`
	Snapshot string           `json:"snapshot"` // base64 encrypted snapshot (pair-sync)
	Key      string           `json:"key"`      // base64 key for Snapshot (derived from the code)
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
	if !hasUser {
		// Fresh device: sign the restored account in right away.
		if token, err := s.Auth.CreateSessionForUser(r.Context(), res.UserID, auth.DeviceLabel(r)); err == nil {
			auth.SetSessionCookie(w, token)
		}
	}
	if s.Accounts != nil {
		_ = s.Accounts.Load(r.Context())
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "imported": res, "user_id": res.UserID})
}
