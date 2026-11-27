package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func run(t *testing.T, args ...string) (int, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Run(args, &out, &errOut)
	return code, out.String() + errOut.String()
}

func TestVersion(t *testing.T) {
	code, text := run(t, "--version")
	if code != ExitOK {
		t.Errorf("code = %d, want %d", code, ExitOK)
	}
	if !strings.HasPrefix(text, "umbrella ") {
		t.Errorf("output %q does not start with version prefix", text)
	}
}

func TestNoCommand(t *testing.T) {
	code, _ := run(t)
	if code != ExitError {
		t.Errorf("code = %d, want %d", code, ExitError)
	}
}

func TestUnknownCommand(t *testing.T) {
	code, text := run(t, "nonsense")
	if code != ExitError {
		t.Errorf("code = %d, want %d", code, ExitError)
	}
	if !strings.Contains(text, `unknown command "nonsense"`) {
		t.Errorf("output %q missing unknown-command message", text)
	}
}

func TestAllCommandsDispatch(t *testing.T) {
	// every command exists and rejects empty invocations appropriately —
	// none may answer "not implemented" anymore. Env overrides keep the
	// loop away from the developer's real config, state and cache.
	t.Setenv("UMBRELLA_CONFIG", filepath.Join(t.TempDir(), "missing.toml"))
	t.Setenv("UMBRELLA_STATE_DIR", t.TempDir())
	t.Setenv("UMBRELLA_CACHE_DIR", t.TempDir())

	for name := range commands {
		code, text := run(t, name)
		if strings.Contains(text, "not implemented") {
			t.Errorf("%s: still a stub", name)
		}
		switch name {
		case "install", "remove", "info", "search", "hooks":
			if code != ExitError {
				t.Errorf("%s with no args: code = %d, want %d", name, code, ExitError)
			}
		case "update", "config", "doctor":
			// these load the (missing) config first: exit 3 is the correct
			// documented behavior, not a dispatch failure
			if code != ExitConfig && code != ExitError {
				t.Errorf("%s with no args: code = %d, want %d or %d", name, code, ExitConfig, ExitError)
			}
		case "list", "prompts", "cache":
			// deterministic outcomes even without a config; only the stub
			// check above matters here
		}
	}
}

func TestInstallWithoutConfig(t *testing.T) {
	// analysis commands require a config: missing file → exit 3
	t.Setenv("UMBRELLA_CONFIG", filepath.Join(t.TempDir(), "missing.toml"))
	t.Setenv("UMBRELLA_STATE_DIR", t.TempDir())
	t.Setenv("UMBRELLA_CACHE_DIR", t.TempDir())
	code, _ := run(t, "install", "app")
	if code != ExitConfig {
		t.Errorf("code = %d, want %d", code, ExitConfig)
	}
}

func TestConfigValidate(t *testing.T) {
	code, text := run(t, "--config", "testdata/valid.toml", "config", "validate")
	if code != ExitOK {
		t.Errorf("code = %d, text = %q", code, text)
	}
	if !strings.Contains(text, "valid") {
		t.Errorf("text = %q", text)
	}

	// invalid config → exit 3
	bad := filepath.Join(t.TempDir(), "bad.toml")
	if err := os.WriteFile(bad, []byte("[providers.x]\nmodel = \"m\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _ = run(t, "--config", bad, "config", "validate")
	if code != ExitConfig {
		t.Errorf("invalid config code = %d, want %d", code, ExitConfig)
	}
}

func TestConfigPath(t *testing.T) {
	explicit := filepath.Join(t.TempDir(), "c.toml")
	code, text := run(t, "--config", explicit, "config", "path")
	if code != ExitOK || !strings.Contains(text, explicit) {
		t.Errorf("code = %d, text = %q", code, text)
	}
}

func TestPromptsListAndExport(t *testing.T) {
	code, text := run(t, "prompts", "list")
	if code != ExitOK {
		t.Errorf("code = %d, text = %q", code, text)
	}
	for _, event := range []string{"pkgbuild", "sources", "diff"} {
		if !strings.Contains(text, event) {
			t.Errorf("prompts list missing %q: %q", event, text)
		}
	}

	outDir := t.TempDir()
	code, _ = run(t, "prompts", "export", "--all", "--out", outDir)
	if code != ExitOK {
		t.Errorf("export code = %d", code)
	}
	for _, event := range []string{"pkgbuild", "sources", "diff"} {
		if _, err := os.Stat(filepath.Join(outDir, event+".tmpl")); err != nil {
			t.Errorf("export missing %s: %v", event, err)
		}
	}
}

func TestHooksList(t *testing.T) {
	code, text := run(t, "--config", "testdata/valid.toml", "hooks", "list")
	if code != ExitOK {
		t.Errorf("code = %d, text = %q", code, text)
	}
	if !strings.Contains(text, "pkgbuild-review") || !strings.Contains(text, "update-diff") {
		t.Errorf("hooks list incomplete: %q", text)
	}
}

func TestCacheDir(t *testing.T) {
	t.Setenv("UMBRELLA_CACHE_DIR", "/explicit/cache")
	code, text := run(t, "cache", "dir")
	if code != ExitOK || !strings.Contains(text, "/explicit/cache") {
		t.Errorf("code = %d, text = %q", code, text)
	}
}
