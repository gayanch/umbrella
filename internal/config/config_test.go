package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// loadValid loads testdata/valid.toml; the file's system_prompt paths are
// relative to the testdata dir, so chdir there for the duration.
func loadValid(t *testing.T) *Config {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir("testdata"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(wd) })

	cfg, err := Load("valid.toml")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return cfg
}

func TestLoadValid(t *testing.T) {
	cfg := loadValid(t)

	if cfg.DefaultProvider != "local" {
		t.Errorf("DefaultProvider = %q", cfg.DefaultProvider)
	}
	if len(cfg.Providers) != 2 {
		t.Fatalf("providers = %d, want 2", len(cfg.Providers))
	}
	if len(cfg.Warnings) != 0 {
		t.Errorf("warnings = %v, want none", cfg.Warnings)
	}

	cloud := cfg.Providers["cloud"]
	if cloud.BaseURL != "https://api.openai.com/v1" || cloud.Model != "gpt-4o-mini" {
		t.Errorf("cloud provider = %+v", cloud)
	}
	if cloud.Temperature == nil || *cloud.Temperature != 0.2 {
		t.Errorf("cloud temperature = %v, want 0.2", cloud.Temperature)
	}
	if cloud.MaxTokens == nil || *cloud.MaxTokens != 4096 {
		t.Errorf("cloud max_tokens = %v, want 4096", cloud.MaxTokens)
	}
	if cloud.Headers["X-Custom"] != "value" {
		t.Errorf("cloud headers = %v", cloud.Headers)
	}
	if cloud.Timeout.D() != 120*time.Second {
		t.Errorf("cloud timeout = %v, want default 120s", cloud.Timeout)
	}

	if len(cfg.Hooks) != 3 {
		t.Fatalf("hooks = %d, want 3", len(cfg.Hooks))
	}
	if cfg.Hooks[1].Provider != "" {
		t.Errorf("source-origin provider = %q, want omitted", cfg.Hooks[1].Provider)
	}
	if !cfg.Hooks[1].IsGate() {
		t.Error("source-origin should be gate mode")
	}
	if cfg.Hooks[0].IsGate() {
		t.Error("pkgbuild-review should be advisory")
	}

	// defaults are applied to hooks too
	if cfg.Hooks[0].Mode != "advisory" {
		t.Errorf("hook mode = %q, want advisory", cfg.Hooks[0].Mode)
	}
}

func TestLoadDefaults(t *testing.T) {
	// A minimal config: defaults fill everything the docs specify.
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	body := `
default_provider = "local"
[providers.local]
base_url = "http://127.0.0.1:11434/v1"
model = "m"
[[hooks]]
name = "h"
event = "pkgbuild"
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Analysis.Timeout.D() != 120*time.Second {
		t.Errorf("analysis timeout = %v, want 120s", cfg.Analysis.Timeout)
	}
	if cfg.Analysis.Truncation != 20000 {
		t.Errorf("truncation = %d, want 20000", cfg.Analysis.Truncation)
	}
	if !reflect.DeepEqual(cfg.Build.MakepkgFlags, []string{"--syncdeps", "--rmdeps", "--noconfirm"}) {
		t.Errorf("makepkg flags = %v, want the documented defaults", cfg.Build.MakepkgFlags)
	}
	if cfg.Providers["local"].Timeout.D() != 120*time.Second {
		t.Error("provider timeout default not applied")
	}
	if *cfg.Providers["local"].Temperature != 0.2 {
		t.Error("provider temperature default not applied")
	}
	if !cfg.Hooks[0].IsActive() {
		t.Error("hooks default to enabled")
	}
}

func TestUnknownKeysWarn(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	body := `
default_provider = "local"
[providers.local]
base_url = "http://127.0.0.1:11434/v1"
model = "m"
tempreture = 0.9
[[hooks]]
name = "h"
event = "pkgbuild"
mood = "gate"
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v (unknown keys are warnings, not errors)", err)
	}
	if len(cfg.Warnings) != 2 {
		t.Fatalf("warnings = %v, want 2", cfg.Warnings)
	}
	for _, w := range cfg.Warnings {
		if !strings.HasPrefix(w, "unknown config key:") {
			t.Errorf("warning %q lacks the standard prefix", w)
		}
	}
}

func TestPathNotFound(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "nope.toml"))
	if err == nil || !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestPathPrecedence(t *testing.T) {
	t.Setenv("UMBRELLA_CONFIG", "/env/config.toml")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir()) // keep the default off $HOME

	p, err := Path("")
	if err != nil || p != "/env/config.toml" {
		t.Errorf("Path(\"\") = %q, %v; want env override", p, err)
	}
	p, _ = Path("/flag/config.toml")
	if p != "/flag/config.toml" {
		t.Errorf("Path(override) = %q, want the override", p)
	}

	os.Unsetenv("UMBRELLA_CONFIG")
	p, err = Path("")
	if err != nil {
		t.Fatalf("Path: %v", err)
	}
	if want := filepath.Join(t.TempDir(), "unused"); p != filepath.Dir(want) {
		// compare against the XDG root, not the full joined path
		if !strings.HasPrefix(p, os.Getenv("XDG_CONFIG_HOME")) {
			t.Errorf("Path(\"\") = %q, want under XDG_CONFIG_HOME", p)
		}
	}
	if !strings.HasSuffix(p, filepath.Join("umbrella", "config.toml")) {
		t.Errorf("Path(\"\") = %q, want .../umbrella/config.toml", p)
	}
}

func TestValidationErrors(t *testing.T) {
	// Complete documents per case: root keys must precede any table header,
	// so "base + extra" concatenation would nest them wrongly.
	tests := map[string]string{
		"missing provider base_url": `
default_provider = "x"
[providers.x]
model = "m"
`,
		"missing provider model": `
[providers.x]
base_url = "https://x/v1"
`,
		"provider bad scheme": `
[providers.x]
base_url = "ftp://x/v1"
model = "m"
`,
		"dangling default_provider": `
default_provider = "ghost"
[providers.x]
base_url = "https://x/v1"
model = "m"
`,
		"hook dangling provider": `
default_provider = "x"
[providers.x]
base_url = "https://x/v1"
model = "m"
[[hooks]]
name = "h"
event = "pkgbuild"
provider = "ghost"
`,
		"hook no provider, no default": `
[providers.x]
base_url = "https://x/v1"
model = "m"
[[hooks]]
name = "h"
event = "pkgbuild"
`,
		"hook no provider, empty providers": `
[[hooks]]
name = "h"
event = "pkgbuild"
`,
		"hook unknown event": `
default_provider = "x"
[providers.x]
base_url = "https://x/v1"
model = "m"
[[hooks]]
name = "h"
event = "nonsense"
`,
		"hook unknown mode": `
default_provider = "x"
[providers.x]
base_url = "https://x/v1"
model = "m"
[[hooks]]
name = "h"
event = "pkgbuild"
mode = "yolo"
`,
		"duplicate hook names": `
default_provider = "x"
[providers.x]
base_url = "https://x/v1"
model = "m"
[[hooks]]
name = "h"
event = "pkgbuild"
[[hooks]]
name = "h"
event = "sources"
`,
		"missing system_prompt file": `
default_provider = "x"
[providers.x]
base_url = "https://x/v1"
model = "m"
[[hooks]]
name = "h"
event = "pkgbuild"
system_prompt = "/nonexistent/prompt.tmpl"
`,
		"negative truncation": `
analysis.truncation = -5
default_provider = "x"
[providers.x]
base_url = "https://x/v1"
model = "m"
`,
		"zero max_tokens": `
[providers.x]
base_url = "https://x/v1"
model = "m"
max_tokens = 0
`,
	}
	for name, body := range tests {
		dir := t.TempDir()
		path := filepath.Join(dir, "config.toml")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); err == nil {
			t.Errorf("%s: Load succeeded, want validation error", name)
		}
	}
}

func TestBadDuration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	body := `[providers.x]
base_url = "https://x/v1"
model = "m"
timeout = "soonish"
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "soonish") {
		t.Errorf("err = %v, want duration parse error", err)
	}
}

func TestBadTOML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte("this is ][ not toml"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("Load succeeded on garbage")
	}
}

func TestWarnings(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	body := `
default_provider = "x"
[providers.x]
base_url = "https://x/v1"
model = "m"
api_key = "sk-inline-discouraged"
[[hooks]]
name = "future"
event = "files"
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v (v0.2 event is a warning, not an error)", err)
	}
	var haveInline, haveV02 bool
	for _, w := range cfg.Warnings {
		haveInline = haveInline || strings.Contains(w, "api_key")
		haveV02 = haveV02 || strings.Contains(w, `"files"`)
	}
	if !haveInline || !haveV02 {
		t.Errorf("warnings = %v, want inline-key and v0.2-event notes", cfg.Warnings)
	}
}

func TestSystemPromptExpansion(t *testing.T) {
	// A ~ prompt path that exists resolves and validates; one that does not
	// exist still fails with the expanded path in the message.
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, "umbrella", "prompts"), 0o700); err != nil {
		t.Fatal(err)
	}
	prompt := filepath.Join(home, "umbrella", "prompts", "mine.tmpl")
	if err := os.WriteFile(prompt, []byte("template"), 0o600); err != nil {
		t.Fatal(err)
	}

	body := `
default_provider = "x"
[providers.x]
base_url = "https://x/v1"
model = "m"
[[hooks]]
name = "h"
event = "pkgbuild"
system_prompt = "~/umbrella/prompts/mine.tmpl"
[[hooks]]
name = "h2"
event = "sources"
system_prompt = "~/umbrella/prompts/missing.tmpl"
`
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if err == nil {
		t.Fatal("Load succeeded, want missing-prompt error")
	}
	if !strings.Contains(err.Error(), "missing.tmpl") {
		t.Errorf("err = %v, want the expanded path in the message", err)
	}
	// the existing one validated: the error names only the missing file
	if strings.Contains(err.Error(), "mine.tmpl") {
		t.Errorf("err = %v, existing prompt should not be flagged", err)
	}
}

func TestResolveProvider(t *testing.T) {
	cfg := loadValid(t)

	p, err := cfg.ResolveProvider(cfg.Hooks[1]) // source-origin, no provider
	if err != nil {
		t.Fatalf("ResolveProvider: %v", err)
	}
	if p.Model != "qwen2.5-coder:14b" {
		t.Errorf("model = %q, want default provider's", p.Model)
	}
	p, err = cfg.ResolveProvider(cfg.Hooks[2]) // update-diff names cloud
	if err != nil {
		t.Fatalf("ResolveProvider: %v", err)
	}
	if p.Model != "gpt-4o-mini" {
		t.Errorf("model = %q, want gpt-4o-mini", p.Model)
	}
}

func TestResolveProviderErrors(t *testing.T) {
	cfg := &Config{Hooks: []Hook{{Name: "h", Event: "pkgbuild"}}}
	_, err := cfg.ResolveProvider(cfg.Hooks[0])
	var ref *ReferenceError
	if !errors.As(err, &ref) {
		t.Fatalf("err = %v, want ReferenceError", err)
	}
	if !strings.Contains(ref.Why, "no provider") {
		t.Errorf("why = %q", ref.Why)
	}
}
