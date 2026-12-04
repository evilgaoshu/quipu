package extract

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	reBacktickSpan = regexp.MustCompile("`([^`\\n]+)`")

	// CLI flags: --flag / --flag=val (can follow CJK or punctuation) and
	// single-dash -flag / -flag=val (preceded by start, whitespace, or opening punct).
	reCLIFlag = regexp.MustCompile(`(?:(?:^|[^A-Za-z0-9_.-])(--[a-zA-Z][a-zA-Z0-9_-]*(?:=[^\s,;)'"\]。，；：]+)?)|(?:^|[\s(\[：:,;'"])(-[a-zA-Z][a-zA-Z0-9_-]*(?:=[^\s,;)'"\]。，；：]+)?))`)

	// URLs outside or inside backticks.
	reURL = regexp.MustCompile(`https?://[^\s<>"'` + "`" + `)\],;。，；]+`)

	// Explicit paths starting with /, ./, ../, or ~/.
	reExplicitPath = regexp.MustCompile(`(?:^|[^A-Za-z0-9_./~-])((?:~?/|(?:\.\.?/))[A-Za-z0-9._~/@:+-]*[A-Za-z0-9_~+-])`)

	// File names (with optional relative/absolute directory prefix) carrying a
	// known source, config, or doc extension.
	reFileName = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9_./~-])((?:~?/|(?:\.\.?/))?(?:[A-Za-z0-9._-]+/)*[A-Za-z0-9._-]+\.(?:go|ts|tsx|js|jsx|mjs|cjs|json|toml|ya?ml|md|mdc|sql|sh|bash|zsh|py|rs|rb|java|kt|c|h|cpp|hpp|css|scss|html|xml|env|lock|mod|sum|conf|cfg|ini|service|txt))(?:\b|$|[^A-Za-z0-9_])`)

	// Unified numeric/version scanner (left-to-right priority):
	// 1. Dotted semver (3+ parts, optional v prefix, optional prerelease)
	// 2. v-prefixed 2-part version (e.g. v1.25, v2.0-rc1)
	// 3. v-prefixed integer version (e.g. v20, v2)
	// 4. Number (int, comma-grouped, or decimal) with optional English or Chinese unit
	reVersionOrNum = regexp.MustCompile(
		`(?i)` +
			`\bv?(\d+(?:\.\d+){2,}(?:-[0-9a-zA-Z]+(?:\.[0-9a-zA-Z]+)*)?)\b` +
			`|\bv(\d+\.\d+(?:-[0-9a-zA-Z]+(?:\.[0-9a-zA-Z]+)*)?)\b` +
			`|\bv(\d+)\b` +
			`|(\d{1,3}(?:,\d{3})+(?:\.\d+)?|\d+(?:\.\d+)?)(?:\s*(seconds?|secs?|minutes?|mins?|hours?|hrs?|days?|weeks?|months?|years?|bytes?|kib|mib|gib|tib|kbps|mbps|gbps|bps|kb|mb|gb|tb|khz|mhz|ghz|hz|ms|us|µs|ns|px|rem|em|vh|vw|rps|qps|fps|%|s|m|h|d|b|k|毫秒|微秒|纳秒|秒|分钟|小时|天|周|个月|月|年|字节))?`,
	)

	// English negations on prose (after backticks and CLI flags are masked).
	// Multi-word forms come first so "do not" / "no longer" count as 1, and
	// "not only" is skipped by matching it explicitly as a non-negating group.
	reEnNegation = regexp.MustCompile(
		`(?i)\b(` +
			`not\s+only` +
			`|(?:do|does|did|should|must|can|will|would|could|may|might|is|are|was|were|have|has|had|need)\s+not` +
			`|cannot` +
			`|no\s+longer` +
			`|(?:don|doesn|didn|shouldn|mustn|can|won|wouldn|couldn|isn|aren|wasn|weren|haven|hasn|hadn|needn|ain)['’]t` +
			`|never|not|no|none|neither|nor|avoid|forbid|forbidden|prohibit|prohibited|disallow|disallowed|disable|disabled|without|ban|banned` +
			`)\b`,
	)

	// Technical word tokens for tool/runtime/stack matching.
	reWordToken = regexp.MustCompile(`[A-Za-z][A-Za-z0-9]*(?:[.-][A-Za-z0-9]+)*`)
)

// unitAliases normalizes unit spellings to a canonical form so paraphrases
// like "30 秒" vs "30s" or "10 minutes" vs "10min" do not trigger false
// material-change alerts, while "30s" vs "60s" or "30s" vs "30ms" do.
var unitAliases = map[string]string{
	"s": "s", "sec": "s", "secs": "s", "second": "s", "seconds": "s", "秒": "s",
	"ms": "ms", "毫秒": "ms",
	"us": "us", "µs": "us", "微秒": "us",
	"ns": "ns", "纳秒": "ns",
	"m": "min", "min": "min", "mins": "min", "minute": "min", "minutes": "min", "分钟": "min",
	"h": "h", "hr": "h", "hrs": "h", "hour": "h", "hours": "h", "小时": "h",
	"d": "d", "day": "d", "days": "d", "天": "d",
	"week": "w", "weeks": "w", "周": "w",
	"month": "mo", "months": "mo", "月": "mo", "个月": "mo",
	"year": "y", "years": "y", "年": "y",
	"b": "b", "byte": "b", "bytes": "b", "字节": "b",
	"k": "k", "kb": "kb", "mb": "mb", "gb": "gb", "tb": "tb",
	"kib": "kib", "mib": "mib", "gib": "gib", "tib": "tib",
	"px": "px", "em": "em", "rem": "rem", "vh": "vh", "vw": "vw",
	"hz": "hz", "khz": "khz", "mhz": "mhz", "ghz": "ghz",
	"rps": "rps", "qps": "qps", "fps": "fps",
	"bps": "bps", "kbps": "kbps", "mbps": "mbps", "gbps": "gbps",
	"%": "%",
}

// toolAliases maps unambiguous developer tools, runtimes, package managers,
// databases, and infrastructure names to canonical lowercase names. Common
// English words (like "go", "make", "node", "just", "task", "next") are
// intentionally excluded to avoid false positives on prose paraphrases.
var toolAliases = map[string]string{
	// Package managers & runtimes
	"pnpm": "pnpm", "bun": "bun", "npm": "npm", "yarn": "yarn", "deno": "deno",
	"nodejs": "nodejs", "node.js": "nodejs",
	"python": "python", "python2": "python2", "python3": "python3",
	"pip": "pip", "pipx": "pipx", "uv": "uv", "poetry": "poetry", "pipenv": "pipenv",
	"conda": "conda", "mamba": "mamba",
	"golang": "golang", "cargo": "cargo", "rustc": "rustc", "rustup": "rustup",
	"javac": "javac", "maven": "maven", "mvn": "maven", "gradle": "gradle", "gradlew": "gradle",
	"composer": "composer", "bundler": "bundler", "dotnet": "dotnet", "nuget": "nuget",
	"elixir": "elixir", "erlang": "erlang", "zig": "zig", "rust": "rust",
	"nvm": "nvm", "fnm": "fnm", "volta": "volta", "asdf": "asdf", "mise": "mise",
	"pyenv": "pyenv", "rbenv": "rbenv",
	"homebrew": "homebrew", "brew": "homebrew",
	"apt": "apt", "apt-get": "apt", "dnf": "dnf", "yum": "yum", "pacman": "pacman",
	"apk": "apk", "nix": "nix", "nixos": "nixos", "winget": "winget", "choco": "choco", "scoop": "scoop",

	// Build, lint, format, test
	"vite": "vite", "vitest": "vitest", "webpack": "webpack", "esbuild": "esbuild",
	"rollup": "rollup", "parcel": "parcel", "turbopack": "turbopack", "rspack": "rspack",
	"swc": "swc", "babel": "babel", "tsc": "tsc", "tsup": "tsup", "tsx": "tsx",
	"biome": "biome", "eslint": "eslint", "prettier": "prettier", "oxlint": "oxlint",
	"ruff": "ruff", "flake8": "flake8", "pylint": "pylint", "mypy": "mypy", "pyright": "pyright",
	"pytest": "pytest", "unittest": "unittest", "jest": "jest", "mocha": "mocha",
	"playwright": "playwright", "cypress": "cypress", "storybook": "storybook",
	"cmake": "cmake", "ninja": "ninja", "bazel": "bazel",
	"golangci-lint": "golangci-lint", "staticcheck": "staticcheck", "gofmt": "gofmt", "govulncheck": "govulncheck",

	// Databases, search, queues, infra
	"sqlite": "sqlite", "sqlite3": "sqlite",
	"postgres": "postgresql", "postgresql": "postgresql", "psql": "postgresql",
	"mysql": "mysql", "mariadb": "mariadb",
	"redis": "redis", "valkey": "valkey", "memcached": "memcached",
	"mongodb": "mongodb", "mongosh": "mongodb",
	"qdrant": "qdrant", "milvus": "milvus", "weaviate": "weaviate", "pinecone": "pinecone", "pgvector": "pgvector",
	"elasticsearch": "elasticsearch", "opensearch": "opensearch", "clickhouse": "clickhouse", "duckdb": "duckdb",
	"kafka": "kafka", "rabbitmq": "rabbitmq", "nats": "nats", "etcd": "etcd", "consul": "consul",
	"docker": "docker", "podman": "podman", "containerd": "containerd",
	"kubectl": "kubectl", "k8s": "kubernetes", "kubernetes": "kubernetes",
	"helm": "helm", "kustomize": "kustomize",
	"terraform": "terraform", "opentofu": "opentofu", "tofu": "opentofu", "ansible": "ansible", "pulumi": "pulumi",
	"nginx": "nginx", "caddy": "caddy", "traefik": "traefik", "envoy": "envoy", "haproxy": "haproxy",
	"systemd": "systemd", "systemctl": "systemctl", "supervisord": "supervisord", "pm2": "pm2",

	// VCS, shells, CLI utilities
	"git": "git", "jujutsu": "jujutsu", "jj": "jujutsu", "mercurial": "mercurial", "svn": "svn",
	"gh": "gh", "glab": "glab",
	"bash": "bash", "zsh": "zsh", "pwsh": "powershell", "powershell": "powershell",
	"tmux": "tmux", "ssh": "ssh", "rsync": "rsync", "scp": "scp",
	"curl": "curl", "wget": "wget", "httpie": "httpie", "jq": "jq", "yq": "yq",
	"ripgrep": "ripgrep", "rg": "ripgrep", "fzf": "fzf",

	// Frameworks, protocols, formats, platforms
	"react": "react", "vue": "vue", "svelte": "svelte", "angular": "angular",
	"nextjs": "nextjs", "next.js": "nextjs", "nuxt": "nuxt", "astro": "astro", "remix": "remix",
	"tailwind": "tailwind", "tailwindcss": "tailwind",
	"prisma": "prisma", "drizzle": "drizzle", "gorm": "gorm", "sqlc": "sqlc",
	"graphql": "graphql", "grpc": "grpc", "protobuf": "protobuf", "openapi": "openapi", "swagger": "swagger",
	"oauth": "oauth", "oidc": "oidc", "jwt": "jwt", "totp": "totp", "mtls": "mtls",
	"websocket": "websocket", "sse": "sse", "stdio": "stdio",
	"json": "json", "yaml": "yaml", "yml": "yaml", "toml": "toml", "xml": "xml", "csv": "csv", "parquet": "parquet",
	"typescript": "typescript", "javascript": "javascript",
	"claude": "claude", "codex": "codex", "gemini": "gemini", "openai": "openai", "anthropic": "anthropic",
	"ollama": "ollama", "vllm": "vllm", "litellm": "litellm",
	"vscode": "vscode", "neovim": "neovim", "nvim": "neovim", "vim": "vim", "emacs": "emacs",
	"github": "github", "gitlab": "gitlab", "bitbucket": "bitbucket",
	"vercel": "vercel", "netlify": "netlify", "cloudflare": "cloudflare",
	"aws": "aws", "gcp": "gcp", "azure": "azure",
	"supabase": "supabase", "neon": "neon", "turso": "turso", "upstash": "upstash",
	"sentry": "sentry", "datadog": "datadog", "grafana": "grafana", "prometheus": "prometheus",
	"opentelemetry": "opentelemetry", "otel": "opentelemetry",
	"linux": "linux", "macos": "macos", "darwin": "darwin", "windows": "windows", "wsl": "wsl",
	"ubuntu": "ubuntu", "debian": "debian", "alpine": "alpine",
}

// zhMultiNegations lists multi-character Chinese negation words matched first
// (longest-first) so a single phrase like "不要" or "禁止" counts once.
var zhMultiNegations = []string{
	"不可以", "不应该", "不允许", "不建议", "不要用",
	"禁止", "严禁", "禁用", "切勿", "请勿", "切忌", "避免",
	"不要", "不能", "不可", "不得", "不用", "不必", "不应", "不再", "不会", "不是",
	"无需", "无须",
}

// zhNonNegatingBu lists common Chinese words starting with "不" that are
// conjunctions or adjectives rather than rule-negating imperatives.
var zhNonNegatingBu = []string{
	"不仅", "不只", "不过", "不管", "不论", "不断", "不同", "不如", "不然",
	"不错", "不少", "不时", "不久", "不免", "不乏", "不料", "不愧", "不惜", "不妨", "不难", "不失",
}

// zhBiePrevNonNegating lists runes before "别" that form non-negating nouns
// or verbs (e.g. 特别, 区别, 级别, 分别, 类别, 识别, 个别, 告别).
const zhBiePrevNonNegating = "特区级分类识告个性差辨鉴判派组版国省市县科门离道作送惜永久阔临话辞挥拜有无千"

// zhBieNextNonNegating lists runes after "别" that form non-negating pronouns
// or nouns (e.g. 别人, 别的, 别处, 别名, 别样).
const zhBieNextNonNegating = "人的处家样名称号字墅针致开出具裁"

type materialTokens struct {
	plain     string
	backticks map[string]struct{}
	flags     map[string]struct{}
	numbers   map[string]struct{}
	paths     map[string]struct{}
	urls      map[string]struct{}
	tools     map[string]struct{}
	negations int
}

// hasMaterialChange reports whether two near-duplicate memories differ in any
// material token: numbers/units, versions, backtick spans, CLI flags,
// negation polarity, explicit paths/URLs, or developer tool names.
func hasMaterialChange(oldText, newText string) bool {
	a := extractMaterialTokens(oldText)
	b := extractMaterialTokens(newText)
	if a.negations != b.negations {
		return true
	}
	if !stringSetsEqual(a.numbers, b.numbers) {
		return true
	}
	if !stringSetsEqual(a.flags, b.flags) {
		return true
	}
	if !stringSetsEqual(a.tools, b.tools) {
		return true
	}
	if !stringSetsEqual(a.urls, b.urls) {
		return true
	}
	if !stringSetsEqual(a.paths, b.paths) {
		return true
	}
	if backtickDiffers(a, b) || backtickDiffers(b, a) {
		return true
	}
	return false
}

func extractMaterialTokens(s string) materialTokens {
	bt := map[string]struct{}{}
	for _, m := range reBacktickSpan.FindAllStringSubmatch(s, -1) {
		if norm := collapseSpaces(m[1]); norm != "" {
			bt[norm] = struct{}{}
		}
	}

	// Plain text replaces backticks with spaces so tokens inside or outside
	// backticks are extracted consistently for numbers, flags, paths, tools.
	plain := collapseSpaces(strings.ReplaceAll(s, "`", " "))

	flags := map[string]struct{}{}
	for _, m := range reCLIFlag.FindAllStringSubmatch(plain, -1) {
		raw := m[1]
		if raw == "" {
			raw = m[2]
		}
		if f := trimTrailingPunct(raw); f != "" {
			flags[f] = struct{}{}
		}
	}

	urls := map[string]struct{}{}
	for _, u := range reURL.FindAllString(plain, -1) {
		u = strings.TrimRight(u, ".,;:!?")
		u = strings.TrimRight(u, "/")
		if u != "" {
			urls[u] = struct{}{}
		}
	}

	// Strip URLs before scanning paths/numbers so URL host/path/port pieces are
	// not double-counted inconsistently with bare paths.
	noURL := reURL.ReplaceAllString(plain, " ")

	paths := map[string]struct{}{}
	for _, m := range reExplicitPath.FindAllStringSubmatch(noURL, -1) {
		if p := strings.TrimRight(trimTrailingPunct(m[1]), "/"); p != "" {
			paths[p] = struct{}{}
		}
	}
	for _, m := range reFileName.FindAllStringSubmatch(noURL, -1) {
		if p := trimTrailingPunct(m[1]); p != "" {
			paths[p] = struct{}{}
		}
	}

	numbers := extractNumbersAndVersions(plain)
	tools := extractTools(noURL)

	// For negation detection, mask backtick spans and CLI flags so identifiers
	// like `--no-verify` or `is_not_null` do not skew prose polarity.
	prose := reBacktickSpan.ReplaceAllString(s, " ")
	prose = reCLIFlag.ReplaceAllString(prose, " ")
	neg := countNegations(prose)

	return materialTokens{
		plain:     plain,
		backticks: bt,
		flags:     flags,
		numbers:   numbers,
		paths:     paths,
		urls:      urls,
		tools:     tools,
		negations: neg,
	}
}

func extractNumbersAndVersions(plain string) map[string]struct{} {
	out := map[string]struct{}{}
	matches := reVersionOrNum.FindAllStringSubmatchIndex(plain, -1)
	for _, idx := range matches {
		// Group 1: dotted semver (3+ parts)
		if idx[2] >= 0 {
			out[strings.ToLower(plain[idx[2]:idx[3]])] = struct{}{}
			continue
		}
		// Group 2: v-prefixed 2-part version
		if idx[4] >= 0 {
			out[strings.ToLower(plain[idx[4]:idx[5]])] = struct{}{}
			continue
		}
		// Group 3: v-prefixed integer version
		if idx[6] >= 0 {
			out[plain[idx[6]:idx[7]]] = struct{}{}
			continue
		}
		// Group 4: number, Group 5: optional unit
		if idx[8] >= 0 {
			num := normalizeNum(plain[idx[8]:idx[9]])
			unit := ""
			if idx[10] >= 0 {
				rawUnit := plain[idx[10]:idx[11]]
				// For ASCII units, require a word boundary after the unit so
				// "2 spaces" does not consume the "s" of "spaces".
				end := idx[11]
				if isASCIIWord(rawUnit) && end < len(plain) && isASCIIAlnum(plain[end]) {
					rawUnit = ""
				}
				if rawUnit != "" {
					if norm, ok := unitAliases[strings.ToLower(rawUnit)]; ok {
						unit = norm
					}
				}
			}
			out[num+unit] = struct{}{}
		}
	}
	return out
}

func extractTools(s string) map[string]struct{} {
	out := map[string]struct{}{}
	for _, raw := range reWordToken.FindAllString(s, -1) {
		low := strings.ToLower(raw)
		if canon, ok := toolAliases[low]; ok {
			out[canon] = struct{}{}
			continue
		}
		// Also check hyphen-split parts when the full token is not an alias
		// (e.g. "pnpm-lock" or "docker-compose" still carries "pnpm"/"docker").
		if strings.ContainsAny(low, "-.") {
			for _, part := range strings.FieldsFunc(low, func(r rune) bool { return r == '-' || r == '.' }) {
				if canon, ok := toolAliases[part]; ok {
					out[canon] = struct{}{}
				}
			}
		}
	}
	return out
}

func countNegations(prose string) int {
	n := 0
	for _, m := range reEnNegation.FindAllStringSubmatch(prose, -1) {
		tok := strings.ToLower(collapseSpaces(m[1]))
		if tok == "not only" {
			continue
		}
		n++
	}
	n += countZhNegations(prose)
	return n
}

func countZhNegations(s string) int {
	n := 0
	for i := 0; i < len(s); {
		rest := s[i:]
		matched := 0
		for _, w := range zhMultiNegations {
			if strings.HasPrefix(rest, w) {
				matched = len(w)
				break
			}
		}
		if matched > 0 {
			n++
			i += matched
			continue
		}
		skip := 0
		for _, w := range zhNonNegatingBu {
			if strings.HasPrefix(rest, w) {
				skip = len(w)
				break
			}
		}
		if skip > 0 {
			i += skip
			continue
		}
		r, size := utf8.DecodeRuneInString(rest)
		switch r {
		case '不', '勿':
			n++
		case '别':
			prev, _ := utf8.DecodeLastRuneInString(s[:i])
			next, _ := utf8.DecodeRuneInString(s[i+size:])
			if !strings.ContainsRune(zhBiePrevNonNegating, prev) && !strings.ContainsRune(zhBieNextNonNegating, next) {
				n++
			}
		}
		i += size
	}
	return n
}

// backtickDiffers reports whether a has any backtick span that is neither in
// b.backticks nor present as a standalone span in b.plain. This avoids false
// positives when one version simply adds/removes backticks around the same
// literal token, while still catching any changed command/code/path.
func backtickDiffers(a, b materialTokens) bool {
	for span := range a.backticks {
		if _, ok := b.backticks[span]; ok {
			continue
		}
		if !containsStandaloneSpan(b.plain, span) {
			return true
		}
	}
	return false
}

func containsStandaloneSpan(plain, span string) bool {
	if span == "" || len(span) > len(plain) {
		return false
	}
	first, _ := utf8.DecodeRuneInString(span)
	last, _ := utf8.DecodeLastRuneInString(span)
	needLeft := isIdentRune(first) || first == '-'
	needRight := isIdentRune(last)

	offset := 0
	for offset <= len(plain)-len(span) {
		idx := strings.Index(plain[offset:], span)
		if idx < 0 {
			return false
		}
		pos := offset + idx
		end := pos + len(span)
		leftOK := true
		if needLeft && pos > 0 {
			prev, _ := utf8.DecodeLastRuneInString(plain[:pos])
			if isIdentRune(prev) || (first == '-' && prev == '-') {
				leftOK = false
			}
		}
		rightOK := true
		if needRight && end < len(plain) {
			next, _ := utf8.DecodeRuneInString(plain[end:])
			if isIdentRune(next) {
				rightOK = false
			}
		}
		if leftOK && rightOK {
			return true
		}
		offset = pos + 1
	}
	return false
}

func stringSetsEqual(a, b map[string]struct{}) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if _, ok := b[k]; !ok {
			return false
		}
	}
	return true
}

func collapseSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func normalizeNum(num string) string {
	num = strings.ReplaceAll(num, ",", "")
	if !strings.Contains(num, ".") {
		trimmed := strings.TrimLeft(num, "0")
		if trimmed == "" {
			return "0"
		}
		return trimmed
	}
	return num
}

func trimTrailingPunct(s string) string {
	return strings.TrimRight(s, ".,;:!?)]}。，；：！？")
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isASCIIAlnum(b byte) bool {
	return isASCIILetter(b) || (b >= '0' && b <= '9')
}

func isASCIIWord(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isASCIILetter(s[i]) {
			return false
		}
	}
	return true
}

func isIdentRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}
