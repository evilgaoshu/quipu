# 竞品调研（issue #1）

> 状态：P0 桌面调研 · 2026-11-28
>
> 方法：读官方 README 和文档，翻 GitHub issue（按评论数排序，再按关键词搜），对 Mem0 还只读地看了一个自建部署（mem0ai 2.2.1，Qdrant + Postgres）的 OpenAPI 和已安装的源码。**没有**长期试用任何一个产品，路线图里"各用 2–3 天"的部分没做，结论里凡是"体验"类的判断都来自 issue 里的用户反馈，不是我们自己的体验。
>
> Star 数取自 GitHub API（2026-11-28）：claude-mem 约 12.0 万，Mem0 约 7.0 万，Graphiti 约 3.3 万，Letta 约 2.6 万，engram 约 8 千，basic-memory 约 4.8 千。

## 1. 总览

| 维度 | Mem0 / OpenMemory | claude-mem | engram | basic-memory | Letta | Zep / Graphiti |
|---|---|---|---|---|---|---|
| 形态 | Python/TS SDK + REST 服务 + MCP；OpenMemory 是本地 MCP + UI | Claude Code 等的插件 + 本地 worker（Bun） | Go 单二进制：CLI、HTTP、MCP、TUI | Python MCP 服务，Markdown 文件为主存储 | 有状态 agent 服务端 | 时序知识图谱框架（Graphiti）+ 商业托管（Zep） |
| 谁决定写什么 | LLM 在 `add()` 时抽取事实（默认 `infer=True`） | 旁路的"观察者" LLM 把每次工具调用压缩成 observation | 主 agent 自己调 `mem_save` | 主 agent 调 `write_note` / `edit_note`，人也直接改文件 | agent 用工具自己改 memory block | LLM 从 episode 抽实体和关系 |
| 静默改写 / 删除 | 旧版本 LLM 直接决定 ADD/UPDATE/DELETE；v3 管线改成只 ADD，矛盾事实会堆积 | observation 是追加的，不改写；但存什么由观察者决定 | 同 `topic_key` 的保存会 upsert 覆盖 | agent 可以覆盖整篇笔记 | agent 可以随时改写 core memory | 旧事实**失效而不删除**（双时间轴） |
| 来源追溯 | metadata 自定义；无会话 / 原文摘录 | observation 有 ID，关联会话和工具调用 | 有会话和项目字段 | 文件本身，有 git 就有历史 | 消息历史可查 | 每条边都能追到 episode 原文 |
| 版本历史 | 有 `GET /memories/{id}/history` | 无（追加式） | 无 | 靠用户自己的 git | 文档未提供块编辑历史，写入整体替换、last write wins（2026-11-30 查阅 memory blocks 文档） | 有（失效时间、episode） |
| 权限与多 agent | `user_id` / `agent_id` / `run_id` 维度隔离；OpenMemory 有按 app 的访问控制 | 按项目目录；无 agent 级权限 | 按项目；会话绑定 | 按项目；文件系统权限 | 共享 block 可挂到多个 agent | `group_id` 分区 |
| 团队共享 | 托管平台（组织 / 项目） | 托管的 cloud sync | Git Sync（导出压缩块）+ 可选 Engram Cloud | Basic Memory Cloud / Teams（托管） | 服务端多 agent | Zep 托管 / BYOC |
| 注入是否可解释 | 只是检索结果，没有注入日志 | 会话开始注入 observation 索引，可显示各层 token 开销 | 由 agent 主动搜索 | 由 agent 主动搜索 | block 常驻系统提示，可见 | 由调用方决定 |
| 部署依赖 | 向量库（Qdrant 等）+ LLM + Embedding；自托管 REST 还要 Postgres | Node / Bun + SQLite + Chroma（向量用的 Python 侧车） | 无，单个 SQLite 文件 | Python（uv）+ SQLite，可选 Postgres | Postgres（pgvector）+ 服务端 | Neo4j / FalkorDB / Neptune + LLM + Embedding |
| harness 集成深度 | 主要靠 MCP；自托管的一键 hooks 还是开放 issue | **最深**：Claude Code 9 个 hook 事件，另支持 Codex、Cursor 等十余家 | MCP + Claude Code 插件 hooks + 14 个安装目标 | 仅 MCP | 自身就是 agent（Letta Code），不嵌入别家 | 参考级 MCP 服务端（无认证） |
| 许可证 | Apache-2.0 | Apache-2.0（README 徽章） | MIT | AGPL-3.0 | Apache-2.0 | Apache-2.0 |

## 2. Mem0 / OpenMemory

**是什么**：最知名的"agent 记忆层"。`Memory.add(messages)` 默认调 LLM 从对话里抽事实，写进向量库；`search()` 做语义检索。OpenMemory 是官方的本地 MCP 服务加 Web UI。

**写入机制（看了源码）**：自建部署里装的 mem0ai 2.2.1 用的是 "V3 PHASED BATCH PIPELINE"：取最近 10 条消息和 top-10 已有记忆，**一次 LLM 调用**（`ADDITIVE_EXTRACTION_PROMPT`，`response_format=json_object`）抽出要新增的记忆，再批量 embedding、按哈希去重后写入。几个值得注意的点：

- 这一版**只做 ADD**，不再产生 UPDATE / DELETE。旧版本"LLM 静默改写、删除"的问题变成了"矛盾事实越积越多"。用户报告见 [#4956](https://github.com/mem0ai/mem0/issues/4956)：先说"在 A 公司工作"、后说"换到 B 公司"，两条并存，检索不看时间，可能把 A 排在前面。相关的冲突处理 issue（#4896、#4904）被以"not planned"关闭，社区只能自己写定时清理脚本（[#5352](https://github.com/mem0ai/mem0/issues/5352)，54 条评论，是评论最多的 issue）。
- LLM 返回的 JSON 解析失败时，源码里只记一条 `logger.error`，然后当作"没有提炼出记忆"返回空列表，调用方无法区分"没有可记的"和"出错了"。embedding 部分失败时记忆会被静默丢弃（[#5245](https://github.com/mem0ai/mem0/issues/5245)）。
- REST 接口里有 `DELETE /memories`（删除某个身份的全部记忆）和 `POST /reset`（清空全部），都只要 admin 角色，没有二次确认或软删除。另有 CLI 的 `--dry-run` 被忽略、照样发出删除请求的 bug（[#7588](https://github.com/mem0ai/mem0/issues/7588)）。

**用户抱怨最多的**：

1. **噪音**：[#4573](https://github.com/mem0ai/mem0/issues/4573) 有用户审计了生产环境 32 天积累的 10 134 条记忆，**97.8% 是垃圾**：重复、幻觉出的"用户是 Google 的软件工程师"、同一条反馈循环幻觉复制了 668 份。换用 Claude Sonnet 4.6 做提炼也没有根本改善。v3 的提炼 prompt 过度抽取、自托管时没法调低（[#5730](https://github.com/mem0ai/mem0/issues/5730)）。
2. **矛盾与过时**：见上面的 #4956、#5352。
3. **静默丢数据**：#5245。
4. **写入前没有校验点**：有人想在"抽取完成"和"持久化"之间插一个事实核验钩子，发现没有扩展点（[#7283](https://github.com/mem0ai/mem0/issues/7283)）。
5. **非 OpenAI 模型的 JSON 不稳定**：[#3391](https://github.com/mem0ai/mem0/issues/3391)（Ollama，28 条评论）、[#3410](https://github.com/mem0ai/mem0/issues/3410)（gemini-2.5-flash）。
6. **与编码 agent 的集成**：自托管用户要"给 Claude Code / Codex 的一键 hooks + MCP"，issue 仍开放（[#5413](https://github.com/mem0ai/mem0/issues/5413)）；Cursor hooks 方案还停在 PRD（[#6370](https://github.com/mem0ai/mem0/issues/6370)）。

**来源与版本**：有 `GET /memories/{id}/history`；`metadata` 可以自定义，但没有会话、仓库、原文摘录这类一等字段。

**部署**：自托管 REST 要 Postgres、向量库、LLM 和 Embedding 四样东西。观察到的部署里 embedding 用的是 3072 维。

## 3. claude-mem

**是什么**：目前 star 最多的编码 agent 记忆插件。hooks 把每次工具调用（读了什么、改了什么、跑了什么）交给本地 worker，worker 里有一个"观察者"agent 把活动压缩成简短的 observation，会话结束时再写一份摘要。下次会话开始时注入一份 observation 索引，agent 需要细节时再用搜索工具去查（"progressive disclosure"）。

**事实**：Claude Code 上挂了 Setup、SessionStart、UserPromptSubmit、PreToolUse、PostToolUse、PostToolUseFailure、Stop、SubagentStop、SessionEnd 九个事件；另支持 Codex、Cursor、OpenCode、Gemini 等十几家，Copilot CLI、Goose 等只能搜索。存储是 SQLite + FTS5，向量检索靠 Chroma 侧车。秘钥靠用户手动包 `<private>` 标签排除。有 Web viewer、可选的 cmem.ai 云同步。

**用户抱怨最多的**：

1. **成本**：观察者对每次工具调用都要调一次 LLM。"用 Sonnet 做摘要贵得离谱……订阅不到 30 分钟就用完了"（[#855](https://github.com/thedotmack/claude-mem/issues/855)）。
2. **工程可靠性**：worker 端口冲突（[#380](https://github.com/thedotmack/claude-mem/issues/380)，34 条评论）；插件版本与 worker 版本不一致，导致每次 hook 都把 worker 杀掉（[#3857](https://github.com/thedotmack/claude-mem/issues/3857)、[#3940](https://github.com/thedotmack/claude-mem/issues/3940)）；数据库迁移遗漏（[#121](https://github.com/thedotmack/claude-mem/issues/121)）。维护者自己开了十几个"plan-N"重构 issue，其中 [#3605](https://github.com/thedotmack/claude-mem/issues/3605) 写明 hook 包装器"既不轻也不 fail-open"：每次调用都多起一个 login shell，macOS/Linux 上多花 250–420 ms，Git Bash 上 1–10 s。
3. **注入不相关内容**：并发会话的 observation 互相串（[#1737](https://github.com/thedotmack/claude-mem/issues/1737)，原因是 SessionStart 只按 `project` 查询）；UserPromptSubmit 每轮都塞一段约 40 行的"安全指南"（[#1079](https://github.com/thedotmack/claude-mem/issues/1079)）。
4. **侵入工作区**：在每个碰过的目录里留下 CLAUDE.md（[#609](https://github.com/thedotmack/claude-mem/issues/609)）。

**对 Quipu 的启示**：它证明了"hooks 自动注入 + 自动提炼"有很强的需求。它的问题集中在三处：每个事件都调 LLM，太贵；hook 太重；注入范围缺少会话和相关性约束。

## 4. engram（Gentleman-Programming/engram）

**是什么**：与 Quipu 技术路线最接近。Go 单二进制，SQLite + FTS5，提供 CLI、HTTP API、MCP（stdio，27 个工具）和 TUI，号称零依赖；`engram setup <agent>` 能写好 14 种 agent 的配置。共享靠 Git Sync（把记忆导出成压缩块提交进仓库）或可选的 Engram Cloud。MIT 许可。

**写入机制**：由主 agent 自己决定调 `mem_save`，没有旁路 LLM 提炼；相同 `topic_key` 的保存会 upsert。也就是说"写什么"取决于主 agent 的自觉。

**用户抱怨最多的**：

1. **会话状态机太复杂**：恢复已结束的 Claude Code 会话后，记忆写入被永久拒绝（[#1624](https://github.com/Gentleman-Programming/engram/issues/1624)，28 条评论）；"同一项目已有另一个活跃会话，无法保存"（[#1693](https://github.com/Gentleman-Programming/engram/issues/1693)）；会话绑定改写了 `mem_save` 的输入，导致自动模式下写入被拒（[#2231](https://github.com/Gentleman-Programming/engram/issues/2231)）。
2. **只有关键词检索**：给 FTS5 加语义检索层的请求至今开放（[#233](https://github.com/Gentleman-Programming/engram/issues/233)）。下面 Quipu 的检索实验（[embedding.md](research/embedding.md)）也显示，FTS5 对中文和跨语言查询基本无效。
3. Windows 上 SQLite 写入失败（[#1937](https://github.com/Gentleman-Programming/engram/issues/1937)）。

**对 Quipu 的启示**：单二进制 + SQLite 的路线已经被验证可行，用户也接受。差异要做在"自动提炼质量 + 语义检索 + 权限审核"上，而不是部署形态上。

## 5. basic-memory

**是什么**：以 Markdown 文件为唯一事实来源的"知识库"MCP 服务，人和 AI 读写同一批文件，SQLite 做索引，可选语义检索。主打和 Obsidian 互通。AGPL-3.0；团队版是托管的 Basic Memory Teams。

**写入机制**：AI 通过 `write_note` / `edit_note` 写，人直接改文件，没有 LLM 提炼管线。版本历史取决于用户自己有没有用 git。

**用户抱怨**：导入 ChatGPT 记录时同名文件被静默覆盖（[#2140](https://github.com/basicmachines-co/basic-memory/issues/2140)）；同步时唯一约束冲突（[#169](https://github.com/basicmachines-co/basic-memory/issues/169)）；按 frontmatter 设置只读或团队范围权限的请求（[#993](https://github.com/basicmachines-co/basic-memory/issues/993)，21 条评论，是评论最多的 issue），说明用户需要比"整个目录可写"更细的权限。

**对 Quipu 的启示**：可读、可编辑、可以放进 git 的纯文本格式很受欢迎。Quipu 的 Markdown 导出应该作为一等功能来做。但它不解决"自动记住"，和 Quipu 是互补关系。

## 6. Letta（原 MemGPT）

**是什么**：有状态 agent 平台。记忆分成常驻系统提示的 memory block（core memory），以及放在数据库里的 archival memory 和消息历史。agent 用工具自己改 block，block 可以挂到多个 agent 上共享。服务端依赖 Postgres（来源：<https://docs.letta.com/guides/agents/memory>）。

**相关问题**：通过持久的 core memory 跨会话投毒（[#3388](https://github.com/letta-ai/letta/issues/3388)）；重复标签导致过时的 core memory 内容静默留在编译后的 prompt 里（[#3397](https://github.com/letta-ai/letta/issues/3397)）；archival memory 缺少去重与合并（[#3116](https://github.com/letta-ai/letta/issues/3116)）。

**对 Quipu 的启示**：Letta 是"agent 自己管记忆"的极端，透明度取决于 agent 的自律，而且它要求你用它的 agent，不嵌入现有的编码 harness。#3388 恰好说明了 Quipu 的"信任级别 + 审核"有必要。

## 7. Zep / Graphiti

**是什么**：Graphiti 是开源（Apache-2.0）的时序知识图谱框架。从 episode（原始消息或文档）里用 LLM 抽取实体和关系，事实带有效期，信息变化时**旧事实被标记失效而不是删除**，每条边都能追溯到产生它的 episode。依赖 Neo4j 5.26、FalkorDB、Amazon Neptune 之一。自带的 MCP 服务端只是参考实现，"没有认证，也没有提示注入防护"。Zep 本体是托管或 BYOC 的商业服务（来源：<https://github.com/getzep/graphiti>）。

**用户抱怨**：LLM 调用多，限流和成本是常见问题，即使 `SEMAPHORE_LIMIT=1` 仍然被限流（[#787](https://github.com/getzep/graphiti/issues/787)），有人询问如何降低提炼成本（[#1193](https://github.com/getzep/graphiti/issues/1193)）；MCP 队列遇到一次 429 或提炼错误就丢弃 episode，不重试（[#1991](https://github.com/getzep/graphiti/issues/1991)、[#1911](https://github.com/getzep/graphiti/issues/1911)）；接口返回 202 但实际没有落库（[#566](https://github.com/getzep/graphiti/issues/566)）；token 统计不准（[#2058](https://github.com/getzep/graphiti/issues/2058)、[#2102](https://github.com/getzep/graphiti/issues/2102)）。

**对 Quipu 的启示**："失效而不删除 + 追溯到原文"是对的方向，Quipu 用版本表 + `source.excerpt` 做到同样的可追溯，不需要图数据库。另一个教训：异步提炼失败必须可重试、可见，Quipu 的 jobs 表要记 `attempts` 和 `last_error` 并在 Web 上展示。

## 8. 共性问题

1. **提炼噪音是头号问题**（Mem0 #4573、#5730；claude-mem 的成本问题本质上也是"什么都记"）。
2. **冲突与过时没有好办法**：只 ADD 会堆积矛盾（Mem0），LLM 直接改又不可控（旧版 Mem0、Letta）。
3. **失败静默**：解析失败返回空、embedding 失败丢记忆（Mem0 #5245）、队列丢 episode（Graphiti #1991）。
4. **hook 太重或不 fail-open**（claude-mem #3605）。
5. **注入缺少会话和相关性约束**（claude-mem #1737、#1079）。
6. **权限粒度粗**：几乎都只是"按用户 / 项目隔离"，没有"agent × project × 操作"的授权，也没有"人工确认过的记忆不能被 agent 覆盖"。

## 9. Quipu 的差异化卖点（每条附依据）

| # | 卖点 | 依据 |
|---|---|---|
| 1 | **默认少记、宁缺毋滥**：只提炼跨会话有用的条目，临时信息不记；按批次提炼，不是每个工具调用都调一次 LLM | Mem0 用户审计发现 97.8% 是垃圾（[#4573](https://github.com/mem0ai/mem0/issues/4573)）；claude-mem 每次工具调用都调 LLM，成本是头号抱怨（[#855](https://github.com/thedotmack/claude-mem/issues/855)）。Quipu 的提炼试验（[extraction-experiment.md](research/extraction-experiment.md)）中，纯临时信息的会话在所有 gemini-4-hydrogen 配置下都返回空列表，每段会话一次调用约 1.5k 输入 token。 |
| 2 | **矛盾用 update + 审核处理，不静默覆盖也不无限堆积**：提炼输出 `update{target_id}` 并标注 `conflicts_with`；改 `trust=human` 的记忆一律进审核队列；所有改动有版本，可以恢复 | Mem0 v3 只 ADD，矛盾堆积（[#4956](https://github.com/mem0ai/mem0/issues/4956)，冲突处理被标为 not planned，见 [#5352](https://github.com/mem0ai/mem0/issues/5352)）；Letta core memory 可被 agent 改写和投毒（[#3388](https://github.com/letta-ai/letta/issues/3388)）。提炼试验的矛盾更新用例中，hydrogen 能正确输出 update 和 target_id（见试验报告）。 |
| 3 | **每条记忆可追溯到会话和原文摘录** | Mem0 只有自定义 metadata；Graphiti 证明"追溯到 episode"是用户看重的能力，但它要图数据库。Quipu 的 `source` 字段直接存 agent、会话、仓库、分支和 excerpt。 |
| 4 | **注入可解释**：注入日志记录每次注入了哪些记忆、分数、token 数；注入范围受 Project 绑定、会话去重和分数阈值约束 | claude-mem 的串会话（[#1737](https://github.com/thedotmack/claude-mem/issues/1737)）和每轮重复注入（[#1079](https://github.com/thedotmack/claude-mem/issues/1079)）用户无从排查；Mem0、engram、basic-memory 都没有注入日志。 |
| 5 | **agent × project 的细粒度授权和信任级别**（`read` / `inject` / `write` / `update` / `delete` 分开，团队记忆默认只注入人工确认过的） | basic-memory 评论最多的 issue 是要只读或团队范围权限（[#993](https://github.com/basicmachines-co/basic-memory/issues/993)）；Letta 的投毒 issue（#3388）；其他产品只有按用户或项目隔离。 |
| 6 | **失败显式可见**：提炼失败进 jobs 表（重试次数、最后错误）并在 Web 上展示；hook 一律 fail-open 且很轻 | Mem0 解析失败返回空（源码）和静默丢记忆（[#5245](https://github.com/mem0ai/mem0/issues/5245)）；Graphiti 丢 episode（[#1991](https://github.com/getzep/graphiti/issues/1991)）；claude-mem 的 hook 不 fail-open、每次多 250 ms 以上（[#3605](https://github.com/thedotmack/claude-mem/issues/3605)）。harness 实测显示 Claude Code 的 `type: http` hook 可以免进程直连服务端，服务端挂了也不阻塞（[harnesses.md](research/harnesses.md)）。 |
| 7 | **hooks 驱动的多 harness 集成，而不是只有 MCP** | Mem0 自托管的一键 hooks 仍是开放 issue（[#5413](https://github.com/mem0ai/mem0/issues/5413)）；basic-memory 只有 MCP。harness 实测确认 Claude Code、Codex、Gemini CLI 都能在会话开始和每次提问时注入。 |
| 8 | **单二进制、零外部依赖，且有语义检索和中文支持**（2026-12-01 起单二进制、零依赖不再作为对外卖点，见 #60；服务端和团队部署推荐 Qdrant 向量后端，语义检索和中文支持仍是差异点） | Mem0 自托管要 Postgres + 向量库，Graphiti 要图数据库，claude-mem 要 Node/Bun + Chroma；engram 只有 FTS5，语义检索请求仍开放（[#233](https://github.com/Gentleman-Programming/engram/issues/233)）。Quipu 的检索实验中，FTS5 对中文和跨语言查询 recall@5 只有 0.17–0.25，embedding 是 0.77–1.00（[embedding.md](research/embedding.md)）。 |
| 9 | **可读、可导出的纯文本**：Markdown 导出、JSONL 导入导出，不锁定 | basic-memory 的 Markdown 路线受欢迎；Mem0 导入是用户迁移进来的主要通道。 |

**不应该宣传的**："更准的召回"（没有对比数据）、"比 claude-mem 更省 token"（没有在同一任务上实测）、"团队协作"（v0.2 才有）。README 的对比表要等 v0.3 有了端到端评测再写。

## 10. README 对比表的依据（issue #26，2026-11-30 复核）

README 的 "How Quipu compares" 表只写本文件里有依据的内容；下表是每个格子的出处。2026-11-30 复核了：许可证和 star（GitHub API：claude-mem Apache-2.0 约 12.1 万、Mem0 Apache-2.0 约 7.0 万、Graphiti Apache-2.0 约 3.3 万、Letta Apache-2.0 约 2.6 万、engram MIT 约 8.4 千、basic-memory AGPL-3.0 约 4.8 千，与 11-28 一致）；engram README（"14 setup targets"，含 Claude Code、Codex、Gemini CLI、Antigravity CLI、Cursor、VS Code 等，`engram setup` 写 MCP 和集成配置，只对 Claude Code 插件提到 hooks；按 `topic_key` 复用来更新同一主题；README 没有记忆级版本历史和按 agent 的权限）；Letta memory blocks 文档（<https://docs.letta.com/guides/agents/memory-blocks>：设置 `value` 会整体替换块内容、"last write wins"，没有记录块的编辑历史或撤销），据此把 §1 里 Letta 的"未核实"改为"文档未提供"。其余格子仍以 2026-11-28 的调研为准。

| 维度 | 依据 |
|---|---|
| 部署依赖 | §1 "部署依赖" 行；Mem0 §2 "部署"；Graphiti §7 |
| 写入是否被 LLM 静默改写 | §1 "谁决定写什么""静默改写 / 删除" 两行；Mem0 §2 写入机制（默认 `infer=True`，旧版 ADD/UPDATE/DELETE，v3 只 ADD）；claude-mem §3（观察者 LLM）；engram §4（`topic_key` upsert）；basic-memory §5（agent 可覆盖整篇笔记）；Letta 文档（last write wins）；Graphiti §7（失效不删除） |
| 版本历史 / 审计 | §1 "版本历史" 行；Letta 见上 |
| 来源追溯 | §1 "来源追溯" 行 |
| 团队与 agent 级权限 | §1 "权限与多 agent""团队共享" 两行；§8 第 6 条 |
| 注入是否可解释 | §1 "注入是否可解释" 行 |
| harness hooks 深度 | §1 "harness 集成深度" 行；engram 见上；Quipu 见 [harness-setup.md](harness-setup.md) |
| License | GitHub API（见上） |

评测数字（README 引用）来自 [evals.md](evals.md)：都是作者自己写的合成数据集，只用于回归和自查，**不是**与上述产品的对比测试。
