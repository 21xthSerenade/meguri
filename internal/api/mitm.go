// MITM Bridge API (v0.3.1): status, enable/disable, CA download.
//
// Enabling is gated twice: the persisted config refuses
// enabled-without-acknowledgement (mitm.Config.Validate), and the
// bridge itself refuses to start without it. The Risk Notice is
// returned with every status response and logged on every start;
// whoever enables the bridge takes responsibility for what it
// intercepts, not Meguri's developer.
package api

import (
	"context"
	"encoding/json"
	"log"
	"net/http"

	"github.com/21xthSerenade/meguri/internal/mitm"
)

// SetMITM wires the live MITM Bridge service. Nil means the bridge
// is not wired: status still answers from the persisted config,
// but enabling returns 503.
func (s *Server) SetMITM(svc *mitm.Service) { s.MITM = svc }

// mitmStatus reports the bridge status: the live service when
// wired, otherwise the persisted config (always available:true now
// that the bridge is implemented; listening:false without a service).
func (s *Server) mitmStatus() map[string]any {
	if s.MITM != nil {
		return s.MITM.Status()
	}
	cfg := mitm.Load(context.Background(), s.dbOrNil())
	return map[string]any{
		"available":      true,
		"enabled":        cfg.Enabled,
		"acknowledged":   cfg.Acknowledged,
		"listening":      false,
		"listen":         cfg.Listen,
		"ca_exists":      false,
		"ca_fingerprint": "",
		"intercepted":    int64(0),
		"last_host":      "",
		"warning":        mitm.Warning,
		"logging":        "off: intercepted requests are forwarded only. Bodies, headers and credentials are never logged or stored.",
	}
}

func (s *Server) handleMITM(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.mitmStatus())
	case http.MethodPost:
		var req struct {
			Enabled      *bool  `json:"enabled"`
			Acknowledged *bool  `json:"acknowledged"`
			Listen       string `json:"listen"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON body: "+err.Error())
			return
		}
		d := s.dbOrNil()
		var cfg mitm.Config
		if s.MITM != nil {
			cfg = s.MITM.Config()
		} else if d != nil {
			cfg = mitm.Load(r.Context(), d)
		} else {
			cfg = mitm.DefaultConfig()
		}
		if req.Enabled != nil {
			cfg.Enabled = *req.Enabled
		}
		if req.Acknowledged != nil {
			cfg.Acknowledged = *req.Acknowledged
		}
		if req.Listen != "" {
			cfg.Listen = req.Listen
		}
		if err := cfg.Validate(); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"error":   "invalid_request",
				"message": err.Error(),
				"warning": mitm.Warning,
			})
			return
		}
		if d == nil {
			writeError(w, http.StatusServiceUnavailable, "unavailable", "no database: settings cannot be saved")
			return
		}
		if err := mitm.Save(r.Context(), d, cfg); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		if s.MITM == nil {
			if cfg.Enabled {
				writeError(w, http.StatusServiceUnavailable, "unavailable", "MITM Bridge service is not wired in this server; the setting was saved but the bridge cannot start")
				return
			}
			writeJSON(w, http.StatusOK, s.mitmStatus())
			return
		}
		s.MITM.Update(cfg)
		if cfg.Enabled {
			if err := s.MITM.Start(); err != nil {
				writeError(w, http.StatusBadRequest, "invalid_request", "MITM Bridge could not start: "+err.Error())
				return
			}
			log.Printf("WARNING: MITM Bridge enabled by dashboard request (CA fingerprint %s). %s", s.MITM.Fingerprint(), mitm.Warning)
		} else {
			_ = s.MITM.Stop()
			log.Printf("MITM Bridge disabled by dashboard request.")
		}
		writeJSON(w, http.StatusOK, s.mitmStatus())
	default:
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "only GET and POST are supported")
	}
}

// handleMITMCA serves the public CA certificate (GET, download)
// and generates it on demand (POST). The private key is never
// served: only the public certificate leaves the device, and only
// so the user can install/trust it themselves.
func (s *Server) handleMITMCA(w http.ResponseWriter, r *http.Request) {
	if s.MITM == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "MITM Bridge service is not wired in this server")
		return
	}
	switch r.Method {
	case http.MethodGet:
		pemBytes, ok := s.MITM.CACertPEM()
		if !ok {
			writeError(w, http.StatusNotFound, "not_found", "no CA certificate exists yet: generate one first (POST /api/v3/mitm/ca)")
			return
		}
		w.Header().Set("Content-Type", "application/x-pem-file")
		w.Header().Set("Content-Disposition", `attachment; filename="meguri-mitm-ca.crt"`)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(pemBytes)
	case http.MethodPost:
		ca, err := s.MITM.EnsureCA()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "could not generate CA: "+err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ca_exists":      true,
			"ca_fingerprint": ca.Fingerprint,
			"note":           "Install this CA only on your own device. Anyone with the CA private key can decrypt traffic you trust it for; the key never leaves this device.",
		})
	default:
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "only GET and POST are supported")
	}
}
