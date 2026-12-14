package install

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"codex-orchestrator/internal/core"
)

func TestWizardSelectionDefaultsAndMissingValues(t *testing.T) {
	values := []string{"medium", "high"}
	options, selected := selectionOptions(values, "high", "ru")
	if selected != "high" || len(options) != 2 || options[1].Value != "high" {
		t.Fatalf("existing choice: %q, %#v", selected, options)
	}
	options, selected = selectionOptions(values, "removed", "ru")
	if selected != "" || len(options) != 3 || options[0].Value != "" || options[0].Key != "Выберите вариант" {
		t.Fatalf("missing choice must require selection: %q, %#v", selected, options)
	}
}

func TestWizardTextSelectionAndPrompts(t *testing.T) {
	models := []core.Model{
		{Slug: "luna", Efforts: []string{"medium", "high"}},
		{Slug: "terra", Efforts: []string{"low", "high"}},
	}
	roles := map[string]core.Role{
		"coder":         {Model: "luna", ReasoningEffort: "high", Kind: "coder"},
		"coder_deep":    {Model: "terra", ReasoningEffort: "low", Kind: "coder"},
		"explorer":      {Model: "luna", ReasoningEffort: "medium", Kind: "readonly"},
		"code_reviewer": {Model: "luna", ReasoningEffort: "high", Kind: "reviewer"},
	}
	answers := "да\nда\n2\nlow\n\n\nyes\nyes\n"
	var output bytes.Buffer
	chosen, err := chooseRolesText(bufio.NewScanner(strings.NewReader(answers)), &output, models, roles, "ru")
	if err != nil {
		t.Fatal(err)
	}
	if chosen["coder"].Model != "luna" || chosen["coder"].ReasoningEffort != "high" || chosen["coder_deep"].Model != "terra" {
		t.Fatalf("unexpected selections: %#v", chosen)
	}
	if !strings.Contains(output.String(), "Enter/yes/да = по умолчанию") {
		t.Fatalf("missing default hint: %s", output.String())
	}
	if terminalIO(strings.NewReader(answers), &output) {
		t.Fatal("redirected input and output selected terminal mode")
	}
}

func TestWizardTextRejectsUnavailableDefaults(t *testing.T) {
	models := []core.Model{{Slug: "available", Efforts: []string{"high"}}}
	roles := map[string]core.Role{
		"coder":         {Model: "removed", ReasoningEffort: "low", Kind: "coder"},
		"coder_deep":    {Model: "available", ReasoningEffort: "high", Kind: "coder"},
		"explorer":      {Model: "available", ReasoningEffort: "high", Kind: "readonly"},
		"code_reviewer": {Model: "available", ReasoningEffort: "high", Kind: "reviewer"},
	}
	var output bytes.Buffer
	answers := "\n1\n\nhigh\n\n\n\n\n\n\n"
	chosen, err := chooseRolesText(bufio.NewScanner(strings.NewReader(answers)), &output, models, roles, "en")
	if err != nil {
		t.Fatal(err)
	}
	if chosen["coder"].Model != "available" || chosen["coder"].ReasoningEffort != "high" {
		t.Fatalf("unexpected coder: %#v", chosen["coder"])
	}
	if !strings.Contains(output.String(), "Unknown model") || !strings.Contains(output.String(), "Unsupported effort") {
		t.Fatalf("unavailable choices were not rejected: %s", output.String())
	}
}

func TestWizardSingleByteReaderKeepsFollowingTerminalInput(t *testing.T) {
	input := strings.NewReader("ru\nnext\n")
	scanner := bufio.NewScanner(singleByteReader{reader: input})
	if !scanner.Scan() || scanner.Text() != "ru" {
		t.Fatal("first prompt could not be read")
	}
	rest := make([]byte, 4)
	if _, err := input.Read(rest); err != nil || string(rest) != "next" {
		t.Fatalf("following input consumed: %q, %v", rest, err)
	}
}

func TestChooseLanguageTextDefaultsAndExplicitValues(t *testing.T) {
	for _, tc := range []struct {
		name, selected, answer, want string
	}{
		{name: "empty keeps current", selected: "en", answer: "", want: "en"},
		{name: "yes keeps current", selected: "ru", answer: "yes", want: "ru"},
		{name: "Russian code", selected: "en", answer: "ru", want: "ru"},
		{name: "English label", selected: "ru", answer: "English", want: "en"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := bufio.NewScanner(strings.NewReader(tc.answer + "\nnext\n"))
			var output bytes.Buffer
			got, err := chooseLanguageText(input, &output, tc.selected)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("chooseLanguageText() = %q, want %q", got, tc.want)
			}
			if !input.Scan() || input.Text() != "next" {
				t.Fatalf("following input was lost: %q", input.Text())
			}
			if !strings.Contains(output.String(), "Enter/yes/да = default") && !strings.Contains(output.String(), "Enter/yes/да = по умолчанию") {
				t.Fatalf("missing default hint: %s", output.String())
			}
		})
	}
}

func TestChooseLanguageTextRetriesInvalidValue(t *testing.T) {
	input := bufio.NewScanner(strings.NewReader("fr\nрусский\nnext\n"))
	var output bytes.Buffer
	got, err := chooseLanguageText(input, &output, "en")
	if err != nil {
		t.Fatal(err)
	}
	if got != "ru" || !strings.Contains(output.String(), "Choose en/English or ru/Русский") {
		t.Fatalf("unexpected result or missing retry message: %q, %s", got, output.String())
	}
	if !input.Scan() || input.Text() != "next" {
		t.Fatalf("input after retry was lost: %q", input.Text())
	}
}

func TestConfigureInteractiveLanguageCanChangeExistingProfile(t *testing.T) {
	home := filepath.Join(t.TempDir(), "codex home")
	if err := os.MkdirAll(home, 0700); err != nil {
		t.Fatal(err)
	}
	paths, err := core.Resolve(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(paths.Agents, 0700); err != nil {
		t.Fatal(err)
	}
	models := `{"models":[{"slug":"gpt-6-luna","display_name":"Luna","visibility":"list","default_reasoning_level":"high","supported_reasoning_levels":[{"effort":"medium"},{"effort":"high"}]},{"slug":"gpt-6.1-terra","display_name":"Terra","visibility":"list","default_reasoning_level":"high","supported_reasoning_levels":[{"effort":"medium"},{"effort":"high"}]},{"slug":"gpt-6.2-sol","display_name":"Sol","visibility":"list","default_reasoning_level":"medium","supported_reasoning_levels":[{"effort":"medium"},{"effort":"high"}]}]}`
	if err := os.WriteFile(paths.Models, []byte(models), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Configure(paths, Options{Language: "en", Yes: true, Input: strings.NewReader(""), Output: &bytes.Buffer{}}, false); err != nil {
		t.Fatalf("initial install: %v", err)
	}
	before, err := core.LoadConfig(paths)
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	answers := "ru\n" + strings.Repeat("\n", 8)
	if err := Configure(paths, Options{Interactive: true, Input: strings.NewReader(answers), Output: &output}, true); err != nil {
		t.Fatalf("interactive sync: %v", err)
	}
	after, err := core.LoadConfig(paths)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "Language [en]") {
		t.Fatalf("language prompt did not use the current profile language: %s", output.String())
	}
	if after.Language != "ru" || !reflect.DeepEqual(after.Roles, before.Roles) {
		t.Fatalf("language or saved role selections changed unexpectedly: language=%q roles=%#v", after.Language, after.Roles)
	}
}

func TestExpertUpgrade(t *testing.T) {
	paths, err := core.Resolve(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(paths.Agents, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := core.DefaultConfig()
	delete(cfg.Roles, "coder_expert")
	for name, r := range cfg.Roles {
		r.Model = "custom-" + name
		cfg.Roles[name] = r
	}
	if err = core.SaveConfig(paths, cfg); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(paths.Models, []byte(`[{"slug":"gpt-6.3-astra","visibility":"list","supported_reasoning_levels":["medium"]}]`), 0600); err != nil {
		t.Fatal(err)
	}
	expertPath := filepath.Join(paths.Agents, "coder_expert.toml")
	foreign := []byte("name = 'personal'\n")
	if err = os.WriteFile(expertPath, foreign, 0600); err != nil {
		t.Fatal(err)
	}
	opts := Options{Yes: true, Input: strings.NewReader(""), Output: &bytes.Buffer{}}
	if err = Configure(paths, opts, true); err == nil || !strings.Contains(err.Error(), "unmanaged agent file") {
		t.Fatalf("expected conflict: %v", err)
	}
	if got, err := os.ReadFile(expertPath); err != nil || !bytes.Equal(got, foreign) {
		t.Fatalf("foreign file changed: %v %q", err, got)
	}
	if got, err := core.LoadConfig(paths); err != nil || !reflect.DeepEqual(got.Roles, cfg.Roles) {
		t.Fatalf("config changed: %v %+v", err, got.Roles)
	}
	if err = os.Remove(expertPath); err != nil {
		t.Fatal(err)
	}
	for _, effort := range []string{"medium", "high"} {
		if err = Configure(paths, Options{Yes: true, Input: strings.NewReader(""), Output: &bytes.Buffer{}}, true); err != nil {
			t.Fatal(err)
		}
		cfg.Roles["coder_expert"] = core.Role{Model: "gpt-6.3-astra", ReasoningEffort: effort, Kind: "coder"}
		got, err := core.LoadConfig(paths)
		if err != nil || !reflect.DeepEqual(cfg.Roles, got.Roles) {
			t.Fatalf("%v %+v", err, got.Roles)
		}
		if _, err = os.Stat(filepath.Join(paths.Agents, "coder_expert.toml")); err != nil {
			t.Fatal(err)
		}
		r := cfg.Roles["coder_expert"]
		r.ReasoningEffort = "high"
		cfg.Roles["coder_expert"] = r
		if err = core.SaveConfig(paths, cfg); err != nil {
			t.Fatal(err)
		}
	}
}
