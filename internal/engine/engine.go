// Package engine implements the Codex lifecycle hook protocol.
package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"codex-orchestrator/internal/core"
)

func value(m map[string]any, key string) string { s, _ := m[key].(string); return s }
func message(cfg core.Config, en, ru string) string {
	if cfg.Language == "ru" {
		return ru
	}
	return en
}
func contextOutput(event, text string) map[string]any {
	return map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": event, "additionalContext": text}}
}
func deny(reason string) map[string]any {
	return map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": "PreToolUse", "permissionDecision": "deny", "permissionDecisionReason": reason}}
}

// Run consumes one lifecycle event and writes only the protocol response to out.
func Run(paths core.Paths, in io.Reader, out, stderr io.Writer) int {
	var payload map[string]any
	decoder := json.NewDecoder(in)
	if err := decoder.Decode(&payload); err != nil || payload == nil {
		fmt.Fprintln(stderr, "invalid hook input")
		return 1
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return fail(value(payload, "hook_event_name"), out, stderr, "invalid hook input")
	}
	event := value(payload, "hook_event_name")
	switch event {
	case "SessionStart", "UserPromptSubmit", "PreToolUse", "SubagentStart", "SubagentStop", "Stop", "Interrupt":
	default:
		fmt.Fprintln(stderr, "unknown hook event")
		return 1
	}
	id := value(payload, "session_id")
	if id == "" {
		return fail(event, out, stderr, "session ID is missing")
	}
	stateFile := statePath(paths, id)
	markerFile := stateFile + ".interrupt"
	if event == "Interrupt" {
		unlock, err := core.Lock(markerFile+".lock", 500*time.Millisecond)
		if err != nil {
			return fail(event, out, stderr, "cannot lock interrupt marker")
		}
		generation, err := readInterrupt(markerFile)
		if err != nil || generation == ^uint64(0) {
			unlock()
			return fail(event, out, stderr, "cannot read interrupt marker")
		}
		if err = writeInterrupt(markerFile, generation+1); err != nil {
			unlock()
			return fail(event, out, stderr, "cannot write interrupt marker")
		}
		unlock()
		current, err := loadState(stateFile, id)
		if err != nil {
			return fail(event, out, stderr, "interrupt recorded but session state is unavailable")
		}
		if current != nil && len(current.Agents) > 0 {
			cfg, err := core.LoadConfig(paths)
			if err != nil {
				return fail(event, out, stderr, "interrupt recorded but configuration is unavailable")
			}
			msg := message(cfg, "Orchestrator: active subagents marked to stop at their next tool call.", "Orchestrator: активные субагенты помечены к остановке на следующем действии.")
			if err = json.NewEncoder(out).Encode(map[string]any{"systemMessage": msg}); err != nil {
				return 1
			}
		}
		return 0
	}
	cfg, err := core.LoadConfig(paths)
	if err != nil {
		return fail(event, out, stderr, "cannot read orchestrator configuration")
	}
	unlock, err := core.Lock(stateFile+".lock", 5*time.Second)
	if err != nil {
		return fail(event, out, stderr, "cannot lock session state")
	}
	defer unlock()
	s, err := loadState(stateFile, id)
	if err != nil {
		return fail(event, out, stderr, "cannot read session state")
	}
	unlockMarker, err := core.Lock(markerFile+".lock", 500*time.Millisecond)
	if err != nil {
		return fail(event, out, stderr, "cannot lock interrupt marker")
	}
	generation, markerErr := readInterrupt(markerFile)
	unlockMarker()
	if markerErr != nil {
		return fail(event, out, stderr, "cannot read interrupt marker")
	}
	initialized := s == nil || (event == "SessionStart" && (value(payload, "source") == "startup" || value(payload, "source") == "fork"))
	reconciled := false
	if !initialized && generation < s.InterruptGeneration {
		return fail(event, out, stderr, "interrupt marker generation regressed")
	}
	if !initialized && generation > s.InterruptGeneration {
		s.Epoch++
		s.Interrupted = s.Epoch
		s.DirectTurn = ""
		s.InterruptGeneration = generation
		reconciled = true
	}
	response, updated, err := dispatch(payload, paths, cfg, s)
	if updated == nil && reconciled {
		updated = s
	}
	if initialized && updated != nil {
		updated.InterruptGeneration = generation
	}
	if updated != nil {
		if err := saveState(stateFile, updated); err != nil {
			return fail(event, out, stderr, "cannot write session state")
		}
	}
	if err != nil {
		return fail(event, out, stderr, err.Error())
	}
	if event == "SessionStart" && value(payload, "source") == "startup" && response != nil {
		notice, noticeErr := modelNotice(paths, cfg)
		if noticeErr != nil {
			response["systemMessage"] = message(cfg,
				"Orchestrator is active, but the model update notice is unavailable. Check the configured model cache and model state, then run `codex-orch sync --interactive`.",
				"Режим Orchestrator активен, но уведомление об обновлении моделей недоступно. Проверь кэш моделей и состояние уведомлений, затем запусти `codex-orch sync --interactive`.",
			)
		} else if specific, ok := response["hookSpecificOutput"].(map[string]any); ok {
			if current, ok := specific["additionalContext"].(string); ok {
				specific["additionalContext"] = current + notice
			}
		}
	}
	if response != nil {
		if err := json.NewEncoder(out).Encode(response); err != nil {
			fmt.Fprintln(stderr, "cannot write hook response")
			return 1
		}
	}
	return 0
}

func fail(event string, out, stderr io.Writer, text string) int {
	if event == "PreToolUse" {
		if json.NewEncoder(out).Encode(deny("Orchestrator error: "+text)) != nil {
			return 1
		}
		return 0
	}
	fmt.Fprintln(stderr, "Orchestrator error: "+text)
	return 1
}

func sessionContext(cfg core.Config) string {
	names := make([]string, 0, len(cfg.Roles))
	for name := range cfg.Roles {
		names = append(names, name)
	}
	sort.Strings(names)
	var roles []string
	for _, name := range names {
		r := cfg.Roles[name]
		line := fmt.Sprintf("  * `%s` (%s, %s, %s)", name, r.Model, r.ReasoningEffort, r.Kind)
		switch name {
		case "coder":
			line += message(cfg, " — provide concrete edits and plan steps.", " — передай конкретные правки и шаги плана.")
		case "coder_deep":
			line += message(cfg, " — delegate local technical choices within a plan.", " — разреши локальные технические решения по плану.")
		case "coder_expert":
			line += message(cfg, " — give constraints and acceptance criteria. The expert plans and designs components independently.", " — задай ограничения и критерии приёмки. Эксперт сам планирует работу и проектирует компоненты.")
		}
		roles = append(roles, line)
	}
	return message(cfg,
		"Orchestrator mode is active.\n- The lead is read-only except configured plan and task files.\n- Configured subagents:\n"+strings.Join(roles, "\n")+"\n- Delegate with a goal, `owned_files`, checks and `Re-plan if:` triggers.\n- Give `code_reviewer` the requirements and actual check results. The task diff is supplied automatically.\n- Directives: `/direct`, `/direct-chat`, `/orch`, `/no-review`.",
		"Режим Orchestrator активен.\n- Ведущий работает в режиме read-only, кроме разрешённых файлов планов и задач.\n- Доступные роли субагентов:\n"+strings.Join(roles, "\n")+"\n- Передавай кодеру цель, `owned_files`, проверки и условия `Re-plan if:`.\n- Для `code_reviewer` передавай требования и результаты проверок. Дифф задачи подставится автоматически.\n- Команды: `/direct`, `/direct-chat`, `/orch`, `/no-review`.")
}

const modelNoticeLockTimeout = 250 * time.Millisecond

func modelNotice(paths core.Paths, cfg core.Config) (string, error) {
	if !cfg.NotifyNewModels {
		return "", nil
	}
	unlock, err := core.Lock(paths.KnownModels+".lock", modelNoticeLockTimeout)
	if err != nil {
		return "", errors.New("cannot lock model state")
	}
	defer unlock()
	models, err := core.LoadModels(cfg.ModelCache(paths))
	if err != nil {
		return "", errors.New("cannot read model cache")
	}
	models = core.VisibleModels(models)
	known, err := core.LoadKnownModels(paths.KnownModels)
	if err != nil {
		return "", errors.New("cannot read model state")
	}
	first := known == nil
	var added, missing []string
	if !first {
		added, missing = core.ModelChanges(models, known, cfg.Roles)
	}
	if first || len(added) > 0 {
		b, e := core.KnownModelsJSON(models)
		if e != nil {
			return "", errors.New("cannot encode model state")
		}
		if e = core.AtomicWrite(paths.KnownModels, b, 0600); e != nil {
			return "", errors.New("cannot write model state")
		}
	}
	var parts []string
	if len(added) > 0 {
		parts = append(parts, message(cfg, "New models: ", "Новые модели: ")+strings.Join(added, ", "))
	}
	if len(missing) > 0 {
		parts = append(parts, message(cfg, "Missing role models: ", "Отсутствуют модели ролей: ")+strings.Join(missing, ", "))
	}
	if len(parts) == 0 {
		return "", nil
	}
	return "\n\n[Model Sync Notice] " + strings.Join(parts, ". ") + ". " + message(cfg,
		"Run `codex-orch sync --interactive` to update model assignments.",
		"Запусти `codex-orch sync --interactive`, чтобы обновить назначения моделей.",
	), nil
}

func captureBaseline(s *state, cwd string) {
	if s.Baseline != nil || s.BaselineError {
		return
	}
	root, err := gitRoot(cwd)
	if err != nil {
		s.BaselineError = true
		return
	}
	s.BaselineRoot = root
	s.Baseline, err = snapshot(root)
	s.BaselineError = err != nil
}

func dispatch(p map[string]any, paths core.Paths, cfg core.Config, s *state) (map[string]any, *state, error) {
	event, id, model := value(p, "hook_event_name"), value(p, "session_id"), value(p, "model")
	turn, agentID, agentType, cwd := value(p, "turn_id"), value(p, "agent_id"), value(p, "agent_type"), value(p, "cwd")
	switch event {
	case "SessionStart":
		if s == nil || value(p, "source") == "startup" || value(p, "source") == "fork" {
			s = newState(id, model, cfg)
		}
		if mode(s, model, cfg) != "orchestrator" {
			return nil, s, nil
		}
		return contextOutput(event, sessionContext(cfg)), s, nil
	case "UserPromptSubmit":
		fields := strings.Fields(strings.TrimSpace(value(p, "prompt")))
		cmd, arg := "", ""
		if len(fields) > 0 {
			cmd = strings.ToLower(fields[0])
		}
		if len(fields) > 1 {
			arg = strings.ToLower(fields[1])
		}
		if cmd == "/orch" && arg != "off" {
			if s == nil {
				s = newState(id, model, cfg)
			}
			s.Explicit = "orchestrator"
			s.Mode = "orchestrator"
			s.DirectTurn = ""
			return contextOutput(event, sessionContext(cfg)), s, nil
		}
		if s == nil {
			return nil, nil, nil
		}
		switch {
		case cmd == "/direct-chat" || (cmd == "/orch" && arg == "off"):
			s.Explicit = "direct"
			s.Mode = "direct"
			s.DirectTurn = ""
			return contextOutput(event, message(cfg, "Orchestrator disabled for this chat.", "Режим Orchestrator отключён для этого чата.")), s, nil
		case cmd == "/direct":
			s.DirectTurn = turn
			return contextOutput(event, message(cfg, "Direct edits allowed for this turn.", "На этот ход разрешены прямые правки.")), s, nil
		case cmd == "/no-review":
			s.LastReview = s.Sequence
			return contextOutput(event, message(cfg, "Review reminder skipped for current edits.", "Напоминание о ревизии пропущено для текущих правок.")), s, nil
		}
		if s.DirectTurn != "" && s.DirectTurn != turn {
			s.DirectTurn = ""
			return nil, s, nil
		}
		return nil, nil, nil
	case "SubagentStart":
		kind := roleKind(agentType, cfg)
		if s != nil {
			if agentID != "" {
				s.Agents[agentID] = agent{Type: agentType, Epoch: s.Epoch, ReviewSequence: s.Sequence}
			}
			if kind == "coder" && s.Baseline == nil && !s.BaselineError {
				captureBaseline(s, cwd)
			}
		}
		if kind == "coder" {
			switch agentType {
			case "coder_expert":
				return contextOutput(event, message(cfg, "Plan independently and design components within owned_files and the agreed constraints. Return HAND_BACK for conflicting requirements, scope changes or two identical check failures.", "Самостоятельно планируй работу и проектируй компоненты в пределах owned_files и согласованных ограничений. Верни HAND_BACK при конфликте требований, выходе за границы или двух одинаковых сбоях проверки.")), s, nil
			case "coder_deep":
				return contextOutput(event, message(cfg, "Choose local technical details within the plan and owned_files. Return HAND_BACK for contract conflicts, scope changes or two identical check failures.", "Выбирай локальные технические решения в рамках плана и owned_files. Верни HAND_BACK при конфликте контрактов, выходе за границы или двух одинаковых сбоях проверки.")), s, nil
			}
			return contextOutput(event, message(cfg, "Orchestrator reminder: work strictly within the plan and `owned_files`. On plan drift, an unmade decision or repeated test failures, return `HAND_BACK`.", "Напоминание Orchestrator: работай строго по плану и в границах `owned_files`. При расхождении с планом или повторном падении проверки верни `HAND_BACK`.")), s, nil
		}
		if kind == "reviewer" {
			text := message(cfg, "Orchestrator reminder: strict read-only mode. Review the requirements and task changes.", "Напоминание Orchestrator: строгий read-only режим. Проверь требования и изменения задачи.")
			if diff := reviewContext(cwd, s, cfg.ReviewDiffMaxChars, cfg.Language); diff != "" {
				text += "\n\n" + diff
			}
			return contextOutput(event, text), s, nil
		}
		return nil, s, nil
	case "PreToolUse":
		tool, cmd := value(p, "tool_name"), command(p["tool_input"])
		remote := p["tool_target_is_remote"] == true
		if agentID != "" {
			if s != nil {
				if a, ok := s.Agents[agentID]; ok && a.Epoch < s.Interrupted {
					return deny(message(cfg, "Main chat interrupted. Stop and return status.", "Главный чат остановлен. Прекрати работу и верни статус.")), nil, nil
				}
			}
			kind := roleKind(agentType, cfg)
			if kind == "readonly" || kind == "reviewer" {
				if tool == "apply_patch" || (tool == "Bash" && shellMutates(cmd)) {
					return deny("Read-only subagent cannot modify files."), nil, nil
				}
				return nil, nil, nil
			}
			if s != nil && p["review_only"] != true {
				changed := false
				if tool == "apply_patch" && (remote || !allowedPatch(cmd, cwd, cfg)) {
					changed = true
				}
				if tool == "Bash" && shellMutates(cmd) {
					changed = true
					s.ShellChanged = true
				}
				if changed {
					if remote {
						s.BaselineError = true
					} else {
						captureBaseline(s, cwd)
						if tool == "apply_patch" {
							capture(s, cwd, cmd)
						}
					}
					s.Sequence++
					s.LastMutation = s.Sequence
					return nil, s, nil
				}
			}
			return nil, nil, nil
		}
		if s == nil || (turn != "" && s.DirectTurn == turn) || mode(s, model, cfg) != "orchestrator" {
			return nil, nil, nil
		}
		if (tool == "apply_patch" && (remote || !allowedPatch(cmd, cwd, cfg))) || (tool == "Bash" && shellMutates(cmd)) {
			return deny(message(cfg, "Orchestrator: lead source edits are blocked. Delegate to a coder or use `/direct`.", "Orchestrator: ведущему запрещено изменять код. Делегируй кодеру или используй `/direct`.")), nil, nil
		}
		return nil, nil, nil
	case "SubagentStop":
		if s != nil {
			a, known := s.Agents[agentID]
			delete(s.Agents, agentID)
			if roleKind(agentType, cfg) == "reviewer" && known && a.Type == agentType {
				if a.ReviewSequence > s.LastReview {
					s.LastReview = a.ReviewSequence
				}
				if s.LastReview >= s.LastMutation {
					s.Baseline = nil
					s.BaselineError = false
					s.BaselineRoot = ""
					s.Files = nil
					s.Patches = nil
					s.ShellChanged = false
				}
			}
		}
		return map[string]any{}, s, nil
	case "Stop":
		if !cfg.StopGateEnabled || p["stop_hook_active"] == true || s == nil || mode(s, model, cfg) != "orchestrator" {
			return map[string]any{}, nil, nil
		}
		if s.LastMutation > 0 && s.LastReview < s.LastMutation && s.Reminded < s.LastMutation {
			s.Reminded = s.LastMutation
			return map[string]any{"decision": "block", "reason": message(cfg, "Orchestrator Stop-gate: code changed since review. Run `code_reviewer` with requirements and actual checks, or explain why review is unnecessary.", "Orchestrator Stop-gate: после правок код ещё не проверен. Запусти `code_reviewer` с требованиями и результатами проверок или укажи причину пропуска.")}, s, nil
		}
		return map[string]any{}, nil, nil
	}
	return nil, nil, nil
}
