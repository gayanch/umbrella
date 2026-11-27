// Package pipeline implements the install pipeline from
// docs/architecture.md — the heart of every umbrella operation:
//
//  1. Resolve      AUR RPC info for each target; reject repo-package names
//  2. (fetch)      per package, git clone/pull the AUR repo into the cache
//  3. Parse        read .SRCINFO: version, deps, sources, metadata
//  4. Dependencies repo deps → one batched `sudo pacman -S --needed` first
//     AUR deps   → recursive install, full pipeline each
//  5. ⛨ Analyze I  events: pkgbuild, sources — and diff when updating
//  6. Build        makepkg (never as root) → archive + captured build log
//  8. Install      sudo pacman -U <archive>
//  9. Record       store: install record, snapshot, hook outcomes
//
// An operation never reaches step 6 while a gate hook is unsatisfied, and
// --dry-run stops before step 6 for every package.
package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/gayanch/umbrella/internal/aur"
	"github.com/gayanch/umbrella/internal/build"
	"github.com/gayanch/umbrella/internal/config"
	"github.com/gayanch/umbrella/internal/deps"
	"github.com/gayanch/umbrella/internal/hook"
	"github.com/gayanch/umbrella/internal/srcinfo"
	"github.com/gayanch/umbrella/internal/store"
	"github.com/gayanch/umbrella/internal/vcs"
	"github.com/gayanch/umbrella/internal/vercmp"
)

// Error carries a documented exit code through the CLI boundary
// (docs/cli.md): gate verdicts 2, hook failures 4, build failures 5,
// unresolvable dependencies 6.
type Error struct {
	Code int
	Err  error
}

func (e *Error) Error() string { return e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

func errf(code int, format string, args ...any) *Error {
	return &Error{Code: code, Err: fmt.Errorf(format, args...)}
}

// Options are the shared per-run flags (docs/cli.md).
type Options struct {
	Operation hook.Operation  // install or update
	DryRun    bool            // --dry-run: hooks run, nothing builds or installs
	Clean     bool            // --clean: fresh clone/build dir
	Verbose   bool            // --verbose: expand findings even on pass results
	Run       hook.RunOptions // per-run hook flags: strict, skip, force, yes, no-hooks
}

// Pipeline wires every component for one operation. Components are the
// real types; their internal seams (Runner, CompleterFactory, AuditSink)
// are where tests substitute fakes.
type Pipeline struct {
	Cfg     *config.Config
	AUR     *aur.Client
	Repo    *vcs.Repo
	Sys     deps.Satisfier
	Engine  *hook.Engine
	Store   *store.Store
	Pacman  *build.Pacman
	UI      io.Writer // progress output; io.Discard for --quiet
	Confirm func(hook.Report) bool

	// Cache is the resolved cache root (<root>/aur, <root>/build).
	Cache string

	// WorkspaceFactory builds the makepkg workspace for a package.
	// Tests substitute a fake runner here.
	WorkspaceFactory func(name string) *build.Workspace
}

// New builds a pipeline from an opened store and loaded config.
func New(cfg *config.Config, st *store.Store, ui io.Writer) (*Pipeline, error) {
	cacheRoot, err := vcs.DefaultCacheRoot()
	if err != nil {
		return nil, err
	}
	engine := hook.NewEngine(cfg, st)
	p := &Pipeline{
		Cfg:    cfg,
		AUR:    aur.NewClient(""),
		Repo:   vcs.New(cacheRoot),
		Sys:    deps.PacmanSatisfier{},
		Engine: engine,
		Store:  st,
		Pacman: build.NewPacman(),
		UI:     ui,
		Cache:  cacheRoot,
	}
	p.WorkspaceFactory = p.defaultWorkspace
	return p, nil
}

// defaultWorkspace is the production workspace factory.
func (p *Pipeline) defaultWorkspace(name string) *build.Workspace {
	return build.NewWorkspace(filepath.Join(p.Cache, "build", name), p.Cfg.Build.MakepkgFlags)
}

// Install runs the pipeline for the given AUR package names.
func (p *Pipeline) Install(ctx context.Context, targets []string, opts Options) error {
	targets = dedup(targets)
	if len(targets) == 0 {
		return nil
	}
	fmt.Fprintf(p.UI, "resolving %s…\n", plural("package", len(targets)))

	// Step 1: resolve every target through the AUR RPC; repo packages and
	// unknown names are refused here, before anything touches the system.
	resolved, err := p.AUR.Lookup(ctx, targets)
	if err != nil {
		return errf(1, "resolve: %w", err)
	}
	var repoPkgs, unknown []string
	for _, t := range targets {
		if _, ok := resolved[t]; ok {
			continue
		}
		if inRepo, err := p.Pacman.RepoHas(ctx, t); err != nil {
			return errf(1, "resolve %s: %w", t, err)
		} else if inRepo {
			repoPkgs = append(repoPkgs, t)
		} else {
			unknown = append(unknown, t)
		}
	}
	if len(repoPkgs) > 0 {
		return errf(1, "%s: repository package(s) — umbrella is AUR only, use pacman", strings.Join(repoPkgs, ", "))
	}
	if len(unknown) > 0 {
		return errf(6, "not found in the AUR: %s", strings.Join(unknown, ", "))
	}

	// Step 4a: plan dependencies — repo deps get one batched install before
	// any build; AUR deps become additional pipeline runs, deps first.
	resolver := &deps.Resolver{Lookup: p.AUR, Sys: p.Sys}
	plan, err := resolver.Resolve(ctx, targets)
	if err != nil {
		return errf(6, "%w", err)
	}
	if len(plan.RepoDeps) > 0 && !opts.DryRun {
		fmt.Fprintf(p.UI, "installing %d repo dependencies…\n", len(plan.RepoDeps))
		if err := p.Pacman.InstallRepoDeps(ctx, plan.RepoDeps); err != nil {
			return errf(6, "%w", err)
		}
	}

	for _, pkg := range plan.AURPackages {
		if err := p.runOne(ctx, pkg, opts); err != nil {
			return err
		}
	}
	return nil
}

// Update is the install pipeline prefILTERed to packages with newer AUR
// versions (docs/architecture.md); explicit targets narrow the set, the
// default is everything installed by umbrella.
func (p *Pipeline) Update(ctx context.Context, targets []string, opts Options) error {
	opts.Operation = hook.OpUpdate

	var names []string
	if len(targets) > 0 {
		names = dedup(targets)
	} else {
		records, err := p.Store.Records()
		if err != nil {
			return errf(1, "%w", err)
		}
		for name := range records {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		fmt.Fprintln(p.UI, "nothing installed by umbrella")
		return nil
	}

	// prefilter: only packages whose AUR version is newer than installed
	var outdated []string
	for _, name := range names {
		installed, ok, err := p.Pacman.InstalledVersion(ctx, name)
		if err != nil {
			return errf(1, "%w", err)
		}
		if !ok {
			fmt.Fprintf(p.UI, "%s: not installed, skipping\n", name)
			continue
		}
		meta, err := p.AUR.Lookup(ctx, []string{name})
		if err != nil {
			return errf(1, "%w", err)
		}
		if pkg, ok := meta[name]; !ok {
			fmt.Fprintf(p.UI, "%s: gone from the AUR, skipping\n", name)
			continue
		} else if vercmp.Older(installed, pkg.Version) {
			outdated = append(outdated, name)
		} else {
			fmt.Fprintf(p.UI, "%s: up to date (%s)\n", name, installed)
		}
	}
	if len(outdated) == 0 {
		fmt.Fprintln(p.UI, "everything up to date")
		return nil
	}
	fmt.Fprintf(p.UI, "updating %s…\n", strings.Join(outdated, ", "))
	return p.Install(ctx, outdated, opts)
}

// runOne processes one AUR package (with its RPC metadata already in hand)
// through steps 2–9.
func (p *Pipeline) runOne(ctx context.Context, meta aur.Package, opts Options) error {
	name := meta.Name
	fmt.Fprintf(p.UI, "── %s\n", name)

	// Step 2: fetch.
	if opts.Clean {
		if err := p.Repo.Clean(name); err != nil {
			return errf(1, "%w", err)
		}
	}
	dir, err := p.Repo.Fetch(ctx, name)
	if err != nil {
		return errf(1, "%w", err)
	}

	// Step 3: parse.
	info, err := srcinfo.ParseFile(filepath.Join(dir, ".SRCINFO"))
	if err != nil {
		return errf(1, "%w", err)
	}
	pkgbuild, err := os.ReadFile(filepath.Join(dir, "PKGBUILD"))
	if err != nil {
		return errf(1, "read PKGBUILD: %w", err)
	}

	// Already installed at the target version? Nothing to do. A different
	// installed version keeps going — with a previous version, which turns
	// on the diff event like any update.
	prevVersion := ""
	if installed, ok, err := p.Pacman.InstalledVersion(ctx, name); err != nil {
		return errf(1, "%w", err)
	} else if ok {
		if installed == info.Version() {
			fmt.Fprintf(p.UI, "%s: already installed at %s\n", name, installed)
			return nil
		}
		prevVersion = installed
	}

	// Step 5 ⛨: hooks — pkgbuild and sources always, diff when updating.
	arch := archName()
	refs := hook.RefsFrom(info.BasePackage().Sources(arch))
	payload := &hook.Payload{
		Operation:      opts.Operation,
		Pkg:            hook.PkgInfo(info, prevVersion, meta),
		PKGBUILD:       string(pkgbuild),
		Srcinfo:        string(mustRead(filepath.Join(dir, ".SRCINFO"))),
		InstallScripts: installScripts(dir),
		Sources:        refs,
		Origin:         hook.OriginOf(refs),
	}
	payload.Pkg.Name = name // pkgbase vs pkgname for the default split package
	if prevVersion != "" {
		if err := p.addDiffPayload(ctx, name, prevVersion, payload, dir); err != nil {
			return err
		}
	}

	results, overall, err := p.Engine.Run(ctx, "pkgbuild", payload, opts.Run)
	if err != nil {
		return errf(1, "%w", err)
	}
	for _, res := range results {
		printResult(p.UI, res, opts.Verbose)
	}
	// sources event runs right after, same stage (docs/hooks.md)
	if srcHooks := p.hooksFor("sources"); len(srcHooks) > 0 {
		srcResults, srcOverall, err := p.Engine.Run(ctx, "sources", payload, opts.Run)
		if err != nil {
			return errf(1, "%w", err)
		}
		for _, res := range srcResults {
			printResult(p.UI, res, opts.Verbose)
		}
		results = append(results, srcResults...)
		overall = worstAction(overall, srcOverall)
	}
	if prevVersion != "" && len(p.hooksFor("diff")) > 0 {
		diffResults, diffOverall, err := p.Engine.Run(ctx, "diff", payload, opts.Run)
		if err != nil {
			return errf(1, "%w", err)
		}
		for _, res := range diffResults {
			printResult(p.UI, res, opts.Verbose)
		}
		results = append(results, diffResults...)
		overall = worstAction(overall, diffOverall)
	}

	if overall.ExitCode() != 0 {
		return &Error{Code: overall.ExitCode(), Err: fmt.Errorf("hooks stopped the operation (%s %s)", name, overallName(overall))}
	}

	// Step 9b: the install record needs the hook outcomes; dry-run records
	// nothing — no build, no install, no state change.
	if opts.DryRun {
		fmt.Fprintf(p.UI, "%s: dry run, stopping before build\n", name)
		return nil
	}

	// Step 6: build in a fresh copy of the clone.
	ws := p.WorkspaceFactory(name)
	if err := ws.Prepare(dir); err != nil {
		return errf(5, "%w", err)
	}
	fmt.Fprintf(p.UI, "%s: building with makepkg…\n", name)
	archive, logPath, err := ws.Build(ctx, name)
	if err != nil {
		return errf(5, "%w", err)
	}
	fmt.Fprintf(p.UI, "%s: built %s (log: %s)\n", name, filepath.Base(archive), logPath)

	// Step 8: install.
	if err := p.Pacman.InstallArchive(ctx, archive); err != nil {
		return errf(1, "%w", err)
	}

	// Step 9: record and snapshot.
	outcomes := make([]store.HookOutcome, 0, len(results))
	for _, res := range results {
		o := store.HookOutcome{Hook: res.HookName, Event: res.Event, Mode: res.Mode}
		if res.Report != nil {
			o.Verdict = res.Report.Verdict
		}
		outcomes = append(outcomes, o)
	}
	sourcesJSON, err := json.Marshal(payload.Sources)
	if err != nil {
		return errf(1, "%w", err)
	}
	now := time.Now().Format(time.RFC3339)
	if err := p.Store.RecordInstall(store.InstallRecord{
		Package:      name,
		Version:      info.Version(),
		InstalledAt:  now,
		HookOutcomes: outcomes,
	}); err != nil {
		return errf(1, "%w", err)
	}
	if err := p.Store.WriteSnapshot(name, info.Version(), map[string][]byte{
		"PKGBUILD":     pkgbuild,
		".SRCINFO":     mustRead(filepath.Join(dir, ".SRCINFO")),
		"sources.json": sourcesJSON,
	}); err != nil {
		return errf(1, "%w", err)
	}
	fmt.Fprintf(p.UI, "%s: installed %s\n", name, info.Version())
	return nil
}

// addDiffPayload computes the diff event fields against the snapshot of
// the previously installed version. A missing snapshot (installed by
// another tool, or by umbrella before snapshots existed) degrades to no
// diff — the diff event simply does not fire this time.
func (p *Pipeline) addDiffPayload(ctx context.Context, name, prevVersion string, payload *hook.Payload, dir string) error {
	snap, err := p.Store.ReadSnapshot(name, prevVersion)
	if err != nil {
		return nil
	}
	payload.Diff = unifiedDiff("PKGBUILD", string(snap["PKGBUILD"]), string(mustRead(filepath.Join(dir, "PKGBUILD"))))
	payload.SrcinfoDiff = unifiedDiff(".SRCINFO", string(snap[".SRCINFO"]), string(mustRead(filepath.Join(dir, ".SRCINFO"))))
	payload.FilesChanged = countChanged(payload.Diff) + countChanged(payload.SrcinfoDiff)
	if prev, err := decodeSources(snap["sources.json"]); err == nil {
		payload.PrevSources = prev
		payload.ChangedSincePrev = sourcesChanged(payload.Sources, prev)
	}
	return nil
}

func decodeSources(data []byte) ([]hook.SourceRef, error) {
	if len(data) == 0 {
		return nil, errors.New("no snapshot")
	}
	var refs []hook.SourceRef
	if err := json.Unmarshal(data, &refs); err != nil {
		return nil, err
	}
	return refs, nil
}

// sourcesChanged compares declared source locations, order included.
func sourcesChanged(a, b []hook.SourceRef) bool {
	if len(a) != len(b) {
		return true
	}
	for i := range a {
		if a[i].Location != b[i].Location {
			return true
		}
	}
	return false
}

// hooksFor returns the configured hooks bound to an event.
func (p *Pipeline) hooksFor(event string) []config.Hook {
	var hooks []config.Hook
	for _, h := range p.Cfg.Hooks {
		if h.Event == event && h.IsActive() {
			hooks = append(hooks, h)
		}
	}
	return hooks
}

// installScripts collects *.install files from the clone directory.
func installScripts(dir string) map[string]string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	scripts := make(map[string]string)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".install") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		scripts[e.Name()] = string(data)
	}
	return scripts
}

// archName maps Go's GOARCH to pacman arch names.
func archName() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x86_64"
	case "arm64":
		return "aarch64"
	case "386":
		return "i686"
	default:
		return runtime.GOARCH
	}
}

func mustRead(path string) []byte {
	data, _ := os.ReadFile(path)
	return data
}

func dedup(names []string) []string {
	seen := make(map[string]bool, len(names))
	out := names[:0:0]
	for _, n := range names {
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}

func plural(word string, n int) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// worstAction re-ranks hook actions for the pipeline's stop decision:
// the same ordering as hook.Action's internal rank, stated here with the
// exported constants so the pipeline does not depend on unexported detail.
func worstAction(a, b hook.Action) hook.Action {
	rank := func(x hook.Action) int {
		switch x {
		case hook.ActionAbortBlock:
			return 3
		case hook.ActionAbortFail:
			return 2
		case hook.ActionWarn:
			return 1
		default: // Proceed, Skipped — neither stops anything
			return 0
		}
	}
	if rank(a) >= rank(b) {
		return a
	}
	return b
}

// printResult renders one hook result per the report rendering in
// docs/hooks.md. Compact status line by default; findings expand in full
// (with evidence quotes) for warn and block verdicts — the decision-
// relevant cases — and for every verdict under --verbose.
func printResult(ui io.Writer, res hook.Result, verbose bool) {
	fmt.Fprintln(ui, describeResult(res))
	if res.Report == nil {
		return
	}
	if !verbose && res.Report.Verdict == "pass" {
		return
	}
	for _, f := range res.Report.Findings {
		fmt.Fprintf(ui, "    • %s %s\n", strings.ToUpper(f.Severity), f.Title)
		if f.Detail != "" {
			fmt.Fprintf(ui, "      %s\n", f.Detail)
		}
		if f.Evidence != "" {
			fmt.Fprintf(ui, "      evidence: %s\n", f.Evidence)
		}
		if f.Recommendation != "" {
			fmt.Fprintf(ui, "      recommendation: %s\n", f.Recommendation)
		}
	}
}

func describeResult(res hook.Result) string {
	if res.Action == hook.ActionSkipped {
		return fmt.Sprintf("  ○ %s skipped", res.HookName)
	}
	if res.Err != nil {
		return fmt.Sprintf("  ! %s failed: %v", res.HookName, res.Err)
	}
	r := res.Report
	icon := "✓"
	if r.Verdict == "warn" {
		icon = "!"
	} else if r.Verdict == "block" {
		icon = "✗"
	}
	noun := "findings"
	if len(r.Findings) == 1 {
		noun = "finding"
	}
	return fmt.Sprintf("  %s %s [%s/%s] %s risk %s %d %s",
		icon, res.HookName, res.Provider, res.Model, r.Verdict, r.Risk, len(r.Findings), noun)
}

func overallName(a hook.Action) string {
	switch a {
	case hook.ActionAbortBlock:
		return "gate verdict"
	default:
		return "hook failure"
	}
}
