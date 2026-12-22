# Quipu REST API（v1 契约）

> 状态：v0.3 后端（统计、记忆衰减、记忆关系、Qdrant、Web 缺口补齐）见各节中标注 v0.3 的内容与文末"统计"一节。认证、Project、Memory、审核、Agent 部分已按实现定稿（M3）；检索、设置两节由检索 agent 定稿；Hooks 与会话一节按 M4 实现定稿；团队、用户、审计、导入导出、提升和 issue #33 的补齐项为 v0.2 实现。Web UI、检索、hooks 各方以本文件为准；改动契约必须同步更新本文件。
> 领域对象的 JSON 形状以 `internal/domain` 的 json tag 为准（Memory、MemoryVersion、Project、Binding、Agent、APIKey 等）。curl 示例见 [`api-examples.md`](api-examples.md)。
>
> **机器可读契约**是 [`openapi.yaml`](openapi.yaml)（OpenAPI 3.1，英文，渲染在 quipumem.com/docs/api/）。新增或修改端点时本文件和 `openapi.yaml` 要同步改；`internal/contract` 的契约测试会把已注册的 `/v1` 路由、是否公开、组件 schema 的字段与 `openapi.yaml` 双向比对，并对路由、MCP 工具、CLI 命令树做快照（`go test ./internal/contract -update` 更新快照）。1.x 的兼容性承诺、弃用流程和迁移规则见 [`compatibility.md`](compatibility.md)。每个 `/v1` 响应带 `Quipu-Api-Version: 1`，`GET /healthz` 返回 `api_version`。

## 通用

- 前缀 `/v1`，请求和响应都是 JSON（UTF-8）。请求体拒绝未知字段，上限 1 MiB。
- 认证二选一（Bearer 优先）：
  - `Authorization: Bearer qp_…`（Agent API Key）。
  - Web 会话 Cookie `quipu_session`（HttpOnly、SameSite=Lax、Path=/；HTTPS 请求、`X-Forwarded-Proto: https`、`server.public_url` 为 https 或配置 `auth.cookie_secure = true` 时带 Secure）。用 Cookie 认证的**非 GET/HEAD/OPTIONS 请求**必须带 `X-CSRF-Token` 头，值来自 login 或 `/v1/auth/me` 的 `csrf_token`（与会话绑定，每个会话一个）。缺失或不匹配返回 403 `csrf_failed`。
  - Cookie 只在 `/v1/*` 上有效，`/mcp` 只接受 API Key。
- 错误：`{"error":{"code":"...","message":"...","field?":"..."}}`。`field` 是校验错误对应的请求字段（JSON 名，如 `content`、`kind`、`name`、`username`、`password`、`role`、`project_id`、`extraction`；未知字段和类型错误也会带上），前端用它高亮输入框；无法归到单个字段时省略。`code` 取值与 HTTP 状态：

  | code | 状态 | 说明 |
  |---|---|---|
  | `invalid_argument` | 400 | 参数校验失败 |
  | `invalid_json` | 400 / 415 | JSON 语法错、未知字段、Content-Type 不是 JSON |
  | `unauthenticated` | 401 | 没有或无效的凭据、会话过期 |
  | `forbidden` | 403 | 可见但无权限（如 agent 调用仅限用户的接口） |
  | `csrf_failed` | 403 | Cookie 认证的写请求缺少或带错 `X-CSRF-Token` |
  | `reauth_required` | 403 | Web 会话需要完成敏感操作二次验证（`POST /v1/auth/reauth`）；`error.methods` 列出允许的验证方式（`["password"]` 或 `["totp","recovery_code"]`） |
  | `demo_restricted` | 403 | 公开演示模式（`[demo] enabled = true`）下禁止的敏感操作 |
  | `not_found` | 404 | 不存在**或不可见**（不泄露存在性） |
  | `conflict` | 409 | 重名、乐观并发冲突、状态不允许（如审核已处理） |
  | `method_not_allowed` | 405 | 带 `Allow` 头 |
  | `request_timeout` | 408 | 请求体没有在 `server.read_timeout`（导入为 `server.import_read_timeout`）内传完 |
  | `api_key_required` | 400 | `PUT /v1/settings/providers` 改了 base_url（或 base_url 为空时改了 provider）却没有重新提供 `api_key` |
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
| GET | `/v1/demo` | 公开（`Cache-Control: no-store`）。返回演示模式状态：关闭时仅 `{"enabled":false}`；开启（`[demo] enabled = true`）时返回 `{"enabled":true,"banner":{"en","zh"},"credentials?":{"username","password?"},"tour?":{"injection_session_id?","review_id?","memory_id?"}}`（`tour` 返回演示账号可见的真实种子资源 ID，供 Web UI 引导导览直达）。开启后服务端会以 403 `demo_restricted` 拒绝改密（`/v1/auth/password`、`/v1/users/{id}/password`）、2FA 管理（`/v1/auth/2fa/*`、`DELETE /v1/users/{id}/2fa`）、API/Agent Key 管理（`/v1/agents/{id}/keys*`、`/oauth/agent-key`）、Provider/安全设置修改与索引重建（`PUT /v1/settings/providers`、`POST /v1/settings/providers/test`、`PUT /v1/settings/security`、`POST /v1/index/rebuild`）、导出（`GET /v1/export`）、邀请与建用户（`POST`/`DELETE /v1/teams/{id}/invites*`、`GET /v1/invites/{code}`、`POST /v1/invites/accept`、`POST /v1/invites/signup`、`POST /v1/users`）、吊销其他会话（`DELETE /v1/auth/sessions`，以及 `DELETE /v1/auth/sessions/{id}` 中非当前会话；演示账号是共享的）、修改用户资料（`PATCH /v1/users/{id}`）、导入（`POST /v1/import`），并以 403 `access_denied` 拒绝 OAuth 动态客户端注册（`POST /oauth/register`，同时元信息省略 `registration_endpoint`）。演示模式下非管理员的 `GET /v1/auth/sessions` 返回空的 `ip`/`user_agent`，`GET /v1/audit` 去掉 `meta.ip`/`meta.user_agent`/`meta.forwarded_for`，访客之间看不到彼此的地址。演示账号（`[demo] username`）的登录失败只按 IP 限速、不按用户名限速，避免单个客户端锁死所有访客 |
| POST | `/v1/auth/demo` | 公开。仅在 `[demo] enabled = true` 时启用（关闭时返回 404 `not_found`）。同源与 `Content-Type: application/json` 规则同 `/v1/auth/login`。直接以配置的公开非管理员演示账号登录并设置 `quipu_session` Cookie，返回标准 `LoginResponse`；按客户端 IP 限速（超限 429 + `Retry-After`） |
| POST | `/v1/auth/local-ticket` | 公开，仅在**仅监听回环的本地实例**启用（`server.listen` 为回环地址、未配置远端 `server.public_url`、TCP peer 不在 `server.trusted_proxies` 中），且仅允许**直连回环地址**（`127.0.0.1` / `::1`）、回环 `Host` 头与回环同源、无任何代理转发头（`X-Forwarded-For` / `Forwarded` / `X-Real-IP` / `Via` 等，否则 403 `forbidden`）。`Content-Type: application/json` 规则同 `/v1/auth/login`（但绝不放行远端 `server.public_url` 作为 Origin）。`{"ticket":"..."}` 原子校验并一次性消费 `quipu open` 签发的短生命周期（<= 60s）本地登录票据，设置 `quipu_session` Cookie 并记录审计事件 `auth.local_ticket_login`（失败或被拒均记录 `auth.local_ticket_failed`，不记录原始票据；支持本机免密管理员，不削弱远程密码/2FA 规则） |
| POST | `/v1/auth/login` | 公开。`{"username","password"}` → 200 `{"user":User,"csrf_token":"...","expires_at":"...","required_actions?":["change_password","enroll_2fa"]}`，设置 Cookie。用户名不区分大小写；失败一律 401 `invalid username or password`。按客户端 IP（突发 20 次，约每 6 秒恢复 1 次）和用户名（突发 10 次，约每 30 秒恢复 1 次）限速失败次数，超限 429。**登录 CSRF（#39）**：请求体必须声明 `Content-Type: application/json`（否则 415），浏览器请求必须同源（`Origin` 为本站或 `server.public_url`，`Sec-Fetch-Site` 不是 cross-site/same-site，否则 403 `csrf_failed`）。**两步验证（v1.1）**：开启了 2FA 的用户密码正确时返回 **202** `{"mfa_required":true,"mfa_token":"qm_...","expires_at":"...","methods":["totp","recovery_code"]}`，不设 Cookie |
| POST | `/v1/auth/login/2fa` | 公开，同源与 Content-Type 规则同上。`{"mfa_token","code"}`，`code` 是当前 6 位 TOTP 码（同一时间步只接受一次，防重放）或未用过的恢复码（用后作废）→ 200，响应与 Cookie 同 `/v1/auth/login`。错码 401 `unauthenticated`；同一 challenge 错 5 次或超过 5 分钟后 401 `mfa_challenge_expired`（重新输密码）；按用户跨 challenge 限速（突发 5 次，每分钟恢复 1 次，Web 登录、OAuth 登录页、关闭/重新生成共用），超限 429 + `Retry-After` |
| POST | `/v1/auth/logout` | 公开（总能清掉失效的 Cookie）；会话仍有效时需要 `X-CSRF-Token`。删除会话并清 Cookie，204 |
| GET | `/v1/auth/me` | `{"principal":Principal,"user?":User,"agent?":Agent,"csrf_token?":"...","session_expires_at?":"...","session_id?":"...","reauth_expires_at?":"...","required_actions?":[...]}`；`csrf_token`、`session_id`、`reauth_expires_at`、`required_actions` 只在 Cookie 认证时返回 |
| POST | `/v1/auth/password` | 仅用户。`{"old_password","new_password"}` → 204。旧密码错 403；新密码至少 8 个字符、最多 256，不能与旧密码相同、不能是用户名（含倒序）、不能是常见密码（400，`field=new_password`）。清除"首次登录须改密"标记。成功后该用户的**其他**会话全部失效，当前会话保留 |
| GET | `/v1/auth/2fa` | 仅 Web 会话用户（agent 403）。`{"enabled","enabled_at?","pending?","recovery_codes_remaining","required"}` |
| POST | `/v1/auth/2fa/setup` | `{"password"}`（错 400 `field=password`）→ `{"secret","otpauth_uri","issuer","account","algorithm":"SHA1","digits":6,"period":30}`，生成新密钥（覆盖未确认的）；已开启 409。密钥用实例主密钥（`secret.key` / `QUIPU_SECRET_KEY`，与 provider key 相同）AES-256-GCM 加密存储 |
| POST | `/v1/auth/2fa/confirm` | `{"code"}` → `{"recovery_codes":[10 个 xxxx-xxxx-xxxx-xxxx]}`，开启 2FA；恢复码只显示这一次，库里只存 SHA-256。错码 400 `field=code` |
| POST | `/v1/auth/2fa/disable` | `{"password","code"}`（code 可为 TOTP 或恢复码）→ 204。服务器要求 2FA 时 409 |
| POST | `/v1/auth/2fa/recovery-codes` | `{"password","code"}` → `{"recovery_codes":[...]}`，旧恢复码作废 |
| POST | `/v1/auth/reauth` | 仅 Web 会话用户（agent 403）。敏感操作二次验证（step-up），刷新当前会话的 `reauth_at` 窗口（`auth.reauth_window`，默认 10 分钟）。需同源 + `application/json` + `X-CSRF-Token`。开启 2FA 的用户须传 `{"code"}`（TOTP 或恢复码），未开启 2FA 的用户须传 `{"password"}`。凭据错返回 400 + `field`（`code` / `password`）；按 IP 与用户限速（429 + `Retry-After`）。成功返回 200 `{"reauthenticated_at","expires_at","method"}`；写审计 `auth.reauth` / `auth.reauth_failed` |
| GET | `/v1/auth/sessions` | 仅 Web 会话用户（agent 403）。返回当前用户未过期的 Web 会话列表 `{"items":[WebSession]}`，按 `last_used_at` 倒序；包含 `ip`、`user_agent`、`mfa_used`、`created_at`、`last_used_at`、`expires_at`、`hard_expires_at`、`reauthenticated_at?`、`current`（不含 token/CSRF） |
| DELETE | `/v1/auth/sessions` | 仅 Web 会话用户（agent 403）。注销当前用户的**其他**所有会话（保留当前会话），返回 200 `{"revoked":N}`；写审计 `auth.session_revoke_others` |
| DELETE | `/v1/auth/sessions/{id}` | 仅 Web 会话用户（agent 403）。吊销自己的某个会话，204（不存在或属他人 404；吊销当前会话同时清 Cookie）；写审计 `auth.session_revoke` |

**敏感操作二次验证（step-up，#63）**：对 Web 会话，调用以下敏感接口要求在最近 `auth.reauth_window`（默认 10 分钟）内完成过登录或 `POST /v1/auth/reauth`，否则先做权限检查、通过后再返回 403 `reauth_required`（含 `error.methods`）：provider 设置（`GET`/`PUT /v1/settings/providers`、`POST /v1/settings/providers/test`）、安全设置（`GET`/`PUT /v1/settings/security`）、用户与角色管理（`POST /v1/users`、`PATCH /v1/users/{id}`、`POST /v1/users/{id}/password`、`POST`/`PATCH`/`DELETE /v1/teams/{id}/members*`）、他人 2FA 与会话管理（`DELETE /v1/users/{id}/2fa`、`GET`/`DELETE /v1/users/{id}/sessions*`）、导出（`GET /v1/export`）、签发 agent API key（`POST /v1/agents/{id}/keys`）、OAuth 授权管理（`GET`/`DELETE /v1/agents/{id}/oauth-grants*`）、团队邀请变更（`POST`/`DELETE /v1/teams/{id}/invites*`）。**Agent（API key 与 OAuth access token）不是用户，不适用 step-up**（且这些接口本身已拒绝 agent，返回 403 `forbidden`）。

**须先完成的操作（required actions）**：会话的用户需要改密（管理员/`quipu init` 设置的初始密码，`must_change_password`）或服务器要求 2FA 而用户未开启时，该 Cookie 会话只能访问 `GET /v1/auth/me`、`POST /v1/auth/password`、`/v1/auth/2fa`、`/v1/auth/2fa/setup`、`/v1/auth/2fa/confirm` 和登出，其他请求 403 `password_change_required` / `mfa_enrollment_required`。API key 与 OAuth access token（agent）不受 2FA 影响；`quipu login` 走 OAuth 登录页，因此同样需要第二因素，未完成上述操作的用户在登录页会被引导去 Web UI。所有 2FA 事件写审计日志：`auth.2fa_setup`、`auth.2fa_enable`、`auth.2fa_disable`、`auth.2fa_recovery_codes`、`auth.2fa_challenge`、`auth.2fa_failed`、`auth.2fa_recovery_code_used`、`user.2fa_reset`、`settings.security`；登录成功的 `auth.login` 带 `mfa`（`totp` / `recovery_code`）。

会话：随机 token 只存 SHA-256；空闲超时 `auth.session_idle`（默认 7 天，每次请求滑动续期，最多每分钟写一次库），绝对有效期 `auth.session_max_age`（默认 30 天，Cookie 的 Max-Age 与之相同）。过期会话每小时清理一次。密码用 argon2id（m=19 MiB、t=2、p=1，PHC 格式，参数随哈希存储）。

CLI：`quipu init` 在配置仅监听回环地址（`127.0.0.1` / `::1` / `localhost`）时交互模式默认不提示设置 Web 密码（用 `quipu open` 本地免密打开控制台；对外监听或多人使用前执行 `quipu user passwd` 并建议开启 2FA）；监听非回环地址时在管理员无密码情况下交互询问（可留空跳过）。始终支持 `--password-stdin` 或 `QUIPU_ADMIN_PASSWORD(_FILE)`；来自标准输入或环境变量的密码是初始密码，首次登录须修改（`--temporary-password=false` 或 `QUIPU_ADMIN_PASSWORD_TEMPORARY=false` 关闭；容器首次启动同样适用）。`quipu user passwd [username] [--password-stdin] [--temporary-password]` 设置密码并注销该用户所有会话；`quipu user add --password-stdin` 的密码默认须在首次登录时修改（`--temporary-password=false` 关闭）；`quipu user reset-2fa <username>` 直接改本地库，移除该用户的 2FA（找回最后一个管理员也可用），写审计。

## Project

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/v1/projects` | 当前主体可见的 project（含已归档）：`{"items":[ProjectAccess]}`。`perms` 不列出 `sessions`（旧客户端不认识它会解析失败），是否授予看 `/v1/agents/{id}/grants` |
| POST | `/v1/projects` | 仅用户。`{"name","kind?":"personal","team_id?","description?","bindings?":[Binding 请求]}` → 201 ProjectAccess。同一属主下未归档项目名唯一（不区分大小写），重名 409。`kind=team` 需要 `team_id` 且调用者是该团队 owner/admin（否则 403；看不到的团队 404） |
| GET | `/v1/projects/{id}` | ProjectAccess |
| PATCH | `/v1/projects/{id}` | 需管理权。`{"name?","description?"}` → ProjectAccess。**归档的 project 也可以 PATCH**（名称、描述属于元数据） |
| POST | `/v1/projects/{id}/archive`、`/unarchive` | 需管理权，→ ProjectAccess。归档后有效权限只剩 `read` |
| GET | `/v1/projects/{id}/settings` | 可见即可读（hooks 用 agent key 读取）→ Settings |
| PUT | `/v1/projects/{id}/settings` | 需管理权。Settings 的任意子集，**整体替换**：省略的字段恢复为该 kind 的默认值 → Settings |
| GET | `/v1/projects/{id}/bindings` | `{"items":[Binding]}` |
| POST | `/v1/projects/{id}/bindings` | 需管理权。Binding 请求 → 201 Binding；重复 409 |
| DELETE | `/v1/projects/{id}/bindings/{binding_id}` | 需管理权，204 |

- **ProjectAccess**：`{"project":Project,"perms":["read",...],"can_manage":true}`。`perms` 是当前主体的有效权限；`can_manage` 表示可改设置、绑定、归档（personal 的属主、team 的 owner/admin；agent 永远为 false）。
- **管理权**只属于用户；agent 调用返回 403，看不到的 project 返回 404。
- **归档的 project**：记忆只读（写入、修改、归档、删除记忆均 403），但元数据仍可管理：`PATCH`、`PUT settings`、绑定增删、`unarchive`。Web 上应只把记忆相关的操作置灰。
- **Settings**（解析后的有效值）：

  | 字段 | 类型 | personal 默认 | team 默认 | 说明 |
  |---|---|---|---|---|
  | `inject_budget_tokens` | int | 1500 | 1500 | SessionStart 注入的 token 上限（1–100000） |
  | `prompt_budget_tokens` | int | 800 | 800 | 每次提问注入的 token 上限（1–100000） |
  | `auto_inject_limit` | int | 8 | 8 | 每次注入最多几条 `mode=auto` 记忆（1–100） |
  | `extraction` | `on\|review\|off` | `on` | `review` | 自动提炼：直接入库 / 进审核队列 / 关闭 |
  | `agent_write_review` | bool | false | **true** | agent 显式写入（`memory_add`、POST memories）是否先进审核 |
  | `inject_trust` | `any\|human` | `any` | `human` | 自动注入给他人的最低信任级别（agent 自己写的记忆注入给自己的属主不受限） |
  | `decay` | `off\|flag\|demote` | `flag` | `flag` | v0.3 记忆衰减：`flag` 只把长期未用的 `auto` 记忆标为 `stale`；`demote` 另由每日任务把其中 `trust=agent` 的降为 `manual`（见"记忆衰减"） |
  | `decay_days` | int | 90 | 90 | 多少天未被使用或修改算 stale（1–3650） |
  | `poison_defense` | `review\|warn\|off` | `review` | `review` | 写入侧投毒规则检测（仅作用于 agent 写入与自动提炼，不影响人类直接写入）：`review` 标记并转入审核队列（不静默丢弃），`warn` 仅记入审计与响应头 `X-Quipu-Poison-Flags`，`off` 关闭 |

  存储在 `projects.settings` JSON 列（`domain.ProjectSettings`，只存覆盖项）。注入是否可用某条记忆由 `domain.Policy.Injectable(m, ownWrite)` 判定：`status=active`、`mode≠manual`，且 `trust` 达到 `InjectMinTrust` 或者是本人 agent 写的（`ownWrite`）；`inject` 权限和 scope 另行检查。服务端读取用 `a.Projects.Policy(ctx, p, projectID)` 或 `project.Settings.Policy(project.Kind)` 得到 `domain.Policy`（字段 `AutoCapture`、`AutoCaptureReview`、`AgentWriteReview`、`InjectMinTrust`、`SessionStartBudget`、`PromptBudget`、`AutoInjectLimit`）。
- **Binding**：`{"id","project_id","type":"git_remote|path","pattern","created_at"}`。请求体 `{"type","pattern"}`：`git_remote` 的 pattern 接受任意 remote 写法并规范化为 `host/org/repo`（`repo` 是 `git_remote` 的别名，`value` 是 `pattern` 的别名）；`path` 是绝对路径前缀（匹配该目录及子目录），可含 glob（`path.Match` 语法，匹配目录或其任一上级）。没有绑定的 project 是全局的。草案中的 `default` 类型取消：MCP `memory_add` 的默认 project 规则见下文。

## Memory

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/v1/memories` | 跨 project 列表：`?project_id=a,b`（省略为主体可读的全部 project；有不可读的返回 404），其余过滤和分页与下一行相同 |
| GET | `/v1/projects/{id}/memories` | 需 read。过滤：`kind`、`mode`、`trust`、`status`（默认 `active`；`all` 为全部；agent 永远看不到 `deleted`）、`q`（关键词，走 FTS5，词之间 AND，结果仍按更新时间排序；相关性检索用 `/v1/search`）；多值用逗号或重复参数（`?kind=fact,note`）。按 `updated_at` 倒序，keyset 分页 → `{"items":[Memory],"next_cursor?"}` |
| POST | `/v1/projects/{id}/memories` | 需 write。`{"content","kind","mode?":"auto","scope?":{"repos","paths","tags"},"source?":{"harness","repo","branch","commit","cwd","excerpt"},"expires_at?","reason?"}` → 201 Memory；需要审核时 202。用户写入 `trust=human`，agent 写入 `trust=agent` 且 `source.agent_id` 为调用者（未填 `source.harness` 时回落到 agent 自身的 `harness`） |
| GET | `/v1/memories/{id}` | 需 read。Memory |
| PATCH | `/v1/memories/{id}` | 需 update。`{"content?","kind?","mode?","scope?","reason?","expected_version?"}` → 200 Memory（版本 +1）；agent 改 `trust=human` 的记忆返回 202。用户修改会把 `trust` 置为 `human` |
| POST | `/v1/memories/{id}/archive` | 需 update。`{"reason?"}`（可无请求体）→ 200 Memory / 202；已归档 409 |
| POST | `/v1/memories/{id}/unarchive` | 需 update。`{"reason?"}` → 200 Memory（`status=active`，记一个 `restore` 版本）/ 202（agent 改 human 记忆，审核动作 `unarchive`）；不是 archived 时 409 |
| POST | `/v1/memories/{id}/delete` | 需 delete。软删除 `{"reason?"}` → 200 Memory / 202；可用 restore `{"version":0}` 撤销 |
| DELETE | `/v1/memories/{id}` | **仅用户**（agent 即使有 delete 权限也是 403）且需 delete。硬删除：同时删除版本和审核项，审计日志只留不含正文的记录。可选请求体 `{"reason?"}`（与 archive、delete 一致；`?reason=` 仍兼容）。204 |
| GET | `/v1/memories/{id}/versions` | 需 read。`{"items":[MemoryVersion + "actor_name"]}`，新的在前；`actor_name` 是执行者的用户名或 agent 名（已删除的为空） |
| POST | `/v1/memories/{id}/restore` | 需 update（撤销软删除还需 delete）。`{"version":N,"reason?"}`，`0` 表示恢复到最近一个未删除的版本（撤销软删除）。恢复本身产生新版本 → 200 Memory / 202 |
| POST | `/v1/memories/{id}/promote` | **仅用户**（agent 403；MCP 不提供）。`{"project_id","archive_source?":false,"reason?"}` → 201 `{"memory":新记忆,"source":原记忆}`。见下文"提升" |
| POST | `/v1/memories/{id}/confirm` | 仅用户，需 update。`{"reason?"}`（可无请求体）→ Memory：`trust` 变为 `human` 并记一个 `confirm` 版本；已是 human 时不变。`status=pending` 的记忆返回 409（请走审核） |

- reason 一律放在请求体 `{"reason"}`（archive、delete、unarchive、confirm、硬删除）；为兼容也接受 `?reason=`，请求体优先。
- Memory 新增只读字段：`promoted_from?: {"memory_id","project_id","at","actor"}`（这条记忆是从别处提升来的），`promoted_to?: [同形状]`（这条记忆被提升出的副本）。
- 版本操作 `op`：`create`、`update`、`archive`、`restore`、`delete`、`approve`（审核通过的新增）、`confirm`、`reject`（审核驳回的新增）。
- 内容上限 4000 字符；`kind`：`fact|preference|decision|procedure|note`；`mode`：`pinned|auto|manual`。
- v0.3 列表参数：`stale=true|false`（只要 / 排除 stale 的记忆，见"记忆衰减"）；`ids=a,b`（批量按 id 取，最多 200 个，省略 `status` 时返回任何状态，agent 仍看不到 `deleted`；不可读或不存在的 id 直接略过）。
- v0.3 `POST /v1/projects/{id}/memories` 可带 `"supersedes":["<memory id>",…]`（最多 10 个）：新记忆取代这些记忆，需要被取代记忆所在 project 的 update。新记忆直接生效时立即记录关系；需要审核时（含 agent 取代 `trust=human` 的记忆——这种情况**一律**进审核）关系放在审核项的 `proposed.supersedes` 里，批准时才记录。
- v0.3 Memory 派生字段：`stale`（bool，见"记忆衰减"）、`superseded_by`（string 数组：取代它的记忆 id 列表，可能多个；只算 `active`/`archived` 的取代者）。两者不写入版本快照。
- v1.1 记忆来源（#47）：`source` 新增 `commit?`（写入/提炼时的 git commit SHA，4–64 位十六进制小写）及派生字段 `agent_name?`、`session_accessible?`（`true` 表示调用者有权访问 `GET /v1/sessions/{session_id}`）、`excerpt_status?`（`available|expired|restricted`，仅当记录过原文片段时出现）。来源元数据跟随记忆 read 权限；关联了会话（`source.session_id` 非空）的原文片段 `source.excerpt` 已做秘钥脱敏，并额外受两个约束：① **会话保留期**（`[capture] retain_days` 到期或 `retain="none"` 时原文清除、只留引用，`excerpt_status="expired"`；`memory_versions.snapshot` 也不复制会话原文）；② **会话读权限**（仅会话所属 agent 本身、其属主用户或系统可读；无权调用者不返回 `excerpt`，返回 `excerpt_status="restricted"`，并重算 `redactions`）。

### 提升（个人记忆 → 团队记忆）

`POST /v1/memories/{id}/promote` 把记忆**复制**到团队 project（设计文档 3.4 节）：

- 调用者需要原记忆所在 project 的 read（`archive_source=true` 时还要 update），以及目标团队 project 的 write；目标必须是 `kind=team` 且不是原 project（否则 400，`field=project_id`）。
- 原记忆必须是 `active`（否则 409）；目标 project 已有相同正文（content hash）的 active/pending 记忆时 409。
- 新记忆：正文、kind、mode、scope、来源、到期时间与原记忆相同；`trust=human`、`status=active`、`created_by` 为调用者；版本 1（`op=create`，reason 记录来源）；`promoted_from` 指向原记忆。不走 `agent_write_review`（这是人的写入）。
- 原记忆保留，`promoted_to` 列出副本；`archive_source=true` 时同一事务内归档原记忆。
- 审计：目标和原 project 各一条 `memory.promote`。
- agent 不能提升，只能用 `memory_add`（或 POST memories）往团队 project 写，按团队默认策略进入审核队列。

## 审核

审核只由**能管理该 project 的用户**进行（personal 属主、team owner/admin）；agent 调用一律 403，看不到的审核项 404。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/v1/reviews` | `?status=pending|approved|rejected|superseded|all`（默认 pending）`&project_id=&memory_id=&session_id=&limit=&cursor=`，新的在前 → `{"items":[ReviewView],"next_cursor?"}`。`session_id` 是 hooks 会话 id（`sessions.id`，提炼产生的审核项带它） |
| GET | `/v1/reviews/count` | `?project_id=`（可选）→ `{"pending":N,"by_project":{"<project_id>":n}}`，只统计调用者能审核的 project。导航栏角标用它，不要拉列表计数 |
| GET | `/v1/reviews/{id}` | ReviewView |
| POST | `/v1/reviews/{id}/approve` | `{"note?","edited_content?","supersede?"}`（可无请求体）→ `{"review":ReviewView,"memory":Memory}`。应用提议，记忆变为 `trust=human`，版本 +1，执行者记为审核人。`edited_content` 只适用于 `add`、`update`，替换提议的正文。`action=add` 且提议了关系（`proposed.supersedes` / `proposed.related`）时，批准即记录这些关系（`created_by` 为审核人，note `approved in review <id>`）；`"supersede":false` 把提议的 supersedes 改记为 related（旧记忆继续使用）。这个选择记在 ReviewView 的 `supersede` 上（`true` 记为 supersedes，`false` 记为 related；只有提议了 supersedes 的已批准 `add` 审核项才有，此前批准的没有）。已处理的审核 409 |
| POST | `/v1/reviews/{id}/reject` | `{"note?"}` → `{"review","memory"}`。驳回 `add` 时该待审核记忆被软删除（`op=reject`，属主可恢复）；其他动作记忆不变 |

- **ReviewView**：`{"id","project_id","memory_id","action":"add|update|archive|unarchive|delete|restore","proposed":{...},"base_version","current":Memory?,"stale":false,"proposed_by":Actor,"proposer_name?","session_id?","reason","status","decided_by?","decided_by_name?","decided_at?","decision_note?","created_at"}`。
  - `proposed` 是提议的字段（`content`、`kind`、`mode`、`scope`、`status`、`version`）；`action=add` 时填入待审核记忆的 `content/kind/mode/scope`，并可能带 v0.3 的 `supersedes`、`related`（id 数组）：提炼时 LLM 标出 `conflicts_with` 的已有记忆进 `supersedes`，只是相似度高的疑似冲突进 `related`；agent 用 `memory_add` 的 `supersedes` 也在这里。
  - `current` 是记忆现在的状态；`stale=true` 表示提议之后记忆又被改过（批准时提议的字段覆盖在当前状态上）。
  - `Actor` 是 `{"type":"user|agent|system","id"}`；`proposer_name` 是 agent 名称或用户名；`decided_by_name` 是审核人的用户名。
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
| PUT | `/v1/agents/{id}/grants` | `{"grants":[{"project_id","perms":["read","inject","write","update","delete","sessions"]}]}`（也接受裸数组）。**整体替换**：未列出的 grant 删除；同一事务内完成，任一项无效则全部不变。只能授权属主有角色的 project（否则 404/403）。`sessions` 为 Experimental，允许读取同一用户在该 project 下其他 agent 的可共享会话总结，`all` 与默认授权不包含它 → 同 GET |

## MCP OAuth（v1.0，issue #29）

内置 OAuth 2.1 授权服务器（MCP Authorization 规范 2026-07-28 版，2026-11-30 查阅），端点在 `/v1` 之外，但同样写在 `openapi.yaml`（tag `oauth`）并受契约测试约束。错误用 OAuth 自己的格式 `{"error","error_description"}`（`/oauth/agent-key` 除外）。`<base>` = `server.public_url`，未配置时取请求的 scheme + `Host`。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/.well-known/oauth-protected-resource`、`…/oauth-protected-resource/mcp` | RFC 9728：`resource=<base>/mcp`、`authorization_servers=[<base>]`、`scopes_supported=[read,inject,write,update,delete,sessions]`（`sessions` 为 Experimental）。`/mcp` 返回 401 时带 `WWW-Authenticate: Bearer resource_metadata="<base>/.well-known/oauth-protected-resource/mcp", scope="read inject"`（带了无效 token 时加 `error="invalid_token"`） |
| GET | `/.well-known/oauth-authorization-server` | RFC 8414。`code_challenge_methods_supported=[S256]`、`authorization_response_iss_parameter_supported=true`（RFC 9207）、`client_id_metadata_document_supported`；关闭动态注册时不返回 `registration_endpoint` |
| POST | `/oauth/register` | RFC 7591 动态注册（`oauth.dynamic_registration`，按 IP 每小时 `oauth.registration_rate` 次，超限 429）。redirect_uri 只能是 https 或 loopback 的 http；`none` 为公开客户端，`client_secret_basic/post` 返回一次性 `client_secret`（`qps_…`，只存哈希）。30 天未被授权的注册自动删除 |
| GET | `/oauth/authorize` | HTML。先校验 client_id 与 redirect_uri（不通过则显示错误页，绝不重定向）；其余错误重定向回客户端（`error`、`state`、`iss`）。未登录先跳到服务端渲染的登录页 `/oauth/login` 再回来。同意页显示客户端名、redirect_uri、请求范围；用户选择 agent（新建，或绑定到已有 agent）、project（默认勾选个人 project）与权限位（默认 read+inject，write/update/delete/sessions 需勾选；`sessions` 为 Experimental） |
| POST | `/oauth/authorize` | 同意表单：需要 Web 会话 + 会话 CSRF token（`csrf` 字段），拒绝跨站提交（`Sec-Fetch-Site`、`Origin`）；参数重新校验。批准 → 303 `redirect_uri?code=qpc_…&state&iss`；拒绝 → `error=access_denied` |
| POST | `/oauth/token` | `authorization_code`（`code`、`redirect_uri`、`code_verifier`、可选 `resource`）与 `refresh_token`（轮换；`scope` 只能缩小）。客户端认证 `none`/`client_secret_basic`/`client_secret_post`。失败按 IP 限速 |
| POST | `/oauth/revoke` | RFC 7009。refresh token → 吊销整条链；access token → 只吊销自己；也接受 agent API key（`qp_…`，持有者即可吊销，`quipu logout` 用）。未知 token 也返回 200 |
| POST | `/oauth/agent-key` | 需要 `quipu-cli` 客户端、scope 含 `agent_key` 的 access token；为 token 对应的 agent 创建一把长期 API key（每个授权只能一次）→ 201 `{"api_key","key_id","agent_id","agent_name","user_id","username","created_at"}` |
| GET | `/v1/agents/{id}/oauth-grants` | 仅 agent 的属主用户。`{"items":[{"id","agent_id","client_id","client_name","client_kind","client_uri?","redirect_uri","scope":[...],"resource","active_tokens","created_at","last_used_at?","key_issued_at?","revoked_at?"}]}` |
| DELETE | `/v1/agents/{id}/oauth-grants/{grant_id}` | 吊销授权及其全部 token（立即生效）。`quipu login` 签发的 API key 不受影响。204 |

令牌：access token `qpa_…`、refresh token `qpr_…`、授权码 `qpc_…`，都是 256 位随机串，库里只存 SHA-256。授权码单次使用、2 分钟过期，重放会吊销它换出的全部 token；access token 默认 1 小时（`oauth.access_token_ttl`），绑定 audience `<base>/mcp`，只在 `/mcp`（和 `/oauth/agent-key`）有效，`/v1` 一律 401；refresh token 默认 90 天未用过期，每次刷新轮换，已轮换的 refresh token 再次出现即判为泄露，吊销整条链（同一授权码派生的所有 token）。token 映射到 agent，权限 = grant ∩ 用户角色 ∩ 同意时批准的权限位。审计动作：`oauth.client_register`、`oauth.authorize`、`oauth.deny`、`oauth.token_issue`、`oauth.token_refresh`、`oauth.code_replay`、`oauth.refresh_replay`、`oauth.token_revoke`、`oauth.grant_revoke`、`oauth.agent_key`。

## MCP 工具（`/mcp`）

Streamable HTTP，无状态，`Authorization: Bearer qp_…`（API key）或 `Bearer qpa_…`（OAuth access token，见上节）。工具错误（无权限、不存在、参数无效、项目有歧义）以 `isError` 结果返回，文本即原因。

| 工具 | 权限 | 说明 |
|---|---|---|
| `project_list(repo?, cwd?)` | — | 可访问的 project、有效权限、绑定；给了 `repo`/`cwd` 时额外返回 `default_write_project`（`memory_add` 不指定 project 时会写入哪里）或 `default_write_error` |
| `memory_get(id, include_history?)` | read | 正文、来源（含 `agent_name`、`commit`、`session_accessible`、`excerpt_status`，会话原文受保留期与会话读权限约束）、版本号；v0.3 加 `relations:[{"type","direction":"outgoing|incoming","other_id","other_content","other_status","effective?","note?"}]`（只含调用者能读的另一端）；`memory.stale`、`memory.superseded_by`；`include_history` 返回版本历史（新的在前）。调用会记一次注入命中（见"统计"） |
| `memory_add(content, kind, mode?, project?, scope?, repo?, cwd?, branch?, commit?, session_id?, reason?, supersedes?)` | write | → `{"status":"created|pending_review|duplicate","memory","project":{"id","name","reason"},"review_id?","message"}`。同一 project 内已有正文相同（忽略大小写和空白）的 active/pending 记忆时不写入，返回 `duplicate`。`supersedes`（v0.3）规则同 REST：仍受审核策略约束，取代 `trust=human` 的记忆一律 `pending_review` |
| `memory_update(id, reason, content?, kind?, mode?, scope?, expected_version?)` | update | `reason` 必填。`trust=human` 的记忆进入审核：`status=pending_review`，记忆不变 |
| `memory_archive(id, reason)` | update | `reason` 必填；`trust=human` 的记忆进入审核 |
| `memory_search(...)` | read | 检索 agent 负责 |
| `session_search(queries[], repo?, since?, until?, limit?)` | — / read+sessions | **Experimental**。按 2–3 组中英文关键词搜索历史会话总结（FTS5 多路 RRF 融合，默认 `limit=5`，每条约 120 token：`session_id`、`date`、`title`、`status`、`outcome`、`snippet`，不含 `keywords`）。查规则或事实用 `memory_search`，查"以前怎么做过"用 `session_search`。可查本 agent 自己的会话及同用户在已授予 `read`+`sessions` 权限的 project 下可共享的总结；未确认的投毒总结永不返回；带参考声明与转义 |
| `session_get(id, query?, page?)` | — / read+sessions | **Experimental**。不带 `query` 返回完整会话总结（约 800 token，附带 `session_skills` 的 `name`/`trigger`/`uses`，不含 `args_redacted` 与 `keywords`）；带 `query` 时在单会话脱敏原文中按关键词搜索并返回带前后文的片段（约 2000 token/页，`page` 从 1 开始；原文过期/不保留时明确提示）。原文仅属主本人及产生该会话的 agent 可读，仅有 `sessions` 权限的 agent 调用时返回与不存在相同的错误 |

`memory_add` 不指定 `project` 时的选择规则（`service.ProjectService.ResolveWriteTarget`，hooks / 提炼也可复用）：

1. 确定工作上下文：工具参数 `repo`、`cwd`、`branch` 优先；其次请求 `_meta` 中的 `quipu/repo`、`quipu/cwd`、`quipu/branch`；再次用 harness 会话 id（参数 `session_id`，或 `_meta` 的 `quipu/session_id`、`session_id`，或 Codex 的 `_meta["x-codex-turn-metadata"].session_id`）在 hooks 记录的 `sessions` 表中查本 agent 的会话，取其 repo/cwd/branch，并把记忆的 `source.session_id` 关联到该会话。
2. 在调用者有 write 权限的（未归档）project 中，绑定与上下文匹配的恰好一个 → 选它。
3. 否则，可写 project 只有一个 → 选它。
4. 否则，可写且没有绑定的（全局）project 只有一个（通常是默认的 `personal`）→ 选它。
5. 否则报错，列出候选 `name (id …; 绑定)`，要求显式传 `project`（id 或名称）。

## 检索（检索 agent）

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/v1/search` | Agent 和用户均可，需要 project 的 read 权限。`{"query","project_ids?":[],"kinds?":[],"modes?":[],"trusts?":[],"statuses?":[],"limit?":10}`（limit 1–50，query ≤ 2000 字符）→ `{"mode":"hybrid|keyword","items":[{"memory":Memory,"score":0.0,"signals":{"fts_rank":1,"vector_rank":3,"vector_score":0.81}}],"notice?":"..."}` |
| GET | `/v1/index/status` | 仅用户。`{"provider","model","dim","total","indexed","pending","failed","rebuilding":false,"serving":"gemini/gemini-embedding-2@768","spaces":[{"id","model":{"provider","model","dim"},"status":"building|active|retired","vectors"}],"can_rebuild":true}`；`can_rebuild` 表示调用者能否 rebuild（管理员） |
| POST | `/v1/index/rebuild` | 仅管理员用户；body 可省略，`{"force":true}` 表示全部重新计算（默认只补缺失和过期的向量）→ 202 `{"job_id":12,"queued":true}` |

- `project_ids` 为空表示主体可读的全部 project；指定了不可读的 project 返回 404。
- `modes`、`trusts`、`statuses` 在 `limit` 之前过滤（不再需要前端二次过滤）。`statuses` 默认 `["active"]`；向量索引只含 active 记忆，所以其他状态只能由关键词命中；agent 传 `deleted` 会被忽略。不传这三个参数时行为与之前完全相同。
- 默认只返回 `status=active` 的记忆；结果在返回前回到 SQLite 复核状态和权限，被过滤掉的记忆不占 `limit`。
- `mode=hybrid`：向量检索 + FTS5（AND 语义），RRF 融合（`[search]` 配置 `rrf_k`=60、`vector_weight`=1.0、`fts_weight`=0.5）；FTS 无结果时等于纯向量排序。`mode=keyword`：没有配置 embedding，或者查询 embedding 失败/超时（此时带 `notice`）。关键词模式下 AND 结果不足时补充部分词命中的结果，signals 带 `"fts_partial":true`。
- signals：`fts_rank`、`vector_rank` 从 1 开始，没有命中该路时省略；`vector_score` 是余弦相似度。
- v0.3：被取代的记忆（`memory.superseded_by` 非空）仍可检索到，但分数乘以 0.5 后重新排序，signals 带 `"superseded":true`；它们不会被自动注入。
- 每次检索会更新返回记忆的 `use_count` 和 `last_used_at`。
- MCP 工具 `memory_search(query, projects?, kinds?, limit?)`：`projects` 可以是 id 或名称，输出 `{"mode","results":[{"memory","project_name","score","signals"}],"notice?"}`。

## 设置（检索 agent）

均为**仅管理员用户**（Web 会话或用户主体）；Agent API Key 返回 403。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/v1/settings/providers` | `{"llm":{"provider":"openai|gemini|none","base_url","model","max_tokens","api_key_set":true,"source":"config|database|none","error?":"..."},"embedding":{"provider","base_url","model","dim","api_key_set","source","error?"}}`，**从不返回 api_key 明文** |
| PUT | `/v1/settings/providers` | `{"llm?":{...},"embedding?":{...}}`，每项字段同 GET（只读字段 `api_key_set`、`source`、`error` 可回传，会被忽略），可带 `api_key`：省略表示不修改，空串表示清除（回落到配置文件/环境变量的 key）。`provider:"none"` 关闭该功能。校验失败返回 400，不做任何修改（两项一起提交时先校验两项再保存）。已保存的 key（以及配置文件/环境变量里的 key）只会发往录入它时的地址：修改 `base_url`（或 `base_url` 为空时修改 `provider`，默认地址随之改变）而不带新的 `api_key`，返回 400 `api_key_required`，`field` 为 `llm.api_key` / `embedding.api_key`，防止有设置权限的人把 key 转发到自己的服务器。成功返回同 GET，另外 embedding 的 provider/base_url/model/dim 变化并触发后台重建时带 `"reindex_job_id":12`（用 `GET /v1/index/status` 观察进度） |
| POST | `/v1/settings/providers/test` | `{"kind":"llm|embedding"}` → `{"ok":true,"latency_ms":123,"detail":"..."}`（用当前生效的设置调用一次） |

- 优先级：数据库中的设置（本接口写入）覆盖 `config.toml` 和 `QUIPU_*` 环境变量；数据库里没有 key 时使用配置中的 key。配置/环境变量里的 key 不会写入数据库。
- 数据库中的 API Key 用 AES-256-GCM 加密，主密钥来自 `QUIPU_SECRET_KEY`（32 字节，base64 或 hex），否则为数据目录下的 `secret.key`（首次保存 key 时生成，权限 0600）。每次修改写一条审计日志（`settings.provider.update`，不含 key，只记 `api_key_changed`）。
- 修改 embedding 模型（provider、model 或 dim 任一变化）后，新模型的向量写到新的空间，后台重建完成后原子切换；重建期间旧模型继续服务检索。旧向量保留到 `quipu reindex --prune`。

## Hooks 与会话（M4）

### `POST /v1/hooks/{harness}`

`harness` = `claude-code` | `codex` | `gemini-cli`。**只接受 Agent API Key**（用户主体 403）。请求体就是 harness 原样的 hook 输入 JSON（`session_id`、`transcript_path`、`cwd`、`hook_event_name`、`prompt`、`last_assistant_message` / `prompt_response`、`source`、`reason`、Codex 的 `turn_id`、`model` …，未知字段忽略），上限 4 MiB。所以 Claude Code 的 `type: http` hook 可以直接 POST 到这里。`quipu hook` 客户端会再附加一个 `quipu` 字段：

```json
"quipu": {"client": "quipu-hook/0.1.0", "repo": "github.com/org/repo", "branch": "main", "commit": "daed53e…", "root": "/abs/repo",
          "transcript": true, "offset_from": 1200, "offset_to": 5310,
          "messages": [{"role": "user|assistant|tool", "content": "…（已在本地脱敏）", "at": "…"}],
          "redactions": ["aws_access_key"],
          "rule_memory_ids": ["01JD..."],
          "transcript_stats": {"lines_read": 29, "messages_parsed": 4, "lines_skipped": 25, "skipped_types": {"attachment": 10}}}
```

`rule_memory_ids`（**Experimental (may change in 1.x)**）：注入类事件时，`quipu hook` 从当前仓库规则文件（`CLAUDE.md`、`AGENTS.md`、`.cursor/rules/quipu.mdc`）的受管区块里读出的 `quipu:id`，服务端注入时排除这些记忆，避免与规则文件重复。本机回环的 `type: http` hook 也会直接读取。

`transcript_stats`（**Experimental (may change in 1.x)**）：上报类事件读取本地 JSONL transcript 时附带的可选统计（读了多少行、解析出多少条消息、跳过多少行、跳过行的 `type` 计数），服务端累计存在 `sessions.meta.transcript_stats` 中，供 `quipu doctor` 和 `GET /v1/stats/report` 发现静默解析失效。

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
- 有 `quipu` 字段或 `?client=1`：`{"output": <上面的 JSON 或 null>, "session_id", "last_event_offset", "appended", "extract_queued", "extract_client_pending?", "context_stored?", "injected", "server_ms"}`，客户端把 `output` 原样打到 stdout。当 `[capture] extractor` 为 `client` 或 `auto`（且未配平台 LLM）并有待提炼片段时，`extract_client_pending` 为 `true`（**Experimental (may change in 1.x)**），`quipu hook` 会以分离进程启动 `quipu extract-worker` 后立即返回。

注入失败时服务端只记日志、返回空注入（fail open）；认证或参数错误照常返回 4xx（客户端静默放行）。

### `POST /v1/extract/claim`（Experimental）

> **Experimental (may change in 1.x)**

**只接受 Agent API Key**（用户主体 403）。当 `[capture] extractor = "client"` 或 `extractor = "auto"` 且服务端未配置平台 LLM 时，供本地 `quipu extract-worker` 领取一份待提炼的会话分块（非上述模式返回 409）。请求体可选：`{"session_id?": "…", "harness?": "claude-code|codex"}`。

服务端在事务内加租约（默认 5 分钟，`[capture] client_lease`），使用现有 prompt v2 渲染完整系统提示词与用户提示词（含相关已有记忆与会话上下文），返回 `{"work": {"lease_id", "lease_token", "session_id", "from_seq", "to_seq", "system_prompt", "user_prompt", "expires_at", "more_chunks", "summary_system_prompt?", "summary_user_prompt?"}}`；无可领取任务时返回 `{"work": null}`。后两个字段是会话总结的提示词，供客户端另外调用一次 LLM；`[capture] summaries` 关闭（默认）或总结不应更新时（人工编辑过、待确认、项目关闭提炼等）不返回。

### `POST /v1/extract/leases/{id}/submit`（Experimental）

> **Experimental (may change in 1.x)**

**只接受 Agent API Key**，且必须与租约所属 agent 及 `lease_token` 匹配（否则 404/403，过期或已处理 409）。请求体：`{"lease_token", "raw_output?", "harness?", "model?", "input_tokens?", "output_tokens?", "duration_ms?", "error?", "summary_output?", "summary_error?"}`。`summary_output` 是总结那次调用的原始回复，由服务端解析、脱敏和投毒检测；缺失或无效时保留旧总结并记入 `run.error`，不影响记忆。`[capture] summaries` 关闭时忽略这两个字段（包括开关在领取之后才关闭的情况），记忆照常应用。

服务端不信任客户端回传的策略或来源字段：仅把 `raw_output` 交给 `ParseProposals` 与现有 `apply()` 执行全套服务端策略（秘钥扫描脱敏、精确/近重复去重、冲突检测、投毒检测、审核策略、来源信息），将 `extraction_runs.model` 记为 `client:<harness>/<model>`，成功后推进 `sessions.extracted_seq`。返回 `{"run": ExtractionRun, "advanced": bool}`。

### `GET /v1/sessions`

用户看自己名下所有 agent 的会话，agent 只看自己的。`?agent_id=&limit=&cursor=`，按 `last_seen_at` 倒序，keyset 分页 → `{"items":[SessionView],"next_cursor?"}`。

**SessionView**：`{"id","agent_id","agent_name","harness","external_id","repo","branch","commit?","cwd","project_id?","personal_project_id?","meta","started_at","last_seen_at","ended_at?","last_event_offset","extracted_seq","last_extracted_at?","events":{"count","max_seq","tokens","unextracted_count","unextracted_tokens","unextracted_user_messages"},"injections":N,"last_extraction?":{"id","status":"ok|failed|skipped","proposed","error?","created_at"}}`（`last_extraction` 为 v0.3，最近一次提炼运行，含失败）。`project_id` 接收仓库知识，`personal_project_id` 接收用户偏好（可能是同一个）。

### `GET /v1/sessions/{id}`

SessionView 加上 `injection_log`（同下）、`extraction_runs`（新的在前），`?events=true` 时加 `fragments`（已脱敏的片段，`[{"seq","role","content","tokens","created_at"}]`；`retain="none"` 或过了保留期就没有了）。看不到的会话 404。

**ExtractionRun**：`{"id","session_id","agent_id","status":"ok|failed|skipped","from_seq","to_seq","chunks","llm_calls","model","input_tokens","output_tokens","duration_ms","proposed","results":[Outcome],"error?","created_at"}`。`Outcome`：`{"op":"add|update|archive","action":"created|pending_review|update_proposed|archive_proposed|duplicate|skipped","memory_id?","review_id?","project_id?","kind?","mode?","content","reason","note?","redactions?"}`，`note` 说明跳过、重复或强制审核的原因（如 `suggested pinned`、`possible conflict with m:… (similarity 0.87)`）。

### `POST /v1/sessions/search`（Experimental）

> **Experimental (may change in 1.x)**

多组关键词的会话总结 FTS5 检索（服务端 RRF 融合；SQLite 与 Qdrant 部署行为完全一致）。请求体：`{"queries":["…"],"repo?","since?","until?","limit?":5}`（`queries` 1–10 组；`since`/`until` 支持 RFC 3339 或 `YYYY-MM-DD` UTC；`limit` 1–50，默认 5）。响应：`{"items":[{"session_id","project_id?","repo?","date","title","status","outcome","snippet","score"}],"notice?"}`（每条约 120 token；不返回仅作索引的 `keywords`）。用户可搜自己名下全部会话总结（含未确认的投毒标记）；agent 可搜自己产生的会话及同用户在授予了 `read`+`sessions` 的 project 下 `shared=true` 的总结，未确认的投毒总结永不返回给任何 agent；agent 响应含转义与仅作参考 `notice`。

### `GET /v1/sessions/{id}/summary`（Experimental）

> **Experimental (may change in 1.x)**

返回完整会话总结（约 800 token）及 `session_skills`（`[{"name","trigger","uses"}]`，不含原始参数 `args_redacted` 与 `keywords`）：`{"session_id","project_id?","repo?","branch?","harness?","started_at","last_seen_at","title","status":"done|partial|abandoned|unknown","goal?","outcome?","decisions?":[{"decision","reason?"}],"pitfalls?":[{"symptom","cause?","fix?"}],"files?":[…],"open_items?":[…],"skills?":[…],"shared","through_seq?","model?","prompt_version?","poison_flags?","confirmed_at?","edited_at?","created_at","updated_at","notice?"}`。`poison_flags` 仅属主用户可见。无权限、不可共享、未确认投毒（对 agent）与不存在均返回完全一致的 404 `not_found`。

### `PATCH /v1/sessions/{id}/summary`（Experimental）

> **Experimental (may change in 1.x)**

**仅属主用户**（agent 在查库前直接 403，非属主用户返回与不存在一致的 404 `not_found`）。局部编辑总结：`{"title?","status?","goal?","outcome?","decisions?","pitfalls?","files?","open_items?","reason?"}` → 200 更新后的 `SessionSummary`。落库前扫描并脱敏秘钥、重扫投毒规则（不静默确认）、写入 `edited_at`（后续提炼不再自动覆盖）并记审计 `session_summary.update`。

### `DELETE /v1/sessions/{id}/summary`（Experimental）

> **Experimental (may change in 1.x)**

**仅属主用户**（agent 403，非属主 404）。可选请求体 `{"reason?"}`（或 `?reason=`）→ 204。删除会话总结并保留原 `sessions` 记录，记审计 `session_summary.delete`。

### `POST /v1/sessions/{id}/summary/confirm`（Experimental）

> **Experimental (may change in 1.x)**

**仅属主用户**（agent 403，非属主 404）。可选请求体 `{"reason?"}`（或 `?reason=`）→ 200 更新后的 `SessionSummary`。确认命中投毒规则的总结（写入 `confirmed_at`，不修改 `edited_at`，幂等），使其重新对有权限的 agent 可见，记审计 `session_summary.confirm`。

### `GET /v1/sessions/{id}/transcript`（Experimental）

> **Experimental (may change in 1.x)**

在单个会话的脱敏原文片段内按关键词检索并返回带前后文的片段（约 2000 token/页）。参数：`?query=<必填>&page=1`。**仅属主本人及产生该会话的 agent 可访问**，仅有 `sessions` 权限的 agent 与无权访问者返回与不存在完全一致的 404 `not_found`。响应：`{"session_id","query","page","total_pages","has_more","next_page?","total_matches","expired","expired_message?","matches":[{"match_seq","entries":[{"seq","role","content","matched?","created_at"}]}],"notice?"}`；原文已过保留期或 `retain="none"` 时 `expired=true` 并附 `expired_message`。

### `GET /v1/injections`

`?session_id=&memory_id=&limit=`（默认 100，最大 500），新的在前 → `{"items":[Injection]}`。不带 `session_id` 时返回调用者可见的全部 agent 的注入。v0.3 `memory_id`：只返回包含这条记忆的注入（记忆详情页的"注入历史"）；需要该记忆的 read（否则 404），范围仍是调用者自己的 agent 的会话（别人会话的 query 是别人的 prompt，不暴露；全局次数看 `/v1/stats/injections`）。`GET /v1/sessions/{id}` 的 `injection_log` 也是同样的 Injection 形状。

**Injection**：`{"id","session_id","agent_id","event":"session-start|prompt","query","memory_ids":[…],"tokens","created_at","details":{"budget","tokens","chars","mode?","skipped?","pinned_over_budget?","items":[{"id","project_id","mode","tokens","score","reason","signals":{…}}]}}`。`signals` 是排名依据：会话开始为 `bound_project`、`scope_repo`、`source_repo`、`context_rank`、`use_count`、`human`、`score`；prompt 为 `rank`、`vector_score`、`fts_rank`。只有真正注入了内容才写日志；每条注入的记忆 `use_count` +1、更新 `last_used_at`。

v0.3 补充：

- `details.dropped`：没放进去的候选（最多 20 条）`[{"id","mode","tokens","score","reason":"budget|limit|char_cap|in_rules_file"}]`——`budget` 超出 token 预算（含 pinned 超预算），`limit` 超过 `auto_inject_limit`，`char_cap` 超过 `[inject] max_chars`，`in_rules_file`（**Experimental (may change in 1.x)**）表示记忆已同步在仓库规则文件的受管区块里，跳过以避免重复注入。
- `details.excluded_by_rules`（**Experimental (may change in 1.x)**）：因已在仓库规则文件里而被排除的候选条数；即使本次实际注入为 0 条，只要排除了记忆也会记一条日志，便于核对。
- `details.min_score`：prompt 注入当时的向量相似度阈值（`[inject] min_score`），会话开始的注入没有。
- `memories`：`{"<memory id>":{"kind","mode","status","project_id","content"（当前正文，截断到 200 字符）,"hit?":{"at","via":"transcript|mcp"}}}`，覆盖 `memory_ids` 和 `details.dropped` 里的全部记忆（被丢弃的候选没有 `hit`），读取时从记忆表取（不在注入日志里存正文，硬删除后就没有了）；调用者不可读的记忆不出现。`hit` 的定义见"统计"。
- 新增的记忆在被取代（`superseded_by` 非空）后不再注入。

### 记忆的秘钥标记

所有写入路径（REST、MCP、提炼、审核时的 `edited_content`）落库前过 `internal/secrets`：命中的值替换为 `[REDACTED:<type>]`，照常保存，不拒绝。Memory 多一个派生字段 `redactions`（如 `["aws_access_key"]`，从正文和 `source.excerpt` 里的标记算出）；REST 写接口另带响应头 `X-Quipu-Redacted: aws_access_key,…`，MCP 写工具的输出带 `redacted` 并在 `message` 里提示。

## 团队与邀请（v0.2）

除公开的邀请预览和注册外均**仅限用户**（agent 403）。看不到的团队一律 404。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/v1/teams` | 调用者所在的团队（含已归档）：`{"items":[TeamView]}`；实例管理员加 `?all=true` 看全部团队 |
| POST | `/v1/teams` | `{"name","description?"}` → 201 TeamView，调用者成为 owner。任何用户都可建团队；团队名全局唯一（不区分大小写），重名 409 |
| GET | `/v1/teams/{id}` | 成员或实例管理员 → TeamView |
| PATCH | `/v1/teams/{id}` | owner/admin。`{"name?","description?"}` → TeamView |
| POST | `/v1/teams/{id}/archive`、`/unarchive` | 仅 owner。归档期间**所有人**（含成员）对该团队的 project 都没有权限 |
| DELETE | `/v1/teams/{id}` | 仅 owner，且团队没有任何 project（含已归档）；否则 409，请改用归档。204 |
| GET | `/v1/teams/{id}/members` | 任何成员。`{"items":[Member]}`，按角色再按用户名排序 |
| POST | `/v1/teams/{id}/members` | owner/admin。`{"user":"<id 或用户名>","role?":"member"}` → 201 Member。已是成员 409（改用 PATCH）；禁用的用户 400 |
| PATCH | `/v1/teams/{id}/members/{user_id}` | owner/admin。`{"role"}` → Member |
| DELETE | `/v1/teams/{id}/members/{user_id}` | owner/admin；成员可以移除自己（退出）。204 |
| GET | `/v1/teams/{id}/invites` | owner/admin。`{"items":[Invite]}`，新的在前；**不含邀请码** |
| POST | `/v1/teams/{id}/invites` | owner/admin。`{"role?":"member","expires_in_hours?":168,"note?"}`（可无请求体；有效期 1 分钟到 720 小时）→ 201 `{...Invite,"code":"qi_…","url":"<public_url>/invite/<code>"}`。邀请码**只返回这一次**，只存 SHA-256 |
| DELETE | `/v1/teams/{id}/invites/{invite_id}` | owner/admin。吊销未使用的邀请，204 |
| GET | `/v1/invites/{code}` | **公开**。有效邀请的预览 `{"team_id","team_name","role","expires_at","invited_by?"}`；无效、过期、已用、已吊销一律 404 |
| POST | `/v1/invites/accept` | 已登录用户。`{"code"}` → TeamView（以邀请的角色加入）；已是成员 409；邀请无效 404 |
| POST | `/v1/invites/signup` | **公开**。`{"code","username","password","display_name?","email?"}` → 201 `{"user":User,"team":TeamView}`：创建普通用户（含默认个人 project）并加入团队，同一事务；之后照常 `POST /v1/auth/login`。用户名被占用 400（`field=username`） |

- **TeamView**：`Team` 字段（`id,name,description,created_at,updated_at,archived_at?`）加 `role?`（调用者的角色；实例管理员不是成员时省略）、`member_count`、`can_manage`。
- **Member**：`{"team_id","user_id","username","display_name","role","disabled?","created_at","updated_at"}`。
- **Invite**：`{"id","team_id","prefix","role","note?","created_by?","created_at","expires_at","accepted_by?","accepted_at?","revoked_at?","state":"pending|accepted|revoked|expired"}`。邀请是一次性的：第一个接受的人用掉它。
- 角色规则：
  - 角色上限见设计文档 3.2 节（viewer：read、inject、sessions；member：再加 write、update；admin/owner：全部，另可管理成员、邀请、团队 project 及其设置和审核；`sessions` 为 Experimental，仅涉及本人名下 agent，因此所有角色均允许）。
  - 只有 owner 能授予、修改或移除 owner 角色（含邀请 owner）；admin 管理 admin/member/viewer。
  - **最后一个 owner 不能被降级、移除或自行退出**（409）。
  - 实例管理员可以管理任何团队（用于恢复，例如 owner 离职），但和其他人一样，只有作为成员才能访问团队记忆。
  - 成员被移出后其名下 agent 对该团队 project 的权限立即失效（有效权限 = grant ∩ 角色上限），并且这些 grant 会被删除，重新加入时不会悄悄恢复。
- 团队 project 用 `POST /v1/projects {"kind":"team","team_id"}` 创建；成员给自己的 agent 授权用 `PUT /v1/agents/{id}/grants`，有效权限不会超过该成员的角色上限。

## 用户（v0.2）

仅限用户。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/v1/users` | `?ids=a,b`（解析用户名用）、`?q=`（v0.3，用户名或显示名包含该文本，不区分大小写；管理员还匹配 email，用于选择器）。实例管理员：全部用户、全部字段；普通用户：自己和同团队的成员，且不含 `email`、`has_password`（他人）。`{"items":[User]}` |
| POST | `/v1/users` | 仅管理员。`{"username","display_name?","email?","is_admin?":false,"password?"}` → 201 User，同时创建默认个人 project |
| GET | `/v1/users/{id}` | 可见范围同列表 |
| PATCH | `/v1/users/{id}` | `{"display_name?","email?","is_admin?","disabled?"}` → User。本人只能改自己的 `display_name`、`email`；其余需管理员。管理员不能禁用或降级自己；最后一个启用的管理员不能被禁用或降级（409）。`disabled=true` 立即注销该用户全部 Web 会话，其 agent 的 key 全部失效 |
| POST | `/v1/users/{id}/password` | 仅管理员。`{"password","must_change_password?":true}` → 204，并注销该用户全部会话；默认对方下次登录须修改（对自己无效）。修改自己的密码用 `/v1/auth/password` |
| DELETE | `/v1/users/{id}/2fa` | 仅管理员（需 step-up），且只能对**别人**（自己的用 `/v1/auth/2fa/disable`，否则 409）。移除对方的 TOTP 与恢复码（设备丢失），并吊销对方全部 Web 会话，幂等，204。写审计 `user.2fa_reset`（含 `sessions_revoked`） |
| GET | `/v1/users/{id}/sessions` | 仅管理员（需 step-up）。列出指定用户未过期的 Web 会话 `{"items":[WebSession]}` |
| DELETE | `/v1/users/{id}/sessions` | 仅管理员（需 step-up）。吊销指定用户全部 Web 会话（若目标是自己则保留当前会话），200 `{"revoked":N}`；写审计 `user.session_revoke_all` |
| DELETE | `/v1/users/{id}/sessions/{session_id}` | 仅管理员（需 step-up）。吊销指定用户的某个 Web 会话，204（不存在或属他人 404）；写审计 `user.session_revoke` |
| GET | `/v1/settings/security` | 仅管理员。`{"require_2fa":false}` |
| PUT | `/v1/settings/security` | 仅管理员。`{"require_2fa":true}`：所有用户登录后必须先开启 2FA。管理员自己未开启时 409 |

CLI：`quipu user add <username> [--admin] [--password-stdin] [--display-name] [--email]`、`quipu user list [--json]`、`quipu user disable|enable <username>`、`quipu team create|list|members|add|role|remove|invite|project ...`（`--user` 指定以谁的身份操作，默认第一个管理员）。

## 审计日志（v0.2）

`GET /v1/audit`，仅限用户（agent 403）。

- 过滤：`actor_type=user|agent|system`、`actor_id`、`project_id`、`action`（可多值；以 `.` 或 `*` 结尾表示前缀，如 `action=memory.`）、`target_type`、`target_id`、`since`、`until`（RFC 3339 或 `YYYY-MM-DD`；`since` 含、`until` 不含）、`limit`（默认 50，最大 200）、`cursor`。
- 响应 `{"items":[AuditEntry],"next_cursor?"}`，新的在前。**AuditEntry**：`{"id","actor":{"type","id"},"actor_name?","action","target_type","target_id","target_name?","project_id?","meta":{...},"created_at"}`。`target_name`（v0.3）：project / team / agent 名、用户名、API Key 名（无名时为前缀）；记忆为正文前 80 个字符，且只在调用者有该记忆所在 project 的 read 时给出（管理员看不到非成员团队的记忆正文）；目标已删除时省略。
- 可见范围：
  - 实例管理员：全部（含全局条目：用户管理、provider 设置、登录失败）。
  - 普通用户：自己个人 project 的条目；自己是 owner/admin 的团队 project 的条目；自己管理的团队的条目（`target_type=team`）；以及不属于任何 project、由自己或自己名下 agent 执行的条目（如登录、agent/key/grant 变更）。指定不可见的 `project_id` 返回 404。
- `meta` 记录前后差异摘要，**从不记录秘钥和记忆全文**：记忆只记 `content_hash`、`content_len`，字段变化记为 `[旧, 新]`（`kind`、`mode`、`status`、`trust`；scope/到期时间只记是否变化），project 设置记 `settings` 差异，reason 截断到 200 字符。Web 请求还会记 `ip`（TCP 对端）、`user_agent`、`request_id`，以及仅供参考的 `forwarded_for`。
- 动作名（`action`）：

  | 类别 | 动作 |
  |---|---|
  | 记忆（v0.3） | `memory.relate`、`memory.unrelate`（meta：`from_id`、`to_id`、`type`、`note?`；跨 project 时两边各一条）、`memory.decay`（衰减任务把记忆降为 manual，actor 为 system） |
  | 记忆 | `memory.create`、`memory.update`、`memory.archive`、`memory.unarchive`、`memory.restore`、`memory.delete`（软删除）、`memory.purge`（硬删除）、`memory.confirm`、`memory.promote` |
  | 会话总结（Experimental） | `session_summary.update`、`session_summary.delete`、`session_summary.confirm` |
  | 审核 | `review.create`（agent 的修改进入审核）、`review.approved`、`review.rejected` |
  | Project | `project.create`、`project.update`、`project.archive`、`project.unarchive`、`project.settings`、`project.bind`、`project.unbind` |
  | Agent | `agent.create`、`agent.update`、`agent.enable`、`agent.disable`、`agent.delete`、`api_key.create`、`api_key.revoke`、`grant.put`、`grant.delete`、`grant.replace` |
  | 团队 | `team.create`、`team.update`、`team.archive`、`team.unarchive`、`team.delete`、`team.member.add`、`team.member.role`、`team.member.remove`、`team.member.leave`、`team.invite.create`、`team.invite.revoke`、`team.invite.accept` |
  | 用户与认证 | `user.create`、`user.update`、`user.disable`、`user.enable`、`user.password`、`user.signup`、`auth.login`、`auth.login_failed`、`auth.logout` |
  | 设置 | `settings.provider.update` |
  | 导入导出 | `import`、`export`（每个 project 一条，带格式和数量） |

## 导入导出（v0.2）

仅限用户（agent 403），导入需要目标 project 的 write，导出需要 read。格式说明（含 Mem0 字段映射）见设计文档第 13 节。

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/v1/import` | 两种请求形式：`multipart/form-data`（文件放在 `file` 字段，其余为表单字段），或请求体直接是文件、选项放查询参数。选项：`format=quipu-jsonl|mem0|markdown`（省略则按内容和文件名检测）、`project_id`（目标 project；省略时按文件中的 project 或 `project_by`）、`dry_run=true`、`project_by=app|agent|user`（mem0）、`filename`（非 multipart 时用于检测和 Markdown 标题）。文件上限 64 MiB → 200 ImportReport |
| GET | `/v1/export` | `?project_id=a,b`（省略为全部可读 project）`&format=quipu-jsonl|markdown&status=...`（`all` 或逗号分隔；quipu-jsonl 默认全部状态，markdown 默认 `active`）。quipu-jsonl → `application/x-ndjson` 附件；markdown 单个 project → `text/markdown`，多个 → `application/zip`（每个 project 一个 .md） |

- **ImportReport**：`{"format","dry_run","total","created","updated","unchanged","duplicates","skipped","errors","redacted","projects_created":[{"ref","id","name","kind"}],"items":[{"line","status":"created|updated|unchanged|duplicate|skipped|error","memory_id?","project_id?","external_id?","reason?","redactions?":[...]}],"items_truncated?"}`。`items` 最多 5000 条。
- 整个导入在一个事务里完成；`dry_run` 计算完整报告后回滚，因此预览与实际结果一致。
- 去重：目标 project 中已有相同 content hash（忽略大小写和空白）的非删除记忆，或文件中前面已出现过 → `duplicate`；quipu-jsonl 中 id 已在目标 project → `duplicate`。
- 秘钥：导入内容（正文、来源摘录、quipu-jsonl 的历史快照）落库前经过 `internal/secrets` 脱敏为 `[REDACTED:<type>]`，记录照常导入（不拒绝），该条带 `redactions`，报告的 `redacted` 计数；导入后的 Memory 也带派生字段 `redactions`。
- 导出不含 agent、key、grant 和 provider 秘钥；每次导出写审计（`export`）。

CLI：`quipu import <file|-> [--format] [--project] [--project-by] [--dry-run] [--json] [-v]`、`quipu export [--project ...] [--format quipu-jsonl|markdown] [--status ...] [--out 文件或目录]`，直接读写本机数据库，以 `--user`（默认管理员）的身份执行。

## 记忆关系（v0.3，issue #25）

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/v1/memories/{id}/relations` | 需 read。`{"items":[RelationView]}`，旧的在前；另一端调用者不可读（或对 agent 已删除）的关系不出现 |
| POST | `/v1/memories/{id}/relations` | `{"to_id","type":"supersedes|related|contradicts","note?"}` → 201 RelationView。需要本记忆所在 project 的 update；`supersedes` 还要 `to_id` 所在 project 的 update，其余类型要 read。重复 409；`to` 已经取代本记忆时再反向取代 409；自己指向自己、未知类型 400；**agent 直接取代 `trust=human` 的记忆 403**（改用 `memory_add` 的 `supersedes`，会进审核） |
| DELETE | `/v1/memories/{id}/relations` | `{"to_id","type"}`（本记忆发出的关系）或 `{"from_id","type"}`（指向本记忆的关系），也可用同名查询参数 → 204。用户需要任一端的 update；agent 只能删自己建的、且要源端的 update。不存在 404 |

- **RelationView**：`{"from_id","to_id","type","direction":"outgoing|incoming","other":{"id","project_id","kind","mode","status","trust","content"（截断到 200 字符）},"effective":bool,"created_by":Actor,"created_by_name?","note?","created_at"}`。`effective` 只对 `supersedes` 有意义：取代者是 `active` 或 `archived` 时为 true。
- 语义：`supersedes`（from 取代 to）——to 不再被自动注入（会话开始和 prompt 都排除），检索时降权并标注 `superseded`，Memory 带 `superseded_by`；取代者还在审核中（pending）或已删除时不生效，取代者被恢复则重新生效。`related`、`contradicts` 只是链接，不影响注入和检索（`contradicts` 留给人判断）。关系随任一端的硬删除一起删除。不做图查询。
- 提炼：LLM 标了 `conflicts_with` 的新记忆强制进审核，并在审核项里提议 `supersedes`（只取同一 project 内的 active 记忆）；只是相似度触发的"疑似冲突"提议 `related`。批准时记录，`"supersede":false` 改记为 related。

## 记忆衰减（v0.3，issue #24）

- Project 设置 `decay`（`off|flag|demote`，默认 `flag`）、`decay_days`（默认 90）。
- **stale**（派生，不改记忆）：`status=active`、`mode=auto`，且最近活动时间早于 `decay_days` 天前。最近活动 = `last_used_at`（被注入或被检索返回）与 `updated_at`（任何修改，含恢复、改 mode）中较晚的一个。只看 `last_used_at` 的话，降级后被恢复的记忆第二天又会被降级，所以把修改也算作活动。`pinned`、`manual` 不衰减；`decay=off` 时没有 stale。
- `flag`：只标记。Memory 带 `stale:true`，列表可用 `?stale=true` 筛选，统计里有计数；注入照常。
- `demote`：后台任务每天（服务启动 2 分钟后第一次）把 stale 且 `trust≠human` 的记忆改为 `mode=manual`：执行者 system，版本 `op=update`、reason `decay: not used for N days (project decay=demote)`，审计 `memory.decay`，每个 project 每次最多 500 条。可恢复：恢复上一个版本或把 mode 改回 auto（修改会刷新 `updated_at`，之后重新计时）。`trust=human` 的记忆只标记不降级（人确认过的不自动动）。

## 统计（v0.3，issue #21）

三个接口均为 **仅用户**（agent 403），`GET`，参数：

- `project_id`：逗号分隔或重复；省略为调用者可读的全部 project（含已归档）；有不可读的 404。
- `days`：窗口天数，1–365，默认 30。窗口是 UTC 日历日：从 `days-1` 天前的 00:00 到现在，时间序列每天一项（含 0）。
- `top`（只用于 injections）：1–50，默认 10。

所有响应都带窗口回显 `{"days","since","until","project_ids":[...]}`。数据只来自可见 project：记忆计数按 project 过滤；注入按"注入项所属 project"过滤；提炼按会话绑定的 project（`sessions.project_id` 或 `personal_project_id`）过滤。

### `GET /v1/stats/overview`

```
{days, since, until, project_ids,
 "memories": {"total": 非删除的记忆数, "by_status": {"active","pending","archived","deleted"}},
 "active": {"total", "by_kind": {fact,…}, "by_mode": {pinned,auto,manual}, "by_trust": {human,agent}},
 "stale": {"total", "human": 其中 trust=human（只标记）, "demotable": decay=demote 的 project 中将被降级的},
 "pending_reviews": 调用者能审核的 project 中待审核数,
 "trend": [{"day":"YYYY-MM-DD","created","modified","archived","deleted"}],
 "writers": [{"type":"agent|user|system","agent_id?","agent_name?","harness?","count"}],   窗口内新建记忆数，按数量倒序
 "projects": [{"id","name","kind","archived","memories","active","pending","stale","pending_reviews","decay","decay_days"}]}
```

- `trend` 按版本操作计：`created`=create，`modified`=update/restore/approve/confirm，`archived`=archive，`deleted`=delete（软删除）。来自 `memory_activity_days` 汇总表（随版本写入由触发器累加），记忆被硬删除后历史计数保留。
- `writers` 按记忆的来源 agent（`source.agent_id`）归属；人写的记为 `user`，导入等系统写入为 `system`。

### `GET /v1/stats/injections`

```
{days, since, until, project_ids,
 "injections","items","tokens","avg_tokens","avg_budget_utilization",
 "hit_items","hit_rate","injections_with_hit","injection_hit_rate",
 "by_event": {"session-start": {同上字段}, "prompt": {同上字段}},
 "hits_via": {"transcript": n, "mcp": n},
 "series": [{"day","injections","items","hits","tokens"}],
 "top": [{"memory":{"id","project_id","kind","mode","status","trust","content"},"injections","hits","tokens","last_injected_at"}],
 "never_injected_auto": n, "active_auto": n, "hit_window_minutes": 120}
```

指标定义：

| 字段 | 定义 |
|---|---|
| `injections` | 窗口内至少注入了一条可见 project 记忆的注入次数（一次注入跨多个 project 只算一次） |
| `items` | 注入的（注入, 记忆）对数，只计可见 project 的记忆 |
| `tokens` | 这些记忆条目自身的 token 估算之和（不含注入块的头尾） |
| `avg_tokens` | 每次注入整体的 token 数（含头尾，即 `injection_log.tokens`）的平均 |
| `avg_budget_utilization` | 每次注入 `tokens / budget` 的平均（0–1；budget 为 0 的不计） |
| **命中（hit）** | 一条注入的记忆被"再次使用"的近似：① 同一会话中、注入之后上报的 **assistant 消息或工具调用/结果** 里出现了该记忆的 id（如模型引用 `[m:…]`、调用 `memory_get`/`memory_update` 时带 id，或工具结果返回了它；transcript 上报前已剥掉注入块本身，用户消息不算），记 `via=transcript`；② 同一个 agent 在注入后 **2 小时内** 通过 MCP `memory_get`、`memory_update`、`memory_archive` 访问了这条记忆，记 `via=mcp`。每个（注入, 记忆）最多一次命中，取最先发生的。没有上报 transcript 的 harness 只能靠 ②；刚发生的注入可能稍后才变成命中 |
| `hit_rate` | `hit_items / items` |
| `injection_hit_rate` | 至少一条命中的注入 / `injections` |
| `top` | 窗口内注入次数最多的记忆（记忆已硬删除的略去），`content` 截断到 200 字符 |
| `never_injected_auto` | 可见 project 中 active、`mode=auto` 且**从未**被注入过的记忆数（不受窗口限制；清理候选），`active_auto` 为同范围的总数 |

### `GET /v1/stats/usage`

```
{days, since, until, project_ids,
 "extraction": {"runs","ok","failed","skipped","llm_calls","input_tokens","output_tokens","duration_ms","avg_duration_ms","proposed"},
 "outcomes": {"created","pending_review","duplicate","update_proposed","archive_proposed","skipped"},   策略引擎对 LLM 提议的处理结果计数
 "extraction_by_model": [{"provider","model", 同 extraction 字段}],
 "extraction_series": [{"day","runs","failed","input_tokens","output_tokens","duration_ms"}],
 "providers?": {"scope":"instance",
   "llm": [{"kind":"llm","provider","model","purpose","calls","errors","items","input_tokens","output_tokens","duration_ms"}],
   "embedding": [{"kind":"embedding","provider","model","purpose","calls","errors","items","input_tokens","output_tokens":0,"duration_ms"}],
   "series": [{"day","llm_calls","llm_input_tokens","llm_output_tokens","embedding_calls","embedding_items","embedding_est_tokens"}]}}
```

- `extraction*` 来自 `extraction_runs`（token 为提供方报告的值，含思考 token）；`avg_duration_ms` 只算 ok 和 failed 的运行。`provider` 从运行记录的模型名 `provider/model` 拆出。
- `providers` 是**整个实例**的 provider 调用计数（provider 调用不归属到 project），只对实例管理员、且没有 `project_id` 过滤时返回。由进程内计数器每 30 秒（及退出时）写入 `provider_usage` 表，按天、kind、provider、model、purpose 汇总。`purpose`：`extract`（提炼）、`query`（检索和注入的查询向量）、`index`（记忆向量化、重建）、`test`（连通性测试）、`other`。embedding 的 `items` 是文本条数，`input_tokens` 是按 `internal/tokens` 的**估算**；LLM 的 token 是提供方报告的值。
- 性能：十万条记忆、二十五万个版本、两万次注入（六万条注入项）、五千次提炼的数据集上，三个接口在 de（AMD EPYC）上最慢一次分别约 140 ms / 150 ms / 30 ms（`days=365`；`days=30` 约 60 / 90 / 15 ms），基准见 `internal/service/stats_bench_test.go`（`go test ./internal/service -run '^$' -bench Stats -benchtime 10x`，超过 200 ms 即失败，同时检查查询计划用到了索引）。

### `GET /v1/stats/report`（Experimental）

> **Experimental (may change in 1.x)**

只读的自用周报与采集健康检查端点，同时支持**用户会话与 Agent API Key**（因此开发机上的 `quipu report usage` 可直接复用 `quipu login` / `client.toml` 凭据调用），结果严格限定在调用者拥有 `read` 权限的 project 范围内。

查询参数：`project_id`（逗号分隔或重复，默认全部可读 project）、`since`（相对时长如 `7d`/`24h`、`YYYY-MM-DD` 或 RFC3339 时间戳）、`days`（`since` 省略时的天数，1–365，默认 7）、`top`（`injection.top_injected` 长度，1–50，默认 10）。

```
{generated_at, window: {days, since, until, project_ids}, projects: [{id, name, kind}],
 capture: {sessions, fragments, last_reported_at?, by_harness: [{harness, sessions, fragments, last_reported_at?}],
           health: {recent_window_sessions, harnesses: [...], alerts: [{harness, code, severity, message, ...}]}},
 extraction: {total_runs, by_status, skipped_reasons: [{reason, count}], skipped_no_llm,
              outcomes: {created, duplicate, pending_review, update_proposed, archive_proposed, skipped},
              per_run_avg: {created, duplicate, pending_review, skipped},
              server_path: {runs, ok, failed, skipped, duration_ms, avg_duration_ms, input_tokens, output_tokens},
              client_path: {同上}},
 quality: {created_in_window, rejected_count, archived_count, edited_count, merged_count, noise_count,
           rejected_rate, archived_rate, edited_rate, merged_rate, noise_rate,
           pending_reviews, oldest_pending_at?, oldest_pending_hours?, poisoning_hits},
 injection: {session_start: {injections, items, avg_items, avg_chars, avg_tokens},
             prompt: {同上},
             top_injected: [{id, project_id, kind, mode, preview, injections, hits, tokens, last_injected_at}],
             active_memories, never_injected, never_injected_rate, active_auto, never_injected_auto, excluded_by_rules}}
```

- **隐私保护**：响应绝不返回记忆正文，`injection.top_injected[].preview` 严格截断至最多 40 个字符。
- `capture.health.alerts` 在某 harness 近 10 个会话解析率过低（`low_parse_rate`）或完全没有片段（`zero_fragments`）时报警。
- `extraction.skipped_no_llm` 单独标出因未配置 LLM 而跳过的提炼次数；`server_path` 与 `client_path` 按 `extraction_runs.model` 是否以 `client:` 开头拆分。
