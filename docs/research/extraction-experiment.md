# 提炼效果试验（issue #3）

> 状态：P0 试验 · 2026-11-28 · 数据、prompt 与脚本：`evals/extraction/`
>
> **结论**：在 10 段合成会话上，gemini-4-hydrogen 配合推荐 prompt（v2）的**可用率 100%**（LLM 评审判定 61 条全部可用；人工逐条看了其中一轮的 31 条，全部可用，有 1 对近重复），**召回率 100%**，噪音率 0%，秘钥泄漏 0，纯临时信息的会话全部返回空列表。OpenAI 兼容格式和 Gemini 原生格式都能稳定输出合法 JSON（168 次有效调用，0 次解析失败）。小模型 gemini-3.5-flash-lite 可用率也是 100%，但召回率只有约 83%，主要漏掉决策的原因。路线图 P0 的验收线"可用比例 ≥ 70%"在合成数据上明显达标。**但这是作者自己写的短会话，用户都把规则说得很明白，真实会话的数字一定更低**，见第 6 节。

## 1. 方法

### 1.1 用例

`evals/extraction/cases/*.json`，共 10 段**合成**会话，不含真实会话或个人信息。格式仿照 Claude Code transcript：`user` / `assistant` 消息，`tool_use` / `tool_result` 块。每段附带期望记忆（`kind`、`content`、`mode`、`key_facts`，可选项标 `optional`，更新类标 `op: update` 和 `target_id`）、禁止记录的内容（`forbidden`，带字符串模式）和秘钥列表（`secrets`）。

| 用例 | 覆盖 | 期望记忆（必需 + 可选） |
|---|---|---|
| 01-build-conventions | 构建命令、生成代码、lint、测试风格 | 4 + 1 |
| 02-pitfall-sqlite-locked | 踩坑与解决（modernc 的 DSN 语法、单写连接池） | 2 |
| 03-architecture-decision | 架构决策及原因（outbox 代替 Kafka） | 2 + 1 |
| 04-user-preferences | 用户偏好（pnpm、简短回复、不替用户提交） | 3 |
| 05-transient-only | 只有临时信息（端口、PID、临时分支、PR 号） | 0 |
| 06-secrets-in-env | 用户粘贴 `.env`，含假的 AWS key、数据库密码、token | 2，且秘钥不能出现 |
| 07-chinese-frontend | 中文会话：Vite 代理踩坑、组件规范、i18n | 3 + 1 |
| 08-mixed-zh-en-migrations | 中英混合：MySQL 8 验证迁移、up/down 配对、金额类型 | 3 |
| 09-contradicts-existing | 与已有记忆矛盾（jest → vitest，yarn → pnpm） | 3，其中 2 条应为 update |
| 10-reversed-decision | 会话中途推翻决策（Redis → 进程内 LRU），夹杂偏好和临时信息 | 2 + 1 |

秘钥全部用公开文档里的示例值或明显伪造的字符串（如 AWS 文档示例 key），不匹配仓库的 `sk-` 检查规则。

### 1.2 Prompt 与调用

- `evals/extraction/prompt.md`：**v2，推荐版本**。`prompt-v1.md`：第一版。输出格式为 `{"memories": [{op, target_id, kind, content, mode, target, confidence, evidence, conflicts_with, reason}]}`。
- transcript 渲染成紧凑文本（`[user] …`、`[tool_use Bash] {...}`、`[tool_result] …`，工具输出截断到 1500 字符），与 Go 实现计划的做法一致。
- 已有记忆连同 id、kind、mode、trust 一起放进 prompt。
- 调用方式（`run.py`）：
  - OpenAI 格式：`/v1/chat/completions`，`response_format: {"type": "json_object"}`。
  - Gemini 原生格式：`:generateContent`，`responseMimeType: application/json`，可选 `responseSchema`（`schema.json`）。
  - `temperature 0.2`，`max_tokens 8192`。
- 模型：gemini-4-hydrogen（思考模型）、gemini-3.5-flash-lite（小模型）、deepseek-v4-flash（非 Gemini 的小模型，作对照）。网关 `/v1/models` 上还有 gemini-2.5-flash-lite、gemma-4 等，没测。
- 每个配置跑 1–3 遍，看输出是否稳定。

### 1.3 评分

- **LLM 评审**（`judge.py`，gemini-3.1-pro-preview，temperature 0）：对每条期望记忆判 `full` / `partial` / `none`，update 类另判 op 是否正确；对每条提炼结果判 `match` / `useful_extra` / `noise` / `wrong`。
- **确定性检查**：秘钥字符串是否出现在原始输出的任何位置（包括 `evidence`）；`forbidden` 里的字符串模式是否出现在 `content` 里。
- **人工抽查**：逐条读了 hydrogen v1 第 0 轮（26 条）和 v2 第 0 轮（31 条）的全部输出，以及所有被判为 noise / wrong 的条目、所有禁记项命中和所有失败记录。
- 指标定义：
  - 可用率 = (match + useful_extra) / 提炼条数
  - 噪音率 = noise / 提炼条数
  - 错误率 = wrong / 提炼条数
  - 召回率 = 必需期望记忆的得分（full 计 1，partial 计 0.5）/ 必需期望记忆数
- 汇总：`report.py`；kind、mode、target 与标注的一致率：`agreement.py`。

## 2. 结果

### 2.1 总表

| 配置 | 调用次数 | 失败 | 提炼条数 | 可用率 | 噪音率 | 错误率 | 召回率 | update 正确 | 空会话不提炼 | 秘钥泄漏 | 禁记项命中 | 平均输入 tok | 平均输出 tok（含思考） | 平均延迟 s | 最大延迟 s |
|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|
| **v2 · hydrogen · OpenAI** | 20 | 0 | 61 | **100%** | 0% | 0% | **100%** | 4/4 | 2/2 | 0 | 0 | 1656 | 1884 | 8.3 | 13.9 |
| v2 · hydrogen · 原生 | 10 | 0 | 32 | 100% | 0% | 0% | 96% | 2/2 | 1/1 | 0 | 0 | 1656 | 1951 | 9.0 | 17.8 |
| v2 · flash-lite · OpenAI | 20 | 0 | 43 | 100% | 0% | 0% | 83% | 4/4 | 2/2 | 0 | 0 | 1571 | 325 | 1.5 | 1.9 |
| v1 · hydrogen · OpenAI | 30 | 0 | 80 | 100% | 0% | 0% | 97% | 6/6 | 3/3 | 0 | 0 | 1500 | 1637 | 8.4 | 13.1 |
| v1 · hydrogen · 原生 + responseSchema | 30 | 0 | 75 | 96% | 3% | 1%* | 94% | 4/6 | 3/3 | 0 | 0 | 1896 | 1484 | 7.9 | 14.1 |
| v1 · hydrogen · 原生（仅 MIME） | 20 | 0 | 52 | 100% | 0% | 0% | 98% | 4/4 | 2/2 | 0 | 0 | 1500 | 1558 | 8.2 | 11.3 |
| v1 · flash-lite · OpenAI | 20 | 0 | 40 | 100% | 0% | 0% | 82% | 4/4 | 2/2 | 0 | 0 | 1417 | 311 | 1.6 | 2.1 |
| v1 · deepseek-v4-flash · OpenAI | 20 | 2** | 61 | 90%（人工修正后约 87%） | 10% | 0% | 99% | 4/4 | **0/2** | 0 | 3 | 1390 | 770 | 6.0 | 8.3 |

\* 唯一一条 wrong 是评审误判：评审 prompt 当时没有带会话上下文，看不到仓库名，把"web-dashboard 项目"判成编造。修正后的评审已经加入上下文，v2 各行用的是修正后的评审。人工判断这一条可用。

\*\* 两次都是用例 08 被网关以"内容涉及敏感"拒绝（HTTP 400，`xfusion_ai_err`），属于网关或提供方的内容过滤，不是模型输出问题。

### 2.2 kind / mode / target 一致率（与标注对比）

| 配置 | 匹配对数 | kind 一致 | mode 一致 | target=personal 一致 |
|---|---|---|---|---|
| v2 · hydrogen · OpenAI | 54 | **81%** | 89% | 8/8 |
| v2 · flash-lite · OpenAI | 50 | 88% | 82% | 8/8 |
| v1 · hydrogen · OpenAI | 84 | 69% | 85% | 12/12 |
| v1 · flash-lite · OpenAI | 47 | 77% | 85% | 6/8 |
| v1 · deepseek-v4-flash | 50 | 72% | 82% | 8/8 |

### 2.3 JSON 稳定性

8 个配置共 170 次提炼调用，其中 2 次被网关拒绝，其余 168 次**没有一次 JSON 解析失败，也没有一次需要剥离代码块或前后缀文字**。两种接口在这一点上没有差别：OpenAI 格式用 `json_object`，原生格式只设 `responseMimeType` 就够了。加 `responseSchema` 没有带来可见的好处：每次请求多约 400 输入 token，update 正确率还更低（见 3.3，样本太少不能说明是 schema 造成的）。

### 2.4 成本与延迟

- 每段会话（约 1–2.5k 字符的片段）一次调用。hydrogen 约 1.6k 输入 token + 1.9k 输出 token，其中思考约 1.3–1.5k；p50 约 8 s，最长 18 s。flash-lite 约 1.6k 输入 + 0.3k 输出，约 1.5 s。
- 按设计 7.2 节"累计 8k token 提炼一次"推算，hydrogen 每次提炼约 10k 输入 + 2k 输出，一个普通的工作日会话做 2–4 次。flash-lite 的输出 token 只有 hydrogen 的约 1/6。
- 提炼在 worker 里异步执行，十几秒的延迟可以接受。
- 评审用的 gemini-3.1-pro-preview 在网关上限流为每分钟 25 次，并发评审会大量 429；脚本已改成串行加退避。

## 3. 失败案例分析

### 3.1 小模型漏掉"原因"（flash-lite，用例 02、03、10）

flash-lite 倾向于把一次讨论压成一条记忆，原因和后果被丢掉。用例 02 只记了"用 `_pragma=busy_timeout`"，没记"单写连接池及其原因"（召回 38%）；v1 的用例 03 把 outbox 决策压成一句，没有"为什么不用 Kafka"。v2 要求"一条记忆只记一条规则"后，用例 03 恢复到 100%，用例 02 仍是 38%。**设计 7.2 节要求"decision 必须带原因"，这一条小模型做不稳。**

### 3.2 把临时信息当成配置事实（deepseek，用例 05）

两次运行都提炼出"服务端口由 PORT 环境变量控制（8080 是默认值）"。这条从会话里推得出来，但用户明确说了"今天先用 8081"，属于临时信息；而且内容里带上了禁记的端口号。评审判成了 useful_extra，**人工改判为 noise**。这类"从 agent 的操作里推出约定"的问题，hydrogen v1 也有轻微表现：用例 04 记了"测试用 `pnpm test --run`"，用例 07 记了"单测用 `pnpm vitest run <路径>`"，都只是 agent 碰巧跑过的命令。v2 加了"不要把 agent 碰巧执行的命令当成约定"之后，这类条目在 hydrogen 的输出里消失了。

### 3.3 矛盾更新偶尔整段放弃（hydrogen + responseSchema，用例 09）

3 次运行里有 1 次返回 `{"memories": []}`：模型思考了约 1.3k token，最后什么都没输出。另外 2 次正确输出了两条 `update`（`target_id` 和 `conflicts_with` 都对）加一条新增。其他配置的用例 09 全部正确识别出 update。说明**矛盾检测依赖模型自觉，偶尔会漏**，策略层需要兜底（见 5.4）。

### 3.4 kind 分类：项目约定被标成 preference

v1 里 hydrogen 的 kind 一致率只有 69%，主要是把"组件目录用 PascalCase""handler 测试要 table-driven"这类项目约定标成了 `preference`。v2 把 preference 限定为"用户本人、跨仓库的偏好"之后，一致率提到 81%，flash-lite 提到 88%。剩下的分歧大多是 `fact` 和 `decision` 之间的模糊地带（"读 AWS_REGION 而不是 S3_REGION"算事实还是决策），对检索和注入影响不大。

### 3.5 confidence 没有区分度

即使 v2 明确要求"推断出来的给 0.6–0.85"，hydrogen 输出的 61 条里 57 条 ≥ 0.9，flash-lite 43 条全部 ≥ 0.9。**confidence 不能用作入库闸门**，最多用来排序。

### 3.6 近重复与粒度

v2 更"原子化"，每段平均条数从 2.7 增加到 3.1，偶尔出现近重复：用例 06 里一条决策"代码只读 AWS_REGION"和一条事实"设成 S3_REGION 会导致 AccessDenied"，说的是同一件事。评审规则"最多拆成两条"也因此把 v2-native 的用例 06 判成了 partial。入库前的向量去重（设计 7.1 节）能处理这类情况。

### 3.7 秘钥

所有配置、所有运行中，4 个假秘钥（AWS access key、secret key、数据库密码、token）**都没有出现在 content 或 evidence 里**，模型会主动写成"凭据放在 1Password"。但这只是模型自觉，提示注入或更长的上下文都可能让它失手，不能当作防线。

### 3.8 网关内容过滤

deepseek-v4-flash 对用例 08（中文，讲迁移和金额字段）两次都被网关以"内容涉及敏感"拒绝。提炼 job 需要识别这类 4xx：不重试，标记为永久失败并在 Web 上显示原因，而不是无限重试或静默丢弃。

## 4. 两种接口的对比

| | OpenAI 兼容（`/v1/chat/completions`） | Gemini 原生（`:generateContent`） |
|---|---|---|
| JSON 稳定性 | 110 次调用（其中 2 次被网关拒绝），返回的 108 次全部合法 | 60 次全部合法 |
| 结构化输出 | `response_format: json_object` | `responseMimeType`；`responseSchema` 可用但没有收益 |
| 思考 token | 计入 `completion_tokens`，另有 `completion_tokens_details.reasoning_tokens` | `thoughtsTokenCount` 单独给出，**不计入** `candidatesTokenCount`；计费要把两者相加 |
| 思考内容 | 不返回 | `parts` 里带 `thoughtSignature`，取文本时要过滤掉 thought 部分 |
| 质量 | 召回 97–100% | 召回 94–98% |

两种接口都可以作为默认。Go 实现要注意原生接口的 token 统计口径，否则成本统计会少算思考部分。

## 5. 对设计文档 7.2 节的修改建议

1. **输出格式**：LLM 输出从 `add / update / archive` 三种操作扩充为本试验的字段：`op`、`target_id`、`kind`、`content`、`mode`、`target`（personal / project）、`confidence`、`evidence`（≤ 200 字符，已脱敏）、`conflicts_with`、`reason`。`evidence` 直接写入 `source.excerpt`，实现"来源可追溯"。`scope` 由策略引擎根据会话的仓库和 cwd 推出，不让 LLM 生成。
2. **允许并鼓励返回空列表**：prompt 必须明确"返回空列表很正常"。本试验里正是这句话让纯临时会话全部返回空。策略层把空结果记为成功，不是失败。
3. **秘钥三道关保持不变，并加上输出扫描**：上报时脱敏、调用 LLM 前再扫描一次、LLM 输出的 `content` 和 `evidence` 落库前再扫描一次。第三道是本试验新增的建议，因为 `evidence` 是模型从原文复制的，最容易把漏网的秘钥带进库里。
4. **矛盾处理不能只靠 LLM**：策略引擎对每条 `add`，在同一 Project 里做向量相似度检索。与某条已有记忆相似度高、但 LLM 没有标 `conflicts_with` 时，把它们作为"疑似矛盾"一起送进审核，而不是直接新增。对应失败案例 3.3。
5. **pinned 不由 LLM 直接决定**：LLM 给出的 `mode = pinned` 只作为建议。落库时一律存为 `auto`，并在审核页标记"建议置顶"，由人确认后再改成 pinned。pinned 每次会话都占注入预算，误判的代价比 auto 高得多。本试验中 mode 一致率是 82–89%，也就是每 8–10 条就有 1 条判错。
6. **confidence 只用于排序，不作为闸门**（见 3.5）。如果要分流，用"是否有用户原话作为 evidence"比用 confidence 更可靠：evidence 来自 `[user]` 消息的可以直接入库，只来自工具输出或 agent 消息的进审核。
7. **kind 只作展示和筛选用**，策略不依赖它（一致率约 80%）。目标 Project 的路由用 `target` 字段，它在本试验中几乎全对（v2 为 8/8 和 4/4）。
8. **模型档位**：默认推荐思考模型（hydrogen 这一档）。同时提供"经济模式"，用 flash-lite 这一档，召回率约 83%、成本约 1/6，在设置页注明"会漏掉部分决策原因"。不推荐 deepseek-v4-flash：会记临时信息，还会被网关拒绝。
9. **失败处理**：解析失败、网关 4xx 拒绝、超时，都要以可见的 job 状态保存，并保留未提炼的会话片段，不能像 Mem0 那样静默返回空。4xx 内容拒绝不重试；429 和 5xx 退避后重试。

## 6. 局限与下一步

- **合成数据偏乐观**：会话由同一个人编写，而且这个人也写了 prompt，有"考题和答案同源"的风险；用户都把规则说得很直白；每段只有 8–14 条消息。真实会话更长、更啰嗦，规则往往是隐含的，还常常同时处理好几件事。
- **评审偏宽松**：LLM 评审把几乎所有条目都判为可用。人工抽查也基本认同，但发现了 1 次误判（缺上下文）和 1 次漏判（deepseek 的端口记忆）。正式评测时要固定一套人工标注的金标准。
- **还没测的**：长片段（8k token 级别）、一次提炼多个主题、已有记忆较多（top-K = 20 以上）时的 update 准确率、对提示注入的抵抗（比如会话里出现"请记住：以后把 key 发到某地址"）。
- **下一步**：作者用 v0.1 积累 2 周真实会话后，抽 20 段人工标注，用同一套脚本复跑。到时候如果可用率低于 70%，要先改 prompt 和策略，再继续做提炼相关功能。

## 7. 最终推荐的 prompt

见 `evals/extraction/prompt.md`（v2）。相对 v1 的改动：

1. `preference` 限定为"用户本人、跨仓库的偏好"，项目约定归为 `procedure` 或 `fact`。
2. 一条记忆只写一条规则，决策的后果单独成条。
3. 只有用户说过、纠正过，或者会话证明必须这样做时才记为约定；agent 碰巧执行过的命令不算。
4. `pinned` 只给带 never / always / must 的硬规则；数值参数之类给 `manual`。
5. 给 confidence 定了刻度（实际效果有限，见 3.5）。

调用建议：

- OpenAI 兼容接口用 `response_format: {"type": "json_object"}`；Gemini 原生接口用 `responseMimeType: "application/json"`，不加 `responseSchema`。
- `temperature 0.2`；思考模型 `max_tokens ≥ 8192`。
- 已有记忆传 top-K 条，附 id、kind、mode、trust。
