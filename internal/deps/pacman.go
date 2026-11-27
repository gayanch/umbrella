package deps

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// PacmanSatisfier answers Satisfied via `pacman -T`, which applies version
// constraints and provides resolution exactly like makepkg would. It runs
// pacman without privileges — deptest does no writes.
type PacmanSatisfier struct {
	// Binary is the pacman executable; "" means "pacman".
	Binary string

	// Run overrides command execution for tests. When nil, os/exec is used.
	Run func(ctx context.Context, binary string, args []string) (stdout, stderr []byte, err error)
}

// Satisfied implements Satisfier. pacman -T prints the unsatisfied
// expressions on stdout and exits 127 when any are missing — that is the
// documented deptest convention (makepkg uses it), not a failure. Exit
// codes other than 0/127, or stderr output, mean the deptest itself
// failed, which is an error — never a guess about install state
// (fail-closed).
func (s PacmanSatisfier) Satisfied(ctx context.Context, exprs []string) ([]string, error) {
	if len(exprs) == 0 {
		return nil, nil
	}
	binary := s.Binary
	if binary == "" {
		binary = "pacman"
	}

	var stdout, stderr []byte
	var err error
	if s.Run != nil {
		stdout, stderr, err = s.Run(ctx, binary, append([]string{"-T"}, exprs...))
	} else {
		cmd := exec.CommandContext(ctx, binary, append([]string{"-T"}, exprs...)...)
		var out, errOut bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &errOut
		err = cmd.Run()
		stdout, stderr = out.Bytes(), errOut.Bytes()
	}
	if err != nil {
		code, ok := ExitCode(err)
		if !ok || (code != 0 && code != 127) {
			return nil, fmt.Errorf("deptest: %w: %s", err, excerpt(string(stderr)))
		}
		// exit 127 = "some targets are missing" — the answer, not an error
	}
	if text := strings.TrimSpace(string(stderr)); text != "" {
		return nil, fmt.Errorf("deptest: %s", text)
	}

	var missing []string
	for _, line := range strings.Split(string(stdout), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			missing = append(missing, line)
		}
	}
	return missing, nil
}

// ExitCode reports a process exit code, if the error carries one. It
// accepts both *exec.ExitError and any error with an ExitCode() int
// method, so fake runners can signal exit codes in tests.
func ExitCode(err error) (int, bool) {
	if ec, ok := err.(interface{ ExitCode() int }); ok {
		return ec.ExitCode(), true
	}
	return 0, false
}

// excerpt caps text at one line, 256 bytes.
func excerpt(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 256 {
		s = s[:256]
	}
	return s
}
