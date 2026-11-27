package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

// ErrNotFound reports that no config file exists at the resolved path.
// Callers decide per command whether that is fatal; analysis commands
// treat it as one (exit code 3, docs/cli.md).
var ErrNotFound = errors.New("config: file not found")

// Path resolves the config location by precedence: explicit override,
// $UMBRELLA_CONFIG, then the XDG user config dir.
func Path(override string) (string, error) {
	if override != "" {
		return override, nil
	}
	if env := os.Getenv("UMBRELLA_CONFIG"); env != "" {
		return env, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("config: resolve user config dir: %w", err)
	}
	return filepath.Join(base, "umbrella", "config.toml"), nil
}

// Load reads, decodes, defaults and validates the config at path. Any
// validation failure makes the whole load fail (exit code 3); unknown keys
// and discouraged practices are collected in Config.Warnings.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, path)
		}
		return nil, fmt.Errorf("config: read %s: %w", path, err)
	}

	cfg := &Config{}
	meta, err := toml.Decode(string(data), cfg)
	if err != nil {
		return nil, fmt.Errorf("config: %s: %w", path, err)
	}
	for _, key := range meta.Undecoded() {
		cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("unknown config key: %s", key))
	}

	cfg.applyDefaults()
	// Relative system_prompt paths are resolved against the config file's
	// directory — a config must not depend on the process CWD.
	if dir := filepath.Dir(path); dir != "." {
		for i, h := range cfg.Hooks {
			if h.SystemPrompt != "" && !strings.HasPrefix(h.SystemPrompt, "/") && !strings.HasPrefix(h.SystemPrompt, "~") {
				cfg.Hooks[i].SystemPrompt = filepath.Join(dir, h.SystemPrompt)
			}
		}
	}
	if errs := cfg.validate(); len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return cfg, nil
}

// expandPath makes ~ paths usable in system_prompt (and any future path
// key): a leading ~/ or ~\ resolves to the user's home directory.
func expandPath(path string) (string, error) {
	if path != "~" && !strings.HasPrefix(path, "~/") && !strings.HasPrefix(path, `~\`) {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("config: resolve home for %q: %w", path, err)
	}
	return filepath.Join(home, path[1:]), nil
}
