package config

import "strings"

// Default demo banner messages shown when [demo] enabled = true and no custom
// text is configured.
const (
	DefaultDemoBannerEN = "This is a live demo — data resets every hour."
	DefaultDemoBannerZH = "这是演示站，数据每小时清空"
)

// DemoConfig configures public demo mode. When Enabled is true, the server
// exposes GET /v1/demo for the Web UI banner and rejects sensitive account and
// instance mutations (password changes, 2FA management, API key creation,
// provider and security settings changes, data export, invitations, user
// creation and OAuth dynamic client registration).
type DemoConfig struct {
	Enabled  bool   `toml:"enabled" env:"QUIPU_DEMO_ENABLED"`
	BannerEN string `toml:"banner_en" env:"QUIPU_DEMO_BANNER_EN"`
	BannerZH string `toml:"banner_zh" env:"QUIPU_DEMO_BANNER_ZH"`
	// Username and Password are optional public demo account credentials
	// displayed in the Web UI banner and login screen when Enabled is true.
	Username string `toml:"username" env:"QUIPU_DEMO_USERNAME"`
	Password string `toml:"password" env:"QUIPU_DEMO_PASSWORD"`
}

func defaultDemo() DemoConfig {
	return DemoConfig{
		BannerEN: DefaultDemoBannerEN,
		BannerZH: DefaultDemoBannerZH,
	}
}

func (d *DemoConfig) normalize() {
	d.BannerEN = strings.TrimSpace(d.BannerEN)
	if d.BannerEN == "" {
		d.BannerEN = DefaultDemoBannerEN
	}
	d.BannerZH = strings.TrimSpace(d.BannerZH)
	if d.BannerZH == "" {
		d.BannerZH = DefaultDemoBannerZH
	}
	d.Username = strings.TrimSpace(d.Username)
}
