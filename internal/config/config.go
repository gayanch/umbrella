// Package config loads, defaults and validates umbrella's TOML
// configuration (docs/configuration.md). It is the schema-of-record for
// providers, the analysis engine, build behavior and hooks.
//
// Precedence of locations (docs/configuration.md):
//
//	--config PATH   highest (the caller passes the resolved path)
//	$UMBRELLA_CONFIG
//	~/.config/umbrella/config.toml   default
//
// Unknown keys are collected as warnings, not errors; anything that would
// make analysis less safe (unreadable prompt override, unknown event,
// unresolved provider reference) is an error — fail closed.
package config

import "time"

// Duration is a TOML string like "180s". The zero value means "unset" and
// is filled with defaults after decoding.
type Duration time.Duration

// UnmarshalText implements encoding.TextUnmarshaler; an empty string leaves
// the value unset.
func (d *Duration) UnmarshalText(text []byte) error {
	s := string(text)
	if s == "" {
		return nil
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

// D returns the wrapped time.Duration.
func (d Duration) D() time.Duration { return time.Duration(d) }

// String implements fmt.Stringer with Go duration syntax ("2m0s").
func (d Duration) String() string { return time.Duration(d).String() }

// Provider is one OpenAI-compatible analysis endpoint.
type Provider struct {
	BaseURL     string            `toml:"base_url"`
	Model       string            `toml:"model"`
	APIKey      string            `toml:"api_key"`     // inline, discouraged
	APIKeyEnv   string            `toml:"api_key_env"` // name of the env var holding the key
	Temperature *float64          `toml:"temperature"`
	Timeout     Duration          `toml:"timeout"`
	MaxTokens   *int              `toml:"max_tokens"`
	JSONMode    bool              `toml:"json_mode"`
	Headers     map[string]string `toml:"headers"`
}

// Analysis holds the hook engine's knobs.
type Analysis struct {
	Timeout    Duration `toml:"timeout"`
	Parallel   bool     `toml:"parallel"`
	Truncation int      `toml:"truncation"`
}

// Build holds makepkg behavior.
type Build struct {
	MakepkgFlags []string `toml:"makepkg_flags"`
	KeepBuildDir bool     `toml:"keep_build_dir"`
}

// Hook is one analysis hook bound to exactly one event.
type Hook struct {
	Name         string `toml:"name"`
	Event        string `toml:"event"`
	Provider     string `toml:"provider"` // "" → default_provider
	Mode         string `toml:"mode"`     // "" → advisory
	SystemPrompt string `toml:"system_prompt"`
	Enabled      *bool  `toml:"enabled"` // nil → true
}

// IsActive reports whether the hook runs (enabled defaults to true).
func (h Hook) IsActive() bool { return h.Enabled == nil || *h.Enabled }

// IsGate reports the hook mode: gate, or advisory when unset.
func (h Hook) IsGate() bool { return h.Mode == "gate" }

// Config is the parsed configuration.
type Config struct {
	DefaultProvider string              `toml:"default_provider"`
	Providers       map[string]Provider `toml:"providers"`
	Analysis        Analysis            `toml:"analysis"`
	Build           Build               `toml:"build"`
	Hooks           []Hook              `toml:"hooks"`

	// Warnings are non-fatal observations from loading: unknown keys,
	// discouraged practices. The UI surfaces them; they never block.
	Warnings []string `toml:"-"`
}

// applyDefaults fills unset values with the documented defaults
// (docs/configuration.md): analysis timeout 120s and truncation 20000,
// provider timeout 120s and temperature 0.2, the example makepkg flags,
// advisory mode and enabled hooks.
func (c *Config) applyDefaults() {
	if c.Analysis.Timeout == 0 {
		c.Analysis.Timeout = Duration(120 * time.Second)
	}
	if c.Analysis.Truncation == 0 {
		c.Analysis.Truncation = 20000
	}
	if len(c.Build.MakepkgFlags) == 0 {
		c.Build.MakepkgFlags = []string{"--syncdeps", "--rmdeps", "--noconfirm"}
	}
	for name, p := range c.Providers {
		if p.Timeout == 0 {
			p.Timeout = Duration(120 * time.Second)
		}
		if p.Temperature == nil {
			t := 0.2
			p.Temperature = &t
		}
		c.Providers[name] = p
	}
	for i := range c.Hooks {
		if c.Hooks[i].Mode == "" {
			c.Hooks[i].Mode = "advisory"
		}
	}
}

// Provider returns the named provider.
func (c *Config) Provider(name string) (Provider, bool) {
	p, ok := c.Providers[name]
	return p, ok
}

// ResolveProvider returns the provider a hook would use: its own name, or
// default_provider when the hook omits one.
func (c *Config) ResolveProvider(h Hook) (Provider, error) {
	name := h.Provider
	if name == "" {
		name = c.DefaultProvider
	}
	if name == "" {
		return Provider{}, &ReferenceError{What: "hook " + h.Name, Why: "no provider and no default_provider"}
	}
	p, ok := c.Providers[name]
	if !ok {
		return Provider{}, &ReferenceError{What: "hook " + h.Name, Why: "provider " + name + " is not defined"}
	}
	return p, nil
}

// ReferenceError reports a dangling config reference; it exists so callers
// can distinguish schema errors from I/O problems.
type ReferenceError struct {
	What string // the referencing entity, e.g. "hook source-origin"
	Why  string // the dangling reference
}

func (e *ReferenceError) Error() string { return "config: " + e.What + ": " + e.Why }
