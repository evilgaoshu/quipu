// Quipu site: i18n, theme, copy buttons and the Scheme L Specimen Stage + Scrub Rail.
(function () {
  "use strict";
  var root = document.documentElement;

  // ---------------------------------------------------------------- i18n
  var ZH = {
    "meta.title": "Quipu — 面向 AI Agent 的透明、可审计记忆系统",
    "meta.desc": "Quipu 是面向 AI Agent 的开源记忆系统：每条记忆可追溯来源、有版本历史；按 agent 授权并区分人工与 agent 的信任级别；注入日志说明模型看到了什么；团队有审核与审计。1.0 起接口稳定。",
    "skip": "跳到正文",
    "nav.why": "为什么",
    "nav.features": "特性",
    "nav.quickstart": "快速开始",
    "nav.history": "奇普",
    "nav.roadmap": "路线图",
    "nav.docs": "文档",
    "nav.demo": "在线演示",
    "theme.toggle": "切换深浅色",
    "hero.status": "v1.0 · 开源 · Apache-2.0",
    "hero.title": "让 AI Agent 的记忆，经得起查账。",
    "hero.lede": "Quipu 是面向 AI Agent 的透明、可审计记忆系统，服务个人与小团队。每条记忆都有版本历史，能追溯到产生它的会话，并按 agent 分别授权；每次注入都会记录选中它的原因。",
    "hero.termLabel": "安装并接入 Claude Code",
    "term.modeAria": "安装方式",
    "term.tabHuman": "人类命令",
    "term.tabAgent": "交给 Agent",
    "hero.agentPrompt": "请阅读 https://quipumem.com/llms-zh.txt 并在本机为我安装 Quipu：运行 install.sh，执行 `quipu init --non-interactive --provider none --extractor auto --service`，先执行 `quipu install &lt;harness&gt; --dry-run` 预览再运行 `quipu install &lt;harness&gt;` 接入我的 harness，最后用 `quipu doctor` 验证。",
    "hero.copyCli": "复制安装命令",
    "copy": "复制",
    "copied": "已复制",
    "copiedCli": "已复制安装命令 ✓",
    "copiedPrompt": "已复制提示词 ✓",
    "hero.note": "<strong>0 额外 API Key · 复用现有 Claude Code / Codex 订阅 · 本地后台服务。</strong>免 root 把校验过 checksum 的二进制装到 <code>~/.local/bin</code>。交给 agent 安装？把 <a href=\"/llms-zh.txt\"><code>/llms-zh.txt</code></a>（<a href=\"/llms.txt\">English</a>）发给它，或看<a href=\"#agent-install\">Agent 安装指引</a>与<a href=\"/docs/deploy/\">部署文档</a>（英文）。",
    "hero.ctaDemo": "一键体验在线演示 →",
    "hero.ctaGithub": "GitHub",
    "hero.ctaDesign": "阅读设计文档",
    "hero.demoNote": "一键直达演示控制台，无需注册或输入密码 · 预置示例项目与 3 步导览，每小时自动重置。",
    "hero.noscript": "交互式结绳标本板需要 JavaScript。每个绳结是一条示例记忆，带有来源和版本。",
    "index.label": "标本索引",
    "index.count": "05 绳结",
    "index.aria": "标本记忆索引",
    "plate.cordLabel": "奇普标本板 · PROJECT QUIPU",
    "scrub.title": "版本轨",
    "scrub.aria": "标本版本缩略轨",
    "scrub.hint": "点击或悬停右侧缩略轨切换标本 →",
    "card.eyebrow": "示例记忆 — 点击、悬停或用方向键切换",
    "legend.pinned": "<b>八字结</b> pinned",
    "legend.auto": "<b>长结</b> auto",
    "legend.manual": "<b>单结</b> manual",
    "map.title": "奇普与 Quipu 的对应关系",
    "map.mainFrom": "主绳",
    "map.mainTo": "Project",
    "map.mainDesc": "个人或团队的记忆容器，可以绑定到仓库或路径。",
    "map.pendFrom": "分支绳",
    "map.pendTo": "标签与分类",
    "map.pendDesc": "用仓库、路径和标签限定记忆的范围，只在相关的地方注入。",
    "map.knotFrom": "绳结",
    "map.knotTo": "一条记忆",
    "map.knotDesc": "一条简短、独立可读的陈述，带完整的版本历史和来源。",
    "map.keeperFrom": "记录官 quipucamayoc",
    "map.keeperTo": "持有授权的 agent",
    "map.keeperDesc": "每个 agent 都是一位记录官，在每个 project 上分别持有 read、inject、write、update、delete 权限。",
    "why.eyebrow": "为什么是 Quipu",
    "why.title": "记忆要能查账，而不只是信任。",
    "why.lede": "Mem0 一类的记忆层能用，但放到真实 agent 工作流里，常常悄无声息地出错。Quipu 围绕其中最伤人的四个问题来设计。",
    "why.p1": "静默改写",
    "why.p1d": "由 LLM 决定新增、修改还是删除。记错了、删错了，没人知道。",
    "why.a1": "版本历史与审计",
    "why.a1d": "每次变更都是一个新版本，可以对比、可以恢复。Agent 不能覆盖人工确认过的记忆，它的修改会进入审核队列；agent 也不能硬删除。",
    "why.p2": "来源不明",
    "why.p2d": "不知道一条记忆来自哪次会话，也不知道它是否已经过时。",
    "why.a2": "每个绳结都可溯源",
    "why.a2d": "每条记忆都记录 agent、会话、harness、仓库、分支，以及提炼它的原文摘录。",
    "why.p3": "写入成本高",
    "why.p3d": "每次新增都要调用一次 LLM，而且就在对话的关键路径上。",
    "why.a3": "批量、异步提炼",
    "why.a3d": "Hook 只上报会话增量，提炼在后台按批次进行；LLM 是可选的。",
    "why.p4": "上下文不透明",
    "why.p4d": "不知道这次往模型里塞了什么，也不知道为什么。",
    "why.a4": "可解释的注入",
    "why.a4d": "注入日志记录每次注入了哪些记忆、为什么被选中、占用了多少 token。",
    "feat.eyebrow": "设计",
    "feat.title": "像账本一样记录，而不是黑盒。",
    "feat.lede": "以下是 Quipu 1.0 能做的事。REST API、MCP 工具、CLI 和配置在整个 1.x 内保持向后兼容。",
    "feat.f1": "隐性注入，三种模式",
    "feat.f1d": "<code>pinned</code> 记忆在会话开始时必定注入；<code>auto</code> 记忆在与提问相关时注入；<code>manual</code> 记忆只能通过搜索获取。每条记忆的模式随时可以切换。",
    "feat.f2": "Agent 即记录官",
    "feat.f2d": "支持个人和团队 Project。每个 agent 在每个 project 上分别授予 <code>read</code>、<code>inject</code>、<code>write</code>、<code>update</code>、<code>delete</code> 权限，并与其所属用户的团队角色取交集。MCP 客户端可以用 OAuth 登录、不必配置 key，你的每台机器都是一个可单独吊销的 agent。",
    "feat.f3": "信任级别，防记忆投毒",
    "feat.f3d": "每条记忆带有 <code>trust = human</code> 或 <code>agent</code>。团队 Project 默认只自动注入人工确认过的记忆，agent 的写入要经过审核；注入的文本会被包裹为数据，而不是指令。",
    "feat.f4": "随团队扩展的检索",
    "feat.f4d": "关键词检索（SQLite FTS5，中文按 bigram 切分）与向量检索，用 RRF 融合。向量默认存在 SQLite，规模大时可选 Qdrant；SQLite 始终是唯一可信来源，每条结果都会回库复核权限。没有配置 embedding 时，关键词检索照常可用。",
    "feat.f5": "零 Key 本地提炼，或自带模型",
    "feat.f5d": "可零额外 API Key 直接复用本机 Claude Code / Codex 订阅进行后台提炼，也可接入任意 OpenAI 兼容接口或 Gemini 原生接口（均支持自定义 base URL）。每个 embedding 都记录 provider、模型和维度。",
    "feat.f6": "Hooks 与 MCP，零环境变量",
    "feat.f6d": "Claude Code、Codex CLI 和 Gemini CLI 的 hooks 负责自动注入与提炼，本地接入通过 <code>quipu mcp stdio</code> 读取 <code>~/.quipu/client.toml</code>，宿主配置不留任何 API Key。Antigravity（预览）支持会话开始注入与采集；Cursor 等其他客户端支持 Streamable HTTP / OAuth MCP。Hook 失败时直接放行，绝不阻塞你。",
    "feat.injEyebrow": "注入载荷",
    "feat.injTitle": "模型实际看到的内容",
    "feat.injDesc": "注入的记忆放在明确的数据块里，每条都标注 id、project、类型、信任级别和日期；每次注入都会连同分数和 token 开销记入日志。",
    "feat.injAria": "注入数据块示例",
    "qs.eyebrow": "快速开始",
    "qs.title": "从零开始，五分钟用上。",
    "qs.lede": "单二进制<strong>内置 SQLite</strong>（不做多机数据库同步）。先从下面两个推荐配置二选一，按本地步骤启动，或直接交给 <a href=\"#agent-install\">Agent 安装模块</a>（<a href=\"/llms-zh.txt\"><code>/llms-zh.txt</code></a>）。",
    "qs.profilesAria": "推荐配置",
    "qs.p1Kicker": "01 / 推荐配置 · 个人本地",
    "qs.p1Title": "单机使用，零额外 API Key",
    "qs.p1Req": "<span class=\"rule-k\">必须</span><span>本机 <code>quipu</code> 二进制（内置 SQLite + Web UI）+ <code>quipu install &lt;harness&gt;</code>。</span>",
    "qs.p1Opt": "<span class=\"rule-k\">可选</span><span>后台服务（<code>--service</code>）、本地订阅提炼（<code>--extractor auto</code>），或平台 LLM / Embedding。无需 Docker、Qdrant、反代与 OAuth。</span>",
    "qs.p2Kicker": "02 / 推荐配置 · 个人多端 / 团队共享",
    "qs.p2Title": "一台 HTTPS 中心服务，各端接入",
    "qs.p2Srv": "<span class=\"rule-k\">服务端</span><span>Docker Compose（多数情况用 <code>docker-compose.sqlite.yml</code>；配了 Embedding 且超过约 5 万条记忆用 <code>docker-compose.yml</code> + Qdrant）+ Caddy/nginx TLS。<a href=\"/docs/deploy/\">部署文档 →</a></span>",
    "qs.p2Cli": "<span class=\"rule-k\">客户端</span><span>不要运行 <code>quipu init</code> / <code>serve</code>。Hooks + MCP：<code>quipu login &lt;url&gt;</code> 后 <code>quipu install &lt;harness&gt; --mcp-auth oauth</code>；纯 MCP 客户端直连 <code>&lt;url&gt;/mcp</code>。</span>",
    "qs.s1": "获取二进制",
    "qs.s1d": "脚本会从 GitHub Releases 选取适合你的系统和 CPU 的版本，校验 SHA-256 后把 <code>quipu</code> 装到 <code>~/.local/bin</code>。不需要 root，也不改你的 shell 配置。",
    "qs.s1go": "或者用 Go 工具链安装（不含内嵌的 Web 界面）：",
    "qs.s2": "初始化并启动后台服务",
    "qs.s2d": "<code>init</code> 创建 <code>~/.quipu/</code>、开启本机订阅提炼（<code>extractor = \"auto\"</code>，实验性），并将 Quipu 注册为用户级后台服务（Linux 为 <code>systemd</code>，macOS 为 <code>launchd</code>）。本机回环监听无需设 Web 密码（随时运行 <code>quipu open</code> 免密进入），零 Key 上手一路回车确认即可，无需另开终端运行 <code>quipu serve</code>。",
    "qs.s3": "接入你的 harness",
    "qs.s3d": "自动创建本地 agent 并将 Key 存入 <code>~/.quipu/client.toml</code>（权限 <code>0600</code>），同时写入 command hooks 与 <code>quipu mcp stdio</code>（实验性）—— 无需 <code>--create-agent</code>，也不必导出 <code>QUIPU_API_KEY</code>。Codex CLI（<code>codex</code>）和 Gemini CLI（<code>gemini-cli</code>）用法相同；多机连远端先执行 <code>quipu login &lt;url&gt;</code>。",
    "qs.s4": "导入既有规范、打开控制台与可选模型",
    "qs.s4d": "用 <code>quipu bootstrap</code> 从现有的 <code>CLAUDE.md</code>、<code>AGENTS.md</code> 或近期会话导入首批记忆，用 <code>quipu open</code> 一键打开本地 Web 控制台，随时用 <code>quipu doctor</code> 自检。日后如需服务端提炼或语义向量检索，在控制台设置里添加 OpenAI 兼容或 Gemini Provider 即可。",
    "qs.s4BootstrapComment": "# 导入 CLAUDE.md / AGENTS.md / 会话",
    "qs.s4OpenComment": "# 一键打开本地 Web 控制台",
    "qs.s4DoctorComment": "# 校验后台服务、hooks 与提炼器",
    "qs.agentEyebrow": "Agent 专属 · /LLMS-ZH.TXT",
    "qs.agentTitle": "把安装与验证交给你的 Agent。",
    "qs.agentLlms": "查看 /llms-zh.txt →",
    "qs.agentLlmsHref": "/llms-zh.txt",
    "qs.agentPromptLabel": "01 / 发送给 Claude Code、Codex、Gemini CLI 或 Cursor",
    "qs.agentPromptDesc": "把这段话直接贴给你正在用的 AI Agent：它会读取机器可读的部署说明，免交互完成零额外 Key 初始化（<code>--extractor auto --service</code>）并启动后台服务，配置无环境变量的 stdio MCP 与 hooks，最后用 <code>quipu doctor</code> 自检。",
    "qs.promptBar": "Agent 交接提示词",
    "qs.agentPromptBody": "请阅读 https://quipumem.com/llms-zh.txt 并在本机为我安装配置 Quipu：\n1. 执行 install.sh 安装二进制（若不在 PATH 中，请将 ~/.local/bin 加入当前 PATH）。\n2. 执行 `quipu init --non-interactive --provider none --extractor auto --service` 完成零 Key 非交互初始化并启动后台服务（如我需要平台模型或固定 Web 密码，请先询问我）。\n3. 先执行 `quipu install &lt;harness&gt; --dry-run` 预览，再为我的工具运行 `quipu install &lt;harness&gt;`（自动创建本地 agent 并写入 ~/.quipu/client.toml，切勿把任何 `qp_` Key 写入 git）。\n4. 如当前仓库有 CLAUDE.md / AGENTS.md，可先用 `quipu bootstrap --dry-run` 预览既有规范（导入前先征询我）。\n5. 运行 `quipu doctor` 与 `quipu healthcheck` 校验结果，回报状态（并告知我可用 `quipu open` 打开本地 Web 控制台）。",
    "qs.agentRunbookLabel": "02 / Agent 与 CI 确定性命令序列",
    "qs.agentRunbookDesc": "零交互 stdin 阻塞、零前台挂起，宿主配置中不写任何 API Key 环境变量；收尾前务必校验诊断退出码。",
    "qs.cliBar": "非交互 Shell",
    "qs.rule1": "<span class=\"rule-k\">PATH</span><span><code>install.sh</code> 不会修改 shell 配置文件；请在当前会话显式导出 <code>~/.local/bin</code>。</span>",
    "qs.rule2": "<span class=\"rule-k\">零 KEY</span><span><code>--provider none --extractor auto --service</code> 自动启动后台服务，并复用本机 <code>claude</code> / <code>codex</code> 订阅提炼。</span>",
    "qs.rule3": "<span class=\"rule-k\">无环境变量</span><span>本地接入默认使用 <code>quipu mcp stdio</code> + <code>~/.quipu/client.toml</code>（<code>0600</code>），宿主配置与 git 中不留任何 Key。</span>",
    "qs.more": "完整的快速开始、Harness 接入、配置与 API 参考见文档（英文）→",
    "hist.eyebrow": "名字的由来",
    "hist.title": "用绳结写成的记录。",
    "hist.p1": "<em>奇普</em>（quipu，克丘亚语 <em>khipu</em>，意为“结”）是安第斯地区用打结的绳子记事的工具，以印加帝国的奇普最为人所知，但这一传统比印加更早。一根主绳上挂着几根到几百根分支绳，有的分支绳上还挂着更细的附属绳。材料是棉线和羊驼、美洲驼等骆驼科动物的毛。",
    "hist.p2": "数字按十进制位值记录：成组的单结表示十、百以及更高的位，越高的位越靠近主绳；由二到九圈绕成的长结表示个位；八字结表示个位上的一；某一位上没有结，就表示零。颜色、绳子的间距和系法，一般认为也承载着含义。",
    "hist.p3": "专门的记录官 <em>quipucamayoc</em>（<em>khipukamayuq</em>）负责编制和解读奇普，为整个社群保管人口、贡赋等账目。如今有数以百计的奇普保存在各地博物馆中。它们的数字系统已被充分理解；是否以及如何记录叙事性内容，仍在研究之中。",
    "hist.note": "这个项目借用了奇普的结构作为隐喻，并把它变成一个承诺：Quipu 里的每个绳结都说得清自己是什么意思、从哪里来、由谁打的。名字是一种致敬；Quipu 与任何博物馆、大学或社区组织都没有关联。",
    "hist.fig": "按上文描述的十进制规则读一份绳结记录：253 和 101。",
    "rm.eyebrow": "路线图",
    "rm.title": "一个结一个结地打。",
    "rm.lede": "最初规划的每个结都已打好：0.2 和 0.3 两个里程碑随 1.0 一起发布。接下来做什么，由 GitHub issue 和使用反馈决定。",
    "rm.now": "当前",
    "rm.p0": "准备",
    "rm.p0d": "调研现有工具，逐个核实各 harness 的 hooks，用真实会话测试提炼效果，搭好 Go 工程骨架和 CI。",
    "rm.v01": "单人可用",
    "rm.v01d": "个人 Project 与绑定，agent、key 和授权，带版本的记忆，混合检索，MCP，Claude Code 的注入与提炼 hooks，秘钥扫描，Web 控制台。",
    "rm.v02": "小团队",
    "rm.v02d": "团队与角色，带信任策略的团队 Project，审计日志，注入日志页面，导入导出（JSONL、Mem0、Markdown）。",
    "rm.v03": "可推广",
    "rm.v03d": "统计面板，更多 harness 适配，评测集进入 CI，记忆衰减与记忆关系，可选的 Qdrant 后端。",
    "rm.v10": "稳定",
    "rm.v10d": "REST 和 MCP 接口冻结，数据库迁移只前滚并自动备份，MCP OAuth，多台机器共用一个服务端，完整文档。",
    "open.title": "公开构建。",
    "open.desc": "Quipu 以 Apache-2.0 协议开源。读读设计，跟踪路线图，也欢迎在 issue 里讲讲你被记忆系统坑过的经历。",
    "open.repo": "github.com/evilgaoshu/quipu",
    "open.issues": "Issues",
    "open.roadmap": "路线图",
    "footer.license": "以 <a href=\"https://github.com/evilgaoshu/quipu/blob/main/LICENSE\">Apache-2.0</a> 协议发布。",
    "footer.llms": "llms-zh.txt",
    "footer.llmsHref": "/llms-zh.txt",
    "nf.metaTitle": "未找到页面 — Quipu",
    "nf.404title": "这根绳上没有这个结。",
    "nf.404desc": "你要找的页面不存在。",
    "nf.home": "返回首页"
  };
  var EN = {
    "meta.title": document.title,
    "meta.desc": (document.querySelector('meta[name="description"]') || {}).content || "",
    "copy": "Copy",
    "copied": "Copied",
    "copiedCli": "Copied CLI ✓",
    "copiedPrompt": "Copied prompt ✓"
  };
  var nodes = document.querySelectorAll("[data-i18n]");
  nodes.forEach(function (el) {
    var k = el.getAttribute("data-i18n");
    if (!(k in EN)) EN[k] = el.innerHTML;
  });
  document.querySelectorAll("[data-i18n-aria]").forEach(function (el) {
    var k = el.getAttribute("data-i18n-aria");
    if (!(k in EN)) EN[k] = el.getAttribute("aria-label");
  });
  document.querySelectorAll("[data-i18n-href]").forEach(function (el) {
    var k = el.getAttribute("data-i18n-href");
    if (!(k in EN)) EN[k] = el.getAttribute("href");
  });
  var lang = root.getAttribute("data-lang") === "zh" ? "zh" : "en";
  function t(k) { var d = lang === "zh" ? ZH : EN; return k in d ? d[k] : (EN[k] || k); }

  function applyLang() {
    root.setAttribute("lang", lang === "zh" ? "zh-CN" : "en");
    root.setAttribute("data-lang", lang);
    nodes.forEach(function (el) { el.innerHTML = t(el.getAttribute("data-i18n")); });
    document.querySelectorAll("[data-i18n-aria]").forEach(function (el) {
      el.setAttribute("aria-label", t(el.getAttribute("data-i18n-aria")));
    });
    document.querySelectorAll("[data-i18n-href]").forEach(function (el) {
      el.setAttribute("href", t(el.getAttribute("data-i18n-href")));
    });
    var isDocs = document.body.hasAttribute("data-page");
    var tk = isDocs ? document.body.getAttribute("data-page") + ".metaTitle" : "meta.title";
    if (!(tk in EN)) EN[tk] = document.title;
    document.title = t(tk);
    var md = document.querySelector('meta[name="description"]');
    if (md && !isDocs) md.setAttribute("content", t("meta.desc"));
    var b = document.getElementById("lang-toggle");
    if (b) {
      if (lang === "zh") { b.textContent = "EN"; b.setAttribute("lang", "en"); b.setAttribute("aria-label", "Switch to English"); }
      else { b.textContent = "中文"; b.setAttribute("lang", "zh-CN"); b.setAttribute("aria-label", "切换到中文"); }
    }
    if (quipu) quipu.relabel();
  }

  var langBtn = document.getElementById("lang-toggle");
  if (langBtn) langBtn.addEventListener("click", function () {
    lang = lang === "zh" ? "en" : "zh";
    try { localStorage.setItem("quipu-lang", lang); } catch (e) {}
    applyLang();
  });

  // --------------------------------------------------------------- theme
  var themeBtn = document.getElementById("theme-toggle");
  function setThemeState() {
    if (themeBtn) themeBtn.setAttribute("aria-pressed", root.getAttribute("data-theme") === "dark" ? "true" : "false");
  }
  if (themeBtn) themeBtn.addEventListener("click", function () {
    var next = root.getAttribute("data-theme") === "dark" ? "light" : "dark";
    root.setAttribute("data-theme", next);
    try { localStorage.setItem("quipu-theme", next); } catch (e) {}
    setThemeState();
  });
  if (window.matchMedia) {
    var mq = matchMedia("(prefers-color-scheme: dark)");
    var onChange = function (e) {
      var saved = null;
      try { saved = localStorage.getItem("quipu-theme"); } catch (err) {}
      if (!saved) { root.setAttribute("data-theme", e.matches ? "dark" : "light"); setThemeState(); }
    };
    if (mq.addEventListener) mq.addEventListener("change", onChange);
  }
  setThemeState();

  // ---------------------------------------------------------------- hero terminal tabs + copy
  var termTabs = Array.prototype.slice.call(document.querySelectorAll(".term-tab"));
  var termCopyBtn = document.getElementById("term-copy-btn");
  function setTermMode(mode) {
    termTabs.forEach(function (tab) {
      var active = tab.getAttribute("data-term-mode") === mode;
      tab.classList.toggle("is-active", active);
      tab.setAttribute("aria-selected", active ? "true" : "false");
    });
    var hp = document.getElementById("term-panel-human");
    var ap = document.getElementById("term-panel-agent");
    if (hp) hp.hidden = mode !== "human";
    if (ap) ap.hidden = mode !== "agent";
    if (termCopyBtn) {
      termCopyBtn.setAttribute("data-copy-mode", mode);
      termCopyBtn.textContent = t(termCopyBtn.getAttribute("data-i18n") || "copy");
    }
  }
  if (termTabs.length) {
    termTabs.forEach(function (tab, idx) {
      tab.addEventListener("click", function () {
        setTermMode(tab.getAttribute("data-term-mode") || "human");
      });
      tab.addEventListener("keydown", function (e) {
        if (e.key === "ArrowRight" || e.key === "ArrowLeft") {
          e.preventDefault();
          var next = termTabs[(idx + (e.key === "ArrowRight" ? 1 : -1) + termTabs.length) % termTabs.length];
          setTermMode(next.getAttribute("data-term-mode") || "human");
          next.focus();
        }
      });
    });
  }

  function copyTextFallback(text) {
    var ta = document.createElement("textarea");
    ta.value = text;
    ta.setAttribute("readonly", "");
    ta.className = "sr-only";
    document.body.appendChild(ta);
    ta.select();
    try { document.execCommand("copy"); } catch (e) {}
    document.body.removeChild(ta);
  }
  document.querySelectorAll("[data-copy], [data-copy-prompt]").forEach(function (btn) {
    var timer = null;
    btn.addEventListener("click", function () {
      var mode = btn.getAttribute("data-copy-mode");
      var promptKind = btn.getAttribute("data-copy-prompt");
      var key = btn.getAttribute("data-i18n") || "copy";
      var text = "";
      var doneKey = "copied";
      if (mode === "agent") {
        var heroCode = document.querySelector("#term-panel-agent code");
        text = heroCode ? heroCode.textContent : "";
        doneKey = "copiedPrompt";
      } else if (promptKind === "full") {
        var qsCode = document.getElementById("qs-agent-prompt-code");
        text = qsCode ? qsCode.textContent : "";
        doneKey = "copiedPrompt";
      } else {
        text = btn.getAttribute("data-copy") || "";
        doneKey = key === "hero.copyCli" ? "copiedCli" : "copied";
      }
      var done = function () {
        clearTimeout(timer);
        btn.textContent = t(doneKey);
        timer = setTimeout(function () { btn.textContent = t(key); }, 1600);
      };
      if (navigator.clipboard && navigator.clipboard.writeText) {
        navigator.clipboard.writeText(text).then(done, function () { copyTextFallback(text); done(); });
      } else {
        copyTextFallback(text);
        done();
      }
    });
  });

  // --------------------------------------------------------------- quipu specimen stage & scrub rail
  var quipu = null;
  var stage = document.getElementById("quipu-stage");
  var card = document.getElementById("memcard");
  if (stage && card) quipu = buildQuipu(stage, card);
  applyLang();

  function esc(s) {
    return String(s).replace(/[&<>"']/g, function (c) {
      return { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c];
    });
  }

  function buildQuipu(stage, card) {
    var indexEl = document.getElementById("specimen-index");
    var railEl = document.getElementById("scrub-rail");
    var plateRevEl = document.getElementById("plate-rev");
    var pctEl = document.getElementById("telemetry-pct");
    var metaEl = document.getElementById("telemetry-meta");

    var CORDS = [
      { tag: "build", x: 84, end: 254 },
      { tag: "db", x: 182, end: 262 },
      { tag: "style", x: 280, end: 248 },
      { tag: "api", x: 378, end: 260 },
      { tag: "security", x: 476, end: 252 }
    ];
    var L = {
      en: {
        specimen: "SPECIMEN",
        scrub: "HISTORY SCRUB",
        source: "source", excerpt: "excerpt", version: "version", inject: "injection", of: "/",
        prev: "Previous memory", next: "Next memory",
        pinned: "Always injected at session start (when in scope)",
        auto: "Injected when relevant to the prompt",
        manual: "Never auto-injected — reachable via memory_search",
        pending: "pending review",
        group: "Interactive quipu specimen: five tag cords with knotted memories"
      },
      zh: {
        specimen: "标本",
        scrub: "历史回溯",
        source: "来源", excerpt: "摘录", version: "版本", inject: "注入", of: "/",
        prev: "上一条记忆", next: "下一条记忆",
        pinned: "会话开始时必定注入（scope 匹配时）",
        auto: "与提问相关时按需注入",
        manual: "从不自动注入，只能通过 memory_search 检索",
        pending: "待审核",
        group: "交互式奇普标本：五根标签分支绳，每个绳结是一条记忆"
      }
    };
    var M = [
      {
        id: "m:01JD8K", rev: "v2", pct: "20%", c: 0, y: 112, kind: "procedure", mode: "pinned", trust: "human",
        title: { en: "Remote build & test host", zh: "远程构建与测试规范" },
        en: "Run builds, tests and benchmarks on the remote build host, never on the laptop.",
        zh: "编译、测试和基准测试一律在远程构建机上跑，不在本机执行。",
        src: { en: "you · web console", zh: "你 · Web 控制台" },
        ex: null,
        ver: { en: "v2 · edited by you · 2026-11-12", zh: "v2 · 由你编辑 · 2026-11-12" }
      },
      {
        id: "m:01JF2K", rev: "v3", pct: "40%", c: 1, y: 162, kind: "decision", mode: "auto", trust: "human", turns: 3,
        title: { en: "Append-only SQL migrations", zh: "数据库迁移只增不改" },
        en: "Migrations are append-only: never edit one that is already on main — add a new one.",
        zh: "迁移只增不改：已合入 main 的迁移不得修改，只能新增。",
        src: { en: "codex@ci · quipu@feat/store · session 01JF2KX9…", zh: "codex@ci · quipu@feat/store · 会话 01JF2KX9…" },
        ex: { en: "“…0003 was edited after merge and broke existing databases…”", zh: "“……0003 在合入后被改过，导致已有数据库无法升级……”" },
        ver: { en: "v3 · restored from v1 after an agent rewrite · 2026-11-20", zh: "v3 · agent 改写后，由你恢复为 v1 · 2026-11-20" }
      },
      {
        id: "m:01JE2A", rev: "v1", pct: "60%", c: 2, y: 124, kind: "decision", mode: "pinned", trust: "human",
        title: { en: "Strict CSP self-hosted fonts", zh: "严格 CSP 自托管字体" },
        en: "Web UI and docs enforce strict CSP font-src 'self'; bundle web fonts locally, never link external CDNs.",
        zh: "Web 控制台与官网强制 CSP font-src 'self'；字体必须自托管打包，严禁外链 CDN。",
        src: { en: "claude-code@mbp · quipu@main · session 01JE2A4P…", zh: "claude-code@mbp · quipu@main · 会话 01JE2A4P…" },
        ex: { en: "“…server CSP locks font-src 'self'; keep subsets local…”", zh: "“……服务端 CSP 锁死 font-src 'self'，字体子集本地打包……”" },
        ver: { en: "v1 · approved by you · 2026-11-25", zh: "v1 · 由你确认 · 2026-11-25" }
      },
      {
        id: "m:01JF6T", rev: "v1", pct: "80%", c: 3, y: 184, kind: "procedure", mode: "manual", trust: "agent",
        title: { en: "Reindex vectors from SQLite", zh: "从 SQLite 重建向量索引" },
        en: "To rebuild the Qdrant or SQLite vector index from SQLite source of truth, run quipu reindex.",
        zh: "从 SQLite 可信源重建 Qdrant 或本地向量索引：运行 quipu reindex。",
        src: { en: "claude-code@laptop · quipu@main · session 01JF6T0A…", zh: "claude-code@laptop · quipu@main · 会话 01JF6T0A…" },
        ex: { en: "“…the index is derived data; reindex rebuilds it from the database…”", zh: "“……索引是派生数据，reindex 会从数据库重建……”" },
        ver: { en: "v1 · extracted at SessionEnd · 2026-11-26", zh: "v1 · SessionEnd 时提炼 · 2026-11-26" }
      },
      {
        id: "m:01JF9C", rev: "v2?", pct: "100%", c: 4, y: 144, kind: "fact", mode: "auto", trust: "human", turns: 4, pending: true,
        title: { en: "Encrypt provider keys at rest", zh: "实例主密钥加密 API Key" },
        en: "Provider API keys are encrypted at rest with the instance master key.",
        zh: "Provider 的 API Key 用实例主密钥加密存储。",
        src: { en: "claude-code@laptop · quipu@main · session 01JF9C4E…", zh: "claude-code@laptop · quipu@main · 会话 01JF9C4E…" },
        ex: { en: "“…never store the provider key in plain text…”", zh: "“……provider 的 key 绝不能明文存储……”" },
        ver: { en: "v1 live · v2 proposed by codex@ci (pending review)", zh: "v1 生效中 · codex@ci 提出 v2（待审核）" }
      }
    ];

    function mainY(x) { var tt = (x - 20) / 520; return 44 + 28 * tt * (1 - tt); }
    function knotShape(m, x, y) {
      if (m.mode === "pinned") {
        return '<path class="k-eight" d="M' + x + " " + (y - 9) + "c6.5 0 6.5 9 0 9s-6.5 9 0 9 6.5-9 0-9-6.5-9 0-9z\"/>";
      }
      if (m.mode === "auto") {
        var n = m.turns || 3, s = "";
        for (var i = 0; i < n; i++) {
          var yy = (y + (i - (n - 1) / 2) * 5.2).toFixed(1);
          s += '<rect class="k-body" x="' + (x - 8) + '" y="' + (yy - 2) + '" width="16" height="3.6"/>';
        }
        return s;
      }
      return '<rect class="k-body" x="' + (x - 6) + '" y="' + (y - 6) + '" width="12" height="12"/>';
    }

    // Build interactive central Quipu SVG
    var svg = '<svg viewBox="0 0 560 284" role="group" aria-label="">';
    svg += '<text class="q-proj" x="20" y="24">PROJECT: QUIPU</text>';
    svg += '<g class="q-pendants">';
    CORDS.forEach(function (cd, ci) {
      var ya = mainY(cd.x), len = cd.end - ya;
      var d = "M" + cd.x + " " + ya.toFixed(1) + "V" + cd.end;
      var delay = (0.06 + ci * 0.06).toFixed(2) + "s";
      svg += '<g class="q-pendant cord-' + ci + '" data-c="' + ci + '" style="--d:' + delay + ";--len:" + Math.ceil(len + 4) + '">';
      svg += '<path class="q-cord" d="' + d + '"/>';
      svg += '<text class="q-label" x="' + cd.x + '" y="' + (cd.end + 18) + '">#' + cd.tag + "</text>";
      M.forEach(function (m, mi) {
        if (m.c !== ci) return;
        svg += '<g class="knot cord-' + ci + (m.pending ? ' is-pending' : '') + '" data-i="' + mi + '" role="button" tabindex="-1">' +
          '<circle class="k-hit" cx="' + cd.x + '" cy="' + m.y + '" r="18" stroke="none"/>' +
          '<rect class="k-ring" x="' + (cd.x - 15) + '" y="' + (m.y - 15) + '" width="30" height="30"/>' +
          '<g class="k-shape">' + knotShape(m, cd.x, m.y) + "</g>" +
          '<text class="k-id" x="' + (cd.x + 15) + '" y="' + (m.y + 3.5) + '">' + m.id.slice(-4) + "</text></g>";
      });
      svg += "</g>";
    });
    svg += "</g>";
    svg += '<path class="q-main" d="M20 44Q280 62 540 44"/>';
    CORDS.forEach(function (cd) {
      var ya = mainY(cd.x);
      svg += '<rect class="q-hitch cord-' + CORDS.indexOf(cd) + '" x="' + (cd.x - 4) + '" y="' + (ya - 5).toFixed(1) + '" width="8" height="10"/>';
    });
    svg += '<rect x="14" y="38" width="12" height="12" fill="var(--c-main)"/>';
    svg += '<path class="q-fray" d="M540 44l12 5M540 44l10 9M540 44l13 1"/>';
    svg += "</svg>";
    stage.innerHTML = svg;

    // Build sparse upper-right index rows & right vertical minimap scrub rail once
    if (indexEl) {
      indexEl.innerHTML = M.map(function (m, mi) {
        var num = "0" + (mi + 1);
        return '<button type="button" class="index-row" data-i="' + mi + '" role="listitem" aria-pressed="false">' +
          '<span class="index-row-title"><span class="index-row-num">' + num + '</span><span class="index-row-name"></span></span>' +
          '<span class="index-row-meta">' + m.mode + " · " + m.rev + "</span></button>";
      }).join("");
    }
    if (railEl) {
      railEl.innerHTML = M.map(function (m, mi) {
        var num = "0" + (mi + 1);
        var cx = 14 + m.c * 16;
        var cy = Math.round(9 + ((m.y - 90) / 110) * 14);
        var lines = [0, 1, 2, 3, 4].map(function (ci) {
          var x = 14 + ci * 16;
          return '<line x1="' + x + '" y1="6" x2="' + x + '" y2="25" stroke="currentColor" stroke-width="' + (ci === m.c ? "1.4" : "0.9") + '" opacity="' + (ci === m.c ? "1" : "0.35") + '"/>';
        }).join("");
        return '<button type="button" class="minimap-item" data-i="' + mi + '" aria-pressed="false">' +
          '<div class="minimap-top"><span>' + num + '</span><span>' + m.rev + '</span></div>' +
          '<svg viewBox="0 0 92 28" class="minimap-svg" aria-hidden="true">' +
          '<line x1="6" y1="6" x2="86" y2="6" stroke="currentColor" stroke-width="1.3" opacity="0.65"/>' +
          lines +
          '<rect x="' + (cx - 3.5) + '" y="' + (cy - 3.5) + '" width="7" height="7" fill="' + (m.pending ? "var(--red)" : "currentColor") + '"/>' +
          '</svg>' +
          '<div class="minimap-tag">#' + CORDS[m.c].tag + '</div></button>';
      }).join("");
    }

    var svgEl = stage.querySelector("svg");
    var knots = Array.prototype.slice.call(stage.querySelectorAll(".knot"));
    knots.sort(function (a, b) { return a.getAttribute("data-i") - b.getAttribute("data-i"); });
    var indexRows = indexEl ? Array.prototype.slice.call(indexEl.querySelectorAll(".index-row")) : [];
    var railItems = railEl ? Array.prototype.slice.call(railEl.querySelectorAll(".minimap-item")) : [];
    var pendants = stage.querySelectorAll(".q-pendant");
    var sel = 0;

    if (!window.matchMedia || !matchMedia("(prefers-reduced-motion: reduce)").matches) {
      stage.classList.add("js-anim");
    }

    function lab() { return L[lang] || L.en; }
    function knotLabel(m) {
      var l = lab();
      return CORDS[m.c].tag + " · " + m.mode + " · " + (m.pending ? l.pending + " · " : "") + m[lang];
    }

    function render() {
      var m = M[sel], l = lab(), cd = CORDS[m.c];
      if (plateRevEl) plateRevEl.textContent = m.id + " · " + m.rev;
      if (pctEl) pctEl.textContent = m.pct;
      if (metaEl) metaEl.textContent = l.scrub + " · " + m.id;
      var chips = '<span class="chip tag">#' + cd.tag + "</span>" +
        '<span class="chip">' + m.kind + '</span><span class="chip">' + m.mode + "</span>" +
        '<span class="chip trust-' + m.trust + '">trust: ' + m.trust + "</span>" +
        (m.pending ? '<span class="chip pending">' + esc(l.pending) + "</span>" : "");
      var meta = "<dt>" + l.source + "</dt><dd>" + esc(m.src[lang]) + "</dd>";
      if (m.ex) meta += "<dt>" + l.excerpt + "</dt><dd>" + esc(m.ex[lang]) + "</dd>";
      meta += "<dt>" + l.version + "</dt><dd>" + esc(m.ver[lang]) + "</dd>";
      meta += "<dt>" + l.inject + "</dt><dd>" + esc(l[m.mode]) + "</dd>";
      card.innerHTML = '<p class="memcard-eyebrow"><span>' + l.specimen + " 0" + (sel + 1) + " / 0" + M.length + "</span><span>" + esc(m.id) + "</span></p>" +
        '<div class="memcard-chips">' + chips + "</div>" +
        '<p class="memcard-content">' + esc(m[lang]) + "</p>" +
        '<dl class="memcard-meta">' + meta + "</dl>" +
        '<div class="memcard-nav"><span class="count">0' + (sel + 1) + " " + l.of + " 0" + M.length + "</span>" +
        '<button type="button" data-step="-1" aria-label="' + esc(l.prev) + '">←</button>' +
        '<button type="button" data-step="1" aria-label="' + esc(l.next) + '">→</button></div>';
    }

    function select(i, opts) {
      sel = (i + M.length) % M.length;
      knots.forEach(function (k, ki) {
        var on = ki === sel;
        k.classList.toggle("is-selected", on);
        k.setAttribute("tabindex", on ? "0" : "-1");
        k.setAttribute("aria-pressed", on ? "true" : "false");
      });
      indexRows.forEach(function (r, ri) {
        var on = ri === sel;
        r.classList.toggle("is-active", on);
        r.setAttribute("aria-pressed", on ? "true" : "false");
      });
      railItems.forEach(function (it, ri) {
        var on = ri === sel;
        it.classList.toggle("is-active", on);
        it.setAttribute("aria-pressed", on ? "true" : "false");
      });
      var c = M[sel].c;
      pendants.forEach(function (p) { p.classList.toggle("is-active", +p.getAttribute("data-c") === c); });
      if (opts && opts.dim) stage.classList.add("has-focus");
      if (opts && opts.focus && opts.source === "knot") knots[sel].focus();
      if (opts && opts.focus && opts.source === "rail" && railItems[sel]) railItems[sel].focus();
      if (opts && opts.focus && opts.source === "index" && indexRows[sel]) indexRows[sel].focus();
      render();
    }

    function bindScrubControls(list, source) {
      list.forEach(function (el) {
        var i = +el.getAttribute("data-i");
        el.addEventListener("mouseenter", function () { select(i, { dim: true }); });
        el.addEventListener("click", function () { select(i, { dim: true }); });
        el.addEventListener("focus", function () { if (sel !== i) select(i, { dim: true }); else stage.classList.add("has-focus"); });
        el.addEventListener("keydown", function (e) {
          var step = { ArrowRight: 1, ArrowDown: 1, ArrowLeft: -1, ArrowUp: -1 }[e.key];
          if (step) { e.preventDefault(); select(sel + step, { focus: true, dim: true, source: source }); }
          else if (e.key === "Home") { e.preventDefault(); select(0, { focus: true, dim: true, source: source }); }
          else if (e.key === "End") { e.preventDefault(); select(M.length - 1, { focus: true, dim: true, source: source }); }
          else if (e.key === "Enter" || e.key === " ") { e.preventDefault(); select(i, { dim: true }); }
        });
      });
    }

    bindScrubControls(knots, "knot");
    bindScrubControls(indexRows, "index");
    bindScrubControls(railItems, "rail");

    stage.addEventListener("mouseleave", function () {
      if (!stage.contains(document.activeElement)) stage.classList.remove("has-focus");
    });
    stage.addEventListener("focusout", function (e) {
      if (!stage.contains(e.relatedTarget)) stage.classList.remove("has-focus");
    });
    card.addEventListener("click", function (e) {
      var b = e.target.closest("button[data-step]");
      if (!b) return;
      var step = +b.getAttribute("data-step");
      select(sel + step, { dim: true });
      var again = card.querySelector('button[data-step="' + step + '"]');
      if (again) again.focus();
    });

    select(0);
    return {
      relabel: function () {
        svgEl.setAttribute("aria-label", lab().group);
        knots.forEach(function (k) { k.setAttribute("aria-label", knotLabel(M[+k.getAttribute("data-i")])); });
        indexRows.forEach(function (r, ri) {
          var nameEl = r.querySelector(".index-row-name");
          if (nameEl) nameEl.textContent = M[ri].title[lang] || M[ri].title.en;
        });
        railItems.forEach(function (it, ri) {
          it.setAttribute("aria-label", "0" + (ri + 1) + " " + (M[ri].title[lang] || M[ri].title.en));
        });
        render();
      }
    };
  }
})();
