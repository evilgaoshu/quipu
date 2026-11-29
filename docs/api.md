# Quipu REST API（v1 契约）

> 状态：认证、Project、Memory、审核、Agent 部分已按实现定稿（M3）；检索、设置两节由检索 agent 定稿；Hooks 与会话一节按 M4 实现定稿。Web UI、检索、hooks 各方以本文件为准；改动契约必须同步更新本文件。
> 领域对象的 JSON 形状以 `internal/domain` 的 json tag 为准（Memory、MemoryVersion、Project、Binding、Agent、APIKey 等）。curl 示例见 [`api-examples.md`](api-examples.md)。

## 通用

- 前缀 `/v1`，请求和响应都是 JSON（UTF-8）。请求体拒绝未知字段，上限 1 MiB。
- 认证二选一（Bearer 优先）：
  - `Authorization: Bearer qp_…`（Agent API Key）。
  - Web 会话 Cookie `quipu_session`（HttpOnly、SameSite=Lax、Path=/；HTTPS 请求、`X-Forwarded-Proto: https`、`server.public_url` 为 https 或配置 `auth.cookie_secure = true` 时带 Secure）。用 Cookie 认证的**非 GET/HEAD/OPTIONS 请求**必须带 `X-CSRF-Token` 头，值来自 login 或 `/v1/auth/me` 的 `csrf_token`（与会话绑定，每个会话一个）。缺失或不匹配返回 403 `csrf_failed`。
  - Cookie 只在 `/v1/*` 上有效，`/mcp` 只接受 API Key。
- 错误：`{"error":{"code":"...","message":"..."}}`，`code` 取值与 HTTP 状态：

  | code | 状态 | 说明 |
  |---|---|---|
  | `invalid_argument` | 400 | 参数校验失败 |
  | `invalid_json` | 400 / 415 | JSON 语法错、未知字段、Content-Type 不是 JSON |
  | `unauthenticated` | 401 | 没有或无效的凭据、会话过期 |
  | `forbidden` | 403 | 可见但无权限（如 agent 调用仅限用户的接口） |
  | `csrf_failed` | 403 | Cookie 认证的写请求缺少或带错 `X-CSRF-Token` |
  | `not_found` | 404 | 不存在**或不可见**（不泄露存在性） |
  | `conflict` | 409 | 重名、乐观并发冲突、状态不允许（如审核已处理） |
  | `method_not_allowed` | 405 | 带 `Allow` 头 |
  | `payload_too_large` | 413 | |
  | `rate_limited` | 429 | 登录失败过多，带 `Retry-After`（秒） |
  | `internal` | 500 | 不含细节 |

- 列表：统一为 `{"items":[...]}`；可分页的列表接受 `?limit=50&cursor=<opaque>`（`limit` 默认 50、最大 200），响应 `{"items":[...],"next_cursor":"..."}`，没有下一页时省略 `next_cursor`。cursor 是不透明字符串，原样回传。
- 时间：RFC 3339 UTC（毫秒精度）。
- 乐观并发：`PATCH /v1/memories/{id}` 可带 `expected_version`，不匹配返回 409 `conflict`。
- 需要审核的修改返回 **202** `{"memory":Memory,"review":Review}`：`memory` 是未改动的当前状态（新建时为 `status=pending` 的记忆），`review` 是 `internal/domain.Review`。触发条件：agent 修改/归档/删除/恢复 `trust=human` 的记忆；或 Project 开启 `agent_write_review` 时 agent 新建记忆。
- 主体（principal）：`{"type":"user|agent","user_id","username","is_admin","agent_id?","agent_name?","key_id?"}`。

## 认证

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/v1/auth/login` | 公开。`{"username","password"}` → 200 `{"user":User,"csrf_token":"...","expires_at":"..."}`，设置 Cookie。用户名不区分大小写；失败一律 401 `invalid username or password`。按客户端 IP（突发 20 次，约每 6 秒恢复 1 次）和用户名（突发 10 次，约每 30 秒恢复 1 次）限速失败次数，超限 429 |
| POST | `/v1/auth/logout` | 公开（总能清掉失效的 Cookie）；会话仍有效时需要 `X-CSRF-Token`。删除会话并清 Cookie，204 |
| GET | `/v1/auth/me` | `{"principal":Principal,"user?":User,"agent?":Agent,"csrf_token?":"...","session_expires_at?":"..."}`；`csrf_token` 只在 Cookie 认证时返回 |
| POST | `/v1/auth/password` | 仅用户。`{"old_password","new_password"}` → 204。旧密码错 403；新密码至少 8 个字符、最多 256。成功后该用户的**其他**会话全部失效，当前会话保留 |

会话：随机 token 只存 SHA-256；空闲超时 `auth.session_idle`（默认 7 天，每次请求滑动续期，最多每分钟写一次库），绝对有效期 `auth.session_max_age`（默认 30 天，Cookie 的 Max-Age 与之相同）。过期会话每小时清理一次。密码用 argon2id（m=19 MiB、t=2、p=1，PHC 格式，参数随哈希存储）。

CLI：`quipu init` 在管理员没有密码时交互询问（可留空跳过），或用 `--password-stdin` 从标准输入第一行读取；`quipu user passwd [username] [--password-stdin]` 设置密码并注销该用户所有会话。

## Project

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/v1/projects` | 当前主体可见的 project（含已归档）：`{"items":[ProjectAccess]}` |
| POST | `/v1/projects` | 仅用户。`{"name","kind?":"personal","team_id?","description?","bindings?":[Binding 请求]}` → 201 ProjectAccess。同一属主下未归档项目名唯一（不区分大小写），重名 409。`kind=team` 需要 `team_id` 且是该团队 owner/admin（团队功能留给 v0.2） |
| GET | `/v1/projects/{id}` | ProjectAccess |
| PATCH | `/v1/projects/{id}` | 需管理权。`{"name?","description?"}` → ProjectAccess |
| POST | `/v1/projects/{id}/archive`、`/unarchive` | 需管理权，→ ProjectAccess。归档后有效权限只剩 `read` |
| GET | `/v1/projects/{id}/settings` | 可见即可读（hooks 用 agent key 读取）→ Settings |
| PUT | `/v1/projects/{id}/settings` | 需管理权。Settings 的任意子集，**整体替换**：省略的字段恢复为该 kind 的默认值 → Settings |
| GET | `/v1/projects/{id}/bindings` | `{"items":[Binding]}` |
| POST | `/v1/projects/{id}/bindings` | 需管理权。Binding 请求 → 201 Binding；重复 409 |
| DELETE | `/v1/projects/{id}/bindings/{binding_id}` | 需管理权，204 |

- **ProjectAccess**：`{"project":Project,"perms":["read",...],"can_manage":true}`。`perms` 是当前主体的有效权限；`can_manage` 表示可改设置、绑定、归档（personal 的属主、team 的 owner/admin；agent 永远为 false）。
- **管理权**只属于用户；agent 调用返回 403，看不到的 project 返回 404。
- **Settings**（解析后的有效值）：

  | 字段 | 类型 | personal 默认 | team 默认 | 说明 |
  |---|---|---|---|---|
  | `inject_budget_tokens` | int | 1500 | 1500 | SessionStart 注入的 token 上限（1–100000） |
  | `prompt_budget_tokens` | int | 800 | 800 | 每次提问注入的 token 上限（1–100000） |
  | `auto_inject_limit` | int | 8 | 8 | 每次注入最多几条 `mode=auto` 记忆（1–100） |
  | `extraction` | `on\|review\|off` | `on` | `review` | 自动提炼：直接入库 / 进审核队列 / 关闭 |
  | `agent_write_review` | bool | false | false | agent 显式写入（`memory_add`、POST memories）是否先进审核 |
  | `inject_trust` | `any\|human` | `any` | `human` | 自动注入给他人的最低信任级别（agent 自己写的记忆注入给自己的属主不受限） |

  存储在 `projects.settings` JSON 列（`domain.ProjectSettings`，只存覆盖项）。服务端读取用 `a.Projects.Policy(ctx, p, projectID)` 或 `project.Settings.Policy(project.Kind)` 得到 `domain.Policy`（字段 `AutoCapture`、`AutoCaptureReview`、`AgentWriteReview`、`InjectMinTrust`、`SessionStartBudget`、`PromptBudget`、`AutoInjectLimit`）。
- **Binding**：`{"id","project_id","type":"git_remote|path","pattern","created_at"}`。请求体 `{"type","pattern"}`：`git_remote` 的 pattern 接受任意 remote 写法并规范化为 `host/org/repo`（`repo` 是 `git_remote` 的别名，`value` 是 `pattern` 的别名）；`path` 是绝对路径前缀（匹配该目录及子目录），可含 glob（`path.Match` 语法，匹配目录或其任一上级）。没有绑定的 project 是全局的。草案中的 `default` 类型取消：MCP `memory_add` 的默认 project 规则见下文。

## Memory

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/v1/projects/{id}/memories` | 需 read。过滤：`kind`、`mode`、`trust`、`status`（默认 `active`；`all` 为全部；agent 永远看不到 `deleted`）、`q`（关键词，走 FTS5，词之间 AND，结果仍按更新时间排序；相关性检索用 `/v1/search`）；多值用逗号或重复参数（`?kind=fact,note`）。按 `updated_at` 倒序，keyset 分页 → `{"items":[Memory],"next_cursor?"}` |
| POST | `/v1/projects/{id}/memories` | 需 write。`{"content","kind","mode?":"auto","scope?":{"repos","paths","tags"},"source?":{"harness","repo","branch","cwd","excerpt"},"expires_at?","reason?"}` → 201 Memory；需要审核时 202。用户写入 `trust=human`，agent 写入 `trust=agent` 且 `source.agent_id` 为调用者 |
| GET | `/v1/memories/{id}` | 需 read。Memory |
| PATCH | `/v1/memories/{id}` | 需 update。`{"content?","kind?","mode?","scope?","reason?","expected_version?"}` → 200 Memory（版本 +1）；agent 改 `trust=human` 的记忆返回 202。用户修改会把 `trust` 置为 `human` |
| POST | `/v1/memories/{id}/archive` | 需 update。`{"reason?"}`（可无请求体）→ 200 Memory / 202；已归档 409 |
| POST | `/v1/memories/{id}/delete` | 需 delete。软删除 `{"reason?"}` → 200 Memory / 202；可用 restore `{"version":0}` 撤销 |
| DELETE | `/v1/memories/{id}` | **仅用户**（agent 即使有 delete 权限也是 403）且需 delete。硬删除：同时删除版本和审核项，审计日志只留不含正文的记录。可选 `?reason=`。204 |
| GET | `/v1/memories/{id}/versions` | 需 read。`{"items":[MemoryVersion...]}`，新的在前 |
| POST | `/v1/memories/{id}/restore` | 需 update（撤销软删除还需 delete）。`{"version":N,"reason?"}`，`0` 表示恢复到最近一个未删除的版本（撤销软删除）。恢复本身产生新版本 → 200 Memory / 202 |
| POST | `/v1/memories/{id}/confirm` | 仅用户，需 update。`{"reason?"}`（可无请求体）→ Memory：`trust` 变为 `human` 并记一个 `confirm` 版本；已是 human 时不变。`status=pending` 的记忆返回 409（请走审核） |

- 版本操作 `op`：`create`、`update`、`archive`、`restore`、`delete`、`approve`（审核通过的新增）、`confirm`、`reject`（审核驳回的新增）。
- 内容上限 4000 字符；`kind`：`fact|preference|decision|procedure|note`；`mode`：`pinned|auto|manual`。

## 审核

审核只由**能管理该 project 的用户**进行（personal 属主、team owner/admin）；agent 调用一律 403，看不到的审核项 404。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/v1/reviews` | `?status=pending|approved|rejected|superseded|all`（默认 pending）`&project_id=&memory_id=&limit=&cursor=`，新的在前 → `{"items":[ReviewView],"next_cursor?"}` |
| GET | `/v1/reviews/{id}` | ReviewView |
| POST | `/v1/reviews/{id}/approve` | `{"note?","edited_content?"}`（可无请求体）→ `{"review":ReviewView,"memory":Memory}`。应用提议，记忆变为 `trust=human`，版本 +1，执行者记为审核人。`edited_content` 只适用于 `add`、`update`，替换提议的正文。已处理的审核 409 |
| POST | `/v1/reviews/{id}/reject` | `{"note?"}` → `{"review","memory"}`。驳回 `add` 时该待审核记忆被软删除（`op=reject`，属主可恢复）；其他动作记忆不变 |

- **ReviewView**：`{"id","project_id","memory_id","action":"add|update|archive|delete|restore","proposed":{...},"base_version","current":Memory?,"stale":false,"proposed_by":Actor,"proposer_name?","session_id?","reason","status","decided_by?","decided_at?","decision_note?","created_at"}`。
  - `proposed` 是提议的字段（`content`、`kind`、`mode`、`scope`、`status`、`version`）；`action=add` 时填入待审核记忆的 `content/kind/mode/scope`。
  - `current` 是记忆现在的状态；`stale=true` 表示提议之后记忆又被改过（批准时提议的字段覆盖在当前状态上）。
  - `Actor` 是 `{"type":"user|agent|system","id"}`；`proposer_name` 是 agent 名称。
- 202 响应里的 `review` 是 `internal/domain.Review`（字段 `op`、`proposer`），详情用 `GET /v1/reviews/{id}` 取 ReviewView。

## Agent

除了 agent 读取**自己**（`GET /v1/agents`、`GET /v1/agents/{self}`），所有接口**仅限用户**：agent key 不能管理 agent、key、grant（403）。别人的 agent 一律 404。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/v1/agents` | `{"items":[Agent]}`（用户：自己名下的；agent：只有自己） |
| POST | `/v1/agents` | `{"name","description?","harness?"}` → 201 Agent；同一用户下重名 409 |
| GET | `/v1/agents/{id}` | Agent |
| PATCH | `/v1/agents/{id}` | `{"name?","description?","harness?","disabled?"}` → Agent。`disabled=true` 立即使该 agent 的所有 key 失效，`false` 恢复 |
| DELETE | `/v1/agents/{id}` | 永久删除 agent 及其 key、grant、harness 会话；它写的记忆保留（`source.agent_id` 置空）。204 |
| GET | `/v1/agents/{id}/keys` | `{"items":[APIKey]}`（只有元数据：`id`、`name`、`prefix`、`created_at`、`last_used_at`、`expires_at`、`revoked_at`） |
| POST | `/v1/agents/{id}/keys` | `{"name?","expires_at?"}`（可无请求体）→ 201 `{"key":"qp_…（只返回这一次）",...APIKey}` |
| DELETE | `/v1/agents/{id}/keys/{key_id}` | 吊销（立即生效，幂等）。204 |
| GET | `/v1/agents/{id}/grants` | `{"items":[{"agent_id","project_id","perms":[...],"effective":[...],"created_at","updated_at"}]}`，`effective` = grant ∩ 属主角色权限 |
| PUT | `/v1/agents/{id}/grants` | `{"grants":[{"project_id","perms":["read","inject","write","update","delete"]}]}`（也接受裸数组）。**整体替换**：未列出的 grant 删除；同一事务内完成，任一项无效则全部不变。只能授权属主有角色的 project（否则 404/403）→ 同 GET |

## MCP 工具（`/mcp`）

Streamable HTTP，无状态，`Authorization: Bearer qp_…`。工具错误（无权限、不存在、参数无效、项目有歧义）以 `isError` 结果返回，文本即原因。

| 工具 | 权限 | 说明 |
|---|---|---|
| `project_list(repo?, cwd?)` | — | 可访问的 project、有效权限、绑定；给了 `repo`/`cwd` 时额外返回 `default_write_project`（`memory_add` 不指定 project 时会写入哪里）或 `default_write_error` |
| `memory_get(id, include_history?)` | read | 正文、来源、版本号；`include_history` 返回版本历史（新的在前） |
| `memory_add(content, kind, mode?, project?, scope?, repo?, cwd?, branch?, session_id?, reason?)` | write | → `{"status":"created|pending_review|duplicate","memory","project":{"id","name","reason"},"review_id?","message"}`。同一 project 内已有正文相同（忽略大小写和空白）的 active/pending 记忆时不写入，返回 `duplicate` |
| `memory_update(id, reason, content?, kind?, mode?, scope?, expected_version?)` | update | `reason` 必填。`trust=human` 的记忆进入审核：`status=pending_review`，记忆不变 |
| `memory_archive(id, reason)` | update | `reason` 必填；`trust=human` 的记忆进入审核 |
| `memory_search(...)` | read | 检索 agent 负责 |

`memory_add` 不指定 `project` 时的选择规则（`service.ProjectService.ResolveWriteTarget`，hooks / 提炼也可复用）：

1. 确定工作上下文：工具参数 `repo`、`cwd`、`branch` 优先；其次请求 `_meta` 中的 `quipu/repo`、`quipu/cwd`、`quipu/branch`；再次用 harness 会话 id（参数 `session_id`，或 `_meta` 的 `quipu/session_id`、`session_id`，或 Codex 的 `_meta["x-codex-turn-metadata"].session_id`）在 hooks 记录的 `sessions` 表中查本 agent 的会话，取其 repo/cwd/branch，并把记忆的 `source.session_id` 关联到该会话。
2. 在调用者有 write 权限的（未归档）project 中，绑定与上下文匹配的恰好一个 → 选它。
3. 否则，可写 project 只有一个 → 选它。
4. 否则，可写且没有绑定的（全局）project 只有一个（通常是默认的 `personal`）→ 选它。
5. 否则报错，列出候选 `name (id …; 绑定)`，要求显式传 `project`（id 或名称）。

## 检索（检索 agent）

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/v1/search` | Agent 和用户均可，需要 project 的 read 权限。`{"query","project_ids?":[],"kinds?":[],"limit?":10}`（limit 1–50，query ≤ 2000 字符）→ `{"mode":"hybrid|keyword","items":[{"memory":Memory,"score":0.0,"signals":{"fts_rank":1,"vector_rank":3,"vector_score":0.81}}],"notice?":"..."}` |
| GET | `/v1/index/status` | 仅用户。`{"provider","model","dim","total","indexed","pending","failed","rebuilding":false,"serving":"gemini/gemini-embedding-2@768","spaces":[{"id","model":{"provider","model","dim"},"status":"building|active|retired","vectors"}]}` |
| POST | `/v1/index/rebuild` | 仅管理员用户；body 可省略，`{"force":true}` 表示全部重新计算（默认只补缺失和过期的向量）→ 202 `{"job_id":12,"queued":true}` |

- `project_ids` 为空表示主体可读的全部 project；指定了不可读的 project 返回 404。
- 只返回 `status=active` 的记忆；结果在返回前回到 SQLite 复核状态和权限，被过滤掉的记忆不占 `limit`。
- `mode=hybrid`：向量检索 + FTS5（AND 语义），RRF 融合（`[search]` 配置 `rrf_k`=60、`vector_weight`=1.0、`fts_weight`=0.5）；FTS 无结果时等于纯向量排序。`mode=keyword`：没有配置 embedding，或者查询 embedding 失败/超时（此时带 `notice`）。关键词模式下 AND 结果不足时补充部分词命中的结果，signals 带 `"fts_partial":true`。
- signals：`fts_rank`、`vector_rank` 从 1 开始，没有命中该路时省略；`vector_score` 是余弦相似度。
- 每次检索会更新返回记忆的 `use_count` 和 `last_used_at`。
- MCP 工具 `memory_search(query, projects?, kinds?, limit?)`：`projects` 可以是 id 或名称，输出 `{"mode","results":[{"memory","project_name","score","signals"}],"notice?"}`。

## 设置（检索 agent）

均为**仅管理员用户**（Web 会话或用户主体）；Agent API Key 返回 403。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/v1/settings/providers` | `{"llm":{"provider":"openai|gemini|none","base_url","model","max_tokens","api_key_set":true,"source":"config|database|none","error?":"..."},"embedding":{"provider","base_url","model","dim","api_key_set","source","error?"}}`，**从不返回 api_key 明文** |
| PUT | `/v1/settings/providers` | `{"llm?":{...},"embedding?":{...}}`，每项字段同 GET（只读字段 `api_key_set`、`source`、`error` 可回传，会被忽略），可带 `api_key`：省略表示不修改，空串表示清除（回落到配置文件/环境变量的 key）。`provider:"none"` 关闭该功能。校验失败返回 400，不做任何修改。成功返回同 GET |
| POST | `/v1/settings/providers/test` | `{"kind":"llm|embedding"}` → `{"ok":true,"latency_ms":123,"detail":"..."}`（用当前生效的设置调用一次） |

- 优先级：数据库中的设置（本接口写入）覆盖 `config.toml` 和 `QUIPU_*` 环境变量；数据库里没有 key 时使用配置中的 key。配置/环境变量里的 key 不会写入数据库。
- 数据库中的 API Key 用 AES-256-GCM 加密，主密钥来自 `QUIPU_SECRET_KEY`（32 字节，base64 或 hex），否则为数据目录下的 `secret.key`（首次保存 key 时生成，权限 0600）。每次修改写一条审计日志（`settings.provider.update`，不含 key）。
- 修改 embedding 模型（provider、model 或 dim 任一变化）后，新模型的向量写到新的空间，后台重建完成后原子切换；重建期间旧模型继续服务检索。旧向量保留到 `quipu reindex --prune`。

## Hooks 与会话（M4）

### `POST /v1/hooks/{harness}`

`harness` = `claude-code` | `codex` | `gemini-cli`。**只接受 Agent API Key**（用户主体 403）。请求体就是 harness 原样的 hook 输入 JSON（`session_id`、`transcript_path`、`cwd`、`hook_event_name`、`prompt`、`last_assistant_message` / `prompt_response`、`source`、`reason`、Codex 的 `turn_id`、`model` …，未知字段忽略），上限 4 MiB。所以 Claude Code 的 `type: http` hook 可以直接 POST 到这里。`quipu hook` 客户端会再附加一个 `quipu` 字段：

```json
"quipu": {"client": "quipu-hook/0.1.0", "repo": "github.com/org/repo", "branch": "main", "root": "/abs/repo",
          "transcript": true, "offset_from": 1200, "offset_to": 5310,
          "messages": [{"role": "user|assistant|tool", "content": "…（已在本地脱敏）", "at": "…"}],
          "redactions": ["aws_access_key"]}
```

按 `hook_event_name` 分派到内部事件：

| 内部事件 | Claude Code / Codex | Gemini CLI | 服务端动作 |
|---|---|---|---|
| `session-start` | `SessionStart` | `SessionStart` | 建/更新会话并绑定 project，返回会话开始注入 |
| `prompt` | `UserPromptSubmit` | `BeforeAgent` | 记下 prompt（无 transcript 时兜底用），返回 prompt 注入 |
| `turn-end` | `Stop` | `AfterAgent`、`PreCompress` | 存片段；未提炼量 ≥ `[capture] extract_tokens`（默认 8000）才入队提炼（去抖） |
| `pre-compact` | `PreCompact` | — | 存片段并入队提炼 |
| `session-end` | `SessionEnd` | `SessionEnd` | 存片段、结束会话、入队提炼 |

其他事件（`PreToolUse` 等）返回 200 `{}`。会话以 (agent, harness, `session_id`) 为键；repo/branch 取 `quipu` 字段，没有时如果请求来自本机回环地址，服务端自己从 `cwd` 读 `.git`。片段来源：`quipu.transcript=true` 时用 `messages`（按 `offset_to` 去重，重发的片段不会存两次）；否则用记下的 prompt + `last_assistant_message` / `prompt_response`。所有片段落库前在服务端再脱敏一次；会话绑定的 project 都关闭了提炼（`extraction=off`）时不存原文。

**响应**：

- 没有 `quipu` 字段（http hook）：直接是 harness 能识别的 JSON。有注入内容时 `{"hookSpecificOutput":{"hookEventName":"UserPromptSubmit","additionalContext":"<quipu-memories …>…"}}`，否则 `{}`。
- 有 `quipu` 字段或 `?client=1`：`{"output": <上面的 JSON 或 null>, "session_id", "last_event_offset", "appended", "extract_queued", "injected", "server_ms"}`，客户端把 `output` 原样打到 stdout。

注入失败时服务端只记日志、返回空注入（fail open）；认证或参数错误照常返回 4xx（客户端静默放行）。

### `GET /v1/sessions`

用户看自己名下所有 agent 的会话，agent 只看自己的。`?agent_id=&limit=&cursor=`，按 `last_seen_at` 倒序，keyset 分页 → `{"items":[SessionView],"next_cursor?"}`。

**SessionView**：`{"id","agent_id","agent_name","harness","external_id","repo","branch","cwd","project_id?","personal_project_id?","meta","started_at","last_seen_at","ended_at?","last_event_offset","extracted_seq","last_extracted_at?","events":{"count","max_seq","tokens","unextracted_count","unextracted_tokens","unextracted_user_messages"},"injections":N}`。`project_id` 接收仓库知识，`personal_project_id` 接收用户偏好（可能是同一个）。

### `GET /v1/sessions/{id}`

SessionView 加上 `injection_log`（同下）、`extraction_runs`（新的在前），`?events=true` 时加 `fragments`（已脱敏的片段，`[{"seq","role","content","tokens","created_at"}]`；`retain="none"` 或过了保留期就没有了）。看不到的会话 404。

**ExtractionRun**：`{"id","session_id","agent_id","status":"ok|failed|skipped","from_seq","to_seq","chunks","llm_calls","model","input_tokens","output_tokens","duration_ms","proposed","results":[Outcome],"error?","created_at"}`。`Outcome`：`{"op":"add|update|archive","action":"created|pending_review|update_proposed|archive_proposed|duplicate|skipped","memory_id?","review_id?","project_id?","kind?","mode?","content","reason","note?","redactions?"}`，`note` 说明跳过、重复或强制审核的原因（如 `suggested pinned`、`possible conflict with m:… (similarity 0.87)`）。

### `GET /v1/injections`

`?session_id=&limit=`（默认 100，最大 500），新的在前 → `{"items":[Injection]}`。不带 `session_id` 时返回调用者可见的全部 agent 的注入。

**Injection**：`{"id","session_id","agent_id","event":"session-start|prompt","query","memory_ids":[…],"tokens","created_at","details":{"budget","tokens","chars","mode?","skipped?","pinned_over_budget?","items":[{"id","project_id","mode","tokens","score","reason","signals":{…}}]}}`。`signals` 是排名依据：会话开始为 `bound_project`、`scope_repo`、`source_repo`、`context_rank`、`use_count`、`human`、`score`；prompt 为 `rank`、`vector_score`、`fts_rank`。只有真正注入了内容才写日志；每条注入的记忆 `use_count` +1、更新 `last_used_at`。

### 记忆的秘钥标记

所有写入路径（REST、MCP、提炼、审核时的 `edited_content`）落库前过 `internal/secrets`：命中的值替换为 `[REDACTED:<type>]`，照常保存，不拒绝。Memory 多一个派生字段 `redactions`（如 `["aws_access_key"]`，从正文和 `source.excerpt` 里的标记算出）；REST 写接口另带响应头 `X-Quipu-Redacted: aws_access_key,…`，MCP 写工具的输出带 `redacted` 并在 `message` 里提示。

## 后续版本（占位，届时补充）

- 团队、成员、邀请、审计（`/v1/teams/*`、`/v1/audit`）：团队 agent。
- 用户管理（`/v1/users`）、导入导出（`/v1/import`、`/v1/export`）、统计（`/v1/stats/*`）。
