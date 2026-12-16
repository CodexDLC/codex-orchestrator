// Package engine implements the Codex lifecycle hook protocol.
package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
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
		if current != nil {
			activeCount := 0
			for _, a := range current.Agents {
				if a.Active {
					activeCount++
				}
			}
			if activeCount > 0 {
				cfg, err := core.LoadConfig(paths)
				if err != nil {
					return fail(event, out, stderr, "interrupt recorded but configuration is unavailable")
				}
				msg := message(cfg, "Orchestrator: active subagents marked to stop at their next tool call.", "Orchestrator: активные субагенты помечены к остановке на следующем действии.")
				if err = json.NewEncoder(out).Encode(map[string]any{"systemMessage": msg}); err != nil {
					return 1
				}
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

func activeMinimalMode(s *state, cfg core.Config) string {
	if s != nil && s.MinimalMode != "" {
		return s.MinimalMode
	}
	if cfg.MinimalDiffMode != "" {
		return cfg.MinimalDiffMode
	}
	return "full"
}

func minimalGuidance(m, lang string, isLead bool) string {
	switch m {
	case "off":
		return ""
	case "lite":
		if lang == "ru" {
			return "Минимальный дифф (lite): переиспользуй существующий код и stdlib, не добавляй лишних абстракций."
		}
		return "Minimal-diff (lite): reuse existing project code and stdlib; avoid unnecessary abstractions."
	case "ultra":
		if isLead {
			if lang == "ru" {
				return "Минимальный дифф (ultra): 1) Нужно ли изменение вообще? 2) Есть ли решение в проекте/stdlib/установленных пакетах? 3) Можно ли решить минимальной правкой без новых зависимостей, не жертвуя безопасностью, валидацией и обработкой ошибок?"
			}
			return "Minimal-diff (ultra): 1) Is this change needed at all? 2) Does project code, stdlib, or an installed dependency already solve it? 3) Can it be solved with a minimal edit without new dependencies, while preserving security, validation, and error handling?"
		}
		if lang == "ru" {
			return "Минимальный дифф (ultra): проверь, нужен ли новый код вообще -> проект -> stdlib -> установленные пакеты -> минимальный дифф без потери безопасности, валидации и обработки ошибок."
		}
		return "Minimal-diff (ultra): check if new code is needed at all -> project code -> stdlib -> installed deps -> minimal diff without sacrificing security, validation, or error handling."
	default: // full
		if lang == "ru" {
			return "Минимальный дифф (full): до правки проверь проект -> stdlib -> установленные пакеты -> минимальное изменение без потери безопасности, валидации и обработки ошибок. Новые зависимости требуют обоснования и `/allow-deps`."
		}
		return "Minimal-diff (full): before editing, check project code -> stdlib -> installed deps -> smallest correct change without sacrificing security, validation, or error handling. New dependencies require justification and `/allow-deps`."
	}
}

func sessionContext(cfg core.Config, s *state) string {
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
		case "executor", "coder":
			line += message(cfg, " — provide concrete edits and plan steps.", " — передай конкретные правки и шаги плана.")
		case "specialist", "coder_deep":
			line += message(cfg, " — delegate local technical choices within a plan.", " — разреши локальные технические решения по плану.")
		case "expert", "coder_expert":
			line += message(cfg, " — give plan, constraints, and acceptance criteria; expert may challenge the plan via HAND_BACK.", " — передай план, ограничения и критерии приёмки; эксперт может оспорить план через HAND_BACK.")
		}
		roles = append(roles, line)
	}
	m := activeMinimalMode(s, cfg)
	minLine := ""
	if g := minimalGuidance(m, cfg.Language, true); g != "" {
		minLine = "\n- " + g
	}
	directives := "`/direct`, `/direct-chat`, `/orch`, `/no-review`, `/minimal <off|lite|full|ultra>`, `/allow-deps`, `/allow-more`"
	if len(cfg.GuardedAgentPrefixes) > 0 {
		directives += ", `/allow-swarm`"
	}
	return message(cfg,
		"Orchestrator mode is active.\n- The lead is read-only except configured Markdown/plan/task files.\n- Configured subagents:\n"+strings.Join(roles, "\n")+"\n- Delegate with a goal, plan, `owned_files`, checks and `Re-plan if:` triggers.\n- Reuse a warm subagent for follow-up fixes or adjacent work in the same domain/subsystem (where it already holds context, skills, and cache); start a fresh subagent for unrelated or isolated areas. Keep `reviewer` independent from the author.\n- Give `reviewer` the requirements and actual check results. The task diff and summary are supplied automatically."+minLine+"\n- Directives: "+directives+".",
		"Режим Orchestrator активен.\n- Ведущий работает в режиме read-only, кроме разрешённых Markdown-файлов, планов и задач.\n- Доступные роли субагентов:\n"+strings.Join(roles, "\n")+"\n- Передавай исполнителю цель, план, `owned_files`, проверки и условия `Re-plan if:`.\n- Переиспользуй уже запущенного субагента для доработок и смежных задач в той же области (где у него уже есть контекст, навыки и кэш); для независимых областей запускай свежего агента с нулевым контекстом. `reviewer` всегда должен быть независимым от автора.\n- Для `reviewer` передавай требования и результаты проверок. Дифф задачи и сводка подставятся автоматически."+minLine+"\n- Команды: "+directives+".")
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
		return contextOutput(event, sessionContext(cfg, s)), s, nil
	case "UserPromptSubmit":
		prompt := value(p, "prompt")
		fields := strings.Fields(strings.TrimSpace(prompt))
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
			s.AllowDepsTurn = ""
			s.PromptSubagents = 0
			s.PromptGuardedWaves = 0
			s.GuardedWaveActive = false
			s.ExtraSubagentBudget = 0
			s.PromptAllowsGuarded = promptAllowsGuarded(prompt, cfg)
			return contextOutput(event, sessionContext(cfg, s)), s, nil
		}
		if s == nil {
			return nil, nil, nil
		}
		s.PromptSubagents = 0
		s.PromptGuardedWaves = 0
		s.GuardedWaveActive = false
		s.ExtraSubagentBudget = 0
		s.PromptAllowsGuarded = promptAllowsGuarded(prompt, cfg)
		if s.DirectTurn != "" && s.DirectTurn != turn {
			s.DirectTurn = ""
		}
		if s.AllowDepsTurn != "" && s.AllowDepsTurn != turn {
			s.AllowDepsTurn = ""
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
			if changes, ok := codeChangesSinceBaseline(cwd, s, cfg); ok {
				s.LastReviewedSnapshot = changes
				s.RemindedHash = ""
			}
			return contextOutput(event, message(cfg, "Review reminder skipped for current edits.", "Напоминание о ревизии пропущено для текущих правок.")), s, nil
		case cmd == "/minimal":
			switch arg {
			case "off", "lite", "full", "ultra":
				s.MinimalMode = arg
				return contextOutput(event, message(cfg, "Minimal-diff mode set to `"+arg+"`.", "Режим минимального диффа переключён на `"+arg+"`.")), s, nil
			default:
				return contextOutput(event, message(cfg, "Usage: `/minimal <off|lite|full|ultra>`.", "Использование: `/minimal <off|lite|full|ultra>`.")), s, nil
			}
		case cmd == "/allow-deps":
			s.AllowDepsTurn = turn
			return contextOutput(event, message(cfg, "Dependency installation allowed for this turn.", "Установка зависимостей разрешена на этот ход.")), s, nil
		case cmd == "/allow-swarm":
			s.PromptAllowsGuarded = true
			return contextOutput(event, message(cfg, "One guarded swarm wave allowed for this prompt.", "Разрешена одна волна защищённых агентов для этого запроса.")), s, nil
		case cmd == "/allow-more":
			add := cfg.MaxSubagentsPerPrompt
			if add < 10 {
				add = 10
			}
			if arg != "" {
				if n, convErr := strconv.Atoi(arg); convErr == nil && n > 0 {
					add = n
				}
			}
			s.ExtraSubagentBudget += add
			return contextOutput(event, message(cfg, fmt.Sprintf("Subagent budget increased by %d for this prompt.", add), fmt.Sprintf("Лимит субагентов увеличен на %d для этого запроса.", add))), s, nil
		}
		return nil, s, nil
	case "SubagentStart":
		kind := roleKind(agentType, cfg)
		blockedReason := ""
		if s != nil {
			prev, existed := s.Agents[agentID]
			reused := agentID != "" && existed
			if isGuardedAgent(agentType, cfg) {
				if cfg.GuardedRequireUserPrompt && !s.PromptAllowsGuarded {
					blockedReason = message(cfg, "Orchestrator: guarded agent `"+agentType+"` requires an explicit user request or `/allow-swarm`.", "Orchestrator: запуск `"+agentType+"` требует явного запроса пользователя или `/allow-swarm`.")
				} else if !s.GuardedWaveActive {
					if cfg.MaxGuardedWavesPerPrompt > 0 && s.PromptGuardedWaves >= cfg.MaxGuardedWavesPerPrompt {
						blockedReason = message(cfg, "Orchestrator: guarded wave limit reached for this user prompt. Present results to the user instead of re-running.", "Orchestrator: лимит волн защищённых агентов для этого запроса исчерпан. Отчитайся пользователю и не перезапускай рой.")
					} else {
						s.GuardedWaveActive = true
						s.PromptGuardedWaves++
					}
				}
			} else if !reused {
				limit := cfg.MaxSubagentsPerPrompt + s.ExtraSubagentBudget
				if cfg.MaxSubagentsPerPrompt > 0 && s.PromptSubagents >= limit {
					blockedReason = message(cfg, "Orchestrator: subagent budget reached for this prompt. Report progress to the user or use `/allow-more`.", "Orchestrator: лимит субагентов для этого запроса исчерпан. Отчитайся пользователю или используй `/allow-more`.")
				} else {
					s.PromptSubagents++
				}
			}
			var revSnap map[string]string
			if blockedReason == "" && kind == "reviewer" {
				if changes, ok := codeChangesSinceBaseline(cwd, s, cfg); ok {
					revSnap = changes
				}
			} else if reused && prev.ReviewSnapshot != nil {
				revSnap = prev.ReviewSnapshot
			}
			if agentID != "" {
				s.Agents[agentID] = agent{
					Type:           agentType,
					Epoch:          s.Epoch,
					ReviewSequence: s.Sequence,
					Active:         blockedReason == "",
					Blocked:        blockedReason != "",
					BlockedReason:  blockedReason,
					ReviewSnapshot: revSnap,
				}
			}
			if blockedReason == "" && kind == "coder" && s.Baseline == nil && !s.BaselineError {
				captureBaseline(s, cwd)
			}
		}
		if blockedReason != "" {
			return contextOutput(event, blockedReason), s, nil
		}
		if kind == "coder" {
			var msg string
			switch agentType {
			case "expert", "coder_expert":
				msg = message(cfg, "Evaluate the lead's plan critically and implement within owned_files and agreed constraints. Return HAND_BACK with options if an agreed decision must change, requirements conflict, or two identical check failures occur.", "Критически оцени план ведущего и реализуй решение в пределах owned_files и согласованных ограничений. Верни HAND_BACK с вариантами, если нужно изменить согласованное решение, есть конфликт требований или два одинаковых сбоя проверки.")
			case "specialist", "coder_deep":
				msg = message(cfg, "Choose local technical details within the plan and owned_files. Return HAND_BACK for contract conflicts, scope changes or two identical check failures.", "Выбирай локальные технические решения в рамках плана и owned_files. Верни HAND_BACK при конфликте контрактов, выходе за границы или двух одинаковых сбоях проверки.")
			default:
				msg = message(cfg, "Orchestrator reminder: work strictly within the plan and `owned_files`. On plan drift, an unmade decision or repeated test failures, return `HAND_BACK`.", "Напоминание Orchestrator: работай строго по плану и в границах `owned_files`. При расхождении с планом или повторном падении проверки верни `HAND_BACK`.")
			}
			if g := minimalGuidance(activeMinimalMode(s, cfg), cfg.Language, false); g != "" {
				msg += "\n" + g
			}
			return contextOutput(event, msg), s, nil
		}
		if kind == "reviewer" {
			text := message(cfg, "Orchestrator reminder: strict read-only mode. Review the requirements and task changes.", "Напоминание Orchestrator: строгий read-only режим. Проверь требования и изменения задачи.")
			if diff := reviewContext(cwd, s, cfg.ReviewDiffMaxChars, cfg.DiffWarnLines, cfg.Language); diff != "" {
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
				if a, ok := s.Agents[agentID]; ok {
					if a.Epoch < s.Interrupted {
						return deny(message(cfg, "Main chat interrupted. Stop and return status.", "Главный чат остановлен. Прекрати работу и верни статус.")), nil, nil
					}
					if a.Blocked {
						return deny(a.BlockedReason), nil, nil
					}
				}
			}
			kind := roleKind(agentType, cfg)
			if kind == "readonly" || kind == "reviewer" {
				if tool == "apply_patch" || (tool == "Bash" && shellMutates(cmd)) {
					return deny("Read-only subagent cannot modify files."), nil, nil
				}
				return nil, nil, nil
			}
			if s != nil && mode(s, model, cfg) == "orchestrator" && cfg.RequireDepApproval && activeMinimalMode(s, cfg) != "off" && s.AllowDepsTurn != turn {
				if tool == "Bash" && depInstallCommand(cmd) {
					return deny(message(cfg, "Orchestrator: adding new dependencies requires justifying why stdlib or existing project code is insufficient. Ask the user to approve with `/allow-deps`.", "Orchestrator: добавление новых зависимостей требует обоснования, почему не подходят stdlib или код проекта. Попроси пользователя одобрить через `/allow-deps`.")), nil, nil
				}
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
		if spawnType := spawnedAgentType(tool, p["tool_input"]); spawnType != "" {
			if isGuardedAgent(spawnType, cfg) {
				if cfg.GuardedRequireUserPrompt && !s.PromptAllowsGuarded {
					return deny(message(cfg, "Orchestrator: guarded agent `"+spawnType+"` requires an explicit user request or `/allow-swarm`.", "Orchestrator: запуск `"+spawnType+"` требует явного запроса пользователя или `/allow-swarm`.")), nil, nil
				}
				if !s.GuardedWaveActive && cfg.MaxGuardedWavesPerPrompt > 0 && s.PromptGuardedWaves >= cfg.MaxGuardedWavesPerPrompt {
					return deny(message(cfg, "Orchestrator: guarded wave limit reached for this user prompt.", "Orchestrator: лимит волн защищённых агентов для этого запроса исчерпан.")), nil, nil
				}
			} else {
				limit := cfg.MaxSubagentsPerPrompt + s.ExtraSubagentBudget
				if cfg.MaxSubagentsPerPrompt > 0 && s.PromptSubagents >= limit {
					return deny(message(cfg, "Orchestrator: subagent budget reached for this prompt. Report progress or ask for `/allow-more`.", "Orchestrator: лимит субагентов исчерпан. Отчитайся пользователю или попроси `/allow-more`.")), nil, nil
				}
			}
		}
		if cfg.RequireDepApproval && activeMinimalMode(s, cfg) != "off" && s.AllowDepsTurn != turn {
			if tool == "Bash" && depInstallCommand(cmd) {
				return deny(message(cfg, "Orchestrator: adding new dependencies requires justifying why stdlib or existing project code is insufficient. Ask the user to approve with `/allow-deps`.", "Orchestrator: добавление новых зависимостей требует обоснования, почему не подходят stdlib или код проекта. Попроси пользователя одобрить через `/allow-deps`.")), nil, nil
			}
		}
		if (tool == "apply_patch" && (remote || !allowedPatch(cmd, cwd, cfg))) || (tool == "Bash" && shellMutates(cmd) && (remote || !allowedLeadShell(cmd, cwd, cfg))) {
			return deny(message(cfg, "Orchestrator: lead source edits are blocked. Delegate to a worker or use `/direct`.", "Orchestrator: ведущему запрещено изменять код. Делегируй исполнителю или используй `/direct`.")), nil, nil
		}
		return nil, nil, nil
	case "SubagentStop":
		if s != nil {
			a, known := s.Agents[agentID]
			wasActive := a.Active
			if known {
				a.Active = false
				s.Agents[agentID] = a
			}
			if isGuardedAgent(agentType, cfg) {
				stillActive := false
				for _, other := range s.Agents {
					if other.Active && !other.Blocked && isGuardedAgent(other.Type, cfg) {
						stillActive = true
						break
					}
				}
				if !stillActive {
					s.GuardedWaveActive = false
				}
			}
			if roleKind(agentType, cfg) == "reviewer" && known && a.Type == agentType {
				revSeq := a.ReviewSequence
				if !wasActive && revSeq < s.LastMutation {
					revSeq = s.Sequence
				}
				if revSeq > s.LastReview {
					s.LastReview = revSeq
				}
				if a.ReviewSnapshot != nil {
					s.LastReviewedSnapshot = a.ReviewSnapshot
				} else if changes, ok := codeChangesSinceBaseline(cwd, s, cfg); ok {
					s.LastReviewedSnapshot = changes
				}
				if changes, ok := codeChangesSinceBaseline(cwd, s, cfg); ok && snapshotsEqual(changes, s.LastReviewedSnapshot) {
					if s.BaselineRoot != "" {
						if freshSnap, snapErr := snapshot(s.BaselineRoot); snapErr == nil {
							s.Baseline = freshSnap
							s.LastReviewedSnapshot = nil
						}
					}
					s.RemindedHash = ""
					s.Files = nil
					s.Patches = nil
					s.ShellChanged = false
				} else if s.LastReview >= s.LastMutation && s.Baseline == nil {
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
		if changes, ok := codeChangesSinceBaseline(cwd, s, cfg); ok {
			if len(changes) == 0 || snapshotsEqual(changes, s.LastReviewedSnapshot) {
				return map[string]any{}, nil, nil
			}
			h := snapshotDigest(changes)
			if s.RemindedHash == h {
				return map[string]any{}, nil, nil
			}
			s.RemindedHash = h
			return map[string]any{"decision": "block", "reason": message(cfg, "Orchestrator Stop-gate: code changed since review. Run `reviewer` with requirements and actual checks, or explain why review is unnecessary.", "Orchestrator Stop-gate: после правок код ещё не проверен. Запусти `reviewer` с требованиями и результатами проверок или укажи причину пропуска.")}, s, nil
		}
		if s.LastMutation > 0 && s.LastReview < s.LastMutation && s.Reminded < s.LastMutation {
			s.Reminded = s.LastMutation
			return map[string]any{"decision": "block", "reason": message(cfg, "Orchestrator Stop-gate: code changed since review. Run `reviewer` with requirements and actual checks, or explain why review is unnecessary.", "Orchestrator Stop-gate: после правок код ещё не проверен. Запусти `reviewer` с требованиями и результатами проверок или укажи причину пропуска.")}, s, nil
		}
		return map[string]any{}, nil, nil
	}
	return nil, nil, nil
}
