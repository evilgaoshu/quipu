package cli

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/evilgaoshu/quipu/internal/config"
)

func init() { addCommand(newServiceCmd) }

const (
	systemdUnitName = "quipu.service"
	launchdLabel    = "com.quipumem.quipu"
)

// runCommand runs an external command (systemctl, launchctl); replaced in tests.
var runCommand = func(out io.Writer, name string, args ...string) error {
	c := exec.Command(name, args...)
	c.Stdout, c.Stderr = out, out
	return c.Run()
}

// queryServiceActive reports whether the installed user service is currently
// active (replaced in tests).
var queryServiceActive = func(goos string) bool {
	if goos == "darwin" {
		domain := "gui/" + strconv.Itoa(os.Getuid()) + "/" + launchdLabel
		return exec.Command("launchctl", "print", domain).Run() == nil
	}
	out, err := exec.Command("systemctl", "--user", "is-active", systemdUnitName).Output()
	return err == nil && strings.TrimSpace(string(out)) == "active"
}

// probeServerHealth checks whether GET <base>/healthz returns 200 OK (replaced in tests).
var probeServerHealth = func(ctx context.Context, base string) bool {
	client := &http.Client{Timeout: 500 * time.Millisecond}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+"/healthz", nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

type serviceInstallResult struct {
	Path      string
	Kind      string // "systemd user unit" or "launchd agent"
	Started   bool
	Reachable bool
	ServerURL string
}

type userServiceStatus struct {
	Supported bool
	Installed bool
	Active    bool
	Path      string
	Kind      string
}

func serviceKindLabel(goos string) string {
	if goos == "darwin" {
		return "launchd agent"
	}
	return "systemd user unit"
}

func inspectUserService(f serviceFlags) userServiceStatus {
	goos := serviceOS(f)
	path, err := servicePath(goos)
	if err != nil {
		return userServiceStatus{}
	}
	st := userServiceStatus{
		Supported: true,
		Path:      path,
		Kind:      serviceKindLabel(goos),
	}
	if _, err := os.Stat(path); err == nil {
		st.Installed = true
		st.Active = queryServiceActive(goos)
	}
	return st
}

func waitForServerHealth(ctx context.Context, base string, maxWait time.Duration) bool {
	deadline := time.Now().Add(maxWait)
	for {
		if probeServerHealth(ctx, base) {
			return true
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(150 * time.Millisecond):
		}
	}
}

type serviceFlags struct {
	dryRun, noStart bool
	goos            string // overridden in tests
}

func newServiceCmd(g *globalFlags) *cobra.Command {
	root := &cobra.Command{
		Use:   "service",
		Short: "Run `quipu serve` in the background as a user service (systemd on Linux, launchd on macOS)",
		Long: `Keep the server running without a terminal.

  Linux  a systemd user unit, ~/.config/systemd/user/quipu.service
         (systemctl --user status quipu; logs: journalctl --user -u quipu)
  macOS  a launchd agent, ~/Library/LaunchAgents/com.quipumem.quipu.plist
         (logs: <home>/quipu.log)

No root is needed. The service runs this executable with the current data
directory (--home); run "quipu service install" again after moving the binary.`,
	}
	var f serviceFlags
	install := &cobra.Command{
		Use:   "install",
		Short: "Write the user service definition and start it",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runServiceInstall(cmd.OutOrStdout(), g, f)
		},
	}
	install.Flags().BoolVar(&f.dryRun, "dry-run", false, "print the service definition without writing or starting it")
	install.Flags().BoolVar(&f.noStart, "no-start", false, "write the service definition but do not enable or start it")
	uninstall := &cobra.Command{
		Use:   "uninstall",
		Short: "Stop the user service and remove its definition",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runServiceUninstall(cmd.OutOrStdout(), f)
		},
	}
	root.AddCommand(install, uninstall)
	return root
}

func serviceOS(f serviceFlags) string {
	if f.goos != "" {
		return f.goos
	}
	return runtime.GOOS
}

// servicePath is where the service definition lives.
func servicePath(goos string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	switch goos {
	case "linux":
		dir := os.Getenv("XDG_CONFIG_HOME")
		if dir == "" {
			dir = filepath.Join(home, ".config")
		}
		return filepath.Join(dir, "systemd", "user", systemdUnitName), nil
	case "darwin":
		return filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist"), nil
	}
	return "", fmt.Errorf("quipu service is not supported on %s; run `quipu serve` from your system's task scheduler", goos)
}

func runServiceInstall(out io.Writer, g *globalFlags, f serviceFlags) error {
	_, err := installUserService(context.Background(), out, g, f, false)
	return err
}

func installUserService(ctx context.Context, out io.Writer, g *globalFlags, f serviceFlags, waitHealth bool) (serviceInstallResult, error) {
	goos := serviceOS(f)
	path, err := servicePath(goos)
	if err != nil {
		return serviceInstallResult{}, err
	}
	cfg, err := g.loadConfig()
	if err != nil {
		return serviceInstallResult{}, err
	}
	if _, err := os.Stat(cfg.DBPath()); errors.Is(err, os.ErrNotExist) {
		return serviceInstallResult{}, fmt.Errorf("no database at %s; run `quipu init` first", cfg.DBPath())
	}
	exe, err := os.Executable()
	if err != nil {
		return serviceInstallResult{}, err
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	args := []string{exe, "serve", "--quiet", "--home", cfg.Home}
	if g.configFile != "" {
		cf, err := filepath.Abs(g.configFile)
		if err != nil {
			return serviceInstallResult{}, err
		}
		args = append(args, "--config", cf)
	}
	var content []byte
	if goos == "darwin" {
		content = launchdPlist(args, filepath.Join(cfg.Home, "quipu.log"))
	} else {
		content = systemdUnit(args)
	}
	res := serviceInstallResult{
		Path:      path,
		Kind:      serviceKindLabel(goos),
		ServerURL: cfg.ServerURL(),
	}
	if f.dryRun {
		fmt.Fprintf(out, "# %s\n%s", path, content)
		return res, nil
	}
	if err := config.EnsureHome(cfg.Home); err != nil {
		return res, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return res, err
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		return res, err
	}
	fmt.Fprintf(out, "wrote %s\n", path)

	var start [][]string
	if goos == "darwin" {
		domain := "gui/" + strconv.Itoa(os.Getuid())
		// bootout first so that a re-install picks up the new definition.
		_ = runCommand(io.Discard, "launchctl", "bootout", domain+"/"+launchdLabel)
		start = [][]string{{"launchctl", "bootstrap", domain, path}}
	} else {
		start = [][]string{{"systemctl", "--user", "daemon-reload"}, {"systemctl", "--user", "enable", "--now", systemdUnitName}, {"systemctl", "--user", "restart", systemdUnitName}}
	}
	if f.noStart {
		fmt.Fprintln(out, "start it with:")
		for _, c := range start {
			fmt.Fprintf(out, "  %s\n", strings.Join(c, " "))
		}
		return res, nil
	}
	for _, c := range start {
		if err := runCommand(out, c[0], c[1:]...); err != nil {
			fmt.Fprintf(out, "warning: %s failed: %v\nthe service definition is in place; start it by hand:\n", strings.Join(c, " "), err)
			for _, c := range start {
				fmt.Fprintf(out, "  %s\n", strings.Join(c, " "))
			}
			return res, nil
		}
	}
	res.Started = true
	if waitHealth {
		res.Reachable = waitForServerHealth(ctx, cfg.ServerURL(), 3*time.Second)
	}
	fmt.Fprintf(out, "started; the server is at %s\n", cfg.ServerURL())
	if goos == "darwin" {
		fmt.Fprintf(out, "logs: %s\n", filepath.Join(cfg.Home, "quipu.log"))
	} else {
		fmt.Fprintln(out, "status: systemctl --user status quipu   logs: journalctl --user -u quipu")
		fmt.Fprintln(out, "to keep it running after you log out: loginctl enable-linger $USER")
	}
	return res, nil
}

func runServiceUninstall(out io.Writer, f serviceFlags) error {
	goos := serviceOS(f)
	path, err := servicePath(goos)
	if err != nil {
		return err
	}
	if goos == "darwin" {
		_ = runCommand(out, "launchctl", "bootout", "gui/"+strconv.Itoa(os.Getuid())+"/"+launchdLabel)
	} else {
		_ = runCommand(out, "systemctl", "--user", "disable", "--now", systemdUnitName)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if goos != "darwin" {
		_ = runCommand(io.Discard, "systemctl", "--user", "daemon-reload")
	}
	fmt.Fprintf(out, "removed %s\n", path)
	return nil
}

// systemdUnit renders a systemd user unit running args.
func systemdUnit(args []string) []byte {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = systemdQuote(a)
	}
	return []byte(`[Unit]
Description=Quipu memory server for coding agents
Documentation=https://github.com/evilgaoshu/quipu
After=network.target

[Service]
Type=simple
ExecStart=` + strings.Join(quoted, " ") + `
Restart=on-failure
RestartSec=5

[Install]
WantedBy=default.target
`)
}

// systemdQuote quotes one ExecStart argument when needed.
func systemdQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\"'\\$%;") {
		return s
	}
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `$$`, `%`, `%%`)
	return `"` + r.Replace(s) + `"`
}

// launchdPlist renders a launchd agent running args.
func launchdPlist(args []string, logPath string) []byte {
	esc := func(s string) string {
		var b bytes.Buffer
		_ = xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>` + launchdLabel + `</string>
  <key>ProgramArguments</key>
  <array>
`)
	for _, a := range args {
		b.WriteString("    <string>" + esc(a) + "</string>\n")
	}
	b.WriteString(`  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <dict>
    <key>SuccessfulExit</key>
    <false/>
  </dict>
  <key>StandardOutPath</key>
  <string>` + esc(logPath) + `</string>
  <key>StandardErrorPath</key>
  <string>` + esc(logPath) + `</string>
</dict>
</plist>
`)
	return []byte(b.String())
}
