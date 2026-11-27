package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gayanch/umbrella/internal/aur"
	"github.com/gayanch/umbrella/internal/build"
	"github.com/gayanch/umbrella/internal/config"
	"github.com/gayanch/umbrella/internal/hook"
	"github.com/gayanch/umbrella/internal/llm"
	"github.com/gayanch/umbrella/internal/store"
	"github.com/gayanch/umbrella/internal/vcs"
)

// ── fakes ────────────────────────────────────────────────────────────────

// fakeCompleter answers with canned content; records requests.
type fakeCompleter struct {
	content string
	err     error
	reqs    []llm.ChatRequest
}

func (f *fakeCompleter) Complete(_ context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	f.reqs = append(f.reqs, req)
	if f.err != nil {
		return nil, f.err
	}
	return &llm.ChatResponse{Content: f.content}, nil
}

// fakeSatisfier is a deps.Satisfier over a missing-set.
type fakeSatisfier struct {
	missing map[string]bool
}

func (f *fakeSatisfier) Satisfied(_ context.Context, exprs []string) ([]string, error) {
	var out []string
	for _, e := range exprs {
		if f.missing[e] {
			out = append(out, e)
		}
	}
	return out, nil
}

// fakePacman routes every pacman invocation by its first flag and records
// write operations.
type fakePacman struct {
	repoPkgs  map[string]bool
	installed map[string]string
	depsCalls [][]string // expressions passed to -S
	installs  []string   // archives passed to -U
}

func (f *fakePacman) runner(_ context.Context, binary, _ string, args ...string) ([]byte, []byte, error) {
	if args[0] == "pacman" {
		args = args[1:] // write operations arrive as "sudo pacman …"
	}
	switch args[0] {
	case "-Si":
		if f.repoPkgs[args[1]] {
			return []byte("repo info"), nil, nil
		}
		return nil, []byte("error: target not found"), &build.ExitError{Code: 1}
	case "-Q":
		if v, ok := f.installed[args[1]]; ok {
			return []byte(fmt.Sprintf("%s %s\n", args[1], v)), nil, nil
		}
		return nil, []byte("error: package not found"), &build.ExitError{Code: 1}
	case "-S":
		f.depsCalls = append(f.depsCalls, args[3:])
		return nil, nil, nil
	case "-U":
		f.installs = append(f.installs, args[len(args)-1])
		return nil, nil, nil
	case "-Qm":
		return nil, nil, nil
	default:
		return nil, []byte("unexpected pacman call"), &build.ExitError{Code: 2, Stderr: "unexpected pacman call: " + strings.Join(args, " ")}
	}
}

// fakeMakepkg "builds": records the call and drops an archive in the dir.
func fakeMakepkg(t *testing.T, dir string, name string) build.Runner {
	t.Helper()
	return func(_ context.Context, binary, runDir string, args ...string) ([]byte, []byte, error) {
		if err := os.WriteFile(filepath.Join(runDir, name+"-1.0-1-x86_64.pkg.tar.zst"), []byte("archive"), 0o600); err != nil {
			t.Fatal(err)
		}
		return []byte("building...\nok"), nil, nil
	}
}

// ── stack assembly ───────────────────────────────────────────────────────

type stack struct {
	pipeline *Pipeline
	compl    *fakeCompleter
	sink     *memSink
	pcm      *fakePacman
	aurURL   string
	ui       bytes.Buffer
	tmp      string
}

type memSink struct{ records []hook.AuditRecord }

func (m *memSink) Write(r hook.AuditRecord) error {
	m.records = append(m.records, r)
	return nil
}

// aurServer serves an RPC info envelope for the given packages.
func aurServer(packages map[string]aur.Package) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var names []string
		for _, arg := range r.URL.Query()["arg[]"] {
			names = append(names, arg)
		}
		var results []aur.Package
		for _, n := range names {
			if p, ok := packages[n]; ok {
				results = append(results, p)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"version": 5, "type": "multiinfo",
			"resultcount": len(results), "results": results,
		})
	}))
}

// pushAURRepo creates a local bare "AUR" repository for one package.
func pushAURRepo(t *testing.T, base, name, srcinfo string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	bare := filepath.Join(base, name+".git")
	work := filepath.Join(t.TempDir(), name)
	run := func(dir string, args ...string) error {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		return cmd.Run()
	}
	if err := run("", "init", "--bare", "-q", bare); err != nil {
		t.Fatal(err)
	}
	if err := run("", "clone", "-q", bare, work); err != nil {
		t.Fatal(err)
	}
	for file, content := range map[string]string{
		"PKGBUILD": "pkgname=" + name + "\nbuild() { make }\n",
		".SRCINFO": srcinfo,
	} {
		if err := os.WriteFile(filepath.Join(work, file), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"add", "."}, {"-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "v1"}, {"push", "-q", "origin", "HEAD"}} {
		if err := run(work, args...); err != nil {
			t.Fatal(err)
		}
	}
	return bare
}

const appSrcinfo = `pkgbase = app
pkgver = 1.0
pkgrel = 1
pkgdesc = a test package
pkgname = app
depends = glibc
`

// newStack wires the full pipeline against fakes; one AUR package "app".
func newStack(t *testing.T) *stack {
	t.Helper()
	tmp := t.TempDir()

	aurSrv := aurServer(map[string]aur.Package{
		"app": {
			Name: "app", PackageBase: "app", Version: "1.0-1",
			Description: strptr("a test package"),
			Depends:     []string{"glibc"},
		},
	})
	pushAURRepo(t, tmp, "app", appSrcinfo)

	cfg := &config.Config{
		DefaultProvider: "local",
		Providers: map[string]config.Provider{
			"local": {BaseURL: "http://127.0.0.1:11434/v1", Model: "test-model"},
		},
		Hooks: []config.Hook{{Name: "review", Event: "pkgbuild", Mode: "advisory"}},
		Analysis: config.Analysis{
			Timeout:    config.Duration(120 * 1e9),
			Truncation: 20000,
		},
	}

	st, err := store.New(filepath.Join(tmp, "state"))
	if err != nil {
		t.Fatal(err)
	}

	s := &stack{
		compl: &fakeCompleter{content: passReport()},
		sink:  &memSink{},
		pcm: &fakePacman{
			repoPkgs:  map[string]bool{"glibc": true},
			installed: map[string]string{},
		},
		aurURL: aurSrv.URL,
		tmp:    tmp,
	}
	engine := hook.NewEngine(cfg, s.sink)
	engine.CompleterFactory = func(p config.Provider) (hook.Completer, error) { return s.compl, nil }

	s.pipeline = &Pipeline{
		Cfg:    cfg,
		AUR:    aur.NewClient(aurSrv.URL),
		Repo:   vcs.New(filepath.Join(tmp, "cache")),
		Sys:    &fakeSatisfier{missing: map[string]bool{"glibc": true}},
		Engine: engine,
		Store:  st,
		Pacman: &build.Pacman{Run: s.pcm.runner},
		UI:     &s.ui,
		Cache:  tmp,
	}
	s.pipeline.Repo.Base = tmp // local "AUR"
	// fake makepkg: the workspace seam must be injected, or the real
	// makepkg runs (which is exactly what its absence would cause)
	s.pipeline.WorkspaceFactory = func(name string) *build.Workspace {
		ws := build.NewWorkspace(filepath.Join(tmp, "build", name), nil)
		ws.Run = fakeMakepkg(t, tmp, name)
		return ws
	}
	t.Cleanup(aurSrv.Close)
	return s
}

func strptr(s string) *string { return &s }

func passReport() string {
	return `{"verdict":"pass","risk":"low","summary":"clean","findings":[],"notes":[]}`
}

func blockReport() string {
	return `{"verdict":"block","risk":"critical","summary":"evil","findings":[{"severity":"critical","title":"t","detail":"d"}]}`
}

func opts(op hook.Operation) Options {
	return Options{Operation: op}
}

// ── tests ────────────────────────────────────────────────────────────────

func TestInstallHappyPath(t *testing.T) {
	s := newStack(t)

	if err := s.pipeline.Install(context.Background(), []string{"app"}, opts(hook.OpInstall)); err != nil {
		t.Fatalf("Install: %v", err)
	}

	// repo dependency installed once, batched
	if len(s.pcm.depsCalls) != 1 || s.pcm.depsCalls[0][0] != "glibc" {
		t.Errorf("depsCalls = %v, want one batched [glibc]", s.pcm.depsCalls)
	}
	// archive installed
	if len(s.pcm.installs) != 1 {
		t.Fatalf("installs = %v, want one -U", s.pcm.installs)
	}
	if !strings.HasSuffix(s.pcm.installs[0], "app-1.0-1-x86_64.pkg.tar.zst") {
		t.Errorf("install = %q, want the built archive", s.pcm.installs[0])
	}

	// install record + snapshot
	rec, ok, err := s.pipeline.Store.Record("app")
	if err != nil || !ok {
		t.Fatalf("Record = %v, %v", ok, err)
	}
	if rec.Version != "1.0-1" || len(rec.HookOutcomes) != 1 || rec.HookOutcomes[0].Verdict != "pass" {
		t.Errorf("record = %+v", rec)
	}
	snap, err := s.pipeline.Store.ReadSnapshot("app", "1.0-1")
	if err != nil {
		t.Fatalf("ReadSnapshot: %v", err)
	}
	if !strings.Contains(string(snap["PKGBUILD"]), "pkgname=app") {
		t.Errorf("snapshot PKGBUILD = %q", snap["PKGBUILD"])
	}
	if !strings.Contains(string(snap[".SRCINFO"]), "pkgver = 1.0") {
		t.Errorf("snapshot .SRCINFO = %q", snap[".SRCINFO"])
	}

	// hooks ran and were audited
	if len(s.compl.reqs) != 1 {
		t.Fatalf("hook calls = %d, want 1 (pkgbuild event)", len(s.compl.reqs))
	}
	if !strings.Contains(s.compl.reqs[0].User, `"pkgbuild"`) {
		t.Errorf("user message lacks payload:\n%.200s", s.compl.reqs[0].User)
	}
	if len(s.sink.records) != 1 || s.sink.records[0].Verdict != "pass" {
		t.Errorf("audit = %+v", s.sink.records)
	}
}

func TestInstallGateBlockAborts(t *testing.T) {
	s := newStack(t)
	s.pipeline.Cfg.Hooks[0].Mode = "gate"
	s.compl.content = blockReport()

	err := s.pipeline.Install(context.Background(), []string{"app"}, opts(hook.OpInstall))
	pe, ok := err.(*Error)
	if !ok || pe.Code != 2 {
		t.Fatalf("err = %v, want exit code 2", err)
	}
	// nothing was installed, nothing recorded
	if len(s.pcm.installs) != 0 {
		t.Errorf("installs = %v, want none", s.pcm.installs)
	}
	if _, ok, _ := s.pipeline.Store.Record("app"); ok {
		t.Error("gate block must not leave an install record")
	}
}

func TestInstallGateFailureAborts(t *testing.T) {
	s := newStack(t)
	s.pipeline.Cfg.Hooks[0].Mode = "gate"
	s.compl.err = fmt.Errorf("endpoint down")

	err := s.pipeline.Install(context.Background(), []string{"app"}, opts(hook.OpInstall))
	pe, ok := err.(*Error)
	if !ok || pe.Code != 4 {
		t.Fatalf("err = %v, want exit code 4", err)
	}
	if len(s.pcm.installs) != 0 {
		t.Error("hook failure must stop before build/install")
	}
}

func TestInstallAdvisoryFailureContinues(t *testing.T) {
	s := newStack(t)
	s.compl.err = fmt.Errorf("endpoint down")

	if err := s.pipeline.Install(context.Background(), []string{"app"}, opts(hook.OpInstall)); err != nil {
		t.Fatalf("Install: %v (advisory failure must not abort)", err)
	}
	if len(s.pcm.installs) != 1 {
		t.Errorf("installs = %v, want one", s.pcm.installs)
	}
	// the failure is in the audit trail
	if len(s.sink.records) != 1 || s.sink.records[0].Error == "" {
		t.Errorf("audit = %+v, want the failure recorded", s.sink.records)
	}
}

func TestDryRunRunsHooksButInstallsNothing(t *testing.T) {
	s := newStack(t)
	s.pipeline.Cfg.Hooks = []config.Hook{{Name: "review", Event: "pkgbuild", Mode: "gate"}}

	o := opts(hook.OpInstall)
	o.DryRun = true
	if err := s.pipeline.Install(context.Background(), []string{"app"}, o); err != nil {
		t.Fatalf("Install: %v", err)
	}
	if len(s.compl.reqs) == 0 {
		t.Error("dry run must run hooks")
	}
	if len(s.pcm.depsCalls) != 0 || len(s.pcm.installs) != 0 {
		t.Errorf("dry run installed something: %v %v", s.pcm.depsCalls, s.pcm.installs)
	}
	if _, ok, _ := s.pipeline.Store.Record("app"); ok {
		t.Error("dry run must not write an install record")
	}
}

func TestInstallRejectsRepoPackages(t *testing.T) {
	s := newStack(t)
	s.pcm.repoPkgs["pacman-helper"] = true

	err := s.pipeline.Install(context.Background(), []string{"pacman-helper"}, opts(hook.OpInstall))
	if err == nil || !strings.Contains(err.Error(), "repository package") {
		t.Fatalf("err = %v, want repo-package rejection", err)
	}
	if code, ok := err.(*Error); !ok || code.Code != 1 {
		t.Errorf("code = %v, want 1", err)
	}
}

func TestInstallRejectsUnknownTargets(t *testing.T) {
	s := newStack(t)
	err := s.pipeline.Install(context.Background(), []string{"ghost"}, opts(hook.OpInstall))
	if err == nil || !strings.Contains(err.Error(), "not found in the AUR") {
		t.Fatalf("err = %v, want not-found", err)
	}
	if code, ok := err.(*Error); !ok || code.Code != 6 {
		t.Errorf("code = %v, want 6", err)
	}
}

func TestInstallSkipsAlreadyInstalled(t *testing.T) {
	s := newStack(t)
	s.pcm.installed["app"] = "1.0-1"

	if err := s.pipeline.Install(context.Background(), []string{"app"}, opts(hook.OpInstall)); err != nil {
		t.Fatalf("Install: %v", err)
	}
	if len(s.pcm.installs) != 0 || len(s.compl.reqs) != 0 {
		t.Errorf("already-installed package must not be rebuilt: installs=%d hooks=%d",
			len(s.pcm.installs), len(s.compl.reqs))
	}
	if !strings.Contains(s.ui.String(), "already installed") {
		t.Errorf("ui = %q", s.ui.String())
	}
}

func TestInstallUpgradeRunsDiffEvent(t *testing.T) {
	s := newStack(t)

	// previous install: record + snapshot with a different PKGBUILD
	s.pcm.installed["app"] = "0.9-1"
	prev := `pkgbase = app
pkgver = 0.9
pkgrel = 1
pkgname = app
`
	if err := s.pipeline.Store.RecordInstall(store.InstallRecord{Package: "app", Version: "0.9-1", InstalledAt: "t"}); err != nil {
		t.Fatal(err)
	}
	if err := s.pipeline.Store.WriteSnapshot("app", "0.9-1", map[string][]byte{
		"PKGBUILD": []byte("pkgname=app\nbuild() { OLD }\n"),
		".SRCINFO": []byte(prev),
		// a source that no longer matches: prev vs current must differ
		"sources.json": []byte(`[{"location":"https://old.host/app-0.9.tar.gz","protocol":"https","filename":"app-0.9.tar.gz"}]`),
	}); err != nil {
		t.Fatal(err)
	}
	// hooks: pkgbuild advisory + diff gate
	s.pipeline.Cfg.Hooks = []config.Hook{
		{Name: "review", Event: "pkgbuild"},
		{Name: "diff-check", Event: "diff", Mode: "gate"},
	}

	if err := s.pipeline.Install(context.Background(), []string{"app"}, opts(hook.OpInstall)); err != nil {
		t.Fatalf("Install: %v", err)
	}
	// three hook calls: pkgbuild, sources (no sources hooks → 0), diff
	var sawDiff bool
	for _, req := range s.compl.reqs {
		if strings.Contains(req.System, "unified diff") {
			sawDiff = true
			if !strings.Contains(req.User, `"changed_since_prev"`) {
				t.Errorf("diff payload lacks change flag:\n%.300s", req.User)
			}
		}
	}
	if !sawDiff {
		t.Errorf("diff event did not fire; hook calls = %d", len(s.compl.reqs))
	}

	// the new record replaced the old one
	rec, _, _ := s.pipeline.Store.Record("app")
	if rec.Version != "1.0-1" {
		t.Errorf("record version = %q, want 1.0-1", rec.Version)
	}
}

func TestUpdatePrefiltersOutdated(t *testing.T) {
	s := newStack(t)
	s.pipeline.Cfg.Hooks = []config.Hook{{Name: "review", Event: "pkgbuild"}}

	// installed and up to date → nothing happens
	s.pcm.installed["app"] = "1.0-1"
	if err := s.pipeline.Store.RecordInstall(store.InstallRecord{Package: "app", Version: "1.0-1", InstalledAt: "t"}); err != nil {
		t.Fatal(err)
	}
	if err := s.pipeline.Update(context.Background(), nil, Options{}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if strings.Contains(s.ui.String(), "updating") {
		t.Errorf("up-to-date package was queued: %q", s.ui.String())
	}

	// older installed version → update runs through the pipeline
	s.pcm.installed["app"] = "0.9-1"
	s.pipeline.Store.RecordInstall(store.InstallRecord{Package: "app", Version: "0.9-1", InstalledAt: "t"})
	if err := s.pipeline.Update(context.Background(), nil, Options{}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if len(s.pcm.installs) != 1 {
		t.Errorf("installs = %v, want one", s.pcm.installs)
	}
	if !strings.Contains(s.ui.String(), "updating") {
		t.Errorf("ui = %q", s.ui.String())
	}
}

func TestUpdateNothingInstalled(t *testing.T) {
	s := newStack(t)
	if err := s.pipeline.Update(context.Background(), nil, Options{}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if !strings.Contains(s.ui.String(), "nothing installed") {
		t.Errorf("ui = %q", s.ui.String())
	}
}

func TestFindingsPrinted(t *testing.T) {
	// docs/hooks.md: full findings are printed with evidence quotes —
	// expanded by --verbose, and always for warn/block verdicts
	s := newStack(t)
	s.compl.content = `{"verdict":"pass","risk":"none","summary":"two minor notes",
		"findings":[{"severity":"medium","title":"Prebuilt binary over plain HTTP",
		             "detail":"source() pulls a binary from a personal server.",
		             "evidence":"source=(\"http://example.dev/dist/app-linux-amd64.tar.gz\")",
		             "recommendation":"Build from a tagged HTTPS release."}],
		"notes":[]}`

	o := opts(hook.OpInstall)
	o.Verbose = true
	if err := s.pipeline.Install(context.Background(), []string{"app"}, o); err != nil {
		t.Fatalf("Install: %v", err)
	}
	ui := s.ui.String()
	for _, want := range []string{
		"• MEDIUM Prebuilt binary over plain HTTP",
		"source() pulls a binary from a personal server.",
		`evidence: source=("http://example.dev/dist/app-linux-amd64.tar.gz")`,
		"recommendation: Build from a tagged HTTPS release.",
	} {
		if !strings.Contains(ui, want) {
			t.Errorf("ui missing %q:\n%s", want, ui)
		}
	}
}

func TestPassFindingsCompactByDefault(t *testing.T) {
	// the happy path shows status lines only; findings expand on
	// --verbose or when the verdict is warn/block
	s := newStack(t)
	s.compl.content = `{"verdict":"pass","risk":"none","summary":"two minor notes",
		"findings":[{"severity":"medium","title":"Quiet Finding","detail":"detail text"}]}`

	if err := s.pipeline.Install(context.Background(), []string{"app"}, opts(hook.OpInstall)); err != nil {
		t.Fatalf("Install: %v", err)
	}
	ui := s.ui.String()
	if strings.Contains(ui, "Quiet Finding") {
		t.Errorf("pass findings leaked into the compact default:\n%s", ui)
	}
	if !strings.Contains(ui, "1 finding") {
		t.Errorf("compact line lost the findings count:\n%s", ui)
	}

	// warn verdicts always expand — they are decision-relevant
	s2 := newStack(t)
	s2.compl.content = `{"verdict":"warn","risk":"medium","summary":"suspicious",
		"findings":[{"severity":"high","title":"Loud Finding","detail":"detail"}]}`
	s2.pipeline.Cfg.Hooks[0].Mode = "gate"
	if err := s2.pipeline.Install(context.Background(), []string{"app"}, opts(hook.OpInstall)); err == nil {
		t.Fatal("gate warn should abort without confirmation")
	}
	if !strings.Contains(s2.ui.String(), "• HIGH Loud Finding") {
		t.Errorf("warn findings not expanded:\n%s", s2.ui.String())
	}
}
