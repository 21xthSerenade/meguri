// Package observability provides structured JSON logging (with secret
// redaction), in-memory per-provider metrics, and request tracing for
// Meguri. No external dependencies; nothing here makes network calls,
// and nothing here logs secret material.
package observability

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"sync"
	"time"
)

// Level is a log severity. Higher values are more severe.
type Level int

const (
	LevelDebug Level = iota
	LevelInfo
	LevelWarn
	LevelError
)

func (l Level) String() string {
	switch l {
	case LevelDebug:
		return "debug"
	case LevelInfo:
		return "info"
	case LevelWarn:
		return "warn"
	case LevelError:
		return "error"
	default:
		return "info"
	}
}

// Field is one structured key/value pair on a log line.
type Field struct {
	Key   string
	Value any
}

// F builds a Field.
func F(key string, value any) Field { return Field{Key: key, Value: value} }

// secretPatterns matches values that look like credentials. Anything
// matching is replaced with "[REDACTED]" before it reaches the output,
// in both messages and field values. The list is deliberately broad:
// a false positive hides a boring string, a false negative leaks a key.
var secretPatterns = []*regexp.Regexp{
	// sk-... style API keys (OpenAI, Anthropic, Groq, generic).
	regexp.MustCompile(`sk-[A-Za-z0-9_\-]{8,}`),
	// Bearer tokens.
	regexp.MustCompile(`(?i)Bearer\s+[A-Za-z0-9_\-\.]{8,}`),
	// key=value style secrets.
	regexp.MustCompile(`(?i)(api[_-]?key|access[_-]?token|refresh[_-]?token|auth[_-]?token|token|password|passwd|secret|client[_-]?secret)\s*[:=]\s*['"]?[^\s'\",}]{4,}['"]?`),
	// AWS-style access key ids.
	regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
	// Long opaque tokens (OAuth access tokens, JWT-ish blobs).
	regexp.MustCompile(`\b[A-Za-z0-9_\-]{24,}\.[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{10,}\b`),
}

const redacted = "[REDACTED]"

// redact replaces secret-looking substrings in s.
func redact(s string) string {
	for _, re := range secretPatterns {
		s = re.ReplaceAllString(s, redacted)
	}
	return s
}

// Logger writes one JSON object per line: time, level, msg, plus fields.
// Values are redacted before encoding, so a key that slips into a log
// call never reaches disk. Logger is safe for concurrent use; child
// loggers created by With share the parent's mutex.
type Logger struct {
	out    io.Writer
	min    Level
	fields []Field
	mu     *sync.Mutex
}

// NewLogger returns a Logger writing JSON lines to out, dropping
// messages below min level.
func NewLogger(out io.Writer, min Level) *Logger {
	return &Logger{out: out, min: min, mu: &sync.Mutex{}}
}

// With returns a child logger that adds fields to every line.
func (l *Logger) With(fields ...Field) *Logger {
	merged := make([]Field, 0, len(l.fields)+len(fields))
	merged = append(merged, l.fields...)
	merged = append(merged, fields...)
	return &Logger{out: l.out, min: l.min, fields: merged, mu: l.mu}
}

// WithRequestID returns a child logger tagging every line with request_id.
func (l *Logger) WithRequestID(id string) *Logger {
	return l.With(F("request_id", id))
}

func (l *Logger) log(level Level, msg string, fields []Field) {
	if level < l.min {
		return
	}
	entry := map[string]any{
		"time":  time.Now().UTC().Format(time.RFC3339Nano),
		"level": level.String(),
		"msg":   redact(msg),
	}
	for _, f := range l.fields {
		entry[f.Key] = redactValue(f.Value)
	}
	for _, f := range fields {
		entry[f.Key] = redactValue(f.Value)
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		// Never fail the caller because logging failed.
		fmt.Fprintf(l.out, `{"level":"error","msg":"log encoding failed"}`+"\n")
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	_, _ = l.out.Write(append(raw, '\n'))
}

func redactValue(v any) any {
	switch t := v.(type) {
	case string:
		return redact(t)
	case error:
		return redact(t.Error())
	default:
		return v
	}
}

// Debug logs at debug level.
func (l *Logger) Debug(msg string, fields ...Field) { l.log(LevelDebug, msg, fields) }

// Info logs at info level.
func (l *Logger) Info(msg string, fields ...Field) { l.log(LevelInfo, msg, fields) }

// Warn logs at warn level.
func (l *Logger) Warn(msg string, fields ...Field) { l.log(LevelWarn, msg, fields) }

// Error logs at error level.
func (l *Logger) Error(msg string, fields ...Field) { l.log(LevelError, msg, fields) }

// ProviderStats counts requests, errors and latency for one provider.
type ProviderStats struct {
	Requests     int
	Errors       int
	TotalLatency time.Duration
}

// AvgLatency is the mean latency per request, or 0 with no requests.
func (s ProviderStats) AvgLatency() time.Duration {
	if s.Requests == 0 {
		return 0
	}
	return s.TotalLatency / time.Duration(s.Requests)
}

// Snapshot is a point-in-time copy of all metrics.
type Snapshot struct {
	Providers     map[string]ProviderStats
	TotalRequests int
	TotalErrors   int
}

// Metrics counts requests, errors and latency per provider in memory.
// It is safe for concurrent use.
type Metrics struct {
	mu        sync.Mutex
	providers map[string]*ProviderStats
	totalReq  int
	totalErr  int
}

// NewMetrics returns empty metrics.
func NewMetrics() *Metrics {
	return &Metrics{providers: make(map[string]*ProviderStats)}
}

// RecordRequest records one finished request. err != nil counts as an
// error. provider is the provider name ("" is allowed and grouped as
// "unknown").
func (m *Metrics) RecordRequest(provider string, latency time.Duration, err error) {
	if provider == "" {
		provider = "unknown"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.providers[provider]
	if st == nil {
		st = &ProviderStats{}
		m.providers[provider] = st
	}
	st.Requests++
	st.TotalLatency += latency
	m.totalReq++
	if err != nil {
		st.Errors++
		m.totalErr++
	}
}

// Snapshot returns a copy of the current counters.
func (m *Metrics) Snapshot() Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	snap := Snapshot{Providers: make(map[string]ProviderStats, len(m.providers))}
	for k, v := range m.providers {
		snap.Providers[k] = *v
	}
	snap.TotalRequests = m.totalReq
	snap.TotalErrors = m.totalErr
	return snap
}

// Reset clears all counters.
func (m *Metrics) Reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.providers = make(map[string]*ProviderStats)
	m.totalReq, m.totalErr = 0, 0
}

// NewTraceID returns a random 32-hex-char trace/request id.
func NewTraceID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		// Fall back to a time-based id; uniqueness is best-effort here,
		// callers must not treat the id as a secret.
		return fmt.Sprintf("trace-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

// Span tracks one request from start to finish: it logs start/finish
// (debug level) and records the outcome in Metrics.
type Span struct {
	logger   *Logger
	metrics  *Metrics
	provider string
	op       string
	start    time.Time
}

// StartSpan begins a span for op against provider.
func StartSpan(logger *Logger, metrics *Metrics, provider, op string) *Span {
	s := &Span{logger: logger, metrics: metrics, provider: provider, op: op, start: time.Now()}
	if logger != nil {
		logger.Debug("request started", F("provider", provider), F("op", op))
	}
	return s
}

// Finish ends the span, recording latency and error state. It is safe
// to call with a nil logger or nil metrics.
func (s *Span) Finish(err error) {
	latency := time.Since(s.start)
	if s.metrics != nil {
		s.metrics.RecordRequest(s.provider, latency, err)
	}
	if s.logger != nil {
		if err != nil {
			s.logger.Debug("request finished", F("provider", s.provider), F("op", s.op), F("latency_ms", latency.Milliseconds()), F("error", redact(err.Error())))
		} else {
			s.logger.Debug("request finished", F("provider", s.provider), F("op", s.op), F("latency_ms", latency.Milliseconds()))
		}
	}
}
