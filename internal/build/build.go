// Package build orchestrates makepkg and pacman (docs/architecture.md:
// internal/build). Umbrella never reimplements packaging logic; it runs
// the real tools, captures what they do, and never builds as root.
//
// The Runner abstraction (like vcs's and deps.PacmanSatisfier's) keeps
// every unit test free of real package operations.
package build

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Runner executes one command in dir ("": inherit). The default runner
// wraps exec and turns process exits into ExitError.
type Runner func(ctx context.Context, binary, dir string, args ...string) (stdout, stderr []byte, err error)

// ExitError is a process that ran and exited non-zero, with its stderr.
// Callers distinguish "not installed" (exit 1) from real failures by code.
type ExitError struct {
	Code   int
	Stderr string
}

func (e *ExitError) Error() string {
	s := strings.TrimSpace(excerpt(e.Stderr))
	if s == "" {
		return fmt.Sprintf("exit status %d", e.Code)
	}
	return fmt.Sprintf("exit status %d: %s", e.Code, s)
}

// ExitCode reports the exit code of an error, if it carries one.
func ExitCode(err error) (int, bool) {
	var ee *ExitError
	if errors.As(err, &ee) {
		return ee.Code, true
	}
	var xe *exec.ExitError
	if errors.As(err, &xe) {
		return xe.ExitCode(), true
	}
	return 0, false
}

// DefaultRun is the production Runner.
func DefaultRun(ctx context.Context, binary, dir string, args ...string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		var xe *exec.ExitError
		if errors.As(err, &xe) {
			return stdout.Bytes(), stderr.Bytes(), &ExitError{Code: xe.ExitCode(), Stderr: stderr.String()}
		}
	}
	return stdout.Bytes(), stderr.Bytes(), err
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

// excerptStderr caps stderr bytes for error messages.
func excerptStderr(stderr []byte) string {
	return excerpt(strings.TrimSpace(string(stderr)))
}

// tail returns the last n lines of a log.
func tail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// fileExists is the os.Stat dance, error-free.
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
