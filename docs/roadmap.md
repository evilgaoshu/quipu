# Quipu 项目规划

> 状态：v0 · 2026-11-28 · 对应 [设计文档](design.md) 第 15 节路线图
>
> 每个阶段在 GitHub 上对应一个 Milestone，每项任务对应一个 issue。本文档只记录范围和验收标准，进度以 issue 为准。
>
> 2026-11-28 更新：技术栈改为 **Go 单二进制 + SQLite（modernc，WAL）+ FTS5**，LLM / Embedding 默认支持 OpenAI 兼容接口和 Gemini，工程约定见仓库根目录 `CLAUDE.md`。另增官网 quipumem.com。
>
> 2026-12-01 状态：**v1.0 已完成**，本文档的规划全部落地。v0.1.0 于 2026-11-29 发布；v0.2、v0.3 没有单独发版，其范围与 v1.0 的接口冻结（`docs/openapi.yaml` + 契约测试）、只前滚的迁移与迁移前自动备份、MCP OAuth、多机方案（`quipu login`）、文档站一起在 **1.0.0** 发布，详见 `CHANGELOG.md`。1.x 内的兼容承诺见 [compatibility.md](compatibility.md)。之后的工作以 GitHub issue 为准，本文档不再更新具体任务。

## 总体节奏

| 阶段 | 目标 | 估计用时* |
|---|---|---|
| **P0 准备** | 摸清竞品，先验证风险最大的部分，搭好工程骨架 | 1–2 周 |
| **v0.1 单人可用** | 作者本人每天在 Claude Code 里使用，比 claude-mem 顺手 | 6–8 周 |
| **v0.2 小团队** | 2–5 人共享 Project，不会互相污染记忆 | 4–6 周 |
| **v0.3 可推广** | 有数据证明效果，部署省心，支持多个 harness | 4–6 周 |
| **v1.0 稳定** | 接口冻结，数据迁移有保证 | 视反馈而定 |

\* 按一个人全职估算。业余时间开发的话，大约乘以 2.5。

---

## P0 准备阶段

1. **竞品实测**：OpenMemory、claude-mem、engram 各用 2–3 天，每次觉得不好用就记一条，整理成 `docs/competitors.md`。以后 README 里的卖点以此为依据。
2. **核实各 harness 的 hooks**：Gemini CLI、Codex CLI、Cursor、Antigravity 逐个确认支持哪些事件，能不能注入上下文，结果填回设计文档第 11 节。
3. **提炼效果试验（最关键）**：拿 10 段真实的 Claude Code 会话记录，用 2–3 个模型跑提炼 prompt，人工判断提炼出来的记忆能不能用。这是整个项目里最没把握的一环，效果不行的话先改设计。
4. **选定默认 Embedding 模型**（待决问题 5）：用小规模中英文检索集比较 `gemini-embedding-2` 不同输出维度，以及与纯 FTS5、RRF 混合检索的效果。
5. **工程骨架**：Go module、Makefile、gofmt / go vet / go test -race，GitHub Actions 跑 lint、测试和 `CGO_ENABLED=0` 交叉编译。
6. **占名**：发布渠道定为 GitHub Releases（多平台单二进制）+ `go install` + 安装脚本，官网域名 quipumem.com。

**验收**：提炼试验中可用记忆的比例达到预期（比如 ≥70%），Embedding 模型已选定，CI 能跑通。

---

## v0.1 单人可用

```
M1 存储与领域 ──┬─► M2 检索 ──┐
                └─► M3 接口 ──┼─► M4 Claude Code 集成 ──┐
                              └─► M5 Web ───────────────┴─► M6 发布
```

M4 和 M5 可以同时开发。

| 里程碑 | 内容 | 验收标准 |
|---|---|---|
| **M1 存储与领域** | SQLite（modernc，WAL）+ 内嵌 SQL 迁移；User、Project、绑定；Memory 的增删改查、版本表、软删除；Agent、Key（只存哈希）、Grant；权限服务（有效权限取交集） | 权限矩阵单测覆盖每种权限位与角色的组合 |
| **M2 检索** | Embedding provider（openai / gemini）；SQLite 向量存储与暴力余弦检索（Qdrant 可选）；jobs 表、outbox、worker；FTS5（CJK bigram）；混合检索（RRF）；无 Embedding 时退化为纯 FTS5；返回前回到 SQLite 复核权限；`quipu reindex` | 清空向量后 reindex 能完全恢复；没有权限的记忆一条都搜不出来 |
| **M3 接口** | REST `/v1`；MCP 的 6 个工具；CLI 命令 `serve`、`init`、`agent create`、`doctor` | Claude Code 能通过 MCP 增删改查和搜索记忆 |
| **M4 Claude Code 集成** | 轻量 `quipu hook` 客户端；SessionStart 和 UserPromptSubmit 注入（含 token 预算和排序）；PreCompact、Stop、SessionEnd 收集会话片段并批量提炼、去重；审核队列；秘钥扫描；插件打包；`quipu install claude-code` | hook p95 < 300ms；测试用的 token 不会出现在记忆里；注入不超出预算 |
| **M5 Web** | 登录；记忆列表、编辑、版本对比、恢复；审核队列；Agent 和 Grant 管理；模型设置和连通性测试 | 日常管理不用再碰 CLI |
| **M6 发布** | 前端构建产物 embed 进二进制；各平台二进制发布到 GitHub Releases；Quickstart 文档；作者连续使用 2 周并修掉发现的问题；发布 `0.1.0` | 新机器上下载二进制，`quipu init && quipu serve` 加 `quipu install claude-code` 在 5 分钟内跑通 |

**进入 M4 之前要定的**：待决问题 3（会话片段保留多久）。

---

## v0.2 小团队

- Team、成员角色、邀请；Team Project 和信任策略：默认只注入人确认过的记忆，agent 的改动先进审核。
- 审计日志，Web 上可按 agent、project、时间筛选。
- 注入日志页面：本次会话注入了哪些记忆、各占多少 token、为什么被选中。这是差异化卖点，优先做。
- 导入导出：quipu-jsonl、Mem0、Markdown。
- 个人记忆提升为团队记忆（先定待决问题 2）。
- 容器镜像与部署示例（可选接 Qdrant 服务端），附反向代理示例。

**验收**：3 人团队试用 1 周，没有出现越权访问或记忆被静默改写；从 Mem0 导入的数据检索结果正常。

## v0.3 可推广

- 统计面板：记忆数量、注入命中率、提炼成本。
- 更多 harness 适配，按 P0 的核实结果排优先级；只有 MCP 的工具先提供配置模板。
- `evals/`：编码场景数据集，加上 LongMemEval、LoCoMo 的检索子任务，小规模集合放进 CI。
- 记忆衰减（待决问题 1）、记忆之间的轻量关系（待决问题 6）。
- README 里放与 OpenMemory、claude-mem 的对比表，附评测数据。

## v1.0 稳定

- REST、MCP 接口冻结，制定版本策略。
- 数据库迁移保证可以前滚。
- MCP OAuth。
- 完整的文档站。
- 多机使用方案（待决问题 4）。

---

## 主要风险

| 风险 | 对策 |
|---|---|
| 提炼质量差，记忆全是噪音 | 放到 P0 先试验；默认进审核队列；按 project 配置提炼开关 |
| hook 拖慢 harness | Go 二进制冷启动快；`quipu hook` 只发一个 HTTP 请求，设短超时，服务端不可用时静默降级 |
| 暴力向量检索在规模变大后变慢 | 目标规模十万条以内；超出时切换到可选的 Qdrant 后端（`internal/index` 接口） |
| 没配置 Embedding 时检索效果差 | 退化为 FTS5 关键词检索（CJK bigram 切分）并在 `quipu doctor` 和 Web 上提示；Embedding 配置后后台补建索引 |
| 功能铺得太宽，迟迟发不了版 | v0.1 只服务作者本人，团队功能一律留到 v0.2 |
