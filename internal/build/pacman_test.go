package build

import (
	"context"
	"errors"
	"testing"
)

// rec captures pacman invocations.
type rec struct {
	binaries [][]string // [binary, args...] flattened per call
	stdouts  []string
	errs     []error
}

func (r *rec) runner(_ context.Context, binary, _ string, args ...string) ([]byte, []byte, error) {
	i := len(r.binaries)
	call := append([]string{binary}, args...)
	r.binaries = append(r.binaries, call)
	var out string
	if i < len(r.stdouts) {
		out = r.stdouts[i]
	}
	var err error
	if i < len(r.errs) {
		err = r.errs[i]
	}
	return []byte(out), nil, err
}

func TestInstallRepoDeps(t *testing.T) {
	r := &rec{}
	p := &Pacman{Sudo: "sudo", Run: r.runner}
	if err := p.InstallRepoDeps(context.Background(), []string{"glibc", "cmake>=3.0"}); err != nil {
		t.Fatalf("InstallRepoDeps: %v", err)
	}
	want := []string{"sudo", "pacman", "-S", "--needed", "--noconfirm", "glibc", "cmake>=3.0"}
	for i, arg := range want {
		if r.binaries[0][i] != arg {
			t.Errorf("arg[%d] = %q, want %q (full: %v)", i, r.binaries[0][i], arg, r.binaries[0])
		}
	}
}

func TestInstallRepoDepsEmpty(t *testing.T) {
	r := &rec{}
	p := &Pacman{Sudo: "sudo", Run: r.runner}
	if err := p.InstallRepoDeps(context.Background(), nil); err != nil {
		t.Fatalf("InstallRepoDeps: %v", err)
	}
	if len(r.binaries) != 0 {
		t.Error("pacman invoked for an empty list")
	}
}

func TestInstallArchive(t *testing.T) {
	r := &rec{}
	p := &Pacman{Run: r.runner}
	if err := p.InstallArchive(context.Background(), "/build/app-1.0-1.pkg.tar.zst"); err != nil {
		t.Fatalf("InstallArchive: %v", err)
	}
	want := []string{"sudo", "pacman", "-U", "--noconfirm", "--", "/build/app-1.0-1.pkg.tar.zst"}
	for i, arg := range want {
		if r.binaries[0][i] != arg {
			t.Errorf("arg[%d] = %q, want %q", i, r.binaries[0][i], arg)
		}
	}
	if err := p.InstallArchive(context.Background(), ""); err == nil {
		t.Error("empty path accepted")
	}
}

func TestRemove(t *testing.T) {
	r := &rec{}
	p := &Pacman{Run: r.runner}
	if err := p.Remove(context.Background(), []string{"app", "app-dep"}); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	want := []string{"sudo", "pacman", "-Rns", "--noconfirm", "--", "app", "app-dep"}
	for i, arg := range want {
		if r.binaries[0][i] != arg {
			t.Errorf("arg[%d] = %q, want %q", i, r.binaries[0][i], arg)
		}
	}
	if err := p.Remove(context.Background(), nil); err != nil {
		t.Errorf("Remove empty: %v", err)
	}
	if len(r.binaries) != 1 {
		t.Error("Remove empty list should not invoke pacman")
	}
}

func TestForeign(t *testing.T) {
	r := &rec{stdouts: []string{"yt-dlp 2024.12.13-1\napp 1.0-1\n\nweirdline\n"}}
	p := &Pacman{Run: r.runner}
	foreign, err := p.Foreign(context.Background())
	if err != nil {
		t.Fatalf("Foreign: %v", err)
	}
	if foreign["yt-dlp"] != "2024.12.13-1" || foreign["app"] != "1.0-1" {
		t.Errorf("foreign = %v", foreign)
	}
	if len(foreign) != 2 {
		t.Errorf("foreign = %v, want 2 entries (malformed line skipped)", foreign)
	}
	if r.binaries[0][0] != "pacman" || r.binaries[0][1] != "-Qm" {
		t.Errorf("query = %v, want plain pacman -Qm (no sudo)", r.binaries[0])
	}
}

// pacman exits 1 with no output when a fresh system has no foreign
// packages at all — an empty result, not an error.
func TestForeignEmptyDatabase(t *testing.T) {
	r := func(_ context.Context, _ string, _ string, _ ...string) ([]byte, []byte, error) {
		return nil, nil, &ExitError{Code: 1}
	}
	p := &Pacman{Run: r}
	got, err := p.Foreign(context.Background())
	if err != nil {
		t.Fatalf("Foreign: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("foreign = %v, want empty", got)
	}
}

// Exit 1 with stderr content is a real failure, not an empty database.
func TestForeignErrorSurfaced(t *testing.T) {
	r := func(_ context.Context, _ string, _ string, _ ...string) ([]byte, []byte, error) {
		return nil, []byte("error: database locked"), &ExitError{Code: 1}
	}
	p := &Pacman{Run: r}
	if _, err := p.Foreign(context.Background()); err == nil {
		t.Error("Foreign succeeded despite pacman error output")
	}
}

func TestRepoHas(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"in repo", nil, true},
		{"not in repo", &ExitError{Code: 1, Stderr: "error: target not found: app"}, false},
		{"real failure", &ExitError{Code: 2, Stderr: "database locked"}, false},
	}
	for _, tc := range tests {
		r := &rec{errs: []error{tc.err}}
		p := &Pacman{Run: r.runner}
		got, err := p.RepoHas(context.Background(), "app")
		if tc.name == "real failure" {
			if err == nil {
				t.Errorf("%s: no error, want failure surfaced", tc.name)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: err = %v", tc.name, err)
			continue
		}
		if got != tc.want {
			t.Errorf("%s: RepoHas = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestRepoHasWrapsOtherErrors(t *testing.T) {
	r := &rec{errs: []error{&ExitError{Code: 2, Stderr: "database locked"}}}
	p := &Pacman{Run: r.runner}
	if _, err := p.RepoHas(context.Background(), "app"); err == nil || !errors.Is(err, err) {
		t.Error("unexpected pacman failure should surface as error, not a guess")
	}
}

func TestInstalledVersion(t *testing.T) {
	calls := 0
	p := &Pacman{Run: func(_ context.Context, _ string, _ string, _ ...string) ([]byte, []byte, error) {
		calls++
		if calls == 1 {
			return []byte("app 1:2.0-1\n"), nil, nil
		}
		return nil, nil, &ExitError{Code: 1}
	}}

	v, ok, err := p.InstalledVersion(context.Background(), "app")
	if err != nil || !ok || v != "1:2.0-1" {
		t.Errorf("InstalledVersion = %q, %v, %v", v, ok, err)
	}

	v, ok, err = p.InstalledVersion(context.Background(), "ghost")
	if err != nil || ok || v != "" {
		t.Errorf("missing package = %q, %v, %v; want ok=false", v, ok, err)
	}
}

func TestDefaultRunExitCode(t *testing.T) {
	// real exec: the wrapper must convert process exits to ExitError
	_, _, err := DefaultRun(context.Background(), "sh", "", "-c", "echo out; echo err >&2; exit 3")
	if err == nil {
		t.Fatal("expected error")
	}
	code, ok := ExitCode(err)
	if !ok || code != 3 {
		t.Errorf("code = %d, %v, want 3", code, ok)
	}
}
