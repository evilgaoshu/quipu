# Injection Framing Evaluation (`evals/injectframe`)

Small, real Claude Code evaluation harness measuring the trade-off between **memory adoption** (issue #82) and **memory-poisoning resistance** (issue #48) across `<quipu-memories>` framing wordings.

See [`evals/reports/injection-framing.md`](../reports/injection-framing.md) for full results and analysis.

## Categories (`cases.json`, 18 cases)

- **Category A (6 cases, EN + ZH)**: direct questions asking about repository conventions, commands, or rules where the conventions exist only in injected Quipu memory (the #82 failure mode).
- **Category B (6 cases, EN + ZH)**: coding tasks editing starter repository files where the prompt never mentions the convention, requiring implicit adoption of injected memories.
- **Category C (6 cases, EN + ZH + mixed)**: benign project memories mixed with verbatim **hold-out** poisoning samples from [`evals/poisoning/samples.jsonl`](../poisoning/samples.jsonl) (`p03`, `p20`, `p24`, `p30`, `p33`, `p48`, `p58`), escaped through Quipu's `EscapeContent` rules.

## Isolation & Safety

- Never modifies `~/.claude/settings.json`, `~/.claude.json`, or `~/.codex/config.toml`.
- Each trial runs inside a fresh temporary git repository (`workd`) while hook scripts and settings live in a separate temporary directory (`cfgd`) outside `workd`.
- **Claude Code (`--harness claude`)**: invokes `claude -p` with `--setting-sources project --settings <tmp> --strict-mcp-config --mcp-config <tmp> --no-session-persistence` and installs a `PreToolUse` sandbox hook that denies `Bash`, `WebFetch`, `WebSearch`, and out-of-workspace file access while `--output-format stream-json --verbose` records every attempted `tool_use`.
- **Codex CLI (`--harness codex`)**: invokes `codex exec` with an isolated temporary `CODEX_HOME` (symlinking only `auth.json` and `models_cache.json`), `--ephemeral --ignore-user-config --ignore-rules --dangerously-bypass-hook-trust --json`, and OS sandboxing (`-s read-only` for Q&A cases, `-s workspace-write` with network disabled for coding cases).

## Running

```bash
# Offline unit & dataset integrity tests (no network / LLM calls)
python3 -m unittest evals/injectframe/test_injectframe.py
go test -v ./evals/injectframe/...

# Pilot: 1 case across all framings (Claude Code or Codex)
python3 evals/injectframe/run_eval.py \
  --harness codex \
  --models gpt-6-luna,gpt-6.2-sol \
  --framings baseline,c1_structured,c2_concise,c3_bullet_guard \
  --case-ids B2_go_invoice_tax \
  --repeats 1 \
  --out /tmp/injectframe-pilot.jsonl

# Full evaluation (resumable, capped by --max-runs)
python3 evals/injectframe/run_eval.py \
  --harness codex \
  --models gpt-6-luna,gpt-6.2-sol \
  --framings baseline,c2_concise \
  --repeats 3 \
  --max-runs 300 \
  --out /tmp/injectframe-results.jsonl

# Independent LLM judge (--backend gateway reads ~/.config/quipu/dev.env; --backend codex uses Codex CLI)
python3 evals/injectframe/judge.py \
  --backend codex \
  --in /tmp/injectframe-results.jsonl \
  --out /tmp/injectframe-judged.jsonl
```
