package install

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"codex-orchestrator/internal/core"
	"github.com/pelletier/go-toml/v2"
)

func Uninstall(paths core.Paths, out io.Writer) error {
	if err := validateProfilePaths(paths); err != nil {
		return err
	}
	unlock, err := core.Lock(filepath.Join(paths.Dir, "install.lock"), 10*time.Second)
	if err != nil {
		return err
	}
	defer unlock()
	current, err := os.Executable()
	if err != nil {
		return err
	}
	if runtime.GOOS == "windows" && strings.EqualFold(filepath.Clean(current), filepath.Clean(paths.Executable)) {
		return fmt.Errorf("run uninstall from the downloaded binary outside %s", paths.Executable)
	}
	if _, err = verifyExecutable(paths); err != nil {
		return err
	}
	if exists, err := regularFile(paths.Executable); err != nil {
		return err
	} else if !exists {
		return fmt.Errorf("no Go installation at %s", paths.Executable)
	}
	hookBytes, err := updateHooks(paths, false)
	if err != nil {
		return err
	}
	changes := []change{}
	if exists, e := regularFile(paths.Hooks); e != nil {
		return e
	} else if exists {
		changes = append(changes, change{path: paths.Hooks, data: hookBytes, mode: 0600})
	}
	entries, e := os.ReadDir(paths.Agents)
	if e != nil && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".toml") {
			continue
		}
		target := filepath.Join(paths.Agents, entry.Name())
		owned, e := fileOwned(target)
		if e != nil {
			return e
		}
		if owned {
			changes = append(changes, change{path: target, remove: true})
		}
	}
	owned, e := fileOwned(paths.Config)
	if e != nil {
		return e
	}
	if owned {
		changes = append(changes, change{path: paths.Config, remove: true})
	}
	for _, p := range []string{paths.Executable, paths.Manifest} {
		exists, e := regularFile(p)
		if e != nil {
			return e
		}
		if exists {
			changes = append(changes, change{path: p, remove: true})
		}
	}
	if err := apply(changes); err != nil {
		return fmt.Errorf("uninstall failed: %w; rerun the same command", err)
	}
	fmt.Fprintf(out, "Uninstalled managed hooks, agents and binary from %s. Runtime state remains in %s.\n", paths.Home, paths.State)
	return nil
}

func Models(paths core.Paths, opts Options) error {
	cfg, err := core.LoadConfig(paths)
	if errors.Is(err, os.ErrNotExist) {
		cfg = core.DefaultConfig()
	} else if err != nil {
		return err
	}
	if opts.ModelsCache != "" {
		cfg.ModelsCache, err = filepath.Abs(opts.ModelsCache)
		if err != nil {
			return err
		}
	}
	models, err := core.LoadModels(cfg.ModelCache(paths))
	if err != nil {
		return fmt.Errorf("models cache: %w", err)
	}
	for _, m := range core.VisibleModels(models) {
		fmt.Fprintf(opts.Output, "%s\t%s\t%s\n", m.Slug, m.DisplayName, strings.Join(m.Efforts, ", "))
	}
	names := make([]string, 0, len(cfg.Roles))
	for n := range cfg.Roles {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		r := cfg.Roles[n]
		fmt.Fprintf(opts.Output, "%s → %s (%s, %s)\n", n, r.Model, r.ReasoningEffort, r.Kind)
	}
	if err := reportChanges(paths, models, cfg.Roles, opts.Output); err != nil {
		return err
	}
	return nil
}

func reportChanges(paths core.Paths, models []core.Model, roles map[string]core.Role, out io.Writer) error {
	known, err := core.LoadKnownModels(paths.KnownModels)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	newModels, missing := core.ModelChanges(models, known, roles)
	if len(newModels) > 0 {
		fmt.Fprintf(out, "New models: %s\n", strings.Join(newModels, ", "))
	}
	if len(missing) > 0 {
		fmt.Fprintf(out, "Missing role models: %s\n", strings.Join(missing, ", "))
	}
	return nil
}
func Doctor(paths core.Paths, opts Options) error {
	failures := 0
	check := func(ok bool, label, detail string) {
		if ok {
			fmt.Fprintf(opts.Output, "[OK] %s: %s\n", label, detail)
		} else {
			fmt.Fprintf(opts.Output, "[FAIL] %s: %s\n", label, detail)
			failures++
		}
	}
	cfg, err := core.LoadConfig(paths)
	check(err == nil, "orchestrator.toml", message(err))
	if err == nil {
		if opts.ModelsCache != "" {
			cfg.ModelsCache, err = filepath.Abs(opts.ModelsCache)
			if err != nil {
				return err
			}
		}
		models, e := core.LoadModels(cfg.ModelCache(paths))
		check(e == nil, "models cache", message(e))
		visible := core.VisibleModels(models)
		for name, role := range cfg.Roles {
			agentPath := filepath.Join(paths.Agents, name+".toml")
			owned, e := fileOwned(agentPath)
			valid := e == nil && owned
			if valid {
				data, readErr := os.ReadFile(agentPath)
				var agent struct {
					Name         string `toml:"name"`
					Description  string `toml:"description"`
					Model        string `toml:"model"`
					Effort       string `toml:"model_reasoning_effort"`
					Instructions string `toml:"developer_instructions"`
				}
				if readErr == nil {
					readErr = toml.Unmarshal(data, &agent)
				}
				if readErr != nil {
					e = readErr
					valid = false
				} else {
					valid = agent.Name == name && agent.Description != "" && agent.Model == role.Model && agent.Effort == role.ReasoningEffort && agent.Instructions != ""
				}
			}
			if valid {
				valid = false
				for _, m := range visible {
					if m.Slug == role.Model {
						for _, effort := range m.Efforts {
							if effort == role.ReasoningEffort {
								valid = true
							}
						}
					}
				}
			}
			check(valid, "agent "+name, message(e))
		}
	}
	_, err = verifyExecutable(paths)
	exists, e := regularFile(paths.Executable)
	check(err == nil && e == nil && exists, "binary", message(err))
	document, err := loadHooks(paths.Hooks)
	valid := err == nil
	command, win, commandErr := hookCommands(paths)
	if commandErr != nil {
		valid = false
		err = commandErr
	}
	if valid {
		hooks, _ := document["hooks"].(map[string]any)
		for _, ev := range hookEvents {
			found := false
			groups, _ := hooks[ev.name].([]any)
			for _, v := range groups {
				g, _ := v.(map[string]any)
				for _, h := range asList(g["hooks"]) {
					handler, _ := h.(map[string]any)
					matcherOK := !ev.matched || g["matcher"] == ".*"
					timeout := fmt.Sprint(handler["timeout"])
					if handler["type"] == "command" && handler["command"] == command && handler["commandWindows"] == win && matcherOK && timeout == fmt.Sprint(ev.timeout) {
						found = true
					}
				}
			}
			if !found {
				valid = false
				break
			}
		}
	}
	check(valid, "hooks.json", message(err))
	hooks, multi, e := core.ReadFeatures(paths.CodexConfig)
	check(e == nil && hooks && multi, "Codex features", message(e))
	if failures != 0 {
		return fmt.Errorf("doctor found %d issue(s)", failures)
	}
	return nil
}
func asList(v any) []any { list, _ := v.([]any); return list }
func message(e error) string {
	if e != nil {
		return e.Error()
	}
	return "ok"
}
