package auth

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"github.com/21xthSerenade/meguri/internal/crypto"
)

// BYO email verification settings (C22). Meguri has no central
// server, so email verification is bring-your-own: the user adds
// their own SMTP server, Resend key, or Supabase project in
// Settings, and Meguri sends verification mail through it. The UI
// tab that pointed at this page ("Settings › Account › Email
// verification (optional)") had no backend behind it; this file is
// that backend. Secrets (SMTP password / API key) are encrypted
// with the device key and never returned by the API.
//
// What is implemented: storing the config, and sending a test
// verification email via SMTP (plain + STARTTLS + implicit TLS),
// via Resend's HTTPS API, and via Supabase Auth's OTP endpoint
// (POST {url}/auth/v1/otp with the stored anon/service key).
// Supabase sends its own OTP template: the test proves the project
// key and mail setup work, but the subject/body are Supabase's, not
// Meguri's custom test message.

// EmailProvider is which BYO service sends the mail.
type EmailProvider string

const (
	// EmailProviderSMTP sends via the user's own SMTP server.
	EmailProviderSMTP EmailProvider = "smtp"
	// EmailProviderResend sends via Resend's HTTPS API.
	EmailProviderResend EmailProvider = "resend"
	// EmailProviderSupabase sends via the Supabase Auth OTP
	// endpoint (the project sends its own OTP template).
	EmailProviderSupabase EmailProvider = "supabase"
)

const emailSettingsKey = "auth:email_config"

// EmailSettings is the stored BYO config as the API returns it.
// The secret is never in this struct: HasSecret only says whether
// one is stored.
type EmailSettings struct {
	Provider    EmailProvider `json:"provider"`
	Host        string        `json:"host,omitempty"`         // SMTP host
	Port        int           `json:"port,omitempty"`         // SMTP port (25/465/587)
	Username    string        `json:"username,omitempty"`     // SMTP username
	From        string        `json:"from,omitempty"`         // sender address
	UseTLS      bool          `json:"use_tls,omitempty"`      // SMTP: implicit TLS (port 465)
	SupabaseURL string        `json:"supabase_url,omitempty"` // Supabase project URL
	HasSecret   bool          `json:"has_secret"`
}

type storedEmailConfig struct {
	Settings EmailSettings `json:"settings"`
	Secret   string        `json:"secret"` // base64(device-key-encrypted secret)
}

// GetEmailSettings returns the stored BYO email config (never the
// secret), or found=false when nothing is configured yet.
func (s *Service) GetEmailSettings(ctx context.Context) (EmailSettings, bool, error) {
	raw, found, err := s.db.GetSetting(ctx, emailSettingsKey)
	if err != nil || !found || strings.TrimSpace(raw) == "" {
		return EmailSettings{}, false, err
	}
	var stored storedEmailConfig
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		return EmailSettings{}, false, fmt.Errorf("auth: stored email settings are damaged: %w", err)
	}
	return stored.Settings, true, nil
}

// SaveEmailSettings stores (or replaces) the BYO email config. The
// secret is the SMTP password for "smtp", the API key for "resend",
// and the Supabase service key for "supabase". It is encrypted
// with the device key before it touches SQLite and is never
// returned by GetEmailSettings.
func (s *Service) SaveEmailSettings(ctx context.Context, token string, cfg EmailSettings, secret string) error {
	if _, err := s.userForSession(ctx, token); err != nil {
		return err
	}
	switch cfg.Provider {
	case EmailProviderSMTP:
		if strings.TrimSpace(cfg.Host) == "" {
			return errors.New("auth: SMTP host is required")
		}
		if cfg.Port < 1 || cfg.Port > 65535 {
			return errors.New("auth: SMTP port must be between 1 and 65535")
		}
		if strings.TrimSpace(cfg.From) == "" || !strings.Contains(cfg.From, "@") {
			return errors.New("auth: a valid sender (from) email address is required")
		}
	case EmailProviderResend:
		if strings.TrimSpace(cfg.From) == "" || !strings.Contains(cfg.From, "@") {
			return errors.New("auth: a valid sender (from) email address is required")
		}
	case EmailProviderSupabase:
		if strings.TrimSpace(cfg.SupabaseURL) == "" {
			return errors.New("auth: Supabase project URL is required")
		}
	default:
		return errors.New("auth: email provider must be smtp, resend or supabase")
	}
	if strings.TrimSpace(secret) == "" {
		return errors.New("auth: the email secret (SMTP password or API key) is required")
	}
	enc, err := crypto.Encrypt(s.deviceKey, []byte(secret))
	if err != nil {
		return fmt.Errorf("auth: encrypt email secret: %w", err)
	}
	cfg.HasSecret = true
	raw, err := json.Marshal(storedEmailConfig{
		Settings: cfg,
		Secret:   base64.StdEncoding.EncodeToString(enc),
	})
	if err != nil {
		return fmt.Errorf("auth: store email settings: %w", err)
	}
	return s.db.SetSetting(ctx, emailSettingsKey, string(raw))
}

// SendTestEmail sends a test verification email to the given
// address through the configured BYO provider, proving the
// settings work before the user relies on them. Supabase sends
// its own OTP template (see sendSupabase).
func (s *Service) SendTestEmail(ctx context.Context, token, to string) error {
	if _, err := s.userForSession(ctx, token); err != nil {
		return err
	}
	to = strings.TrimSpace(to)
	if to == "" || !strings.Contains(to, "@") {
		return errors.New("auth: a valid recipient email address is required")
	}
	cfg, found, err := s.GetEmailSettings(ctx)
	if err != nil {
		return err
	}
	if !found {
		return errors.New("auth: no email provider is configured — open Settings › Account › Email verification and add your own SMTP, Resend or Supabase settings first")
	}
	stored, err := s.loadEmailSecret(ctx)
	if err != nil {
		return err
	}
	subject := "Meguri — test verification email"
	body := "This is a test email from Meguri.\n\n" +
		"If you received this, your bring-your-own email settings work: " +
		"Meguri can send verification mail through your " + string(cfg.Provider) + " setup.\n\n" +
		"This was only a test — no account action is needed."
	switch cfg.Provider {
	case EmailProviderSMTP:
		return sendSMTP(cfg, stored, to, subject, body)
	case EmailProviderResend:
		return sendResend(cfg, stored, to, subject, body)
	case EmailProviderSupabase:
		return sendSupabase(cfg, stored, to)
	default:
		return errors.New("auth: unknown email provider in stored settings")
	}
}

func (s *Service) loadEmailSecret(ctx context.Context) (string, error) {
	raw, found, err := s.db.GetSetting(ctx, emailSettingsKey)
	if err != nil || !found {
		return "", errors.New("auth: no email provider is configured")
	}
	var stored storedEmailConfig
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		return "", errors.New("auth: stored email settings are damaged")
	}
	if stored.Secret == "" {
		return "", errors.New("auth: no email secret is stored — save the settings again with the password or API key")
	}
	enc, err := base64.StdEncoding.DecodeString(stored.Secret)
	if err != nil {
		return "", errors.New("auth: stored email secret is damaged")
	}
	plain, err := crypto.Decrypt(s.deviceKey, enc)
	if err != nil {
		return "", errors.New("auth: cannot open the stored email secret")
	}
	return string(plain), nil
}

func sendSMTP(cfg EmailSettings, secret, to, subject, body string) error {
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	from := cfg.From
	msg := "From: " + from + "\r\nTo: " + to + "\r\nSubject: " + subject +
		"\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n" + body
	var auth smtp.Auth
	if strings.TrimSpace(cfg.Username) != "" {
		auth = smtp.PlainAuth("", cfg.Username, secret, cfg.Host)
	}
	if cfg.UseTLS || cfg.Port == 465 {
		conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 15 * time.Second}, "tcp", addr, &tls.Config{ServerName: cfg.Host})
		if err != nil {
			return fmt.Errorf("auth: SMTP connect to %s failed: %w", addr, err)
		}
		client, err := smtp.NewClient(conn, cfg.Host)
		if err != nil {
			return fmt.Errorf("auth: SMTP setup failed: %w", err)
		}
		defer client.Close()
		if auth != nil {
			if err := client.Auth(auth); err != nil {
				return fmt.Errorf("auth: SMTP login failed (check the username and password): %w", err)
			}
		}
		if err := client.Mail(from); err != nil {
			return fmt.Errorf("auth: SMTP sender rejected: %w", err)
		}
		if err := client.Rcpt(to); err != nil {
			return fmt.Errorf("auth: SMTP recipient rejected: %w", err)
		}
		w, err := client.Data()
		if err != nil {
			return fmt.Errorf("auth: SMTP data failed: %w", err)
		}
		if _, err := w.Write([]byte(msg)); err != nil {
			return fmt.Errorf("auth: SMTP send failed: %w", err)
		}
		if err := w.Close(); err != nil {
			return fmt.Errorf("auth: SMTP send failed: %w", err)
		}
		return client.Quit()
	}
	if err := smtp.SendMail(addr, auth, from, []string{to}, []byte(msg)); err != nil {
		return fmt.Errorf("auth: SMTP send to %s failed: %w", addr, err)
	}
	return nil
}

func sendResend(cfg EmailSettings, apiKey, to, subject, body string) error {
	payload, err := json.Marshal(map[string]any{
		"from": cfg.From, "to": []string{to}, "subject": subject, "text": body,
	})
	if err != nil {
		return fmt.Errorf("auth: Resend request: %w", err)
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://api.resend.com/emails", bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("auth: Resend request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("auth: Resend request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var decoded struct {
			Message string `json:"message"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&decoded)
		if decoded.Message != "" {
			return fmt.Errorf("auth: Resend rejected the test email (%d): %s", resp.StatusCode, decoded.Message)
		}
		return fmt.Errorf("auth: Resend rejected the test email (HTTP %d)", resp.StatusCode)
	}
	return nil
}

// sendSupabase asks the user's Supabase project to email a sign-in
// OTP to the address, via Supabase Auth's POST /auth/v1/otp
// endpoint (apikey + Bearer = the stored project key). Supabase
// sends its own OTP template with its own subject/body — Meguri
// cannot customise that text — so the test proves the project key
// and the project's mail setup work, and the recipient gets a real
// sign-in code they can ignore. A non-2xx answer is returned
// honestly with Supabase's message when it has one.
func sendSupabase(cfg EmailSettings, apiKey, to string) error {
	base := strings.TrimRight(strings.TrimSpace(cfg.SupabaseURL), "/")
	if base == "" {
		return errors.New("auth: Supabase project URL is required")
	}
	payload, err := json.Marshal(map[string]any{
		"email":       to,
		"create_user": false,
	})
	if err != nil {
		return fmt.Errorf("auth: Supabase request: %w", err)
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, base+"/auth/v1/otp", bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("auth: Supabase request: %w", err)
	}
	req.Header.Set("apikey", apiKey)
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("auth: Supabase request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var decoded struct {
			Message string `json:"msg"`
			Error   string `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&decoded)
		msg := decoded.Message
		if msg == "" {
			msg = decoded.Error
		}
		if msg != "" {
			return fmt.Errorf("auth: Supabase rejected the test email (%d): %s", resp.StatusCode, msg)
		}
		return fmt.Errorf("auth: Supabase rejected the test email (HTTP %d)", resp.StatusCode)
	}
	return nil
}
