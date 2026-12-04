package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/evilgaoshu/quipu/internal/buildinfo"
	"github.com/evilgaoshu/quipu/internal/config"
)

func init() { addCommand(newOpenCmd) }

// openLocalBrowser opens a URL in the user's default browser (overridden in tests).
var openLocalBrowser = openBrowser

// openHealthClient probes the local server's /healthz without honoring HTTP
// proxy environment variables so loopback checks always hit loopback directly.
var openHealthClient = &http.Client{
	Timeout: 3 * time.Second,
	Transport: &http.Transport{
		Proxy: nil,
	},
}

type openFlags struct {
	noBrowser bool
	path      string
	user      string
}

func newOpenCmd(g *globalFlags) *cobra.Command {
	var f openFlags
	cmd := &cobra.Command{
		Use:   "open",
		Short: "Open the local Quipu Web UI in your browser with a one-time login link",
		Long: `Generate a short-lived (60s), single-use loopback login ticket in the local
Quipu database and open the Web UI directly in your browser.

Only works against a local loopback server (127.0.0.1, localhost, or ::1).
The ticket is passed in the URL fragment (#local_ticket=...) so it is never
sent in HTTP Referer headers or server access logs, and is consumed atomically
on first use. Works even if you skipped setting a Web password during
"quipu init".

Use --no-browser over SSH or in scripts to print the URL without launching a
browser, and --path to jump straight to a specific page (e.g. /injections).`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runOpen(cmd.Context(), g, cmd.OutOrStdout(), f)
		},
	}
	fl := cmd.Flags()
	fl.BoolVar(&f.noBrowser, "no-browser", false, "print the one-time login URL instead of opening a browser")
	fl.StringVar(&f.path, "path", "", "Web UI path to open after sign-in (e.g. /injections, /reviews)")
	fl.StringVar(&f.user, "user", "", "user id or username to sign in as (default: first admin)")
	return cmd
}

func runOpen(ctx context.Context, g *globalFlags, out io.Writer, f openFlags) error {
	cfg, err := g.loadConfig()
	if err != nil {
		return err
	}
	baseURL, err := resolveLocalOpenURL(cfg)
	if err != nil {
		return err
	}
	nextPath, err := validateOpenPath(f.path)
	if err != nil {
		return err
	}
	if _, err := os.Stat(cfg.DBPath()); errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("no database at %s; run `quipu init` first", cfg.DBPath())
	}
	if err := probeLocalHealth(ctx, baseURL); err != nil {
		return fmt.Errorf("local Quipu server is not reachable at %s; start it with `quipu service install` or `quipu serve` (%w)", baseURL, err)
	}

	a, err := g.openApp(ctx, io.Discard)
	if err != nil {
		return err
	}
	p, err := defaultUser(ctx, a, f.user)
	if err != nil {
		_ = a.Close()
		return err
	}
	rawTicket, _, err := a.Sessions.IssueLocalLoginTicket(ctx, p.UserID)
	closeErr := a.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}

	loginURL := buildLocalLoginURL(baseURL, nextPath, rawTicket)
	if f.noBrowser {
		fmt.Fprintln(out, loginURL)
		return nil
	}
	if err := openLocalBrowser(loginURL); err != nil {
		fmt.Fprintf(out, "Could not open browser (%v). Open this one-time URL within 60s:\n\n  %s\n", err, loginURL)
		return nil
	}
	fmt.Fprintf(out, "Opened Quipu Web UI (%s) in your browser (one-time login link valid for 60s).\n", baseURL)
	return nil
}

// resolveLocalOpenURL returns the local loopback server URL or an error if the
// configured target is not a loopback-only local instance.
func resolveLocalOpenURL(cfg *config.Config) (string, error) {
	if !cfg.Server.ListenIsLoopback() {
		return "", fmt.Errorf("`quipu open` only supports a local loopback-only server (127.0.0.1, localhost, or ::1); server.listen is %s", cfg.Server.Listen)
	}
	if config.IsRemotePublicURL(cfg.Server.PublicURL) {
		return "", fmt.Errorf("`quipu open` is disabled when server.public_url is configured for remote access (%s); sign in with your Web password instead", cfg.Server.PublicURL)
	}
	if cfg.Server.TrustedProxyMatchesLoopback() {
		return "", fmt.Errorf("`quipu open` is disabled when loopback is listed in server.trusted_proxies (reverse proxy mode); sign in with your Web password instead")
	}
	raw := strings.TrimSpace(cfg.Client.ServerURL)
	if raw == "" {
		raw = cfg.LocalURL()
	}
	raw = strings.TrimRight(raw, "/")
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("invalid local server URL %q", raw)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("unsupported server URL scheme %q in %s", u.Scheme, raw)
	}
	if !config.IsLoopbackHost(u.Hostname()) {
		return "", fmt.Errorf("`quipu open` only supports a local loopback server (127.0.0.1, localhost, or ::1); configured server is %s", raw)
	}
	return u.Scheme + "://" + u.Host, nil
}

func validateOpenPath(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", nil
	}
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.ContainsAny(p, "\r\n\\#") {
		return "", fmt.Errorf("--path %q must be a relative Web UI path starting with / (e.g. /injections)", raw)
	}
	return p, nil
}

func probeLocalHealth(ctx context.Context, baseURL string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/healthz", nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "quipu-cli/"+buildinfo.Get().Version)
	resp, err := openHealthClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("/healthz returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func buildLocalLoginURL(baseURL, nextPath, rawTicket string) string {
	u := strings.TrimRight(baseURL, "/") + "/login"
	if nextPath != "" && nextPath != "/login" {
		u += "?next=" + url.QueryEscape(nextPath)
	}
	return u + "#local_ticket=" + rawTicket
}
