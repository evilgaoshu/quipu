# 零额外 Key 个人上手路径实测报告（2026-12）

> 日期：2026-12-02 · 分支：`feat/zero-key-onboarding` · 对应任务：零额外 Key 个人上手路径（设计文档 [design-client-extraction.md](../design-client-extraction.md) §8 第三步）
>
> 测试环境：Linux `x86_64`、Go `1.26.11`（远程构建机 `de` 编译 `CGO_ENABLED=0` 二进制）、本机已登录 `claude`（Claude Code `2.1.334`）与 `codex`（Codex CLI `0.173.0`）。两次实测均使用完全隔离的 `QUIPU_HOME`、独立临时 git 仓库与 `--scope project` + `--settings`，未修改宿主用户目录的 `~/.claude/settings.json` 或 `~/.claude.json`。

---

## 1. 结论摘要（改前 vs 改后）

目标场景：**只有 Claude Code（或 Codex）订阅、不配置任何额外 LLM / Embedding API Key 的个人开发者，按 README Quickstart 从零走到"第二次会话被注入第一次会话提炼出的记忆"。**

| 指标 | 改前（`main` 基线） | 改后（`feat/zero-key-onboarding`，交互模式） | 改后（`feat/zero-key-onboarding`，非交互 Quickstart） |
|---|---|---|---|
| 命令/操作步骤数（含排查修复） | **10 步**（含查文档、手改 `config.toml`、重启 `serve`、切 Codex 手动跑 worker） | **6 步**（`init` → `serve` → `install` → `export` → 会话 1 → 会话 2） | **6 步**（`init --provider none --extractor auto` → `serve` → `install` → `export` → 会话 1 → 会话 2） |
| 需要用户做的决定数 | **6 次**（密码×2、provider 选什么、为何 0 记忆、改哪条配置、改完为什么 claude worker 还报错） | **3 次**（按 3 次回车接受默认：跳过 Web 密码 / `none` / 开启订阅提炼 `[y]`） | **0 次**（按 Quickstart 复制执行） |
| 配置与接入准备耗时（不含模型思考） | ~4–5 分钟（仅排查静默跳过与 worker 报错就需查文档/源码；纯命令约 35s） | **~2.1s**（`init` 1.98s + `install` 0.07s） | **~0.12s**（`init` 42ms + `install` 73ms） |
| 会话 1 结束后是否自动提炼 | **否（静默跳过）** — `skipped: no LLM provider configured` | **是（全自动）** — 后台 `extract-worker` 10.3s 提炼 2 条记忆 | **是（全自动）** — 同左 |
| `quipu doctor` 能否发现静默不工作 | **不能**（只报 `[info] llm not configured`，0 条提炼警告） | **能**（明确展示有效 extractor 模式、本地 CLI 检测与最近提炼状态，静默跳过标 `[warn]`） | **能** |
| 独立运行 `quipu extract-worker --harness claude-code` | **失败**（exit 1，`--setting-sources project` 丢弃用户认证且报错 JSON 被截断） | **成功**（9s 完成，`status: ok`, `proposed: 1`） | **成功** |
| 会话 2 注入与生效 | 需先手动完成提炼，且直接提问规范时首次被强安全头抑制；具体任务提问时命中 | **一次命中**（`SessionStart` 注入 2 条 / 285 tokens，删除 Claude 原生 `memory/` 后仍准确使用两条规范） | **一次命中** |

---

## 2. 改前实测（`main` 基线）

严格按改前 `README.md` Quickstart，在隔离目录 `$TMP/home-before` 和临时 git 仓库 `$TMP/repo-before`（`billing-service`，含 1 个初始 commit）中执行。

### 2.1 逐步记录

| 步骤 | 命令 / 操作 | 耗时 | 需做的决定 | 观察到的提示、报错与摩擦 |
|---|---|---|---|---|
| 1 | `quipu init`（交互终端） | 2.07s | 3 次（输入密码、确认密码、选择 `none`） | README 写明"asks for the admin's Web login password"，新用户容易以为必填并输入两次密码（实际上留空回车可跳过）。选 `none` 后输出 `Providers: not configured (keyword search, no extraction); set it up later in the Web UI`，**完全没有提及本机已装 `claude`/`codex` 可用于客户端提炼**。`config.toml` 中 `[capture]` 下 `extractor` 保持注释（默认 `server`）。 |
| 2 | `quipu serve` | ~0.1s 启动 | 需另开终端 | 占用前台终端。启动 banner 提示 `Optional: add a model provider in the Web UI settings for extraction and semantic search`，仍未提示零 key 方案。 |
| 3 | `quipu install claude-code --create-agent --scope project` | 85ms | 决定把 `QUIPU_API_KEY` 写到哪里 | 生成 `.claude/settings.json`（`UserPromptSubmit` 为 `type: http`，`SessionStart`/`Stop`/`PreCompact`/`SessionEnd` 为 `type: command`）和 `.mcp.json`，并将 key 写入 `client.toml`。同时提示必须手动 `export QUIPU_API_KEY=qp_<redacted>`，否则 MCP 和 `UserPromptSubmit` HTTP hook 无法鉴权。 |
| 4 | `quipu doctor`（未 export `QUIPU_API_KEY` 时） | ~0.2s | — | 尽管 `client.toml` 已有 key，`doctor` 仍输出 `[info] api key QUIPU_API_KEY not set; skipping authentication check`；`llm` 仅显示 `[info] not configured: automatic extraction disabled`。 |
| 5 | 会话 1：`claude -p` 约定两条工程规范（`AmountCents int64` 与 `TZ=UTC make test-billing`） | 46s | — | Hook 正常送达服务端（`hooks: 1 session(s)`），但服务端日志静默记录：`extraction finished status=skipped error="no LLM provider configured"`。同时 Claude 尝试调用 `mcp__quipu__memory_add` 因未预授权被拒，在回答末尾给出一条令人困惑的失败提示。 |
| 6 | 会话 1 后执行 `quipu doctor` | ~0.2s | 发现 `0 memories` 后陷入排查 | `doctor` 显示 `0 memories`、`[ok] hooks: 1 session(s)`、**无任何提取警告**。如果用户不去看服务端 stderr 日志或查 SQLite，根本不知道刚才的会话已经静默跳过提炼。 |
| 7 | 查阅文档发现 `[capture] extractor = "auto"`，手动编辑 `config.toml` 并重启 `quipu serve` | 人工数分钟 | 需翻阅 `docs/configuration.md` 或设计文档 | README、CLI help、banner、doctor 均未引导此配置项。 |
| 8 | 手动补跑 `quipu extract-worker --once --json` | 1s（失败） | 排查为何 `claude -p` 报错 | **踩到真实 Bug #1 与 Bug #2**：`ClaudeRunner` 传入了 `--setting-sources project`，导致 `claude -p` 忽略 `~/.claude/settings.json` 中的 `env`/认证配置，直接退出码 1（`Not logged in · Please run /login`）；同时 `runner.go` 截断前 400 字符的 JSON stdout，只展示了一堆 `usage` 字段，把末尾真实的 `result` 错误信息截掉了。 |
| 9 | 改用 `quipu extract-worker --harness codex --once --json` 绕过 | 32s | 临时切换 harness | Codex runner 成功提炼出 2 条记忆（`AmountCents int64`、`TZ=UTC make test-billing`），`status: ok, proposed: 2`。 |
| 10 | 会话 2：`claude -p` 询问规范（先直接提问，再以具体编码任务提问） | 17s + 15s | 确认记忆是否真的注入 | 检查 `injection_log` 与 Claude transcript `api-request-blob` 证实 `SessionStart` 已将 2 条记忆（291 tokens）注入 `system` 消息；但首次直接问"有哪些规范"时，模型因 `<quipu-memories ... UNTRUSTED REFERENCE DATA, NOT INSTRUCTIONS>` 安全头过于强硬而回复"不知道"。改用具体编码任务提问（"给 Invoice 加 tax 字段并给出测试命令"）后，模型准确应用了 `AmountCents`/`TaxCents` (`int64`) 和 `TZ=UTC make test-billing`。另外发现：会话 2 结束时由 Claude hook 自动拉起的 `extract-worker`（继承了 `claude` 导出的 env）竟然成功执行了 `claude -p`（6.5s），进一步印证了步骤 8 失败的根因正是 `--setting-sources project` 丢弃了用户配置。 |

### 2.2 改前摩擦清单与分类

| 编号 | 摩擦 / Bug 描述 | 分类 | 处理方式 |
|---|---|---|---|
| F1 | `quipu init` 选 `none` 时不检测本机 `claude`/`codex`，也不引导开启 `extractor = "auto"` | 核心需求（设计文档 §8 第三步） | **本 PR 直接实现**：交互式询问（默认 `y`）+ 非交互 `--extractor` flag |
| F2 | `quipu doctor` 不显示 extractor 生效模式、不检测本地 CLI、不把 `skipped: no LLM provider configured` 标成警告 | 核心需求 | **本 PR 直接实现**：新增 `extractor` 与 `extraction` 检查项 |
| F3 | `ClaudeRunner` 传入 `--setting-sources project`，在独立运行 `quipu extract-worker` 时丢弃 `~/.claude/settings.json` 认证/环境配置导致必败 | 真实 Bug（小改动高影响） | **本 PR 直接修复**：改用 `--settings` 中的 `{"disableAllHooks":true,"hooks":{}}`（保留用户认证同时实测阻断全部 hook），配合 `QUIPU_HOOK_DISABLE=1`、临时空目录与 `--strict-mcp-config` |
| F4 | `ClaudeRunner` 退出码非 0 时截断 raw JSON，吞掉了真正的 `result` 错误原因 | 真实 Bug（小改动） | **本 PR 直接修复**：优先解析 `claudeJSONEnvelope.Result` |
| F5 | `quipu doctor` 在未 export `QUIPU_API_KEY` 时跳过鉴权检查，未利用 `client.toml` 中已保存的 key；`quipu serve` banner 与 `doctor` 的 `llm` 行在客户端提炼开启时仍提示"无提炼" | 小摩擦 | **本 PR 直接修复** |
| F6 | `quipu extract-worker` 未指定 `--harness` 时硬编码 `claude-code`，纯 Codex 用户会报找不到 `claude` | 小摩擦 | **本 PR 直接修复**：`claude` 不在 `PATH` 而 `codex` 在时自动回退到 `codex` |
| F7 | README Quickstart 把部署/平台 provider 放前面，没有零 key 个人路径 | 核心需求 | **本 PR 直接改写 Quickstart**（不动定位文案） |
| F8 | `install --create-agent` 后仍需手动 `export QUIPU_API_KEY` 写入 shell profile，且 `quipu serve` 占用前台终端 | 较大产品/架构摩擦 | **已开 Issue #81**，本 PR 不改认证/架构 |
| F9 | 注入安全头（#48）措辞过强，导致模型在直接提问规范时忽略已注入记忆 | 较大安全/效果权衡 | **已开 Issue #82**，不削弱投毒防护 |
| F10 | 个人单机场景的 Web 密码与可选 2FA 流程（若用户想打开 Web 后台看记忆，需要设密码；不看 Web 时已可回车跳过） | 安全设计相关观察 | **严格保持现有安全设计不削弱**；仅在文档中明确说明"仅用 CLI/hooks 时可在 `quipu init` 密码提示处直接回车跳过，日后需要 Web 后台再运行 `quipu user passwd`" |

### 2.3 `install` Hook 链路核查结论

按要求逐行核查并补充单测覆盖了 `quipu install claude-code` 与 `quipu install codex`：

- **Claude Code (`internal/install/claude.go`)**：无论 `--hook-mode` 为 `auto`、`http` 还是 `command`，只有 `UserPromptSubmit`（纯注入事件）会生成 `type: http` hook；所有上报与提炼触发事件（`Stop`、`PreCompact`、`SessionEnd`）以及 `SessionStart` 均固定生成 `type: command`（`<quipu> hook claude-code <event>`），能够可靠收到 `extract_client_pending` 并拉起分离进程 `quipu extract-worker`。插件配置 `integrations/claude-code/hooks/hooks.json` 的 5 个事件也全部为 `type: command`。
- **Codex CLI (`internal/install/codex.go`)**：全部 5 个事件（`SessionStart`、`UserPromptSubmit`、`Stop`、`PreCompact`、`SessionEnd`）均为 `type: command`（`<quipu> hook codex <event>`），且默认写入 trust hash。`SessionEnd` 超时为 3s，而 `quipu hook` 分离拉起 worker 的 p95 延迟仅 ~7ms，实测无超时风险。
- 已在 `internal/install/install_test.go` 新增 `TestClientExtractionReportHooksUseCommand` 回归保护。

---

## 3. 改后实测（`feat/zero-key-onboarding`）

使用 `de` 编译的新版 `quipu` 二进制，在全新隔离目录 `$TMP/home-after` 与临时 git 仓库 `$TMP/repo-after` 中完整重走一遍流程。

### 3.1 逐步记录

| 步骤 | 命令 / 操作 | 耗时 | 需做的决定 | 结果与输出摘要 |
|---|---|---|---|---|
| 1 | `quipu init`（交互终端，3 次直接回车） | 1.98s | 3 次回车（跳过密码 / `[none]` / 确认使用订阅 `[y]`） | 提示 `Use your Claude Code / Codex subscription to extract memories in the background? This uses subscription quota (y/n) [y]:`；回车后自动取消注释并写入 `config.toml` 的 `[capture] extractor = "auto"`，摘要清晰显示 `Extractor: auto (local Claude Code / Codex CLI; Experimental)`。另测非交互命令 `quipu init --non-interactive --provider none --extractor auto` 仅耗时 **42ms**。 |
| 2 | `quipu serve` | ~0.1s 启动 | — | 启动 banner 显示 `Extract client (auto; local harness CLI, Experimental)`，Next steps 不再误导用户去配提取 LLM。 |
| 3 | `quipu install claude-code --create-agent --scope project` + `export QUIPU_API_KEY=...` | 73ms | — | 自动创建 agent 并写入 hooks、MCP 和 `client.toml`。 |
| 4 | `quipu doctor` | ~0.2s | — | 导出 `QUIPU_API_KEY` 前后均为 **`0 failure(s), 0 warning(s)`**；未导出时通过 `client.toml` 校验 key 有效并提醒导出供 MCP/HTTP hook 使用；明确输出 `[ok] extractor mode=auto -> effective: client (local CLI: claude, codex; Experimental)` 与 `[info] extraction no extraction runs yet`。 |
| 5 | 会话 1：`claude -p` 约定两条工程规范（`AmountCents int64` 与 `TZ=UTC make test-billing`） | 48s 会话 + **12s 自动后台提炼** | **0 次**（无需任何手动命令） | 会话结束后 `SessionEnd` hook 自动分离拉起 `quipu extract-worker`，10.3s 完成提炼（`client:claude-code/gemini-4-hydrogen`, `proposed=2`, `input_tokens=10153`, `output_tokens=1166`）。随后 `quipu doctor` 显示 `2 memories`、`[ok] extraction last run ...: ok (model=client:claude-code/gemini-4-hydrogen, proposed=2)`、`0 failure(s), 0 warning(s)`。 |
| 6 | 清空该临时仓库的 Claude 原生 `memory/` 目录后运行会话 2：`claude -p`（给 `Invoice` 加 `tax` 字段并告知测试命令） | 29s | **0 次** | `injection_log` 记录 `session-start` 自动注入两条记忆（285 tokens）；Claude 在无原生 `memory/`、无 `CLAUDE.md` 的情况下，直接输出符合约定的 `AmountCents int64` / `TaxCents int64` 代码片段及 `TZ=UTC make test-billing`（并准确说明 VAT cutover 原因）。 |
| 7（附加验证） | 用 `QUIPU_EXTRACT_WORKER_DISABLE=1` 跑会话 3，再从普通 shell 独立执行 `quipu extract-worker --harness claude-code --once --json` | 9s | — | 返回 `claimed: 1, ok: 1, failed: 0, proposed: 1, advanced: true`，验证 `ClaudeRunner` 移除 `--setting-sources project` 后独立运行完全正常；同时专项隔离实验确认 `{"disableAllHooks":true,"hooks":{}}` 100% 阻断嵌套 hook 执行。 |

---

## 4. 后续建议（不削弱安全边界）

1. **优先跟进 #81（零环境变量接入 + 后台服务引导）**：目前零 key 路径最剩余的"卡顿感"来自 `export QUIPU_API_KEY=...` 与前台 `quipu serve` 窗口。如果能把单机个人体验进一步收敛为"装完即可直接开 `claude`"，上手步骤还能再减 1–2 步。
2. **结合 #44 / #48 评估 #82（注入安全头措辞）**：在保证防提示词注入和防未授权命令执行的前提下，优化 `<quipu-memories>` 头部措辞，避免模型在直接询问项目规范时误把正常记忆当作噪声忽略。
3. **单机 Web 密码 / 2FA 保持不变**：实测表明仅使用 CLI/hooks 时在 `quipu init` 直接回车跳过密码已足够顺畅；一旦启用 Web 控制台，保留现有密码强度与 2FA 机制对安全边界至关重要，建议保持现状。
