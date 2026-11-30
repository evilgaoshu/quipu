// Quipu site: i18n, theme, copy buttons and the interactive quipu.
(function () {
  "use strict";
  var root = document.documentElement;

  // ---------------------------------------------------------------- i18n
  var ZH = {
    "meta.title": "Quipu — 面向编码 agent 的透明、可审计记忆系统",
    "meta.desc": "Quipu 是面向编码 agent 的开源记忆系统，服务个人与小团队。每条记忆都有版本、可追溯来源，并按 agent 授权。单二进制，尚在开发中。",
    "docs.metaTitle": "文档 — Quipu",
    "skip": "跳到正文",
    "nav.why": "为什么",
    "nav.features": "特性",
    "nav.quickstart": "快速开始",
    "nav.history": "奇普",
    "nav.roadmap": "路线图",
    "nav.docs": "文档",
    "theme.toggle": "切换深浅色",
    "hero.status": "v0.1 · 开源 · Apache-2.0",
    "hero.title": "让编码 agent 的记忆，经得起查账。",
    "hero.lede": "Quipu 是面向编码 agent 的透明、可审计记忆系统，服务个人与小团队。每条记忆都有版本历史，能追溯到产生它的会话，并按 agent 分别授权。",
    "hero.termLabel": "安装并接入 Claude Code",
    "copy": "复制",
    "copied": "已复制",
    "hero.note": "Linux、macOS、Windows（amd64 与 arm64）单个二进制，校验 checksum 后装到 <code>~/.local/bin</code>，不需要 root。",
    "hero.ctaGithub": "在 GitHub 上查看",
    "hero.ctaDesign": "阅读设计文档",
    "hero.noscript": "交互式结绳图需要 JavaScript。每个绳结是一条示例记忆，带有来源和版本。",
    "card.eyebrow": "示例记忆 — 悬停或聚焦一个绳结",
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
    "why.lede": "Mem0 一类的记忆层能用，但放到编码 agent 的工作流里，常常悄无声息地出错。Quipu 围绕其中最伤人的四个问题来设计。",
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
    "feat.lede": "以下是 Quipu 现在已经能做的事。项目公开开发，1.0 之前接口仍可能调整。",
    "feat.f1": "隐性注入，三种模式",
    "feat.f1d": "<code>pinned</code> 记忆在会话开始时必定注入；<code>auto</code> 记忆在与提问相关时注入；<code>manual</code> 记忆只能通过搜索获取。每条记忆的模式随时可以切换。",
    "feat.f2": "Agent 即记录官",
    "feat.f2d": "支持个人和团队 Project。每个 agent 在每个 project 上分别授予 <code>read</code>、<code>inject</code>、<code>write</code>、<code>update</code>、<code>delete</code> 权限，并与其所属用户的团队角色取交集。",
    "feat.f3": "信任级别，防记忆投毒",
    "feat.f3d": "每条记忆带有 <code>trust = human</code> 或 <code>agent</code>。团队 Project 默认只自动注入人工确认过的记忆，注入的文本会被包裹为数据，而不是指令。",
    "feat.f4": "单二进制，零依赖",
    "feat.f4d": "一个 Go 二进制，内置 SQLite（WAL + FTS5）和进程内向量检索，不需要任何外部服务；没有配置 embedding 时退化为关键词检索。Qdrant 是可选后端。",
    "feat.f5": "兼容 OpenAI，支持 Gemini",
    "feat.f5d": "自带模型：任意 OpenAI 兼容接口，或 Gemini 原生接口，都可配置 base URL。每个 embedding 都记录 provider、模型和维度。",
    "feat.f6": "Hooks 与 MCP",
    "feat.f6d": "Claude Code、Codex CLI 和 Gemini CLI 的 hooks 负责自动注入和提炼，Antigravity（预览，尚未在真实环境实测）支持会话开始注入和会话采集。Cursor 以及其他客户端（VS Code、Zed、Windsurf 等）通过基于 Streamable HTTP 的 MCP 按需检索。Hook 失败时直接放行，绝不阻塞你。",
    "feat.injTitle": "模型实际看到的内容",
    "feat.injDesc": "注入的记忆放在明确的数据块里，每条都标注 id、project、类型、信任级别和日期；每次注入都会连同分数和 token 开销记入日志。",
    "qs.eyebrow": "快速开始",
    "qs.title": "从零开始，五分钟用上。",
    "qs.s1": "获取二进制",
    "qs.s1d": "脚本会从 GitHub Releases 选取适合你的系统和 CPU 的版本，校验 SHA-256 后把 <code>quipu</code> 装到 <code>~/.local/bin</code>。不需要 root，也不改你的 shell 配置。",
    "qs.s1go": "或者用 Go 工具链安装（不含内嵌的 Web 界面）：",
    "qs.s2": "初始化并启动服务",
    "qs.s2d": "<code>init</code> 创建数据目录（<code>~/.quipu/</code>）、管理员账号和一个个人 Project，并询问 Web 登录密码和可选的模型 provider。<code>serve</code> 在同一个进程里提供 Web 控制台、REST API 和 MCP 端点，默认只监听本机，启动时会打印这些地址。",
    "qs.s3": "接入你的 harness",
    "qs.s3d": "为 Claude Code 创建一个带独立 API Key 的 agent，并安装 hooks 和 MCP 配置。Codex CLI、Gemini CLI、Antigravity 和 Cursor 用法相同；其他 MCP 客户端用 <code>quipu install mcp --print</code> 输出配置片段。",
    "qs.s4": "可选：配置模型",
    "qs.s4d": "配置 OpenAI 兼容或 Gemini provider 即可启用自动提炼和语义检索：可以在 <code>quipu init</code> 时设置，也可以在 Web 界面的设置页或用 <code>QUIPU_*</code> 环境变量配置。不配置也能存储、检索和注入记忆。",
    "hist.eyebrow": "名字的由来",
    "hist.title": "用绳结写成的记录。",
    "hist.p1": "<em>奇普</em>（quipu，克丘亚语 <em>khipu</em>，意为“结”）是安第斯地区用打结的绳子记事的工具，以印加帝国的奇普最为人所知，但这一传统比印加更早。一根主绳上挂着几根到几百根分支绳，有的分支绳上还挂着更细的附属绳。材料是棉线和羊驼、美洲驼等骆驼科动物的毛。",
    "hist.p2": "数字按十进制位值记录：成组的单结表示十、百以及更高的位，越高的位越靠近主绳；由二到九圈绕成的长结表示个位；八字结表示个位上的一；某一位上没有结，就表示零。颜色、绳子的间距和系法，一般认为也承载着含义。",
    "hist.p3": "专门的记录官 <em>quipucamayoc</em>（<em>khipukamayuq</em>）负责编制和解读奇普，为整个社群保管人口、贡赋等账目。如今有数以百计的奇普保存在各地博物馆中。它们的数字系统已被充分理解；是否以及如何记录叙事性内容，仍在研究之中。",
    "hist.note": "这个项目借用了奇普的结构作为隐喻，并把它变成一个承诺：Quipu 里的每个绳结都说得清自己是什么意思、从哪里来、由谁打的。名字是一种致敬；Quipu 与任何博物馆、大学或社区组织都没有关联。",
    "hist.fig": "按上文描述的十进制规则读一份绳结记录：253 和 101。",
    "rm.eyebrow": "路线图",
    "rm.title": "一个结一个结地打。",
    "rm.lede": "只列范围，不承诺日期。进度以 GitHub 上的 issue 和 milestone 为准。",
    "rm.now": "当前",
    "rm.p0": "准备",
    "rm.p0d": "调研现有工具，逐个核实各 harness 的 hooks，用真实会话测试提炼效果，搭好 Go 工程骨架和 CI。",
    "rm.v01": "单人可用",
    "rm.v01d": "个人 Project 与绑定，agent、key 和授权，带版本的记忆，混合检索，MCP，Claude Code 的注入与提炼 hooks，秘钥扫描，Web 控制台。",
    "rm.v02": "小团队",
    "rm.v02d": "团队与角色，带信任策略的团队 Project，审计日志，注入日志页面，导入导出（JSONL、Mem0、Markdown）。",
    "rm.v03": "可推广",
    "rm.v03d": "统计面板，更多 harness 适配，评测集进入 CI，更省心的团队部署。",
    "rm.v10": "稳定",
    "rm.v10d": "REST 和 MCP 接口冻结，数据库迁移只前滚，MCP OAuth，完整文档。",
    "open.title": "公开构建。",
    "open.desc": "Quipu 以 Apache-2.0 协议开源。读读设计，跟踪路线图，也欢迎在 issue 里讲讲你被记忆系统坑过的经历。",
    "open.repo": "github.com/evilgaoshu/quipu",
    "open.issues": "Issues",
    "open.roadmap": "路线图",
    "footer.license": "以 <a href=\"https://github.com/evilgaoshu/quipu/blob/main/LICENSE\">Apache-2.0</a> 协议发布。",
    "docs.eyebrow": "文档",
    "docs.title": "文档",
    "docs.lede": "用户文档暂时放在代码仓库里：",
    "docs.quickstart": "快速开始（英文）：安装、初始化、接入 Claude Code",
    "docs.harness": "Harness 接入（英文）：Claude Code、Codex CLI、Gemini CLI、Antigravity、Cursor、其他 MCP 客户端与排障",
    "docs.config": "配置参考（英文）：全部配置项与环境变量",
    "docs.deploy": "团队部署（英文）：Docker、Compose、反向代理",
    "docs.api": "REST API 参考（中文）",
    "docs.design": "设计文档（中文）：概念、权限模型、记忆模型、架构",
    "docs.roadmap": "项目规划（中文）：各阶段范围与验收标准",
    "docs.readme": "README（英文）",
    "docs.back": "← 返回首页",
    "nf.404title": "这根绳上没有这个结。",
    "nf.404desc": "你要找的页面不存在。",
    "nf.home": "返回首页"
  };
  var EN = {
    "meta.title": document.title,
    "meta.desc": (document.querySelector('meta[name="description"]') || {}).content || "",
    "docs.metaTitle": "Docs — Quipu",
    "copy": "Copy",
    "copied": "Copied"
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
  var lang = root.getAttribute("data-lang") === "zh" ? "zh" : "en";
  function t(k) { var d = lang === "zh" ? ZH : EN; return k in d ? d[k] : (EN[k] || k); }

  function applyLang() {
    root.setAttribute("lang", lang === "zh" ? "zh-CN" : "en");
    root.setAttribute("data-lang", lang);
    nodes.forEach(function (el) { el.innerHTML = t(el.getAttribute("data-i18n")); });
    document.querySelectorAll("[data-i18n-aria]").forEach(function (el) {
      el.setAttribute("aria-label", t(el.getAttribute("data-i18n-aria")));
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

  // ---------------------------------------------------------------- copy
  document.querySelectorAll("[data-copy]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      var text = btn.getAttribute("data-copy");
      var done = function () {
        btn.textContent = t("copied");
        setTimeout(function () { btn.textContent = t("copy"); }, 1600);
      };
      if (navigator.clipboard && navigator.clipboard.writeText) navigator.clipboard.writeText(text).then(done, function () {});
    });
  });

  // --------------------------------------------------------------- quipu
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
    var CORDS = [
      { tag: "build", color: "ochre", x: 88, dx: -6, end: 372 },
      { tag: "db", color: "indigo", x: 184, dx: 4, end: 384 },
      { tag: "style", color: "red", x: 280, dx: -3, end: 360 },
      { tag: "api", color: "green", x: 376, dx: 5, end: 378 },
      { tag: "security", color: "brown", x: 472, dx: -4, end: 366 }
    ];
    var L = {
      en: { source: "source", excerpt: "excerpt", version: "version", inject: "injection", of: "of", prev: "Previous memory", next: "Next memory",
        pinned: "Always injected at session start (when in scope)", auto: "Injected when relevant to the prompt", manual: "Never auto-injected — reachable via memory_search",
        pending: "pending review", group: "Example quipu: project quipu with five tag cords; each knot is a memory" },
      zh: { source: "来源", excerpt: "摘录", version: "版本", inject: "注入", of: "/", prev: "上一条记忆", next: "下一条记忆",
        pinned: "会话开始时必定注入（scope 匹配时）", auto: "与提问相关时按需注入", manual: "从不自动注入，只能通过 memory_search 检索",
        pending: "待审核", group: "示例奇普：project quipu，五根标签分支绳，每个绳结是一条记忆" }
    };
    var M = [
      { c: 0, y: 128, kind: "procedure", mode: "pinned", trust: "human",
        en: "Run builds, tests and benchmarks on the remote build host, never on the laptop.",
        zh: "编译、测试和基准测试一律在远程构建机上跑，不在本机执行。",
        src: { en: "you · web console", zh: "你 · Web 控制台" },
        ex: null,
        ver: { en: "v2 · edited by you · 2026-11-12", zh: "v2 · 由你编辑 · 2026-11-12" } },
      { c: 0, y: 252, kind: "fact", mode: "auto", trust: "agent", turns: 4,
        en: "CGO_ENABLED=0 must keep compiling; the SQLite driver is pure Go.",
        zh: "必须保证 CGO_ENABLED=0 能编译；SQLite 驱动是纯 Go 实现。",
        src: { en: "claude-code@laptop · quipu@main · session 01JF8Q3M…", zh: "claude-code@laptop · quipu@main · 会话 01JF8Q3M…" },
        ex: { en: "“…switch to modernc.org/sqlite so the binary builds without cgo…”", zh: "“……换成 modernc.org/sqlite，这样不开 cgo 也能编译……”" },
        ver: { en: "v1 · extracted at SessionEnd · 2026-11-28", zh: "v1 · SessionEnd 时提炼 · 2026-11-28" } },
      { c: 1, y: 162, kind: "decision", mode: "auto", trust: "human", turns: 3,
        en: "Migrations are append-only: never edit one that is already on main — add a new one.",
        zh: "迁移只增不改：已合入 main 的迁移不得修改，只能新增。",
        src: { en: "codex@ci · quipu@feat/store · session 01JF2KX9…", zh: "codex@ci · quipu@feat/store · 会话 01JF2KX9…" },
        ex: { en: "“…0003 was edited after merge and broke existing databases…”", zh: "“……0003 在合入后被改过，导致已有数据库无法升级……”" },
        ver: { en: "v3 · restored from v1 by you after an agent rewrite · 2026-11-20", zh: "v3 · agent 改写后，由你恢复为 v1 · 2026-11-20" } },
      { c: 1, y: 300, kind: "procedure", mode: "manual", trust: "agent",
        en: "To rebuild the vector index from SQLite, run quipu reindex.",
        zh: "从 SQLite 重建向量索引：运行 quipu reindex。",
        src: { en: "claude-code@laptop · quipu@main · session 01JF6T0A…", zh: "claude-code@laptop · quipu@main · 会话 01JF6T0A…" },
        ex: { en: "“…the index is derived data; reindex rebuilds it from the database…”", zh: "“……索引是派生数据，reindex 会从数据库重建……”" },
        ver: { en: "v1 · 2026-11-26", zh: "v1 · 2026-11-26" } },
      { c: 2, y: 116, kind: "preference", mode: "pinned", trust: "human",
        en: "Commit messages follow Conventional Commits.",
        zh: "提交信息遵循 Conventional Commits。",
        src: { en: "you · web console", zh: "你 · Web 控制台" },
        ex: null,
        ver: { en: "v1 · 2026-11-24", zh: "v1 · 2026-11-24" } },
      { c: 2, y: 222, kind: "preference", mode: "auto", trust: "agent", turns: 5,
        en: "Prefer table-driven tests in Go packages.",
        zh: "Go 包里优先写表驱动测试。",
        src: { en: "claude-code@laptop · quipu@feat/search · session 01JF7B2C…", zh: "claude-code@laptop · quipu@feat/search · 会话 01JF7B2C…" },
        ex: { en: "“…can you rewrite these as a table of cases like the others?”", zh: "“……能不能像其他测试那样改成用例表？”" },
        ver: { en: "v2 · merged with a near-duplicate · 2026-11-27", zh: "v2 · 与一条近似重复的记忆合并 · 2026-11-27" } },
      { c: 3, y: 186, kind: "fact", mode: "auto", trust: "human", turns: 3,
        en: "REST lives under /v1; MCP is served at /mcp by the same process.",
        zh: "REST 在 /v1 下；MCP 由同一进程在 /mcp 提供。",
        src: { en: "claude-code@laptop · quipu@main · session 01JF5M7R…", zh: "claude-code@laptop · quipu@main · 会话 01JF5M7R…" },
        ex: { en: "“…mount the MCP handler next to the REST mux…”", zh: "“……把 MCP handler 和 REST 路由挂在一起……”" },
        ver: { en: "v1 · approved in review by you · 2026-11-25", zh: "v1 · 经你审核通过 · 2026-11-25" } },
      { c: 3, y: 292, kind: "note", mode: "manual", trust: "agent",
        en: "Gemini embeddings default to 768 dimensions via outputDimensionality.",
        zh: "Gemini embedding 通过 outputDimensionality 默认取 768 维。",
        src: { en: "codex@ci · quipu@feat/provider · session 01JF4H1D…", zh: "codex@ci · quipu@feat/provider · 会话 01JF4H1D…" },
        ex: { en: "“…set outputDimensionality so stored vectors stay 768-d…”", zh: "“……设置 outputDimensionality，保证存下来的向量是 768 维……”" },
        ver: { en: "v1 · 2026-11-23", zh: "v1 · 2026-11-23" } },
      { c: 4, y: 140, kind: "decision", mode: "pinned", trust: "human",
        en: "Never commit secrets: keys come only from environment variables, because the repository is public.",
        zh: "绝不提交秘钥：key 只从环境变量读取，因为仓库是公开的。",
        src: { en: "you · web console", zh: "你 · Web 控制台" },
        ex: null,
        ver: { en: "v1 · 2026-11-28", zh: "v1 · 2026-11-28" } },
      { c: 4, y: 262, kind: "fact", mode: "auto", trust: "human", turns: 4, pending: true,
        en: "Provider API keys are encrypted at rest with the instance master key.",
        zh: "Provider 的 API Key 用实例主密钥加密存储。",
        src: { en: "claude-code@laptop · quipu@main · session 01JF9C4E…", zh: "claude-code@laptop · quipu@main · 会话 01JF9C4E…" },
        ex: { en: "“…never store the provider key in plain text…”", zh: "“……provider 的 key 绝不能明文存储……”" },
        ver: { en: "v1 live · v2 proposed by codex@ci — held for review because v1 is human-approved", zh: "v1 生效中 · codex@ci 提出 v2，因 v1 已经人工确认而进入审核" } }
    ];

    var NS = "http://www.w3.org/2000/svg";
    function mainY(x) { var tt = (x - 20) / 520; return 52 + 80 * tt * (1 - tt); }
    function cordX(cd, y) {
      var ya = mainY(cd.x), tt = Math.max(0, Math.min(1, (y - ya) / (cd.end - ya)));
      return cd.x + cd.dx * (3 * tt * tt - 2 * tt * tt * tt);
    }
    function knotShape(m, x, y) {
      if (m.mode === "pinned") {
        return '<path class="k-eight" d="M' + x + " " + (y - 9) + "c6.5 0 6.5 9 0 9s-6.5 9 0 9 6.5-9 0-9-6.5-9 0-9z\"/>";
      }
      if (m.mode === "auto") {
        var n = m.turns || 3, s = "";
        for (var i = 0; i < n; i++) {
          var yy = (y + (i - (n - 1) / 2) * 3.7).toFixed(1);
          s += '<ellipse class="k-body" cx="' + x + '" cy="' + yy + '" rx="5.6" ry="2.2" transform="rotate(-12 ' + x + " " + yy + ')"/>';
        }
        return s;
      }
      return '<ellipse class="k-body" cx="' + x + '" cy="' + y + '" rx="5.8" ry="4.8"/>' +
        '<path d="M' + (x - 3.2) + " " + (y - 1) + "q3.2-3 6.4 0\" fill=\"none\" stroke=\"var(--twist)\" stroke-width=\"1.3\"/>";
    }

    var svg = '<svg viewBox="0 0 560 430" role="group" aria-label="">';
    svg += '<text class="q-proj" x="20" y="30">project: quipu</text>';
    svg += '<g class="q-pendants">';
    CORDS.forEach(function (cd, ci) {
      var ya = mainY(cd.x), len = cd.end - ya;
      var d = "M" + cd.x + " " + ya.toFixed(1) + "C" + cd.x + " " + (ya + len / 3).toFixed(1) + " " +
        (cd.x + cd.dx) + " " + (ya + 2 * len / 3).toFixed(1) + " " + (cd.x + cd.dx) + " " + cd.end;
      var delay = (0.15 + ci * 0.12).toFixed(2) + "s";
      svg += '<g class="q-pendant q-sway cord-' + cd.color + '" data-c="' + ci + '" style="transform-origin:' + cd.x + "px " + ya.toFixed(1) +
        "px;--sd:" + (-ci * 1.7).toFixed(1) + "s;--d:" + delay + ";--len:" + Math.ceil(len + 4) + '">';
      svg += '<path class="q-cord" d="' + d + '"/><path class="q-twist" d="' + d + '"/>';
      svg += '<text class="q-label" x="' + (cd.x + cd.dx) + '" y="' + (cd.end + 22) + '">' + cd.tag + "</text>";
      M.forEach(function (m, mi) {
        if (m.c !== ci) return;
        var x = cordX(cd, m.y).toFixed(1);
        svg += '<g class="knot cord-' + cd.color + '" data-i="' + mi + '" role="button" tabindex="-1">' +
          '<circle class="k-hit" cx="' + x + '" cy="' + m.y + '" r="15" stroke="none"/>' +
          '<g class="k-shape">' + knotShape(m, x, m.y) + "</g>" +
          '<circle class="k-ring" cx="' + x + '" cy="' + m.y + '" r="13"/></g>';
      });
      svg += "</g>";
    });
    svg += "</g>";
    // main cord over the pendant tops, with hitches, an end knot and a frayed end
    svg += '<path class="q-main" d="M20 52Q280 92 540 52"/><path class="q-main-twist" d="M20 52Q280 92 540 52"/>';
    CORDS.forEach(function (cd) {
      var ya = mainY(cd.x);
      svg += '<ellipse class="q-hitch cord-' + cd.color + '" cx="' + cd.x + '" cy="' + ya.toFixed(1) + '" rx="4.2" ry="6.2"/>';
    });
    svg += '<ellipse cx="17" cy="52" rx="8" ry="6.5" fill="var(--c-main)"/>';
    svg += '<path class="q-fray" d="M540 52l13 7M540 52l11 11M540 52l14 2"/>';
    svg += "</svg>";
    stage.innerHTML = svg;
    var svgEl = stage.querySelector("svg");
    var knots = Array.prototype.slice.call(stage.querySelectorAll(".knot"));
    knots.sort(function (a, b) { return a.getAttribute("data-i") - b.getAttribute("data-i"); });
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
      var chips = '<span class="chip tag tag-' + cd.color + '">#' + cd.tag + "</span>" +
        '<span class="chip">' + m.kind + '</span><span class="chip">' + m.mode + "</span>" +
        '<span class="chip trust-' + m.trust + '">trust: ' + m.trust + "</span>" +
        (m.pending ? '<span class="chip pending">' + esc(l.pending) + "</span>" : "");
      var meta = "<dt>" + l.source + "</dt><dd>" + esc(m.src[lang]) + "</dd>";
      if (m.ex) meta += "<dt>" + l.excerpt + "</dt><dd>" + esc(m.ex[lang]) + "</dd>";
      meta += "<dt>" + l.version + "</dt><dd>" + esc(m.ver[lang]) + "</dd>";
      meta += "<dt>" + l.inject + "</dt><dd>" + esc(l[m.mode]) + "</dd>";
      card.innerHTML = '<p class="memcard-eyebrow">' + t("card.eyebrow") + "</p>" +
        '<div class="memcard-chips">' + chips + "</div>" +
        '<p class="memcard-content">' + esc(m[lang]) + "</p>" +
        '<dl class="memcard-meta">' + meta + "</dl>" +
        '<div class="memcard-nav"><span class="count">' + (sel + 1) + " " + l.of + " " + M.length + "</span>" +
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
      var c = M[sel].c;
      pendants.forEach(function (p) { p.classList.toggle("is-active", +p.getAttribute("data-c") === c); });
      if (opts && opts.dim) stage.classList.add("has-focus");
      if (opts && opts.focus) knots[sel].focus();
      render();
    }

    knots.forEach(function (k) {
      var i = +k.getAttribute("data-i");
      k.addEventListener("mouseenter", function () { select(i, { dim: true }); });
      k.addEventListener("click", function () { select(i, { dim: true }); });
      k.addEventListener("focus", function () { if (sel !== i) select(i, { dim: true }); else stage.classList.add("has-focus"); });
      k.addEventListener("keydown", function (e) {
        var step = { ArrowRight: 1, ArrowDown: 1, ArrowLeft: -1, ArrowUp: -1 }[e.key];
        if (step) { e.preventDefault(); select(sel + step, { focus: true, dim: true }); }
        else if (e.key === "Home") { e.preventDefault(); select(0, { focus: true, dim: true }); }
        else if (e.key === "End") { e.preventDefault(); select(M.length - 1, { focus: true, dim: true }); }
        else if (e.key === "Enter" || e.key === " ") { e.preventDefault(); select(i, { dim: true }); }
      });
    });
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
        render();
      }
    };
  }
})();
