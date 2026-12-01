package hook

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

// Profile is a named server in client.toml ([profiles.<name>]), written by
// `quipu login`. One machine can use several Quipu servers (a personal and
// a team one); `profile` at the top selects the current one.
type Profile struct {
	ServerURL string `toml:"server_url"`
	APIKey    string `toml:"api_key,omitempty"`
	// Keys holds per-harness keys, as the top-level [keys].
	Keys map[string]string `toml:"keys,omitempty"`
	// Informational, from `quipu login`.
	AgentID   string `toml:"agent_id,omitempty"`
	AgentName string `toml:"agent_name,omitempty"`
	Username  string `toml:"username,omitempty"`
	KeyID     string `toml:"key_id,omitempty"`
	LoggedIn  string `toml:"logged_in,omitempty"`
}

// ProfileEnv selects a profile for one process, overriding client.toml's
// `profile`.
const ProfileEnv = "QUIPU_PROFILE"

// ClientConfigPath is <home>/client.toml.
func ClientConfigPath(home string) string { return filepath.Join(home, ClientFile) }

// LoadClientConfig reads <home>/client.toml (an empty config when missing).
func LoadClientConfig(home string) (*ClientConfig, error) {
	var cc ClientConfig
	b, err := os.ReadFile(ClientConfigPath(home))
	if errors.Is(err, os.ErrNotExist) {
		return &cc, nil
	}
	if err != nil {
		return nil, err
	}
	if _, err := toml.Decode(string(b), &cc); err != nil {
		return nil, fmt.Errorf("%s: %w", ClientConfigPath(home), err)
	}
	return &cc, nil
}

// SaveClientConfig writes <home>/client.toml with mode 0600.
func SaveClientConfig(home string, cc *ClientConfig) (string, error) {
	path := ClientConfigPath(home)
	if err := os.MkdirAll(home, 0o700); err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("# Quipu client settings (written by `quipu install` and `quipu login`). Keep this file private.\n")
	if err := toml.NewEncoder(&b).Encode(cc); err != nil {
		return "", err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o600); err != nil {
		return "", err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return "", err
	}
	return path, os.Rename(tmp, path)
}

// ActiveProfile returns the name and the profile in use: $QUIPU_PROFILE,
// else client.toml's `profile`. It returns "", nil when none is selected
// (the top-level server_url and keys apply), and an error when the
// selected profile does not exist.
func (cc *ClientConfig) ActiveProfile(getenv func(string) string) (string, *Profile, error) {
	name := ""
	if getenv != nil {
		name = strings.TrimSpace(getenv(ProfileEnv))
	}
	if name == "" {
		name = strings.TrimSpace(cc.Profile)
	}
	if name == "" {
		return "", nil, nil
	}
	p, ok := cc.Profiles[name]
	if !ok || p == nil {
		return name, nil, fmt.Errorf("profile %q is not defined in client.toml (quipu profile list)", name)
	}
	return name, p, nil
}

// ProfileNames lists the profiles, sorted.
func (cc *ClientConfig) ProfileNames() []string {
	names := make([]string, 0, len(cc.Profiles))
	for n := range cc.Profiles {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// ValidProfileName checks a profile name (a TOML bare key is safest).
func ValidProfileName(name string) error {
	if name == "" || len(name) > 64 {
		return errors.New("profile name must be 1-64 characters")
	}
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return fmt.Errorf("profile name %q: use letters, digits, '.', '-' and '_'", name)
		}
	}
	return nil
}

// SetHarnessKey stores a harness's key in the active profile, or at the top
// level when no profile is active (used by `quipu install`).
func (cc *ClientConfig) SetHarnessKey(getenv func(string) string, server, h, key string) error {
	_, p, err := cc.ActiveProfile(getenv)
	if err != nil {
		return err
	}
	if p != nil {
		if p.Keys == nil {
			p.Keys = map[string]string{}
		}
		p.Keys[h] = key
		if p.APIKey == "" {
			p.APIKey = key
		}
		if server != "" && p.ServerURL == "" {
			p.ServerURL = server
		}
		return nil
	}
	if server != "" {
		cc.ServerURL = server
	}
	if cc.Keys == nil {
		cc.Keys = map[string]string{}
	}
	cc.Keys[h] = key
	if cc.APIKey == "" {
		cc.APIKey = key
	}
	return nil
}
