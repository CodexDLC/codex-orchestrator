package install

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"codex-orchestrator/internal/core"
)

type Options struct {
	Home, Language, ModelsCache string
	Yes, Interactive, Force     bool
	Input                       io.Reader
	Output                      io.Writer
}
type manifest struct {
	Version int      `json:"version"`
	Hashes  []string `json:"hashes"`
}
type change struct {
	path   string
	data   []byte
	mode   os.FileMode
	remove bool
}
type backup struct {
	change change
	exists bool
	data   []byte
	mode   os.FileMode
}

func regularFile(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("%s is not a regular file", path)
	}
	return true, nil
}

func validateProfilePaths(paths core.Paths) error {
	for _, path := range []string{paths.Dir, paths.Agents, filepath.Dir(paths.State), paths.State} {
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s is not a regular directory", path)
		}
	}
	if _, err := regularFile(filepath.Join(paths.Dir, "install.lock")); err != nil {
		return err
	}
	return nil
}
func digest(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }
func fileOwned(path string) (bool, error) {
	exists, err := regularFile(path)
	if err != nil || !exists {
		return false, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	firstLine, _, _ := strings.Cut(string(data), "\n")
	return strings.TrimSuffix(firstLine, "\r") == core.ManagedMarker, nil
}

func matchesDesiredFile(path string, desired map[string]bool) (bool, error) {
	if desired[path] {
		return true, nil
	}
	var info os.FileInfo
	for target := range desired {
		if !strings.EqualFold(filepath.Base(path), filepath.Base(target)) {
			continue
		}
		targetInfo, err := os.Stat(target)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, err
		}
		if info == nil {
			info, err = os.Stat(path)
			if err != nil {
				return false, err
			}
		}
		if os.SameFile(info, targetInfo) {
			return true, nil
		}
	}
	return false, nil
}
func verifyExecutable(paths core.Paths) ([]string, error) {
	exists, err := regularFile(paths.Executable)
	if err != nil || !exists {
		return nil, err
	}
	manifestExists, err := regularFile(paths.Manifest)
	if err != nil {
		return nil, err
	}
	if !manifestExists {
		return nil, fmt.Errorf("installed executable %s has no ownership record", paths.Executable)
	}
	raw, err := os.ReadFile(paths.Manifest)
	if err != nil {
		return nil, err
	}
	var record manifest
	if err := json.Unmarshal(raw, &record); err != nil || record.Version != 1 || len(record.Hashes) == 0 {
		return nil, fmt.Errorf("invalid ownership record %s", paths.Manifest)
	}
	current, err := os.ReadFile(paths.Executable)
	if err != nil {
		return nil, err
	}
	hash := digest(current)
	for _, allowed := range record.Hashes {
		if allowed == hash {
			return []string{hash}, nil
		}
	}
	return nil, fmt.Errorf("installed executable does not match ownership record: %s", paths.Executable)
}
func readManifestIfNoExecutable(paths core.Paths) error {
	exists, err := regularFile(paths.Manifest)
	if err != nil || !exists {
		return err
	}
	data, err := os.ReadFile(paths.Manifest)
	if err != nil {
		return err
	}
	var record manifest
	if json.Unmarshal(data, &record) != nil || record.Version != 1 || len(record.Hashes) == 0 {
		return fmt.Errorf("invalid ownership record %s", paths.Manifest)
	}
	return nil
}
func apply(changes []change) error {
	snapshots := make([]backup, 0, len(changes))
	for _, c := range changes {
		exists, err := regularFile(c.path)
		if err != nil {
			return err
		}
		b := backup{change: c, exists: exists}
		if exists {
			b.data, err = os.ReadFile(c.path)
			if err != nil {
				return err
			}
			info, e := os.Stat(c.path)
			if e != nil {
				return e
			}
			b.mode = info.Mode().Perm()
		}
		snapshots = append(snapshots, b)
	}
	for i, c := range changes {
		var err error
		if c.remove {
			err = os.Remove(c.path)
			if errors.Is(err, os.ErrNotExist) {
				err = nil
			}
		} else {
			mode := c.mode
			if snapshots[i].exists {
				mode = snapshots[i].mode
			}
			err = core.AtomicWrite(c.path, c.data, mode)
		}
		if err == nil {
			continue
		}
		var restoreErrors []string
		for j := i - 1; j >= 0; j-- {
			prev := snapshots[j]
			var e error
			if prev.exists {
				e = core.AtomicWrite(prev.change.path, prev.data, prev.mode)
			} else {
				e = os.Remove(prev.change.path)
				if errors.Is(e, os.ErrNotExist) {
					e = nil
				}
			}
			if e != nil {
				restoreErrors = append(restoreErrors, fmt.Sprintf("%s: %v", prev.change.path, e))
			}
		}
		if len(restoreErrors) > 0 {
			return fmt.Errorf("updating %s: %w; rollback: %s", c.path, err, strings.Join(restoreErrors, "; "))
		}
		return fmt.Errorf("updating %s: %w", c.path, err)
	}
	return nil
}
func ask(scanner *bufio.Scanner, out io.Writer, prompt string) (string, error) {
	fmt.Fprint(out, prompt)
	if !scanner.Scan() {
		if scanner.Err() != nil {
			return "", scanner.Err()
		}
		return "", io.EOF
	}
	return strings.TrimSpace(scanner.Text()), nil
}
func defaultAnswer(s string) bool {
	switch strings.ToLower(s) {
	case "", "yes", "y", "да", "д", "ok", "ок":
		return true
	}
	return false
}
func chooseLanguageText(scanner *bufio.Scanner, out io.Writer, selected string) (string, error) {
	if selected != "en" && selected != "ru" {
		return "", fmt.Errorf("language must be en or ru")
	}
	for {
		prompt := fmt.Sprintf("Language [%s] — English/en or Русский/ru (Enter/yes/да = default): ", selected)
		if selected == "ru" {
			prompt = fmt.Sprintf("Язык [%s] — Русский/ru или English/en (Enter/yes/да = по умолчанию): ", selected)
		}
		value, err := ask(scanner, out, prompt)
		if err != nil {
			return "", err
		}
		if defaultAnswer(value) {
			return selected, nil
		}
		switch strings.ToLower(value) {
		case "en", "english", "английский":
			return "en", nil
		case "ru", "russian", "русский":
			return "ru", nil
		default:
			fmt.Fprintln(out, "Choose en/English or ru/Русский / Выберите en/English или ru/Русский.")
		}
	}
}
func askYes(scanner *bufio.Scanner, out io.Writer, prompt string, def bool) (bool, error) {
	for {
		s, e := ask(scanner, out, prompt)
		if e != nil {
			return false, e
		}
		if s == "" {
			return def, nil
		}
		switch strings.ToLower(s) {
		case "yes", "y", "да", "д", "ok", "ок":
			return true, nil
		case "no", "n", "нет", "н":
			return false, nil
		}
		fmt.Fprintln(out, "Enter yes or no / Введите да или нет.")
	}
}
func chooseRolesText(scanner *bufio.Scanner, out io.Writer, models []core.Model, roles map[string]core.Role, lang string) (map[string]core.Role, error) {
	for i, m := range models {
		fmt.Fprintf(out, "  %d. %s (%s)\n", i+1, m.Slug, strings.Join(m.Efforts, ", "))
	}
	for _, name := range roleNames(roles) {
		role := roleForSelection(name, roles)
		var selected core.Model
		for {
			prompt := fmt.Sprintf("Role %s, model [%s], number or slug (Enter/yes = default): ", name, role.Model)
			if lang == "ru" {
				prompt = fmt.Sprintf("Роль %s, модель [%s], номер или slug (Enter/yes/да = по умолчанию): ", name, role.Model)
			}
			value, e := ask(scanner, out, prompt)
			if e != nil {
				return nil, e
			}
			if defaultAnswer(value) && role.Model != "" {
				value = role.Model
			}
			if n, e := strconv.Atoi(value); e == nil && n >= 1 && n <= len(models) {
				value = models[n-1].Slug
			}
			for _, m := range models {
				if m.Slug == value {
					selected = m
					break
				}
			}
			if selected.Slug != "" && len(selected.Efforts) > 0 {
				break
			}
			selected = core.Model{}
			fmt.Fprintf(out, "Unknown model / Неизвестная модель: %s\n", value)
		}
		for {
			prompt := fmt.Sprintf("Reasoning effort [%s] (%s; Enter/yes = default): ", role.ReasoningEffort, strings.Join(selected.Efforts, ", "))
			if lang == "ru" {
				prompt = fmt.Sprintf("Уровень рассуждения [%s] (%s; Enter/yes/да = по умолчанию): ", role.ReasoningEffort, strings.Join(selected.Efforts, ", "))
			}
			value, e := ask(scanner, out, prompt)
			if e != nil {
				return nil, e
			}
			if defaultAnswer(value) {
				value = role.ReasoningEffort
			}
			valid := false
			for _, effort := range selected.Efforts {
				if value == effort {
					valid = true
					break
				}
			}
			if valid {
				role.Model = selected.Slug
				role.ReasoningEffort = value
				break
			}
			fmt.Fprintf(out, "Unsupported effort / Неподдерживаемый уровень: %s\n", value)
		}
		roles[name] = role
	}
	return roles, nil
}

func Configure(paths core.Paths, opts Options, sync bool) error {
	if opts.Input == nil {
		opts.Input = os.Stdin
	}
	if opts.Output == nil {
		opts.Output = os.Stdout
	}
	if err := validateProfilePaths(paths); err != nil {
		return err
	}
	unlock, err := core.Lock(filepath.Join(paths.Dir, "install.lock"), 10*time.Second)
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := regularFile(paths.KnownModels + ".lock"); err != nil {
		return err
	}
	unlockModels, err := core.Lock(paths.KnownModels+".lock", 5*time.Second)
	if err != nil {
		return err
	}
	defer unlockModels()
	currentExe, err := os.Executable()
	if err != nil {
		return err
	}
	currentExe, err = filepath.Abs(currentExe)
	if err != nil {
		return err
	}
	if runtime.GOOS == "windows" && strings.EqualFold(filepath.Clean(currentExe), filepath.Clean(paths.Executable)) {
		return fmt.Errorf("run sync/install from the downloaded binary outside %s", paths.Executable)
	}
	previous, err := verifyExecutable(paths)
	if err != nil {
		return err
	}
	if err = readManifestIfNoExecutable(paths); err != nil {
		return err
	}
	binaryData, err := os.ReadFile(currentExe)
	if err != nil {
		return err
	}
	cfg, err := core.LoadConfig(paths)
	fresh := errors.Is(err, os.ErrNotExist)
	if err != nil && !fresh {
		return err
	}
	if fresh {
		cfg = core.DefaultConfig()
	}
	before := cfg
	// Copy the role map so migration cannot mutate the before snapshot.
	before.Roles = make(map[string]core.Role, len(cfg.Roles))
	for k, v := range cfg.Roles {
		before.Roles[k] = v
	}
	for legacyName, targetName := range core.LegacyRoleMigrations {
		if _, old := cfg.Roles[legacyName]; old {
			if _, exists := cfg.Roles[targetName]; exists {
				return fmt.Errorf("both %s and %s exist in configuration", legacyName, targetName)
			}
			if sync {
				cfg.Roles[targetName] = cfg.Roles[legacyName]
				delete(cfg.Roles, legacyName)
			}
		}
	}
	if opts.Language != "" {
		if opts.Language != "ru" && opts.Language != "en" {
			return fmt.Errorf("language must be ru or en")
		}
		cfg.Language = opts.Language
	}
	if opts.ModelsCache != "" {
		abs, e := filepath.Abs(opts.ModelsCache)
		if e != nil {
			return e
		}
		cfg.ModelsCache = abs
	}
	cache := cfg.ModelCache(paths)
	all, err := core.LoadModels(cache)
	if err != nil {
		return fmt.Errorf("models cache %s: %w", cache, err)
	}
	models := core.VisibleModels(all)
	if len(models) == 0 {
		return fmt.Errorf("models cache %s has no visible models", cache)
	}
	if sync && !fresh {
		if err := reportChanges(paths, models, cfg.Roles, opts.Output); err != nil {
			return err
		}
	}
	interactive := (!opts.Yes && !sync) || (!opts.Yes && opts.Interactive)
	terminal := interactive && terminalIO(opts.Input, opts.Output)
	input := opts.Input
	if terminal {
		input = singleByteReader{reader: input}
	}
	scanner := bufio.NewScanner(input)
	if fresh {
		recommended, recErr := core.RecommendRoles(all)
		if recErr != nil && !interactive {
			return fmt.Errorf("cannot automatically select models: %w", recErr)
		}
		if recErr == nil {
			cfg.Roles = recommended
		} else {
			cfg.Roles = map[string]core.Role{}
		}
	}
	core.AddExpertIfAvailable(cfg.Roles, models)
	if _, ok := cfg.Roles["expert"]; !ok {
		if _, legacy := cfg.Roles["coder_expert"]; !legacy {
			fmt.Fprintln(opts.Output, "expert unavailable / недоступен: gpt-6.3-astra (medium)")
		}
	}
	if interactive {
		if opts.Language == "" {
			if terminal {
				cfg.Language, err = chooseLanguageTerminal(opts.Input, opts.Output, cfg.Language)
			} else {
				cfg.Language, err = chooseLanguageText(scanner, opts.Output, cfg.Language)
			}
			if err != nil {
				return err
			}
		}
		if terminal {
			cfg.Roles, err = chooseRolesTerminal(opts.Input, opts.Output, models, cfg.Roles, cfg.Language)
		} else {
			cfg.Roles, err = chooseRolesText(scanner, opts.Output, models, cfg.Roles, cfg.Language)
		}
		if err != nil {
			return err
		}
		if fresh {
			cfg.NotifyNewModels, err = askYes(scanner, opts.Output, "Notify about new models / Уведомлять о новых моделях? [Y/n] ", true)
			if err != nil {
				return err
			}
		}
	}
	hookData, err := updateHooks(paths, true)
	if err != nil {
		return err
	}
	// Create a recovery record before replacing the binary; it authorizes both hashes.
	nextHash := digest(binaryData)
	hashes := append(previous, nextHash)
	transition, _ := json.MarshalIndent(manifest{Version: 1, Hashes: hashes}, "", "  ")
	final, _ := json.MarshalIndent(manifest{Version: 1, Hashes: []string{nextHash}}, "", "  ")
	changes := []change{{path: paths.Manifest, data: append(transition, '\n'), mode: 0600}, {path: paths.Executable, data: binaryData, mode: 0755}}
	if fresh || !reflect.DeepEqual(before, cfg) {
		if !fresh {
			owned, err := fileOwned(paths.Config)
			if err != nil {
				return err
			}
			if !owned {
				return fmt.Errorf("configuration is not marked as managed: %s", paths.Config)
			}
		}
		data, e := core.EncodeConfig(paths, cfg)
		if e != nil {
			return e
		}
		changes = append(changes, change{path: paths.Config, data: data, mode: 0600})
	}
	known, err := core.KnownModelsJSON(models)
	if err != nil {
		return err
	}
	changes = append(changes, change{path: paths.KnownModels, data: known, mode: 0600})
	roleNames := make([]string, 0, len(cfg.Roles))
	for name := range cfg.Roles {
		roleNames = append(roleNames, name)
	}
	sort.Strings(roleNames)
	desired := map[string]bool{}
	for _, name := range roleNames {
		if filepath.Base(name) != name || name == "." || name == ".." {
			return fmt.Errorf("invalid role name %q", name)
		}
		target := filepath.Join(paths.Agents, name+".toml")
		desired[target] = true
		exists, e := regularFile(target)
		if e != nil {
			return e
		}
		owned, e := fileOwned(target)
		if e != nil {
			return e
		}
		if exists && !owned && !opts.Force {
			allow := false
			if interactive {
				allow, e = askYes(scanner, opts.Output, fmt.Sprintf("Overwrite unmanaged agent %s? [y/N] ", target), false)
				if e != nil {
					return e
				}
			}
			if !allow {
				if name == "expert" {
					return fmt.Errorf("cannot register expert: unmanaged agent file %s", target)
				}
				fmt.Fprintf(opts.Output, "Skipped unmanaged agent %s\n", target)
				continue
			}
		}
		data, e := core.RenderAgent(name, cfg.Roles[name], cfg.Language)
		if e != nil {
			return e
		}
		changes = append(changes, change{path: target, data: data, mode: 0600})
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
		keep, err := matchesDesiredFile(target, desired)
		if err != nil {
			return err
		}
		if keep {
			continue
		}
		owned, e := fileOwned(target)
		if e != nil {
			return e
		}
		if owned {
			changes = append(changes, change{path: target, remove: true})
		}
	}
	changes = append(changes, change{path: paths.Hooks, data: hookData, mode: 0600}, change{path: paths.Manifest, data: append(final, '\n'), mode: 0600})
	if err := apply(changes); err != nil {
		return fmt.Errorf("installation failed: %w; rerun the same command", err)
	}
	fmt.Fprintf(opts.Output, "Installed in %s. Trust the hooks in Codex Settings → Code → Hooks or /hooks.\n", paths.Home)
	return nil
}
