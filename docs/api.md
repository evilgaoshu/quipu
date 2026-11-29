# Quipu REST API（v1 契约草案）

> 状态：草案，由 API agent 在实现时定稿。Web UI、检索、hooks 各方以本文件为准；改动契约必须同步更新本文件。
> 领域对象的 JSON 形状以 `internal/domain` 的 json tag 为准（Memory、MemoryVersion、Project、Agent 等）。

## 通用

- 前缀 `/v1`，请求和响应都是 JSON（UTF-8）。
- 认证二选一：
  - `Authorization: Bearer qp_…`（Agent API Key）。
  - Web 会话 Cookie `quipu_session`（HttpOnly、SameSite=Lax）。用 Cookie 认证的**非 GET 请求**必须带 `X-CSRF-Token` 头，值来自 login 或 `/v1/auth/me` 的 `csrf_token`。
- 错误：`{"error":{"code":"not_found|unauthenticated|forbidden|invalid|conflict|...","message":"..."}}`，HTTP 状态码对应。
- 分页：`?limit=50&cursor=<opaque>`，响应 `{"items":[...],"next_cursor":"..."}`，没有下一页时 `next_cursor` 为空串或省略。
- 时间：RFC 3339 UTC。
- 乐观并发：修改记忆时可带 `expected_version`，不匹配返回 409 `conflict`。

## 认证（API agent）

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/v1/auth/login` | `{"username","password"}` → `{"user":{...},"csrf_token":"..."}`，设置 Cookie |
| POST | `/v1/auth/logout` | 清除会话 |
| GET | `/v1/auth/me` | `{"principal":{...},"csrf_token":"..."}`（Cookie 认证时才有 csrf_token） |
| POST | `/v1/auth/password` | `{"old_password","new_password"}` |

`quipu init` 创建管理员时设置密码（交互输入或 `--password-stdin`），也可 `quipu user passwd`。

## Project（API agent）

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/v1/projects` | 当前主体可见的 project，每项附 `perms` |
| POST | `/v1/projects` | `{"name","kind":"personal","description"}`（team 留给 v0.2） |
| GET / PATCH | `/v1/projects/{id}` | PATCH 可改 name、description |
| POST | `/v1/projects/{id}/archive`、`/unarchive` | |
| GET / PUT | `/v1/projects/{id}/settings` | `{"inject_budget_tokens":1500,"auto_inject_limit":8,"extraction":"on|review|off","inject_trust":"any|human"}` |
| GET / POST / DELETE | `/v1/projects/{id}/bindings` | 绑定规则：`{"type":"repo|path|default","value":"..."}` |

## Memory（API agent）

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/v1/projects/{id}/memories` | 过滤：`kind`、`mode`、`trust`、`status`（默认 active）、`q`（关键词，走 FTS） |
| POST | `/v1/projects/{id}/memories` | `{"content","kind","mode","scope"}` → Memory |
| GET | `/v1/memories/{id}` | Memory |
| PATCH | `/v1/memories/{id}` | `{"content?","kind?","mode?","scope?","reason","expected_version?"}`；agent 改 `trust=human` 的记忆时返回 202 `{"review":{...}}` |
| POST | `/v1/memories/{id}/archive` | `{"reason"}`（软删除） |
| DELETE | `/v1/memories/{id}` | 硬删除，仅用户 |
| GET | `/v1/memories/{id}/versions` | `{"items":[MemoryVersion...]}`，新的在前 |
| POST | `/v1/memories/{id}/restore` | `{"version":N}`，`0` 表示撤销软删除 |
| POST | `/v1/memories/{id}/confirm` | 人工确认，trust 变为 human |

## 审核（API agent）

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/v1/reviews?status=pending&project_id=` | 每项 `{"id","memory_id","project_id","action","proposed":{...},"current":Memory?,"proposed_by":Actor,"reason","status","created_at"}` |
| POST | `/v1/reviews/{id}/approve` | `{"note?","edited_content?"}` |
| POST | `/v1/reviews/{id}/reject` | `{"note?"}` |

## Agent（API agent）

| 方法 | 路径 | 说明 |
|---|---|---|
| GET / POST | `/v1/agents` | POST `{"name","description?","harness?"}` |
| GET / PATCH / DELETE | `/v1/agents/{id}` | PATCH 可改 name、description、`disabled` |
| GET / POST | `/v1/agents/{id}/keys` | POST → `{"key":"qp_…（只返回一次）","id","prefix"}` |
| DELETE | `/v1/agents/{id}/keys/{key_id}` | 吊销 |
| GET / PUT | `/v1/agents/{id}/grants` | `[{"project_id","perms":["read","inject","write","update","delete"]}]`，PUT 整体替换 |

## 检索（检索 agent）

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/v1/search` | `{"query","project_ids?":[],"kinds?":[],"limit?":10}` → `{"mode":"hybrid|keyword","items":[{"memory":Memory,"score":0.0,"signals":{"fts_rank":1,"vector_rank":3,"vector_score":0.81}}]}` |
| GET | `/v1/index/status` | `{"provider","model","dim","total","indexed","pending","failed","rebuilding":false}` |
| POST | `/v1/index/rebuild` | 仅用户；后台重建 |

## 设置（检索 agent）

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/v1/settings/providers` | `{"llm":{"provider":"openai|gemini|none","base_url","model","api_key_set":true},"embedding":{"provider","base_url","model","dim","api_key_set"}}`，**从不返回 api_key 明文** |
| PUT | `/v1/settings/providers` | 同结构，可带 `api_key`；不带表示不修改 |
| POST | `/v1/settings/providers/test` | `{"kind":"llm|embedding"}` → `{"ok":true,"latency_ms":123,"detail":"..."}` |

## 后续版本（占位，届时补充）

- hooks（`/v1/hooks/*`）、会话（`/v1/sessions/*`）、注入日志（`/v1/injections`）：hooks agent。
- 团队、成员、邀请、审计（`/v1/teams/*`、`/v1/audit`）：团队 agent。
- 导入导出（`/v1/import`、`/v1/export`）、统计（`/v1/stats/*`）。
