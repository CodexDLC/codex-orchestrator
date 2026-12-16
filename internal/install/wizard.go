package install

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sort"

	"charm.land/huh/v2"
	"github.com/charmbracelet/x/term"

	"codex-orchestrator/internal/core"
)

// singleByteReader prevents the line scanner from consuming keys intended for
// the terminal selector while retaining the same stream for subsequent prompts.
type singleByteReader struct{ reader io.Reader }

func (r singleByteReader) Read(p []byte) (int, error) {
	if len(p) > 1 {
		p = p[:1]
	}
	return r.reader.Read(p)
}

func terminalIO(input io.Reader, output io.Writer) bool {
	in, ok := input.(*os.File)
	if !ok || !term.IsTerminal(in.Fd()) {
		return false
	}
	out, ok := output.(*os.File)
	return ok && term.IsTerminal(out.Fd())
}

func roleNames(roles map[string]core.Role) []string {
	names := []string{"executor", "specialist"}
	if _, ok := roles["expert"]; ok {
		names = append(names, "expert")
	}
	names = append(names, "researcher", "reviewer")
	var extra []string
	for name := range roles {
		known := false
		for _, current := range names {
			if name == current {
				known = true
				break
			}
		}
		if !known {
			extra = append(extra, name)
		}
	}
	sort.Strings(extra)
	return append(names, extra...)
}

func roleForSelection(name string, roles map[string]core.Role) core.Role {
	role, exists := roles[name]
	if exists {
		return role
	}
	role.Kind = "coder"
	if name == "researcher" || name == "explorer" {
		role.Kind = "readonly"
	}
	if name == "reviewer" || name == "code_reviewer" {
		role.Kind = "reviewer"
	}
	return role
}

func selectionOptions(values []string, selected, lang string) ([]huh.Option[string], string) {
	options := make([]huh.Option[string], 0, len(values)+1)
	found := false
	for _, value := range values {
		if value == selected {
			found = true
		}
	}
	if !found {
		selected = ""
		placeholder := "Select an option"
		if lang == "ru" {
			placeholder = "Выберите вариант"
		}
		options = append(options, huh.NewOption(placeholder, ""))
	}
	for _, value := range values {
		options = append(options, huh.NewOption(value, value))
	}
	return options, selected
}

func selectTerminal(input io.Reader, output io.Writer, title, selected, lang string, values []string) (string, error) {
	if len(values) == 0 {
		return "", fmt.Errorf("%s: no available options", title)
	}
	options, selected := selectionOptions(values, selected, lang)
	field := huh.NewSelect[string]().Title(title).Options(options...).Value(&selected).Validate(func(value string) error {
		if value == "" {
			if lang == "ru" {
				return errors.New("выберите вариант стрелками")
			}
			return errors.New("select an option with the arrow keys")
		}
		return nil
	})
	if err := huh.NewForm(huh.NewGroup(field)).WithAccessible(false).WithInput(input).WithOutput(output).Run(); err != nil {
		return "", fmt.Errorf("selection cancelled or unavailable: %w", err)
	}
	return selected, nil
}

func chooseLanguageTerminal(input io.Reader, output io.Writer, selected string) (string, error) {
	options := []huh.Option[string]{
		huh.NewOption("English", "en"),
		huh.NewOption("Русский", "ru"),
	}
	field := huh.NewSelect[string]().Title("Language / Язык").Options(options...).Value(&selected).Validate(func(value string) error {
		if value != "en" && value != "ru" {
			return errors.New("select English or Русский with the arrow keys")
		}
		return nil
	})
	if err := huh.NewForm(huh.NewGroup(field)).WithAccessible(false).WithInput(input).WithOutput(output).Run(); err != nil {
		return "", fmt.Errorf("language selection cancelled or unavailable: %w", err)
	}
	return selected, nil
}

func chooseRolesTerminal(input io.Reader, output io.Writer, models []core.Model, roles map[string]core.Role, lang string) (map[string]core.Role, error) {
	available := make([]string, 0, len(models))
	for _, model := range models {
		if len(model.Efforts) > 0 {
			available = append(available, model.Slug)
		}
	}
	if len(available) == 0 {
		return nil, errors.New("model cache has no models with supported reasoning levels")
	}
	for _, name := range roleNames(roles) {
		role := roleForSelection(name, roles)
		title := fmt.Sprintf("%s: model", name)
		if lang == "ru" {
			title = fmt.Sprintf("%s: модель", name)
		}
		selected, err := selectTerminal(input, output, title, role.Model, lang, available)
		if err != nil {
			return nil, err
		}
		var model core.Model
		for _, candidate := range models {
			if candidate.Slug == selected {
				model = candidate
				break
			}
		}
		title = fmt.Sprintf("%s: reasoning effort", name)
		if lang == "ru" {
			title = fmt.Sprintf("%s: уровень рассуждения", name)
		}
		effort, err := selectTerminal(input, output, title, role.ReasoningEffort, lang, model.Efforts)
		if err != nil {
			return nil, err
		}
		role.Model = model.Slug
		role.ReasoningEffort = effort
		roles[name] = role
	}
	return roles, nil
}
