package cli

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"runtime"
	"testing"
	"time"
)

func TestBaseURLFromListen(t *testing.T) {
	cases := map[string]string{
		"":                      "http://localhost:8080",
		":8080":                 "http://localhost:8080",
		"localhost:8080":        "http://localhost:8080",
		"127.0.0.1:8080":        "http://127.0.0.1:8080",
		"0.0.0.0:8080":          "http://localhost:8080",
		"[::]:8080":             "http://localhost:8080",
		"http://localhost:8080": "http://localhost:8080",
		":20128":                "http://localhost:20128",
	}
	for in, want := range cases {
		if got := BaseURLFromListen(in); got != want {
			t.Errorf("BaseURLFromListen(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestEnsureServerAlreadyRunning(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"object":"list","data":[]}`)
	}))
	defer srv.Close()

	started, cmd, err := EnsureServer(context.Background(), "meguri", "meguri.yaml", srv.URL)
	if err != nil {
		t.Fatalf("EnsureServer: %v", err)
	}
	if started {
		t.Error("started = true for a server that already runs")
	}
	if cmd != nil {
		t.Error("cmd != nil for a server that already runs")
	}
}

func TestEnsureServerTimeout(t *testing.T) {
	// /bin/false exits at once, so the server never comes up: the
	// call must fail fast instead of hanging.
	_, _, err := ensureServer(context.Background(), "/bin/false", "meguri.yaml",
		"http://127.0.0.1:1", 1*time.Second)
	if err == nil {
		t.Fatal("expected a timeout error, got nil")
	}
}

func TestStopServer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sleep is not available on Windows")
	}
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Skipf("sleep not available: %v", err)
	}
	start := time.Now()
	StopServer(cmd)
	if time.Since(start) > 5*time.Second {
		t.Error("StopServer took too long")
	}
	// ProcessState is set once Wait has reaped the process. (Exited()
	// would be false here: a SIGTERM kill is a signal death, not an
	// exit — the process is still gone either way.)
	if cmd.ProcessState == nil {
		t.Error("process still running after StopServer")
	}
}
