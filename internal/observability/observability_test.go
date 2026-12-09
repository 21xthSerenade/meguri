package observability_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/21xthSerenade/meguri/internal/observability"
)

func TestLoggerJSONShape(t *testing.T) {
	var buf bytes.Buffer
	l := observability.NewLogger(&buf, observability.LevelInfo)
	l.Info("hello", observability.F("provider", "openai"), observability.F("request_id", "req-1"))
	var m map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &m); err != nil {
		t.Fatalf("log line is not JSON: %v\n%s", err, buf.String())
	}
	if m["level"] != "info" || m["msg"] != "hello" {
		t.Fatalf("unexpected fields: %v", m)
	}
	if m["provider"] != "openai" || m["request_id"] != "req-1" {
		t.Fatalf("fields missing: %v", m)
	}
	if _, ok := m["time"]; !ok {
		t.Fatal("time field missing")
	}
}

func TestLoggerLevelFiltering(t *testing.T) {
	var buf bytes.Buffer
	l := observability.NewLogger(&buf, observability.LevelWarn)
	l.Debug("debug msg")
	l.Info("info msg")
	l.Warn("warn msg")
	l.Error("error msg")
	out := buf.String()
	if strings.Contains(out, "debug msg") || strings.Contains(out, "info msg") {
		t.Fatal("messages below the level must not be logged")
	}
	if !strings.Contains(out, "warn msg") || !strings.Contains(out, "error msg") {
		t.Fatal("messages at or above the level must be logged")
	}
}

func TestLoggerRedactsSecrets(t *testing.T) {
	var buf bytes.Buffer
	l := observability.NewLogger(&buf, observability.LevelDebug)
	secrets := []string{
		"sk-proj-abcdefghijklmnop123456",
		"sk-ant-api03-abcdefghijklmnop",
		"Bearer ya29.AHES6ZRn-abcdefghij",
		"api_key=supersecretvalue123",
		"token=tok_live_abcdefghij",
		`{"password":"hunter2hunter2"}`,
		"key: AKIAIOSFODNN7EXAMPLE",
	}
	for _, s := range secrets {
		l.Info("event", observability.F("detail", s))
	}
	out := buf.String()
	for _, s := range secrets {
		if strings.Contains(out, s) {
			t.Fatalf("secret leaked in log: %q", s)
		}
	}
	if !strings.Contains(out, "[REDACTED]") {
		t.Fatal("redacted values should be marked [REDACTED]")
	}
	// Normal values survive.
	l.Info("ok", observability.F("provider", "groq"), observability.F("model", "llama-3.3-70b"))
	if !strings.Contains(buf.String(), "groq") || !strings.Contains(buf.String(), "llama-3.3-70b") {
		t.Fatal("non-secret values must not be redacted")
	}
}

func TestLoggerRedactsMessageItself(t *testing.T) {
	var buf bytes.Buffer
	l := observability.NewLogger(&buf, observability.LevelDebug)
	l.Info("request failed for key sk-proj-abcdefghijklmnop123456")
	if strings.Contains(buf.String(), "sk-proj-abcdefghijklmnop123456") {
		t.Fatal("secret in the message must be redacted")
	}
}

func TestLoggerWithRequestID(t *testing.T) {
	var buf bytes.Buffer
	l := observability.NewLogger(&buf, observability.LevelInfo).WithRequestID("req-42")
	l.Info("hello")
	if !strings.Contains(buf.String(), "req-42") {
		t.Fatal("request_id must appear on every line from the child logger")
	}
}

func TestMetricsRecordAndSnapshot(t *testing.T) {
	m := observability.NewMetrics()
	m.RecordRequest("openai", 120*time.Millisecond, nil)
	m.RecordRequest("openai", 80*time.Millisecond, nil)
	m.RecordRequest("openai", 200*time.Millisecond, errTest)
	m.RecordRequest("groq", 50*time.Millisecond, nil)

	snap := m.Snapshot()
	if snap.TotalRequests != 4 || snap.TotalErrors != 1 {
		t.Fatalf("totals: %+v", snap)
	}
	oa := snap.Providers["openai"]
	if oa.Requests != 3 || oa.Errors != 1 {
		t.Fatalf("openai counters: %+v", oa)
	}
	if oa.TotalLatency != 400*time.Millisecond {
		t.Fatalf("openai latency: %v", oa.TotalLatency)
	}
	if oa.AvgLatency() != (400*time.Millisecond)/3 {
		t.Fatalf("openai avg latency: %v", oa.AvgLatency())
	}
	if snap.Providers["groq"].Requests != 1 {
		t.Fatalf("groq counters: %+v", snap.Providers["groq"])
	}
	if snap.Providers["missing"].Requests != 0 {
		t.Fatal("unknown provider must report zero counters")
	}
}

func TestMetricsReset(t *testing.T) {
	m := observability.NewMetrics()
	m.RecordRequest("openai", time.Millisecond, nil)
	m.Reset()
	if m.Snapshot().TotalRequests != 0 {
		t.Fatal("Reset must clear all counters")
	}
}

func TestTraceIDUnique(t *testing.T) {
	a := observability.NewTraceID()
	b := observability.NewTraceID()
	if a == "" || b == "" || a == b {
		t.Fatalf("trace ids must be unique non-empty: %q %q", a, b)
	}
	if len(a) != 32 {
		t.Fatalf("trace id length = %d, want 32 hex chars", len(a))
	}
}

func TestSpanRecordsMetrics(t *testing.T) {
	var buf bytes.Buffer
	l := observability.NewLogger(&buf, observability.LevelDebug)
	m := observability.NewMetrics()
	span := observability.StartSpan(l, m, "openai", "chat")
	time.Sleep(2 * time.Millisecond)
	span.Finish(nil)
	snap := m.Snapshot()
	if snap.Providers["openai"].Requests != 1 {
		t.Fatalf("span finish must record one request: %+v", snap)
	}
	if snap.Providers["openai"].TotalLatency <= 0 {
		t.Fatal("span must record positive latency")
	}
	span2 := observability.StartSpan(l, m, "openai", "chat")
	span2.Finish(errTest)
	if m.Snapshot().Providers["openai"].Errors != 1 {
		t.Fatal("failed span must record one error")
	}
}

var errTest = errTestType("test error")

type errTestType string

func (e errTestType) Error() string { return string(e) }
