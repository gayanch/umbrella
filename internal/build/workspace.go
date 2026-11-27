package build

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Workspace is one package's makepkg working directory: a fresh copy of
// the fetched AUR repo (docs/architecture.md: ~/.cache/umbrella/build/).
// The copy keeps the cache clone pristine — the vcs fetch resets it, but
// building in place would leave untracked build output behind until the
// next fetch.
type Workspace struct {
	// Binary is the makepkg executable; "" means "makepkg".
	Binary string
	// Flags are makepkg flags from config build.makepkg_flags.
	Flags []string
	// Dir is the build directory for one package.
	Dir string
	// Run overrides command execution for tests.
	Run Runner
	// Euid overrides the root check for tests.
	Euid func() int
}

// NewWorkspace builds a workspace handle.
func NewWorkspace(dir string, flags []string) *Workspace {
	return &Workspace{Flags: flags, Dir: dir, Run: DefaultRun, Euid: os.Geteuid}
}

// Prepare (re)creates the build directory as a copy of src, excluding the
// .git directory — makepkg never needs it, and it can be large. An
// existing build directory is removed first: every build starts clean.
func (w *Workspace) Prepare(src string) error {
	if w.Dir == "" {
		return errors.New("build: no build directory configured")
	}
	if err := os.RemoveAll(w.Dir); err != nil {
		return fmt.Errorf("build: clear %s: %w", w.Dir, err)
	}
	if err := copyTree(src, w.Dir); err != nil {
		return fmt.Errorf("build: copy %s: %w", src, err)
	}
	return nil
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && path == filepath.Join(src, ".git") {
			return filepath.SkipDir
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			if err := os.MkdirAll(target, info.Mode().Perm()); err != nil {
				return err
			}
		case info.Mode()&fs.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			if err := os.Symlink(link, target); err != nil {
				return err
			}
		default:
			if err := copyFile(path, target, info.Mode().Perm()); err != nil {
				return err
			}
		}
		return nil
	})
}

func copyFile(src, dst string, mode fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

// Build runs makepkg in the build directory and returns the built package
// archive path and the build log path. makepkg never runs as root.
// The log captures stdout and stderr combined, whatever the outcome.
// pkg is the package name whose archive is wanted — one PKGBUILD can
// produce several (split packages, -debug symbols).
func (w *Workspace) Build(ctx context.Context, pkg string) (archive, logPath string, err error) {
	if w.Euid() == 0 {
		return "", "", errors.New("build: makepkg must never run as root")
	}
	if err := os.MkdirAll(w.Dir, 0o700); err != nil {
		return "", "", fmt.Errorf("build: create %s: %w", w.Dir, err)
	}

	binary := w.Binary
	if binary == "" {
		binary = "makepkg"
	}
	args := append([]string{}, w.Flags...)

	stdout, stderr, runErr := w.Run(ctx, binary, w.Dir, args...)

	// The log is a record, not a convenience: write it before judging the
	// outcome, and return its path even on failure.
	logPath = filepath.Join(w.Dir, "build.log")
	log := string(stdout)
	if len(stderr) > 0 {
		log += "\n--- stderr ---\n" + string(stderr)
	}
	if werr := os.WriteFile(logPath, []byte(log), 0o600); werr != nil {
		if runErr != nil {
			return "", logPath, fmt.Errorf("build: makepkg failed and log could not be written: %w (log error: %v)", runErr, werr)
		}
		return "", logPath, fmt.Errorf("build: write %s: %w", logPath, werr)
	}

	if runErr != nil {
		code := -1
		if c, ok := ExitCode(runErr); ok {
			code = c
		}
		return "", logPath, fmt.Errorf("build: makepkg exited %d (log: %s), last output:\n%s", code, logPath, tail(log, 20))
	}

	archive, err = w.findArchive(pkg)
	if err != nil {
		return "", logPath, err
	}
	return archive, logPath, nil
}

// findArchive picks the package archive makepkg produced for pkg. PKGEXT
// varies (.pkg.tar.zst, .pkg.tar.xz, ...), so the glob is open-ended.
//
// One PKGBUILD can produce several archives: split packages, plus — by
// default since makepkg 6.1 — a -debug symbols package that is written
// after the real ones. The newest artifact is therefore not necessarily
// the requested package, so an archive must be named
// <pkg>-<version>-<arch>. The exact version is not known here (VCS
// packages recompute it in pkgver()), so the rule is: the name must match
// pkg exactly and what follows must be [epoch:]pkgver-pkgrel — anything
// else (-debug, sibling splits) is rejected rather than guessed at.
func (w *Workspace) findArchive(pkg string) (string, error) {
	matches, err := filepath.Glob(filepath.Join(w.Dir, "*.pkg.tar.*"))
	if err != nil {
		return "", fmt.Errorf("build: scan for archive: %w", err)
	}
	// *.pkg.tar.* also matches signatures (.sig) and notes (.nb).
	var archives []string
	for _, m := range matches {
		if !strings.HasSuffix(m, ".sig") && !strings.HasSuffix(m, ".nb") {
			archives = append(archives, m)
		}
	}
	if len(archives) == 0 {
		return "", errors.New("build: makepkg produced no package archive")
	}

	var candidates []string
	for _, a := range archives {
		if versionPart(filepath.Base(a), pkg) != "" {
			candidates = append(candidates, a)
		}
	}
	if len(candidates) == 0 {
		names := make([]string, 0, len(archives))
		for _, a := range archives {
			names = append(names, filepath.Base(a))
		}
		return "", fmt.Errorf("build: makepkg produced no archive for %s (found: %s)", pkg, strings.Join(names, ", "))
	}
	sort.Slice(candidates, func(i, j int) bool {
		// newest by modification time
		ii, jj := mtime(candidates[i]), mtime(candidates[j])
		if ii.Equal(jj) {
			return candidates[i] < candidates[j]
		}
		return ii.After(jj)
	})
	return candidates[0], nil
}

// versionPart reports whether base is an archive of pkg — shaped
// "<pkg>-<version>-<arch>.pkg.tar.<ext>" — and returns the version part,
// "" otherwise.
func versionPart(base, pkg string) string {
	i := strings.Index(base, ".pkg.tar.")
	if i < 0 {
		return ""
	}
	base = base[:i]
	// strip the trailing -<arch>; architectures contain no hyphen
	if arch := strings.LastIndex(base, "-"); arch >= 0 {
		base = base[:arch]
	}
	prefix := pkg + "-"
	if !strings.HasPrefix(base, prefix) {
		return ""
	}
	version := base[len(prefix):]
	if !archiveVersionRe.MatchString(version) {
		return ""
	}
	return version
}

// archiveVersionRe matches [epoch:]pkgver-pkgrel. pkgver never contains a
// hyphen (makepkg forbids it), which is what separates the real archive
// from split artifacts like <pkg>-debug-<pkgver>-<pkgrel>.
var archiveVersionRe = regexp.MustCompile(`^([0-9]+:)?[0-9A-Za-z.+_~]+-[0-9]+(\.[0-9]+)?$`)

func mtime(path string) time.Time {
	info, err := os.Stat(path)
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}
