package cli

import (
	"bytes"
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

func TestStubCommandsReportNotImplemented(t *testing.T) {
	for _, c := range commands {
		code, text := run(t, c.name)
		if code != ExitError {
			t.Errorf("%s: code = %d, want %d", c.name, code, ExitError)
		}
		if !strings.Contains(text, "not implemented yet") {
			t.Errorf("%s: output %q missing not-implemented message", c.name, text)
		}
	}
}
