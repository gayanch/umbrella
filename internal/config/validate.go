package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"sort"
)

// EventIDs are the hook events (docs/hooks.md). build-log and files are
// planned for v0.2 (docs/roadmap.md) — accepted in configs, warned about,
// and never fired by this version's pipeline.
var (
	EventIDs = map[string]string{
		"pkgbuild":  "v0.1",
		"sources":   "v0.1",
		"diff":      "v0.1",
		"build-log": "v0.2",
		"files":     "v0.2",
	}
	ModeIDs = map[string]bool{"advisory": true, "gate": true}
)

// validate checks the loaded config against docs/configuration.md's rules.
// It returns errors (fatal, exit code 3) and appends warnings to
// Config.Warnings. Deterministic: providers and hooks in name/index order.
func (c *Config) validate() []error {
	var errs []error

	for _, name := range sortedProviderNames(c.Providers) {
		p := c.Providers[name]
		if p.BaseURL == "" {
			errs = append(errs, fmt.Errorf("config: provider %q: base_url is required", name))
		} else if u, err := url.Parse(p.BaseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			errs = append(errs, fmt.Errorf("config: provider %q: base_url %q is not an absolute http(s) URL", name, p.BaseURL))
		}
		if p.Model == "" {
			errs = append(errs, fmt.Errorf("config: provider %q: model is required", name))
		}
		if p.MaxTokens != nil && *p.MaxTokens <= 0 {
			errs = append(errs, fmt.Errorf("config: provider %q: max_tokens must be positive", name))
		}
		if p.Timeout != 0 && p.Timeout.D() <= 0 {
			errs = append(errs, fmt.Errorf("config: provider %q: timeout must be positive", name))
		}
		if p.APIKey != "" && p.APIKeyEnv != "" {
			c.warnf("provider %q: both api_key and api_key_env are set; the inline api_key wins", name)
		} else if p.APIKey != "" {
			c.warnf("provider %q: api_key inline; prefer api_key_env — secrets belong in the environment", name)
		}
	}

	if c.DefaultProvider != "" {
		if _, ok := c.Providers[c.DefaultProvider]; !ok {
			errs = append(errs, fmt.Errorf("config: default_provider %q is not defined", c.DefaultProvider))
		}
	}

	seenNames := map[string]bool{}
	for i, h := range c.Hooks {
		where := fmt.Sprintf("hooks[%d]", i)
		if h.Name == "" {
			errs = append(errs, fmt.Errorf("config: %s: name is required", where))
			where = fmt.Sprintf("hooks[%d] (unnamed)", i)
		} else {
			where = fmt.Sprintf("hook %q", h.Name)
			if seenNames[h.Name] {
				errs = append(errs, fmt.Errorf("config: duplicate hook name %q", h.Name))
			}
			seenNames[h.Name] = true
		}
		if h.Event == "" {
			errs = append(errs, fmt.Errorf("config: %s: event is required", where))
		} else if version, ok := EventIDs[h.Event]; !ok {
			errs = append(errs, fmt.Errorf("config: %s: unknown event %q", where, h.Event))
		} else if version == "v0.2" {
			c.warnf("%s: event %q is planned for v0.2; this hook will never fire in this version", where, h.Event)
		}
		if !ModeIDs[h.Mode] {
			errs = append(errs, fmt.Errorf("config: %s: unknown mode %q (want advisory or gate)", where, h.Mode))
		}
		if _, err := c.ResolveProvider(h); err != nil {
			errs = append(errs, fmt.Errorf("config: %s: %s", where, refWhy(err)))
		}
		if h.SystemPrompt != "" {
			path, err := expandPath(h.SystemPrompt)
			if err != nil {
				errs = append(errs, fmt.Errorf("config: %s: %s", where, err))
			} else if err := checkReadable(path); err != nil {
				// A prompt override that cannot be read is an error, not a
				// warning: gate hooks must not silently run the shipped
				// prompt instead of the user's (fail closed, docs/prompts.md).
				errs = append(errs, fmt.Errorf("config: %s: system_prompt %s: %s", where, path, err))
			}
		}
	}

	if c.Analysis.Timeout != 0 && c.Analysis.Timeout.D() <= 0 {
		errs = append(errs, fmt.Errorf("config: analysis.timeout must be positive"))
	}
	if c.Analysis.Truncation < 0 {
		errs = append(errs, fmt.Errorf("config: analysis.truncation must not be negative"))
	}
	return errs
}

// refWhy extracts the human part of a ReferenceError.
func refWhy(err error) string {
	var ref *ReferenceError
	if errors.As(err, &ref) {
		return ref.Why
	}
	return err.Error()
}

// checkReadable opens the file to confirm existence and read permission.
func checkReadable(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err // "no such file" or "permission denied" — both are config errors
	}
	return f.Close()
}

// warnf appends a formatted warning.
func (c *Config) warnf(format string, args ...any) {
	c.Warnings = append(c.Warnings, fmt.Sprintf(format, args...))
}

func sortedProviderNames(providers map[string]Provider) []string {
	names := make([]string, 0, len(providers))
	for name := range providers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
