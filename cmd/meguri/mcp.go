// Command meguri mcp: the minimal MCP server (Gap 6) on stdio.
//
// Usage:
//
//	meguri mcp [--data-dir DIR] [--allow-write]
//
// The server reads newline-delimited JSON-RPC 2.0 on stdin and
// writes replies on stdout; logs go to stderr so the protocol
// stream stays clean. Tools: read_file, write_file, run_command,
// fetch_page (see internal/agent/mcp.go). Reads and fetches always
// run; writes and commands need --allow-write, granted explicitly
// by the user at launch — the same permission gate Agent Mode uses.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/21xthSerenade/meguri/internal/agent"
	"github.com/21xthSerenade/meguri/internal/app"
	"github.com/21xthSerenade/meguri/internal/config"
	"github.com/21xthSerenade/meguri/internal/crypto"
	"github.com/21xthSerenade/meguri/internal/observability"
)

func mcpFlags(args []string) (dataDir string, allowWrite bool) {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	dataDirFlag := fs.String("data-dir", "", "data directory (default: the standard Meguri data dir)")
	allowWriteFlag := fs.Bool("allow-write", false, "allow MCP clients to write files and run allowlisted commands (off by default)")
	_ = fs.Parse(args)
	return *dataDirFlag, *allowWriteFlag
}

func runMCP(dataDir string, allowWrite bool) {
	log.Printf("meguri %s — MCP server on stdio", app.Version)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load("meguri.yaml")
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Fatalf("load config: %v", err)
		}
		cfg = &config.Config{
			Version: 1,
			Listen:  "127.0.0.1:8080",
			Providers: []config.ProviderConfig{
				{Name: "openai", Type: "openai", Kind: config.KindAPIKey},
			},
		}
	}
	if dataDir == "" {
		dataDir, err = config.DefaultDataDir()
		if err != nil {
			log.Fatalf("data dir: %v", err)
		}
	}
	paths := config.PathsForDir(dataDir)
	a, err := app.New(app.Options{Config: cfg, Paths: paths, LogLevel: observability.LevelInfo})
	if err != nil {
		log.Fatalf("app: %v", err)
	}
	defer a.Shutdown(ctx)
	if err := a.Start(ctx); err != nil {
		log.Fatalf("app start: %v", err)
	}
	deviceKey, err := crypto.LoadOrCreateDeviceKey(filepath.Join(paths.DataDir, "device.key"))
	if err != nil {
		log.Fatalf("device key: %v", err)
	}
	svc := agent.NewService(a.DB, filepath.Join(paths.DataDir, "agent-workspace"), deviceKey)
	if err := os.MkdirAll(svc.WorkspaceRoot, 0o755); err != nil {
		log.Fatalf("agent workspace: %v", err)
	}
	if allowWrite {
		log.Printf("WARNING: --allow-write is on: MCP clients can write files and run allowlisted commands in the agent workspace (%s).", svc.WorkspaceRoot)
	} else {
		log.Printf("write tools are off: start with --allow-write to let MCP clients write files or run commands.")
	}
	if err := agent.RunMCP(ctx, svc, os.Stdin, os.Stdout, allowWrite); err != nil {
		fmt.Fprintf(os.Stderr, "mcp: %v\n", err)
		os.Exit(1)
	}
}
