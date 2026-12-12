package install

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf16"

	"codex-orchestrator/internal/core"
)

type hookEvent struct {
	name    string
	matched bool
	timeout int
}

var hookEvents = []hookEvent{
	{"SessionStart", true, 10}, {"UserPromptSubmit", false, 10}, {"PreToolUse", true, 10},
	{"SubagentStart", true, 10}, {"SubagentStop", true, 10}, {"Stop", false, 10}, {"Interrupt", false, 2},
}

func posixQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
func psQuote(s string) string {
	escape := strings.NewReplacer("'", "''", "‘", "‘‘", "’", "’’", "‚", "‚‚", "‛", "‛‛")
	return "'" + escape.Replace(s) + "'"
}

func legacyPSQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// encodedWindowsHookCommand is the original command format and handles paths
// that need quoting in either Windows shell.
func encodedWindowsHookCommand(paths core.Paths) string {
	return encodedWindowsHook(paths, "powershell.exe", legacyPSQuote)
}

func encodedWindowsHookWithLauncher(paths core.Paths, launcher string) string {
	return encodedWindowsHook(paths, launcher, psQuote)
}

func encodedWindowsHook(paths core.Paths, launcher string, quote func(string) string) string {
	script := "& " + quote(paths.Executable) + " hook --codex-home " + quote(paths.Home) + "; exit $LASTEXITCODE"
	units := utf16.Encode([]rune(script))
	raw := make([]byte, len(units)*2)
	for i, unit := range units {
		binary.LittleEndian.PutUint16(raw[i*2:], unit)
	}
	return launcher + " -NoProfile -NonInteractive -EncodedCommand " + base64.StdEncoding.EncodeToString(raw)
}

// bareWindowsPath limits direct invocation to absolute drive paths whose
// characters have the same literal meaning in cmd.exe and PowerShell.
func safeWindowsPath(path string, allowSpaces bool) bool {
	if len(path) < 3 || !((path[0] >= 'a' && path[0] <= 'z') || (path[0] >= 'A' && path[0] <= 'Z')) || path[1] != ':' || (path[2] != '\\' && path[2] != '/') {
		return false
	}
	for _, char := range path[3:] {
		if unicode.IsLetter(char) || unicode.IsDigit(char) || unicode.IsMark(char) || strings.ContainsRune(`\/-_.`, char) || (allowSpaces && char == ' ') {
			continue
		}
		return false
	}
	return true
}

func bareWindowsPath(path string) bool { return safeWindowsPath(path, false) }

func windowsHookCommand(paths core.Paths, systemDir string) (string, error) {
	if bareWindowsPath(paths.Executable) && bareWindowsPath(paths.Home) {
		return paths.Executable + " hook --codex-home " + paths.Home, nil
	}
	if systemDir == "" {
		return "", fmt.Errorf("Windows system directory is empty")
	}
	systemDir = strings.TrimRight(systemDir, `\/`)
	cmd := systemDir + `\cmd.exe`
	if !bareWindowsPath(cmd) {
		return "", fmt.Errorf("system command path requires quoting: %s", cmd)
	}
	if safeWindowsPath(paths.Executable, true) && safeWindowsPath(paths.Home, true) {
		return cmd + ` /d /v:off /c call "` + paths.Executable + `" hook --codex-home "` + paths.Home + `"`, nil
	}
	powershell := systemDir + `\WindowsPowerShell\v1.0\powershell.exe`
	if !bareWindowsPath(powershell) {
		return "", fmt.Errorf("system PowerShell path requires quoting: %s", powershell)
	}
	return encodedWindowsHookWithLauncher(paths, powershell), nil
}
func hookCommands(paths core.Paths) (string, string, error) {
	unix := posixQuote(paths.Executable) + " hook --codex-home " + posixQuote(paths.Home)
	if runtime.GOOS == "windows" {
		if bareWindowsPath(paths.Executable) && bareWindowsPath(paths.Home) {
			win, err := windowsHookCommand(paths, "")
			return win, win, err
		}
		systemDir, err := windowsSystemDirectory()
		if err != nil {
			return "", "", fmt.Errorf("resolve Windows system directory: %w", err)
		}
		win, err := windowsHookCommand(paths, systemDir)
		return win, win, err
	}
	return unix, encodedWindowsHookCommand(paths), nil
}
func legacyCommands(paths core.Paths) map[string]bool {
	commands := map[string]bool{}
	for _, file := range []string{"hook_entry.py", "engine.py"} {
		p := filepath.Join(paths.Dir, file)
		for _, name := range []string{"py -3", "python3"} {
			commands[name+" \""+p+"\""] = true
		}
	}
	return commands
}
func ownedHandler(value any, paths core.Paths, includeLegacy bool, command, win string) bool {
	handler, ok := value.(map[string]any)
	if !ok {
		return false
	}
	if handler["type"] != "command" {
		return false
	}
	exact := map[string]bool{}
	if includeLegacy {
		exact = legacyCommands(paths)
	}
	exact[command] = true
	exact[win] = true
	// This identifies the previous Go installation on both update and removal.
	exact[encodedWindowsHookCommand(paths)] = true
	found := false
	for _, field := range []string{"command", "commandWindows", "command_windows"} {
		if raw, exists := handler[field]; exists {
			s, ok := raw.(string)
			if !ok || (s != "" && !exact[s]) {
				return false
			}
			if exact[s] {
				found = true
			}
		}
	}
	return found
}
func managedHandler(value any, paths core.Paths) bool {
	command, win, err := hookCommands(paths)
	return err == nil && ownedHandler(value, paths, true, command, win)
}
func loadHooks(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	var document map[string]any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&document); err != nil {
		return nil, fmt.Errorf("invalid hooks.json: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return nil, fmt.Errorf("invalid hooks.json: trailing data")
	}
	if document == nil {
		return nil, fmt.Errorf("hooks.json must be an object")
	}
	if val, exists := document["hooks"]; exists {
		if _, ok := val.(map[string]any); !ok {
			return nil, fmt.Errorf("hooks.json hooks must be an object")
		}
	}
	return document, nil
}
func updateHooks(paths core.Paths, install bool) ([]byte, error) {
	command, win, err := hookCommands(paths)
	if err != nil {
		return nil, err
	}
	document, err := loadHooks(paths.Hooks)
	if err != nil {
		return nil, err
	}
	hooks, exists := document["hooks"].(map[string]any)
	if !exists {
		hooks = map[string]any{}
	}
	for event, val := range hooks {
		groups, ok := val.([]any)
		if !ok {
			continue
		}
		cleaned := make([]any, 0, len(groups))
		for _, item := range groups {
			group, ok := item.(map[string]any)
			if !ok {
				cleaned = append(cleaned, item)
				continue
			}
			list, ok := group["hooks"].([]any)
			if !ok {
				cleaned = append(cleaned, item)
				continue
			}
			kept := make([]any, 0, len(list))
			removed := false
			for _, h := range list {
				if ownedHandler(h, paths, install, command, win) {
					removed = true
				} else {
					kept = append(kept, h)
				}
			}
			if !removed {
				cleaned = append(cleaned, item)
				continue
			}
			if len(kept) != 0 {
				group["hooks"] = kept
				cleaned = append(cleaned, group)
				continue
			}
			// Preserve a group if it carries metadata beyond matcher and hooks.
			if len(group) > 2 || (len(group) == 2 && group["matcher"] == nil) {
				group["hooks"] = kept
				cleaned = append(cleaned, group)
			}
		}
		if len(cleaned) == 0 {
			delete(hooks, event)
		} else {
			hooks[event] = cleaned
		}
	}
	if install {
		for _, ev := range hookEvents {
			var groups []any
			if val, ok := hooks[ev.name]; ok {
				groups, ok = val.([]any)
				if !ok {
					return nil, fmt.Errorf("hooks.json event %s must be an array", ev.name)
				}
			}
			handler := map[string]any{"type": "command", "command": command, "commandWindows": win, "timeout": ev.timeout}
			group := map[string]any{"hooks": []any{handler}}
			if ev.matched {
				group["matcher"] = ".*"
			}
			hooks[ev.name] = append(groups, group)
		}
	}
	if len(hooks) > 0 || install {
		document["hooks"] = hooks
	} else {
		delete(document, "hooks")
	}
	result, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(result, '\n'), nil
}
