package build

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// read returns a file's content as a string.
func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func TestPrepareCopiesAndSkipsGit(t *testing.T) {
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "PKGBUILD"), []byte("pkgname=app\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, ".git", "HEAD"), []byte("ref"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(src, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("PKGBUILD", filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}

	dst := filepath.Join(t.TempDir(), "build")
	w := NewWorkspace(dst, nil)
	if err := w.Prepare(src); err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if got := read(t, filepath.Join(dst, "PKGBUILD")); got != "pkgname=app\n" {
		t.Errorf("PKGBUILD = %q", got)
	}
	if fileExists(filepath.Join(dst, ".git")) {
		t.Error(".git was copied into the build dir")
	}
	if link, err := os.Readlink(filepath.Join(dst, "link")); err != nil || link != "PKGBUILD" {
		t.Errorf("symlink = %q, %v", link, err)
	}
	if !fileExists(filepath.Join(dst, "sub")) {
		t.Error("subdirectory not copied")
	}
}

func TestPrepareClearsPreviousContent(t *testing.T) {
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "PKGBUILD"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "build")
	if err := os.MkdirAll(dst, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, "stale-build-output"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	w := NewWorkspace(dst, nil)
	if err := w.Prepare(src); err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if fileExists(filepath.Join(dst, "stale-build-output")) {
		t.Error("previous build content survived Prepare")
	}
}

func TestBuildHappy(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "build")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var gotBinary, gotDir string
	var gotArgs []string
	w := NewWorkspace(dir, []string{"--syncdeps", "--noconfirm"})
	w.Run = func(_ context.Context, binary, runDir string, args ...string) ([]byte, []byte, error) {
		gotBinary, gotDir, gotArgs = binary, runDir, args
		// makepkg "produces" an archive
		if err := os.WriteFile(filepath.Join(dir, "app-1.0-1-x86_64.pkg.tar.zst"), []byte("archive"), 0o600); err != nil {
			t.Fatal(err)
		}
		return []byte("building...\nok"), []byte("warning: something"), nil
	}

	archive, logPath, err := w.Build(context.Background(), "app")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if gotBinary != "makepkg" || gotDir != dir {
		t.Errorf("binary/dir = %q/%q", gotBinary, gotDir)
	}
	for i, want := range []string{"--syncdeps", "--noconfirm"} {
		if gotArgs[i] != want {
			t.Errorf("arg[%d] = %q, want %q", i, gotArgs[i], want)
		}
	}
	if archive != filepath.Join(dir, "app-1.0-1-x86_64.pkg.tar.zst") {
		t.Errorf("archive = %q", archive)
	}
	log := read(t, logPath)
	if !strings.Contains(log, "building...\nok") || !strings.Contains(log, "warning: something") {
		t.Errorf("log lacks combined output: %q", log)
	}
}

func TestBuildFailureKeepsLog(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "build")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	w := NewWorkspace(dir, nil)
	w.Run = func(_ context.Context, _ string, _ string, _ ...string) ([]byte, []byte, error) {
		return []byte("compiling...\n"), []byte("error: missing dependency"), &ExitError{Code: 1, Stderr: "error: missing dependency"}
	}

	_, logPath, err := w.Build(context.Background(), "app")
	if err == nil {
		t.Fatal("Build succeeded despite makepkg failure")
	}
	if !strings.Contains(err.Error(), "exited 1") || !strings.Contains(err.Error(), "missing dependency") {
		t.Errorf("err = %v, want exit code and output tail", err)
	}
	// the log survives the failure — build-log capture is a record
	log := read(t, logPath)
	if !strings.Contains(log, "error: missing dependency") {
		t.Errorf("log missing failure output: %q", log)
	}
}

func TestBuildNoArchive(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "build")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	w := NewWorkspace(dir, nil)
	w.Run = func(_ context.Context, _ string, _ string, _ ...string) ([]byte, []byte, error) {
		return []byte("nothing built"), nil, nil
	}
	if _, _, err := w.Build(context.Background(), "app"); err == nil || !strings.Contains(err.Error(), "no package archive") {
		t.Errorf("err = %v, want no-archive error", err)
	}
}

func TestBuildRefusesRoot(t *testing.T) {
	w := NewWorkspace(t.TempDir(), nil)
	w.Euid = func() int { return 0 }
	called := false
	w.Run = func(_ context.Context, _ string, _ string, _ ...string) ([]byte, []byte, error) {
		called = true
		return nil, nil, nil
	}
	_, _, err := w.Build(context.Background(), "app")
	if err == nil || !strings.Contains(err.Error(), "never run as root") {
		t.Errorf("err = %v, want root refusal", err)
	}
	if called {
		t.Error("makepkg was invoked despite the root check")
	}
}

func TestFindArchivePrefersNewestAndIgnoresSigs(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "app-1.0-1-x86_64.pkg.tar.zst")
	newest := filepath.Join(dir, "app-2.0-1-x86_64.pkg.tar.zst")
	sig := newest + ".sig"
	for _, f := range []string{old, newest, sig} {
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// give the "old" archive the newer mtime — content doesn't matter,
	// mtime is the documented rule, and .sig is never an archive
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}

	w := NewWorkspace(dir, nil)
	got, err := w.findArchive("app")
	if err != nil {
		t.Fatalf("findArchive: %v", err)
	}
	if got != newest {
		t.Errorf("archive = %q, want the newest by mtime (%q), .sig excluded", got, newest)
	}
}

// TestFindArchiveSkipsDebugSplit is the regression test for installing the
// -debug symbols package instead of the package itself: makepkg writes the
// debug split after the real archive, so newest-by-mtime picks it.
func TestFindArchiveSkipsDebugSplit(t *testing.T) {
	dir := t.TempDir()
	main := filepath.Join(dir, "app-1.0-1-x86_64.pkg.tar.zst")
	debug := filepath.Join(dir, "app-debug-1.0-1-x86_64.pkg.tar.zst")
	for _, f := range []string{main, debug} {
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(debug, later, later); err != nil {
		t.Fatal(err)
	}

	w := NewWorkspace(dir, nil)
	got, err := w.findArchive("app")
	if err != nil {
		t.Fatalf("findArchive: %v", err)
	}
	if got != main {
		t.Errorf("archive = %q, want %q (the -debug split must be skipped)", got, main)
	}
}

// A sibling split package (same base, different pkgname) must not be
// installed for the requested package either.
func TestFindArchiveSkipsSiblingSplits(t *testing.T) {
	dir := t.TempDir()
	main := filepath.Join(dir, "app-1.0-1-x86_64.pkg.tar.zst")
	docs := filepath.Join(dir, "app-docs-1.0-1-x86_64.pkg.tar.zst")
	for _, f := range []string{main, docs} {
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(docs, later, later); err != nil {
		t.Fatal(err)
	}

	w := NewWorkspace(dir, nil)
	got, err := w.findArchive("app")
	if err != nil {
		t.Fatalf("findArchive: %v", err)
	}
	if got != main {
		t.Errorf("archive = %q, want %q (a sibling split must be skipped)", got, main)
	}
}

// Nothing matching the requested package — including a -debug-only build —
// is an error, never a guess.
func TestFindArchiveErrorsWhenPackageNotBuilt(t *testing.T) {
	dir := t.TempDir()
	debug := filepath.Join(dir, "app-debug-1.0-1-x86_64.pkg.tar.zst")
	if err := os.WriteFile(debug, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	w := NewWorkspace(dir, nil)
	if _, err := w.findArchive("app"); err == nil || !strings.Contains(err.Error(), "no archive for app") {
		t.Errorf("err = %v, want a no-archive-for-app error", err)
	}
}

// VCS packages recompute pkgver in pkgver(), so the archive version drifts
// from .SRCINFO — epoch- and version-shaped names must still be accepted.
func TestFindArchiveAcceptsVersionDriftAndEpoch(t *testing.T) {
	dir := t.TempDir()
	vcs := filepath.Join(dir, "app-r123.abcdef-1-x86_64.pkg.tar.zst")
	epoch := filepath.Join(dir, "app-2:1.0-1-x86_64.pkg.tar.zst")
	for _, f := range []string{vcs, epoch} {
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(vcs, past, past); err != nil {
		t.Fatal(err)
	}

	w := NewWorkspace(dir, nil)
	got, err := w.findArchive("app")
	if err != nil {
		t.Fatalf("findArchive: %v", err)
	}
	if got != epoch {
		t.Errorf("archive = %q, want %q (newest valid archive)", got, epoch)
	}
}

func TestTail(t *testing.T) {
	log := strings.Repeat("line\n", 30)
	got := tail(log, 20)
	if strings.Count(got, "\n") != 19 {
		t.Errorf("tail lines = %d, want 20", strings.Count(got, "\n")+1)
	}
}

func TestExitCodeExtraction(t *testing.T) {
	if code, ok := ExitCode(errors.New("plain")); ok {
		t.Errorf("plain error reported code %d", code)
	}
	if code, ok := ExitCode(&ExitError{Code: 5}); !ok || code != 5 {
		t.Errorf("ExitError code = %d, %v", code, ok)
	}
}
