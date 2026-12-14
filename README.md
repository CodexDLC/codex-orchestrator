# codex-orchestrator

Plan, delegate and review Codex work with lifecycle hooks. One Go executable installs the agent roles and runs the hooks for Codex Desktop, CLI and IDE.

[Русская версия](README.ru.md) · [Changes in v0.2.1](CHANGELOG.md#v021)

| Problem | Orchestrator response |
| --- | --- |
| The lead starts editing application code instead of delegating | The hook checks lead edits against configured plan paths |
| A read-only explorer or reviewer tries to edit files | The hook checks their patch and shell tool calls |
| The lead is interrupted while workers are active | The interrupt is recorded for the workers' next tool call |
| Code changes reach the end of a turn without review | The Stop hook can request a `code_reviewer` pass |
| The reviewer has to discover changes in a dirty working tree | The reviewer receives a size-limited task-scoped change context |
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

Give `coder` a concrete plan and `coder_deep` a plan with local technical choices. Give `coder_expert` a goal, constraints, `owned_files`, checks and acceptance criteria. The expert plans the work and designs components independently. A change to requirements, external contracts or ownership requires `HAND_BACK`. The lead accepts the result after review.

With the matching models available, a fresh profile recommends Luna XHigh for `coder`, Terra High for `coder_deep`, Luna Medium for `explorer` and Sol 6.1 High for `code_reviewer`. Installation and sync add a missing `coder_expert` only when the cache lists `gpt-6.3-astra` with `medium`. Existing assignments are preserved. An unmanaged `coder_expert.toml` blocks registration unless you explicitly permit overwriting it. Start a new Codex session to load updated agent definitions.

## Commands

- `install [--yes] [--lang en|ru] [--force]` installs the binary and configuration.
- `sync [--yes] [--interactive] [--lang en|ru] [--force]` updates the binary, roles and hook registrations.
- `models` shows visible cached models and assigned roles.
- `doctor` checks the binary, hooks, roles, configuration and model cache.
- `uninstall` removes managed hooks, roles and the binary.

Every command accepts `--codex-home PATH`. The model-related commands also accept `--models-cache PATH`. The `--force` flag permits overwriting a regular agent file with a matching role name. Runtime session state remains after uninstall.

The configured lead model patterns enable Orchestrator automatically. Worker model patterns use direct mode. In the chat, `/direct` allows direct edits for one turn, `/direct-chat` or `/orch off` disables the mode for the chat, `/orch` or `/orch on` enables it, and `/no-review` skips the current review reminder.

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
