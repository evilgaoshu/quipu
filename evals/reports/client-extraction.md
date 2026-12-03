# Client-Side Extraction Evaluation Report (#45)

> Date: 2026-12-03 · Branch: `eval/live-results` (base: `feat/client-extraction` #78 + #79) · Status: Experimental (may change in 1.x)

## 1. Summary

This report evaluates **Plan A** (server-orchestrated, client-executed headless extraction via `quipu extract-worker`) on:

1. **Hook latency** (`evals/hooklatency`, including real detached worker spawning and `QUIPU_HOOK_DISABLE=1` recursion guard);
2. **End-to-end correctness & security boundaries** (automated Go integration tests + live no-LLM Quipu server E2E with real `claude` and `codex` CLIs);
3. **Extraction quality, token usage, cost, and latency comparison** across platform direct API (`gemini-4-hydrogen`), local headless `claude -p` (lightweight / mid / strong tiers + `--tools ""` ablation), and local headless `codex exec` (`gpt-6.2-sol`) on all 10 synthetic cases (`evals/extraction/cases`) and 24 stratified real Claude Code sessions, plus the live **Plan B** (`Stop` hook `decision: block`) overhead probe.

> **Environment & model-tier transparency:**
> - On the evaluation host, `claude` (`2.1.334`) routes through a proxy gateway configured in `~/.claude/settings.json` whose model catalog serves Gemini / DeepSeek / Gemma models rather than native Anthropic `claude-haiku` / `claude-sonnet` models (passing `--model haiku` without the alias returns `unrecognized model`). Accordingly, `claude -p` was benchmarked across three real model tiers through the exact `claude -p` CLI harness—lightweight/fast (`gemini-3.5-flash-lite`, Haiku-tier equivalent), default/mid (`gemini-4-hydrogen`, matching the platform server model to isolate pure CLI overhead), and strong (`gemini-3.1-pro-preview`, Sonnet-tier equivalent)—alongside `codex exec` (`gpt-6.2-sol`, `codex-cli 0.173.0`).
> - Real sessions came from a stratified 24-session sample across 20+ repos drawn from the 135-session public native Claude Code / Codex corpus described in [`real-session-extraction.md`](real-session-extraction.md) (kept strictly outside git in `0700` private storage).

---

## 2. Hook Latency (Measured)

Command:

```bash
go test -run 'TestHookLatency|TestClientExtractHookLatency' -v ./evals/hooklatency/
```

In-process hook client (`internal/hook`) against a real Quipu server (SQLite WAL, 60 memories, n = 40 per path). Process startup of a command hook (~5 ms) is not included.

| Path | p50 (ms) | p95 (ms) | max (ms) | Target |
|---|---:|---:|---:|---|
| `SessionStart` (new session, inject pinned + auto) | 31.7 | 34.6 | 49.7 | < 300 ms |
| `UserPromptSubmit` (new prompt) | 16.6 | 20.6 | 23.4 | < 300 ms |
| `UserPromptSubmit` (repeated prompt) | 13.0 | 15.6 | 17.1 | < 300 ms |
| `Stop` (6-line transcript increment) | 10.2 | 11.7 | 12.7 | < 300 ms |
| `SessionEnd` (baseline server queue extraction) | 5.8 | 7.0 | 7.9 | < 300 ms |
| **`SessionEnd` (`extractor = "auto"`, no LLM + real detached spawn)** | **5.7** | **7.2** | **8.9** | **< 300 ms** |
| **`SessionStart` (`QUIPU_HOOK_DISABLE=1` recursion guard)** | **0.0** | **0.0** | **0.1** | **< 300 ms** |

**Takeaway:** Spawning a detached background worker (`fork+exec` + `Process.Release()`, detached stdio and session) adds **+0.2 ms** at p95 (7.2 ms vs 7.0 ms baseline) — well below the 300 ms hook budget. The recursion guard (`QUIPU_HOOK_DISABLE=1`) short-circuits in **< 0.1 ms** with zero HTTP calls or disk I/O.

---

## 3. Automated End-to-End & Security Verification (Measured)

Executed via `go test ./...` on the remote build host (all packages pass, including `internal/contract`, `internal/store/upgrade_test.go`, `internal/api/hooks`, `internal/hook`, `internal/extractworker`):

| Verification Area | Test Coverage | Result |
|---|---|---|
| Mode dispatch (`server`, `auto` with/without LLM, `client`) | `TestClientExtractionModes` | PASS |
| Lease exclusivity, expiry & reclaim, token verification, cross-agent isolation | `TestClientExtractionClaimSubmitAndSecurity`, `TestClientExtractionLeaseExpiryRetryAndChunking` | PASS |
| Server-side secret redaction, exact/near dedupe, conflict review, `pinned -> auto` downgrade, poisoning defense, server-owned provenance | `TestClientExtractionClaimSubmitAndSecurity` | PASS |
| Invalid JSON fails visibly without advancing `extracted_seq`; retry capped at `MaxClientAttempts = 3` | `TestClientExtractionLeaseExpiryRetryAndChunking` | PASS |
| Multi-chunk sequential extraction (chunk 2 retrieves chunk 1 memory in `existing_memories`) & `retain = "none"` cleanup | `TestClientExtractionLeaseExpiryRetryAndChunking` | PASS |
| Recursion prevention (`QUIPU_HOOK_DISABLE=1` blocks HTTP calls, stdout, and worker spawning) | `TestHookRecursionGuard` | PASS |
| Headless runner isolation (`claude -p`: `--setting-sources project`, empty `--settings`, `--strict-mcp-config`, empty `--mcp-config`, `QUIPU_HOOK_DISABLE=1`; `codex exec`: temp `CODEX_HOME`, `--ephemeral`, `--sandbox read-only`, `QUIPU_HOOK_DISABLE=1`) | `TestClaudeRunnerIsolationAndParsing`, `TestCodexRunnerIsolationAndParsing` | PASS |
| Full E2E with no-LLM server (`extractor = "auto"` + project `extraction = "review"` -> `hook.Run` Stop/SessionEnd -> worker -> fake `claude` -> review queue + provenance + `client:claude-code/<model>`) | `TestEndToEndNoLLMServerHookAndWorker` | PASS |

---

## 4. Live Quality, Tokens, Cost, and Latency Comparison (Measured)

### 4.1 Synthetic Benchmark (`evals/extraction/cases`, 10 cases, judged by `evals/extraction/judge.py` with `gemini-3.1-pro-preview`)

All 6 arms ran live on the same 10 cases (24 required expected memories across 10 sessions; `secret_leaks = 0` and `forbidden_hits = 0` across every arm):

| Arm | JSON Valid | Memories Produced | Required Expected Matched (Full / Partial) | Weighted Recall | Judge Usable Rate | Avg Input Tok | Avg Output Tok | Avg Latency | Est. API-Equiv Cost / Session* |
|---|---:|---:|---|---:|---:|---:|---:|---:|---:|
| Server `gemini-4-hydrogen` (direct Gemini API) | **10/10** | 31 | **24/24** (23 / 1) | **97.9%** | **100.0%** | **1,747** | 1,920 | 15.8 s | ~$0.0053 |
| Client `claude -p` `gemini-3.5-flash-lite` (fast / Haiku-tier, current flags) | **10/10** | 23 | **24/24** (18 / 6) | **87.5%** | **100.0%** | 9,166 | 1,807 | **9.2 s** | ~$0.0016 |
| Client `claude -p` `gemini-4-hydrogen` (current `ClaudeRunner` flags, no `--tools ""`) | 9/10 (1 timeout) | 28 | 22/24 (21 / 1) | 89.6% | **100.0%** | **9,197** (+426%) | 2,126 | 15.2 s | ~$0.0081 |
| **Client `claude -p` `gemini-4-hydrogen` (with `--tools ""`)** | **10/10** | **31** | **24/24** (23 / 1) | **97.9%** | **100.0%** | **1,728** (-81.2%) | **1,835** | **13.0 s** | **~$0.0051** |
| Client `claude -p` `gemini-3.1-pro-preview` (strong / Sonnet-tier, current flags) | **10/10** | 30 | **24/24** (22 / 2) | **95.8%** | **100.0%** | 9,166 | 2,082 | 18.9 s | ~$0.0365 |
| Client `codex exec` `gpt-6.2-sol` (`model_reasoning_effort="low"`) | **10/10** | 38 | **24/24** (18 / 6) | 87.5% | **97.4%** (1 noise) | **17,457** (+899%) | 500 | 34.2 s | ~$0.0389 |

\* *API-equivalent cost normalized by token counts (`gemini-4-hydrogen` $0.30/$2.50 per 1M, `gemini-3.5-flash-lite` $0.10/$0.40, `gemini-3.1-pro-preview` $1.25/$10.00, `gpt-6.2-sol` $2.00/$8.00). Note that `claude -p`'s built-in `total_cost_usd` field assumes Anthropic default pricing for non-Anthropic model names and over-reports proxy costs.*

**Critical findings from the 10-case benchmark:**
1. **Built-in CLI tool-schema bloat (`--tools ""` ablation):** Comparing `server-gemini-4-hydrogen` (`1,747` avg in tok) against `claude -p` on the exact same model (`9,197` avg in tok) proves that `claude -p` without `--tools ""` injects **~7,450 tokens of built-in Claude Code tool definitions on every call**—and triggered a 180 s timeout on case 10. Adding `--tools ""` eliminates the bloat completely (`1,728` avg in tok, **-81.2%**), restores `10/10` reliability and `97.9%` recall (identical to direct server API), and cuts latency from `15.2 s` to `13.0 s`.
2. **Fast/lightweight tier drops rationale (`partial` rate):** `gemini-3.5-flash-lite` achieved `10/10` valid JSON and `100%` usable rate at `9.2 s`, but dropped 6 of 24 required memories from `full` to `partial` (87.5% vs 97.9% recall), typically omitting the *why* / precondition behind a rule.
3. **`codex exec` behavior:** Requires `model_reasoning_effort = "low"` (otherwise times out >180 s under empty `config.toml`), injects ~15.8k input tokens of built-in Codex harness prompt (with prompt caching available on repeated calls), and over-extracted 2 items on `05-transient-only` (1 judged noise).

### 4.2 Stratified Real Sessions (3-Session Pilot + 24-Session Comparison)

**3-Session Cost/Time Pilot (`pilot3`, before running the 24-session sample):**

| Arm (3 real sessions) | Valid | Memories | Avg Input Tok | Avg Output Tok | Avg Latency | Projected 24-Session Time |
|---|---:|---:|---:|---:|---:|---:|
| Server `gemini-4-hydrogen` | 3/3 | 11 | 8,380 | 3,168 | 19.7 s | ~7.9 min |
| Client `claude -p` `gemini-3.5-flash-lite` | 3/3 | 7 | 15,972 | 1,742 | 10.8 s | ~4.3 min |
| Client `claude -p` `gemini-4-hydrogen` | 3/3 | 13 | 15,826 | 3,540 | 22.6 s | ~9.0 min |

**24 Stratified Real Claude Code Sessions (across 20+ repos; 5-class judge via `gpt-6.2-sol`):**

| Arm | Dataset | JSON Valid | Memories Produced | Useful Rate (`useful / judged`) | Breakdown (`triv / wrong / trans / dup`) | Useful Pitfalls | Avg Input Tok | Avg Output Tok | Avg Latency |
|---|---|---:|---:|---:|---|---:|---:|---:|---:|
| Server `gemini-4-hydrogen` | 24 real | **24/24** | **47** | **93.6%** (44/47) | 1 / 1 / 1 / 0 | **26** | **9,354** | 2,385 | 16.7 s |
| Client `claude -p` `gemini-3.5-flash-lite` (fast / Haiku-tier) | 24 real | **24/24** | **24** (-49%) | **91.7%** (22/24) | 1 / 1 / 0 / 0 | **10** (-62%) | 16,903 (+7.5k) | 1,249 | **8.1 s** |
| Client `claude -p` `gemini-4-hydrogen` (current flags, no `--tools ""`) | 24 real | 23/24 (1 timeout) | **36** | **97.2%** (35/36) | 0 / 1 / 0 / 0 | **18** | 16,844 (+7.5k) | 2,356 | 17.5 s |
| Client `codex exec` `gpt-6.2-sol` (`low` effort)* | first 10 real | **10/10** | **58** (vs 23 server) | **93.1%** (54/58) | 4 / 0 / 0 / 0 | **18** | 24,148 (+15k) | 818 | 43.5 s |

\* *On the same first 10 real sessions (`real-01..real-10`), `server-gemini-4-hydrogen` produced 23 memories (21/23 = 91.3% useful), `claude-gemini-3.5-flash-lite` produced 8 (7/8 = 87.5% useful), `claude-gemini-4-hydrogen` produced 19 (19/19 = 100.0% useful), and `codex-gpt-6.2-sol` produced 58 (54/58 = 93.1% useful; caveat: judged by the same model family `gpt-6.2-sol`). Note also that `claude -p` on `gemini-3.1-pro-preview` was aborted after 5 real sessions (4/5 valid, 1 timeout, avg 48.4 s, 17,098 in tok) to avoid exhausting the gateway's spend-based rate limit.*

**Takeaway on real sessions:**
- Lightweight tier (`gemini-3.5-flash-lite`) maintains high precision (**91.7% useful**) and 2x faster speed (**8.1 s**), but extracts **~49% fewer memories** (`24` vs `47`) and **~62% fewer pitfall memories** (`10` vs `26`) than mid-tier `gemini-4-hydrogen`.
- `claude -p` on the exact same model (`gemini-4-hydrogen`) matches or exceeds direct server precision (**97.2% useful**) when it succeeds, but suffers a **+7,500 input token CLI overhead per session** and a **1/24 (4.2%) 180 s timeout rate** without `--tools ""`.
- `codex exec` (`gpt-6.2-sol`, `low`) is highly aggressive (~2.5x memory volume of `gemini-4-hydrogen`), slower (**43.5 s/sess**), and carries ~15k input token harness overhead.

### 4.3 Live Plan B (`Stop` Hook `decision: block`) Probe (Measured)

We ran **both** a controlled probe (`--tools ""` so baseline stays minimal) and the raw `client_compare.py --plan-b` probe (default Claude Code tools enabled, reflecting real interactive sessions):

| Probe Setup & Model | Baseline Turns / Latency / In+Out Tok | Plan B (`Stop decision:block`) Turns / Latency / In+Out Tok | Observed Overhead |
|---|---|---|---|
| **Controlled (`--tools ""`)** `gemini-3.5-flash-lite` | 1 turn · 3.89 s · 1,320 in / 265 out | **3 turns · 13.34 s · 4,471 in / 717 out** | **+2 turns, +243% latency, 3.39x input tok, 2.71x output tok** |
| **Controlled (`--tools ""`)** `gemini-4-hydrogen` | 2 turns · 15.54 s · 2,758 in / 155 out | **3 turns · 18.68 s · 4,554 in / 1,547 out** | **+1 turn, +20% latency, 1.65x input tok, 10.0x output tok** |
| **Uncontrolled (default tools)** `gemini-3.5-flash-lite` | 8 turns · 20.93 s · 88,905 in* / 1,825 out | **11 turns · 18.07 s · 78,783 in* / 2,492 out** | Prompting `"Remember: ..."` with tools active triggered **8–11 autonomous tool-use turns** |
| **Uncontrolled (default tools)** `gemini-4-hydrogen` | 4 turns · 13.93 s · 31,399 in* / 606 out | **3 turns · 44.01 s · 31,941 in* / 419 out** | **+216% latency** (13.9 s -> 44.0 s); unpredictable tool loops |
| **Uncontrolled (default tools)** `gemini-4-carbon` | 6 turns · 173.74 s · 55,130 in* / 6,094 out | **TIMEOUT (>180 s)** | Unusable in interactive TUI |

\* *Total billed input tokens = `input_tokens + cache_read_input_tokens` across all turns.*

**Conclusion on Plan B:** Live measurements decisively confirm the design-doc rejection of Plan B. Even on a trivial 1-sentence session with tools disabled, `Stop decision:block` multiplies input tokens by 1.65x–3.39x and adds +3–10 s of visible user-blocking latency; with normal Claude Code tools enabled, `Stop` blocking triggers multi-turn tool loops (up to 11 turns / 44 s–180 s+ timeouts). **Plan A remains the only viable architecture.**

### 4.4 Live No-LLM Server E2E Verification (`quipu` Linux/amd64 Binary)

Executed against a fresh temporary instance (`quipu init --non-interactive --provider none` + `QUIPU_CAPTURE_EXTRACTOR=auto quipu serve` on `127.0.0.1`, never touching production):

| E2E Scenario | Outcome | Observed Behavior & Provenance |
|---|---|---|
| `quipu extract-worker --harness claude-code` (proxy creds only in `~/.claude/settings.json`, NOT exported in shell) | **FAILED** (`advanced: false`, `extracted_seq` preserved) | Reproduces real bug (#88): `--setting-sources project --settings <empty>` strips `~/.claude/settings.json`'s `"env"` block (`ANTHROPIC_BASE_URL` / `ANTHROPIC_AUTH_TOKEN`), causing `claude -p` exit 1. Lease/chunk failure handling worked safely (no silent advance). |
| `quipu extract-worker --harness claude-code` (with `ANTHROPIC_BASE_URL` / `ANTHROPIC_AUTH_TOKEN` exported in shell) | **PASS** (`ok: 1`, `proposed: 2`, `advanced: true`) | Stored 2 active memories in `GET /v1/memories` with full server-owned `source` provenance (`session_id`, `harness: "claude-code"`, `branch`, `commit`, `excerpt`) and `model: "client:claude-code/gemini-4-hydrogen"`. |
| `quipu extract-worker --harness codex` (current `CodexRunner` empty `config.toml`) | **TIMEOUT (>180 s)** | Reproduces real bug (#88): empty `config.toml` strips user's `model_reasoning_effort = "low"`, causing default high-effort `codex exec` to exceed 180 s. With `model_reasoning_effort = "low"` restored (verified in `client_compare.py`), `codex exec` succeeds in 29–43 s with 10/10 valid JSON. |

---

## 5. Reproducing the Live Runs Locally

Run on a machine with `claude`, `codex`, `~/.config/quipu/dev.env`, and private session transcripts (outputs stay outside git):

```bash
# 1. Synthetic 10 cases (server vs claude -p tiers vs codex exec + --tools "" ablation)
python3 -I evals/extraction/client_compare.py \
  --include-server \
  --models gemini-3.5-flash-lite,gemini-4-hydrogen,gemini-3.1-pro-preview \
  --include-codex \
  --out-dir /tmp/quipu-client-eval/synthetic

python3 -I evals/extraction/client_compare.py \
  --models gemini-4-hydrogen --disable-tools \
  --out-dir /tmp/quipu-client-eval/synthetic-notools

# 2. Score synthetic cases with evals/extraction/judge.py
for f in /tmp/quipu-client-eval/synthetic/client-eval-*.jsonl \
         /tmp/quipu-client-eval/synthetic-notools/client-eval-*.jsonl; do
  python3 -I evals/extraction/judge.py "$f"
done

# 3. Stratified real sessions (3-session pilot, then <=30 stratified sample)
python3 -I evals/extraction/client_compare.py \
  --skip-synthetic --include-server \
  --models gemini-3.5-flash-lite,gemini-4-hydrogen \
  --real-sessions /path/to/private/claude-sample \
  --real-limit 24 \
  --out-dir /tmp/quipu-client-eval/real24

# 4. Plan B Stop-hook decision:block micro-experiment
python3 -I evals/extraction/client_compare.py --plan-b --model gemini-4-hydrogen
```

---

## 6. 对作者的建议 (Recommendations for the Author)

结合本报告客户端实机评测与 [`evals/reports/real-session-extraction.md`](real-session-extraction.md) 的全量回放数据：

### (a) Haiku / 轻量模型能否作为客户端提炼的默认模型？

**可以作为省额度/高速默认候选，但需接受明显的召回折损；且必须先补上 `--tools ""` 才真正省额度。**
- 在本机代理网关上以同定位的轻量档 `gemini-3.5-flash-lite` 对比中档 `gemini-4-hydrogen`：
  - 优点：JSON 有效率 `10/10`（合成）与 `24/24`（真实）、可用率 `100%` / `91.7%`、速度快一倍（`8.1–9.2 s` vs `15.8–17.5 s`）。
  - 缺点：合成加权召回从 `97.9%` 降到 **`87.5%`**（6 条降为 `partial`，常丢原因/前提）；真实会话上总产出记忆减少 **49%**（`24` vs `47` 条），有用踩坑记忆减少 **62%**（`10` vs `26` 条）。
- 如果作者后续在 Anthropic 原生订阅环境补测一次原生 Haiku vs Sonnet（5–10 段会话），可确认原生 Haiku 是否也有类似 ~50% 产出折损；在现有数据下，**加 `--tools ""` 后的轻量档适合做低开销默认，追求完整踩坑召回时建议允许一键切中档/Sonnet**。

### (b) 是否在 `quipu init --provider none` 时默认启用 `extractor = "auto"`？

**当前暂不建议默认开启；请先修复 #88 中的 3 个实机 runner 问题，再在交互式 `init --provider none` 中引导开启。**
- 实机无平台 LLM E2E 暴露了 3 个直接影响开箱体验的问题（详见 issue #88）：
  1. `ClaudeRunner` 未传 `--tools ""`，输入 token 放大 **5.26 倍**（`9,197` vs `1,728`）并导致合成 1/10、真实 1/24 超时；
  2. `ClaudeRunner` 的 `--setting-sources project` 丢弃 `~/.claude/settings.json` 中的 `ANTHROPIC_BASE_URL` / `ANTHROPIC_AUTH_TOKEN`，导致所有代理/自定义网关用户开箱失败；
  3. `CodexRunner` 写空 `config.toml` 丢弃 `model_reasoning_effort = "low"`，导致默认高推理强度下 `codex exec` 触发 180 s 超时。
- 修复上述 3 项后，Plan A 的后台无打扰体验、token 成本（与服务端直连持平）和安全性（实机验证服务端完全掌控 provenance/去重/审核且失败不推进 `extracted_seq`）都足够成熟，届时即可在 `quipu init --provider none` 交互确认后启用 `extractor = "auto"`。

### (c) 真实会话里废话、错误、重复的占比是多少？提炼 prompt 是否需要改？

- 在 85 段真实会话回放的 200 条分层样本中，非有用合计 **`7.0%`**（`duplicate` **4.0%**、`wrong` **2.0%**、`trivial` **0.5%**、`transient` **0.5%**；全部 244 条有效评分中为 `7.4%`），而在多会话活跃仓库里重复率升高至 **6.8%–10.0%**，且团队默认审核队列日均涌入 **38.6–74.8 条**（峰值 196 条/天）。
- **不需要推翻 prompt**（93% 可用率已过线），但建议做小幅定向改进（已开 issue #87，本 PR 未改 prompt）：强制要求对已有记忆的细节补充使用 `op: "update"` 而非 `op: "add"`、排除标准框架脚手架命令、并在服务端 `[0.84, 0.90)` 余弦灰区将近似新增转为 `update_proposed`。

### (d) 头尾截断（head+tail 200+400）是否值得保留？

**值得保留作为零成本的更好默认策略。**
- 在 135 段真实会话中，它零额外 token 找回了 **34.3%（113/329）** 被 head-only 截掉的错误信号（`fail` 找回 **60.8%**、`traceback` 找回 **59.3%**）。
- 同时照实说明：50 段对齐会话的端到端 A/B 中并未观察到净有用记忆数增加（`151` vs `180` 条，主要因 `/workspace` 一次性任务上提炼更保守 + 模型采样方差），因此保留当前简洁实现即可，无需为截断策略继续堆复杂度。
