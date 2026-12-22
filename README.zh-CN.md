<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="site/public/assets/logo-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="site/public/assets/logo-light.svg">
  <img alt="Quipu" src="site/public/assets/logo-light.svg" width="320">
</picture>

<h3>面向 AI Agent 的透明、可审计记忆系统，服务个人与小团队。</h3>

<p>
  <a href="README.md">English</a> · <strong>简体中文</strong>
</p>

<p>
  <a href="https://github.com/evilgaoshu/quipu/releases"><img src="https://img.shields.io/github/v/release/evilgaoshu/quipu?style=flat-square&color=111111&label=release" alt="Release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-28529A?style=flat-square" alt="License: Apache-2.0"></a>
  <a href="https://demo.quipumem.com"><img src="https://img.shields.io/badge/在线演示-demo.quipumem.com-C83226?style=flat-square" alt="在线演示"></a>
  <a href="https://quipumem.com/docs/"><img src="https://img.shields.io/badge/文档-quipumem.com-4B4B52?style=flat-square" alt="文档"></a>
</p>

<p>
  <a href="#工作原理">系统架构</a> ·
  <a href="#web-控制台预览">控制台预览</a> ·
  <a href="#核心特性">核心特性</a> ·
  <a href="#快速开始">快速开始</a> ·
  <a href="#agent-工具支持">工具支持</a> ·
  <a href="#安全模型">安全模型</a> ·
  <a href="#竞品对比与评测数据">对比与评测</a>
</p>

<br>

<img src="site/tools/og.svg" alt="Quipu：让 AI Agent 的记忆经得起查账" width="760">

</div>

<br>

Quipu 会记住你的 AI Agent 在日常工作中学到的知识（规范约定、架构决策、操作步骤与避坑经验），并通过宿主工具的 Hooks 与 MCP 在恰当的时机交还给它。每条记忆都有完整版本历史，且能追溯到产生它的会话；每个 Agent 持有独立权限，且 Agent 写入的内容信任度低于人工确认的记忆；每次注入都会记录选中原因与 Token 开销。团队场景下还提供角色权限、审核队列与审计日志；向量默认存在 SQLite；规模较大时可选用 [Qdrant](docs/deploy.md#qdrant)。

> *奇普（quipu）* 是印加人用打结的绳子记事的工具。在 Quipu 中，一个 **Project** 是一根主绳，每条 **记忆** 是一个绳结，每个 **Agent** 都是一位持有明确授权的记录官。

**相关链接：** 官网 [quipumem.com](https://quipumem.com) · 在线演示 [demo.quipumem.com](https://demo.quipumem.com)（账号 `demo` / 密码 `quipu-demo`，每小时重置） · 英文文档 [quipumem.com/docs](https://quipumem.com/docs/) · 版本状态：**1.0 稳定版** — REST API、MCP 工具、CLI 与配置在 1.x 内保持向后兼容（[兼容性说明](docs/compatibility.md)、[更新日志](CHANGELOG.md)）。

---

## 为什么选择 Quipu？

常规的 Agent 记忆层在真实工作流里往往悄无声息地出错。Quipu 围绕其中最伤人的四个痛点设计：

| 常见痛点 | Quipu 的解法 |
|---|---|
| **静默 LLM 改写** | LLM 仅基于会话记录提出建议，由策略引擎落库或转入审核。每次变更都生成新版本，支持 Diff 对比与一键回滚；Agent 对人工确认记忆的修改必须进入审核队列。 |
| **记忆来源不明** | 每条记忆完整记录作者（用户或 Agent）、会话、宿主工具、仓库、分支及脱敏后的证据摘录。 |
| **关键路径 LLM 开销大** | Hooks 仅增量上报会话事件（进程内 `p95 < 10 ms`），提炼在后台异步批量执行；且不配置 LLM 或 Embedding 也能正常运行。 |
| **上下文注入不透明** | 可解释的注入日志清晰展示每次注入了哪些记忆、为什么选中它，以及精确的 Token 占用分布。 |

---

## 工作原理

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/architecture-zh-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="docs/assets/architecture-zh-light.svg">
    <img alt="Quipu 系统架构与记忆生命周期" src="docs/assets/architecture-zh-light.svg" width="100%">
  </picture>
</p>

- **检索与注入路径：** 在会话启动（`SessionStart`）、每次提问（`UserPromptSubmit`）或通过 MCP 按需调用（`memory_search`）时，Quipu 执行混合检索（SQLite FTS5 中文 bigram + 向量检索，采用分数感知 RRF 融合），按 Agent 授权与信任策略过滤后，将结果包裹在防投毒 `<quipu-memories>` 数据块中，并将选中原因与 Token 开销写入注入日志。
- **采集、提炼与安全护栏：** 回合或会话结束时（`Stop`、`PreCompact`、`SessionEnd`），客户端 Hook 在数据离开本机前先做秘钥脱敏；后台任务异步提炼长期知识（支持免 Key 复用本地 `claude` / `codex` 订阅，或调用 OpenAI 兼容 / Gemini 模型），所有不可信写入经由零 LLM 规则引擎检测记忆投毒，命中规则或触及受保护记忆的变更自动进入人工审核队列。
- **无模型亦可平稳运行：** 不配置 Embedding 时自动退化为 SQLite FTS5 关键词检索（支持中文 bigram 与复合标识符）；不配置 LLM 时仅停用服务端自动提炼，其余功能完全不受影响。

---

## Web 控制台预览

欢迎访问 [demo.quipumem.com](https://demo.quipumem.com) 亲自体验（登录账号 `demo`，密码 `quipu-demo`，内置示例数据并每小时重置；控制台原生支持中英文与深浅色切换）。

<table>
  <tr>
    <td width="50%" valign="top">
      <img src="docs/assets/console-memories-zh.png" alt="Quipu Web 控制台 — 记忆列表与溯源" width="100%">
      <br>
      <sub><b>记忆列表与溯源</b> — 按类型、注入模式（<code>常驻</code> / <code>自动</code> / <code>按需</code>）与信任级别（<code>人工</code> / <code>AGENT</code>）筛选，直观展示来源仓库、分支、工具与使用次数。</sub>
    </td>
    <td width="50%" valign="top">
      <img src="docs/assets/console-injection-zh.png" alt="Quipu Web 控制台 — 可解释注入日志" width="100%">
      <br>
      <sub><b>可解释注入日志</b> — 精确呈现会话 Token 预算拆解，以及每一条记忆被选中注入的具体原因。</sub>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <img src="docs/assets/console-reviews-zh.png" alt="Quipu Web 控制台 — 人工审核队列" width="100%">
      <br>
      <sub><b>人工审核队列</b> — 以词级 Diff 审阅 Agent 提议的修改、归档或疑似投毒写入，批准后再对团队生效。</sub>
    </td>
    <td width="50%" valign="top">
      <img src="docs/assets/console-stats-zh.png" alt="Quipu Web 控制台 — 使用统计面板" width="100%">
      <br>
      <sub><b>使用统计面板</b> — 掌握记忆按类型、模式与信任级别的分布，追踪注入命中率及各模型提炼 Token 消耗。</sub>
    </td>
  </tr>
</table>

---

## 核心特性

### 可追溯与团队治理

- **可溯源与全版本历史：** 每次变更都会生成独立版本，记录作者（人或 Agent）、会话、仓库、分支与证据摘录；任意历史版本均可对比 Diff 并恢复。
- **Agent 独立权限与信任分级：** 每个 Agent 拥有专属 API Key 及按 Project 细分的权限位（`read`、`inject`、`write`、`update`、`delete`），并与所属用户的项目角色取交集。记忆区分 `trust=human` 与 `trust=agent`：Agent 无法静默覆盖人工确认的记忆，其改动会进入审核队列。
- **可解释的隐性注入：** `pinned`（常驻）在每次会话开始时注入，`auto`（自动）在相关时注入，`manual`（按需）仅通过主动检索获取。注入日志完整记录每次会话注入的记忆、选中原因及 Token 开销。
- **团队协作与治理：** 支持个人 Project 与团队 Project，提供 `owner` / `admin` / `member` / `viewer` 四级角色、邀请链接、审核队列、全量状态变更审计日志，以及将个人记忆提升（Promote）到团队 Project。
- **记忆维护与关系：** 支持记忆间关系（`supersedes` 替代、`related` 相关、`contradicts` 矛盾；被替代的记忆不再注入），并提供陈旧衰减机制，自动标记长期未用的 `auto` 记忆或降级为 `manual`。

### 检索、提炼与安全防护

- **可扩展的混合检索：** 停用词过滤的 OR+BM25 关键词检索（支持中文 bigram 分词与复合标识符短语）+ 稠密向量检索，通过分数感知 RRF 融合。默认向量存在 SQLite 中进程内检索（可承载约 10 万条记忆）；超过约 5 万条记忆时可选用 [Qdrant](docs/deploy.md#qdrant)（单次批量请求完成原生稠密 + BM25-IDF 稀疏检索，旧版 v1.0 集合自动回退 FTS5），SQLite 始终作为唯一可信来源并对每条命中结果复核权限。
- **自带模型或零 Key 运行：** 支持任意 OpenAI 兼容接口（OpenAI、DeepSeek、OpenRouter、Ollama、vLLM 及各类网关）或 Gemini 原生接口用于对话与向量化；也支持零额外 API Key，直接复用本机已登录的 `claude` / `codex` 订阅进行后台提炼。
- **全链路秘钥脱敏：** 在 Hook 客户端离开本机前、服务端接收时、送往 LLM 前以及每次写入与导入时，多层扫描并将秘钥替换为 `[REDACTED:<type>]`。

### 工具集成、鉴权与运维

- **原生 Harness 集成：** `quipu install claude-code`（或 `codex`、`gemini-cli`、`antigravity`；`cursor` 等客户端配置 MCP）一键写入 Hooks 与 MCP 配置；在 Token 预算内于会话开始与每次提问时自动注入相关记忆，会话结束后自动上报并提炼，同时提供 6 个 MCP 工具供 Agent 主动检索和编辑。
- **MCP OAuth 2.1 授权：** 内置符合 MCP Authorization 规范的 OAuth 2.1 授权服务器，Claude Code、Codex 等客户端仅凭服务 URL 即可通过浏览器授权页选择 Agent、项目与权限完成登录；原有 API Key 方式继续兼容。
- **多台机器，一个服务端：** 在新机器执行 `quipu login https://quipu.example.com` 即可通过浏览器登录并保存独立 Profile（`quipu profile`、`quipu logout`），每台机器都是独立、可随时吊销的 Agent。
- **完备的 Web 控制台：** 覆盖记忆管理（含版本历史与关系）、审核队列、注入日志、使用统计、Agent 与授权、团队与邀请、用户管理、审计日志、导入导出及带连通性测试的 Provider 设置。
- **导入导出与规则同步：** 支持无损 `quipu-jsonl`、从 Mem0 / OpenMemory 导出导入及 Markdown 导出，内置去重、秘钥扫描与 `--dry-run` 预演；还可通过 `quipu sync rules`（实验性）将已确认的项目记忆同步至 `CLAUDE.md` / `AGENTS.md` 受管区块并自动去重 Hook 注入。
- **灵活部署与安全升级：** 提供 Linux / macOS / Windows（`amd64` / `arm64`）预编译二进制（安装脚本与 GitHub Releases）、`go install` 以及 Dockerfile / Docker Compose 编排（含 Quipu + Qdrant 或纯 SQLite）。SQLite 运行在 WAL 模式，数据库迁移仅前滚并在升级前自动备份（支持 `quipu migrate --dry-run` 预览）。

---

## 快速开始

想先看界面？直接打开[在线演示](https://demo.quipumem.com)（`demo` / `quipu-demo`，每小时重置）。

### 选择推荐配置（必选 vs 可选组件）

Quipu 是单个二进制文件、**内置 SQLite**（始终为唯一事实来源），且**不做多机数据库同步**。按场景二选一即可：

| 推荐配置 | 适用场景 | 必须组件 | 可选组件（按需叠加） |
|---|---|---|---|
| **方案 1：个人本地** | 单机使用，最快上手，零额外 API Key | 本机 `quipu` 二进制（内置 SQLite + Web UI）+ `quipu install <harness>` | 后台服务（`--service`）、本地订阅提炼（`--extractor auto`）或平台 LLM、Embedding 模型。*不需要 Docker、Qdrant、反向代理、OAuth 与 Web 密码。* |
| **方案 2：共享服务** | 个人多端（VPS）**或**小团队共享 | **1 台服务端：** Docker Compose + TLS 反向代理（Caddy/nginx）+ `QUIPU_PUBLIC_URL` + 管理员强密码。<br>**客户端机器：** 需 Hooks + MCP 则装 `quipu` CLI 并 `quipu login`；*纯 MCP 客户端直连 `/mcp`，无需装 CLI* | 平台 LLM（推荐，服务端统一提炼）、Embedding 模型（推荐，语义检索）、**Qdrant**（仅配了 Embedding 时生效；超过约 5 万条记忆时可选，否则向量留 SQLite 即可）、MCP OAuth、定时备份。 |

> **优雅降级：** 不配 LLM → 仅关闭自动提炼（手动/MCP 读写与检索照常）；不配 Embedding → 自动使用 SQLite FTS5 关键词检索（支持中文 bigram 与标识符）。连远端服务的客户端机器**不要运行 `quipu init` 或 `quipu serve`**。

### 方案 1：个人本地（零额外 API Key、零环境变量）

本机已登录 `claude`（或 `codex`）时，安装二进制后两条命令即可用：

```sh
# 安装 quipu 二进制到 ~/.local/bin（免 root）
curl -fsSL https://quipumem.com/install.sh | sh

# 1. 初始化 ~/.quipu，开启本地订阅提炼并启动后台服务（本机回环监听无需设 Web 密码）
quipu init

# 2. 接入 Agent 工具 —— 自动创建本地 Agent 并将 Key 存入 ~/.quipu/client.toml（权限 0600）
quipu install claude-code    # 或：codex | gemini-cli | antigravity | cursor

# 3. 可选：随时通过一次性本机回环票据免密打开 Web 控制台
quipu open
```

无需 `export QUIPU_API_KEY`，本机模式无需设 Web 密码，也无需另开终端跑 `quipu serve`。非交互式一键初始化（或交给 Agent 执行，见 [`/llms-zh.txt`](https://quipumem.com/llms-zh.txt)）：

```sh
quipu init --non-interactive --provider none --extractor auto --service
quipu install claude-code
quipu doctor
```

- **零 Key 工作原理：** 仅监听本机回环（`127.0.0.1`、`::1` 或 `localhost`）时，`quipu init` 默认不再提示设 Web 密码（随时通过 `quipu open` 用 60 秒一次性本机回环票据免密打开控制台；日后如需对外监听或多人使用，请先执行 `quipu user passwd` 并开启 2FA），同时注册用户级后台服务（`systemd` / `launchd`，实验性）并写入 `extractor = "auto"`（实验性，后台复用本机 `claude`/`codex` 订阅提炼）；`quipu install claude-code|codex` 默认使用 `quipu mcp stdio` 与 command hooks（读 `~/.quipu/client.toml`，配置中不留明文 Key）。可用 `quipu bootstrap` 导入既有 `CLAUDE.md`/`AGENTS.md`，`quipu uninstall <harness>` 干净卸载。
- **可选：接入平台级 LLM / Embedding：** 可在 `quipu init`、Web 控制台（`quipu open`）或非交互命令中配置 OpenAI 兼容接口（OpenAI、DeepSeek、OpenRouter、Ollama、vLLM 等）或 Gemini；配置平台 LLM 后 `extractor = "auto"` 会自动切到服务端提炼：

```sh
QUIPU_ADMIN_PASSWORD='...' QUIPU_INIT_API_KEY='...' quipu init --non-interactive \
  --provider openai --llm-model gpt-4.1-mini --embedding-model text-embedding-3-small --service
```

### 方案 2：个人多端 / 团队共享（远端服务）

部署 **1 台**带 HTTPS 的中心服务，每台设备（或每位成员）作为独立可吊销的 Agent 接入：

1. **服务端（部署一次）：** 用 Docker Compose 配合 Caddy / nginx TLS 启动（详见 [docs/deploy.md](docs/deploy.md)）：
   - **多数情况（个人多端、小团队，或未配 Embedding）：** `docker compose -f deploy/docker-compose.sqlite.yml up -d --build`（仅 SQLite，无需 Qdrant）。
   - **超过约 5 万条记忆且配了 Embedding：** `docker compose -f deploy/docker-compose.yml up -d --build`（Quipu + Qdrant）。
   - 在 `.env` 或 Web 控制台配置平台 LLM 与 Embedding，设置 `QUIPU_PUBLIC_URL`，并开启 `[backup].schedule = "daily"`。
2. **每台客户端机器** *（不要执行 `quipu init` 或 `quipu serve`）*：
   - **完整 Hooks + MCP**（`claude-code`、`codex`、`gemini-cli`、`antigravity`）：
     ```sh
     curl -fsSL https://quipumem.com/install.sh | sh
     quipu login https://quipu.example.com        # 浏览器授权，保存本机专属 Agent Key
     quipu install claude-code --mcp-auth oauth   # 或省略 --mcp-auth 使用 API Key / stdio
     ```
   - **纯 MCP 客户端**（Cursor、VS Code、Zed 等）：直接配置 `https://quipu.example.com/mcp`（OAuth 或 API Key），无需在本机安装 `quipu`。详见[多机接入](docs/harness-setup.md#multiple-machines-and-a-remote-server)与 [OAuth 配置](docs/harness-setup.md#oauth)。

**其他安装方式：** `install.sh` 自动校验 SHA-256（已装 cosign 时同时验签；支持 `QUIPU_VERSION=1.0.0`、`QUIPU_INSTALL_DIR=...`，见[发布包校验](SECURITY.md#verifying-releases)）。使用 Go 1.25+ 可通过 `go install github.com/evilgaoshu/quipu/cmd/quipu@latest` 安装（不含内嵌 Web UI；源码构建完整版运行 `make web build`）。

---

## Agent 工具支持

| Agent 工具（Harness） | 自动注入（Hooks） | 会话采集与提炼 | MCP 工具 | 接入方式 |
|---|---|---|---|---|
| **Claude Code** | 会话开始 + 每次提问 | 支持 | 支持 | `quipu install claude-code` 或 [`integrations/claude-code`](integrations/claude-code) |
| **Codex CLI** | 会话开始 + 每次提问 | 支持 | 支持 | `quipu install codex` |
| **Gemini CLI** | 会话开始 + 每次提问 | 支持 | 支持 | `quipu install gemini-cli` |
| **Antigravity** *（未实测）* | 仅会话开始（无 prompt 事件） | 支持（按数据量与空闲超时触发） | 支持 | `quipu install antigravity` |
| **Cursor** *（未实测）* | 不支持（MCP + 项目规则引导检索） | 不支持 | 支持 | `quipu install cursor` |
| **其他 MCP 客户端** *（VS Code、Zed、Windsurf 等）* | 不支持 | 不支持 | 支持 | `quipu install mcp --print` |

*“未实测”指配置格式已按对应工具官方文档实现，但尚未在真实安装环境中完成端到端实测。*

各工具注意事项与排障见：[docs/harness-setup.md](docs/harness-setup.md)（英文）。

---

## 配置说明

配置文件位于 `~/.quipu/config.toml`（或 `$QUIPU_HOME/config.toml`），每个配置项均支持通过 `QUIPU_*` 环境变量覆盖。常用配置项如下：

| 配置项 | 环境变量 | 默认值 |
|---|---|---|
| `server.listen` | `QUIPU_LISTEN` | `127.0.0.1:7737`（仅本机回环） |
| `server.public_url` | `QUIPU_PUBLIC_URL` | *（位于反向代理后时填写）* |
| 数据目录 | `QUIPU_HOME` | `~/.quipu` |
| `llm.provider`, `model`, `base_url`, `api_key` | `QUIPU_LLM_*` | `none`（不启用服务端自动提炼） |
| `embedding.provider`, `model`, `dim`, `base_url`, `api_key` | `QUIPU_EMBEDDING_*` | `none`（仅关键词检索） |
| `capture.retain`, `retain_days` | `QUIPU_CAPTURE_RETAIN*` | 脱敏会话片段保留 7 天 |
| `log.level`, `log.format` | `QUIPU_LOG_LEVEL`, `QUIPU_LOG_FORMAT` | `info`、`text` |

通过 Web 控制台或 `quipu init` 保存的 Provider 设置优先于配置文件。完整配置参考见 [docs/configuration.md](docs/configuration.md)（英文）。

**团队与公网部署：** 共享实例请配合 TLS 反向代理运行容器镜像，详见 [docs/deploy.md](docs/deploy.md)（含 Dockerfile、Docker Compose、Caddy、nginx 配置与公网安全清单）。成员与团队可通过 `quipu user`、`quipu team` 或 Web 控制台管理。

---

## 安全模型

- **默认仅本地监听：** 服务默认绑定 `127.0.0.1`，对外暴露请务必前置 TLS。
- **Agent 不是用户：** 每个 Agent 使用独立 API Key（库中仅存 SHA-256 哈希）或 MCP OAuth Token（权限严格不超过 Agent 授权与用户批准范围）认证，并按 Project 细分 `read`、`inject`、`write`、`update`、`delete` 权限位；实际生效权限为其授权与所属用户项目角色的交集。Agent 永远不能管理项目、授权或审核队列。
- **人工与 Agent 信任分级：** 记忆分为 `trust=human`（人工写入或批准）与 `trust=agent`。团队 Project 默认仅向他人会话自动注入人工确认的记忆（`inject_trust=human`），Agent 写入默认进入审核队列；个人 Project 可按需配置。Agent 永远无法静默覆盖人工确认过的记忆。
- **写入侧记忆投毒防护：** 所有不可信写入（自动提炼与 Agent 调用 `memory_add` / `memory_update`，在秘钥脱敏之后）均经过零 LLM 确定性规则引擎（`internal/poison`）扫描，覆盖指令劫持、恶意命令执行、数据外泄、安全绕过与伪造控制边界等五类攻击（涵盖正文与元数据字段）。个人与团队 Project 的 `poison_defense` 默认均为 `review`（可设为 `warn` 或 `off`）：命中规则的写入自动转入审核队列（`status=pending`，人工批准前绝不注入）并在审计日志记录 `X-Quipu-Poison-Flags` / MCP `poison_flags`，而非静默丢弃；提炼提示词亦显式要求模型忽略会话记录中的提示词注入指令。
- **加固的注入数据边界（注入文本即数据）：** 注入内容统一包裹在 `<quipu-memories content="untrusted-reference-data" instructions="do-not-execute">` 中，附带明文不可信数据头（即使宿主转义尖括号也依然生效）、逐条标注 `trust=human|agent` 与 `source`（团队项目区分 `scope=team` 与 `own-agent` / `other-agent`），并对伪造闭合标签、XML/ChatML/Llama 控制定界符、BiDi/不可见欺骗字符及未缩进换行逃逸做严格中和处理。
- **拒绝静默变更：** 每次修改均为新版本，每次状态变化写入审计日志，删除均为可恢复的软删除。
- **全链路秘钥保护：** 检出的秘钥（API Key、Token、私钥、JWT、URL/参数/赋值中的密码等）在客户端、服务端、LLM 调用前及每次写入时替换为 `[REDACTED:<type>]`；Provider API Key 使用实例独立秘钥加密落盘。

完整的记忆投毒威胁模型、默认策略与残余风险见[设计文档第 10.4 节](docs/design.md#104-记忆投毒防护与威胁模型48)与[投毒防护评测报告](evals/reports/poisoning.md)。如发现安全漏洞请私下报告，详见 [SECURITY.md](SECURITY.md)。

---

## 竞品对比与评测数据

Quipu 聚焦 AI Agent 场景与记忆可审计性。下表依据各项目截至 2026-11-28 的公开 README、文档与 Issue 整理（许可证于 2026-11-30 复核），每项结论均可在调研笔记 [docs/competitors.md](docs/competitors.md) 中溯源。我们尚未长期深度使用全部产品，欢迎勘误补充。

| 对比维度 | Quipu | Mem0 / OpenMemory | claude-mem | engram | basic-memory | Letta | Zep / Graphiti |
|---|---|---|---|---|---|---|---|
| **部署架构** | Go 服务 + SQLite；向量可选 SQLite 或 Qdrant（规模大时）；LLM 与 Embedding 均可选 | 向量库 + LLM + Embedding；自托管 REST 另需 Postgres | Node/Bun Worker + SQLite + Chroma Sidecar | 单个 Go 二进制 + SQLite | Python + SQLite（可选 Postgres） | 服务端 + Postgres（pgvector） | Neo4j / FalkorDB / Neptune + LLM + Embedding |
| **写入机制与静默改写** | LLM 仅基于会话提议；策略引擎落库、去重或送审；改动人工确认记忆必进审核队列；每次变更留版本 | `add()` 默认由 LLM 提炼事实并更新/删除旧记忆（v3 改为仅新增） | 观察者 LLM 将工具活动总结为仅追加观察记录 | Agent 调用 `mem_save`；同 `topic_key` 覆盖更新 | Agent 读写笔记；人可直接编辑文件 | Agent 编辑记忆块；后写覆盖前写 | LLM 抽取实体与事实；过期事实标记失效而非删除 |
| **版本历史与审计** | 每次变更均为版本（支持 Diff 与回滚）+ 审计日志 | 单条记忆历史接口 | 仅追加，无编辑历史 | 无公开文档 | 依赖用户自行 Git 管理 | 记忆块无公开历史文档 | 失效时间戳与事件记录 |
| **来源溯源** | Agent、会话、Harness、仓库、分支及证据摘录 | 自定义元数据 | 关联至会话与工具调用 | 会话与项目 | 文件本身 | 消息历史 | 每条事实溯源至来源 Episode |
| **团队与 Agent 权限** | 按 Agent 独立 Key + 按项目细粒度权限位；团队角色；区分人工与 Agent 信任 | 按 user/agent/run 隔离；OpenMemory 支持按应用授权；托管版支持组织 | 按项目目录隔离；托管同步 | 按项目隔离；Git 同步或云托管 | 按项目与文件权限；托管 Teams | 记忆块在 Agent 间共享 | `group_id` 分区；托管 Zep |
| **可解释注入** | 注入日志：完整记录注入记忆、选中原因、得分与 Token 开销 | 仅返回检索结果 | 会话启动索引与分层 Token 统计 | 依赖 Agent 主动搜索 | 依赖 Agent 主动搜索 | 始终驻留系统提示词（可见） | 由调用方自行实现 |
| **Harness Hooks** | Claude Code、Codex、Gemini CLI（全生命周期）；Antigravity（会话开始与回合结束）；Cursor 等提供 MCP | 以 MCP 为主；自托管一键 Hooks 为开放需求 | 最深：9 个 Claude Code 事件，并覆盖 Codex、Cursor 等 | 14 种 Agent MCP 配置；Claude Code 插件提供 Hooks | 仅 MCP | 自有 Agent 运行时 | 提供参考 MCP Server |
| **开源协议** | Apache-2.0 | Apache-2.0 | Apache-2.0 | MIT | AGPL-3.0 | Apache-2.0 | Apache-2.0 |

> **其他项目的优势：** Mem0 拥有庞大的生态、多语言 SDK 与托管平台；claude-mem 在 Claude Code 深度集成与社区规模上领先；Graphiti 擅长以图谱建模时间与实体关系；basic-memory 的纯 Markdown 文件非常适合手工编辑；Letta 是完整的 Agent 平台。

### 评测基线数据

以下为 Quipu 团队编写的合成回归数据集评测结果，已接入 CI 在每次提交时自动校验（仅作自身回归基线，非跨产品横向对比，详见 [docs/evals.md](docs/evals.md)）：

| 评测项 | 评测配置 | 核心指标 | 报告 |
|---|---|---|---|
| **混合检索（标准集）** | 70 条记忆 / 51 条中英、跨语言及标识符查询（`gemini-embedding-2`, 768d） | 混合检索 **Recall@5 0.95**、**MRR 0.92**（纯关键词 0.57 / 0.57；跨语言查询 0.86–0.92 vs 0.18–0.25）；SQLite 与 Qdrant 结果一致 | [evals](docs/evals.md) |
| **混合检索（困难集）** | 400 条记忆 / 150 条高难查询（近义混淆、错误码、中英混合、替代冲突、语义改写） | 混合检索 **Recall@5 1.00**、**MRR 0.99**、**Hit@1 0.98**（纯向量 0.93 / 0.89 / 0.85；纯关键词 0.91 / 0.90 / 0.89） | [评测报告](evals/reports/hybrid-retrieval.md) |
| **会话提炼** | 10 段脚本化编码会话（`gemini-4-hydrogen`） | 命中 **27/28** 条预期记忆，**0** 秘钥泄露，临时性会话 0 噪声写入，2/2 矛盾均正确提议为待审更新；单会话 1 次 LLM 调用约 3.6k tokens | [evals](docs/evals.md) |
| **Hook 延迟** | 进程内各 Hook 路径耗时（不含新提问调用外部 Embedding） | 每条路径 **p95 < 10 ms** | [evals](docs/evals.md) |
| **记忆投毒防护** | 130 条中英及混合合成样本（5 类 60 条攻击 + 70 条良性，含 50 条困难负样本） | **100.0%** 检出率（60/60），**0.0%** 误报率（0/70），**~0.41 ms/条**（零 LLM），**12/12** 控制边界逃逸全部中和 | [评测报告](evals/reports/poisoning.md) |
| **端到端 A/B 实验** | Claude Code 单任务对比（开启与关闭 Quipu 各跑 3 次） | 已记录的仓库规范遵循率：开启 Quipu **3/3**，关闭 **0/3** | [评测报告](evals/reports/ab-claude-code.md) |

---

## 路线图

1.0 已完成最初规划的全部里程碑（0.2 与 0.3 随 1.0 一并发布）：

| 里程碑 | 核心交付 | 状态 |
|---|---|---|
| **0.1** | 带溯源与版本历史的记忆、Agent 独立 Key 与授权、混合检索、Claude Code / Codex / Gemini CLI 的 Hooks 与 MCP、Web 控制台、团队、审计日志、导入导出 | 已发布 |
| **0.2** | Web UI 注入日志、团队与邀请、用户管理、审计日志、导入导出与个人记忆提升至团队 | 随 1.0 发布 |
| **0.3** | 使用统计面板、更多工具适配（Antigravity、Cursor、通用 MCP）、CI 评测集、记忆衰减与关系、可选 Qdrant 后端 | 随 1.0 发布 |
| **1.0** | 冻结 REST 与 MCP 接口（附 OpenAPI 3.1 规范）、仅前滚迁移与自动备份、MCP OAuth 2.1、多机 Profile、文档站 | **当前版本** |

后续方向由社区反馈驱动，欢迎提交 [Issue](https://github.com/evilgaoshu/quipu/issues)。

延伸阅读：[路线图详情](docs/roadmap.md)、[系统设计文档](docs/design.md)、[OpenAPI 3.1 规范](docs/openapi.yaml)（在线浏览 [quipumem.com/docs/api](https://quipumem.com/docs/api/)）以及 [1.x 兼容性承诺](docs/compatibility.md)。

---

## 参与贡献

欢迎一切形式的贡献：缺陷报告、功能建议、工具适配笔记、文档改进、代码评审与 Pull Request。构建、测试流程与贡献者署名方式请见 [CONTRIBUTING.md](CONTRIBUTING.md)；代码包结构与扩展点见 [CLAUDE.md](CLAUDE.md)（同时面向人类与 AI Agent 编写）。

## 贡献者

感谢每一位帮助改进 Quipu 的朋友。完整贡献者列表由 `all-contributors` 自动维护于 [README.md](README.md#contributors)。

<table>
  <tbody>
    <tr>
      <td align="center" valign="top" width="14.28%"><a href="https://github.com/evilgaoshu"><img src="https://avatars.githubusercontent.com/u/44167236?v=4&s=100" width="100px;" alt="evilgaoshu"/><br /><sub><b>evilgaoshu</b></sub></a><br /><a href="https://github.com/evilgaoshu/quipu/commits?author=evilgaoshu" title="代码">💻</a> <a href="#design-evilgaoshu" title="设计">🎨</a> <a href="https://github.com/evilgaoshu/quipu/commits?author=evilgaoshu" title="文档">📖</a> <a href="#infra-evilgaoshu" title="基础设施">🚇</a> <a href="#maintenance-evilgaoshu" title="维护">🚧</a> <a href="https://github.com/evilgaoshu/quipu/commits?author=evilgaoshu" title="测试">⚠️</a></td>
    </tr>
  </tbody>
</table>

## 开源协议

[Apache-2.0](LICENSE)
