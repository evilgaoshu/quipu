# Quipu 自用（Dogfooding）周报记录

> 对应 roadmap v1.1 与 #42：作者连续自用 4 周，用真实使用数据检验“跨会话自动提炼 + 按需语义召回”的产品假设，并在每次出现采集静默失效、审核队列积压或注入误导时留档。

## 使用方法

### 1. 生成并直接追加周报

`quipu report usage`（**Experimental (may change in 1.x)**）通过只读 REST 端点 `GET /v1/stats/report` 工作，在开发机上直接运行即可，不需要访问服务端数据库。它复用当前 `quipu login` 激活的 profile（或 `~/.quipu/client.toml`、`QUIPU_URL` / `QUIPU_API_KEY`）：

```bash
# 预览最近 7 天的 Markdown 周报
quipu report usage --since 7d

# 直接追加到本文件（如尚未创建 docs/research/dogfood.md，先复制本文件头部或直接重定向创建）
quipu report usage --since 7d >> docs/research/dogfood.md

# 按项目过滤（支持项目 ID 或项目名，可重复指定）
quipu report usage --since 7d --project quipu >> docs/research/dogfood.md

# 导出 JSON 便于脚本分析
quipu report usage --since 14d --format json

# 显式指定服务端或 profile
quipu report usage --since 7d --profile quipu.example.com
```

如在新的工作区从零创建记录文件，先写入一个标题，再追加即可：

```bash
printf '# Quipu 自用（Dogfooding）周报记录\n\n' > docs/research/dogfood.md
quipu report usage --since 7d >> docs/research/dogfood.md
```

### 2. 重点关注什么

每次跑完周报后，先看顶部告警，再花 2 分钟填完末尾的“本周主观记录”：

- **未配置 LLM 跳过告警**：若顶部出现 `警告（未配置 LLM）`，说明提炼被静默跳过（`no LLM provider configured`）。请配置 `[llm]` 或切换客户端提炼（`capture.extractor = "client"` / `"auto"`）。
- **采集健康告警**：
  - `low_parse_rate`：某个 harness 近 10 个会话的 transcript 解析率异常偏低（低于 5% 或读到 ≥5 行却解析出 0 条消息），通常意味着 CLI 升级改了 JSONL 格式；告警会列出占比最高的跳过行 `type`。
  - `zero_fragments`：某个 harness 有会话上报但没有任何片段（检查 hook 配置、`auto_capture` 策略或 transcript 解析器）。
  - 在服务端运行 `quipu doctor` 也会输出同样的采集健康告警和未配 LLM 跳过提示。
- **记忆质量代理指标**：观察本期新建记忆被拒绝、归档、改写、合并（`supersedes`）的比例（废话率的近似）、pending 审核队列长度与最老一条的年龄，以及投毒检测命中数。
- **注入效果**：查看 `SessionStart` 与 `Prompt` 的注入次数、平均条数与字符数、从未被注入的记忆占比、因 `in_rules_file` 去重被排除的次数，以及 Top 10 被注入记忆。

### 3. 公开仓库隐私注意

- `quipu report usage` **绝不输出记忆正文**，Top 10 表格仅输出记忆 ID 与截断后的前 40 字预览，避免把私有上下文误贴进公开仓库。
- 提交前仍建议检查 `git diff`（以及 `git diff --cached | grep -E 'sk-[A-Za-z0-9]{20,}'`），确认主观记录里没有带入私有项目细节或秘钥。

---

## 周报归档

<!-- 在此行下方运行 `quipu report usage --since 7d >> docs/research/dogfood.md` 追加每周记录 -->
