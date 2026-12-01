package cli

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/totp"
)

func openApp(t *testing.T, home string) *app.App {
	t.Helper()
	cfg, err := config.Load(config.Options{Home: home})
	if err != nil {
		t.Fatal(err)
	}
	a, err := app.New(context.Background(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func mustChange(t *testing.T, home, user string) bool {
	t.Helper()
	a := openApp(t, home)
	defer a.Close()
	u, err := a.Users.Get(context.Background(), user)
	if err != nil {
		t.Fatal(err)
	}
	return u.MustChangePassword
}

func TestInitTemporaryPasswordAndReset2FA(t *testing.T) {
	home := filepath.Join(t.TempDir(), "qh")
	t.Setenv("QUIPU_SERVER_URL", "http://127.0.0.1:1")

	// A password from stdin (or the environment) is an initial one.
	code, out, errOut := runIn(t, "first-password-1\n", "--home", home, "init", "--username", "tester", "--password-stdin")
	if code != 0 || !strings.Contains(out, "change it at the first Web sign-in") {
		t.Fatalf("init: %d %s %s", code, out, errOut)
	}
	if !mustChange(t, home, "tester") {
		t.Fatal("init password not temporary")
	}
	code, _, errOut = runIn(t, "second-password-2\n", "--home", home, "user", "passwd", "--password-stdin")
	if code != 0 || mustChange(t, home, "tester") {
		t.Fatalf("user passwd keeps the password by default: %d %s", code, errOut)
	}
	code, _, _ = runIn(t, "third-password-3\n", "--home", home, "user", "passwd", "--password-stdin", "--temporary-password")
	if code != 0 || !mustChange(t, home, "tester") {
		t.Fatal("--temporary-password not applied")
	}
	code, _, _ = runIn(t, "bob-password-1\n", "--home", home, "user", "add", "bob", "--password-stdin")
	if code != 0 || !mustChange(t, home, "bob") {
		t.Fatal("user add password not temporary")
	}
	code, _, _ = runIn(t, "carol-password-1\n", "--home", home, "user", "add", "carol", "--password-stdin", "--temporary-password=false")
	if code != 0 || mustChange(t, home, "carol") {
		t.Fatal("--temporary-password=false ignored")
	}

	// Enrol tester, then reset from the CLI.
	a := openApp(t, home)
	ctx := context.Background()
	u, _ := a.Users.Get(ctx, "tester")
	p := service.PrincipalFor(u)
	setup, err := a.MFA.BeginSetup(ctx, p, "third-password-3")
	if err != nil {
		t.Fatal(err)
	}
	secret, _ := totp.DecodeSecret(setup.Secret)
	if _, err := a.MFA.Confirm(ctx, p, totp.Code(secret, totp.Step(time.Now()))); err != nil {
		t.Fatal(err)
	}
	a.Close()

	code, out, errOut = runIn(t, "", "--home", home, "user", "reset-2fa", "tester")
	if code != 0 || !strings.Contains(out, "was reset") {
		t.Fatalf("reset-2fa: %d %s %s", code, out, errOut)
	}
	a = openApp(t, home)
	defer a.Close()
	if on, _ := a.MFA.Enabled(ctx, u.ID); on {
		t.Error("still enabled after reset-2fa")
	}
	var entries int
	err = a.Store.DB().QueryRowContext(ctx, `SELECT count(*) FROM audit_log WHERE action = 'user.2fa_reset'`).Scan(&entries)
	if err != nil || entries != 1 {
		t.Errorf("audit: %d %v", entries, err)
	}
}
