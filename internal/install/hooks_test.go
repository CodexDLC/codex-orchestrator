package install

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"codex-orchestrator/internal/core"
)

func TestHooksPreserveUnknownDataAndMixedHandlers(t *testing.T) {
	root := t.TempDir()
	paths := core.Paths{Home: root, Dir: filepath.Join(root, "orchestrator"), Hooks: filepath.Join(root, "hooks.json"), Executable: filepath.Join(root, "orchestrator", "codex-orch")}
	owned, _, err := hookCommands(paths)
	if err != nil {
		t.Fatal(err)
	}
	document := map[string]any{"large": json.Number("900719925474099312345"), "hooks": map[string]any{"PreToolUse": []any{
		map[string]any{"hooks": []any{map[string]any{"type": "command", "command": owned, "commandWindows": "foreign command"}}},
		map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "echo preserve"}}},
	}}}
	data, _ := json.Marshal(document)
	if err := os.WriteFile(paths.Hooks, data, 0600); err != nil {
		t.Fatal(err)
	}
	next, err := updateHooks(paths, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(next), "900719925474099312345") || !strings.Contains(string(next), "foreign command") || !strings.Contains(string(next), "echo preserve") {
		t.Fatalf("foreign data lost: %s", next)
	}
	if err = os.WriteFile(paths.Hooks, next, 0600); err != nil {
		t.Fatal(err)
	}
	removed, err := updateHooks(paths, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(removed), "foreign command") || !strings.Contains(string(removed), "echo preserve") {
		t.Fatalf("uninstall removed foreign data: %s", removed)
	}
}
func TestHooksRejectInvalidBeforeWrite(t *testing.T) {
	dir := t.TempDir()
	p := core.Paths{Hooks: filepath.Join(dir, "hooks.json")}
	for _, input := range []string{"{invalid", `{"hooks": {}} {}`, `{"hooks": []}`} {
		if err := os.WriteFile(p.Hooks, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := updateHooks(p, true); err == nil {
			t.Fatalf("accepted %q", input)
		}
		got, err := os.ReadFile(p.Hooks)
		if err != nil || string(got) != input {
			t.Fatalf("changed input %q: %s %v", input, got, err)
		}
	}
}
func TestLegacyExactOwnership(t *testing.T) {
	root := t.TempDir()
	p := core.Paths{Home: root, Dir: filepath.Join(root, "orchestrator"), Executable: filepath.Join(root, "orchestrator", "codex-orch")}
	legacy := `py -3 "` + filepath.Join(p.Dir, "hook_entry.py") + `"`
	if !managedHandler(map[string]any{"type": "command", "command": legacy}, p) {
		t.Fatal("legacy command not recognized")
	}
	if managedHandler(map[string]any{"type": "command", "command": legacy + " --other"}, p) {
		t.Fatal("different command recognized")
	}
}

func TestWindowsHookPathsAndPreviousGoCommand(t *testing.T) {
	paths := core.Paths{
		Home:       `C:\Users\Example\.codex`,
		Dir:        `C:\Users\Example\.codex\orchestrator`,
		Executable: `C:\Users\Example\.codex\orchestrator\codex-orch.exe`,
		Hooks:      filepath.Join(t.TempDir(), "hooks.json"),
	}
	current, err := windowsHookCommand(paths, `C:\Windows\System32`)
	if err != nil {
		t.Fatal(err)
	}
	if current != paths.Executable+" hook --codex-home "+paths.Home {
		t.Fatalf("ordinary path did not use direct command: %s", current)
	}
	for _, unsafe := range []string{`C:\Users\A B`, `C:\Users\a&b`, `C:\Users\a%b`, `C:\Users\$name`, `C:\Users\“quoted”`, `relative`, `\\server\share`} {
		if bareWindowsPath(unsafe) {
			t.Errorf("path was incorrectly treated as safe: %q", unsafe)
		}
	}
	if !bareWindowsPath(`C:\Users\Имя`) {
		t.Fatal("Cyrillic path was not recognized as a bare path")
	}
	spaced := core.Paths{Home: `C:\Users\Имя Фамилия\.codex`, Executable: `C:\Users\Имя Фамилия\.codex\orchestrator\codex-orch.exe`}
	want := `C:\Windows\System32\cmd.exe /d /v:off /c call "` + spaced.Executable + `" hook --codex-home "` + spaced.Home + `"`
	if got, err := windowsHookCommand(spaced, `C:\Windows\System32`); err != nil || got != want {
		t.Fatalf("spaced path: got %q, want %q", got, want)
	}
	spaced.Home = `C:\Users\Имя & Фамилия\.codex`
	if got, err := windowsHookCommand(spaced, `C:\Windows\System32`); err != nil || got != encodedWindowsHookWithLauncher(spaced, `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`) {
		t.Fatalf("shell metacharacter did not use encoded command: %q", got)
	}
	old := encodedWindowsHookCommand(paths)
	oldCommand := old
	if runtime.GOOS != "windows" {
		oldCommand, _, _ = hookCommands(paths)
	}
	doc := map[string]any{"hooks": map[string]any{"PreToolUse": []any{
		map[string]any{"hooks": []any{map[string]any{"type": "command", "command": oldCommand, "commandWindows": old}}},
		map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "echo keep"}}},
		map[string]any{"hooks": []any{map[string]any{"type": "command", "command": old, "commandWindows": "foreign override"}}},
	}}}
	encoded, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.Hooks, encoded, 0600); err != nil {
		t.Fatal(err)
	}
	updated, err := updateHooks(paths, true)
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]any
	if err := json.Unmarshal(updated, &result); err != nil {
		t.Fatal(err)
	}
	groups := result["hooks"].(map[string]any)["PreToolUse"].([]any)
	if len(groups) != 3 || !strings.Contains(string(updated), "echo keep") || !strings.Contains(string(updated), "foreign override") {
		t.Fatalf("old hook was duplicated or foreign hook lost: %s", updated)
	}
	if err := os.WriteFile(paths.Hooks, updated, 0600); err != nil {
		t.Fatal(err)
	}
	removed, err := updateHooks(paths, false)
	if err != nil || !strings.Contains(string(removed), "foreign override") || !strings.Contains(string(removed), "echo keep") {
		t.Fatalf("uninstall lost foreign handlers or retained current handler: %s %v", removed, err)
	}
	if err := json.Unmarshal(removed, &result); err != nil {
		t.Fatal(err)
	}
	remaining := result["hooks"].(map[string]any)
	if len(remaining) != 1 || len(remaining["PreToolUse"].([]any)) != 2 {
		t.Fatalf("uninstall left managed handlers: %s", removed)
	}
	if !managedHandler(map[string]any{"type": "command", "command": old}, paths) {
		t.Fatal("previous Go hook not recognized for uninstall")
	}
}

func TestSpacedWindowsHookReplacesOldEncodedRegistration(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows hook registration")
	}
	base, err := os.MkdirTemp(".", "hooktest-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	base, err = filepath.Abs(base)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "home with spaces")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	paths := core.Paths{Home: root, Dir: filepath.Join(root, "orchestrator"), Executable: filepath.Join(root, "orchestrator", "codex-orch.exe"), Hooks: filepath.Join(root, "hooks.json")}
	old := encodedWindowsHookCommand(paths)
	oldCommand := old
	if runtime.GOOS != "windows" {
		oldCommand, _, _ = hookCommands(paths)
	}
	doc := map[string]any{"hooks": map[string]any{"PreToolUse": []any{
		map[string]any{"hooks": []any{map[string]any{"type": "command", "command": oldCommand, "commandWindows": old}}},
		map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "echo keep"}}},
	}}}
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.Hooks, data, 0600); err != nil {
		t.Fatal(err)
	}
	updated, err := updateHooks(paths, true)
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]any
	if err := json.Unmarshal(updated, &result); err != nil {
		t.Fatal(err)
	}
	groups := result["hooks"].(map[string]any)["PreToolUse"].([]any)
	if len(groups) != 2 || !strings.Contains(string(updated), "echo keep") || strings.Contains(string(updated), "EncodedCommand") {
		t.Fatalf("old or foreign hook mishandled: %s", updated)
	}
	if err := os.WriteFile(paths.Hooks, updated, 0600); err != nil {
		t.Fatal(err)
	}
	removed, err := updateHooks(paths, false)
	if err != nil || !strings.Contains(string(removed), "echo keep") || strings.Contains(string(removed), "cmd.exe /d /v:off /c call") {
		t.Fatalf("uninstall: %s (%v)", removed, err)
	}
}
