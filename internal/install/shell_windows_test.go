//go:build windows

package install

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"codex-orchestrator/internal/core"
)

func TestSpacedWindowsHookShell(t *testing.T) {
	root := newWindowsHookTestDir(t)
	spacedRoot := filepath.Join(root, "Имя с пробелами")
	if !safeWindowsPath(spacedRoot, true) {
		t.Skipf("working directory requires encoded command: %s", root)
	}
	if err := os.Mkdir(spacedRoot, 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(spacedRoot, "helper.go")
	code := `package main
import("encoding/json";"io";"os")
func main(){input,_:=io.ReadAll(os.Stdin);if string(input)=="exit"{os.Exit(7)};json.NewEncoder(os.Stdout).Encode(map[string]any{"args":os.Args[1:],"input":string(input)})}`
	if err := os.WriteFile(source, []byte(code), 0600); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(spacedRoot, "программа с пробелами.exe")
	if output, err := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go.exe"), "build", "-o", exe, source).CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, output)
	}
	command, _, err := hookCommands(core.Paths{Home: spacedRoot, Executable: exe})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(command, `\cmd.exe /d /v:off /c call `) {
		t.Fatalf("expected transparent command, got %q", command)
	}
	for _, shell := range []string{"cmd.exe", "powershell.exe"} {
		t.Run(shell, func(t *testing.T) {
			newCommand := func() *exec.Cmd {
				if shell != "cmd.exe" {
					return exec.Command(shell, "-NoProfile", "-NonInteractive", "-Command", command)
				}
				cmd := exec.Command(shell)
				cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: fmt.Sprintf(`"%s" /E:ON /V:OFF /D /C "%s"`, cmd.Path, command)}
				return cmd
			}
			cmd := newCommand()
			cmd.Stdin = strings.NewReader("unicode input")
			output, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("spaced command: %v, output %q, command %q", err, output, command)
			}
			var result struct {
				Args  []string `json:"args"`
				Input string   `json:"input"`
			}
			if err := json.Unmarshal(output, &result); err != nil || len(result.Args) != 3 || result.Args[0] != "hook" || result.Args[1] != "--codex-home" || result.Args[2] != spacedRoot || result.Input != "unicode input" {
				t.Fatalf("spaced args/input: %s (%v)", output, err)
			}
			cmd = newCommand()
			cmd.Stdin = strings.NewReader("exit")
			if err := cmd.Run(); err == nil {
				t.Fatal("nonzero native exit was reported as success")
			}
		})
	}
}
