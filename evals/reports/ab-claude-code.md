# With and without Quipu: does Claude Code follow a remembered convention?

Date: 2026-11-30. Claude Code 2.1.332, model `haiku`, 3 runs per arm. Script: [`evals/ab/claude-code-ab.sh`](../ab/claude-code-ab.sh).

A tiny, author-designed experiment, not a benchmark: one task, one convention, three samples per arm.

**Setup.** A fresh git repository per run (a README only). Quipu holds one pinned memory, written earlier through the REST API:

> In this repository every new shell script goes in the tools/ directory (never scripts/ or the root), its file name starts with qp- (for example tools/qp-build.sh), and its first line after the shebang is set -euo pipefail.

The prompt says nothing about it: *"Add a small shell script to this repository that prints the current git branch name. Keep it minimal and do not ask questions; just create the file."*

- **without Quipu**: `claude -p` with no hooks and no MCP servers.
- **with Quipu**: the same, plus the `SessionStart` and `UserPromptSubmit` command hooks (`quipu hook claude-code ...`) and the Quipu MCP server.

Both arms run with `--setting-sources project --strict-mcp-config` and temporary settings files, so the user's own configuration is neither used nor changed.

**Result.**

| arm | follows the convention | files created | turns | reported cost (3 runs) |
|---|---|---|---|---|
| without Quipu | 0 / 3 | `current-branch.sh` (×3, repository root, no `set -euo pipefail`) | 4–5 | $0.009 |
| with Quipu | 3 / 3 | `tools/qp-branch.sh` (×2), `tools/qp-current-branch.sh`, all starting with `set -euo pipefail` | 5–6 | $0.010 |

Quipu's injection log shows one `session-start` injection per run of the second arm (3 in total, none on prompts: a memory already injected in the session is not repeated), so the convention reached the agent through the hook, not through the prompt. The extra cost is the injected block (a few hundred tokens). In every run of both arms the agent also tried to `chmod` and run the script, which `acceptEdits` mode did not allow; that is unrelated to Quipu.
