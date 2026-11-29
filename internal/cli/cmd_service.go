package cli

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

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
	goos := serviceOS(f)
	path, err := servicePath(goos)
	if err != nil {
		return err
	}
	cfg, err := g.loadConfig()
	if err != nil {
		return err
	}
	if _, err := os.Stat(cfg.DBPath()); errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("no database at %s; run `quipu init` first", cfg.DBPath())
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	args := []string{exe, "serve", "--quiet", "--home", cfg.Home}
	if g.configFile != "" {
		cf, err := filepath.Abs(g.configFile)
		if err != nil {
			return err
		}
		args = append(args, "--config", cf)
	}
	var content []byte
	if goos == "darwin" {
		content = launchdPlist(args, filepath.Join(cfg.Home, "quipu.log"))
	} else {
		content = systemdUnit(args)
	}
	if f.dryRun {
		fmt.Fprintf(out, "# %s\n%s", path, content)
		return nil
	}
	if err := config.EnsureHome(cfg.Home); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		return err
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
		return nil
	}
	for _, c := range start {
		if err := runCommand(out, c[0], c[1:]...); err != nil {
			fmt.Fprintf(out, "warning: %s failed: %v\nthe service definition is in place; start it by hand:\n", strings.Join(c, " "), err)
			for _, c := range start {
				fmt.Fprintf(out, "  %s\n", strings.Join(c, " "))
			}
			return nil
		}
	}
	fmt.Fprintf(out, "started; the server is at %s\n", cfg.ServerURL())
	if goos == "darwin" {
		fmt.Fprintf(out, "logs: %s\n", filepath.Join(cfg.Home, "quipu.log"))
	} else {
		fmt.Fprintln(out, "status: systemctl --user status quipu   logs: journalctl --user -u quipu")
		fmt.Fprintln(out, "to keep it running after you log out: loginctl enable-linger $USER")
	}
	return nil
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
