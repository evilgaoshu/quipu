package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/evilgaoshu/quipu/internal/buildinfo"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/hook"
	"github.com/evilgaoshu/quipu/internal/service"
)

func init() { addCommand(newReportCmd) }

func newReportCmd(g *globalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "report",
		Short: "Generate read-only operational and dogfood reports (Experimental)",
		Long: `Experimental (may change in 1.x).

Generate read-only reports over the Quipu REST API (using the active
` + "`quipu login`" + ` profile, client.toml, or QUIPU_URL / QUIPU_API_KEY).`,
	}
	cmd.AddCommand(newReportUsageCmd(g))
	return cmd
}

type reportUsageFlags struct {
	since    string
	projects []string
	format   string
	server   string
	profile  string
	apiKey   string
}

func newReportUsageCmd(g *globalFlags) *cobra.Command {
	var f reportUsageFlags
	cmd := &cobra.Command{
		Use:   "usage",
		Short: "Generate a dogfood usage and capture-health report (Experimental)",
		Long: `Experimental (may change in 1.x).

Fetch read-only capture, extraction, memory quality, and injection statistics
from GET /v1/stats/report over REST (works from a developer machine without
local database access) and render either Markdown (ready to append to
docs/research/dogfood.md) or JSON.

To avoid leaking private memory text into public repositories, memory content
is never printed in full; top injected memories show only their ID and a
truncated preview (at most 40 runes).`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runReportUsage(cmd.Context(), g, cmd.OutOrStdout(), cmd.ErrOrStderr(), f)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.since, "since", "7d", "time window start: relative duration (e.g. 7d, 24h), YYYY-MM-DD, or RFC3339")
	fl.StringSliceVar(&f.projects, "project", nil, "project ID or name to filter by (repeatable or comma-separated)")
	fl.StringVar(&f.format, "format", "markdown", "output format: markdown | json")
	fl.StringVar(&f.server, "server", "", "Quipu server URL (overrides profile and QUIPU_URL)")
	fl.StringVar(&f.profile, "profile", "", "client.toml profile to use (overrides QUIPU_PROFILE)")
	fl.StringVar(&f.apiKey, "api-key", "", "API key (prefer `quipu login` or QUIPU_API_KEY)")
	return cmd
}

type reportClient struct {
	baseURL    string
	apiKey     string
	profile    string
	home       string
	httpClient *http.Client
}

func buildReportClient(g *globalFlags, f reportUsageFlags, getenv func(string) string) (*reportClient, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	wrappedEnv := getenv
	if prof := strings.TrimSpace(f.profile); prof != "" {
		wrappedEnv = func(k string) string {
			if k == hook.ProfileEnv {
				return prof
			}
			return getenv(k)
		}
	}
	home := hook.ResolveHome(g.home, wrappedEnv)
	st, err := hook.LoadSettings(home, wrappedEnv)
	if err != nil {
		return nil, err
	}
	if st.Key == "" {
		if cc, cerr := hook.LoadClientConfig(home); cerr == nil {
			_, prof, _ := cc.ActiveProfile(wrappedEnv)
			keys := cc.Keys
			if prof != nil {
				keys = prof.Keys
			}
			st.Key = firstHarnessKey(keys)
		}
	}
	if u := strings.TrimSpace(f.server); u != "" {
		st.URL = strings.TrimRight(u, "/")
	}
	if k := strings.TrimSpace(f.apiKey); k != "" {
		st.Key = k
	}
	if st.Key == "" {
		return nil, errors.New("no API key configured: run `quipu login <server-url>` or set QUIPU_API_KEY")
	}
	return &reportClient{
		baseURL:    st.URL,
		apiKey:     st.Key,
		profile:    st.Profile,
		home:       home,
		httpClient: &http.Client{Timeout: 20 * time.Second},
	}, nil
}

func (c *reportClient) getJSON(ctx context.Context, reqPath string, out any) error {
	base := strings.TrimRight(strings.TrimSpace(c.baseURL), "/")
	if base == "" {
		return errors.New("no server URL configured")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+reqPath, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "quipu-cli/"+buildinfo.Get().Version)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		extra := ""
		if c.home != "" {
			if he := analyzeHookErrors(filepath.Join(c.home, hook.LogFile), time.Now().Add(-7*24*time.Hour)); he.Unreachable > 0 {
				extra = fmt.Sprintf(" (%d recent hook connection error(s) in %s)", he.Unreachable, filepath.Join(c.home, hook.LogFile))
			}
		}
		return fmt.Errorf("cannot reach Quipu server at %s — hooks cannot reach the server either (hooks fail open silently)%s; start the server with `quipu service install` or `quipu serve`, then check `quipu doctor`: %w",
			base, extra, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error struct {
				Code, Message string
			} `json:"error"`
		}
		_ = json.Unmarshal(body, &e)
		msg := e.Error.Message
		if msg == "" {
			msg = strings.TrimSpace(string(body))
		}
		err := fmt.Errorf("GET %s: %s: %s", reqPath, resp.Status, domain.TruncateRunes(msg, 300))
		if resp.StatusCode == http.StatusUnauthorized && c.profile != "" {
			err = fmt.Errorf("%w (profile %q: run `quipu login %s --profile %s` again)", err, c.profile, base, c.profile)
		}
		return err
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("decode %s: %w", reqPath, err)
	}
	return nil
}

func (c *reportClient) resolveProjectIDs(ctx context.Context, refs []string) ([]string, error) {
	var cleaned []string
	for _, r := range refs {
		if s := strings.TrimSpace(r); s != "" {
			cleaned = append(cleaned, s)
		}
	}
	if len(cleaned) == 0 {
		return nil, nil
	}
	var resp struct {
		Items []struct {
			Project struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"project"`
		} `json:"items"`
	}
	if err := c.getJSON(ctx, "/v1/projects", &resp); err != nil {
		return nil, err
	}
	byID := map[string]string{}
	byName := map[string][]string{}
	for _, it := range resp.Items {
		byID[it.Project.ID] = it.Project.ID
		key := strings.ToLower(strings.TrimSpace(it.Project.Name))
		byName[key] = append(byName[key], it.Project.ID)
	}
	var out []string
	seen := map[string]bool{}
	for _, ref := range cleaned {
		id := ""
		if _, ok := byID[ref]; ok {
			id = ref
		} else if matches := byName[strings.ToLower(ref)]; len(matches) == 1 {
			id = matches[0]
		} else if len(matches) > 1 {
			return nil, fmt.Errorf("project name %q is ambiguous (%d matches); pass the project ID instead", ref, len(matches))
		} else {
			return nil, fmt.Errorf("project %q not found", ref)
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, nil
}

func runReportUsage(ctx context.Context, g *globalFlags, out, errOut io.Writer, f reportUsageFlags) error {
	format := strings.ToLower(strings.TrimSpace(f.format))
	if format == "" {
		format = "markdown"
	}
	if format != "markdown" && format != "json" {
		return fmt.Errorf("invalid --format %q: want markdown or json", f.format)
	}
	since := strings.TrimSpace(f.since)
	if since == "" {
		since = "7d"
	}
	sinceTime, err := service.ParseSince(since, time.Now())
	if err != nil {
		return err
	}

	client, err := buildReportClient(g, f, os.Getenv)
	if err != nil {
		return err
	}
	projectIDs, err := client.resolveProjectIDs(ctx, f.projects)
	if err != nil {
		return err
	}

	q := url.Values{}
	q.Set("since", since)
	for _, pid := range projectIDs {
		q.Add("project_id", pid)
	}
	var rep service.UsageReport
	if err := client.getJSON(ctx, "/v1/stats/report?"+q.Encode(), &rep); err != nil {
		return err
	}

	hookErrs := analyzeHookErrors(filepath.Join(client.home, hook.LogFile), sinceTime)
	if format == "json" {
		if hookErrs.Unreachable > 0 && errOut != nil {
			fmt.Fprintf(errOut, "warning: hooks could not reach the server %d time(s) since %s (hooks failed open; last: %s). Run `quipu doctor` or `quipu service install`.\n",
				hookErrs.Unreachable, sinceTime.UTC().Format(time.RFC3339), hookErrs.LastUnreachable)
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(&rep)
	}
	_, err = io.WriteString(out, formatUsageReportMarkdown(&rep, hookErrs))
	return err
}

func formatUsageReportMarkdown(rep *service.UsageReport, hookErrs hookErrorSummary) string {
	var b strings.Builder
	sinceDate := rep.Window.Since.UTC().Format(time.DateOnly)
	untilDate := rep.Window.Until.UTC().Format(time.DateOnly)
	fmt.Fprintf(&b, "## 周报 %s ~ %s\n\n", sinceDate, untilDate)

	projNames := make([]string, 0, len(rep.Projects))
	for _, p := range rep.Projects {
		projNames = append(projNames, fmt.Sprintf("%s (`%s`)", p.Name, p.ID))
	}
	scopeLabel := "全部可读项目（0 个）"
	if len(projNames) > 0 {
		scopeLabel = strings.Join(projNames, "、")
	}
	fmt.Fprintf(&b, "- 统计区间：`%s` ~ `%s`（%d 天）\n", rep.Window.Since.UTC().Format(time.RFC3339), rep.Window.Until.UTC().Format(time.RFC3339), rep.Window.Days)
	fmt.Fprintf(&b, "- 项目范围：%s\n", scopeLabel)
	fmt.Fprintf(&b, "- 生成时间：`%s`\n\n", rep.GeneratedAt.UTC().Format(time.RFC3339))

	// Prominent warnings at the top.
	if hookErrs.Unreachable > 0 {
		fmt.Fprintf(&b, "> **警告（hook 连不上服务端）**：本机 `hook.log` 在统计区间内记录了 **%d** 次无法连接服务端的错误（hook 已 fail-open 静默跳过，期间会话不会被采集或注入；最近一次：`%s`）。请确认后台服务正在运行（`quipu service install` / `quipu doctor`）。\n\n",
			hookErrs.Unreachable, escapeMDCell(domain.TruncateRunes(hookErrs.LastUnreachable, 200)))
	}
	if rep.Extraction.SkippedNoLLM > 0 {
		fmt.Fprintf(&b, "> **警告（未配置 LLM）**：本期有 **%d** 次提炼因未配置 LLM 而被跳过（`no LLM provider configured`）。若不想配置平台 LLM，请切换客户端提炼（`capture.extractor = \"client\"` 或 `\"auto\"`）；否则请在 Web 设置或 `config.toml` 中配置 `[llm]`。\n\n",
			rep.Extraction.SkippedNoLLM)
	}
	if len(rep.Capture.Health.Alerts) > 0 {
		b.WriteString("> **采集健康告警**：\n")
		for _, al := range rep.Capture.Health.Alerts {
			fmt.Fprintf(&b, "> - `[%s]` %s\n", al.Code, al.Message)
		}
		b.WriteString("\n")
	}

	// 1. Capture
	b.WriteString("### 1. 采集与健康检查\n\n")
	lastRep := "无"
	if rep.Capture.LastReportedAt != nil {
		lastRep = "`" + rep.Capture.LastReportedAt.UTC().Format(time.RFC3339) + "`"
	}
	fmt.Fprintf(&b, "- 会话数：**%d**，片段数：**%d**，最后一次上报：%s\n", rep.Capture.Sessions, rep.Capture.Fragments, lastRep)
	if len(rep.Capture.ByHarness) == 0 {
		b.WriteString("- 本期无会话上报。\n\n")
	} else {
		healthByHarness := map[string]struct {
			parseRate string
			skipped   string
		}{}
		for _, hh := range rep.Capture.Health.Harnesses {
			pr := "-"
			if hh.ParseRate != nil {
				pr = fmt.Sprintf("%.1f%% (%d/%d行)", *hh.ParseRate*100, hh.LinesRead-hh.LinesSkipped, hh.LinesRead)
			}
			sk := "-"
			if len(hh.TopSkippedTypes) > 0 {
				parts := make([]string, 0, len(hh.TopSkippedTypes))
				for _, tc := range hh.TopSkippedTypes {
					parts = append(parts, fmt.Sprintf("`%s`:%d", escapeMDCell(tc.Type), tc.Count))
				}
				sk = strings.Join(parts, ", ")
			}
			healthByHarness[hh.Harness] = struct {
				parseRate string
				skipped   string
			}{parseRate: pr, skipped: sk}
		}
		b.WriteString("\n| Harness | 会话数 | 片段数 | 最后上报 | 解析率（近10会话） | 主要跳过类型 |\n")
		b.WriteString("|---|---:|---:|---|---|---|\n")
		for _, h := range rep.Capture.ByHarness {
			last := "-"
			if h.LastReportedAt != nil {
				last = h.LastReportedAt.UTC().Format("2006-01-02 15:04Z")
			}
			hh := healthByHarness[h.Harness]
			if hh.parseRate == "" {
				hh.parseRate = "-"
			}
			if hh.skipped == "" {
				hh.skipped = "-"
			}
			fmt.Fprintf(&b, "| %s | %d | %d | %s | %s | %s |\n",
				escapeMDCell(h.Harness), h.Sessions, h.Fragments, last, hh.parseRate, hh.skipped)
		}
		b.WriteString("\n")
	}

	// 2. Extraction
	b.WriteString("### 2. 提炼\n\n")
	fmt.Fprintf(&b, "- `extraction_runs` 总计：**%d**（`ok`: %d，`failed`: %d，`skipped`: %d）\n",
		rep.Extraction.TotalRuns, rep.Extraction.ByStatus["ok"], rep.Extraction.ByStatus["failed"], rep.Extraction.ByStatus["skipped"])
	if len(rep.Extraction.SkippedReasons) > 0 {
		b.WriteString("- 跳过原因分布：\n")
		for _, sr := range rep.Extraction.SkippedReasons {
			if strings.Contains(strings.ToLower(sr.Reason), "no llm") {
				fmt.Fprintf(&b, "  - **%s（没配 LLM 被跳过）**：**%d** 次\n", escapeMDCell(sr.Reason), sr.Count)
			} else {
				fmt.Fprintf(&b, "  - `%s`：%d 次\n", escapeMDCell(sr.Reason), sr.Count)
			}
		}
	}
	fmt.Fprintf(&b, "- 产出汇总：新建 **%d**（均值 %.2f/次）、去重 **%d**（均值 %.2f/次）、进审核 **%d**（均值 %.2f/次；另建议更新 %d、建议归档 %d）、跳过 **%d**（均值 %.2f/次）\n\n",
		rep.Extraction.Outcomes.Created, rep.Extraction.PerRunAvg.Created,
		rep.Extraction.Outcomes.Duplicate, rep.Extraction.PerRunAvg.Duplicate,
		rep.Extraction.Outcomes.PendingReview, rep.Extraction.PerRunAvg.PendingReview,
		rep.Extraction.Outcomes.UpdateProposed, rep.Extraction.Outcomes.ArchiveProposed,
		rep.Extraction.Outcomes.Skipped, rep.Extraction.PerRunAvg.Skipped)

	b.WriteString("| 路径 | 运行 | 成功 | 失败 | 跳过 | 总耗时 | 平均耗时 | Input Tokens | Output Tokens |\n")
	b.WriteString("|---|---:|---:|---:|---:|---:|---:|---:|---:|\n")
	writePathRow(&b, "平台（server）", rep.Extraction.ServerPath)
	writePathRow(&b, "客户端（client）", rep.Extraction.ClientPath)
	b.WriteString("\n")

	// 3. Memory quality proxies
	b.WriteString("### 3. 记忆质量代理指标\n\n")
	fmt.Fprintf(&b, "- 本期新建记忆：**%d** 条\n", rep.Quality.CreatedInWindow)
	fmt.Fprintf(&b, "  - 后来被人拒绝：%d（%.1f%%）\n", rep.Quality.RejectedCount, rep.Quality.RejectedRate*100)
	fmt.Fprintf(&b, "  - 后来被人归档：%d（%.1f%%）\n", rep.Quality.ArchivedCount, rep.Quality.ArchivedRate*100)
	fmt.Fprintf(&b, "  - 后来被人改写：%d（%.1f%%）\n", rep.Quality.EditedCount, rep.Quality.EditedRate*100)
	fmt.Fprintf(&b, "  - 后来被合并/取代（supersedes）：%d（%.1f%%）\n", rep.Quality.MergedCount, rep.Quality.MergedRate*100)
	fmt.Fprintf(&b, "  - 综合废话率近似（上述并集）：**%d / %d（%.1f%%）**\n", rep.Quality.NoiseCount, rep.Quality.CreatedInWindow, rep.Quality.NoiseRate*100)
	pendingAge := "无"
	if rep.Quality.OldestPendingHours != nil {
		pendingAge = formatAgeHours(*rep.Quality.OldestPendingHours)
	}
	fmt.Fprintf(&b, "- Pending 审核队列：长度 **%d**，最老一条年龄：**%s**\n", rep.Quality.PendingReviews, pendingAge)
	fmt.Fprintf(&b, "- 投毒检测命中数：**%d**\n\n", rep.Quality.PoisoningHits)

	// 4. Injection
	b.WriteString("### 4. 注入\n\n")
	b.WriteString("| 触发时机 | 注入次数 | 总条数 | 平均条数 | 平均字符数 | 平均 Token |\n")
	b.WriteString("|---|---:|---:|---:|---:|---:|\n")
	fmt.Fprintf(&b, "| SessionStart | %d | %d | %.2f | %.1f | %.1f |\n",
		rep.Injection.SessionStart.Injections, rep.Injection.SessionStart.Items,
		rep.Injection.SessionStart.AvgItems, rep.Injection.SessionStart.AvgChars, rep.Injection.SessionStart.AvgTokens)
	fmt.Fprintf(&b, "| Prompt | %d | %d | %.2f | %.1f | %.1f |\n\n",
		rep.Injection.Prompt.Injections, rep.Injection.Prompt.Items,
		rep.Injection.Prompt.AvgItems, rep.Injection.Prompt.AvgChars, rep.Injection.Prompt.AvgTokens)

	fmt.Fprintf(&b, "- 从未被注入的活跃记忆：**%d / %d（%.1f%%）**（其中 `mode=auto`：%d / %d）\n",
		rep.Injection.NeverInjected, rep.Injection.ActiveMemories, rep.Injection.NeverInjectedRate*100,
		rep.Injection.NeverInjectedAuto, rep.Injection.ActiveAuto)
	fmt.Fprintf(&b, "- 因 `in_rules_file` 被排除次数：**%d**\n\n", rep.Injection.ExcludedByRules)

	if len(rep.Injection.TopInjected) == 0 {
		b.WriteString("- 本期无记忆被注入。\n\n")
	} else {
		b.WriteString("被注入最多的记忆（仅显示 ID 和前 40 字预览）：\n\n")
		b.WriteString("| # | ID | 预览（≤40字） | 注入次数 | 命中 | Tokens |\n")
		b.WriteString("|---:|---|---|---:|---:|---:|\n")
		for i, m := range rep.Injection.TopInjected {
			fmt.Fprintf(&b, "| %d | `%s` | %s | %d | %d | %d |\n",
				i+1, escapeMDCell(m.ID), escapeMDCell(m.Preview), m.Injections, m.Hits, m.Tokens)
		}
		b.WriteString("\n")
	}

	// 5. Subjective notes template
	b.WriteString("### 5. 本周主观记录\n\n")
	b.WriteString("- **别扭的地方**（审核队列多久开始烦、提炼噪音、操作摩擦）：\n  - \n")
	b.WriteString("- **被带偏的案例**（是否有哪次注入把 agent 带沟里去了？记录记忆 ID 与现象）：\n  - \n")
	b.WriteString("- **下周调整**：\n  - \n")

	return b.String()
}

func writePathRow(b *strings.Builder, label string, p service.ExtractionPathStats) {
	fmt.Fprintf(b, "| %s | %d | %d | %d | %d | %s | %s | %d | %d |\n",
		label, p.Runs, p.OK, p.Failed, p.Skipped,
		formatMS(p.DurationMS), formatFloatMS(p.AvgDurationMS), p.InputTokens, p.OutputTokens)
}

func formatMS(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	return fmt.Sprintf("%.1fs", float64(ms)/1000)
}

func formatFloatMS(ms float64) string {
	if ms < 1000 {
		return fmt.Sprintf("%.0fms", ms)
	}
	return fmt.Sprintf("%.1fs", ms/1000)
}

func formatAgeHours(h float64) string {
	if h < 1 {
		return fmt.Sprintf("%.0f 分钟", h*60)
	}
	if h < 48 {
		return fmt.Sprintf("%.1f 小时", h)
	}
	return fmt.Sprintf("%.1f 天（%.0f 小时）", h/24, h)
}

func escapeMDCell(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "|", "\\|")
	return s
}
