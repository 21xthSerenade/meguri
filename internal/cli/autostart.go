// Auto-start: when the CLI needs a server and none is running, it
// starts one itself (the same binary, `meguri serve`) in the background
// and waits until it answers. A server that was already running is
// never touched — only a server this process started may be stopped by
// it. Opening the dashboard in a browser is best-effort: when it fails
// the URL is printed instead, never an error.
package cli

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// ServerLogPath is where an auto-started server writes its log, so a
// failed start can be diagnosed.
const ServerLogPath = "data/meguri-server.log"

// serverStartTimeout is how long to wait for an auto-started server to
// answer before giving up.
const serverStartTimeout = 10 * time.Second

// BaseURLFromListen turns a config listen address into an HTTP base URL
// for the client: ":8080" → "http://localhost:8080". A wildcard listen
// address (0.0.0.0, [::]) becomes localhost, since the CLI always talks
// to the server on this machine.
func BaseURLFromListen(listen string) string {
	listen = strings.TrimSpace(listen)
	if listen == "" {
		return "http://localhost:8080"
	}
	if strings.HasPrefix(listen, "http://") || strings.HasPrefix(listen, "https://") {
		return strings.TrimRight(listen, "/")
	}
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		// Not a host:port (e.g. just ":8080" handled above, or a bare
		// port): treat the whole thing as a port.
		return "http://localhost:" + strings.TrimPrefix(listen, ":")
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "localhost"
	}
	return "http://" + host + ":" + port
}

// EnsureServer makes sure a Meguri server is reachable at baseURL. When
// one is already running it is left alone (started=false, cmd=nil).
// Otherwise it spawns `selfExe serve -config configPath` in the
// background and polls until it answers. The returned cmd is the child
// process, for StopServer; it is nil when the server already ran.
func EnsureServer(ctx context.Context, selfExe, configPath, baseURL string) (bool, *exec.Cmd, error) {
	return ensureServer(ctx, selfExe, configPath, baseURL, serverStartTimeout)
}

func ensureServer(ctx context.Context, selfExe, configPath, baseURL string, timeout time.Duration) (bool, *exec.Cmd, error) {
	client := NewClient(baseURL)
	if client.Alive(ctx) {
		return false, nil, nil
	}

	if err := os.MkdirAll(filepath.Dir(ServerLogPath), 0o755); err != nil {
		return false, nil, fmt.Errorf("server log dir: %w", err)
	}
	logFile, err := os.OpenFile(ServerLogPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return false, nil, fmt.Errorf("server log: %w", err)
	}
	defer logFile.Close()

	cmd := exec.Command(selfExe, "serve", "-config", configPath)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Stdin = nil
	detachProcess(cmd) // survive the terminal/menu that started it
	if err := cmd.Start(); err != nil {
		return false, nil, fmt.Errorf("cannot start server: %w", err)
	}

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if client.Alive(ctx) {
			return true, cmd, nil
		}
		select {
		case <-ctx.Done():
			StopServer(cmd)
			return false, nil, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	StopServer(cmd)
	return false, nil, fmt.Errorf("server did not start in %s — see %s for details", timeout, ServerLogPath)
}

// StopServer stops a server started by EnsureServer: SIGTERM first so
// it can shut down gracefully, SIGKILL after 3s if it is still alive.
// A nil cmd is a no-op: a server that already ran is never stopped.
func StopServer(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	// SIGTERM is not supported on Windows; fall back to Kill there.
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		_ = cmd.Process.Kill()
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		_ = cmd.Process.Kill()
		<-done
	}
}

// OpenBrowser tries to open url in the default browser. It is
// best-effort: the error only tells the caller to print the URL
// instead, it is never fatal.
func OpenBrowser(url string) error {
	var cmds [][]string
	switch runtime.GOOS {
	case "darwin":
		cmds = [][]string{{"open", url}}
	case "windows":
		cmds = [][]string{{"rundll32", "url.dll,FileProtocolHandler", url}}
	default:
		cmds = [][]string{{"xdg-open", url}, {"termux-open-url", url}}
	}
	for _, c := range cmds {
		cmd := exec.Command(c[0], c[1:]...)
		cmd.Stdout = nil
		cmd.Stderr = nil
		cmd.Stdin = nil
		// Run, not Start: an opener can launch fine and still fail
		// (xdg-open exits 3 with "no method available" when no browser
		// is installed). Only a zero exit counts as opened, so the
		// caller can fall back to printing the URL.
		if err := cmd.Run(); err == nil {
			return nil
		}
	}
	return fmt.Errorf("no browser opener found")
}
