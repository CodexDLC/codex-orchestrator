package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"codex-orchestrator/internal/core"
)

func testConfig() core.Config {
	cfg := core.DefaultConfig()
	cfg.NotifyNewModels = false
	for name, role := range cfg.Roles {
		role.Model = "test-model"
		role.ReasoningEffort = "high"
		cfg.Roles[name] = role
	}
	return cfg
}

func call(t *testing.T, paths core.Paths, p map[string]any) map[string]any {
	t.Helper()
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if rc := Run(paths, bytes.NewReader(b), &out, &stderr); rc != 0 {
		t.Fatalf("hook failed: %s", stderr.String())
	}
	if out.Len() == 0 {
		return nil
	}
	var result map[string]any
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func event(name, session string) map[string]any {
	return map[string]any{"hook_event_name": name, "session_id": session, "model": "gpt-6.2-sol"}
}
func decision(result map[string]any) string {
	if v, ok := result["hookSpecificOutput"].(map[string]any); ok {
		d, _ := v["permissionDecision"].(string)
		return d
	}
	return ""
}

func setup(t *testing.T) (core.Paths, string) {
	t.Helper()
	dir := t.TempDir()
	paths, err := core.Resolve(filepath.Join(dir, "codex home"))
	if err != nil {
		t.Fatal(err)
	}
	if err = core.SaveConfig(paths, testConfig()); err != nil {
		t.Fatal(err)
	}
	return paths, dir
}

func TestLifecycleAndInterrupt(t *testing.T) {
	paths, cwd := setup(t)
	p := event("SessionStart", "one")
	p["source"] = "startup"
	if call(t, paths, p) == nil {
		t.Fatal("missing start context")
	}
	p = event("PreToolUse", "one")
	p["cwd"] = cwd
	p["tool_name"] = "apply_patch"
	p["tool_input"] = map[string]any{"command": "*** Update File: app.go"}
	if decision(call(t, paths, p)) != "deny" {
		t.Fatal("lead edit was allowed")
	}
	p["tool_input"] = map[string]any{"command": "*** Add File: tasks/active/task.md"}
	if call(t, paths, p) != nil {
		t.Fatal("task edit was denied")
	}
	p = event("UserPromptSubmit", "one")
	p["turn_id"] = "t1"
	p["prompt"] = "/direct"
	call(t, paths, p)
	p = event("PreToolUse", "one")
	p["cwd"] = cwd
	p["turn_id"] = "t1"
	p["tool_name"] = "apply_patch"
	p["tool_input"] = map[string]any{"command": "*** Update File: app.go"}
	if call(t, paths, p) != nil {
		t.Fatal("direct edit blocked")
	}
	p = event("SubagentStart", "one")
	p["agent_id"] = "worker"
	p["agent_type"] = "coder"
	p["cwd"] = cwd
	call(t, paths, p)
	p = event("PreToolUse", "one")
	p["agent_id"] = "worker"
	p["agent_type"] = "coder"
	p["cwd"] = cwd
	p["tool_name"] = "apply_patch"
	p["tool_input"] = map[string]any{"command": "*** Update File: app.go\n+x"}
	call(t, paths, p)
	if got := call(t, paths, event("Interrupt", "one")); got["systemMessage"] == nil {
		t.Fatal("interrupt missing status")
	}
	if decision(call(t, paths, p)) != "deny" {
		t.Fatal("interrupted worker allowed")
	}
	if got := call(t, paths, event("Stop", "one")); got["decision"] != "block" {
		t.Fatal("missing review gate")
	}
	if got := call(t, paths, event("Stop", "one")); len(got) != 0 {
		t.Fatal("review gate repeated")
	}
	p = event("SubagentStart", "one")
	p["agent_id"] = "reviewer"
	p["agent_type"] = "code_reviewer"
	p["cwd"] = cwd
	call(t, paths, p)
	p = event("SubagentStop", "one")
	p["agent_id"] = "reviewer"
	p["agent_type"] = "code_reviewer"
	call(t, paths, p)
	if got := call(t, paths, event("Stop", "one")); len(got) != 0 {
		t.Fatal("review gate not cleared")
	}
}

func TestReviewerDoesNotClearLaterMutation(t *testing.T) {
	paths, cwd := setup(t)
	p := event("SessionStart", "review-race")
	p["source"] = "startup"
	call(t, paths, p)
	write := event("PreToolUse", "review-race")
	write["agent_id"] = "worker"
	write["agent_type"] = "coder"
	write["cwd"] = cwd
	write["tool_name"] = "Bash"
	write["tool_input"] = map[string]any{"command": "touch foo"}
	call(t, paths, write)
	p = event("SubagentStart", "review-race")
	p["agent_id"] = "reviewer"
	p["agent_type"] = "code_reviewer"
	p["cwd"] = cwd
	call(t, paths, p)
	call(t, paths, write)
	p = event("SubagentStop", "review-race")
	p["agent_id"] = "reviewer"
	p["agent_type"] = "code_reviewer"
	call(t, paths, p)
	if got := call(t, paths, event("Stop", "review-race")); got["decision"] != "block" {
		t.Fatal("later mutation was treated as reviewed")
	}
}

func TestInterruptDoesNotWaitForMainSessionLock(t *testing.T) {
	paths, cwd := setup(t)
	p := event("SessionStart", "interrupt-lock")
	p["source"] = "startup"
	call(t, paths, p)
	p = event("SubagentStart", "interrupt-lock")
	p["agent_id"] = "old"
	p["agent_type"] = "coder"
	p["cwd"] = cwd
	call(t, paths, p)
	unlock, err := core.Lock(statePath(paths, "interrupt-lock")+".lock", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(600 * time.Millisecond)
	start := time.Now()
	result := call(t, paths, event("Interrupt", "interrupt-lock"))
	elapsed := time.Since(start)
	if result["systemMessage"] == nil || elapsed >= time.Second {
		unlock()
		t.Fatalf("interrupt delayed or missing: %s", elapsed)
	}
	unlock()
	p = event("PreToolUse", "interrupt-lock")
	p["agent_id"] = "old"
	p["agent_type"] = "coder"
	p["cwd"] = cwd
	p["tool_name"] = "Bash"
	p["tool_input"] = map[string]any{"command": "Get-Content README.md"}
	if decision(call(t, paths, p)) != "deny" {
		t.Fatal("old agent allowed after interrupt")
	}
	p = event("SubagentStart", "interrupt-lock")
	p["agent_id"] = "new"
	p["agent_type"] = "coder"
	p["cwd"] = cwd
	call(t, paths, p)
	p = event("PreToolUse", "interrupt-lock")
	p["agent_id"] = "new"
	p["agent_type"] = "coder"
	p["cwd"] = cwd
	p["tool_name"] = "Bash"
	p["tool_input"] = map[string]any{"command": "Get-Content README.md"}
	if decision(call(t, paths, p)) == "deny" {
		t.Fatal("new agent blocked by earlier interrupt")
	}
}

func TestInterruptMessageAndStartupGeneration(t *testing.T) {
	paths, cwd := setup(t)
	cfg := testConfig()
	cfg.Language = "ru"
	if err := core.SaveConfig(paths, cfg); err != nil {
		t.Fatal(err)
	}
	p := event("SessionStart", "interrupt-ru")
	p["source"] = "startup"
	call(t, paths, p)
	if got := call(t, paths, event("Interrupt", "interrupt-ru")); got != nil {
		t.Fatal("interrupt without agents emitted message")
	}
	p = event("SubagentStart", "interrupt-ru")
	p["agent_id"] = "old"
	p["agent_type"] = "coder"
	p["cwd"] = cwd
	call(t, paths, p)
	got := call(t, paths, event("Interrupt", "interrupt-ru"))
	if !strings.Contains(got["systemMessage"].(string), "субагенты") {
		t.Fatal("interrupt message not localized")
	}
	call(t, paths, event("Interrupt", "interrupt-ru"))
	p = event("SessionStart", "interrupt-ru")
	p["source"] = "startup"
	call(t, paths, p)
	p = event("SubagentStart", "interrupt-ru")
	p["agent_id"] = "new"
	p["agent_type"] = "coder"
	p["cwd"] = cwd
	call(t, paths, p)
	p = event("PreToolUse", "interrupt-ru")
	p["agent_id"] = "new"
	p["agent_type"] = "coder"
	p["cwd"] = cwd
	p["tool_name"] = "Bash"
	p["tool_input"] = map[string]any{"command": "Get-Content README.md"}
	if decision(call(t, paths, p)) == "deny" {
		t.Fatal("fresh startup inherited earlier interrupt")
	}
}

func TestSensitiveDirectoriesAreExcluded(t *testing.T) {
	root := t.TempDir()
	c := exec.Command("git", "init", "-q")
	c.Dir = root
	if b, e := c.CombinedOutput(); e != nil {
		t.Fatalf("git init: %s", b)
	}
	for _, name := range []string{"secrets/config.json", "tokens/data.txt"} {
		file := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("private-data"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	snap, err := snapshot(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap) != 0 {
		t.Fatalf("sensitive paths included: %v", snap)
	}
	s := newState("id", "sol", testConfig())
	s.Baseline = map[string]string{}
	s.BaselineRoot = root
	s.ShellChanged = true
	capture(s, root, "*** Update File: secrets/config.json\n+private-data\n*** Update File: tokens/data.txt\n+private-data")
	b, _ := json.Marshal(s)
	diff := reviewContext(root, s, 6000, 250, "en")
	if strings.Contains(string(b), "private-data") || strings.Contains(string(b), "secrets/") || strings.Contains(diff, "private-data") || strings.Contains(diff, "tokens/") {
		t.Fatalf("sensitive directory leaked: %s / %s", b, diff)
	}
}

func TestCapturedMovePreservesHunksAndPriorDirtyPrivacy(t *testing.T) {
	root := t.TempDir()
	gitRun := func(args ...string) {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = root
		if b, e := c.CombinedOutput(); e != nil {
			t.Fatalf("git %v: %s", args, b)
		}
	}
	gitRun("init", "-q")
	gitRun("config", "user.email", "test@example.test")
	gitRun("config", "user.name", "test")
	old := filepath.Join(root, "old.go")
	if err := os.WriteFile(old, []byte("initial\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitRun("add", "--all")
	gitRun("commit", "-qm", "base")
	if err := os.WriteFile(old, []byte("earlier private work\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s := newState("id", "sol", testConfig())
	captureBaseline(s, root)
	text := "*** Update File: old.go\n*** Move to: new.go\n@@\n-earlier private work\n+current change\n"
	capture(s, root, text)
	if err := os.Rename(old, filepath.Join(root, "new.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "new.go"), []byte("earlier private work\ncurrent change\n"), 0600); err != nil {
		t.Fatal(err)
	}
	diff := reviewContext(root, s, 6000, 250, "en")
	if !strings.Contains(diff, "+current change") || !strings.Contains(diff, "*** Move to: new.go") {
		t.Fatalf("rename hunks missing: %s", diff)
	}
	if strings.Contains(diff, "new file) ---\nearlier private work") {
		t.Fatalf("earlier file content exposed: %s", diff)
	}
	if !contains(s.Files, "old.go") || !contains(s.Files, "new.go") {
		t.Fatal("rename paths not recorded")
	}
}

func TestCapturedMoveCleanFileIncludesChange(t *testing.T) {
	root := t.TempDir()
	gitRun := func(args ...string) {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = root
		if b, e := c.CombinedOutput(); e != nil {
			t.Fatalf("git %v: %s", args, b)
		}
	}
	gitRun("init", "-q")
	gitRun("config", "user.email", "test@example.test")
	gitRun("config", "user.name", "test")
	old := filepath.Join(root, "old.go")
	if err := os.WriteFile(old, []byte("initial\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gitRun("add", "--all")
	gitRun("commit", "-qm", "base")
	s := newState("id", "sol", testConfig())
	captureBaseline(s, root)
	capture(s, root, "*** Update File: old.go\n*** Move to: new.go\n@@\n-initial\n+updated\n")
	if err := os.Rename(old, filepath.Join(root, "new.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "new.go"), []byte("updated\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if diff := reviewContext(root, s, 6000, 250, "en"); !strings.Contains(diff, "updated") || !strings.Contains(diff, "new.go") {
		t.Fatalf("clean rename missing: %s", diff)
	}
}

func TestCapturedMoveRedactsSensitiveSourceOrDestination(t *testing.T) {
	root := t.TempDir()
	for _, text := range []string{
		"*** Update File: .env\n*** Move to: safe.txt\n@@\n+secret value\n",
		"*** Update File: safe.txt\n*** Move to: tokens/data.txt\n@@\n+secret value\n",
	} {
		s := newState("id", "sol", testConfig())
		capture(s, root, text)
		encoded, _ := json.Marshal(s)
		if len(s.Files) != 0 || len(s.Patches) != 0 || strings.Contains(string(encoded), "secret value") {
			t.Fatalf("sensitive move was captured: %s", encoded)
		}
	}
}

func TestReviewOnlyDoesNotRecordMutation(t *testing.T) {
	paths, cwd := setup(t)
	p := event("SessionStart", "review-only")
	p["source"] = "startup"
	call(t, paths, p)
	p = event("PreToolUse", "review-only")
	p["agent_id"] = "worker"
	p["agent_type"] = "coder"
	p["cwd"] = cwd
	p["tool_name"] = "Bash"
	p["tool_input"] = map[string]any{"command": "touch foo"}
	p["review_only"] = true
	call(t, paths, p)
	s, err := loadState(statePath(paths, "review-only"), "review-only")
	if err != nil {
		t.Fatal(err)
	}
	if s.Sequence != 0 {
		t.Fatal("review-only call was recorded as mutation")
	}
}

func TestOptionalModelNoticeFailureRetainsSessionContext(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(*testing.T, core.Paths)
	}{
		{
			name: "missing cache",
		},
		{
			name: "corrupt cache",
			prepare: func(t *testing.T, paths core.Paths) {
				t.Helper()
				if err := os.WriteFile(paths.Models, []byte("private-cache-marker"), 0600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "corrupt model state",
			prepare: func(t *testing.T, paths core.Paths) {
				t.Helper()
				if err := os.WriteFile(paths.Models, []byte(`{"models":[{"slug":"alpha","visibility":"list"}]}`), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(filepath.Dir(paths.KnownModels), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(paths.KnownModels, []byte("private-state-marker"), 0600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "model state lock unavailable",
			prepare: func(t *testing.T, paths core.Paths) {
				t.Helper()
				if err := os.WriteFile(paths.Models, []byte(`{"models":[{"slug":"alpha","visibility":"list"}]}`), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(filepath.Dir(paths.KnownModels), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(paths.KnownModels+".lock", 0700); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			paths, cwd := setup(t)
			cfg := testConfig()
			cfg.Language = "ru"
			cfg.NotifyNewModels = true
			if err := core.SaveConfig(paths, cfg); err != nil {
				t.Fatal(err)
			}
			if test.prepare != nil {
				test.prepare(t, paths)
			}

			p := event("SessionStart", "model-error")
			p["source"] = "startup"
			b, _ := json.Marshal(p)
			var out, stderr bytes.Buffer
			started := time.Now()
			if rc := Run(paths, bytes.NewReader(b), &out, &stderr); rc != 0 {
				t.Fatalf("optional model notice failed the session start: rc=%d stderr=%s", rc, stderr.String())
			}
			if test.name == "model state lock unavailable" && time.Since(started) >= time.Second {
				t.Fatalf("optional model notice lock delayed SessionStart: %s", time.Since(started))
			}
			var response map[string]any
			if err := json.Unmarshal(out.Bytes(), &response); err != nil {
				t.Fatalf("SessionStart output is missing valid JSON: %q, err=%v", out.String(), err)
			}
			specific, ok := response["hookSpecificOutput"].(map[string]any)
			if !ok || specific["hookEventName"] != "SessionStart" || !strings.Contains(specific["additionalContext"].(string), "Режим Orchestrator активен") {
				t.Fatalf("SessionStart context was lost: %v", response)
			}
			warning, ok := response["systemMessage"].(string)
			if !ok || !strings.Contains(warning, "уведомление об обновлении моделей недоступно") || !strings.Contains(warning, "codex-orch sync --interactive") {
				t.Fatalf("localized model notice warning missing: %v", response)
			}
			if strings.Contains(out.String(), "private-cache-marker") || strings.Contains(out.String(), "private-state-marker") || strings.Contains(stderr.String(), "private-cache-marker") || strings.Contains(stderr.String(), "private-state-marker") {
				t.Fatal("model notice failure exposed cache or state contents")
			}

			p = event("PreToolUse", "model-error")
			p["cwd"] = cwd
			p["tool_name"] = "apply_patch"
			p["tool_input"] = map[string]any{"command": "*** Update File: app.go"}
			if decision(call(t, paths, p)) != "deny" {
				t.Fatal("optional model notice failure left lead unprotected")
			}
		})
	}
}

func TestSessionStartStillFailsForInvalidMainConfig(t *testing.T) {
	paths, _ := setup(t)
	if err := os.WriteFile(paths.Config, []byte("[roles\n"), 0600); err != nil {
		t.Fatal(err)
	}
	p := event("SessionStart", "invalid-main-config")
	p["source"] = "startup"
	b, _ := json.Marshal(p)
	var out, stderr bytes.Buffer
	if rc := Run(paths, bytes.NewReader(b), &out, &stderr); rc == 0 {
		t.Fatal("invalid main configuration was treated as optional")
	}
	if out.Len() != 0 || !strings.Contains(stderr.String(), "cannot read orchestrator configuration") {
		t.Fatalf("invalid main configuration did not retain fatal behavior: stdout=%q stderr=%q", out.String(), stderr.String())
	}
}

func TestModelNoticeInitialSnapshotAndNewModel(t *testing.T) {
	paths, _ := setup(t)
	cfg := testConfig()
	cfg.NotifyNewModels = true
	for name, role := range cfg.Roles {
		role.Model = "alpha"
		cfg.Roles[name] = role
	}
	if err := core.SaveConfig(paths, cfg); err != nil {
		t.Fatal(err)
	}
	writeCache := func(content string) {
		t.Helper()
		if err := os.WriteFile(paths.Models, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeCache(`{"models":[{"slug":"alpha","visibility":"list"}]}`)
	p := event("SessionStart", "model-one")
	p["source"] = "startup"
	first := call(t, paths, p)
	if strings.Contains(first["hookSpecificOutput"].(map[string]any)["additionalContext"].(string), "Model Sync Notice") {
		t.Fatal("first snapshot produced a notice")
	}
	writeCache(`{"models":[{"slug":"alpha","visibility":"list"},{"slug":"nova","visibility":"list"}]}`)
	p = event("SessionStart", "model-two")
	p["source"] = "startup"
	second := call(t, paths, p)
	if !strings.Contains(second["hookSpecificOutput"].(map[string]any)["additionalContext"].(string), "nova") {
		t.Fatal("new model not reported")
	}
	p = event("SessionStart", "model-three")
	p["source"] = "startup"
	third := call(t, paths, p)
	if strings.Contains(third["hookSpecificOutput"].(map[string]any)["additionalContext"].(string), "nova") {
		t.Fatal("new model notification repeated")
	}
}

func TestModelNoticeListsOnlyPresentSections(t *testing.T) {
	tests := []struct {
		name         string
		roleModel    string
		currentSlugs []string
		want         []string
		unwanted     []string
	}{
		{
			name:         "new models only",
			roleModel:    "alpha",
			currentSlugs: []string{"alpha", "nova"},
			want:         []string{"Новые модели: nova", "codex-orch sync --interactive"},
			unwanted:     []string{"Отсутствуют модели ролей:"},
		},
		{
			name:         "missing roles only",
			roleModel:    "gone",
			currentSlugs: []string{"alpha"},
			want:         []string{"Отсутствуют модели ролей:", "codex-orch sync --interactive"},
			unwanted:     []string{"Новые модели:"},
		},
		{
			name:         "new models and missing roles",
			roleModel:    "gone",
			currentSlugs: []string{"alpha", "nova"},
			want:         []string{"Новые модели: nova", "Отсутствуют модели ролей:", "codex-orch sync --interactive"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			paths, _ := setup(t)
			cfg := testConfig()
			cfg.Language = "ru"
			cfg.NotifyNewModels = true
			for name, role := range cfg.Roles {
				role.Model = test.roleModel
				cfg.Roles[name] = role
			}
			if err := core.SaveConfig(paths, cfg); err != nil {
				t.Fatal(err)
			}
			entries := make([]string, 0, len(test.currentSlugs))
			for _, slug := range test.currentSlugs {
				entries = append(entries, `{"slug":"`+slug+`","visibility":"list"}`)
			}
			cache := `{"models":[` + strings.Join(entries, ",") + `]}`
			if err := os.WriteFile(paths.Models, []byte(cache), 0600); err != nil {
				t.Fatal(err)
			}
			known, err := core.KnownModelsJSON([]core.Model{{Slug: "alpha"}})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Dir(paths.KnownModels), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(paths.KnownModels, known, 0600); err != nil {
				t.Fatal(err)
			}

			notice, err := modelNotice(paths, cfg)
			if err != nil {
				t.Fatal(err)
			}
			for _, part := range test.want {
				if !strings.Contains(notice, part) {
					t.Errorf("notice %q does not contain %q", notice, part)
				}
			}
			for _, part := range test.unwanted {
				if strings.Contains(notice, part) {
					t.Errorf("notice %q should not contain %q", notice, part)
				}
			}
			if strings.Contains(notice, ": .") || strings.Contains(notice, ":. ") {
				t.Fatalf("notice contains an empty section: %q", notice)
			}
		})
	}
}

func TestReadonlyAndShellPolicy(t *testing.T) {
	for _, cmd := range []string{"Set-Content a.txt 'x'", `py -3 -c "Path('a.py').write_text('x')"`, "echo x > a.txt", "git commit -m 'x'"} {
		if !shellMutates(cmd) {
			t.Errorf("not detected: %s", cmd)
		}
	}
	for _, cmd := range []string{"Get-Content README.md", "rg 'write_text' src/", "pytest tests/ 2>&1", "dir > $null"} {
		if shellMutates(cmd) {
			t.Errorf("incorrect denial: %s", cmd)
		}
	}
	paths, cwd := setup(t)
	p := event("PreToolUse", "r")
	p["agent_id"] = "reader"
	p["agent_type"] = "task-reviewer"
	p["cwd"] = cwd
	p["tool_name"] = "apply_patch"
	if decision(call(t, paths, p)) != "deny" {
		t.Fatal("reviewer edit allowed")
	}
}

func TestConcurrentMutationAccounting(t *testing.T) {
	paths, cwd := setup(t)
	p := event("SessionStart", "race")
	p["source"] = "startup"
	call(t, paths, p)
	const n = 20
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p := event("PreToolUse", "race")
			p["agent_id"] = "worker"
			p["agent_type"] = "coder"
			p["cwd"] = cwd
			p["tool_name"] = "Bash"
			p["tool_input"] = map[string]any{"command": "touch foo"}
			call(t, paths, p)
		}()
	}
	wg.Wait()
	s, err := loadState(statePath(paths, "race"), "race")
	if err != nil {
		t.Fatal(err)
	}
	if s.Sequence != n {
		t.Fatalf("sequence=%d want %d", s.Sequence, n)
	}
}

func TestPatchPrivacyAndBudget(t *testing.T) {
	cwd := t.TempDir()
	s := newState("id", "sol", testConfig())
	capture(s, cwd, "*** Update File: .env\n+TOKEN=secret\n*** Update File: app.go\n+hello\n*** Update File: credentials.txt\n+PRIVATE\n")
	b, _ := json.Marshal(s)
	if strings.Contains(string(b), "TOKEN=secret") || strings.Contains(string(b), "PRIVATE") {
		t.Fatal("sensitive data captured")
	}
	if len(s.Patches) != 1 || s.Patches[0].File != "app.go" {
		t.Fatalf("unexpected sections: %#v", s.Patches)
	}
	for _, n := range []int{1, 5, 12, 100} {
		if got := reviewContext(cwd, s, n, 250, "ru"); utf8.RuneCountInString(got) > n {
			t.Fatalf("budget exceeded %d", n)
		}
	}
}

func TestGitStatusDotfilesAndPriorChanges(t *testing.T) {
	cwd := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.email", "test@example.test"}, {"config", "user.name", "test"}} {
		c := exec.Command("git", args...)
		c.Dir = cwd
		if b, e := c.CombinedOutput(); e != nil {
			t.Fatalf("git %v: %s", args, b)
		}
	}
	if err := os.WriteFile(filepath.Join(cwd, ".env"), []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, ".visible"), []byte("visible"), 0600); err != nil {
		t.Fatal(err)
	}
	snap, err := snapshot(cwd)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := snap[".env"]; ok {
		t.Fatal("secret in snapshot")
	}
	if _, ok := snap[".visible"]; !ok {
		t.Fatalf("dotfile absent: %v", snap)
	}
}

func TestReviewFromNestedDirectoryAndRenamedDeletedFiles(t *testing.T) {
	root := t.TempDir()
	gitRun := func(args ...string) {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = root
		if b, e := c.CombinedOutput(); e != nil {
			t.Fatalf("git %v: %s", args, b)
		}
	}
	gitRun("init", "-q")
	gitRun("config", "user.email", "test@example.test")
	gitRun("config", "user.name", "test")
	if err := os.Mkdir(filepath.Join(root, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"nested/old.txt": "one\n", "nested/deleted.txt": "delete me\n"} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(name)), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	gitRun("add", "--all")
	gitRun("commit", "-qm", "base")
	cwd := filepath.Join(root, "nested")
	s := newState("id", "sol", testConfig())
	captureBaseline(s, cwd)
	if err := os.Rename(filepath.Join(cwd, "old.txt"), filepath.Join(cwd, "new.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(cwd, "deleted.txt")); err != nil {
		t.Fatal(err)
	}
	gitRun("add", "--all")
	s.ShellChanged = true
	result := reviewContext(cwd, s, 6000, 250, "en")
	if !strings.Contains(result, "nested/new.txt") || !strings.Contains(result, "nested/deleted.txt") {
		t.Fatalf("nested changes missing: %s", result)
	}
}

func TestNoBaselineDoesNotExposePreexistingFiles(t *testing.T) {
	root := t.TempDir()
	c := exec.Command("git", "init", "-q")
	c.Dir = root
	if b, e := c.CombinedOutput(); e != nil {
		t.Fatalf("git init: %s", b)
	}
	if err := os.WriteFile(filepath.Join(root, "existing.txt"), []byte("prior private work"), 0600); err != nil {
		t.Fatal(err)
	}
	s := newState("id", "sol", testConfig())
	s.ShellChanged = true
	if got := reviewContext(root, s, 6000, 250, "en"); strings.Contains(got, "prior private work") || strings.Contains(got, "existing.txt") {
		t.Fatalf("unrelated file exposed: %s", got)
	}
}

func TestPatchRejectsTraversalAndSymlinkEscape(t *testing.T) {
	cwd := t.TempDir()
	cfg := testConfig()
	cfg.AllowedRootPaths = []string{"tasks/active/*.md"}
	if allowedPatch("*** Update File: tasks/active/../../escape.md", cwd, cfg) {
		t.Fatal("traversal allowed")
	}
	if allowedPatch("*** Update File: tasks/active/nested/file.md", cwd, cfg) {
		t.Fatal("nested file allowed")
	}
	if allowedPatch("*** Update File: tasks/active/file.md", cwd, cfg) == false {
		t.Fatal("allowed path rejected")
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(cwd, "tasks")); err == nil && allowedPatch("*** Update File: tasks/active/file.md", cwd, cfg) {
		t.Fatal("symlink escape allowed")
	}
}

func TestSensitiveSymlinkTargetExcluded(t *testing.T) {
	cwd := t.TempDir()
	secret := filepath.Join(cwd, ".env")
	if err := os.WriteFile(secret, []byte("password"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(cwd, "alias.txt")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	s := newState("id", "sol", testConfig())
	capture(s, cwd, "*** Update File: alias.txt\n+password")
	if len(s.Patches) != 0 || len(s.Files) != 0 {
		t.Fatal("symlink to sensitive target was captured")
	}
}

func TestImplementationReminders(t *testing.T) {
	paths, cwd := setup(t)
	for name, marker := range map[string]string{"executor": "strictly", "specialist": "local technical", "expert": "Evaluate"} {
		p := event("SubagentStart", name)
		p["agent_id"], p["agent_type"], p["cwd"] = name, name, cwd
		if name == "expert" {
			p["model"] = "gpt-6.3-astra"
		}
		result := call(t, paths, p)
		ctx := result["hookSpecificOutput"].(map[string]any)["additionalContext"].(string)
		if !strings.Contains(ctx, marker) || !strings.Contains(ctx, "owned_files") || !strings.Contains(ctx, "HAND_BACK") {
			t.Fatal(ctx)
		}
	}
}

func TestCaptureThroughDirectoryAlias(t *testing.T) {
	root := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	s := newState("alias", "sol", testConfig())
	s.BaselineRoot = root
	capture(s, alias, "*** Update File: old.go\n*** Move to: new.go\n+hello\n")
	if len(s.Patches) != 1 || !strings.Contains(s.Patches[0].Text, "*** Move to: new.go") {
		t.Fatalf("missing move: %+v", s.Patches)
	}
}

func TestMarkdownAllowedAndDeniedRootPaths(t *testing.T) {
	paths, cwd := setup(t)
	s := event("SessionStart", "md-policy")
	s["source"] = "startup"
	call(t, paths, s)

	allowPatch := func(patch string, wantAllow bool) {
		t.Helper()
		p := event("PreToolUse", "md-policy")
		p["cwd"] = cwd
		p["tool_name"] = "apply_patch"
		p["tool_input"] = patch
		got := call(t, paths, p)
		denied := false
		if out, ok := got["hookSpecificOutput"].(map[string]any); ok && out["permissionDecision"] == "deny" {
			denied = true
		}
		if denied == wantAllow {
			t.Fatalf("patch %q: denied=%v, wantAllow=%v (%v)", patch, denied, wantAllow, got)
		}
	}

	allowPatch("*** Add File: docs/guide.md\n+hello", true)
	allowPatch("*** Update File: README.md\n*** Move to: docs/README.md\n+hello", true)
	allowPatch("*** Update File: AGENTS.md\n+override", false)
	allowPatch("*** Update File: .claude/skills/my-skill/SKILL.md\n+override", false)
	allowPatch("*** Update File: docs/guide.md\n+ok\n*** Update File: main.py\n+code", false)
}

func TestAllowedLeadShell(t *testing.T) {
	cfg := core.DefaultConfig()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "docs", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "mixed"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.md"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "docs", "sub", "b.md"), []byte("b"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "mixed", "c.md"), []byte("c"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "mixed", "main.go"), []byte("package main"), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		cmd  string
		want bool
	}{
		{"mv a.md docs/a.md", true},
		{"Copy-Item -Path a.md -Destination docs/copy.md", true},
		{"Rename-Item -Path docs/sub/b.md -NewName b2.md", true},
		{"Move-Item docs/sub docs/sub2", true},
		{"Remove-Item a.md", true},
		{"Move-Item mixed mixed2", false},
		{"mv a.md main.go", false},
		{"mv AGENTS.md docs/AGENTS.md", false},
		{"mv a.md ../outside.md", false},
		{"mv a.md docs/a.md && rm main.go", false},
		{"Copy-Item a.md docs/b.md; echo hi", false},
	}
	for _, tc := range cases {
		if got := allowedLeadShell(tc.cmd, root, cfg); got != tc.want {
			t.Errorf("allowedLeadShell(%q) = %v, want %v", tc.cmd, got, tc.want)
		}
	}
}

func TestSnapshotStopHookAndReusedReviewer(t *testing.T) {
	paths, root := setupGit(t)
	if err := os.WriteFile(filepath.Join(root, "app.go"), []byte("package app\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# Doc\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "add", "app.go", "README.md")
	runGit(t, root, "commit", "-m", "init")

	ss := event("SessionStart", "snap")
	ss["source"] = "startup"
	call(t, paths, ss)

	// No-op bash command that didn't change disk must not trigger Stop-gate.
	startExec := event("SubagentStart", "snap")
	startExec["agent_id"], startExec["agent_type"], startExec["cwd"] = "exec-1", "executor", root
	call(t, paths, startExec)

	noop := event("PreToolUse", "snap")
	noop["agent_id"], noop["agent_type"], noop["cwd"] = "exec-1", "executor", root
	noop["tool_name"], noop["tool_input"] = "Bash", map[string]any{"command": "touch nonexistent"}
	call(t, paths, noop)
	if got := call(t, paths, stopEvent("snap", root)); len(got) != 0 {
		t.Fatalf("no-op bash triggered Stop-gate: %v", got)
	}

	// Markdown-only edit by worker must not trigger Stop-gate.
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# Updated Doc\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mdPatch := event("PreToolUse", "snap")
	mdPatch["agent_id"], mdPatch["agent_type"], mdPatch["cwd"] = "exec-1", "executor", root
	mdPatch["tool_name"], mdPatch["tool_input"] = "apply_patch", "*** Update File: README.md\n+# Updated Doc"
	call(t, paths, mdPatch)
	if got := call(t, paths, stopEvent("snap", root)); len(got) != 0 {
		t.Fatalf("markdown-only edit triggered Stop-gate: %v", got)
	}

	// Code edit on disk triggers Stop-gate.
	if err := os.WriteFile(filepath.Join(root, "app.go"), []byte("package app\nfunc X() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	codePatch := event("PreToolUse", "snap")
	codePatch["agent_id"], codePatch["agent_type"], codePatch["cwd"] = "exec-1", "executor", root
	codePatch["tool_name"], codePatch["tool_input"] = "apply_patch", "*** Update File: app.go\n+func X() {}"
	call(t, paths, codePatch)
	if got := call(t, paths, stopEvent("snap", root)); got["decision"] != "block" {
		t.Fatalf("code edit did not trigger Stop-gate: %v", got)
	}

	// Round 1 review clears Stop-gate.
	revStart := event("SubagentStart", "snap")
	revStart["agent_id"], revStart["agent_type"], revStart["cwd"] = "rev-1", "reviewer", root
	call(t, paths, revStart)
	revStop := event("SubagentStop", "snap")
	revStop["agent_id"], revStop["agent_type"], revStop["cwd"] = "rev-1", "reviewer", root
	call(t, paths, revStop)
	if got := call(t, paths, stopEvent("snap", root)); len(got) != 0 {
		t.Fatalf("round 1 review did not clear Stop-gate: %v", got)
	}

	// Subsequent Markdown edit after review must not invalidate code review.
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# Doc v2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := call(t, paths, stopEvent("snap", root)); len(got) != 0 {
		t.Fatalf("markdown edit after review triggered Stop-gate: %v", got)
	}

	// Round 2 code edit + reused reviewer agent_id (without a new SubagentStart) clears Stop-gate.
	if err := os.WriteFile(filepath.Join(root, "app.go"), []byte("package app\nfunc X() int { return 1 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	call(t, paths, codePatch)
	if got := call(t, paths, stopEvent("snap", root)); got["decision"] != "block" {
		t.Fatalf("round 2 code edit did not trigger Stop-gate: %v", got)
	}
	call(t, paths, revStop)
	if got := call(t, paths, stopEvent("snap", root)); len(got) != 0 {
		t.Fatalf("reused reviewer did not clear Stop-gate: %v", got)
	}
}

func stopEvent(id, cwd string) map[string]any {
	p := event("Stop", id)
	p["cwd"] = cwd
	return p
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %s", args, out)
	}
}

func setupGit(t *testing.T) (core.Paths, string) {
	t.Helper()
	paths, _ := setup(t)
	root := t.TempDir()
	runGit(t, root, "init", "-q")
	runGit(t, root, "config", "user.email", "test@example.com")
	runGit(t, root, "config", "user.name", "Test")
	return paths, root
}

func TestDependencyApprovalGateAndDiffTelemetry(t *testing.T) {
	paths, root := setupGit(t)
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module ex\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "add", "go.mod")
	runGit(t, root, "commit", "-m", "init")

	ss := event("SessionStart", "deps")
	ss["source"] = "startup"
	call(t, paths, ss)

	checkBash := func(turn, cmd string, wantAllow bool) {
		t.Helper()
		p := event("PreToolUse", "deps")
		p["agent_id"], p["agent_type"], p["cwd"], p["turn_id"] = "exec-1", "executor", root, turn
		p["tool_name"], p["tool_input"] = "Bash", map[string]any{"command": cmd}
		got := call(t, paths, p)
		denied := false
		if out, ok := got["hookSpecificOutput"].(map[string]any); ok && out["permissionDecision"] == "deny" {
			denied = true
		}
		if denied == wantAllow {
			t.Fatalf("cmd %q: denied=%v, wantAllow=%v (%v)", cmd, denied, wantAllow, got)
		}
	}

	checkBash("t1", "pip install requests", false)
	checkBash("t1", "npm install lodash", false)
	checkBash("t1", "go get github.com/pkg/errors", false)
	checkBash("t1", "npm ci", true)
	checkBash("t1", "npm install", true)
	checkBash("t1", "pip install -r requirements.txt", true)
	checkBash("t1", "go mod tidy", true)

	// /allow-deps unlocks dependency installation for that turn.
	up := event("UserPromptSubmit", "deps")
	up["turn_id"], up["prompt"] = "t2", "/allow-deps"
	call(t, paths, up)
	checkBash("t2", "npm install lodash", true)

	// Check diff summary & dependency warning in reviewContext.
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module ex\nrequire foo v1.0.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := newState("deps", "sol", testConfig())
	captureBaseline(s, root)
	s.Baseline["go.mod"] = "prior"
	s.Files = []string{"go.mod"}
	s.Patches = []patch{{File: "go.mod", Text: "--- go.mod\n+++ go.mod\n+require foo v1.0.0\n"}}
	summary := reviewContext(root, s, 6000, 0, "en")
	if !strings.Contains(summary, "[Diff Summary]") || !strings.Contains(summary, "[Dependency Change]") {
		t.Fatalf("missing telemetry in reviewContext: %s", summary)
	}
}

func TestGuardedWaveAndSubagentBudgetGuardrails(t *testing.T) {
	paths, cwd := setup(t)
	cfg, err := core.LoadConfig(paths)
	if err != nil {
		t.Fatal(err)
	}
	// Default GuardedAgentPrefixes is empty; opt in to guarded prefix in config.
	if len(cfg.GuardedAgentPrefixes) != 0 {
		t.Fatalf("expected empty default guarded_agent_prefixes, got %v", cfg.GuardedAgentPrefixes)
	}
	cfg.GuardedAgentPrefixes = []string{"swarm-"}
	if err := core.SaveConfig(paths, cfg); err != nil {
		t.Fatal(err)
	}

	ss := event("SessionStart", "budget")
	ss["source"] = "startup"
	call(t, paths, ss)

	// 1. Unrequested guarded agent is blocked.
	up := event("UserPromptSubmit", "budget")
	up["turn_id"], up["prompt"] = "t1", "Fix the bug"
	call(t, paths, up)

	guardedStart := event("SubagentStart", "budget")
	guardedStart["agent_id"], guardedStart["agent_type"], guardedStart["cwd"] = "sw-1", "swarm-design", cwd
	res := call(t, paths, guardedStart)
	ctx := res["hookSpecificOutput"].(map[string]any)["additionalContext"].(string)
	if !strings.Contains(ctx, "requires an explicit user request") {
		t.Fatalf("expected unrequested guarded agent block, got: %s", ctx)
	}
	guardedTool := event("PreToolUse", "budget")
	guardedTool["agent_id"], guardedTool["agent_type"], guardedTool["cwd"] = "sw-1", "swarm-design", cwd
	guardedTool["tool_name"], guardedTool["tool_input"] = "Bash", map[string]any{"command": "ls"}
	if got := call(t, paths, guardedTool); got["hookSpecificOutput"].(map[string]any)["permissionDecision"] != "deny" {
		t.Fatalf("blocked guarded agent was allowed tool call: %v", got)
	}

	// 2. Prompt mentioning swarm or /allow-swarm allows 1st parallel wave, blocks 2nd wave.
	up["turn_id"], up["prompt"] = "t2", "/allow-swarm review this plan"
	call(t, paths, up)
	for _, id := range []string{"sw-a", "sw-b"} {
		p := event("SubagentStart", "budget")
		p["agent_id"], p["agent_type"], p["cwd"] = id, "swarm-design", cwd
		r := call(t, paths, p)
		if r != nil {
			if out, ok := r["hookSpecificOutput"].(map[string]any); ok && strings.Contains(out["additionalContext"].(string), "limit reached") {
				t.Fatalf("first parallel guarded wave was blocked: %v", r)
			}
		}
	}
	for _, id := range []string{"sw-a", "sw-b"} {
		p := event("SubagentStop", "budget")
		p["agent_id"], p["agent_type"], p["cwd"] = id, "swarm-design", cwd
		call(t, paths, p)
	}
	guardedSecond := event("SubagentStart", "budget")
	guardedSecond["agent_id"], guardedSecond["agent_type"], guardedSecond["cwd"] = "sw-c", "swarm-style", cwd
	res2 := call(t, paths, guardedSecond)
	if !strings.Contains(res2["hookSpecificOutput"].(map[string]any)["additionalContext"].(string), "wave limit reached") {
		t.Fatalf("second guarded wave was not blocked: %v", res2)
	}

	// 3. Subagent budget blocks >15 new spawns, but warm reuse does not consume budget, and /allow-more extends it.
	up["turn_id"], up["prompt"] = "t3", "Do work"
	call(t, paths, up)
	for i := 0; i < 15; i++ {
		p := event("SubagentStart", "budget")
		p["agent_id"], p["agent_type"], p["cwd"] = fmt.Sprintf("w-%d", i), "executor", cwd
		call(t, paths, p)
	}
	// Warm reuse of w-0 must succeed without hitting budget.
	warm := event("SubagentStart", "budget")
	warm["agent_id"], warm["agent_type"], warm["cwd"] = "w-0", "executor", cwd
	if got := call(t, paths, warm); strings.Contains(got["hookSpecificOutput"].(map[string]any)["additionalContext"].(string), "budget reached") {
		t.Fatalf("warm reuse consumed budget: %v", got)
	}
	// 16th new spawn must be blocked.
	over := event("SubagentStart", "budget")
	over["agent_id"], over["agent_type"], over["cwd"] = "w-15", "executor", cwd
	if got := call(t, paths, over); !strings.Contains(got["hookSpecificOutput"].(map[string]any)["additionalContext"].(string), "budget reached") {
		t.Fatalf("16th new subagent was not blocked: %v", got)
	}
	// /allow-more increases budget.
	up["turn_id"], up["prompt"] = "t4", "/allow-more 5"
	call(t, paths, up)
	if got := call(t, paths, over); strings.Contains(got["hookSpecificOutput"].(map[string]any)["additionalContext"].(string), "budget reached") {
		t.Fatalf("/allow-more did not extend budget: %v", got)
	}
}
