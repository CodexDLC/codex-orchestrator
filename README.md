# codex-orchestrator

Plan, delegate and review Codex work with lifecycle hooks. One Go executable installs the agent roles and runs the hooks for Codex Desktop, CLI and IDE.

[Русская версия](README.ru.md) · [Changes in v0.3.0](CHANGELOG.md#v030)

| Problem | Orchestrator response |
| --- | --- |
| The lead starts editing application code instead of delegating | The hook allows configured Markdown/plan paths (`*.md`, excluding `AGENTS.md`/`SKILL.md`) and blocks source edits |
| A read-only researcher or reviewer tries to edit files | The hook checks their patch and shell tool calls |
| The lead is interrupted while workers are active | The interrupt is recorded for active workers' next tool call |
| Code changes reach the end of a turn without review | The Stop hook compares real file snapshots (ignoring Markdown-only edits) and requests `reviewer` |
| The reviewer has to discover changes in a dirty working tree | The reviewer receives a bounded diff with `[Diff Summary]` and bloat/dependency warnings |
| Agents over-engineer or install unapproved packages | Minimal-diff discipline (`minimal_diff_mode`) + hard `/allow-deps` gate on new package installs |
| Runaway EGM/subagent loops burn quota | Per-prompt EGM wave (`1`) and subagent (`15`) budgets; warm-agent reuse saves context |
| Model names change | Roles live in `orchestrator.toml` and the model cache is checked for changes |

```text
[Plan] --> [Delegate] --> [Review] --> [Accept]
```

## Install

Start Codex once to populate `$CODEX_HOME/models_cache.json`. Download the installer script from the project's [Releases](https://github.com/CodexDLC/codex-orchestrator/releases) page and run it:

```powershell
.\install.ps1
```

```sh
sh install.sh
```

Both scripts default to `CodexDLC/codex-orchestrator` (you can pass an explicit `OWNER/REPO` for forks), select the latest stable release, download its platform archive and verify its SHA-256 checksum before running `install --yes`. Choose a specific release with `-Tag v0.2.1` in PowerShell or `--tag v0.2.1` in shell. Pass `-CodexHome PATH` or `--codex-home PATH` to select a profile.

For a manual installation, download the `windows`, `darwin` or `linux` archive for `amd64` or `arm64` from Releases, extract it, and run `./codex-orch install` (`.\codex-orch.exe install` on Windows). In a terminal, `install` and `sync --interactive` offer arrow-key selection (↑/↓, Enter) for language, model and reasoning effort. With redirected or non-TTY input, they use text prompts with `Enter/yes = default` hints. `install --yes` chooses supported assignments from the cache. Use `--models-cache PATH` to choose another cache.

To migrate the Python prototype or update an existing installation, run the downloaded binary's `sync --yes` command. On Windows run it from outside the installed `CODEX_HOME/orchestrator` folder. This preserves current role assignments and replaces recognized managed hook registrations.

Open Codex Settings → Code → Hooks, or `/hooks` in the CLI, trust the registered hooks and start a new chat. [Codex hooks documentation](https://learn.chatgpt.com/docs/hooks)

## Implementation roles

The lead always provides a goal, plan, `owned_files`, checks, and acceptance criteria. Give `executor` concrete steps, `specialist` local technical choices, and `expert` room to critically evaluate the plan and propose alternatives via `HAND_BACK` if an agreed decision must change. `researcher` is strictly read-only, and `reviewer` inspects the task-scoped diff independently across six axes (including YAGNI / minimal-diff reuse).

Reuse a warm subagent for follow-up fixes or adjacent work in the same domain/subsystem (where it already holds context, skills, and cache); start a fresh subagent for unrelated or isolated areas. Keep `reviewer` independent from the author.

With the matching models available, a fresh profile recommends Luna XHigh for `executor`, Terra High for `specialist`, Luna Medium for `researcher` and Sol 6.1 High for `reviewer`. Installation and sync add a missing `expert` only when the cache lists `gpt-6.3-astra` with `medium`. Existing assignments are preserved and legacy role names (`explorer`, `coder`, `coder_deep`, `coder_expert`, `code_reviewer`) are migrated automatically during `sync`. An unmanaged `expert.toml` blocks registration unless you explicitly permit overwriting it. Start a new Codex session to load updated agent definitions.

## Commands

- `install [--yes] [--lang en|ru] [--force]` installs the binary and configuration.
- `sync [--yes] [--interactive] [--lang en|ru] [--force]` updates the binary, roles and hook registrations.
- `models` shows visible cached models and assigned roles.
- `doctor` checks the binary, hooks, roles, configuration and model cache.
- `uninstall` removes managed hooks, roles and the binary.

Every command accepts `--codex-home PATH`. The model-related commands also accept `--models-cache PATH`. The `--force` flag permits overwriting a regular agent file with a matching role name. Runtime session state remains after uninstall.

The configured lead model patterns enable Orchestrator automatically. Worker model patterns use direct mode. Chat directives: `/direct` (direct edits for one turn), `/direct-chat` or `/orch off` (disable for chat), `/orch` or `/orch on` (enable), `/no-review` (skip current review reminder), `/minimal <off|lite|full|ultra>` (minimal-diff mode), `/allow-deps` (allow new package installs for this turn), `/allow-egm` (allow one EGM wave), and `/allow-more [N]` (extend subagent budget).

## Zero-Discovery Task-Scoped Review

The `SubagentStart` hook provides a reviewer with a bounded change context for the current task. It tracks patches and Git changes across turns without requiring a commit between tasks. Paths matching sensitive-file rules are excluded. Reviewers still need to assess the supplied requirements and verification results. Git is required for Git-based change context.

## FAQ

**Does this replace Codex permissions?** Hooks add workflow checks on supported lifecycle events. Codex permissions and hook trust still apply.

**Why is my model missing?** Start Codex to refresh its model cache, then run `models` or `sync --interactive`. Select an alternate cache with `--models-cache PATH` when needed.

**Do I need Python?** No. The Go executable contains both the installer and the hook runtime with no external runtime dependencies.

**Why is a Windows hook encoded?** Simple paths use a direct command. Paths containing spaces use the readable `<System32>\cmd.exe /d /v:off /c call "<exe>" hook --codex-home "<home>"` command. Paths containing other shell-significant characters use `EncodedCommand` with the system PowerShell executable. The system shell paths are resolved directly, not through `PATH`.

## Build and test

Go 1.26 is needed to build from source.

```sh
go test ./...
go vet ./...
go build -o codex-orch ./cmd/codex-orch
```

Pushing a `v*` tag runs the tests and builds six platform archives. After those jobs succeed, the workflow creates a draft GitHub Release, uploads the archives, scripts and `SHA256SUMS`, then publishes the release. A rerun stops if the release already exists. Inspect an incomplete draft before retrying. See [LICENSE](LICENSE).
