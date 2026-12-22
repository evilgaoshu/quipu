# Harness hooks 与 MCP 支持核实（issue #2）

> 状态：P0 调研 · 查阅与实测日期 2026-11-28
>
> 标注：**实测** = 本次在真实二进制上跑过并抓到了 stdin / 注入效果；**文档** = 只来自官方文档；**未知** = 文档没写、也没测。
>
> 实测版本：Claude Code 2.1.332、Codex CLI 0.172.0（本机），Gemini CLI 0.71.1（远程机 de，经测试网关的 Gemini 原生接口）。Cursor 和 Antigravity 本次没有可用的安装与账号，只核对了文档。

## 0. 实测方法

- 用同一个 Python hook 脚本挂到所有事件上，把 stdin JSON 原样追加到日志文件；在 `SessionStart` 注入"第一暗号 KNOT-42"，在"用户提交 prompt"事件注入"第二暗号 LOOM-7"，再让模型复述两个暗号，确认注入确实进了模型上下文。注入分别用纯 stdout 和 JSON `hookSpecificOutput.additionalContext` 两种方式各测一遍。
- 用一个约 80 行的 Python 标准库 MCP 服务端（Streamable HTTP，只回 `application/json`，不开 SSE），校验 `Authorization: Bearer <token>`，提供 `memory_search` 工具，返回"部署暗号 RIVER-9"。让模型调用它，确认 Bearer 头确实送到了服务端、工具结果确实回到了模型。
- 全程不动用户的全局配置：Codex 用临时 `CODEX_HOME`（复制了 `auth.json`，测完已删除）；Claude Code 用 `claude -p --settings <临时文件> --mcp-config <临时文件>`；Gemini CLI 在 de 上用临时 `HOME`。

## 1. 总表

### 1.1 生命周期事件

| 事件（Quipu 语义） | Claude Code | Codex CLI | Gemini CLI | Cursor | Antigravity |
|---|---|---|---|---|---|
| 会话开始 | `SessionStart` **实测**（`source`: startup / resume / compact 均实测到） | `SessionStart` **实测**（`source=startup`） | `SessionStart` **实测** | `sessionStart` 文档 | `SessionStart` 文档 |
| 用户提交 prompt | `UserPromptSubmit` **实测** | `UserPromptSubmit` **实测** | `BeforeAgent` **实测** | `beforeSubmitPrompt` 文档 | 无专门事件；`PreInvocation`（每次调模型前，带 `lastUserInput`）文档 |
| 工具调用前 | `PreToolUse` **实测** | `PreToolUse` **实测**（含 MCP 工具） | `BeforeTool` **实测** | `preToolUse` 文档 | `PreToolUse` 文档 |
| 工具调用后 | `PostToolUse` **实测** | `PostToolUse` **实测** | `AfterTool` **实测** | `postToolUse` 文档 | `PostToolUse` 文档 |
| 压缩前 | `PreCompact` **实测**（`/compact`，`trigger=manual`） | `PreCompact` 文档（`exec` 下没能触发自动压缩） | `PreCompress` **实测**（headless 下每轮都触发一次 `trigger=auto`，未必真的压缩） | `preCompact` 文档（只观察） | 无（文档） |
| 每轮结束 | `Stop` **实测**（含 `last_assistant_message`） | `Stop` **实测**（含 `last_assistant_message`） | `AfterAgent` **实测**（含 `prompt_response`） | `stop` 文档 | `Stop` 文档 |
| 会话结束 | `SessionEnd` **实测**（`-p` 退出时 `reason=other`） | `SessionEnd` **实测**（`exec` 退出时 `reason=other`） | `SessionEnd` **实测**（`reason=exit`） | `sessionEnd` 文档 | 无（文档） |

### 1.2 注入、输入与限制

| 能力 | Claude Code | Codex CLI | Gemini CLI | Cursor | Antigravity |
|---|---|---|---|---|---|
| 会话开始注入 | **实测**：纯 stdout 或 `hookSpecificOutput.additionalContext` 都生效 | **实测**：两种都生效，进模型时是一条 `developer` 消息 | **实测**：`additionalContext` 生效；headless 下被前置到 prompt，包在 `<hook_context>` 里，**尖括号被 HTML 转义** | 文档：`additional_context`；**官方确认的 bug：内容被丢弃，未见修复**（见 §5） | 文档：`injectSteps: [{systemMessage: …}]` |
| prompt 注入 | **实测**：同上 | **实测**：同上 | **实测**：`BeforeAgent` 返回 `additionalContext`（只对本轮生效） | **不支持**（`beforeSubmitPrompt` 只能放行 / 拦截） | 文档：`PreInvocation` 的 `injectSteps`（每次调模型前都会触发，需要自己按 `lastUserInput` 去重） |
| 会话 ID 字段 | `session_id` | `session_id`（另有 `turn_id`） | `session_id`，另有环境变量 `GEMINI_SESSION_ID` | `conversation_id`、`generation_id` | `conversationId` |
| transcript 路径 | `transcript_path`（JSONL） | `transcript_path`（rollout JSONL；`--ephemeral` 时为 `null`） | `transcript_path`（JSONL） | `transcript_path` | `transcriptPath`（JSONL） |
| cwd / 项目 | `cwd`；环境变量 `CLAUDE_PROJECT_DIR` | `cwd` | `cwd`；`GEMINI_PROJECT_DIR`、`GEMINI_CWD`，兼容 `CLAUDE_PROJECT_DIR` | `workspace_roots` | `workspacePaths` |
| hook 处理器类型 | `command`、**`http`（实测可用）**、`mcp_tool`、`prompt`、`agent` | `command`、**`mcp_tool`（实测可注入）** | 仅 `command` | `command`、`prompt` | 仅 `command` |
| 默认超时 | 600 s；`UserPromptSubmit` 30 s；`SessionEnd` 共享 1.5 s 预算（per-hook `timeout` 可放宽到 60 s） | 600 s；`SessionEnd` 1 s（最多 3 s） | 60 000 ms | 未写明 | 30 s |
| 注入大小限制 | 单个字符串 10 000 字符，超出存文件、只给 2 000 字符预览 | 约 2 500 token，超出存文件给预览；可用 `additionalContextLimit` 调整 | 未写明 | 未写明 | 未写明 |
| 失败行为 | 实测：HTTP hook 连不上时只打印一行错误，不阻塞 | 超时 / 非 0 退出不阻塞（文档）；`exit 2` 才阻塞 | 非 0、非 2 退出码只告警（文档） | 默认 fail open，可设 `failClosed`（文档） | 未写明 |
| 信任 / 审批 | 用 `--settings` 注入的 hooks 直接运行（实测） | **未信任的 hooks 在 `exec` 下静默跳过**（实测）；信任按 hook 哈希记录在 `config.toml` 的 `hooks.state`，TUI 里 `/hooks` 审批 | headless 需要受信任目录（实测，`GEMINI_CLI_TRUST_WORKSPACE=true`）；项目级 hooks 按指纹识别，变更后需重新确认（文档） | 未写明 | 未写明 |

### 1.3 配置位置、MCP 与打包

| | Claude Code | Codex CLI | Gemini CLI | Cursor | Antigravity |
|---|---|---|---|---|---|
| hooks 配置 | `~/.claude/settings.json`、`.claude/settings.json`、`.claude/settings.local.json`、插件 `hooks/hooks.json` | `~/.codex/hooks.json`、`.codex/hooks.json`（受信任项目）、`config.toml` 的 `[hooks]`、插件 `hooks/hooks.json` | `~/.gemini/settings.json`、`.gemini/settings.json` 的 `hooks`；扩展里的 `hooks/hooks.json` | `~/.cursor/hooks.json`、`.cursor/hooks.json`（`"version": 1`） | `~/.gemini/config/hooks.json`、`.agents/hooks.json`、插件 `hooks.json` |
| MCP 配置 | `.mcp.json`、`claude mcp add`、`--mcp-config` | `config.toml` 的 `[mcp_servers.<name>]`；项目级 `.codex/config.toml` | `settings.json` 的 `mcpServers` | `~/.cursor/mcp.json`、`.cursor/mcp.json` | `~/.gemini/config/mcp_config.json`、`.agents/mcp_config.json` |
| Streamable HTTP | **实测**（`"type": "http"`） | **实测**（`url = …`） | **实测**（`httpUrl`；`url` 是旧的 SSE） | 文档（`url`） | 文档（`serverUrl` 或 `url`；不支持 SSE） |
| Bearer 头 | **实测**：`"headers": {"Authorization": "Bearer ${VAR}"}`，环境变量会展开 | **实测**：`bearer_token_env_var = "VAR"`；也可 `http_headers` / `env_http_headers` | **实测**：`"headers": {"Authorization": "Bearer $VAR"}`，环境变量会展开（文档没写，实测可以） | 文档：`"Authorization": "Bearer ${env:VAR}"` | 文档：`headers`，未写环境变量展开 |
| MCP 工具审批 | `--allowedTools` / `permissions.allow` | **默认需要审批**：`exec` 下不配置会直接失败；配 `default_tools_approval_mode = "approve"` 或按工具设 `approval_mode` | `"trust": true` 跳过确认 | 用户确认 | 未配置的工具走 Ask 模式；`mcp(server/*)` 授权 |
| 插件 / 扩展打包 | 插件：`.claude-plugin/plugin.json` + `hooks/hooks.json` + `.mcp.json`，走 marketplace 安装 | 插件：`.codex-plugin/plugin.json` + `hooks/hooks.json` + MCP，`codex plugin add`；插件 hooks 同样要审批，hook 脚本内容变化后需重新审批 | 扩展：`gemini-extension.json`（含 `mcpServers`、`contextFileName`）+ `hooks/hooks.json`，`gemini extensions install <git url \| path>` | 插件（marketplace），插件 hooks 只支持 command，`CURSOR_PLUGIN_ROOT` | 插件：`hooks.json` + `mcp_config.json` |

## 2. Claude Code（实测）

**来源**：<https://code.claude.com/docs/en/hooks>（2026-11-28 查阅）；实测用 `claude -p --model haiku --settings … --mcp-config …`。

- 文档列出 34 个事件，与 Quipu 有关的是 `SessionStart`、`UserPromptSubmit`、`PreToolUse`、`PostToolUse`、`PreCompact`、`PostCompact`、`Stop`、`SessionEnd`，全部实测触发。
- **实测 stdin**（字段齐全，节选）：

  ```json
  {"session_id": "199cc711-…", "transcript_path": "~/.claude/projects/<cwd-slug>/<session_id>.jsonl",
   "cwd": "/…/proj", "hook_event_name": "UserPromptSubmit", "prompt_id": "a4d9…",
   "permission_mode": "default", "prompt": "Answer briefly: …"}
  ```

  - `SessionStart` 带 `source`（实测到 `startup`、`resume`，压缩后再触发一次 `compact`）。
  - `PreToolUse` / `PostToolUse` 带 `tool_name`、`tool_input`、`tool_use_id`，Post 另有 `tool_response`、`duration_ms`；MCP 工具名为 `mcp__<server>__<tool>`，另有 `mcp_server: {name, source}`。
  - `Stop` 带 `stop_hook_active`、`last_assistant_message`、`background_tasks`。
  - `PreCompact` 带 `trigger`（`manual` / `auto`）和 `custom_instructions`。
  - `SessionEnd` 带 `reason`（文档列出 `clear`、`resume`、`logout`、`prompt_input_exit`、`other`）。
- **注入**：`SessionStart` 和 `UserPromptSubmit` 的纯 stdout 与 `{"hookSpecificOutput": {"hookEventName": "...", "additionalContext": "..."}}` 都实测生效。transcript 里记录为 `attachment.type = "hook_success"`，模型收到的是 `SessionStart:startup hook success: <内容>` 形式的系统提醒。
- **HTTP hook（关键发现）**：`{"type": "http", "url": "http://127.0.0.1:…/hook/prompt", "headers": {"Authorization": "Bearer $TOKEN"}, "allowedEnvVars": ["TOKEN"], "timeout": 2}` 实测可用。Claude Code 把同样的 JSON POST 过去，响应体里的 `additionalContext` 照样注入；Bearer 头里的环境变量会展开；服务端没启动时只打印 `SessionEnd hook [...] failed: connect ECONNREFUSED`，会话不受影响。**也就是说 Claude Code 可以不启动 `quipu hook` 进程，直接连服务端**，冷启动开销为零。
- **MCP**：`.mcp.json` / `--mcp-config` 里 `{"type": "http", "url": "…", "headers": {"Authorization": "Bearer ${TEST_MCP_TOKEN}"}}`，实测 `${VAR}` 会展开，协议版本头 `MCP-Protocol-Version: 2025-11-25`，`tools/call` 的 `_meta` 带 `claudecode/toolUseId`。
- **打包**：插件里放 `hooks/hooks.json` 和 `.mcp.json`，路径里可用 `${CLAUDE_PLUGIN_ROOT}`；可以声明用户配置项，以 `CLAUDE_PLUGIN_OPTION_<KEY>` 环境变量传给 hook。

## 3. Codex CLI（实测）

**来源**：<https://developers.openai.com/codex/hooks>（308 跳转到 <https://learn.chatgpt.com/docs/hooks>）、<https://developers.openai.com/codex/mcp>（跳转到 <https://learn.chatgpt.com/docs/extend/mcp?surface=cli>），2026-11-28 查阅；`codex features list` 显示 `hooks = stable, true`、`plugin_hooks = removed`（插件 hooks 已并入正式功能）。

- **事件**：`SessionStart`、`UserPromptSubmit`、`PreToolUse`、`PermissionRequest`、`PostToolUse`、`PreCompact`、`PostCompact`、`SubagentStart`、`SubagentStop`、`Stop`、`Interrupt`、`PreModelRequest`、`PostModelRequest`、`SessionEnd`。实测触发了 `SessionStart`、`UserPromptSubmit`、`PreToolUse`（Bash 和 MCP 工具）、`PostToolUse`、`Stop`、`SessionEnd`。用 `-c model_auto_compact_token_limit=20000` 也没能在 `exec` 里触发自动压缩，`PreCompact` 只有文档依据。
- **配置格式**与 Claude Code 几乎相同（三层：事件 → matcher 组 → handler），放在 `$CODEX_HOME/hooks.json` 或 `config.toml` 的 `[hooks]` 里，`timeout` 单位为秒。
- **实测 stdin**：

  ```json
  {"session_id": "01a225d0-…", "turn_id": "01a225d0-2735-…", "transcript_path": "$CODEX_HOME/sessions/2026/11/28/rollout-…jsonl",
   "cwd": "/…/proj", "hook_event_name": "UserPromptSubmit", "model": "gpt-6.2-sol",
   "permission_mode": "bypassPermissions", "prompt": "…"}
  ```

  - `PostToolUse.tool_response` 对 Bash 是纯字符串（`"hi\n"`），对 MCP 是 `{"content": [...]}`，和 Claude Code 的结构不同，适配器要分别处理。
  - `SessionEnd` 只有 `reason: "other"`，不带 `turn_id` 和 `model`。
  - `--ephemeral` 时 `transcript_path` 为 `null`：提炼必须能接受"没有 transcript、只有 Stop 里的 `last_assistant_message` 和 UserPromptSubmit 里的 `prompt`"的情况。
- **注入**：`SessionStart` 和 `UserPromptSubmit` 的纯 stdout 与 `hookSpecificOutput.additionalContext` 都实测生效，rollout 里是一条独立的 `role: developer` 消息。文档还说 `PreToolUse` / `PostToolUse` / `SubagentStart` 也接受 `additionalContext`。
- **信任（安装器必须处理）**：没加 `--dangerously-bypass-hook-trust` 时，新 hooks 在 `codex exec` 下**静默不执行**，没有任何警告。信任状态按 hook 内容哈希存在 `config.toml` 的 `[hooks.state."<key>"] trusted_hash = …`；交互式 TUI 启动时会提示 "Hooks need review"，在 `/hooks` 里审批。`quipu install codex` 应该写完配置后明确提示用户打开一次 `codex` 去审批，`quipu doctor` 检查哈希是否已被信任。
- **`mcp_tool` hook（关键发现）**：handler 可以是 `{"type": "mcp_tool", "server": "quipu", "tool": "hook_inject", "input": {"prompt": "${prompt}"}}`。实测工具返回 `{"content": [{"type": "text", "text": "<hook 输出 JSON>"}], "structuredContent": {...}}` 时注入生效（直接返回普通文本会被判为 hook 失败）。它复用已建立的 MCP 连接，不需要另起进程；但 `SessionEnd` 不支持 `mcp_tool`，且 MCP 连不上时只是跳过。
- **MCP**：

  ```toml
  [mcp_servers.quipu]
  url = "http://127.0.0.1:7878/mcp"
  bearer_token_env_var = "QUIPU_API_KEY"
  default_tools_approval_mode = "approve"   # 或按工具：[mcp_servers.quipu.tools.memory_search] approval_mode = "approve"
  ```

  实测 Bearer 头正确送达，协议版本 `2025-06-18`。不配审批模式时，`exec` 下调用 MCP 工具直接失败（"requires approval, but approval policy is never"）。`tools/call` 的 `_meta["x-codex-turn-metadata"]` 带 `session_id`、`turn_id`、`model`，**Quipu 的 MCP 服务端可以据此把按需检索与 hook 会话关联起来**。
- **打包**：`.codex-plugin/plugin.json` + `hooks/hooks.json` + MCP 服务端声明；插件命令能拿到 `PLUGIN_ROOT`、`PLUGIN_DATA`，并兼容 `CLAUDE_PLUGIN_ROOT`、`CLAUDE_PLUGIN_DATA`，同一套 hook 脚本可以复用。

## 4. Gemini CLI（实测）

**来源**：<https://geminicli.com/docs/hooks/>、<https://geminicli.com/docs/hooks/reference/>、<https://geminicli.com/docs/tools/mcp-server/>、<https://geminicli.com/docs/extensions/reference/>（2026-11-28 查阅）。**注意：文档首页写明 Gemini CLI 已于 2026-06-18 对免费层和 Google One 用户由 Antigravity CLI 取代**，付费 API Key 用户仍可用。

- **事件**：`SessionStart`、`SessionEnd`、`BeforeAgent`、`AfterAgent`、`BeforeModel`、`AfterModel`、`BeforeToolSelection`、`BeforeTool`、`AfterTool`、`PreCompress`、`Notification`。实测触发了 `SessionStart`、`BeforeAgent`、`BeforeTool`、`AfterTool`、`PreCompress`、`AfterAgent`、`SessionEnd`。
- **实测 stdin**：通用字段 `session_id`、`transcript_path`、`cwd`、`hook_event_name`、`timestamp`；`BeforeAgent` 带 `prompt`；`AfterAgent` 带 `prompt`、`prompt_response`、`stop_hook_active`；`AfterTool` 带 `tool_response`、`mcp_context: {server_name, tool_name, url}`；`SessionEnd` 实测 `reason=exit`。hook 进程的环境变量里有 `GEMINI_SESSION_ID`、`GEMINI_PROJECT_DIR`、`GEMINI_CWD`、`CLAUDE_PROJECT_DIR`（兼容用）。
- **注入**：`hookSpecificOutput.additionalContext` 实测有效。headless（`-p`）下 SessionStart 的内容被前置到用户 prompt，变成 `<hook_context>&lt;quipu-memories&gt;…</hook_context>`，**尖括号被 HTML 转义**，所以 Quipu 的注入格式不能依赖 XML 标签，换行列表加文字说明更稳。stdout 必须只有 JSON（"Silence is Mandatory"），日志要写 stderr。
- **超时**：毫秒，默认 60 000。
- **信任**：headless 必须在受信任目录运行，否则直接退出（实测）；自动化场景用 `GEMINI_CLI_TRUST_WORKSPACE=true` 或 `--skip-trust`。
- **MCP**：`"mcpServers": {"quipu": {"httpUrl": "http://127.0.0.1:7878/mcp", "headers": {"Authorization": "Bearer $QUIPU_API_KEY"}, "trust": true}}`。实测 `$VAR` 在 `headers` 里会展开（文档只说 `env` 块会展开）。注意 `url` 字段是旧的 SSE 传输，Streamable HTTP 要用 `httpUrl`。工具结果会被 CLI 包进 `<untrusted_context>` 再交给模型。
- **打包**：扩展目录里放 `gemini-extension.json`（`mcpServers`、`contextFileName`、`settings` 可声明敏感配置项存进系统钥匙串）和 `hooks/hooks.json`，路径用 `${extensionPath}`。

## 5. Cursor（仅文档）

**来源**：<https://cursor.com/docs/agent/hooks>、<https://cursor.com/docs/context/mcp>（2026-11-28 查阅）；论坛 bug：<https://forum.cursor.com/t/sessionstart-hook-additional-context-is-never-injected-into-agents-initial-system-context/158452>。

- **事件**：`sessionStart`、`sessionEnd`、`beforeSubmitPrompt`、`preToolUse`、`postToolUse`、`postToolUseFailure`、`subagentStart/Stop`、`beforeShellExecution`、`afterShellExecution`、`beforeMCPExecution`、`afterMCPExecution`、`beforeReadFile`、`afterFileEdit`、`preCompact`、`stop`、`afterAgentResponse`、`afterAgentThought`、`workspaceOpen` 等。
- **配置**：`~/.cursor/hooks.json` / `.cursor/hooks.json`，`{"version": 1, "hooks": {"stop": [{"command": "…", "timeout": 30}]}}`；企业级 `/etc/cursor/hooks.json`。
- **输入**：通用 `conversation_id`、`generation_id`、`model`、`hook_event_name`、`cursor_version`、`workspace_roots`、`user_email`、`transcript_path`；`beforeSubmitPrompt` 带 `prompt`；`stop` 带 `status`、`loop_count`；`afterAgentResponse` 带 `text`。
- **注入**：只有 `sessionStart`（`additional_context`）、`postToolUse` / `postToolUseFailure`（`additional_context`）能加上下文；**`beforeSubmitPrompt` 不能注入**。而且 2026-04 有用户报告 `sessionStart` 的 `additional_context` 根本没进上下文，官方确认是 hook 与 composer 创建之间的时序 bug，帖子 2026-05 自动关闭，没有看到修复记录。`postToolUse` 也有类似反馈。**结论：Cursor 目前不能依赖 hook 注入。**
- **失败行为**：超时、崩溃默认放行，可以设 `failClosed: true`。
- **MCP**：`{"mcpServers": {"quipu": {"url": "http://127.0.0.1:7878/mcp", "headers": {"Authorization": "Bearer ${env:QUIPU_API_KEY}"}}}}`；支持 stdio、SSE、Streamable HTTP 和 OAuth（DCR）。
- **打包**：Cursor 插件 / marketplace；插件 hooks 只支持 command，`CURSOR_PLUGIN_ROOT` 指向安装目录。

## 6. Antigravity（仅文档）

**来源**：<https://antigravity.google/docs/hooks>、<https://antigravity.google/docs/mcp>（2026-11-28 查阅）。覆盖 Antigravity App、IDE 和 CLI 三种形态。

- **事件**：只有 `SessionStart`、`PreToolUse`、`PostToolUse`、`PreInvocation`、`PostInvocation`、`Stop`。**没有"用户提交 prompt""压缩前""会话结束"事件。**
- **配置**：`~/.gemini/config/hooks.json`（全局）、`.agents/hooks.json`（工作区）、插件里的 `hooks.json`。格式与其他家不同，外层以 hook 名为键：

  ```json
  {"quipu": {"SessionStart": [{"type": "command", "command": "quipu hook --harness antigravity session-start", "timeout": 5}],
             "Stop": [{"type": "command", "command": "quipu hook --harness antigravity stop"}]}}
  ```

- **输入**：camelCase：`conversationId`、`workspacePaths`、`transcriptPath`（`<app_data_dir>/brain/<conversationId>/.system_generated/logs/transcript.jsonl`）、`modelName`、`lastUserInput`；`Stop` 另有 `terminationReason`、`fullyIdle`。
- **注入**：`SessionStart`、`PreInvocation`、`PostInvocation` 返回 `{"injectSteps": [{"systemMessage": {"systemMessage": "…"}}]}`，注入的内容会留在历史里。要实现"按 prompt 注入"，只能在 `PreInvocation` 里比对 `lastUserInput` 是否变化，变化时才注入，否则每次调模型都会重复塞一遍。
- **超时**：秒，默认 30。
- **MCP**：`~/.gemini/config/mcp_config.json` 或 `.agents/mcp_config.json`，`{"mcpServers": {"quipu": {"serverUrl": "http://127.0.0.1:7878/mcp", "headers": {"Authorization": "Bearer …"}}}}`；远程只支持 Streamable HTTP；文档没提 headers 的环境变量展开，安装器可能要把 key 写成明文（文件权限 600）。
- **打包**：插件根目录放 `hooks.json` 和 `mcp_config.json`。
- **补充（2026-11-29 复查文档，v0.3 安装器据此实现，仍未实测）**：`PreToolUse` / `PostToolUse` 之外的事件，handler 直接放在事件键下（没有 `matcher` / `hooks` 分组），hook 可设 `"enabled": false`；stdin 的通用字段还有 `artifactDirectoryPath`，`Stop` 另有 `executionNum`、`error`，**payload 里没有事件名字段**，所以 `quipu hook antigravity <event>` 靠命令行参数识别事件；MCP 文档明确 `httpUrl` 不支持、`url` 也可用，仍未提 headers 里的环境变量展开。`quipu install antigravity` 只装 `SessionStart`（注入）和 `Stop`（上报），不装 `PreInvocation`；没有会话结束事件，提炼靠 `Stop` 时的累计量阈值和服务端空闲超时。

## 7. 对 Quipu 的结论与适配方案

### 7.1 内部事件映射

| Quipu 内部事件 | Claude Code | Codex CLI | Gemini CLI | Cursor | Antigravity |
|---|---|---|---|---|---|
| `session-start`（注入 pinned + auto） | `SessionStart` | `SessionStart` | `SessionStart` | `sessionStart`（bug，暂不依赖）→ 规则文件兜底 | `SessionStart` → `injectSteps` |
| `prompt`（按提问检索注入） | `UserPromptSubmit` | `UserPromptSubmit` | `BeforeAgent` | 不支持 → 靠 MCP | `PreInvocation`，`lastUserInput` 变化时才注入 |
| `turn-end`（上报会话片段） | `Stop` | `Stop` | `AfterAgent` | `stop` / `afterAgentResponse` | `Stop` |
| `pre-compact`（触发提炼） | `PreCompact` | `PreCompact` | `PreCompress`（headless 每轮都触发，必须按"未提炼量"判断，不能每次都提炼） | `preCompact` | 无 |
| `session-end`（触发提炼） | `SessionEnd`（预算 1.5 s，只入队） | `SessionEnd`（1 s，最多 3 s，只入队） | `SessionEnd` | `sessionEnd` | 无 → 服务端按空闲超时（如 30 分钟无新片段）自动结束 |

### 7.2 设计约束（由实测得出）

1. **`session-end` hook 只能入队，不能提炼。** Claude Code 的预算是 1.5 s，Codex 是 1 s。hook 只发一个"会话结束"事件，提炼在服务端 worker 里异步做。没有 SessionEnd 的 harness（Antigravity）由服务端按空闲超时收尾。
2. **会话片段不能只靠 transcript 文件。** Codex 的 `--ephemeral` 会话没有 transcript，各家 transcript 格式也都声明"不是稳定接口"。适配器优先读 transcript 增量（按 offset），读不到时退回到 hook 输入里的 `prompt`、`last_assistant_message` / `prompt_response`、`tool_input` / `tool_response`。
3. **注入文本不能依赖 XML 标签。** Gemini CLI 会把尖括号转义；Codex 和 Claude Code 都会再包一层自己的系统提醒。注入格式改成"一行说明 + 列表"，`<quipu-memories>` 标签只作为可选的装饰。
4. **注入要控制在约 2 000 字符以内。** Claude Code 单条上限 10 000 字符、超出只给 2 000 字符预览；Codex 默认约 2 500 token。设计里的 1 500 + 800 token 预算合适，但要按字符数再做一次硬截断。
5. **安装器要处理信任。** Codex 未审批的 hooks 静默跳过，Gemini 要求受信任目录。`quipu install` 写完配置后要提示审批步骤，`quipu doctor` 检查 hooks 是否真的会执行，比如检查 Codex 的 `hooks.state` 里有没有对应哈希，或者看服务端有没有收到过该 agent 的 hook 请求。
6. **MCP 工具审批要预先配好。** Codex 需要 `default_tools_approval_mode`，Gemini 需要 `trust: true`，Claude Code 需要 `permissions.allow`。只读工具（`memory_search`、`memory_get`、`project_list`）默认放行，写入类工具交给用户决定。
7. **hook 客户端可以省掉。** Claude Code 支持 `type: http` hook，Codex 支持 `type: mcp_tool` hook，两者都能直接打到常驻的 Quipu 服务端，不用每次启动进程。`quipu hook <event>` 作为 Gemini CLI、Antigravity、Cursor 以及旧版本的统一入口保留。

### 7.3 适配优先级与集成方案

| 优先级 | Harness | 集成方案 |
|---|---|---|
| **P0（v0.1）** | Claude Code | 插件：`hooks/hooks.json` 用 `type: http` 直连 `http://127.0.0.1:<port>/v1/hooks/claude-code/<event>`，Bearer 走 `allowedEnvVars`；`.mcp.json` 配 Streamable HTTP + `${QUIPU_API_KEY}`。`quipu hook` 作为 `command` 型后备（旧版本或远程服务端需要代理时用）。 |
| **P1（v0.1 末或 v0.2）** | Codex CLI | `quipu install codex` 写 `~/.codex/hooks.json`（`command` 型调用 `quipu hook --harness codex <event>`）+ `[mcp_servers.quipu]`（`bearer_token_env_var`、只读工具 `approval_mode = "approve"`）。之后可以出 Codex 插件包，复用 Claude Code 的 hook 脚本（`CLAUDE_PLUGIN_ROOT` 兼容）。可选优化：注入改用 `mcp_tool` hook 省掉进程启动。上线前补测 `PreCompact`（交互式 `/compact`）。 |
| **P2（v0.3）** | Gemini CLI | 扩展包：`gemini-extension.json`（`mcpServers.quipu.httpUrl` + headers）+ `hooks/hooks.json`（`SessionStart`、`BeforeAgent` 注入；`AfterAgent` 上报；`PreCompress` 和 `SessionEnd` 入队）。因为它正在被 Antigravity 取代，投入控制在"配置模板 + 一个适配器"。 |
| **P2（v0.3）** | Antigravity | `~/.gemini/config/hooks.json`：`SessionStart` 注入；`PreInvocation` 在 `lastUserInput` 变化时注入；`Stop` 上报；服务端空闲超时收尾。MCP 写 `mcp_config.json`。先做配置片段，实测后再考虑插件。 |
| **P3（v0.3，仅 MCP）** | Cursor | MCP（`url` + `${env:QUIPU_API_KEY}`）+ 规则文件兜底：`quipu install cursor` 生成 `.cursor/rules/quipu.mdc`，引导模型先调 `memory_search`，可选在 `workspaceOpen` 或 `stop` hook 里刷新 pinned 记忆。`stop` / `afterAgentResponse` hook 上报片段、做提炼。等官方修好 `sessionStart` 注入后再启用自动注入。 |

### 7.4 未验证、后续补测

- Codex 的 `PreCompact` / `PostCompact`（需要交互式 `/compact`）、`SessionStart` 的 `resume` / `compact` 来源。
- Codex 的 `mcp_tool` hook 输出到底以 `text` 还是 `structuredContent` 为准（本次两者都给了）。
- Cursor 和 Antigravity 全部内容（需要安装和账号）。
- Claude Code 项目级 `.claude/settings.json` 里的 hooks 是否要求先确认工作区信任（本次只测了 `--settings`）。

### 7.5 技能记录调研（#102，2026-12-22）

- **Claude Code**：agent 调用技能会生成 `assistant` 下的 `tool_use`（`name: "Skill"`，`input: {"skill", "args"}`）；用户输入 `/xxx` 会生成 `user` 下的 `<command-name>` / `<command-args>` 文本（内置命令 `/clear`、`/model` 等格式相同，需对照本机 `.claude/skills/<name>/SKILL.md` 与 `.claude/commands/<name>.md` 过滤）。transcript 中不保证含技能正文，正文哈希由 hook 客户端读本机文件计算。
- **Codex CLI**：检查仓库内 `codex_0.173.0.jsonl` 固件与公开资料，rollout JSONL 没有专用的 `Skill` 工具调用，也没有结构化的用户技能调用标记。可用技能仅作为元数据列在 `developer` 消息的 `host_skills.instructions` 中（不是调用事件），实际使用时通过普通 shell/exec 读取 `SKILL.md`。用户输入的 `$skill` 容易与环境变量（如 `$HOME`）混淆，因此当前不对 Codex 做猜测性技能提取。
