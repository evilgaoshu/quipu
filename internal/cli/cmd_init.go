package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/service"
)

func init() { addCommand(newInitCmd) }

var validUsername = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// Environment variables read by `quipu init` for non-interactive setup
// (QUIPU_ADMIN_PASSWORD and QUIPU_ADMIN_PASSWORD_FILE: see cmd_serve_init.go).
const (
	envInitProvider   = "QUIPU_INIT_PROVIDER"
	envInitBaseURL    = "QUIPU_INIT_BASE_URL"
	envInitAPIKey     = "QUIPU_INIT_API_KEY"
	envInitLLMModel   = "QUIPU_INIT_LLM_MODEL"
	envInitEmbedModel = "QUIPU_INIT_EMBEDDING_MODEL"
)

// Suggested embedding models offered by the interactive setup.
var defaultEmbedModel = map[string]string{
	provider.OpenAI: "text-embedding-3-small",
	provider.Gemini: "gemini-embedding-001",
}

type initFlags struct {
	username       string
	passwordStdin  bool
	temporaryPW    bool
	nonInteractive bool
	provider       string
	baseURL        string
	llmModel       string
	embedModel     string
	embedDim       int
	skipTest       bool
}

func newInitCmd(g *globalFlags) *cobra.Command {
	var f initFlags
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Create the data directory, config, database, admin user and personal project; optionally set up a model provider",
		Long: `Initialise Quipu. Safe to run again: existing files, users, projects and
provider settings are kept.

Creates:
  <home>/config.toml   commented configuration (mode 0600)
  <home>/quipu.db      SQLite database with all migrations applied
  an admin user and its personal project "personal" (no bindings: applies everywhere)

In a terminal, init asks for the admin's Web login password and whether to
configure a model provider (openai: any OpenAI-compatible endpoint, or gemini).
The provider powers automatic extraction (LLM) and semantic search
(embeddings); without one Quipu still stores, searches (keyword) and injects
memories. Provider settings are stored in the database with the API key
encrypted (<home>/secret.key) and can be changed later in the Web UI.

Non-interactive use (scripts, CI): pass everything as flags or environment
variables; nothing is asked when standard input is not a terminal or with
--non-interactive.

  QUIPU_ADMIN_PASSWORD        admin password (or QUIPU_ADMIN_PASSWORD_FILE, or --password-stdin);
                              temporary: changed at the first Web sign-in unless
                              --temporary-password=false or QUIPU_ADMIN_PASSWORD_TEMPORARY=false
  QUIPU_INIT_PROVIDER         openai | gemini | none          (--provider)
  QUIPU_INIT_BASE_URL         provider base URL                (--base-url)
  QUIPU_INIT_API_KEY          provider API key (environment only, never a flag)
  QUIPU_INIT_LLM_MODEL        chat model for extraction        (--llm-model)
  QUIPU_INIT_EMBEDDING_MODEL  embedding model                  (--embedding-model)

Example:
  QUIPU_ADMIN_PASSWORD=... QUIPU_INIT_API_KEY=... quipu init --non-interactive \
    --provider openai --llm-model gpt-4.1-mini --embedding-model text-embedding-3-small`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runInit(cmd, g, f)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.username, "username", "", "admin username (default: your OS username, or \"admin\")")
	fl.BoolVar(&f.passwordStdin, "password-stdin", false, "read the admin's Web login password from the first line of standard input")
	fl.BoolVar(&f.temporaryPW, "temporary-password", adminPasswordTemporaryDefault(),
		"require the admin to change a password from --password-stdin or $"+envAdminPassword+" at the first Web sign-in (default $"+envAdminPasswordTemporary+", else true)")
	fl.BoolVar(&f.nonInteractive, "non-interactive", false, "never prompt; take everything from flags and environment variables")
	fl.StringVar(&f.provider, "provider", "", "model provider: openai, gemini or none (default $"+envInitProvider+")")
	fl.StringVar(&f.baseURL, "base-url", "", "provider base URL (default $"+envInitBaseURL+", else the provider's public API)")
	fl.StringVar(&f.llmModel, "llm-model", "", "chat model used for extraction (default $"+envInitLLMModel+"; empty: no extraction)")
	fl.StringVar(&f.embedModel, "embedding-model", "", "embedding model for semantic search (default $"+envInitEmbedModel+"; empty: keyword search only)")
	fl.IntVar(&f.embedDim, "embedding-dim", 0, "embedding dimension (default: known per model, 768 for Gemini)")
	fl.BoolVar(&f.skipTest, "skip-provider-test", false, "do not call the provider once to check the settings")
	return cmd
}

func runInit(cmd *cobra.Command, g *globalFlags, f initFlags) error {
	ctx := cmd.Context()
	out := cmd.OutOrStdout()
	home, err := config.ResolveHome(g.home, nil)
	if err != nil {
		return err
	}
	if err := config.EnsureHome(home); err != nil {
		return err
	}
	cfgPath := g.configFile
	if cfgPath == "" {
		cfgPath = filepath.Join(home, config.FileName)
	}
	wrote, err := config.WriteTemplate(cfgPath)
	if err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	cfg, err := config.Load(config.Options{Home: home, File: cfgPath})
	if err != nil {
		return err
	}
	a, err := app.New(ctx, cfg, app.NewLogger(cfg.Log, io.Discard))
	if err != nil {
		return err
	}
	defer a.Close()

	if f.username == "" {
		f.username = osUsername()
	}
	res, err := a.Users.Bootstrap(ctx, f.username)
	if err != nil {
		return err
	}
	_, isTTY := terminalFD(cmd)
	interactive := isTTY && !f.nonInteractive && !f.passwordStdin

	passwordState, err := initPassword(cmd, a, res, f, interactive)
	if err != nil {
		return err
	}

	var pr prompter
	if interactive {
		pr = newTermPrompter(cmd)
	}
	providerLines, err := initProvider(ctx, a, f, pr, os.Getenv)
	if err != nil {
		return err
	}

	status := func(created bool) string {
		if created {
			return "created"
		}
		return "exists"
	}
	fmt.Fprintln(out)
	fmt.Fprintf(out, "Data directory: %s\n", home)
	fmt.Fprintf(out, "Config:         %s (%s)\n", cfgPath, status(wrote))
	fmt.Fprintf(out, "Database:       %s\n", cfg.DBPath())
	fmt.Fprintf(out, "Admin user:     %s (%s)\n", res.User.Username, status(res.CreatedUser))
	fmt.Fprintf(out, "Web password:   %s\n", passwordState)
	fmt.Fprintf(out, "Project:        %s %s (%s)\n", res.Project.Name, res.Project.ID, status(res.CreatedProject))
	for _, l := range providerLines {
		fmt.Fprintln(out, l)
	}
	fmt.Fprintln(out)
	fmt.Fprintln(out, "Next:")
	fmt.Fprintf(out, "  quipu serve                                 # Web UI, REST and MCP on %s\n", cfg.ServerURL())
	fmt.Fprintln(out, "  quipu install claude-code --create-agent    # in another terminal: hooks + MCP for Claude Code")
	return nil
}

// initPassword sets the admin's Web login password from --password-stdin,
// $QUIPU_ADMIN_PASSWORD or an interactive prompt, and describes the result.
func initPassword(cmd *cobra.Command, a *app.App, res *service.BootstrapResult, f initFlags, interactive bool) (string, error) {
	ctx := cmd.Context()
	// A password from standard input or the environment is an initial one
	// (scripts, containers): by default it must be changed at the first
	// sign-in. One typed at the prompt was chosen by the admin themself.
	set := func(pw string, initial bool) error {
		return a.Users.SetPasswordWith(ctx, domain.SystemPrincipal(), res.User.ID, pw, initial && f.temporaryPW)
	}
	switch {
	case f.passwordStdin:
		pw, err := readPassword(cmd, true, "", true)
		if err != nil {
			return "", err
		}
		if err := set(pw, true); err != nil {
			return "", err
		}
		return temporaryState("set", f.temporaryPW), nil
	case res.User.HasPassword:
		return "set", nil
	}
	envPW, err := adminPasswordFromEnv()
	if err != nil {
		return "", err
	}
	switch {
	case envPW != "":
		if err := service.ValidatePassword(envPW); err != nil {
			return "", fmt.Errorf("%s: %w", envAdminPassword, err)
		}
		if err := set(envPW, true); err != nil {
			return "", err
		}
		return temporaryState("set (from the environment)", f.temporaryPW), nil
	case interactive:
		pw, err := readPassword(cmd, false, fmt.Sprintf("Web login password for %s (empty to skip): ", res.User.Username), true)
		switch {
		case errors.Is(err, errNoPassword):
			return "not set (run `quipu user passwd`)", nil
		case err != nil:
			return "", err
		}
		if err := set(pw, false); err != nil {
			return "", err
		}
		return "set", nil
	default:
		return "not set (run `quipu user passwd`, or init with --password-stdin or " + envAdminPassword + ")", nil
	}
}

func temporaryState(s string, temporary bool) string {
	if temporary {
		return s + "; change it at the first Web sign-in"
	}
	return s
}

// prompter asks the user for values (nil: non-interactive).
type prompter interface {
	// Ask prints the question and returns the trimmed answer, or def when
	// the answer is empty.
	Ask(question, def string) (string, error)
	// Secret reads a value without echoing it.
	Secret(question string) (string, error)
	// Say prints a line.
	Say(format string, args ...any)
}

type termPrompter struct {
	cmd *cobra.Command
	in  *bufio.Reader
	out io.Writer
}

func newTermPrompter(cmd *cobra.Command) *termPrompter {
	return &termPrompter{cmd: cmd, in: bufio.NewReader(cmd.InOrStdin()), out: cmd.ErrOrStderr()}
}

func (p *termPrompter) Ask(q, def string) (string, error) {
	if def != "" {
		fmt.Fprintf(p.out, "%s [%s]: ", q, def)
	} else {
		fmt.Fprintf(p.out, "%s: ", q)
	}
	line, err := p.in.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	if errors.Is(err, io.EOF) && line == "" {
		return "", io.EOF
	}
	if v := strings.TrimSpace(line); v != "" {
		return v, nil
	}
	return def, nil
}

func (p *termPrompter) Secret(q string) (string, error) {
	fd, ok := terminalFD(p.cmd)
	if !ok {
		return "", errors.New("standard input is not a terminal")
	}
	fmt.Fprintf(p.out, "%s: ", q)
	b, err := term.ReadPassword(fd)
	fmt.Fprintln(p.out)
	return strings.TrimSpace(string(b)), err
}

func (p *termPrompter) Say(format string, args ...any) { fmt.Fprintf(p.out, format+"\n", args...) }

// providerAnswers is what init needs to configure both provider kinds.
type providerAnswers struct {
	provider, baseURL, apiKey, llmModel, embedModel string
	embedDim                                        int
}

// initProvider configures the LLM and embedding providers from flags and
// environment variables, or by asking (pr != nil) when neither is configured
// yet. It returns summary lines.
func initProvider(ctx context.Context, a *app.App, f initFlags, pr prompter, getenv func(string) string) ([]string, error) {
	llm := a.Providers.Current(provider.KindLLM)
	emb := a.Providers.Current(provider.KindEmbedding)
	ans := providerAnswers{
		provider:   strings.ToLower(strings.TrimSpace(firstNonEmpty(f.provider, getenv(envInitProvider)))),
		baseURL:    firstNonEmpty(f.baseURL, getenv(envInitBaseURL)),
		apiKey:     getenv(envInitAPIKey),
		llmModel:   firstNonEmpty(f.llmModel, getenv(envInitLLMModel)),
		embedModel: firstNonEmpty(f.embedModel, getenv(envInitEmbedModel)),
		embedDim:   f.embedDim,
	}
	configured := llm.Enabled() || emb.Enabled()
	switch {
	case ans.provider == "none":
		return describeProviders(a, "skipped (--provider none)"), nil
	case ans.provider != "":
		// Explicit settings: apply them even if something is configured.
	case configured || pr == nil:
		note := ""
		if !configured {
			note = "not configured (keyword search, no extraction); set it up in the Web UI or `quipu init --provider ...`"
		}
		return describeProviders(a, note), nil
	default:
		var err error
		if ans, err = askProvider(pr, ans); err != nil {
			return nil, err
		}
		if ans.provider == "none" {
			return describeProviders(a, "not configured (keyword search, no extraction); set it up later in the Web UI"), nil
		}
	}
	if ans.provider != provider.OpenAI && ans.provider != provider.Gemini {
		return nil, fmt.Errorf("--provider %q: want openai, gemini or none", ans.provider)
	}
	if ans.llmModel == "" && ans.embedModel == "" {
		return nil, fmt.Errorf("provider %s: set --llm-model and/or --embedding-model", ans.provider)
	}

	actor := domain.SystemPrincipal().Actor()
	var lines []string
	apply := func(kind, model string, dim int) {
		if model == "" {
			return
		}
		key := ans.apiKey
		_, err := a.Providers.Update(ctx, actor, kind, provider.Update{
			Provider: ans.provider, BaseURL: ans.baseURL, Model: model, Dim: dim, APIKey: &key,
		})
		if err != nil {
			lines = append(lines, fmt.Sprintf("%-15s not saved: %v", kindLabel(kind)+":", err))
		}
	}
	apply(provider.KindLLM, ans.llmModel, 0)
	apply(provider.KindEmbedding, ans.embedModel, ans.embedDim)
	lines = append(describeProviders(a, ""), lines...)
	if !f.skipTest {
		for _, kind := range []string{provider.KindLLM, provider.KindEmbedding} {
			if !a.Providers.Current(kind).Enabled() {
				continue
			}
			if pr != nil {
				pr.Say("Testing the %s provider...", strings.ToLower(kindLabel(kind)))
			}
			tctx, cancel := context.WithTimeout(ctx, 90*time.Second)
			r := a.Providers.Test(tctx, kind)
			cancel()
			if r.OK {
				lines = append(lines, fmt.Sprintf("%-15s ok in %d ms", kindLabel(kind)+" test:", r.LatencyMS))
			} else {
				lines = append(lines, fmt.Sprintf("%-15s FAILED: %s (fix it in the Web UI settings or run init again with --provider)", kindLabel(kind)+" test:", r.Detail))
			}
		}
	}
	return lines, nil
}

func askProvider(pr prompter, ans providerAnswers) (providerAnswers, error) {
	pr.Say("")
	pr.Say("A model provider enables automatic extraction of memories from sessions (chat model)")
	pr.Say("and semantic search (embedding model). Without one, Quipu uses keyword search only.")
	for {
		v, err := pr.Ask("Model provider (openai = any OpenAI-compatible API, gemini, none)", "none")
		if errors.Is(err, io.EOF) {
			ans.provider = "none" // input closed: treat as no provider
			return ans, nil
		}
		if err != nil {
			return ans, err
		}
		v = strings.ToLower(v)
		if v == "none" || v == provider.OpenAI || v == provider.Gemini {
			ans.provider = v
			break
		}
		pr.Say("Please answer openai, gemini or none.")
	}
	if ans.provider == "none" {
		return ans, nil
	}
	def := provider.DefaultOpenAIBaseURL
	if ans.provider == provider.Gemini {
		def = provider.DefaultGeminiBaseURL
	}
	var err error
	for {
		if ans.baseURL, err = pr.Ask("Base URL", firstNonEmpty(ans.baseURL, def)); err != nil {
			return ans, err
		}
		if err := provider.ValidateBaseURL(ans.baseURL); err != nil {
			pr.Say("%v", err)
			continue
		}
		break
	}
	if ans.apiKey == "" {
		if ans.apiKey, err = pr.Secret("API key (input hidden; empty for a local endpoint without auth)"); err != nil {
			return ans, err
		}
	}
	if ans.llmModel, err = pr.Ask("Chat model for extraction ('-' to skip)", ans.llmModel); err != nil {
		return ans, err
	}
	if ans.embedModel, err = pr.Ask("Embedding model ('-' to skip)", firstNonEmpty(ans.embedModel, defaultEmbedModel[ans.provider])); err != nil {
		return ans, err
	}
	if ans.llmModel == "-" {
		ans.llmModel = ""
	}
	if ans.embedModel == "-" {
		ans.embedModel = ""
	}
	if ans.embedModel != "" && ans.embedDim == 0 && provider.DefaultDim(ans.embedModel) == 0 && ans.provider != provider.Gemini {
		for {
			v, err := pr.Ask("Embedding dimension of "+ans.embedModel, "")
			if err != nil {
				return ans, err
			}
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				ans.embedDim = n
				break
			}
			pr.Say("Please enter a positive number (see the model's documentation).")
		}
	}
	if ans.llmModel == "" && ans.embedModel == "" {
		ans.provider = "none"
	}
	return ans, nil
}

// describeProviders summarises the effective provider settings.
func describeProviders(a *app.App, note string) []string {
	if note != "" && !a.Providers.Current(provider.KindLLM).Enabled() && !a.Providers.Current(provider.KindEmbedding).Enabled() {
		return []string{fmt.Sprintf("%-15s %s", "Providers:", note)}
	}
	var lines []string
	for _, kind := range []string{provider.KindLLM, provider.KindEmbedding} {
		eff := a.Providers.Current(kind)
		label := kindLabel(kind) + ":"
		switch {
		case eff.Err != "":
			lines = append(lines, fmt.Sprintf("%-15s %s (%s): %s", label, eff.Provider, eff.Model, eff.Err))
		case eff.Enabled():
			lines = append(lines, fmt.Sprintf("%-15s %s %s at %s (from %s)", label, eff.Provider, eff.Model, displayBaseURL(eff), eff.Source))
		case kind == provider.KindLLM:
			lines = append(lines, fmt.Sprintf("%-15s not configured (no automatic extraction)", label))
		default:
			lines = append(lines, fmt.Sprintf("%-15s not configured (keyword search only)", label))
		}
	}
	return lines
}

func displayBaseURL(eff provider.Effective) string {
	if eff.BaseURL != "" {
		return eff.BaseURL
	}
	if eff.Provider == provider.Gemini {
		return provider.DefaultGeminiBaseURL
	}
	return provider.DefaultOpenAIBaseURL
}

func kindLabel(kind string) string {
	if kind == provider.KindLLM {
		return "LLM"
	}
	return "Embedding"
}

func firstNonEmpty(vs ...string) string {
	for _, v := range vs {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func osUsername() string {
	if u, err := user.Current(); err == nil && validUsername.MatchString(u.Username) {
		return u.Username
	}
	return "admin"
}
