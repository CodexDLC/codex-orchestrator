# Why we split Codex Review from the orchestrator

[Русский](workflow-pilot.ru.md)

The original design gives a lead control over planning, delegates implementation to workers and enforces review through hooks. That workflow remains available here, including its source, tests and [releases](https://github.com/CodexDLC/codex-orchestrator/releases). Keep it if you need enforced role boundaries and concurrency limits.

For routine work we now recommend [Codex Review](https://github.com/CodexDLC/codex-review). The lead implements and tests the change directly. A read-only reviewer checks the final diff when needed. The lead resolves confirmed findings and reruns the affected checks. The new tool has its own installer. Use a separate Codex profile to compare them because installing Review in the same profile migrates recognized orchestrator hooks and roles.

## What we tested

One Windows run per workflow on separate copies of [eb9b965](https://github.com/CodexDLC/codex-orchestrator/commit/eb9b96510f84d7e8a2e2949e16b075fddd9c709f). The task was to isolate review state across two repositories in one session, limit parallel workers, update role guidance and add tests. These are measurements of how agents modified the original orchestrator. They predate the standalone implementation.

All roles used GPT-6.3 Astra. Lead and reviewer used high effort, workers and researchers used medium. Totals include all roles. The orchestrated run triggered a second review. Each run passed three common external checks. Two built-in tests were skipped on Windows. The number of tests added varied by solution.

| Workflow | Uncached input | Cached input | Output | Tests passed | Repeat stop | Interrupt |
|---|---:|---:|---:|---:|---|---|
| Direct + review | 121,633 | 5,000,008 | 16,334 | 68 | Pass | Fail |
| /orch + worker + review | 207,228 | 7,275,321 | 20,242 | 67 | Pass | Fail |
| Research via text + direct + review | 176,745 | 5,657,236 | 24,148 | 72 | Pass | Fail |
| Research via Context Mode + direct + review | 167,133 | 5,238,774 | 19,816 | 69 | Fail | Fail |

The last two columns are additional synthetic checks on the final candidate patches. Repeat stop checks whether a duplicate review completion for A could credit fresh edits in B. Interrupt checks whether the worker slot stays occupied until the stop event. All four candidates released it early. These tests describe the pilot patches only. Run `go test ./...` for the maintained suite in this repository.

## What we learned

Direct work with review used 41% less uncached input than orchestration on this task. The result includes different numbers of reviews. A single run per workflow cannot establish a typical saving, a subscription charge or equal quality.

When a separate researcher is useful, we recommend trying [Context Mode](https://github.com/mksglu/context-mode) for large outputs that several agents need to query. In this pilot the researcher indexed three summaries in a shared worktree scope using version 2.2.23. The lead and reviewer retrieved them by source. That run used 5% less uncached input than the text handoff, still more than direct work, and missed the repeat-stop case. Keep short handoffs in the conversation. Verify critical claims against source and tests.
