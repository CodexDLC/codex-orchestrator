package install

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"codex-orchestrator/internal/core"
)

func newWindowsHookTestDir(t *testing.T) string {
	t.Helper()

	workingDir, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.MkdirTemp(workingDir, "hooktest-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		const attempts = 40
		const retryDelay = 50 * time.Millisecond
		var removeErr error
		for attempt := 0; attempt < attempts; attempt++ {
			if removeErr = os.RemoveAll(root); removeErr == nil {
				return
			}
			time.Sleep(retryDelay)
		}
		t.Errorf("remove Windows hook test directory %q after %d attempts: %v", root, attempts, removeErr)
	})
	return root
}

func TestRegisteredHookShell(t *testing.T) {
	root := filepath.Join(t.TempDir(), "путь с пробелами & $x 'q' ‘ ’ ‚ ‛ %value%")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "helper.go")
	code := `package main
import("encoding/json";"io";"os")
func main(){input,_:=io.ReadAll(os.Stdin);if string(input)=="exit"{os.Exit(7)};json.NewEncoder(os.Stdout).Encode(map[string]any{"args":os.Args[1:],"input":string(input)})}`
	if err := os.WriteFile(source, []byte(code), 0600); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(root, "hook binary")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	goBin := filepath.Join(runtime.GOROOT(), "bin", "go")
	if runtime.GOOS == "windows" {
		goBin += ".exe"
	}
	build := exec.Command(goBin, "build", "-o", exe, source)
	if data, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, data)
	}
	paths := core.Paths{Home: root, Executable: exe}
	command, windows, err := hookCommands(paths)
	if err != nil {
		t.Fatal(err)
	}
	type shell struct {
		name string
		args []string
	}
	shells := []shell{{"/bin/sh", []string{"-c", command}}}
	if runtime.GOOS == "windows" {
		shells = []shell{{"cmd.exe", []string{"/d", "/s", "/c", windows}}, {"powershell.exe", []string{"-NoProfile", "-NonInteractive", "-Command", windows}}}
	}
	for _, sh := range shells {
		t.Run(sh.name, func(t *testing.T) {
			cmd := exec.Command(sh.name, sh.args...)
			cmd.Stdin = strings.NewReader("{\"event\":\"проверка\"}\n")
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("shell: %v stdout %q stderr %q", err, stdout.String(), stderr.String())
			}
			var result struct {
				Args  []string `json:"args"`
				Input string   `json:"input"`
			}
			if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
				t.Fatalf("stdout %q stderr %q: %v", stdout.String(), stderr.String(), err)
			}
			if len(result.Args) != 3 || result.Args[0] != "hook" || result.Args[1] != "--codex-home" || result.Args[2] != root || result.Input != "{\"event\":\"проверка\"}\n" {
				t.Fatalf("bad args or input: %+v stderr %q", result, stderr.String())
			}
		})
	}
}

func TestDirectWindowsHookShell(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows shell test")
	}
	// The system TEMP can contain shell metacharacters. A test directory under
	// the package working directory lets this test exercise the direct branch.
	root := newWindowsHookTestDir(t)
	if !bareWindowsPath(root) {
		t.Skipf("working directory is not a bare Windows path: %s", root)
	}
	source := filepath.Join(root, "helper.go")
	code := `package main
import("encoding/json";"io";"os")
func main(){input,_:=io.ReadAll(os.Stdin);if string(input)=="exit"{os.Exit(7)};json.NewEncoder(os.Stdout).Encode(map[string]any{"args":os.Args[1:],"input":string(input)})}`
	if err := os.WriteFile(source, []byte(code), 0600); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(root, "hook.exe")
	goBin := filepath.Join(runtime.GOROOT(), "bin", "go.exe")
	if output, err := exec.Command(goBin, "build", "-o", exe, source).CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, output)
	}
	paths := core.Paths{Home: root, Executable: exe}
	command, _, err := hookCommands(paths)
	if err != nil {
		t.Fatal(err)
	}
	if command != exe+" hook --codex-home "+root {
		t.Fatalf("expected direct command, got %q", command)
	}
	for _, shell := range []struct {
		name string
		args []string
	}{
		{"cmd.exe", []string{"/d", "/s", "/c", command}},
		{"powershell.exe", []string{"-NoProfile", "-NonInteractive", "-Command", command}},
	} {
		t.Run(shell.name, func(t *testing.T) {
			cmd := exec.Command(shell.name, shell.args...)
			cmd.Stdin = strings.NewReader("{\"event\":\"проверка\"}\n")
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("shell: %v stdout %q stderr %q", err, stdout.String(), stderr.String())
			}
			var result struct {
				Args  []string `json:"args"`
				Input string   `json:"input"`
			}
			if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
				t.Fatalf("decode output %q: %v", stdout.String(), err)
			}
			if len(result.Args) != 3 || result.Args[0] != "hook" || result.Args[1] != "--codex-home" || result.Args[2] != root || result.Input != "{\"event\":\"проверка\"}\n" {
				t.Fatalf("bad args or input: %+v stderr %q", result, stderr.String())
			}
		})
	}
	unicodeRoot := filepath.Join(root, "Пользователь")
	if err := os.Mkdir(unicodeRoot, 0700); err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	unicodeExe := filepath.Join(unicodeRoot, "программа.exe")
	if err := os.WriteFile(unicodeExe, program, 0700); err != nil {
		t.Fatal(err)
	}
	direct := exec.Command(unicodeExe)
	direct.Stdin = strings.NewReader("exit")
	if err := direct.Run(); err == nil {
		t.Fatal("helper failed to return nonzero natively")
	} else if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 7 {
		t.Fatalf("helper native exit: %v", err)
	}
	unicodeCommand, _, err := hookCommands(core.Paths{Home: unicodeRoot, Executable: unicodeExe})
	if err != nil {
		t.Fatal(err)
	}
	if unicodeCommand != unicodeExe+" hook --codex-home "+unicodeRoot {
		t.Fatalf("expected direct Unicode command, got %q", unicodeCommand)
	}
	for _, shell := range []struct {
		name string
		args []string
	}{
		{"cmd.exe", []string{"/d", "/s", "/c", unicodeCommand}},
		{"powershell.exe", []string{"-NoProfile", "-NonInteractive", "-Command", unicodeCommand}},
	} {
		t.Run("unicode/"+shell.name, func(t *testing.T) {
			cmd := exec.Command(shell.name, shell.args...)
			cmd.Stdin = strings.NewReader("unicode input")
			output, err := cmd.Output()
			if err != nil {
				t.Fatalf("Unicode command: %v", err)
			}
			var result struct {
				Args  []string `json:"args"`
				Input string   `json:"input"`
			}
			if err := json.Unmarshal(output, &result); err != nil || len(result.Args) != 3 || result.Args[2] != unicodeRoot || result.Input != "unicode input" {
				t.Fatalf("Unicode args/input: %s (%v)", output, err)
			}
			cmd = exec.Command(shell.name, shell.args...)
			cmd.Stdin = strings.NewReader("exit")
			if err := cmd.Run(); err == nil {
				t.Fatal("nonzero native exit was reported as success")
			} else if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() == 0 {
				t.Fatalf("expected shell nonzero exit, got: %v", err)
			}
		})
	}
}
