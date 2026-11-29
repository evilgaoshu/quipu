package cli

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/service"
)

func runIn(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	root := NewRoot()
	var out, errOut bytes.Buffer
	root.SetArgs(args)
	root.SetIn(strings.NewReader(stdin))
	root.SetOut(&out)
	root.SetErr(&errOut)
	if err := root.ExecuteContext(context.Background()); err != nil {
		errOut.WriteString(err.Error())
		return 1, out.String(), errOut.String()
	}
	return 0, out.String(), errOut.String()
}

func canLogin(t *testing.T, home, user, pw string) bool {
	t.Helper()
	cfg, err := config.Load(config.Options{Home: home})
	if err != nil {
		t.Fatal(err)
	}
	a, err := app.New(context.Background(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	_, err = a.Sessions.Login(context.Background(), user, pw, service.LoginMeta{})
	return err == nil
}

func TestInitPasswordAndUserPasswd(t *testing.T) {
	home := filepath.Join(t.TempDir(), "qh")
	t.Setenv("QUIPU_SERVER_URL", "http://127.0.0.1:1")

	// Without a terminal and without --password-stdin, init skips the password.
	code, out, errOut := runIn(t, "", "--home", home, "init", "--username", "tester")
	if code != 0 || !strings.Contains(out, "Web password:   not set") {
		t.Fatalf("init: %d %s %s", code, out, errOut)
	}
	code, out, errOut = runIn(t, "first-password-1\n", "--home", home, "init", "--password-stdin")
	if code != 0 || !strings.Contains(out, "Web password:   set") {
		t.Fatalf("init --password-stdin: %d %s %s", code, out, errOut)
	}
	if !canLogin(t, home, "tester", "first-password-1") {
		t.Fatal("cannot log in with the init password")
	}

	code, _, errOut = runIn(t, "short\n", "--home", home, "user", "passwd", "--password-stdin")
	if code == 0 || !strings.Contains(errOut, "at least") {
		t.Errorf("short password accepted: %d %s", code, errOut)
	}
	code, _, errOut = runIn(t, "", "--home", home, "user", "passwd")
	if code == 0 || !strings.Contains(errOut, "--password-stdin") {
		t.Errorf("non-interactive passwd without --password-stdin: %d %s", code, errOut)
	}
	code, out, errOut = runIn(t, "second-password-2\r\n", "--home", home, "user", "passwd", "tester", "--password-stdin")
	if code != 0 || !strings.Contains(out, "Password set for tester") {
		t.Fatalf("user passwd: %d %s %s", code, out, errOut)
	}
	if canLogin(t, home, "tester", "first-password-1") || !canLogin(t, home, "tester", "second-password-2") {
		t.Error("password not changed")
	}
	code, _, errOut = runIn(t, "x-password-3\n", "--home", home, "user", "passwd", "nobody", "--password-stdin")
	if code == 0 || !strings.Contains(errOut, "not found") {
		t.Errorf("unknown user: %d %s", code, errOut)
	}
}
