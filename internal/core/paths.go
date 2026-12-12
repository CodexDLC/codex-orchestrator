package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Paths contains the Codex home locations owned or read by the orchestrator.
type Paths struct {
	Home        string
	Dir         string
	Agents      string
	Hooks       string
	Config      string
	CodexConfig string
	Models      string
	State       string
	KnownModels string
	Executable  string
	Manifest    string
}

// Resolve computes all paths without creating or changing files.
func Resolve(home string) (Paths, error) {
	if strings.TrimSpace(home) == "" {
		home = strings.TrimSpace(os.Getenv("CODEX_HOME"))
	}
	if strings.TrimSpace(home) == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return Paths{}, fmt.Errorf("resolve user home: %w", err)
		}
		home = filepath.Join(userHome, ".codex")
	}

	absHome, err := filepath.Abs(filepath.Clean(home))
	if err != nil {
		return Paths{}, fmt.Errorf("resolve CODEX_HOME %q: %w", home, err)
	}
	dir := filepath.Join(absHome, "orchestrator")
	state := filepath.Join(dir, "state", "go")
	executable := filepath.Join(dir, "codex-orch")
	if os.PathSeparator == '\\' {
		executable += ".exe"
	}

	return Paths{
		Home:        absHome,
		Dir:         dir,
		Agents:      filepath.Join(absHome, "agents"),
		Hooks:       filepath.Join(absHome, "hooks.json"),
		Config:      filepath.Join(dir, "orchestrator.toml"),
		CodexConfig: filepath.Join(absHome, "config.toml"),
		Models:      filepath.Join(absHome, "models_cache.json"),
		State:       state,
		KnownModels: filepath.Join(state, "known_models.json"),
		Executable:  executable,
		Manifest:    filepath.Join(dir, "manifest.json"),
	}, nil
}
