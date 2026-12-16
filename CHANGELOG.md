# Changelog

## v0.3.1

- **Generalized swarm wave guard:** Replaced product-specific defaults with generic, opt-in `guarded_agent_prefixes = []` (`max_guarded_waves_per_prompt = 1`, `guarded_require_user_prompt = true`, `/allow-swarm`). Kept `max_subagents_per_prompt = 15` (`/allow-more`) enabled by default for all users, and preserved backward-compatible TOML loading for `v0.3.0` keys.

## v0.3.0

- **Universal roles & unified boundaries:** Renamed `explorer` → `researcher`, `coder` → `executor`, `coder_deep` → `specialist`, `coder_expert` → `expert`, and `code_reviewer` → `reviewer`. The lead always supplies a plan; `expert` critically evaluates it and returns `HAND_BACK` with alternatives when an agreed decision must change. `codex-orch sync` migrates legacy role names automatically without losing model assignments.
- **Markdown editing & safe shell ops:** Added `*.md` to `defaultAllowedRootPaths` with `denied_root_paths` (`AGENTS.md`, `SKILL.md`) and safe shell validation (`allowedLeadShell`) for moving, copying, renaming, or removing Markdown files and Markdown-only folders without spawning subagents.
- **Snapshot-based Stop-hook & reused reviewer fix:** Replaced blind mutation counting with real disk snapshot comparison (`codeChangesSinceBaseline`), ignoring no-op commands and Markdown-only edits, preserving code review across subsequent Markdown edits, and supporting reused `reviewer` `agent_id`s across multiple rounds.
- **Ponytail minimal-diff discipline & dependency gate:** Added `minimal_diff_mode` (`off|lite|full|ultra`, `/minimal`), 6th YAGNI/reuse review axis, `[Diff Summary]` + bloat/dependency telemetry in `reviewContext`, and `require_dep_approval` (`/allow-deps`) to block unapproved new package installs while allowing lockfile/existing-dep sync (`npm ci`, `pip install -r`, `go mod tidy`).
- **Swarm & subagent budget guardrails + warm-agent reuse:** Added `guarded_agent_prefixes`, `max_guarded_waves_per_prompt` (`1`), `guarded_require_user_prompt` (`true`, `/allow-swarm`), and `max_subagents_per_prompt` (`15`, `/allow-more`). Reusing a warm subagent for the same domain/subsystem does not consume new-spawn budget.

## v0.2.1

The v0.2.0 tag did not pass CI. This release fixes patch capture under aliased working directories and rejects directories used as lock files on macOS.

- Added `coder_expert` for work that requires independent planning and component design. Installation and sync register it when the model cache lists `gpt-6.3-astra` with `medium`.
- Split the instructions for plan execution, local technical choices and independent implementation. All three roles retain the existing review process and file ownership rules.
- Fresh profiles now prefer XHigh for the primary coder and Sol 6.1 High for review. Existing assignments are preserved.

**Upgrade from v0.1.0** — Extract the [release archive](https://github.com/CodexDLC/codex-orchestrator/releases/tag/v0.2.1) outside the installed directory. Run the new binary with `sync --yes`, then `doctor` and `models`. Start a new Codex session. If a manually created `coder_expert.toml` blocks registration, review it before allowing replacement. If Astra Medium is unavailable, refresh the model cache in Codex and repeat sync when the model is listed.

## Изменения в v0.3.1

- **Универсальный лимит волн роёв:** Убраны привязки к конкретным именам скилов — `guarded_agent_prefixes = []` по умолчанию (`max_guarded_waves_per_prompt = 1`, `guarded_require_user_prompt = true`, `/allow-swarm`). Общий лимит `max_subagents_per_prompt = 15` (`/allow-more`) включён для всех из коробки, а старые ключи `v0.3.0` поддерживаются при загрузке конфига.

## Изменения в v0.3.0

- **Универсальные роли и единые границы:** Переименованы `explorer` → `researcher`, `coder` → `executor`, `coder_deep` → `specialist`, `coder_expert` → `expert`, `code_reviewer` → `reviewer`. Ведущий всегда передаёт план; `expert` критически оценивает его и возвращает `HAND_BACK` с вариантами, если нужно изменить согласованное решение. `codex-orch sync` автоматически мигрирует старые роли с сохранением моделей.
- **Работа с Markdown и безопасный shell:** Добавлен `*.md` в `allowed_root_paths` и `denied_root_paths` (`AGENTS.md`, `SKILL.md`), а также проверка простых файловых команд (`mv`, `cp`, `rm`, `Move-Item`, `Copy-Item`, `Rename-Item`, `Remove-Item`) для `.md` и папок с `.md` без запуска субагентов.
- **Stop-хук по реальному снимку и повторный `reviewer`:** Вместо слепого счётчика Stop-хук сверяет реальный снимок файлов (`codeChangesSinceBaseline`), не реагирует на холостые команды и правки только `.md`, не сбрасывает ревью кода при последующих правках документации и корректно засчитывает повторное ревью тем же `agent_id`.
- **Дисциплина минимального диффа (Ponytail) и гейт зависимостей:** Добавлены `minimal_diff_mode` (`off|lite|full|ultra`, `/minimal`), 6-я ось YAGNI/переиспользования у `reviewer`, телеметрия `[Diff Summary]` в контексте ревью и `require_dep_approval` (`/allow-deps`) для блокировки несогласованной установки новых пакетов без блокировки `npm ci`, `pip install -r`, `go mod tidy`.
- **Предохранители от зацикливания роёв/субагентов и переиспользование агентов:** Добавлены `guarded_agent_prefixes`, `max_guarded_waves_per_prompt` (`1`), `guarded_require_user_prompt` (`true`, `/allow-swarm`) и `max_subagents_per_prompt` (`15`, `/allow-more`). Переиспользование прогретого субагента в той же области не расходует лимит новых запусков.

## Изменения в v0.2.1

Тег v0.2.0 не прошёл CI. В этом выпуске исправлен сбор изменений для рабочих каталогов с альтернативными путями. На macOS каталог по пути файла блокировки теперь вызывает явную ошибку.

- Появился `coder_expert` для задач, где исполнителю нужно самому составить план и спроектировать компоненты. Установка и синхронизация регистрируют его при наличии `gpt-6.3-astra` с `medium` в списке доступных моделей.
- У трёх кодеров теперь разные инструкции в зависимости от самостоятельности. Правила ревью и границы редактирования файлов сохраняются.
- В новом профиле основной кодер получает предпочтительный уровень XHigh, а ревизор — Sol 6.1 High. Ранее настроенные назначения сохраняются.

**Обновление с v0.1.0** — Распакуйте [архив выпуска](https://github.com/CodexDLC/codex-orchestrator/releases/tag/v0.2.1) вне установленной папки. Запустите новый бинарник с `sync --yes`, затем выполните `doctor` и `models`. Откройте новую сессию Codex. Если регистрации мешает созданный вручную `coder_expert.toml`, проверьте его перед разрешением на замену. Если Astra Medium недоступна, обновите кэш моделей в Codex и повторите синхронизацию после появления модели.
