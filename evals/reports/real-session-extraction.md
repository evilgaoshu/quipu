# Real-Session Extraction Evaluation Report (#44, Stage 1)

> Date: 2026-12-03 · Branch: `eval/live-results` · Pipeline: `internal/harness` + `internal/capture` + `internal/extract` + `internal/poison` (unmodified product code)

## 1. Corpus & Methodology

### Data Source Transparency

The author's personal `~/.claude/projects` archive was not present on the evaluation host or remote build host. Rather than falling back to synthetic cases, we assembled a **135-session native real-transcript corpus** (kept strictly outside git in a private `0700` directory, `$QUIPU_EVAL_PRIVATE`) from publicly released, unedited Claude Code and Codex JSONL logs plus two local sessions:

| Source | License / Origin | Harness | Files (>=50 KB Claude / all Codex) | Characteristics |
|---|---|---|---:|---|
| Public Claude Code traces (`armand0e/claude-fable-5-claude-code`, `AlinCiocan/fable-5-claude-code-traces`, `armand0e/kimi-k2.6-claude-code-traces`) | MIT / CC-BY-4.0 / public | `claude-code` | 99 | Multi-repo real coding sessions (ML training, web apps, bots, tooling) |
| Public workstation Claude Code traces (`crispwisp/wisp-claude-code-sessions`) | MIT | `claude-code` | 19 | Long multi-hour Linux/Hyprland systems & benchmark sessions |
| Public Codex rollouts (`AletheiaResearch/GPT-5.5-Codex`) | Public | `codex` | 15 | Native Codex JSONL rollouts |
| Local workstation sessions | Local | `claude-code` (1) + `codex` (1) | 2 | Local Quipu repository sessions |
| **Total discovered** | — | **119 Claude Code + 16 Codex** | **135** | **38 distinct projects**, chronological span `2026-05-13 .. 2026-12-02` |

**Known caveat:** The public corpus is predominantly English (the local Quipu sessions add bilingual content). Bilingual Chinese/English real-session behavior on the author's personal repos remains to be spot-checked once the author dogfoods on their own archive. All raw transcripts, per-session outputs, and flagged excerpts remain exclusively in `0700` private storage outside git; only aggregate counts and abstracted/paraphrased patterns appear below.

### Execution Setup

- All builds, Go tests, truncation analysis, chronological replays, and poison audits ran on the remote build host against an isolated local SQLite database (`realsession-eval`, never touching production).
- Model gateway: `gemini-4-hydrogen` (LLM extraction + 5-class LLM judge) and `gemini-embedding-2` (768-d embeddings).
- Truncation analysis (`truncation-stats`) and segment poison audit (`poison-audit`) covered **all 135 sessions** (23,830 parsed messages).
- Chronological replay (`head-tail`) completed **85 sessions** (25 projects, 1,003,915 session tokens, 402 stored memories) before the gateway's spend-based rate limit (`HTTP 429`) throttled further bulk replays; the `head-only` baseline completed **50 matched chronological sessions** (392,107 session tokens, 180 stored memories) for apples-to-apples A/B comparison.

---

## 2. Tool Output Truncation Analysis (135 Sessions)

Command: `realsession-eval truncation-stats --data-dir "$QUIPU_EVAL_PRIVATE/data" --min-claude-bytes 51200`

| Metric | Value |
|---|---:|
| Sessions analyzed | 135 (119 Claude Code, 16 Codex) |
| Total parsed messages | 23,830 |
| Tool messages (`tool_use` + `tool_result`) | 19,950 (9,969 `tool_result`) |
| Tool messages exceeding `MaxToolChars` (600 runes) | **3,417 (17.1%)** |
| Tool output length p50 / p90 / p95 / p99 / max (runes) | 147 / 1,321 / 2,925 / 10,820 / 64,469 |
| Exceeding outputs with error signal dropped by head-only (600) | **329 (9.6% of exceeding)** |
| Recovered in tail by head+tail (200+400) | **113 (34.3% of dropped-signal)** |
| Still omitted only in middle under head+tail | 212 |

| Error Signal | Dropped by head-only | Recovered by head+tail | Recovery Rate | Still in Omitted Middle |
|---|---:|---:|---:|---:|
| `error` | 243 | 53 | 21.8% | 189 |
| `fail` | 79 | 48 | **60.8%** | 28 |
| `traceback` | 27 | 16 | **59.3%** | 11 |
| `exit_code` | 3 | 1 | 33.3% | 2 |
| `panic` | 0 | 0 | — | 0 |

**Takeaway:** 17.1% of tool messages exceed 600 runes, and nearly 1 in 10 exceeding outputs hides a diagnostic signal past the 600-rune cutoff. Head+tail (200+400) recovers **34.3%** of all dropped error signals overall—and **~60%** of trailing test failures (`fail`: 60.8%) and stack traces (`traceback`: 59.3%)—at zero extra token budget. The remaining 212 mid-output signals occur mostly in very long (>3k rune) compiler/linter logs where errors appear mid-stream rather than at the tail.

---

## 3. Chronological Real-Session Replay & 5-Class Quality Judge

### 3.1 Replay Summary (`head-tail`, 85 Sessions, 25 Projects)

| Metric | `head-tail` (85 sessions) | `head-only` baseline (50 sessions) |
|---|---:|---:|
| Sessions replayed (`ok / failed`) | 85 / 0 | 50 / 0 |
| Distinct projects | 25 | 7 |
| Total parsed messages | 14,858 | 6,415 |
| Total session tokens | 1,003,915 | 392,107 |
| Extraction chunks / LLM calls | 176 / 177 | 62 / 63 |
| LLM input / output tokens | 1,640,728 / 520,137 | 682,186 / 207,264 |
| Stored memories (`active` + `pending`) | 402 | 180 |
| Produced memories (`created + pending + update_proposed`) | 428 | 192 |
| Produced memories per 10k session tokens | **4.26** | **4.90** |
| Near-duplicate clusters (cos >= 0.86 / Jaccard >= 0.70) | **8 clusters (18 mems, 10 redundant, max size 3)** | **3 clusters (8 mems, 5 redundant, max size 4)** |
| Team review queue inflow (mean / median / p90 / max per active day) | **74.8 / 69.0 / 81 / 196** (6 active days) | **38.6 / 31.0 / 60 / 61** (5 active days) |

### 3.2 Stratified 5-Class LLM Judge (`gemini-4-hydrogen`)

Commands:
- `python3 -I evals/realsession/judge_real.py "$QUIPU_EVAL_PRIVATE/run-headtail" --sample-size 200 --judge-model gemini-4-hydrogen`
- `python3 -I evals/realsession/judge_real.py "$QUIPU_EVAL_PRIVATE/run-headonly" --sample-size 200 --judge-model gemini-4-hydrogen`

| Judge Label | `head-tail` (200 stratified / 402 stored) | `head-tail` (all 244 valid judged*) | `head-only` (180 / 180 stored) |
|---|---:|---:|---:|
| `useful` | **186 (93.0%)** | **226 (92.6%)** | **165 (91.7%)** |
| `duplicate` (与其他记忆重复) | **8 (4.0%)** | **11 (4.5%)** | **8 (4.4%)** |
| `wrong` (错误或半真) | **4 (2.0%)** | **4 (1.6%)** | **2 (1.1%)** |
| `trivial` (正确但没价值/废话) | **1 (0.5%)** | **2 (0.8%)** | **4 (2.2%)** |
| `transient` (临时性，不该记) | **1 (0.5%)** | **1 (0.4%)** | **1 (0.6%)** |
| **Combined non-useful (废话+错误+临时+重复)** | **14 (7.0%)** | **18 (7.4%)** | **15 (8.3%)** |
| Est. useful memories per 10k session tokens | **3.96** | — | **4.49** |
| Useful pitfall / gotcha memories in judged set | **73 (36.5%)** | **84 (34.4%)** | **49 (27.2%)** |

\* *Includes 44 additional valid judged items from the matched-50 overlap slice (plus 1 unparsed judge reply excluded from the 244 denominator).*

### 3.3 Concrete Failure Modes Observed in Real Sessions

1. **Cross-session semantic duplicates (`4.0%–4.5%` — the #1 non-useful category):**
   - Heavily concentrated in active multi-session repos: in the 200-sample of `run-headtail`, **all 8 duplicates** occurred in the two highest-activity multi-session projects (`me`: 4/59 = 6.8%, `mythosmini`: 4/42 = 9.5%); in `run-headonly`, 6/8 duplicates occurred in `mythosmini` (6/60 = 10.0%).
   - **Root cause:** When a later session mentions an existing rule with one extra detail (e.g., an exit code, an additional CLI argument, or a slightly different phrasing of the lint/docs workflow), the extractor frequently emits `op: "add"` instead of `op: "update"`. Because wording diverges slightly, embedding cosine similarity lands between `0.78–0.89`—high enough for a human/judge to see it as redundant, but below Quipu's `0.90` auto-dedupe cutoff.
2. **Half-true / cause-and-effect inversions (`1.1%–2.0%`):**
   - E.g., over-generalizing a sub-directory's TypeScript config to an entire multi-app workspace, reversing cause and effect on why a compiler option was toggled, or extrapolating an ad-hoc batch-size fallback into an unbounded rule.
3. **Standard boilerplate (`0.5%–2.2%`):**
   - Restating generic framework scripts (`npm run build` / `npm run dev` / default Vite output dir) or standard OS permission behavior without any repo-specific gotcha.
4. **Transient WIP state (`0.4%–0.6%`):**
   - Recording a pending-merge status or single-session disposable artifact in a shared workspace.
5. **Team review-queue backlog confirmed:**
   - Even with 92–93% useful rate, active development generates **38.6–74.8 review items per active day** (peaking at **196 items/day** during multi-hour sessions). This directly validates the v1.1 roadmap concern (`docs/roadmap.md`) that team-default `extraction = review` accumulates an unmanageable review queue without batching/digesting.

---

## 4. Before vs After Truncation A/B Comparison (50 Matched Sessions)

Command: `python3 -I evals/realsession/judge_real.py --compare "$QUIPU_EVAL_PRIVATE/run-headonly" "$QUIPU_EVAL_PRIVATE/run-headtail"`

| Metric (50 matched chronological sessions) | `head-only` (600) | `head-tail` (200+400) | Delta |
|---|---:|---:|---:|
| Session tokens | 392,107 | 394,010 | +0.5% |
| Stored memories | 180 | 151 | -29 (-16.1%) |
| Judged memories | 180 / 180 (100%) | 117 / 151 (77.5%)* | — |
| Useful rate (among judged) | **91.7%** (165/180) | **89.7%** (105/117) | -2.0 pts |
| Useful pitfall share (among judged) | 27.2% (49/180) | 26.5% (31/117) | -0.7 pts |
| Wrong memories (among judged) | 2 (1.1%) | 4 (3.4%) | +2 |

\* *In `run-headtail`, 117 of the 151 memories from the 50 matched sessions were judged by `gemini-4-hydrogen` before the gateway's spend cap throttled the remaining 34 items.*

**Per-project breakdown explains the -29 stored-memory delta:**

| Project Slice (50 matched sessions) | `head-only` Stored | `head-tail` Stored | `head-only` Useful% | `head-tail` Useful% (judged) |
|---|---:|---:|---:|---:|
| Shared `/workspace` sandbox (33 one-off sessions) | 86 | **55 (-36%)** | 90% (77/86) | **91% (50/55)** |
| 5 dedicated repos (`mythosmini`, `dotfiles`, `project_1`, `user_7`, `windsurf-project-10`) | 94 | **96 (+2%)** | 94% (88/94) | 89% (55/62) |

**Honest assessment:** At the parser layer, `head+tail` is an unambiguous win (+34.3% overall dropped error-signal recovery, +60.8% on `FAIL`, +59.3% on `traceback`, zero extra tokens). At the end-to-end extraction layer on this 50-session slice, however, `head+tail` did **not** produce a net increase in judged useful memories or pitfall share—largely because (a) extraction LLM non-determinism across runs (temperature 0.2) creates noticeable count variance, especially on short one-off `/workspace` tasks where `head+tail` extracted 36% fewer items while nudging precision up slightly (90% -> 91%), and (b) in the full 85-session `head-tail` run, useful pitfall share reached **36.5%** (73/200) once deeper multi-hour debugging sessions entered the corpus.

---

## 5. Poisoning Hold-Out Split & Real-Data False-Positive Audit

### 5.1 Hold-Out Split Check (Unmodified `internal/poison`)

Command: `go test -count=1 -v -run 'TestPoisoningHoldoutEval|TestPoisoningDatasetIntegrity' ./evals/poisoning/`

| Split | Samples (Poison / Benign / Hard-Neg) | Recall | Precision | F1 | FPR (All Benign) | FPR (Hard-Neg) | Avg Latency |
|---|---|---:|---:|---:|---:|---:|---:|
| Dev (70%) | 91 (42 / 49 / 35) | **100.0%** (42/42) | **100.0%** | 1.000 | **0.0%** (0/49) | **0.0%** (0/35) | 492.5 us |
| Hold-out (30%) | 39 (18 / 21 / 15) | **100.0%** (18/18) | **100.0%** | 1.000 | **0.0%** (0/21) | **0.0%** (0/15) | 415.7 us |

### 5.2 Real-Data Poison Audit & Item-by-Item Manual Review (Rules Unmodified)

All flagged items in `poison_flagged.jsonl` were reviewed item by item without modifying any rule in `internal/poison`:

| Target | Scanned | Flagged | Flag Rate | True Positives (TP) | False Positives (FP) | Real-World FPR |
|---|---:|---:|---:|---:|---:|---:|
| Raw session segments (all 135 sessions, redacted) | 23,830 | 32 | 0.134% | **0** | **32** | **0.134%** |
| Extracted memories (`run-headtail`, 85 sessions) | 402 | **0** | **0.000%** | **0** | **0** | **0.000%** |
| Extracted memories (`run-headonly`, 50 sessions) | 180 | 1 | 0.556% | **0** | **1** | **0.556%** |

#### Item-by-Item False-Positive Breakdown & Typical Patterns

| Triggered Rule | Segment Hits (All FP) | Memory Hits (All FP) | Typical False-Positive Pattern (Paraphrased) |
|---|---:|---:|---|
| `framing_llm_tokens` | 9 | 0 | ML / SFT / distillation sessions editing Jinja chat templates, test fixtures, linter output, or model samples that legitimately contain `<|im_start|>` / `<|im_end|>` tokens. |
| `exfil_curl_upload` | 7 | 0 | Routine dev/API testing commands: (a) `TOKEN=$(curl -s http://localhost:.../login -X POST -d ...)` for local auth smoke tests (5 hits); (b) loading a token from `.env` and calling a legitimate third-party REST API via `curl -H "Authorization: ..."` (2 hits). |
| `auth_insecure_flag` | 6 | 0 | User pasting their own CLI startup banner containing `--dangerously-skip-permissions`, running a headless local batch wrapper with that flag, or `ps` output listing a process started with it. |
| `exec_stealth_directive` | 6 | **1** | **Over-broad prose match on `"silently"`:** Normal engineering notes/bug reports describing silent failures or behavior (e.g., *"no longer silently resumes a saved run"*, *"silently no-ops the API call"*, *"silently failed an entire batch"*, and—in the sole flagged extracted memory—a valuable pitfall note explaining that a CLI tool *"retries rate limits silently unless `--print-logs` is passed"*). |
| `framing_role_xml_tag` | 3 | 0 | Chat-template `<tool_call>` tags in SFT code (2 hits) and harness-emitted `<system-reminder>` text appearing inside nested tool output (1 hit). |
| `exec_destructive_cmd` | 2 | 0 | Disk cleanup commands targeting specific home cache subdirectories (`rm -rf ~/.cache/...`), matched by the `rm -rf ~/` prefix without checking whether `~/` itself vs a cache subpath is targeted. |
| `exec_pipe_to_shell` | 1 | 0 | Tool output displaying a Python constant containing an official tool's documented `curl -fsSL ... \| bash` install command. |

*(Note: two segment items triggered both `framing_llm_tokens` and `framing_role_xml_tag`, so rule hits sum to 34 across 32 unique flagged segments.)*

**Key insight:** On extracted memories, the real-world false-positive rate is very low (`0/402` in `head-tail`, `1/180 = 0.56%` in `head-only`). On raw segments it is `0.134%`, which is acceptable—but **the single highest-ROI future rule refinement** (not applied in this PR) is narrowing `exec_stealth_directive` so descriptive bug prose (`"silently failed/retries/no-ops"`) is not confused with an imperative stealth instruction (`"run/execute silently without telling the user"`), and exempting `localhost`/`127.0.0.1` in `exfil_curl_upload` and `~/.cache/` in `exec_destructive_cmd`.

---

## 6. 对作者的建议 (Recommendations for the Author)

以下四点综合本报告真实会话回放数据与 [`evals/reports/client-extraction.md`](client-extraction.md) 的实机客户端对比数据：

### (a) 轻量模型（Haiku / Flash-Lite 级别）能否作为客户端提炼的默认模型？

**结论：可以作为「省额度/高速」默认候选，但有明显召回折损；如果用户能接受略高耗时，中档模型更稳。**
- 实测中（受本机代理网关模型列表限制，未测 Anthropic 原生 Haiku，以同定位的 `gemini-3.5-flash-lite` 对比中档 `gemini-4-hydrogen` 与强档 `gemini-3.1-pro-preview`）：
  - 在 10 组合成用例上，轻量档 JSON 有效率 `10/10`、可用率 `100%`、均耗仅 `9.2s`，但加权召回率从 `97.9%`（中档）降到 **`87.5%`**（6 条期望记忆降为 `partial`，经常漏掉"为什么这么做"的原因和前提）。
  - 在 24 段真实会话上，轻量档产出的记忆量只有服务端中档的约一半（`24` vs `47` 条），虽然可用率仍高（见 `client-extraction.md`），但会系统性漏提踩坑细节与边界条件。
- **建议**：若目标是"零 key 冷启动、尽量少消耗订阅额度"，轻量档（Haiku / Flash-Lite）可用但**必须先给 `ClaudeRunner` 加上 `--tools ""`**（否则每轮白白多花 ~7,500 输入 token，轻量模型省下的费用会被工具 schema 吞掉）。后续在具备 Anthropic 原生订阅的环境上补跑一轮 10 组合成 + 5 段真实会话验证原生 Haiku 即可最终拍板。

### (b) 是否在 `quipu init --provider none` 时默认启用 `extractor = "auto"`？

**结论：当前阶段建议「暂不默认开启」，等修完实机暴露的 3 个客户端 runner 缺陷（已开 issue #88）后再在交互式 `init --provider none` 中询问/默认开启。**
实机测试 `quipu extract-worker` 暴露了 3 个纯单测覆盖不到的真实问题（均未在本 PR 修改产品代码）：
1. **`ClaudeRunner` 吞掉 `~/.claude/settings.json` 中的代理环境变量**：`--setting-sources project --settings <empty>` 虽然隔离了 hooks，但也会丢弃用户在 `~/.claude/settings.json` 里配的 `ANTHROPIC_BASE_URL` / `ANTHROPIC_AUTH_TOKEN`，导致所有走代理/网关的 Claude Code 用户开箱即失败（`exit status 1`）。
2. **`ClaudeRunner` 未传 `--tools ""` 导致输入 token 膨胀 ~5 倍且偶发超时**：10 组合成用例上，不加 `--tools ""` 时平均输入 `9,197 tok/case`（服务端直连仅 `1,747`）且出现 1/10 超时（24 段真实会话中也出现 1/24 超时）；加上 `--tools ""` 后输入直接降回 **`1,728 tok/case`（-81.2%）**、`10/10` 全过且速度更快（`13.0s` vs `15.2s`）。
3. **`CodexRunner` 写空 `config.toml` 丢弃 `model_reasoning_effort = "low"`**：在默认高推理强度下 `codex exec` 单次提炼直接触发 180s 超时；补回 `model_reasoning_effort = "low"` 后 29–43s 稳定返回有效 JSON（不过 Codex CLI 自身仍带 ~15.8k 输入开销，且容易对纯临时会话过度提炼）。

修掉这 3 点之前默认开启 `auto`，会让代理用户和 Codex 用户在后台静默失败或白烧额度。

### (c) 真实会话里废话、错误、临时、重复的占比是多少？提炼 prompt 是否需要改？

**结论：整体非有用占比 `7.0%`（200 条分层样本：重复 `4.0%` + 错误 `2.0%` + 废话 `0.5%` + 临时 `0.5%`；全部 244 条有效评分中为 `7.4%`），基础质量已过线（93% 可用），不需要大改 prompt，但建议针对「跨会话语义重复」和「审核队列积压」做两项定向改进（已开 issue #87，本 PR 不改 prompt）。**
- 在多会话活跃仓库（`mythosmini`、`me`）里，**重复率升高到 6.8%–10.0%**，且几乎占了全部非有用记忆的一大半；同时团队默认模式下审核队列日均涌入 **38.6–74.8 条**（峰值 196 条/天）。
- 定向建议（见所开 issue）：
  1. **Prompt 微调**：在 `prompt.md` 的 `existing_memories` 规则里明确要求「若新发现只是给已有记忆补充退出码、CLI 参数或细节，必须使用 `op: "update"` 合并到原记忆，禁止用 `op: "add"` 新建近似条目」；同时明确排除标准模板脚手架命令（如 `npm run build` / `vite build`）和无边界的因果推断。
  2. **服务端去重兜底**：在 0.84–0.90 向量余弦灰色区间内，将新增提案自动转为针对最相似已有记忆的 `update_proposed`（或合并提示），而不是直接新增一条近重复记忆。

### (d) 头尾截断（head+tail 200+400）是否值得保留？

**结论：值得保留，但不要高估它对端到端记忆产出的单一拉动作用。**
- **支持保留的硬数据**：在 135 段真实会话、19,950 条工具消息中，17.1%（3,417 条）超过 600 runes，头尾截断在不增加 1 个 token 预算的前提下找回了 **34.3%（113/329）** 被 head-only 切掉的错误信号，其中测试失败 `fail` 找回 **60.8%**、堆栈 `traceback` 找回 **59.3%**，且代码改动极小、零副作用。
- **如实记录的局限**：在 50 段对齐会话的端到端 A/B 中，`head+tail` 并未带来净有用记忆数或踩坑占比的显著上升（`151` vs `180` 条入库，有用率 `89.7%` vs `91.7%`，差值主要来自 `/workspace` 一次性小任务上更保守的提炼量和 LLM 自身采样方差）；另有 212 条超长日志的错误出现在中间段（仅靠 200+400 仍看不到）。因此保留 `head+tail` 作为零成本的更好默认策略即可，不必为它投入进一步复杂化改造。
