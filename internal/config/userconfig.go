package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/Carudy/pai/internal/paths"
	"github.com/Carudy/pai/internal/provider"
)

func LoadUserConfig() (*UserConfig, error) {
	cfgDir := paths.ConfigDir()
	if cfgDir == "" {
		return nil, fmt.Errorf("cannot determine the config directory (no home directory or XDG_CONFIG_HOME)")
	}
	cfg := defaultConfig()

	// ── config.toml (basic settings) ───────────────────────────────────────
	var raw tomlConfig
	if err := loadTOML(filepath.Join(cfgDir, "config.toml"), &raw); err != nil {
		return nil, err
	}
	cfg.fromTOML(&raw)

	// ── env API keys ──────────────────────────────────────────────────────
	mergeEnvAPIKeys(cfg)

	// ── resolve provider & model from "provider:model" string ────────────
	cfg.SetModel(cfg.DefaultModel)

	return cfg, nil
}

// Path returns the location of the user's config.toml.
func Path() string {
	dir := paths.ConfigDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "config.toml")
}

// SetModel sets DefaultModel and re-derives the Provider/Model pair from its
// "provider:model" form. A bare value with no colon is treated as the provider
// name with an empty model.
func (cfg *UserConfig) SetModel(s string) {
	cfg.DefaultModel = s
	providerName, model, found := strings.Cut(s, ":")
	cfg.Provider = providerName
	if found {
		cfg.Model = model
	} else {
		cfg.Model = ""
	}
}

// loadTOML reads a TOML file into dst. Missing files are silently ignored.
func loadTOML(path string, dst any) error {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("failed to read %s: %w", path, err)
	}
	if err := toml.Unmarshal(data, dst); err != nil {
		return fmt.Errorf("failed to parse %s: %w", path, err)
	}
	return nil
}

// roleExtra is the parsed shape of a role's entry in role-extra.toml.
type roleExtra struct {
	Text  string   `toml:"text"`
	Tools []string `toml:"tools"`
}

// allRolesKey is the reserved entry applied to every role.
//
// A user's standing preferences (how to answer, what to check before finishing)
// are not about one role, and repeating them under each role name drifts the moment
// a new role is added. The key is deliberately not a valid role name: role files are
// <name>.toml and this one has a hyphen, so it can never be shadowed by a custom
// role that happens to be called "all roles".
const allRolesKey = "all-roles"

// mergeRoleExtra joins the all-roles entry with the role's own, all-roles first so
// a role can still refine or restate what the general entry said. Tools are
// de-duplicated in order; a repeated name would otherwise render twice in the tail.
func mergeRoleExtra(all, own roleExtra) roleExtra {
	out := roleExtra{Text: joinExtra(all.Text, own.Text)}
	seen := make(map[string]bool, len(all.Tools)+len(own.Tools))
	for _, group := range [][]string{all.Tools, own.Tools} {
		for _, name := range group {
			if !seen[name] {
				seen[name] = true
				out.Tools = append(out.Tools, name)
			}
		}
	}
	return out
}

// joinExtra keeps each section separately marked so a reader can tell the general
// preferences from the role's own words; concatenating them would read as one
// contradictory paragraph.
func joinExtra(all, own string) string {
	all, own = strings.TrimSpace(all), strings.TrimSpace(own)
	switch {
	case all == "" && own == "":
		return ""
	case all == "":
		return own
	case own == "":
		return all
	}
	return all + "\n\n" + own
}

// LoadRoleExtra reads ~/.config/pai/role-extra.toml and returns the extra intro
// text for roleName (empty when unset). The text is appended to the role's intro.
func LoadRoleExtra(roleName string) (string, error) {
	text, _, err := LoadRoleExtraEntry(roleName)
	return text, err
}

// RoleExtraPath returns the role-extra file: prompts/role-extra.toml (the
// grouped location, beside prompts/sessions/), falling back to the legacy root
// role-extra.toml when only that exists. Empty when the config dir is unknown.
func RoleExtraPath() string {
	cfgDir := paths.ConfigDir()
	if cfgDir == "" {
		return ""
	}
	newPath := filepath.Join(cfgDir, "prompts", "role-extra.toml")
	if _, err := os.Stat(newPath); err == nil {
		return newPath
	}
	oldPath := filepath.Join(cfgDir, "role-extra.toml")
	if _, err := os.Stat(oldPath); err == nil {
		return oldPath
	}
	return newPath
}

// LoadRoleExtraEntry returns both the extra intro text and any tools the user
// added to the role. Tools are names resolved by prompts; a name still has to
// exist and is still bounded by the role's capability check.
func LoadRoleExtraEntry(roleName string) (string, []string, error) {
	path := RoleExtraPath()
	if path == "" {
		return "", nil, nil
	}

	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, fmt.Errorf("failed to read %s: %w", path, err)
	}
	var entries map[string]roleExtra
	if err := toml.Unmarshal(data, &entries); err != nil {
		return "", nil, fmt.Errorf("failed to parse %s: %w", path, err)
	}
	entry := mergeRoleExtra(entries[allRolesKey], entries[roleName])
	return entry.Text, entry.Tools, nil
}

func mergeEnvAPIKeys(cfg *UserConfig) {
	if cfg.ProvidersConfigs == nil {
		cfg.ProvidersConfigs = make(map[string]ProviderConfig)
	}
	for _, provider := range provider.BuiltinProviders {
		pc, exists := cfg.ProvidersConfigs[provider]
		if !exists {
			pc = ProviderConfig{}
		}
		if pc.APIKey != "" {
			continue
		}
		envKey := strings.ToUpper(provider) + "_API_KEY"
		if val := os.Getenv(envKey); val != "" {
			pc.APIKey = val
			cfg.ProvidersConfigs[provider] = pc
		}
	}
}
