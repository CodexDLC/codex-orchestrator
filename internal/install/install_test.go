package install

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"codex-orchestrator/internal/core"
)

func TestInstallSyncUninstallPreservesForeignData(t *testing.T) {
	root := filepath.Join(t.TempDir(), "codex home")
	if err := os.MkdirAll(filepath.Join(root, "agents"), 0700); err != nil {
		t.Fatal(err)
	}
	p, err := core.Resolve(root)
	if err != nil {
		t.Fatal(err)
	}
	cache := `{"models":[{"slug":"gpt-6-luna","display_name":"Luna","visibility":"list","default_reasoning_level":"high","supported_reasoning_levels":[{"effort":"medium"},{"effort":"high"}]},{"slug":"gpt-6.1-terra","display_name":"Terra","visibility":"list","default_reasoning_level":"high","supported_reasoning_levels":[{"effort":"medium"},{"effort":"high"}]},{"slug":"gpt-6.2-sol","display_name":"Sol","visibility":"list","default_reasoning_level":"medium","supported_reasoning_levels":[{"effort":"medium"},{"effort":"high"}]}]}`
	if err = os.WriteFile(p.Models, []byte(cache), 0600); err != nil {
		t.Fatal(err)
	}
	foreignAgent := filepath.Join(p.Agents, "other.toml")
	if err = os.WriteFile(foreignAgent, []byte("name = 'other'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	foreignPrefix := []byte(core.ManagedMarker + "-other\r\nname = 'foreign'\r\n")
	for _, name := range []string{"foreign.toml", "explorer.toml"} {
		if err := os.WriteFile(filepath.Join(p.Agents, name), foreignPrefix, 0600); err != nil {
			t.Fatal(err)
		}
	}
	caseVariant := filepath.Join(p.Agents, "Executor.toml")
	if err := os.WriteFile(caseVariant, []byte(core.ManagedMarker+"\r\nname = 'old'\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	original := `{"large":900719925474099312345,"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"echo untouched"}]}]}}`
	if err = os.WriteFile(p.Hooks, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	opts := Options{Home: root, Language: "ru", Yes: true, Input: strings.NewReader(""), Output: &output}
	if err = Configure(p, opts, false); err != nil {
		t.Fatalf("install: %v", err)
	}
	if _, err := os.Stat(filepath.Join(p.Agents, "executor.toml")); err != nil {
		t.Fatalf("executor disappeared after install: %v", err)
	}
	for _, name := range []string{"foreign.toml", "explorer.toml"} {
		got, err := os.ReadFile(filepath.Join(p.Agents, name))
		if err != nil || !bytes.Equal(got, foreignPrefix) {
			t.Fatalf("foreign %s changed after install: %v", name, err)
		}
	}
	config, err := os.ReadFile(p.Config)
	if err != nil {
		t.Fatal(err)
	}
	validHooks, err := os.ReadFile(p.Hooks)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Hooks, []byte("{broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Configure(p, opts, true); err == nil {
		t.Fatal("sync accepted malformed hooks")
	}
	if got, err := os.ReadFile(p.Config); err != nil || !bytes.Equal(got, config) {
		t.Fatalf("sync changed config on malformed hooks: %v", err)
	}
	if err := os.WriteFile(p.Hooks, validHooks, 0600); err != nil {
		t.Fatal(err)
	}
	if err = Configure(p, opts, true); err != nil {
		t.Fatalf("sync: %v", err)
	}
	if _, err := os.Stat(filepath.Join(p.Agents, "executor.toml")); err != nil {
		t.Fatalf("executor disappeared after sync: %v", err)
	}
	for _, name := range []string{"foreign.toml", "explorer.toml"} {
		got, err := os.ReadFile(filepath.Join(p.Agents, name))
		if err != nil || !bytes.Equal(got, foreignPrefix) {
			t.Fatalf("foreign %s changed after sync: %v", name, err)
		}
	}
	after, err := os.ReadFile(p.Config)
	if err != nil || !bytes.Equal(config, after) {
		t.Fatalf("configuration changed: %v", err)
	}
	if err = Uninstall(p, &output); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	for _, name := range []string{"foreign.toml", "explorer.toml"} {
		got, err := os.ReadFile(filepath.Join(p.Agents, name))
		if err != nil || !bytes.Equal(got, foreignPrefix) {
			t.Fatalf("foreign %s changed after uninstall: %v", name, err)
		}
	}
	got, err := os.ReadFile(p.Hooks)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(got, []byte("echo untouched")) || !bytes.Contains(got, []byte("900719925474099312345")) {
		t.Fatalf("foreign hooks changed: %s", got)
	}
	if _, err = os.Stat(foreignAgent); err != nil {
		t.Fatalf("foreign agent lost: %v", err)
	}
	if _, err = os.Stat(p.Executable); !os.IsNotExist(err) {
		t.Fatalf("installed executable remains: %v", err)
	}
}

func TestFileOwnedRequiresExactFirstLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "role.toml")
	for _, tc := range []struct {
		content string
		owned   bool
	}{
		{core.ManagedMarker + "\nvalue = 1\n", true},
		{core.ManagedMarker + "\r\nvalue = 1\r\n", true},
		{core.ManagedMarker + "-other\n", false},
		{"# unrelated\n" + core.ManagedMarker + "\n", false},
	} {
		if err := os.WriteFile(path, []byte(tc.content), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := fileOwned(path)
		if err != nil || got != tc.owned {
			t.Fatalf("fileOwned(%q) = %v, %v", tc.content, got, err)
		}
	}
}
func TestUninstallDoesNotRemovePythonOnlyInstall(t *testing.T) {
	p, err := core.Resolve(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(p.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	pythonHook := `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"python3 \"` + filepath.ToSlash(filepath.Join(p.Dir, "hook_entry.py")) + `\""}]}]}}`
	if err = os.WriteFile(p.Hooks, []byte(pythonHook), 0600); err != nil {
		t.Fatal(err)
	}
	if err = Uninstall(p, &bytes.Buffer{}); err == nil {
		t.Fatal("expected no Go installation error")
	}
	got, err := os.ReadFile(p.Hooks)
	if err != nil || string(got) != pythonHook {
		t.Fatalf("Python hooks changed: %s %v", got, err)
	}
}

func TestSyncMigratesLegacyRolesAndCleansOldAgents(t *testing.T) {
	home := filepath.Join(t.TempDir(), "codex home")
	p, err := core.Resolve(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.Agents, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(p.Config), 0700); err != nil {
		t.Fatal(err)
	}
	cache := `{"models":[{"slug":"gpt-6-luna","visibility":"list","supported_reasoning_levels":["medium","high","xhigh"]},{"slug":"gpt-6.1-terra","visibility":"list","supported_reasoning_levels":["high"]},{"slug":"gpt-6.2-sol","visibility":"list","supported_reasoning_levels":["high"]},{"slug":"gpt-6.3-astra","visibility":"list","supported_reasoning_levels":["medium"]}]}`
	if err := os.WriteFile(p.Models, []byte(cache), 0600); err != nil {
		t.Fatal(err)
	}
	legacyCfg := core.ManagedMarker + `
schema_version = 1
language = "en"
default_mode = "orchestrator"

[roles.coder]
model = "gpt-6-luna"
reasoning_effort = "high"
kind = "coder"

[roles.coder_deep]
model = "gpt-6.1-terra"
reasoning_effort = "high"
kind = "coder"

[roles.coder_expert]
model = "gpt-6.3-astra"
reasoning_effort = "medium"
kind = "coder"

[roles.explorer]
model = "gpt-6-luna"
reasoning_effort = "medium"
kind = "readonly"

[roles.code_reviewer]
model = "gpt-6.2-sol"
reasoning_effort = "high"
kind = "reviewer"
`
	if err := os.WriteFile(p.Config, []byte(legacyCfg), 0600); err != nil {
		t.Fatal(err)
	}
	for _, old := range []string{"coder.toml", "coder_deep.toml", "coder_expert.toml", "explorer.toml", "code_reviewer.toml"} {
		if err := os.WriteFile(filepath.Join(p.Agents, old), []byte(core.ManagedMarker+"\nname = '"+strings.TrimSuffix(old, ".toml")+"'\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	if err := Configure(p, Options{Home: home, Yes: true, Input: strings.NewReader(""), Output: &out}, true); err != nil {
		t.Fatalf("sync migration failed: %v", err)
	}
	cfg, err := core.LoadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, newRole := range []string{"executor", "specialist", "expert", "researcher", "reviewer"} {
		if _, ok := cfg.Roles[newRole]; !ok {
			t.Fatalf("missing migrated role %s in %+v", newRole, cfg.Roles)
		}
		if _, err := os.Stat(filepath.Join(p.Agents, newRole+".toml")); err != nil {
			t.Fatalf("missing new agent file %s.toml: %v", newRole, err)
		}
	}
	if cfg.Roles["executor"].ReasoningEffort != "high" {
		t.Fatalf("user reasoning effort lost during migration: %+v", cfg.Roles["executor"])
	}
	for _, old := range []string{"coder.toml", "coder_deep.toml", "coder_expert.toml", "explorer.toml", "code_reviewer.toml"} {
		if _, err := os.Stat(filepath.Join(p.Agents, old)); !os.IsNotExist(err) {
			t.Fatalf("old managed agent %s was not removed", old)
		}
	}
}
