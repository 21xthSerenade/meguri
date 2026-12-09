package config

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Paths locates Meguri's data files on disk. The database, config file,
// backups and logs all live under one data directory so a user can find
// (and back up) everything in one place.
type Paths struct {
	// DataDir is the root: <data>/meguri.db, meguri.yaml, backups/, logs/.
	DataDir string
	// DBPath is the SQLite file.
	DBPath string
	// ConfigPath is the meguri.yaml file.
	ConfigPath string
	// BackupsDir holds versioned backup copies of the database.
	BackupsDir string
	// LogsDir holds local log files.
	LogsDir string
}

// DefaultDataDir returns the per-OS data directory:
//   - Linux: $XDG_DATA_HOME/meguri, else ~/.local/share/meguri
//   - macOS: ~/Library/Application Support/meguri
//   - Windows: %LOCALAPPDATA%\meguri
//   - Other: ~/.meguri
func DefaultDataDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("config: cannot find home directory: %w", err)
	}
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "meguri"), nil
	case "windows":
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			return filepath.Join(local, "meguri"), nil
		}
		return filepath.Join(home, "AppData", "Local", "meguri"), nil
	case "linux":
		if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
			return filepath.Join(xdg, "meguri"), nil
		}
		return filepath.Join(home, ".local", "share", "meguri"), nil
	default:
		return filepath.Join(home, ".meguri"), nil
	}
}

// DefaultPaths returns Paths rooted at the per-OS data directory.
func DefaultPaths() (Paths, error) {
	dataDir, err := DefaultDataDir()
	if err != nil {
		return Paths{}, err
	}
	return PathsForDir(dataDir), nil
}

// PathsForDir returns Paths rooted at dataDir. Useful for tests and for
// users who override the data directory.
func PathsForDir(dataDir string) Paths {
	return Paths{
		DataDir:    dataDir,
		DBPath:     filepath.Join(dataDir, "meguri.db"),
		ConfigPath: filepath.Join(dataDir, "meguri.yaml"),
		BackupsDir: filepath.Join(dataDir, "backups"),
		LogsDir:    filepath.Join(dataDir, "logs"),
	}
}

// EnsureDirs creates the data, backups and logs directories (0755).
// It does not create the database or config file themselves.
func (p Paths) EnsureDirs() error {
	for _, dir := range []string{p.DataDir, p.BackupsDir, p.LogsDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("config: create directory %s: %w", dir, err)
		}
	}
	return nil
}

// ValidatePaths rejects empty or relative data paths before the app
// starts writing anywhere.
func (p Paths) ValidatePaths() error {
	if strings.TrimSpace(p.DataDir) == "" {
		return fmt.Errorf("config: data directory is empty")
	}
	if !filepath.IsAbs(p.DataDir) {
		return fmt.Errorf("config: data directory %q must be absolute", p.DataDir)
	}
	for name, path := range map[string]string{
		"database": p.DBPath,
		"config":   p.ConfigPath,
		"backups":  p.BackupsDir,
		"logs":     p.LogsDir,
	} {
		if strings.TrimSpace(path) == "" {
			return fmt.Errorf("config: %s path is empty", name)
		}
		if filepath.Dir(path) != p.DataDir && name != "backups" && name != "logs" {
			return fmt.Errorf("config: %s path %q is not under the data directory", name, path)
		}
	}
	return nil
}
