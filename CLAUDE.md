# Quipu 开发约定（给人和 agent）

设计见 `docs/design.md`，规划见 `docs/roadmap.md`，任务以 GitHub issue 为准（evilgaoshu/quipu）。

## 技术栈（2026-11-28 定，取代设计文档中的 Python 方案）

- **服务端和 CLI：Go，单二进制** `quipu`。子命令：`serve`、`init`、`hook <event>`、`install <harness>`、`agent`、`import`、`export`、`reindex`、`doctor`、`version`、`login`、`logout`、`profile`。
- **主存储：SQLite**，驱动 `modernc.org/sqlite`（纯 Go，无 CGO），WAL 模式，FTS5 做关键词检索。`CGO_ENABLED=0` 必须能编译。
- **向量**：默认存在 SQLite（float32 BLOB）里，进程内暴力余弦检索，规模目标是单实例十万条以内。Qdrant 作为可选后端（`internal/index` 接口）。没有配置 Embedding 时退化为纯 FTS5 检索，不能报错。
- **2026-12-01 战略调整**：不再以"单二进制、易分发"为卖点；**优先支持 Qdrant**（服务端和团队部署的推荐后端，新功能和检索改进要同时覆盖 Qdrant，不能只在 SQLite 向量上做）；**管理后台优先做安全防护**（新增管理类接口或页面时考虑认证强度、二次验证、审计和限流）。单二进制和 `CGO_ENABLED=0` 仍然保持，只是不作为卖点。详见 `docs/roadmap.md` v1.1 与 #59–#63。
- **2026-12-22 补充**：**团队部署用 Qdrant，个人用 SQLite**；个人实例超过约 5 万条记忆时也可选 Qdrant。新功能在两种部署下都要可用。Embedding 按用途可选：主要服务按提问自动注入和提炼去重，agent 主动搜索不依赖它。后续路线为分层记忆，见 `docs/design-layered-memory.md`。
- **LLM / Embedding provider**：默认支持两种
  - `openai`：OpenAI 兼容接口（`/v1/chat/completions`、`/v1/embeddings`），可配 base_url。
  - `gemini`：Gemini 原生接口（`/v1beta/models/{m}:generateContent`、`:batchEmbedContents`，头 `x-goog-api-key`），可配 base_url。
  - 每个 embedding 记录 provider、model、dim。Gemini embedding 用 `outputDimensionality`，默认 768。
- **HTTP**：标准库 `net/http`（Go 1.22+ 路由模式）。REST 在 `/v1`，MCP（Streamable HTTP，`github.com/modelcontextprotocol/go-sdk`）在 `/mcp`，Web UI 静态文件用 `go:embed` 挂在 `/`。
- **Web UI**：`web/`，React + Vite + TypeScript，构建产物拷到 `internal/webui/dist` 再 embed。
- **官网**：`site/`，静态站，部署到 de 上的 quipumem.com。
- Go 版本：`go 1.25`（最低语言版本）；构建工具链由 go.mod 的 `toolchain go1.26.12` 指定（Go 1.25 已停止维护，标准库有已知漏洞）。de 上的 `/usr/local/go/bin/go` 会自动下载该工具链，发布时不要用 `GOTOOLCHAIN=local`。升级工具链后跑 `govulncheck ./...`。

## 目录

```
cmd/quipu/            main
internal/config       配置（~/.quipu/config.toml + QUIPU_* 环境变量）
internal/store        SQLite 打开、迁移（embed 的 migrations/*.sql，按文件名顺序执行并记录）、仓储
internal/domain       领域类型
internal/authz        权限计算
internal/provider     llm、embedding（openai、gemini）
internal/index        向量索引接口与实现
internal/search       混合检索（FTS5 + 向量，RRF）
internal/jobs         jobs 表队列与 worker
internal/harness      各 harness 的事件、hook 输入/输出格式、transcript 解析、读 .git（服务端与 hook 客户端共用）
internal/capture      hook 会话记录、Project 绑定、片段存储、提炼入队、保留期
internal/inject       注入策略与 token 预算
internal/extract      会话提炼
internal/digest       审核摘要的判定规则（纯函数，不访问数据库；回放工具在 evals/digest）
internal/tokens       token 估算
internal/secrets      秘钥扫描与脱敏
internal/api          REST handler
internal/oauth        MCP OAuth 2.1 授权服务器（元数据、注册、授权码+PKCE、令牌、吊销、同意页模板）；HTTP 在 internal/api/oauthapi
internal/mcpserver    MCP 工具
internal/webui        embed 的前端产物
internal/hook         hook 客户端（调用服务端，必须快）
internal/install      harness 安装器（claude-code、codex、gemini-cli …）
internal/importexport 导入导出
internal/audit        审计日志
internal/service      领域服务（Project/Memory/Agent/Key/Grant），权限与信任规则只在这里检查
internal/app          依赖装配（*app.App），各工作流的 wire_<area>.go
internal/server       组装 HTTP handler（/healthz、/v1、/mcp、/）与 serve 生命周期
internal/cli          cobra 子命令，每个命令一个 cmd_<name>.go
internal/buildinfo    版本信息（ldflags 注入）
internal/contract     接口冻结测试（REST ↔ docs/openapi.yaml、MCP 工具与 CLI 命令树快照）
site/docsgen          文档站生成器（quipumem.com/docs，独立 Go module）
internal/totp         TOTP/HOTP（RFC 6238/4226）与 otpauth URI；2FA 业务在 internal/service/mfa.go，REST 在 internal/api/mfa
internal/textseg      FTS/sparse 切分：CJK 连续串转重叠 bigram、停用词过滤、复合标识符短语提取；精确过滤用 textseg.MatchQuery（AND），混合检索/宽松回退用 textseg.MatchAnyQuery（OR），Qdrant sparse 复用 IndexTokens/QueryTerms/CompoundPhrases
web/  site/  evals/  docs/  integrations/
```

## 扩展点（多个 agent 并行开发时不改同一个文件）

- **REST 路由**：新建 `internal/api/<feature>/`，在 `init()` 里 `api.RegisterModule("<feature>", Register)`，`Register(r *api.Router, a *app.App)` 里用 `r.Handle("GET /v1/...", handler)` 挂路由（默认要求认证，公开路由加 `api.Public()`）。handler 返回 error 即可，领域错误自动映射为 `{"error":{"code","message"}}`。再加一个一行文件 `internal/server/module_<feature>.go`：`import _ ".../internal/api/<feature>"`。参考 `internal/api/projects`。
- **MCP 工具**：在 `internal/mcpserver/tool_<name>.go` 里 `init()` 调 `RegisterTools("<name>", fn)`，`fn` 里用 `AddTool(s, a, &mcp.Tool{...}, func(ctx, p *domain.Principal, in In) (Out, error))`。输入输出结构体只用普通 JSON 类型（时间用 string，权限用 []string）。参考 `tool_memory_get.go`。
- **认证方式**：Web 会话等新认证用 `api.RegisterAuthenticator(name, order, fn)`，Bearer API Key 内置且最先尝试；其他前缀的 Bearer 令牌（OAuth `qpa_`）用 `api.RegisterBearerPrefix(prefix, fn)`。服务端渲染的页面和静态资源用 `api.Internal()` 标记，不进入接口契约。
- **依赖**：每个工作流一个 `internal/app/wire_<area>.go`（retrieval、api、hooks、teams、web），里面是嵌入 `App` 的依赖结构体和 `init<Area>`。只改自己的文件；后台 goroutine 用 `a.AddBackground`，清理用 `a.OnClose`。
- **记忆变更钩子**：`a.Memories.AddHook(func(ctx, q *store.Q, ev service.MemoryEvent) error)` 在同一事务内执行（outbox：入队索引 job 等）。
- **CLI**：每个子命令一个 `internal/cli/cmd_<name>.go`，`init()` 里 `addCommand(...)`。占位命令（hook、install、import、export、reindex）各自一个文件，实现时直接替换。
- **仓储方法**：加在 `internal/store/<aggregate>.go` 的 `*store.Q` 上，事务用 `st.InTx(ctx, func(q *store.Q) error)`。

## 迁移编号分配

迁移在 `internal/store/migrations/NNNN_name.sql`（小写蛇形），按文件名顺序执行，每个文件一个事务，记录在 `schema_migrations`（含 checksum，已应用的迁移被修改会拒绝启动）。为避免并行分支撞号，按工作流分区段：

| 区段 | 归属 |
|---|---|
| 0001–0009 | 核心 schema（地基） |
| 0010–0019 | provider / 检索 / 向量索引 / jobs |
| 0020–0029 | REST / MCP 接口 |
| 0030–0039 | hooks / 注入 / 提炼 / 秘钥扫描 |
| 0040–0049 | 团队功能 |
| 0050–0059 | Web UI（登录会话等） |
| 0060–0069 | v0.3 后端：统计、记忆衰减、记忆关系（0060 memory_relations、0061 stats） |
| 0070–0079 | v1.0 MCP OAuth 授权服务器与多机登录（0070 oauth：clients、grants、codes、tokens；`internal/oauth`） |
| 0080–0089 | v1.1 管理后台安全：两步验证、强制改密、会话管理（#61–#63；0080 user_security：users.must_change_password、user_totp、user_recovery_codes、instance_settings；0081 web_session_security：web_session_security） |
| 0090–0099 | v1.1 Qdrant 一等支持（#59） |
| 0100–0109 | #49 备份与恢复 |
| 0110–0119 | #47 记忆来源 |
| 0120–0129 | #48 记忆投毒防护 |
| 0130–0139 | #58 公开 Demo（演示模式） |
| 0140–0149 | #45 客户端提炼（harness 自己的 LLM） |
| 0150–0159 | #46 规则文件同步 |
| 0160–0169 | 本地一键打开（`quipu open` 一次性本地登录票据） |
| 0170–0179 | v1.2 会话记忆（会话总结、技能记录、规则快照；`docs/design-layered-memory.md`） |
| 0180–0189 | v1.3 事实归属（机器） |
| 0190–0199 | v1.4 规律与夜间整理 |
| 0200+ | 之后按需分配，先在此表登记 |

分支可能以任意顺序合入，编号较小但未执行的迁移也会被执行，所以各区段的迁移只能依赖核心区段（0001–0009），不能依赖其他区段。

迁移规则（v1.0 起的前滚保证，详见 `docs/compatibility.md`）：

- **已发布（已合入 main）的迁移不可修改**，checksum 校验会拒绝启动；改动只能新增迁移。
- **只增不删**：加表、加列（可空或带默认值）、加索引。删列/改名分两步跨版本：先发一个不再读写该列的版本，至少一个 minor 版本之后再删。
- **只能前滚，不支持降级**。`quipu serve` 等打开数据库时，若库里已有数据且有待执行迁移，先用 `VACUUM INTO` 备份为 `quipu.db.bak-<旧 schema 版本>-<UTC 时间>`（保留最近 3 份），备份失败则不迁移。`quipu migrate --dry-run` 列出待执行迁移，`quipu migrate [--no-backup] [--json]` 显式执行。
- **升级测试**：`internal/store/upgrade_test.go` 用 `internal/store/testdata/released-versions.txt` 里每个已发布版本产出的数据库（`testdata/upgrade/v<版本>/`，由 `seed.sh` 用发布的二进制只通过 CLI 和 REST 生成）迁移到当前代码，逐字段比对旧版本记录的 GET 响应并做读写。CI 的 `upgrade` job 还会从 GitHub Release 下载二进制现场生成。**每次发布后**把版本加进 `released-versions.txt` 并 `make upgrade-fixture RELEASE=x.y.z` 提交固件，列表只增不删。

## 接口冻结（v1.0 起）

公开接口（REST `/v1`、MCP 工具名与参数、CLI 命令与 flag、配置键、hook 入口、数据目录格式）在 1.x 内只能做向后兼容的新增；破坏性变更只在 2.0，且先弃用至少一个 minor 版本（`api.Deprecated(...)` 发 `Deprecation`/`Sunset` 头）。规则见 `docs/compatibility.md`。

- **新增 REST 端点**：同时在 `docs/openapi.yaml`（英文，OpenAPI 3.1）写 path/operation（公开路由写 `security: []`）和用到的 component schema，并在 `internal/contract/schemas_test.go` 的 `schemaTypes` 里登记 schema 对应的 Go 类型；`docs/api.md` 照常更新。
- **新增/修改 REST 端点、MCP 工具、CLI 命令或 flag 后**：`go test ./internal/contract -update`（或 `make contract UPDATE=1`），把 `internal/contract/testdata/*.golden.json` 的变化一起提交。契约测试会双向比对已注册路由与 `openapi.yaml`、schema 字段与 Go 类型；删除/改名/改类型/新增必填参数会被判为破坏性变更，即使 `-update` 也失败。
- `/v1` 响应都带 `Quipu-Api-Version: 1`（`api.APIVersion`），`/healthz` 返回 `api_version`。

## 构建与测试：一律在远程机 de 上跑

本机只读写代码和做 git 操作。编译、测试、npm install、docker build 都在 de 上：

```bash
rsync -az --delete --exclude node_modules --exclude .git --exclude /dist --exclude /web/dist ./ de:/root/work/quipu-<你的分支名>/
# 注意：不要写成 --exclude dist，那会把 internal/webui/dist/.keep 也排除掉，导致 go:embed 编译失败。
ssh de 'cd /root/work/quipu-<你的分支名> && export PATH=/usr/local/go/bin:$PATH && go build ./... && go test ./...'
```

每个 agent 用自己独立的远程目录，避免互相覆盖。长任务用 `nohup` 或 `tmux`。

例外：harness 实测（本机的 `codex`、`claude`）可以在本机跑，需要的二进制从 de 交叉编译好拉回来（本机也是 linux/amd64）。

## 测试用的模型网关

- 凭据在 `~/.config/quipu/dev.env`（本机和 de 上都有，权限 600），变量：`QUIPU_TEST_BASE_URL`、`QUIPU_TEST_API_KEY`、`QUIPU_TEST_LLM_MODEL`（gemini-4-hydrogen）、`QUIPU_TEST_EMBED_MODEL`（gemini-embedding-2）。
- 网关同时支持 OpenAI 格式和 Gemini 原生格式，两种 provider 都用它测。
- gemini-4-hydrogen 是思考模型，思考会消耗输出 token，`max_tokens` 至少给 4096。
- 需要真实模型的测试用 build tag `live` 或环境变量开关，默认 `go test ./...` 不访问网络。

## 规则

- **绝不提交秘钥**。key 只从环境变量或 `dev.env` 读。提交前 `git diff --cached | grep -E 'sk-[A-Za-z0-9]{20,}'` 必须为空。
- 仓库是公开的。不要提交个人信息、本机路径、真实会话记录。
- 代码注释和标识符用英文；docs/ 下的设计类文档用中文；README 和用户文档用英文。
- `gofmt`、`go vet` 通过；新功能要有测试。
- 提交信息用 Conventional Commits，结尾加 `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`。
- 迁移文件命名 `NNNN_name.sql`，已合入 main 的迁移不得修改，只能新增。
