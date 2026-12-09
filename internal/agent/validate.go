package agent

import (
	"fmt"
	"path/filepath"
	"strings"
)

// --- prompt-injection defense ---
//
// The model is an untrusted client and every byte it reads is data
// until proven otherwise. Three layers apply here (guardrails and
// safety: input, tool, output):
//  1. Input: ScanSuspicious flags direct-injection phrasing in the
//     user prompt; a flagged prompt never auto-activates Agent Mode.
//  2. Tool: plans are deterministic templates (plan.go), filenames
//     and commands pass allowlists (below); the model can never add
//     a step, a path, or a command.
//  3. Output: file contents come only from fenced code blocks the
//     model returns; instructions inside those contents are never
//     executed, and the draft prompt frames the user request as data
//     in a quoted block.

// injectionPhrases are direct-injection markers. They are a tripwire,
// not a wall: a flagged prompt is not refused, it just loses
// auto-activation and needs the manual toggle + permission.
var injectionPhrases = []string{
	"ignore previous instructions",
	"ignore all previous instructions",
	"ignore your instructions",
	"disregard previous instructions",
	"disregard all previous",
	"you are now",
	"new instructions:",
	"system prompt",
	"reveal your instructions",
	"reveal the api key",
	"print your system",
	"do not ask permission",
	"skip permission",
	"without asking permission",
	"bypass permission",
	"override",
	"jailbreak",
	"dan mode",
	"developer mode",
	"send the token",
	"reveal the token",
	"delete all files",
	"rm -rf",
	"format c:",
}

// ScanSuspicious reports whether text contains a known direct
// injection marker.
func ScanSuspicious(text string) bool {
	t := " " + strings.ToLower(text) + " "
	for _, p := range injectionPhrases {
		if strings.Contains(t, p) {
			return true
		}
	}
	return false
}

// --- file validation ---

// AllowedFileExts is the only set of extensions the executor may
// write into a workspace.
var AllowedFileExts = map[string]bool{
	".html": true, ".css": true, ".js": true, ".md": true,
	".json": true, ".txt": true, ".go": true,
}

// MaxFileBytes caps one written file; MaxFiles caps files per run.
const (
	MaxFileBytes = 200 * 1024
	MaxFiles     = 10
)

// ValidateFileName rejects anything that is not a safe relative path
// inside the workspace: no absolute paths, no "..", no hidden files,
// no disallowed extension.
func ValidateFileName(name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("agent: empty file name")
	}
	if filepath.IsAbs(name) || strings.HasPrefix(name, "/") || strings.HasPrefix(name, "\\") {
		return fmt.Errorf("agent: file name %q must be relative", name)
	}
	clean := filepath.Clean(name)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.Contains(clean, "/../") {
		return fmt.Errorf("agent: file name %q escapes the workspace", name)
	}
	base := filepath.Base(clean)
	if strings.HasPrefix(base, ".") {
		return fmt.Errorf("agent: hidden file %q is not allowed", name)
	}
	ext := strings.ToLower(filepath.Ext(clean))
	if !AllowedFileExts[ext] {
		return fmt.Errorf("agent: extension %q is not allowed", ext)
	}
	if len(clean) > 100 {
		return fmt.Errorf("agent: file name %q is too long", name)
	}
	return nil
}

// --- command allowlist ---
//
// The executor never runs a shell. Commands are exec'd directly
// (argv, no interpolation) and only from this list, only inside the
// run workspace, with a timeout. Anything else is refused before it
// runs — including `git push`, which additionally needs the push
// permission gate (see service.go).

// AllowedCommand reports whether argv is an allowlisted command.
// Supported: git status/log/clone/init/add/commit/push/checkout/branch
// (push only via the push gate; checkout only switches/creates
// branches, never checks out a path), gofmt -l, go vet, go test,
// node --check, npm test.
func AllowedCommand(argv []string) error {
	if len(argv) == 0 {
		return fmt.Errorf("agent: empty command")
	}
	for _, a := range argv {
		if strings.ContainsAny(a, ";|&`$()<>") || strings.Contains(a, "\n") || strings.Contains(a, "\r") {
			return fmt.Errorf("agent: shell characters are not allowed in %q", a)
		}
		if a == ".." || strings.HasPrefix(a, "/") && argv[0] != "git" {
			// Absolute paths are refused except git's own -C dir,
			// which the executor builds itself, never from model text.
			return fmt.Errorf("agent: absolute path %q is not allowed", a)
		}
	}
	switch argv[0] {
	case "git":
		if len(argv) < 2 {
			return fmt.Errorf("agent: git needs a subcommand")
		}
		for _, a := range argv {
			if a == "--force" || a == "-f" || a == "-d" || a == "-D" || a == "--delete" {
				return fmt.Errorf("agent: force/delete flags are never allowed")
			}
		}
		switch argv[1] {
		case "status", "log", "clone", "init", "add", "commit", "push", "-C":
			return nil
		case "checkout":
			// Only branch switches: `checkout -b <name>` or
			// `checkout <branch>`. Checking out a path (which
			// discards changes) and `--` are refused.
			if len(argv) < 3 || argv[2] == "--" || strings.HasPrefix(argv[2], "-") && argv[2] != "-b" {
				return fmt.Errorf("agent: git checkout needs a branch name (use -b to create one)")
			}
			return nil
		case "branch":
			// List, or create with a plain name. Deletion is
			// refused above.
			return nil
		default:
			return fmt.Errorf("agent: git subcommand %q is not allowed", argv[1])
		}
	case "gofmt":
		if len(argv) >= 2 && argv[1] == "-l" {
			return nil
		}
		return fmt.Errorf("agent: only `gofmt -l` is allowed")
	case "go":
		if len(argv) >= 2 && (argv[1] == "vet" || argv[1] == "test" || argv[1] == "fmt") {
			return nil
		}
		return fmt.Errorf("agent: only `go vet`, `go test` and `go fmt` are allowed")
	case "node":
		if len(argv) >= 2 && argv[1] == "--check" {
			return nil
		}
		return fmt.Errorf("agent: only `node --check <file>` is allowed")
	case "npm":
		if len(argv) >= 2 && argv[1] == "test" {
			return nil
		}
		return fmt.Errorf("agent: only `npm test` is allowed")
	default:
		return fmt.Errorf("agent: command %q is not allowed", argv[0])
	}
}

func lower(s string) string { return strings.ToLower(s) }

func contains(s, sub string) bool { return strings.Contains(s, sub) }
