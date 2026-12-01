package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
)

// Environment for `quipu serve --init` (containers).
const (
	envAdminUser         = "QUIPU_ADMIN_USER"
	envAdminPassword     = "QUIPU_ADMIN_PASSWORD"
	envAdminPasswordFile = "QUIPU_ADMIN_PASSWORD_FILE"
)

// initForServe makes sure the data directory, config file, database, admin
// user and default project exist (like `quipu init`, non-interactively).
// The admin's password is taken from QUIPU_ADMIN_PASSWORD_FILE or
// QUIPU_ADMIN_PASSWORD, and only set while the admin has no password, so
// restarting the container never overwrites a password changed later.
func initForServe(ctx context.Context, g *globalFlags, logger *slog.Logger) error {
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
	if _, err := config.WriteTemplate(cfgPath); err != nil {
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
	username := strings.TrimSpace(os.Getenv(envAdminUser))
	if username == "" {
		username = "admin"
	}
	res, err := a.Users.Bootstrap(ctx, username)
	if err != nil {
		return err
	}
	if res.CreatedUser {
		logger.Info("created admin user", "username", res.User.Username)
	}
	if res.User.HasPassword {
		return nil
	}
	pw, err := adminPasswordFromEnv()
	if err != nil {
		return err
	}
	if pw == "" {
		logger.Warn("the admin user has no Web login password; set " + envAdminPassword + " or " + envAdminPasswordFile +
			", or run `quipu user passwd --password-stdin` in the container")
		return nil
	}
	if err := a.Users.SetPasswordWith(ctx, domain.SystemPrincipal(), res.User.ID, pw, adminPasswordTemporaryDefault()); err != nil {
		return fmt.Errorf("set admin password: %w", err)
	}
	logger.Info("set the admin password from the environment", "username", res.User.Username)
	return nil
}

func adminPasswordFromEnv() (string, error) {
	if f := strings.TrimSpace(os.Getenv(envAdminPasswordFile)); f != "" {
		b, err := os.ReadFile(f)
		if err != nil {
			return "", fmt.Errorf("%s: %w", envAdminPasswordFile, err)
		}
		pw := strings.TrimRight(string(b), "\r\n")
		if pw == "" {
			return "", errors.New(envAdminPasswordFile + " is empty")
		}
		return pw, nil
	}
	return os.Getenv(envAdminPassword), nil
}
