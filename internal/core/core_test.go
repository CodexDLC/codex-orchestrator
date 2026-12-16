package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/pelletier/go-toml/v2"
)

func testPaths(t *testing.T) Paths {
	t.Helper()
	paths, err := Resolve(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return paths
}

func configuredRoles() map[string]Role {
	return map[string]Role{
		"executor":   {Model: "gpt-6-luna", ReasoningEffort: "high", Kind: "coder"},
		"specialist": {Model: "gpt-6.1-terra", ReasoningEffort: "high", Kind: "coder"},
		"researcher": {Model: "gpt-6-luna", ReasoningEffort: "medium", Kind: "readonly"},
		"reviewer":   {Model: "gpt-6.2-sol", ReasoningEffort: "medium", Kind: "reviewer"},
	}
}

func testConfig() Config {
	cfg := DefaultConfig()
	cfg.Roles = configuredRoles()
	return cfg
}

func TestResolvePaths(t *testing.T) {
	paths, err := Resolve(filepath.Join(t.TempDir(), "Codex Home"))
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(paths.Home) {
		t.Fatalf("Resolve returned a non-absolute home: %q", paths.Home)
	}
	wantState := filepath.Join(paths.Dir, "state", "go")
	if paths.State != wantState {
		t.Fatalf("state path = %q, want %q", paths.State, wantState)
	}
	if paths.Executable == "" || paths.Manifest == "" || paths.CodexConfig == "" {
		t.Fatal("Resolve omitted a required path")
	}
}

func TestConfigRoundTripPreservesUnknownValues(t *testing.T) {
	paths := testPaths(t)
	original := []byte(ManagedMarker + `
schema_version = 1
language = "ru"
default_mode = "direct"
custom_setting = "preserve me"

[roles.coder]
model = "old-model"
reasoning_effort = "high"
kind = "coder"
custom_role_setting = 42

[roles.task_reviewer]
model = "gpt-6.2-sol"
reasoning_effort = "medium"
kind = "reviewer"
custom_reviewer_setting = "migrate me"
`)
	if err := os.MkdirAll(filepath.Dir(paths.Config), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.Config, original, 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadConfig(paths)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Language != "ru" || cfg.DefaultMode != "direct" {
		t.Fatalf("loaded config lost known fields: %+v", cfg)
	}
	if cfg.Roles["coder"].Model != "old-model" {
		t.Fatalf("loaded role = %+v", cfg.Roles["coder"])
	}

	cfg.Roles = configuredRoles()
	encoded, err := EncodeConfig(paths, cfg)
	if err != nil {
		t.Fatal(err)
	}
	var values map[string]any
	if err := toml.Unmarshal(encoded, &values); err != nil {
		t.Fatalf("encoded TOML is invalid: %v", err)
	}
	if values["custom_setting"] != "preserve me" {
		t.Fatalf("unknown root value was lost: %#v", values["custom_setting"])
	}
	roles := values["roles"].(map[string]any)
	executor := roles["executor"].(map[string]any)
	if executor["custom_role_setting"] != int64(42) {
		t.Fatalf("unknown role value was lost: %#v", executor["custom_role_setting"])
	}
	reviewer := roles["reviewer"].(map[string]any)
	if reviewer["custom_reviewer_setting"] != "migrate me" {
		t.Fatalf("legacy role metadata was not migrated: %#v", reviewer)
	}
	if _, exists := roles["task_reviewer"]; exists {
		t.Fatal("legacy reviewer role remained after explicit rename")
	}
	if _, exists := roles["coder"]; exists {
		t.Fatal("legacy coder role remained after explicit rename")
	}
}

func TestConfigRejectsMissingRolesAndBothReviewerNames(t *testing.T) {
	paths := testPaths(t)
	if err := os.MkdirAll(filepath.Dir(paths.Config), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.Config, []byte("language = \"en\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(paths); err == nil || !strings.Contains(err.Error(), "roles") {
		t.Fatalf("LoadConfig error = %v, want explicit missing-roles error", err)
	}

	cfg := testConfig()
	if err := os.WriteFile(paths.Config, []byte(ManagedMarker+`
schema_version = 1
language = "en"
[roles.reviewer]
model = "sol"
reasoning_effort = "medium"
kind = "reviewer"
[roles.task_reviewer]
model = "sol"
reasoning_effort = "medium"
kind = "reviewer"
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := EncodeConfig(paths, cfg); err == nil || !strings.Contains(err.Error(), "both") {
		t.Fatalf("EncodeConfig error = %v, want conflict", err)
	}
}

func TestLoadConfigRejectsIncompleteRoleAssignments(t *testing.T) {
	paths := testPaths(t)
	if err := os.MkdirAll(filepath.Dir(paths.Config), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, fixture := range []string{
		`[roles.coder]
model = "gpt-6-luna"
kind = "coder"
`,
		`[roles.coder]
model = "gpt-6-luna"
reasoning_effort = "high"
`,
	} {
		if err := os.WriteFile(paths.Config, []byte(fixture), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfig(paths); err == nil {
			t.Errorf("LoadConfig accepted an incomplete role: %s", fixture)
		}
	}
}

func TestValidateRoleNameProtectsPathsAndWindowsDeviceNames(t *testing.T) {
	for _, name := range []string{"", "../coder", `a\b`, "CON", "nul", "COM1", strings.Repeat("a", 81)} {
		if err := ValidateRoleName(name); err == nil {
			t.Errorf("ValidateRoleName(%q) succeeded", name)
		}
	}
	for _, name := range []string{"coder", "coder_deep", "code-reviewer", "role7"} {
		if err := ValidateRoleName(name); err != nil {
			t.Errorf("ValidateRoleName(%q): %v", name, err)
		}
	}
}

func TestConfigRejectsCaseFoldedRoleNameCollisions(t *testing.T) {
	paths := testPaths(t)
	cfg := testConfig()
	cfg.Roles["Foo"] = Role{Model: "model", ReasoningEffort: "high", Kind: "coder"}
	cfg.Roles["foo"] = Role{Model: "model", ReasoningEffort: "high", Kind: "coder"}
	if _, err := EncodeConfig(paths, cfg); err == nil || !strings.Contains(err.Error(), "case-insensitive") {
		t.Fatalf("EncodeConfig error = %v, want case-fold collision", err)
	}
	if err := os.MkdirAll(filepath.Dir(paths.Config), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.Config, []byte(`[roles.Foo]
model = "model"
reasoning_effort = "high"
kind = "coder"
[roles.foo]
model = "model"
reasoning_effort = "high"
kind = "coder"
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(paths); err == nil || !strings.Contains(err.Error(), "case-insensitive") {
		t.Fatalf("LoadConfig error = %v, want case-fold collision", err)
	}
}

func TestLoadModelsAliasesAndRecommendations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models_cache.json")
	data := []byte(`{"models":[
{"id":"gpt-5.8-luna","name":"Old Luna","visibility":"list","default_reasoning_level":"medium","supported_reasoning_levels":["low","medium","high"]},
{"slug":"gpt-6-luna","display_name":"New Luna","visibility":"list","default_reasoning_level":"medium","supported_reasoning_levels":[{"effort":"low"},{"effort":"medium"},{"effort":"high"}]},
{"slug":"gpt-6.1-terra","visibility":"list","default_reasoning_level":"low","supported_reasoning_levels":["low","medium","high","xhigh"]},
{"slug":"gpt-6.2-sol","visibility":"list","default_reasoning_level":"low","supported_reasoning_levels":["low","medium","high"]},
{"slug":"gpt-reserve","visibility":"hide","supported_reasoning_levels":["medium"]}
]}`)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	models, err := LoadModels(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 5 || models[0].Slug != "gpt-5.8-luna" || models[0].DisplayName != "Old Luna" {
		t.Fatalf("model aliases were not read: %+v", models[0])
	}
	roles, err := RecommendRoles(models)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Role{
		"executor":   {Model: "gpt-6-luna", ReasoningEffort: "high", Kind: "coder"},
		"specialist": {Model: "gpt-6.1-terra", ReasoningEffort: "high", Kind: "coder"},
		"researcher": {Model: "gpt-6-luna", ReasoningEffort: "medium", Kind: "readonly"},
		"reviewer":   {Model: "gpt-6.2-sol", ReasoningEffort: "high", Kind: "reviewer"},
	}
	if !reflect.DeepEqual(roles, want) {
		t.Fatalf("role recommendations = %#v, want %#v", roles, want)
	}
}

func TestRecommendRolesHasNoArbitraryFamilyOrFabricatedEffort(t *testing.T) {
	if _, err := RecommendRoles([]Model{{Slug: "gpt-6-nova", Visibility: "list", Efforts: []string{"high"}}}); err == nil || !strings.Contains(err.Error(), "executor") {
		t.Fatalf("RecommendRoles error = %v, want missing executor family diagnostic", err)
	}
	models := []Model{
		{Slug: "gpt-6-luna", Visibility: "list"},
		{Slug: "gpt-6.1-terra", Visibility: "list", Efforts: []string{"high"}},
		{Slug: "gpt-6.2-sol", Visibility: "list", Efforts: []string{"medium"}},
	}
	if _, err := RecommendRoles(models); err == nil || !strings.Contains(err.Error(), "supported reasoning effort") {
		t.Fatalf("RecommendRoles error = %v, want missing effort metadata diagnostic", err)
	}
	if visible := VisibleModels([]Model{{Slug: "hidden", Visibility: "hide"}}); len(visible) != 0 {
		t.Fatalf("hidden models unexpectedly became visible: %+v", visible)
	}
}

func TestModelChangesAndKnownModelsSnapshot(t *testing.T) {
	models := []Model{
		{Slug: "gpt-6-luna", Visibility: "list"},
		{Slug: "gpt-7-nova", Visibility: "list"},
		{Slug: "hidden", Visibility: "hide"},
	}
	roles := map[string]Role{
		"coder": {Model: "gpt-6-luna"},
		"deep":  {Model: "missing"},
	}
	newModels, missing := ModelChanges(models, []string{"gpt-6-luna"}, roles)
	if !reflect.DeepEqual(newModels, []string{"gpt-7-nova"}) || !reflect.DeepEqual(missing, []string{"deep:missing"}) {
		t.Fatalf("changes = %v, %v", newModels, missing)
	}
	newModels, _ = ModelChanges(models, nil, roles)
	if len(newModels) != 0 {
		t.Fatalf("absent baseline produced new models: %v", newModels)
	}

	path := filepath.Join(t.TempDir(), "known.json")
	data, err := KnownModelsJSON(models[:2])
	if err != nil {
		t.Fatal(err)
	}
	if err := AtomicWrite(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	known, err := LoadKnownModels(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(known, []string{"gpt-6-luna", "gpt-7-nova"}) {
		t.Fatalf("known snapshot = %v", known)
	}
}

func TestReadFeaturesUsesCodexDefaultsAndAliases(t *testing.T) {
	missingPath := filepath.Join(t.TempDir(), "missing.toml")
	hooks, multiAgent, err := ReadFeatures(missingPath)
	if err != nil || !hooks || !multiAgent {
		t.Fatalf("missing Codex config = %v, %v, %v", hooks, multiAgent, err)
	}

	path := filepath.Join(t.TempDir(), "config.toml")
	for _, fixture := range []struct {
		text           string
		wantHooks      bool
		wantMultiAgent bool
	}{
		{"", true, true},
		{"[features]\ncodex_hooks = false\n", false, true},
		{"[features]\nhooks = true\nmulti_agent = false\n", true, false},
		{"[features]\nhooks = false\nmulti_agent_v2 = true\n", false, true},
		{"[features]\nmulti_agent_v2 = false\n", true, false},
		{"[agents]\nenabled = false\n", true, false},
		{"[features]\nmulti_agent = false\n[agents]\nenabled = true\n", true, true},
	} {
		if err := os.WriteFile(path, []byte(fixture.text), 0o600); err != nil {
			t.Fatal(err)
		}
		hooks, multiAgent, err := ReadFeatures(path)
		if err != nil {
			t.Fatalf("ReadFeatures(%q): %v", fixture.text, err)
		}
		if hooks != fixture.wantHooks || multiAgent != fixture.wantMultiAgent {
			t.Errorf("ReadFeatures(%q) = %v, %v, want %v, %v", fixture.text, hooks, multiAgent, fixture.wantHooks, fixture.wantMultiAgent)
		}
	}
}

func TestRenderAgentAndAtomicWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agents", "executor.toml")
	data, err := RenderAgent("executor", Role{Model: "gpt-6-luna", ReasoningEffort: "high", Kind: "coder"}, "en")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), ManagedMarker+"\n") {
		t.Fatalf("rendered agent lacks marker: %s", data)
	}
	var agent map[string]any
	if err := toml.Unmarshal(data, &agent); err != nil {
		t.Fatalf("rendered invalid TOML: %v", err)
	}
	if agent["model"] != "gpt-6-luna" || !strings.Contains(agent["developer_instructions"].(string), "owned_files") {
		t.Fatalf("rendered agent values missing: %#v", agent)
	}
	if err := AtomicWrite(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := AtomicWrite(path, []byte("replacement"), 0o600); err != nil {
		t.Fatal(err)
	}
	actual, err := os.ReadFile(path)
	if err != nil || string(actual) != "replacement" {
		t.Fatalf("atomic replacement = %q, %v", actual, err)
	}
	if _, err := RenderAgent("CON", Role{Model: "m", ReasoningEffort: "high", Kind: "coder"}, "en"); err == nil {
		t.Fatal("RenderAgent accepted reserved role name")
	}
}

func TestReviewerInstructionsCoverReviewAxesInBothLanguages(t *testing.T) {
	for _, language := range []string{"en", "ru"} {
		data, err := RenderAgent("reviewer", Role{Model: "gpt-6.2-sol", ReasoningEffort: "medium", Kind: "reviewer"}, language)
		if err != nil {
			t.Fatalf("RenderAgent(%q): %v", language, err)
		}
		var agent map[string]any
		if err := toml.Unmarshal(data, &agent); err != nil {
			t.Fatalf("RenderAgent(%q) TOML: %v", language, err)
		}
		instructions := agent["developer_instructions"].(string)
		for _, required := range []string{"N+1", "security-review", "accessibility", "YAGNI", "No findings"} {
			if !strings.Contains(instructions, required) {
				t.Errorf("%s reviewer instructions missing %q", language, required)
			}
		}
	}
}

func TestCrossProcessLockTimeoutAndParentDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new", "lock")
	unlock, err := Lock(path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("lock file was not created: %v", err)
	}
	if _, err := Lock(path, 40*time.Millisecond); err == nil {
		t.Fatal("second lock acquisition unexpectedly succeeded")
	}
	unlock()
	unlockAgain, err := Lock(path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	unlockAgain()
}

func TestLoadModelsRejectsMalformedRequiredFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	for _, fixture := range []string{
		`{"models":{}}`,
		`{"models":[null]}`,
		`{"models":[{"visibility":"list"}]}`,
		`{"models":[{"slug":4}]}`,
	} {
		if err := os.WriteFile(path, []byte(fixture), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadModels(path); err == nil {
			t.Errorf("LoadModels(%s) succeeded", fixture)
		}
	}
}

func TestLoadKnownModelsRejectsMalformedSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known.json")
	if got, err := LoadKnownModels(path); err != nil || got != nil {
		t.Fatalf("missing snapshot = %v, %v", got, err)
	}
	if err := os.WriteFile(path, []byte(`{"updated_at":"now"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadKnownModels(path); err == nil {
		t.Fatal("malformed snapshot was accepted")
	}
	if err := os.WriteFile(path, []byte(`{"visible_slugs":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	known, err := LoadKnownModels(path)
	if err != nil || len(known) != 0 {
		t.Fatalf("empty known snapshot = %v, %v", known, err)
	}
}

func TestKnownModelsJSONIsValidAndSorted(t *testing.T) {
	data, err := KnownModelsJSON([]Model{{Slug: "b"}, {Slug: "a"}, {Slug: "a"}})
	if err != nil {
		t.Fatal(err)
	}
	var snapshot knownModelsFile
	if err := json.Unmarshal(data, &snapshot); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(snapshot.VisibleSlugs, []string{"a", "b"}) {
		t.Fatalf("snapshot slugs = %v", snapshot.VisibleSlugs)
	}
}

func TestExpertProfile(t *testing.T) {
	models := []Model{
		{Slug: "gpt-6-luna", Visibility: "list", Efforts: []string{"medium", "high", "xhigh"}},
		{Slug: "gpt-6.1-terra", Visibility: "list", Efforts: []string{"high"}},
		{Slug: "gpt-6.2-sol", Visibility: "list", Efforts: []string{"high"}},
		{Slug: "gpt-6.1-sol", Visibility: "list", Efforts: []string{"medium", "high"}},
		{Slug: "gpt-6.3-astra", Visibility: "list", Efforts: []string{"medium", "high"}},
	}
	roles, err := RecommendRoles(models)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Role{
		"executor":   {Model: "gpt-6-luna", ReasoningEffort: "xhigh", Kind: "coder"},
		"specialist": {Model: "gpt-6.1-terra", ReasoningEffort: "high", Kind: "coder"},
		"expert":     {Model: "gpt-6.3-astra", ReasoningEffort: "medium", Kind: "coder"},
		"researcher": {Model: "gpt-6-luna", ReasoningEffort: "medium", Kind: "readonly"},
		"reviewer":   {Model: "gpt-6.1-sol", ReasoningEffort: "high", Kind: "reviewer"},
	}
	if !reflect.DeepEqual(roles, want) {
		t.Fatalf("%+v", roles)
	}
	for lang, marker := range map[string]string{"en": "Critically evaluate the plan", "ru": "Критически оцени план"} {
		data, err := RenderAgent("expert", roles["expert"], lang)
		if err != nil || !strings.Contains(string(data), marker) || !strings.Contains(string(data), "HAND_BACK") {
			t.Fatalf("%s: %v %s", lang, err, data)
		}
	}
	delete(roles, "expert")
	AddExpertIfAvailable(roles, []Model{
		{Slug: "gpt-6.3-astra", Visibility: "hide", Efforts: []string{"medium"}},
		{Slug: "gpt-6.3-astra", Visibility: "list", Efforts: []string{"high"}},
		{Slug: "gpt-6.2-astra", Visibility: "list", Efforts: []string{"medium"}},
	})
	if _, ok := roles["expert"]; ok {
		t.Fatal("unavailable expert assigned")
	}
}
