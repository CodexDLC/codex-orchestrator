![codex-orchestrator — Mechanical lifecycle hooks for OpenAI Codex](assets/social-preview.jpg)

# codex-orchestrator

**Choosing a workflow.** This repository keeps the original planning, delegation and review hooks, along with their tests and releases. For direct implementation with an independent final review, we now recommend [Codex Review](https://github.com/CodexDLC/codex-review). See [why we split the projects and what the pilot measured](docs/workflow-pilot.md). Use separate profiles to try both.

[![Release](https://img.shields.io/github/v/release/CodexDLC/codex-orchestrator?label=release)](https://github.com/CodexDLC/codex-orchestrator/releases/latest)
[![Go](https://img.shields.io/badge/Go-1.26+-00ADD8?logo=go&logoColor=white)](go.mod)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

**Plan, delegate, and review Codex work with mechanical lifecycle hooks.**  
One zero-dependency Go binary installs the agent roles and enforces boundaries at runtime across Codex Desktop, CLI, and IDE.

[Русская версия](README.ru.md) · [Changelog (v0.3.1)](CHANGELOG.md#v031) · [Releases](https://github.com/CodexDLC/codex-orchestrator/releases)

```text
[Plan] --> [Delegate] --> [Review] --> [Accept]
```

## Why?

Prompt instructions alone don't stop an agent from editing code directly, installing random libraries, or spinning up 13 consecutive review swarms in a loop. `codex-orchestrator` moves those guardrails into Codex lifecycle hooks (`SessionStart`, `UserPromptSubmit`, `PreToolUse`, `SubagentStart`, `SubagentStop`, `Stop`, `Interrupt`):

| Problem | Mechanical response |
| --- | --- |
| Lead edits source code instead of delegating | `PreToolUse` blocks lead code edits while allowing Markdown/plans (`*.md`, excluding `AGENTS.md`/`SKILL.md`) and safe `.md` shell file ops |
| Read-only researcher or reviewer tries to write | `PreToolUse` denies `apply_patch` and mutating shell commands for `readonly`/`reviewer` roles |
| Lead is interrupted while workers are running | `Interrupt` marks active subagents to stop on their next tool call |
| Turn ends without reviewing code changes | `Stop` compares real SHA-256 file snapshots (ignoring no-ops and Markdown-only edits) and requires `reviewer` |
| Reviewer has to hunt through a dirty repo | `SubagentStart` auto-injects a bounded diff with `[Diff Summary]` and bloat/dependency warnings |
| Agents over-engineer or add unapproved packages | `minimal_diff_mode` injects a reuse-first checklist + `PreToolUse` blocks new package installs until `/allow-deps` |
| Runaway swarm loops burn weekly quota | New subagent spawns are capped at 15 per prompt; optional `guarded_agent_prefixes` caps custom multi-agent swarms at 1 wave per explicit prompt |
| Model names change | Roles live in `orchestrator.toml` and `models_cache.json` is checked for additions/removals on startup |

---

## Roles & Warm-Agent Reuse

The lead **always** provides a goal, plan, `owned_files`, checks, and acceptance criteria.

| Role | Kind | Lead provides | Agent decides | Default model & effort |
| --- | --- | --- | --- | --- |
| `researcher` | `readonly` | Question, sources, scope | Where to search & verify; returns facts without edits | Luna `medium` |
| `executor` | `coder` | Concrete steps & edits | Executes the approved plan; `HAND_BACK` on drift | Luna `xhigh` |
| `specialist` | `coder` | Plan & boundaries | Local technical approach within `owned_files` | Terra `high` |
| `expert` | `coder` | Plan, constraints, acceptance criteria | Critically evaluates the plan; `HAND_BACK` with options if a decision must change | Astra `medium` (if listed) |
| `reviewer` | `reviewer` | Requirements & check results | Independent 6-axis PR review (incl. YAGNI/reuse) | Sol 6.1 `high` |

- **When to reuse vs. start fresh:** Reuse a warm subagent for follow-up fixes or adjacent work in the **same domain/subsystem** (where it already holds module context, loaded skills, and potential server-side cache — reusing an existing `agent_id` does **not** consume new-spawn budget). Start a **fresh** subagent for unrelated or isolated areas. Keep `reviewer` independent from the author.
- **Seamless v0.3.0 migration:** Existing assignments are preserved. Running `codex-orch sync` automatically migrates legacy role names (`explorer`, `coder`, `coder_deep`, `coder_expert`, `code_reviewer`) and removes old managed `.toml` files.

---

## In Action

**1. Hard dependency gate (`PreToolUse`)** — installing new packages is blocked until justified against stdlib/project code and approved by the user (while `npm ci`, bare `npm install`, `pip install -r`, and `go mod tidy` remain allowed):

```text
> npm install lodash
[DENY] Orchestrator: adding new dependencies requires justifying why stdlib or existing project code is insufficient. Ask the user to approve with `/allow-deps`.
```

**2. Auto-injected reviewer telemetry (`SubagentStart`)** — `reviewer` receives diff stats, bloat warnings, and dependency flags automatically:

```text
[Diff Summary] Files: 3 (1 new) | Lines: +284 / -14 | Deps: package.json
[Diff Budget Warning] Large diff (+284 lines > 250). Check for over-engineering and whether existing code or stdlib suffices.
[Dependency Change] Dependency manifests modified (package.json). Verify justification against stdlib/project code and user approval.
[Task-scoped diff] Changed files: ...
```

**3. Runaway swarm guard (`SubagentStart` / `PreToolUse`)** — when `guarded_agent_prefixes` is configured (e.g. `["swarm-"]`), prevents accidental multi-wave loops:

```text
[BLOCKED] Orchestrator: guarded wave limit reached for this user prompt. Present results to the user instead of re-running.
```

---

## Install

Start Codex once to populate `$CODEX_HOME/models_cache.json`, then run the installer script from [Releases](https://github.com/CodexDLC/codex-orchestrator/releases):

```powershell
.\install.ps1
```

```sh
sh install.sh
```

Both scripts default to `CodexDLC/codex-orchestrator` (pass an explicit `OWNER/REPO` for forks), select the latest stable release, download the platform archive, and verify its SHA-256 checksum before running `install --yes`. Use `-Tag v0.3.0` (PowerShell) or `--tag v0.3.0` (shell) for a specific release, and `-CodexHome PATH` / `--codex-home PATH` to target another profile.

For manual installation, download the `windows`, `darwin`, or `linux` archive (`amd64` or `arm64`), extract it, and run `./codex-orch install` (`.\codex-orch.exe install` on Windows). In a terminal, `install` and `sync --interactive` provide arrow-key selection (`↑/↓`, `Enter`); in non-TTY mode, they fall back to text prompts (`Enter/yes = default`). Use `--models-cache PATH` to select a custom cache.

To update an existing installation (or migrate from `v0.1.x`/`v0.2.x`), run the downloaded binary's `sync --yes` command from outside `CODEX_HOME/orchestrator` on Windows.

Open **Codex Settings → Code → Hooks** (or `/hooks` in CLI), trust the registered hooks, and start a new chat. [Codex hooks documentation](https://learn.chatgpt.com/docs/hooks)

---

## Chat Directives & CLI Commands

### Chat directives

| Directive | Effect |
| --- | --- |
| `/direct` | Allow direct lead edits for the current turn only |
| `/direct-chat` or `/orch off` | Disable Orchestrator mode for this chat |
| `/orch` or `/orch on` | Enable Orchestrator mode for this chat |
| `/no-review` | Skip the review reminder for current edits |
| `/minimal <off\|lite\|full\|ultra>` | Switch minimal-diff discipline mode |
| `/allow-deps` | Allow new package installation for the current turn |
| `/allow-swarm` | Allow one guarded swarm wave for the current prompt (when `guarded_agent_prefixes` is set) |
| `/allow-more [N]` | Extend the subagent spawn budget for the current prompt |

### CLI commands

- `install [--yes] [--lang en|ru] [--force]` — installs the binary, roles, and hooks.
- `sync [--yes] [--interactive] [--lang en|ru] [--force]` — updates the binary, migrates legacy roles, and refreshes hooks.
- `models` — lists visible cached models and assigned roles.
- `doctor` — verifies the binary, `hooks.json`, roles, config, and model cache.
- `uninstall` — removes managed hooks, roles, and the binary (runtime state in `state/` is preserved).

Every command accepts `--codex-home PATH`. Model commands also accept `--models-cache PATH`.

---

## Key `orchestrator.toml` Settings

```toml
language = "en"
default_mode = "orchestrator"
allowed_root_paths = ["tasks/active/*.md", "tasks/temp-index/*.md", "TASK.md", "PLAN.md", "PLANS.md", "*.plan.md", "*.md"]
denied_root_paths = ["AGENTS.md", "SKILL.md"]
minimal_diff_mode = "full"        # off | lite | full | ultra
require_dep_approval = true
diff_warn_lines = 250
guarded_agent_prefixes = []         # optional, e.g. ["swarm-", "review-"]
max_guarded_waves_per_prompt = 1
guarded_require_user_prompt = true
max_subagents_per_prompt = 15
stop_gate_enabled = true
notify_new_models = true
```

---

## Zero-Discovery Task-Scoped Review

The `SubagentStart` hook provides `reviewer` with a bounded change context for the current task, tracking patches and Git changes across turns without requiring a commit between tasks. Sensitive-file patterns (`.env`, `*.key`, `*.pem`, `*secret*`, `*token*`, `auth.json`, `credentials*`) are excluded automatically.

## FAQ

**Does this replace Codex permissions?** No. Hooks add workflow guardrails on supported lifecycle events; Codex permissions and hook trust still apply.

**Why is my model missing?** Start Codex to refresh `models_cache.json`, then run `models` or `sync --interactive`. Use `--models-cache PATH` if needed.

**Do I need Python or Node.js?** No. The Go binary contains both the installer and hook runtime with zero external dependencies.

**Why is a Windows hook encoded?** Simple paths use a direct command. Paths with spaces use `<System32>\cmd.exe /d /v:off /c call "<exe>" hook --codex-home "<home>"`. Paths with other shell-significant characters use `EncodedCommand` with the system PowerShell executable resolved directly (not via `PATH`).

## Build and Test

Requires Go 1.26+:

```sh
go test ./...
go vet ./...
go build -o codex-orch ./cmd/codex-orch
```

Pushing a `v*` tag runs the CI matrix (`ubuntu-latest`, `macos-latest`, `windows-latest`), builds 6 platform archives (`windows`/`linux`/`darwin` × `amd64`/`arm64`), generates `SHA256SUMS`, and publishes a GitHub Release. See [LICENSE](LICENSE).
