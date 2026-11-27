// Package vcs fetches AUR package repositories (docs/architecture.md:
// internal/vcs). It clones https://aur.archlinux.org/<pkgbase>.git into the
// cache; existing clones are updated with fetch + hard reset, so the tree
// always matches the remote. The cache is disposable — `--clean` forces a
// fresh clone, and nothing user-made lives there.
package vcs

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// AURGitBase is the official AUR git endpoint.
const AURGitBase = "https://aur.archlinux.org"

// Runner executes a git command in dir. The default uses os/exec; tests
// substitute fakes, like deps.Satisfier's runner.
type Runner func(ctx context.Context, binary, dir string, args ...string) (stdout, stderr []byte, err error)

// Repo is one cache of AUR package repositories.
type Repo struct {
	// Binary is the git executable; "" means "git".
	Binary string
	// Cache is the cache root; repositories live at <Cache>/aur/<pkg>.
	Cache string
	// Base is the git endpoint root; overridable for tests.
	Base string
	// Run overrides command execution for tests.
	Run Runner
}

// New returns a Repo rooted at cache.
func New(cache string) *Repo {
	return &Repo{Cache: cache, Base: AURGitBase}
}

// Dir is where pkg's repository lives (or will live).
func (r *Repo) Dir(pkg string) string {
	return filepath.Join(r.Cache, "aur", pkg)
}

// Exists reports whether pkg already has a clone in the cache.
func (r *Repo) Exists(pkg string) bool {
	_, err := os.Stat(filepath.Join(r.Dir(pkg), ".git"))
	return err == nil
}

// checkName rejects anything that is not a plain package name before it
// can reach a path or a URL — fail closed on input shape.
func checkName(pkg string) error {
	if pkg == "" || pkg == "." || pkg == ".." ||
		strings.ContainsAny(pkg, `/\`) || strings.Contains(pkg, "\x00") {
		return fmt.Errorf("vcs: invalid package name %q", pkg)
	}
	return nil
}

// Fetch ensures pkg's repository is present and current, returning its
// directory. A fresh name is cloned; an existing clone is updated with
// fetch + hard reset + clean, discarding anything not on the remote —
// the cache holds no user work.
func (r *Repo) Fetch(ctx context.Context, pkg string) (string, error) {
	if err := checkName(pkg); err != nil {
		return "", err
	}
	dir := r.Dir(pkg)

	if r.Exists(pkg) {
		// Hard reset to FETCH_HEAD rather than pull --ff-only: the AUR
		// does rebase/force-push history, and a diverged cache would turn
		// every update into a user-facing error for no safety gain.
		if _, stderr, err := r.run(ctx, dir, "fetch", "origin"); err != nil {
			return "", fmt.Errorf("vcs: fetch %s: %w: %s", pkg, err, excerpt(stderr))
		}
		if _, stderr, err := r.run(ctx, dir, "reset", "--hard", "FETCH_HEAD"); err != nil {
			return "", fmt.Errorf("vcs: reset %s: %w: %s", pkg, err, excerpt(stderr))
		}
		if _, stderr, err := r.run(ctx, dir, "clean", "-fdx"); err != nil {
			return "", fmt.Errorf("vcs: clean %s: %w: %s", pkg, err, excerpt(stderr))
		}
		return dir, nil
	}

	url := r.Base + "/" + pkg + ".git"
	if _, stderr, err := r.run(ctx, "", "clone", url, dir); err != nil {
		return "", fmt.Errorf("vcs: clone %s: %w: %s", url, err, excerpt(stderr))
	}
	return dir, nil
}

// Clean removes pkg's clone entirely (umbrella cache clean --aur, --clean
// flag support).
func (r *Repo) Clean(pkg string) error {
	if err := checkName(pkg); err != nil {
		return err
	}
	return os.RemoveAll(r.Dir(pkg))
}

// run executes one git command through the injected or default runner.
// dir "" runs in the current working directory (commands that name the
// repository via arguments or -C themselves).
func (r *Repo) run(ctx context.Context, dir string, args ...string) ([]byte, []byte, error) {
	binary := r.Binary
	if binary == "" {
		binary = "git"
	}
	if dir != "" {
		args = append([]string{"-C", dir}, args...)
	}
	if r.Run != nil {
		return r.Run(ctx, binary, dir, args...)
	}
	cmd := exec.CommandContext(ctx, binary, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

// excerpt caps an error's stderr at one line, 256 bytes.
func excerpt(stderr []byte) string {
	s := strings.TrimSpace(string(stderr))
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 256 {
		s = s[:256]
	}
	return s
}

// DefaultCacheRoot resolves the cache root: $UMBRELLA_CACHE_DIR, else the
// user cache directory + /umbrella (docs/architecture.md).
func DefaultCacheRoot() (string, error) {
	if env := os.Getenv("UMBRELLA_CACHE_DIR"); env != "" {
		return env, nil
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("vcs: resolve user cache dir: %w", err)
	}
	return filepath.Join(base, "umbrella"), nil
}
