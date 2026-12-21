![codex-orchestrator — Механические lifecycle-хуки для OpenAI Codex](assets/social-preview.jpg)

# codex-orchestrator

**Какой проект выбрать.** Здесь остаются исходная схема планирования, делегирования и ревью, её тесты и релизы. Для прямой работы с независимой итоговой проверкой мы теперь рекомендуем [Codex Review](https://github.com/CodexDLC/codex-review). Прочитайте [почему мы разделили проекты и что показали испытания](docs/workflow-pilot.ru.md). Для сравнения используйте разные профили.

[![Release](https://img.shields.io/github/v/release/CodexDLC/codex-orchestrator?label=release)](https://github.com/CodexDLC/codex-orchestrator/releases/latest)
[![Go](https://img.shields.io/badge/Go-1.26+-00ADD8?logo=go&logoColor=white)](go.mod)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

**Планируйте, делегируйте и проверяйте работу Codex через механические lifecycle-хуки.**  
Один Go-бинарник без внешних зависимостей устанавливает роли агентов и контролирует границы в Codex Desktop, CLI и IDE.

[English version](README.md) · [Что изменилось в v0.3.1](CHANGELOG.md#изменения-в-v031) · [Releases](https://github.com/CodexDLC/codex-orchestrator/releases)

```text
[Plan] --> [Delegate] --> [Review] --> [Accept]
```

## Зачем это нужно

Одни только инструкции в промпте не мешают модели самой править код, тащить лишние библиотеки или запускать тяжёлый рой ревизоров 13 раз подряд в цикле. `codex-orchestrator` переносит этот контроль на уровень lifecycle-хуков Codex (`SessionStart`, `UserPromptSubmit`, `PreToolUse`, `SubagentStart`, `SubagentStop`, `Stop`, `Interrupt`):

| Проблема | Механическая защита |
| --- | --- |
| Ведущий начинает сам править код проекта | `PreToolUse` блокирует правки кода, но разрешает Markdown/планы (`*.md`, кроме `AGENTS.md`/`SKILL.md`) и безопасные файловые операции с `.md` |
| Исследователь или ревизор в режиме чтения меняет файлы | `PreToolUse` запрещает `apply_patch` и изменяющие shell-команды для `readonly`/`reviewer` |
| Ведущий остановлен при активных воркерах | `Interrupt` помечает активных субагентов к остановке на следующем вызове инструмента |
| Ход завершается без ревью изменений кода | `Stop` сверяет реальный SHA-256 снимок файлов (игнорируя холостые команды и правки только `.md`) и требует `reviewer` |
| Ревизору нужно искать правки в грязном репозитории | `SubagentStart` подставляет ограниченный дифф со сводкой `[Diff Summary]` и предупреждениями о раздувании/зависимостях |
| Агенты переусложняют код или ставят лишние пакеты | `minimal_diff_mode` задаёт чеклист переиспользования + `PreToolUse` блокирует новые пакеты до `/allow-deps` |
| Бесконечные волны роёв сжигают недельную квоту | Лимит новых субагентов — 15 на промпт; опциональный `guarded_agent_prefixes` ограничивает кастомные рои 1 волной на явный запрос |
| Модели меняются | Роли хранятся в `orchestrator.toml`, а `models_cache.json` проверяется на изменения при старте |

---

## Роли и переиспользование прогретых агентов

Ведущий **всегда** передаёт цель, план, `owned_files`, проверки и критерии приёмки.

| Роль | Тип | Что передаёт ведущий | Что решает агент сам | Модель по умолчанию |
| --- | --- | --- | --- | --- |
| `researcher` | `readonly` | Вопрос, источники, границы | Где искать и как сверять факты; без правок | Luna `medium` |
| `executor` | `coder` | Конкретные шаги и правки | Выполняет готовый план; `HAND_BACK` при расхождении | Luna `xhigh` |
| `specialist` | `coder` | План и границы работы | Локальный способ реализации в пределах `owned_files` | Terra `high` |
| `expert` | `coder` | План, ограничения, критерии приёмки | Критически оценивает план; `HAND_BACK` с вариантами при смене решения | Astra `medium` (если доступна) |
| `reviewer` | `reviewer` | Требования и результаты проверок | Независимое PR-ревью по 6 осям (включая YAGNI) | Sol 6.1 `high` |

- **Когда переиспользовать, а когда запускать с нуля:** Переиспользуй уже запущенного субагента для доработок и смежных задач в **той же области/подсистеме** (где у него уже есть контекст, навыки и серверный кэш — повторный вызов существующего `agent_id` **не** тратит лимит новых запусков). Для новой или изолированной области запускай **свежего** агента с нулевым контекстом. `reviewer` всегда должен быть независимым от автора правок.
- **Плавная миграция на v0.3.0:** Назначения моделей сохраняются. Команда `codex-orch sync` автоматически переносит прежние имена ролей (`explorer`, `coder`, `coder_deep`, `coder_expert`, `code_reviewer`) и удаляет старые управляемые `.toml`-файлы.

---

## Как это выглядит в работе

**1. Жёсткий гейт на новые зависимости (`PreToolUse`)** — установка новых пакетов блокируется до обоснования (почему не подходят stdlib/код проекта) и разрешения через `/allow-deps` (при этом `npm ci`, `npm install` без пакетов, `pip install -r` и `go mod tidy` работают свободно):

```text
> npm install lodash
[DENY] Orchestrator: добавление новых зависимостей требует обоснования, почему не подходят stdlib или код проекта. Попроси пользователя одобрить через `/allow-deps`.
```

**2. Автоматическая телеметрия для `reviewer` (`SubagentStart`)** — ревьюер сразу видит размер диффа, предупреждение о раздувании и изменённые манифесты зависимостей:

```text
[Diff Summary] Files: 3 (1 new) | Lines: +284 / -14 | Deps: package.json
[Diff Budget Warning] Крупный дифф (+284 строк > 250). Проверь, не переусложнено ли решение и нельзя ли обойтись существующим кодом или stdlib.
[Dependency Change] Изменены манифесты зависимостей (package.json). Проверь обоснование относительно stdlib/кода проекта и согласие пользователя.
[Task-scoped diff] Changed files: ...
```

**3. Предохранитель от зацикливания роёв (`SubagentStart` / `PreToolUse`)** — при настроенном `guarded_agent_prefixes` (например `["swarm-"]`) останавливает повторную волну в том же ходе:

```text
[BLOCKED] Orchestrator: лимит волн защищённых агентов для этого запроса исчерпан. Отчитайся пользователю и не перезапускай рой.
```

---

## Установка

Запустите Codex один раз, чтобы появился `$CODEX_HOME/models_cache.json`, затем выполните установочный скрипт со страницы [Releases](https://github.com/CodexDLC/codex-orchestrator/releases):

```powershell
.\install.ps1
```

```sh
sh install.sh
```

Оба скрипта по умолчанию используют `CodexDLC/codex-orchestrator` (для форков можно передать `OWNER/REPO`), выбирают последний стабильный выпуск, скачивают архив и проверяют SHA-256 перед запуском `install --yes`. Для конкретной версии используйте `-Tag v0.3.0` (PowerShell) или `--tag v0.3.0` (shell), а для выбора профиля — `-CodexHome PATH` / `--codex-home PATH`.

Для ручной установки скачайте архив `windows`, `darwin` или `linux` (`amd64` или `arm64`), распакуйте и запустите `./codex-orch install` (`.\codex-orch.exe install` в Windows). В терминале `install` и `sync --interactive` предлагают выбор стрелками (`↑/↓`, `Enter`); при не-TTY вводе работают текстовые подсказки (`Enter/yes/да = по умолчанию`). Параметр `--models-cache PATH` выбирает другой кэш.

Чтобы обновить существующую установку (или обновиться с `v0.1.x`/`v0.2.x`), запустите скачанный бинарник с `sync --yes` вне папки `CODEX_HOME/orchestrator` в Windows.

Откройте **Настройки Codex → Code → Hooks** (или `/hooks` в CLI), подтвердите доверие к хукам и откройте новый чат. [Документация Codex о хуках](https://learn.chatgpt.com/docs/hooks)

---

## Команды в чате и CLI

### Команды в чате

| Команда | Действие |
| --- | --- |
| `/direct` | Разрешить ведущему прямые правки на один текущий ход |
| `/direct-chat` или `/orch off` | Отключить режим Orchestrator для этого чата |
| `/orch` или `/orch on` | Включить режим Orchestrator для этого чата |
| `/no-review` | Пропустить напоминание о ревизии для текущих правок |
| `/minimal <off\|lite\|full\|ultra>` | Переключить режим минимального диффа |
| `/allow-deps` | Разрешить установку новых пакетов на текущий ход |
| `/allow-swarm` | Разрешить одну волну защищённых агентов для текущего запроса (если задан `guarded_agent_prefixes`) |
| `/allow-more [N]` | Увеличить лимит субагентов для текущего запроса |

### Команды CLI

- `install [--yes] [--lang en|ru] [--force]` — устанавливает бинарник, роли и хуки.
- `sync [--yes] [--interactive] [--lang en|ru] [--force]` — обновляет бинарник, мигрирует старые роли и обновляет хуки.
- `models` — показывает видимые модели из кэша и назначенные роли.
- `doctor` — проверяет бинарник, `hooks.json`, роли, конфиг и кэш моделей.
- `uninstall` — удаляет управляемые хуки, роли и бинарник (состояние сессий в `state/` сохраняется).

Всем командам доступен `--codex-home PATH`, а командам моделей — `--models-cache PATH`.

---

## Ключевые настройки `orchestrator.toml`

```toml
language = "ru"
default_mode = "orchestrator"
allowed_root_paths = ["tasks/active/*.md", "tasks/temp-index/*.md", "TASK.md", "PLAN.md", "PLANS.md", "*.plan.md", "*.md"]
denied_root_paths = ["AGENTS.md", "SKILL.md"]
minimal_diff_mode = "full"        # off | lite | full | ultra
require_dep_approval = true
diff_warn_lines = 250
guarded_agent_prefixes = []         # опционально, например ["swarm-", "review-"]
max_guarded_waves_per_prompt = 1
guarded_require_user_prompt = true
max_subagents_per_prompt = 15
stop_gate_enabled = true
notify_new_models = true
```

---

## Zero-Discovery Task-Scoped Review

Хук `SubagentStart` передаёт `reviewer` ограниченный контекст изменений текущей задачи и отслеживает патчи и изменения Git между ходами без обязательных коммитов. Чувствительные файлы (`.env`, `*.key`, `*.pem`, `*secret*`, `*token*`, `auth.json`, `credentials*`) исключаются автоматически.

## Вопросы

**Заменяет ли оркестратор разрешения Codex?** Нет. Хуки добавляют проверки рабочего процесса на событиях жизненного цикла; разрешения Codex и доверие к хукам продолжают действовать.

**Почему модели нет в списке?** Запустите Codex для обновления `models_cache.json`, затем вызовите `models` или `sync --interactive`. При необходимости укажите `--models-cache PATH`.

**Нужен ли Python или Node.js?** Нет. Go-бинарник включает и установщик, и обработчик хуков без внешних зависимостей.

**Почему Windows-хук закодирован?** Для простых путей используется прямая команда. Для путей с пробелами — `<System32>\cmd.exe /d /v:off /c call "<exe>" hook --codex-home "<home>"`. Для путей со спецсимволами — `EncodedCommand` системного PowerShell, путь к которому определяется напрямую (не через `PATH`).

## Сборка и проверки

Требуется Go 1.26+:

```sh
go test ./...
go vet ./...
go build -o codex-orch ./cmd/codex-orch
```

При отправке тега `v*` CI запускает тесты на `ubuntu-latest`, `macos-latest` и `windows-latest`, собирает 6 архивов (`windows`/`linux`/`darwin` × `amd64`/`arm64`), формирует `SHA256SUMS` и публикует GitHub Release. См. [LICENSE](LICENSE).
