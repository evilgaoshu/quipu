# 客户端记忆提炼设计文档（issue #45）

> 状态：Experimental (may change in 1.x) · 分支：`feat/client-extraction` · 2026-12-02
>
> 目标：让已有 Claude Code / Codex 订阅的用户**零额外 LLM API Key** 跑通 Quipu 的自动记忆提炼（未配 Embedding 时检索自动退化为 FTS5），同时完整保留现有服务端提炼路径与所有服务端安全边界。

## 1. 背景与动机

Quipu v1.0 的冷启动摩擦主要来自模型配置：用户已经为 Claude Code 或 Codex CLI 付了费，却还需要再申请并配置一套独立的平台 LLM API Key 才能开启会话自动提炼。

观察现有架构（`internal/extract/extract.go`）：

- 未配置平台 LLM 时，`Extractor.Extract()` 记录一条 `skipped: no LLM provider configured`，且**不推进** `sessions.extracted_seq`，原始脱敏片段会保留在 `session_events` 中（受 `[capture] retain_days` 约束）。
- 检索侧在未配置 Embedding 时本来就自动退化为 FTS5 关键词检索。
- 因此，只要把"调用 LLM 生成 `[]Proposal`"这一步下沉到用户本机的 harness 无头模式执行，而把**出题（prompt v2 + 相关已有记忆）**和**判分（解析、秘钥扫描、去重、冲突、投毒检测、审核、来源）**继续留在服务端，Quipu 就能在完全不配平台 LLM key 的情况下跑通自动记忆闭环。

## 2. 两种方案对比

### 2.1 方案 A（已实现原型）：客户端无头执行，服务端出题和判分

```mermaid
sequenceDiagram
    participant H as Harness (Claude Code / Codex)
    participant HK as quipu hook (command)
    participant S as Quipu Server
    participant W as quipu extract-worker (detached)
    participant C as Local Headless CLI (claude -p / codex exec)

    H->>HK: Stop / PreCompact / SessionEnd (stdin JSON)
    HK->>S: POST /v1/hooks/{harness}?client=1
    S-->>HK: {extract_client_pending: true, session_id}
    HK->>W: fork+exec detached (Setsid, QUIPU_HOOK_DISABLE=1)
    HK-->>H: exit 0 immediately (~7ms p95)
    W->>S: POST /v1/extract/claim {session_id}
    S-->>W: {lease_id, lease_token, system_prompt, user_prompt, more_chunks}
    W->>C: claude -p --model haiku --output-format json (isolated, no hooks/MCP)
    C-->>W: JSON envelope {result, usage, duration_ms}
    W->>S: POST /v1/extract/leases/{id}/submit {lease_token, raw_output, ...}
    S->>S: ParseProposals -> apply() (secrets/dedupe/conflict/poison/review/provenance)
    S->>S: Insert extraction_runs (client:claude-code/<model>) & advance extracted_seq
    S-->>W: {run, advanced: true}
```

**优点**：
1. **零打扰**：完全在分离后台进程执行，不占用主会话上下文，不阻塞用户的交互式会话或 hook（实测 `SessionEnd` p95 仅 7.2 ms，与服务端入队基线 7.0 ms 基本持平）。
2. **模型质量与策略可控**：复用了完全一致的 prompt v2（`internal/extract/prompt.md`）与服务端分块/已有记忆检索逻辑，输出走同一套 `ParseProposals` + `apply()` 策略引擎。
3. **可选择便宜模型**：默认指定 `haiku`（可配置），与主会话正在使用的昂贵推理模型解耦，单次提炼成本低得多。
4. **跨 harness 统一架构**：服务端只认 REST 租约协议，不耦合具体 harness 的交互式钩子能力。

**缺点**：
1. 需要本机能执行无头子进程（`claude -p` 或 `codex exec`）；纯 HTTP hook（不装 `quipu hook`）或远端仅 MCP 接入的 harness（如 Cursor）无法由 hook 自动拉起 worker，需手动或定时跑 `quipu extract-worker`。
2. 每次无头调用有 1–3 秒 CLI 冷启动开销（在后台异步完成，用户无感知）。

### 2.2 方案 B（设计分析与对照实验）：会话内由 agent 自己总结并调用 `memory_add`

**做法**：
- `SessionStart` 注入系统指令，告知 agent 在结束前总结值得长期记住的规则并调用 MCP 工具 `memory_add`。
- 在 `Stop` hook 里返回 `{"decision": "block", "reason": "..."}` 强制 agent 再跑一轮，检查并写入记忆（需检查 `stop_hook_active` 防止死循环）。

**核心缺陷**：
1. **严重打扰用户**：用户在 Claude Code TUI 里看到回答明明结束了，却被 Stop hook 拦住再跑一轮（输出多余的总结文本或 MCP 工具调用审批弹窗），直接破坏交互体验。
2. **极高的 Token 成本**：方案 B 是在**完整主会话上下文**上追加一轮！假设主会话已经进行到 40k–120k input tokens，且用户主会话用的是 Sonnet/Opus 级别模型，一次 `decision: block` 触发的总结轮就要对整个历史上下文重新计费（即便命中 prompt cache，仍远高于方案 A 仅对增量片段调用 Haiku 的开销；若会话未命中缓存或使用 Opus，单次总结可能多花 $0.05–$0.30+）。
3. **跨 harness 兼容性差**：
   - Claude Code 支持 `Stop` 返回 `decision: "block"` 并提供 `stop_hook_active` 防循环字段；
   - Codex CLI 的 `Stop` 在 `exec` 模式下默认禁止未审批的 MCP 写工具（需预配 `approval_mode = "approve"`，与 Quipu "写操作需审慎授权" 的原则冲突）；
   - Gemini CLI 的 `AfterAgent` 与 Antigravity 的 `Stop` 不保证等价的强制续轮机制，Cursor 则根本不支持稳定的 hook 注入。
4. **策略一致性弱**：agent 自己调用 `memory_add` 时容易忘记查已有记忆导致重复/无法发出 `update`/`archive` 提案，且不会按 prompt v2 的结构化格式返回 `evidence` 与 `conflicts_with`，难以复用 `extraction_runs` 审计与 `evals/extraction` 评测体系。

**微实验复现脚本**：已内置在 `evals/extraction/client_compare.py --plan-b --model haiku`，可在本机安装了 `claude` CLI 后直接对比普通单轮会话与 `Stop decision:block` 强行续轮的 `num_turns`、总耗时与 `total_cost_usd`。（本构建机未安装 `claude` CLI，实机数据待在作者本机补充到 `evals/reports/client-extraction.md`。）

**结论**：方案 A 在用户体验、成本、跨 harness 一致性和安全可控性上全面优于方案 B；方案 B 不应作为产品功能落地。

## 3. 租约、分块与失败重试设计

### 3.1 数据模型（迁移 `0140_client_extraction.sql`）

新增 `extraction_leases` 表（仅依赖核心表 `sessions` 与 `agents`，满足 0140–0149 区段与跨分支迁移独立性约束）：

- `id`、`session_id`、`agent_id`
- `lease_token`：32 字节随机令牌的 SHA-256 十六进制摘要（明文只在 claim 响应中返回一次）
- `from_seq`、`to_seq`、`chunk_at`：由服务端在领取时锁定的单个分块范围与时间戳
- `status`：`leased | completed | failed | expired`
- `attempts`、`claimed_at`、`expires_at`、`finished_at`、`last_error`

### 3.2 单分块租约与并发互斥

1. **一次领取 = 一个分块（chunk）**：服务端在 `Store.InTx`（SQLite `BEGIN IMMEDIATE` 写锁）内先将过期租约标记为 `expired`，再检查该 `session_id` 是否存在未过期的 `leased` 租约。若存在则跳过，保证同一会话同一时刻只有一个 worker 在处理。
2. **增量推进与顺序一致**：每个分块提交成功后立即推进 `sessions.extracted_seq = to_seq`（若 `retain = "none"` 则同步清理 `<= to_seq` 的原始片段），并在 `ClaimResult` 中返回 `more_chunks`。worker 领取下一分块时，服务端的 `existing()` 检索已经能看到前一个分块刚写入的记忆，行为与服务端 `Extract()` 完全等价。
3. **超时回收**：默认租约时长 `[capture] client_lease = "5m"`。若 worker 被系统杀掉、机器休眠或网络中断，租约到期后由后台 `Sweep` 或下一次 `claim` 自动标记为 `expired`，随后可被新的 worker 重新领取。
4. **失败上限防死循环**：同一 `(session_id, from_seq, to_seq)` 累计 `failed + expired` 达到 `MaxClientAttempts = 3` 次后，`MaybeExtractMode` 与 `ClaimClient` 不再自动下发该分块（避免本地 CLI 故障时每次 Stop 都无限启动子进程烧额度）；当会话产生新片段（`to_seq` 变化）后自动恢复尝试。
5. **防并发双提交**：`Extractor` 内部用 `sync.Map` 对正在提交的 `lease_id` 加进程内互斥，同时数据库更新语句带 `WHERE id = ? AND status = 'leased'` 乐观锁，彻底杜绝同一租约被重复 `apply()`。

## 4. 安全边界与递归防护

### 4.1 客户端不可信原则

客户端只扮演"远程算力代理"角色，服务端**不信任**客户端回传的任何业务或策略字段：

| 字段/动作 | 归属 | 保护机制 |
|---|---|---|
| `session_id` / `agent_id` / `from_seq` / `to_seq` / `chunk_at` | 仅服务端 | 从 `extraction_leases` 表读取，禁止客户端指定或覆盖 |
| 租约鉴权 | 仅服务端 | Agent Bearer Key 必须匹配 `lease.agent_id`（否则 404），`lease_token` 必须与库中 SHA-256 常量时间比对一致（否则 403） |
| JSON 解析与数量上限 | 仅服务端 | 统一走 `extract.ParseProposals(raw_output)`；单次提交最多接受 `MaxClientProposals = 100` 条提案 |
| 秘钥扫描与脱敏 | 仅服务端 | 经 `apply()` 调 `secrets.RedactAll(&content, &evidence)`；失败时的 `error` 也先脱敏再入库 |
| 去重与冲突检测 | 仅服务端 | `FindMemoryByHash` + `nearest()`（向量余弦或关键字 Jaccard） |
| 投毒检测与审核队列 | 仅服务端 | `x.memories.Create` / `Propose` 执行完整 `internal/poison` 检测、项目审核策略与 `trust=human` 保护；`pinned` 统一降级为 `auto` |
| 来源信息（Provenance） | 仅服务端 | `SessionID` / `Harness` / `Repo` / `Branch` / `Commit` / `Cwd` 全部取自服务端 `sessions` 行 |
| 遥测字段（`model` / `tokens` / `duration_ms`） | 客户端上报、服务端清洗 | `model` 仅保留 `[a-zA-Z0-9._:-]` 且限长 64 字符，最终格式化为 `client:<harness>/<model>`；token 与耗时均做上下界钳制 |

### 4.2 递归防护与子进程隔离

无头子会话本身可能触发用户的全局 Claude Code / Codex hooks 或加载 MCP 服务器，若不隔离会形成无限递归（`hook -> extract-worker -> claude -p -> hook -> ...`）。设计采用**三层纵深防护**：

1. **环境变量硬熔断**：`hook.spawnDetachedWorker` 与各 `Runner` 均强制写入 `QUIPU_HOOK_DISABLE=1`。`hook.Run()` 在入口第一行检查该变量（支持 `1`/`true`/`yes`），命中时**不读 stdin、不写日志、不发 HTTP、不拉起进程**，0.0 ms 直接返回退出码 0。
2. **Claude Code 配置与 MCP 隔离**（参照 `evals/ab/claude-code-ab.sh`）：
   - 在临时空目录运行（不加载项目 `.claude/` 和 `CLAUDE.md`）；
   - `--setting-sources project --settings <tmp>/settings.json`（内容 `{"hooks":{}}`，屏蔽用户全局 hooks 与插件）；
   - `--strict-mcp-config --mcp-config <tmp>/mcp.json`（内容 `{"mcpServers":{}}`，屏蔽所有 MCP 服务器）；
   - user prompt 通过 stdin 传入，避免超长 transcript 触碰操作系统 `ARG_MAX` 或暴露在进程命令行里。
3. **Codex CLI 隔离**：
   - 创建临时 `CODEX_HOME`，仅复制用户的 `auth.json`（权限 `0600`）以复用订阅凭据，写入空 `config.toml` 且不放置 `hooks.json`；
   - 传参 `codex exec --ephemeral --sandbox read-only --json --skip-git-repo-check -`，不落盘 rollout transcript、只读沙箱、禁止写入文件。

## 5. 成本估算

基于仓库已有评测基线（`evals/reports/extraction-live.md`：10 段合成会话，prompt v2，平均输入 ~1,634 tokens，输出含思考 ~2,006 tokens，不含思考的精简 JSON 输出约 300–500 tokens）：

| 执行方式 | 典型单次输入 tok | 典型单次输出 tok | 折算单次成本（API 公开价参考） | 费用归属 |
|---|---|---|---|---|
| 服务端 `gemini-4-hydrogen`（实测基线） | ~1,634 | ~2,006（含思考） | ~$0.0055 / 次 | 额外 API Key 账单 |
| 方案 A：`claude -p --model haiku`（估算） | ~1,650 | ~350 | ~$0.0027 / 次 | 复用已有 Claude 订阅 |
| 方案 A：`claude -p --model sonnet`（估算） | ~1,650 | ~350 | ~$0.0102 / 次 | 复用已有 Claude 订阅 |
| 方案 B：主会话内 `Stop block`（20 轮会话，~40k 上下文，Sonnet） | ~40,000 | ~500 | ~$0.02–$0.13 / 次（视缓存命中） | 主会话订阅额度（且打扰用户） |

可见方案 A + Haiku 不仅免去了独立 API Key，在折算 token 成本上甚至低于服务端思考模型，且比方案 B 节省一个数量级。

## 6. 配置与接口（均标 Experimental）

### 服务端配置（`config.toml` `[capture]`）
- `extractor = "server" | "auto" | "client"`（环境变量 `QUIPU_CAPTURE_EXTRACTOR`，默认 `server`）
  - `server`：始终走服务端 LLM（v1.0 默认行为）。
  - `auto`：配置了平台 LLM 时走服务端；未配置平台 LLM 时自动切到客户端 worker。
  - `client`：即使配置了平台 LLM 也强制走客户端 worker。
- `client_lease = "5m"`（环境变量 `QUIPU_CAPTURE_CLIENT_LEASE`）。

### 客户端配置（`~/.quipu/client.toml` 与环境变量）
- `extract_harness` / `QUIPU_EXTRACT_HARNESS`：`claude-code`（默认）或 `codex`。
- `extract_model` / `QUIPU_EXTRACT_MODEL`：传给本地 CLI 的模型名（`claude-code` 默认 `haiku`）。
- `QUIPU_HOOK_DISABLE=1`：立即短路 hook（递归防护）。
- `QUIPU_EXTRACT_WORKER_DISABLE=1`：禁止 hook 自动拉起后台 worker。

### REST 与 CLI
- `HookClientResponse.extract_client_pending`（可选布尔字段，严格向后兼容）。
- `POST /v1/extract/claim`（Agent-only，Experimental）。
- `POST /v1/extract/leases/{id}/submit`（Agent-only，Experimental）。
- `quipu extract-worker [--harness] [--model] [--session] [--once] [--max-chunks] [--timeout] [--bin] [--json]`（Experimental）。

## 7. 多 Harness 适配情况

基于 `docs/research/harnesses.md` 的实测记录与本分支实现：

| Harness | 自动触发（hook 拉起 worker） | 无头提炼 Runner | 现状与限制 |
|---|---|---|---|
| **Claude Code** | 支持（`quipu hook` 收到 `extract_client_pending` 后分离拉起） | **已实现**（`ClaudeRunner`，`claude -p`） | 注意：若用户用 Claude Code 原生 `type: http` hook 直连服务端（不经过 `quipu hook`），则无法自动拉起本地 worker，需使用 `command` hook 或定时跑 `quipu extract-worker` |
| **Codex CLI** | 支持（`quipu hook codex` 已是 `command` hook） | **已实现**（`CodexRunner`，`codex exec`） | 用临时 `CODEX_HOME` 复制 `auth.json` 实现无 hooks/MCP 隔离；需在作者本机用真实 `codex` 验证当前 CLI 版本的 `--ephemeral`/`--json` 输出格式 |
| **Gemini CLI** | 支持（`command` hook） | 暂未实现独立 runner | 可通过 `extract_harness = "claude-code"` 或 `"codex"` 借用本机已有 CLI 提炼；官方已宣布由 Antigravity 取代免费层，暂不单做 runner |
| **Antigravity** | 仅 `Stop` 上报（无 `SessionEnd`） | 暂未实现 | 同上，达到 `extract_tokens` 阈值时可由 `Stop` 拉起本机 Claude/Codex worker，或在空窗后手动运行 `quipu extract-worker` |
| **Cursor** | 无可靠 hook 机制（仅 MCP） | 不适用 | 目前无法由 hook 自动采集会话片段 |

## 8. 是否建议将 `auto` 设为默认？（供作者决策）

**建议：现阶段（v1.1 Experimental）保持默认 `extractor = "server"`，暂不全局切换为 `auto`；待作者本机完成真实会话对比评测并连续自用 1–2 周后，再决定是否将默认改为 `auto`（或在 `quipu init --provider none` 时默认写入 `extractor = "auto"`）。**

**依据**：
1. **静默消耗用户订阅额度的预期管理**：将默认改为 `auto` 后，任何未配平台 LLM 的已有实例只要装了 `claude` CLI，升级后就会在后台静默调用用户的 Claude 订阅（受 Pro/Max 5 小时滑动限额约束）。未经明确告知的后台订阅消耗容易引发反感。
2. **上游 CLI 稳定性风险**：`claude -p` 和 `codex exec` 的参数、JSON 输出字段与认证状态会随上游版本演进，标记为 Experimental 期间由用户显式开启（或在 `quipu init --provider none` 交互确认后开启）最稳妥。
3. **缺少真实会话质量验证**：本构建环境缺少 `claude` CLI 与真实 `~/.claude/projects/*.jsonl` 会话，Haiku 在真实嘈杂会话上的召回率/噪音率尚未实测。如果 Haiku 在真实会话上噪音偏高而必须切 Sonnet，订阅成本与延迟特征都会变化，直接影响是否适合做全局默认。
4. **推荐的演进路径**：
   - 第一步（本 PR）：合并 `extractor = "server"` 为默认、`auto` / `client` 作为 Experimental 选项。
   - 第二步：作者在本地运行 `evals/extraction/client_compare.py` 补齐真实会话评测数据并狗粮自用。
   - 第三步：若 Haiku 实测可用率达标且订阅消耗可忽略，在 `quipu init --provider none` 引导写入 `extractor = "auto"`，并在下一个 minor 版本评估是否将其设为全局默认。
