package vcs

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// recorder captures git invocations and answers from a scripted queue.
type recorder struct {
	calls  [][]string
	stdout []string // per call, cycled
	stderr []string
	errs   []error
}

func (rec *recorder) runner(_ context.Context, _ string, _ string, args ...string) ([]byte, []byte, error) {
	i := len(rec.calls)
	rec.calls = append(rec.calls, args)
	var err error
	if i < len(rec.errs) {
		err = rec.errs[i]
	}
	var out, errOut string
	if i < len(rec.stdout) {
		out = rec.stdout[i]
	}
	if i < len(rec.stderr) {
		errOut = rec.stderr[i]
	}
	return []byte(out), []byte(errOut), err
}

func newTestRepo(t *testing.T, rec *recorder) *Repo {
	t.Helper()
	r := New(filepath.Join(t.TempDir(), "cache"))
	r.Run = rec.runner
	return r
}

func TestFetchClonesNewRepo(t *testing.T) {
	rec := &recorder{}
	r := newTestRepo(t, rec)

	dir, err := r.Fetch(context.Background(), "yt-dlp")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(rec.calls) != 1 {
		t.Fatalf("calls = %v", rec.calls)
	}
	want := []string{"clone", AURGitBase + "/yt-dlp.git", dir}
	for i, arg := range want {
		if rec.calls[0][i] != arg {
			t.Errorf("arg[%d] = %q, want %q (full: %v)", i, rec.calls[0][i], arg, rec.calls[0])
		}
	}
	if dir != filepath.Join(r.Cache, "aur", "yt-dlp") {
		t.Errorf("dir = %q", dir)
	}
}

func TestFetchUpdatesExistingRepo(t *testing.T) {
	rec := &recorder{}
	r := newTestRepo(t, rec)
	if err := mkFakeClone(r.Dir("app")); err != nil {
		t.Fatal(err)
	}

	dir, err := r.Fetch(context.Background(), "app")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if dir != r.Dir("app") {
		t.Errorf("dir = %q", dir)
	}
	if len(rec.calls) != 3 {
		t.Fatalf("calls = %v, want fetch+reset+clean", rec.calls)
	}
	// the runner receives the full arg list: [-C dir, verb, ...]
	if rec.calls[0][2] != "fetch" || rec.calls[0][len(rec.calls[0])-1] != "origin" {
		t.Errorf("first call = %v, want fetch origin", rec.calls[0])
	}
	if rec.calls[1][2] != "reset" || rec.calls[1][len(rec.calls[1])-1] != "FETCH_HEAD" {
		t.Errorf("second call = %v, want reset --hard FETCH_HEAD", rec.calls[1])
	}
	if rec.calls[2][2] != "clean" || rec.calls[2][len(rec.calls[2])-1] != "-fdx" {
		t.Errorf("third call = %v, want clean -fdx", rec.calls[2])
	}
}

// mkFakeClone creates the marker Exists() looks for.
func mkFakeClone(dir string) error {
	return exec.Command("mkdir", "-p", filepath.Join(dir, ".git")).Run()
}

// osWrite writes a file inside dir, creating dir if needed.
func osWrite(dir, name, content string) error {
	path := filepath.Join(dir, name)
	if err := exec.Command("mkdir", "-p", filepath.Dir(path)).Run(); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o600)
}

// read returns a file's content as a string.
func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func TestFetchRejectsBadNames(t *testing.T) {
	rec := &recorder{}
	r := newTestRepo(t, rec)
	for _, pkg := range []string{"", ".", "..", "a/b", `a\b`, "a\x00b"} {
		if _, err := r.Fetch(context.Background(), pkg); err == nil {
			t.Errorf("Fetch(%q) succeeded", pkg)
		}
	}
	if len(rec.calls) != 0 {
		t.Errorf("bad names must never reach git: %v", rec.calls)
	}
}

func TestFetchCloneFailureCarriesStderr(t *testing.T) {
	rec := &recorder{errs: []error{errors.New("exit 128")}, stderr: []string{"fatal: repository not found"}}
	r := newTestRepo(t, rec)
	_, err := r.Fetch(context.Background(), "ghost")
	if err == nil || !strings.Contains(err.Error(), "repository not found") || !strings.Contains(err.Error(), "exit 128") {
		t.Errorf("err = %v, want stderr excerpt and cause", err)
	}
}

func TestFetchUpdateFailureStopsBeforeReset(t *testing.T) {
	rec := &recorder{errs: []error{errors.New("network down")}}
	r := newTestRepo(t, rec)
	if err := mkFakeClone(r.Dir("app")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Fetch(context.Background(), "app"); err == nil {
		t.Fatal("Fetch succeeded despite fetch failure")
	}
	if len(rec.calls) != 1 {
		t.Errorf("calls = %v, want only the failed fetch (no reset/clean)", rec.calls)
	}
}

func TestCleanRemovesClone(t *testing.T) {
	r := newTestRepo(t, &recorder{})
	if err := mkFakeClone(r.Dir("app")); err != nil {
		t.Fatal(err)
	}
	if !r.Exists("app") {
		t.Fatal("fake clone missing")
	}
	if err := r.Clean("app"); err != nil {
		t.Fatalf("Clean: %v", err)
	}
	if r.Exists("app") {
		t.Error("clone survived Clean")
	}
	if err := r.Clean("../escape"); err == nil {
		t.Error("Clean accepted a path-traversing name")
	}
}

func TestBaseOverridable(t *testing.T) {
	rec := &recorder{}
	r := New(filepath.Join(t.TempDir(), "cache"))
	r.Base = "https://git.example/aur"
	r.Run = rec.runner
	if _, err := r.Fetch(context.Background(), "app"); err != nil {
		t.Fatal(err)
	}
	if got := rec.calls[0][1]; got != "https://git.example/aur/app.git" {
		t.Errorf("clone URL = %q", got)
	}
}

// TestFetchAgainstRealGit exercises the actual git binary against a local
// bare repository: clone, upstream change, fetch+reset picks it up, local
// dirt is discarded. Skipped when git is unavailable.
func TestFetchAgainstRealGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	tmp := t.TempDir()

	// upstream bare repo with one commit
	upstream := filepath.Join(tmp, "upstream.git")
	work := filepath.Join(tmp, "work")
	run := func(dir string, args ...string) error {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		return cmd.Run()
	}
	if err := run("", "init", "--bare", "-q", upstream); err != nil {
		t.Fatal(err)
	}
	if err := run("", "clone", "-q", upstream, work); err != nil {
		t.Fatal(err)
	}
	if err := osWrite(work, "PKGBUILD", "pkgname=app\nversion=1\n"); err != nil {
		t.Fatal(err)
	}
	if err := run(work, "add", "."); err != nil {
		t.Fatal(err)
	}
	if err := run(work, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "v1"); err != nil {
		t.Fatal(err)
	}
	if err := run(work, "push", "-q", "origin", "HEAD"); err != nil {
		t.Fatal(err)
	}

	r := New(filepath.Join(tmp, "cache"))
	// Base is the *parent* of <pkg>.git, exactly like the AUR's layout;
	// a plain filesystem path works because git clones those natively.
	r.Base = tmp

	// 1. clone
	dir, err := r.Fetch(context.Background(), "upstream")
	if err != nil {
		t.Fatalf("clone: %v", err)
	}
	if got := read(t, filepath.Join(dir, "PKGBUILD")); got != "pkgname=app\nversion=1\n" {
		t.Errorf("cloned content = %q", got)
	}

	// 2. upstream force-pushes a new version
	if err := osWrite(work, "PKGBUILD", "pkgname=app\nversion=2\n"); err != nil {
		t.Fatal(err)
	}
	if err := run(work, "add", "."); err != nil {
		t.Fatal(err)
	}
	if err := run(work, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "v2"); err != nil {
		t.Fatal(err)
	}
	if err := run(work, "push", "-q", "origin", "HEAD"); err != nil {
		t.Fatal(err)
	}

	// 3. local dirt in the cache clone — must be discarded
	if err := osWrite(dir, "PKGBUILD", "tampered\n"); err != nil {
		t.Fatal(err)
	}
	if err := osWrite(dir, "untracked.txt", "leftover\n"); err != nil {
		t.Fatal(err)
	}

	if _, err := r.Fetch(context.Background(), "upstream"); err != nil {
		t.Fatalf("update: %v", err)
	}
	if got := read(t, filepath.Join(dir, "PKGBUILD")); got != "pkgname=app\nversion=2\n" {
		t.Errorf("after update = %q, want upstream v2", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "untracked.txt")); !os.IsNotExist(err) {
		t.Error("untracked dirt survived the clean")
	}
}
