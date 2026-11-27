package build

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Pacman runs the pacman operations umbrella needs (docs/architecture.md):
// batched repo dependency installs, archive installs/removals, and read
// only queries. Writes go through sudo; queries never do.
type Pacman struct {
	// Sudo is the privilege wrapper; "" means "sudo".
	Sudo string
	// Run overrides command execution for tests.
	Run Runner
}

// NewPacman returns a pacman handle using the default runner.
func NewPacman() *Pacman {
	return &Pacman{Run: DefaultRun}
}

// wrapper returns the sudo binary name for write operations.
func (p *Pacman) wrapper() string {
	if p.Sudo == "" {
		return "sudo"
	}
	return p.Sudo
}

// runner resolves the injected or default runner.
func (p *Pacman) runner() Runner {
	if p.Run != nil {
		return p.Run
	}
	return DefaultRun
}

// InstallRepoDeps performs the one batched `sudo pacman -S --needed`
// install of repository dependencies before any build (pipeline step 4).
// Expressions may carry version constraints ("foo>=1.2").
func (p *Pacman) InstallRepoDeps(ctx context.Context, exprs []string) error {
	if len(exprs) == 0 {
		return nil
	}
	args := append([]string{"pacman", "-S", "--needed", "--noconfirm"}, exprs...)
	_, stderr, err := p.runner()(ctx, p.wrapper(), "", args...)
	if err != nil {
		return fmt.Errorf("build: install repo dependencies: %w: %s", err, excerptStderr(stderr))
	}
	return nil
}

// InstallArchive installs a built package: `sudo pacman -U --noconfirm`.
func (p *Pacman) InstallArchive(ctx context.Context, path string) error {
	if path == "" {
		return errors.New("build: no package archive to install")
	}
	_, stderr, err := p.runner()(ctx, p.wrapper(), "", "pacman", "-U", "--noconfirm", "--", path)
	if err != nil {
		return fmt.Errorf("build: install %s: %w: %s", path, err, excerptStderr(stderr))
	}
	return nil
}

// Remove uninstalls packages with their unneeded dependencies
// (`sudo pacman -Rns --noconfirm`) — the `remove` command, including
// --orphans cleanup.
func (p *Pacman) Remove(ctx context.Context, pkgs []string) error {
	if len(pkgs) == 0 {
		return nil
	}
	args := append([]string{"pacman", "-Rns", "--noconfirm", "--"}, pkgs...)
	_, stderr, err := p.runner()(ctx, p.wrapper(), "", args...)
	if err != nil {
		return fmt.Errorf("build: remove: %w: %s", err, excerptStderr(stderr))
	}
	return nil
}

// Foreign lists foreign (non-repo) installed packages via `pacman -Qm`,
// one "name version" per line — the material for `list --foreign`,
// `update --all-foreign` and step-1 repo-package rejection.
func (p *Pacman) Foreign(ctx context.Context) (map[string]string, error) {
	stdout, stderr, err := p.runner()(ctx, "pacman", "", "-Qm")
	if err != nil {
		// pacman exits 1 without any output when the local database has
		// no foreign packages at all (a fresh system) — an empty result,
		// not a failure. Anything on stderr is a real error.
		if code, ok := ExitCode(err); ok && code == 1 &&
			len(stdout) == 0 && strings.TrimSpace(string(stderr)) == "" {
			return map[string]string{}, nil
		}
		return nil, fmt.Errorf("build: query foreign packages: %w", err)
	}
	return parseQm(string(stdout)), nil
}

// RepoHas reports whether a package exists in the configured repositories
// (`pacman -Si`): the pipeline's step-1 check that rejects repo-package
// names. Exit 1 with no surprise is "not in repos", not an error.
func (p *Pacman) RepoHas(ctx context.Context, name string) (bool, error) {
	_, _, err := p.runner()(ctx, "pacman", "", "-Si", name)
	if err == nil {
		return true, nil
	}
	if code, ok := ExitCode(err); ok && code == 1 {
		return false, nil
	}
	return false, fmt.Errorf("build: pacman -Si %s: %w", name, err)
}

// InstalledVersion returns the installed version of a package, or ok=false
// when it is not installed (`pacman -Q`).
func (p *Pacman) InstalledVersion(ctx context.Context, name string) (string, bool, error) {
	stdout, _, err := p.runner()(ctx, "pacman", "", "-Q", name)
	if err != nil {
		if code, ok := ExitCode(err); ok && code == 1 {
			return "", false, nil
		}
		return "", false, fmt.Errorf("build: pacman -Q %s: %w", name, err)
	}
	fields := strings.Fields(strings.TrimSpace(string(stdout)))
	if len(fields) < 2 {
		return "", false, fmt.Errorf("build: unexpected pacman -Q output for %s: %q", name, string(stdout))
	}
	return fields[1], true, nil
}

// parseQm turns `pacman -Qm` output into a name → version map.
func parseQm(out string) map[string]string {
	result := make(map[string]string)
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			result[fields[0]] = fields[1]
		}
	}
	return result
}
