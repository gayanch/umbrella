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
// expressions on stdout; stderr means the deptest itself failed, which is
// an error — never a guess about install state (fail-closed).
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
		return nil, fmt.Errorf("pacman %s -T: %w", binary, err)
	}
	if text := strings.TrimSpace(string(stderr)); text != "" {
		return nil, fmt.Errorf("pacman %s -T: %s", binary, text)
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
