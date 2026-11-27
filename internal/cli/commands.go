package cli

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/gayanch/umbrella/internal/aur"
	"github.com/gayanch/umbrella/internal/build"
	"github.com/gayanch/umbrella/internal/config"
	"github.com/gayanch/umbrella/internal/hook"
	"github.com/gayanch/umbrella/internal/llm"
	"github.com/gayanch/umbrella/internal/pipeline"
	"github.com/gayanch/umbrella/internal/prompts"
	"github.com/gayanch/umbrella/internal/srcinfo"
	"github.com/gayanch/umbrella/internal/store"
	"github.com/gayanch/umbrella/internal/vcs"
	"github.com/gayanch/umbrella/internal/vercmp"
)

// env carries the wiring context through command handlers.
type env struct {
	ctx     context.Context
	globals *globalFlags
	out     io.Writer
	errOut  io.Writer
	in      *os.File // stdin, for confirmations
}

// stdin is os.Stdin; a var so tests could substitute it.
var stdin = os.Stdin

// orderedUsage keeps the usage output stable (map iteration is not).
func orderedUsage() []string {
	lines := make([]string, 0, len(commands))
	for _, c := range commands {
		lines = append(lines, c.line)
	}
	sort.Strings(lines)
	return lines
}

// newFlagSet builds a per-command flag set with the CLI's error stream.
func (e *env) newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(e.errOut)
	return fs
}

// parse parses args into fs with flags and positionals interleaved: Go's
// flag package stops at the first positional, but the CLI contract
// (docs/cli.md) is flags-anywhere — `umbrella install pkg --dry-run`.
// Known flags are moved before positionals; a value-taking flag also
// pulls its value along (--flag value and --flag=value both work).
func (e *env) parse(fs *flag.FlagSet, args []string) error {
	takesValue := map[string]bool{}
	fs.VisitAll(func(f *flag.Flag) {
		takesValue[f.Name] = f.Value.String() != "false" && !isBoolFlag(f.Value)
	})
	// include shorthand aliases: bools registered twice (e.g. -y and --yes)
	// are both in VisitAll; value-taking shorthands share the same Value
	// instance, so a name→value map misses aliases. Track by pointer.
	valuedPtr := map[flag.Value]bool{}
	fs.VisitAll(func(f *flag.Flag) {
		if !isBoolFlag(f.Value) {
			valuedPtr[f.Value] = true
		}
	})
	alias := map[string]flag.Value{}
	fs.VisitAll(func(f *flag.Flag) { alias[f.Name] = f.Value })

	var flags, positionals []string
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if len(tok) < 2 || tok[0] != '-' {
			positionals = append(positionals, tok)
			continue
		}
		name := strings.TrimLeft(tok, "-")
		if v, ok := alias[name]; ok && valuedPtr[v] && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
			flags = append(flags, tok, args[i+1])
			i++
			continue
		}
		flags = append(flags, tok)
	}
	return fs.Parse(append(flags, positionals...))
}

// isBoolFlag reports whether the flag value behaves like a bool flag
// (Gettable as bool and no value needed).
func isBoolFlag(v flag.Value) bool {
	bv, ok := v.(interface{ IsBoolFlag() bool })
	return ok && bv.IsBoolFlag()
}

// fail prints an error and returns its exit code.
func (e *env) fail(code int, format string, args ...any) int {
	fmt.Fprintf(e.errOut, "umbrella: "+format+"\n", args...)
	return code
}

// loadConfig resolves, loads and validates the configuration. required
// commands (install, update, hooks) treat a missing file as exit 3;
// optional ones run without config (zero hooks, no providers).
func (e *env) loadConfig(required bool) (*config.Config, int) {
	path, err := config.Path(e.globals.config)
	if err != nil {
		return nil, e.fail(ExitConfig, "%v", err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		if !required && strings.Contains(err.Error(), "file not found") {
			return &config.Config{}, ExitOK
		}
		return nil, e.fail(ExitConfig, "%v", err)
	}
	for _, w := range cfg.Warnings {
		fmt.Fprintf(e.errOut, "warning: %s\n", w)
	}
	return cfg, ExitOK
}

// openStore opens the state store.
func (e *env) openStore() (*store.Store, int) {
	st, err := store.Open()
	if err != nil {
		return nil, e.fail(ExitError, "%v", err)
	}
	return st, ExitOK
}

// confirmPipe wires gate-warn confirmations: interactive prompt on a TTY,
// declined otherwise (--yes bypasses the prompt entirely, per docs).
func (e *env) confirmPipe() func(hook.Report) bool {
	return func(r hook.Report) bool {
		fmt.Fprintf(e.out, "\ngate hook asks: %s\n%s\naccept and continue? [y/N] ", r.Summary, findingsBrief(r))
		if !isTTY(e.in) {
			fmt.Fprintln(e.out, "(not a TTY — declined)")
			return false
		}
		answer, err := bufio.NewReader(e.in).ReadString('\n')
		if err != nil {
			return false
		}
		answer = strings.ToLower(strings.TrimSpace(answer))
		return answer == "y" || answer == "yes"
	}
}

func findingsBrief(r hook.Report) string {
	var lines []string
	for _, f := range r.Findings {
		lines = append(lines, fmt.Sprintf("  • %s %s — %s", strings.ToUpper(f.Severity), f.Title, f.Detail))
	}
	return strings.Join(lines, "\n")
}

// isTTY reports whether the file is a terminal.
func isTTY(f *os.File) bool {
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

// mapExit converts pipeline errors to their documented exit codes.
func mapExit(err error) int {
	if pe, ok := err.(*pipeline.Error); ok {
		return pe.Code
	}
	return ExitError
}

// ── package operations ───────────────────────────────────────────────────

// runFlags is the flag set shared by install and update (docs/cli.md).
func (e *env) runFlags(name string) (*flag.FlagSet, *pipeline.Options) {
	fs := e.newFlagSet(name)
	po := &pipeline.Options{Operation: hook.OpInstall}
	fs.BoolVar(&po.DryRun, "dry-run", false, "resolve, fetch, run hooks, print reports — do not build or install")
	fs.BoolVar(&po.Run.Strict, "strict", false, "escalate advisory hooks to gate for this run")
	fs.BoolVar(&po.Run.NoHooks, "no-hooks", false, "skip all hooks for this run (banner + audit record)")
	fs.Var(&skipList{po: po}, "skip-hook", "skip one hook by name (repeatable)")
	fs.BoolVar(&po.Run.Force, "force", false, "do not abort on gate warn verdicts; block still aborts")
	fs.BoolVar(&po.Clean, "clean", false, "force a fresh clone/build dir instead of reusing the cache")
	po.Verbose = e.globals.verbose
	return fs, po
}

// skipList collects repeated --skip-hook values into the pipeline options.
type skipList struct{ po *pipeline.Options }

// String is nil-safe: when the flag package prints usage it calls String
// on a zero value of the flag's type — a nil *skipList — which must not
// panic (a panic here surfaced inside usage output).
func (s *skipList) String() string {
	if s == nil || s.po == nil {
		return ""
	}
	return strings.Join(s.po.Run.Skip, ",")
}
func (s *skipList) Set(v string) error { s.po.Run.Skip = append(s.po.Run.Skip, v); return nil }

func (e *env) pipeline() (*pipeline.Pipeline, *store.Store, int) {
	cfg, code := e.loadConfig(true)
	if code != ExitOK {
		return nil, nil, code
	}
	st, code := e.openStore()
	if code != ExitOK {
		return nil, nil, code
	}
	p, err := pipeline.New(cfg, st, e.out)
	if err != nil {
		return nil, nil, e.fail(ExitError, "%v", err)
	}
	p.Engine.Confirm = e.confirmPipe()
	return p, st, ExitOK
}

func cmdInstall(e *env, args []string) int {
	fs, po := e.runFlags("install")
	if err := e.parse(fs, args); err != nil {
		return ExitError
	}
	targets := fs.Args()
	if len(targets) == 0 {
		return e.fail(ExitError, "install: no packages given")
	}
	p, _, code := e.pipeline()
	if code != ExitOK {
		return code
	}
	if err := p.Install(e.ctx, targets, *po); err != nil {
		return e.fail(mapExit(err), "%v", err)
	}
	return ExitOK
}

func cmdUpdate(e *env, args []string) int {
	fs, po := e.runFlags("update")
	allForeign := fs.Bool("all-foreign", false, "also include foreign packages not installed by umbrella")
	if err := e.parse(fs, args); err != nil {
		return ExitError
	}
	targets := fs.Args()
	p, _, code := e.pipeline()
	if code != ExitOK {
		return code
	}
	if *allForeign && len(targets) == 0 {
		foreign, err := p.Pacman.Foreign(e.ctx)
		if err != nil {
			return e.fail(ExitError, "%v", err)
		}
		for name := range foreign {
			targets = append(targets, name)
		}
	}
	po.Operation = hook.OpUpdate
	if err := p.Update(e.ctx, targets, *po); err != nil {
		return e.fail(mapExit(err), "%v", err)
	}
	return ExitOK
}

func cmdRemove(e *env, args []string) int {
	fs := e.newFlagSet("remove")
	forget := fs.Bool("forget", false, "also drop umbrella's install record and snapshot")
	_ = fs.Bool("orphans", false, "also remove unneeded dependencies (pacman -Rns already cascades them)")
	if err := e.parse(fs, args); err != nil {
		return ExitError
	}
	pkgs := fs.Args()
	if len(pkgs) == 0 {
		return e.fail(ExitError, "remove: no packages given")
	}
	// remove fires no hooks (docs/cli.md); no config required
	st, code := e.openStore()
	if code != ExitOK {
		return code
	}
	pcm := build.NewPacman()
	if err := pcm.Remove(e.ctx, pkgs); err != nil {
		return e.fail(ExitError, "%v", err)
	}
	for _, pkg := range pkgs {
		if *forget {
			if err := st.Forget(pkg); err != nil {
				return e.fail(ExitError, "%v", err)
			}
		}
		fmt.Fprintf(e.out, "removed %s\n", pkg)
	}
	return ExitOK
}

// ── queries ──────────────────────────────────────────────────────────────

func (e *env) aur() *aur.Client { return aur.NewClient("") }

func cmdSearch(e *env, args []string) int {
	fs := e.newFlagSet("search")
	sortKey := fs.String("sort", "name", "sort results by votes, name or popularity")
	by := fs.String("by", "", "search by name, name-desc or maintainer")
	if err := e.parse(fs, args); err != nil {
		return ExitError
	}
	query := fs.Args()
	if len(query) != 1 {
		return e.fail(ExitError, "search: exactly one query required")
	}
	results, err := e.aur().Search(e.ctx, query[0], *by)
	if err != nil {
		return e.fail(ExitError, "%v", err)
	}
	aur.Sort(results, aur.SortKey(*sortKey))
	if len(results) == 0 {
		fmt.Fprintln(e.out, "no results")
		return ExitOK
	}
	fmt.Fprintf(e.out, "%-28s %6s %6s  %s\n", "PACKAGE", "VOTES", "POP.", "DESCRIPTION")
	for _, p := range results {
		desc := ""
		if p.Description != nil {
			desc = *p.Description
		}
		fmt.Fprintf(e.out, "%-28s %6d %6.1f  %s\n", p.Name, p.Votes, p.Popularity, desc)
	}
	fmt.Fprintf(e.out, "\n%d results (umbrella search)\n", len(results))
	return ExitOK
}

func cmdInfo(e *env, args []string) int {
	fs := e.newFlagSet("info")
	if err := e.parse(fs, args); err != nil {
		return ExitError
	}
	names := fs.Args()
	if len(names) == 0 {
		return e.fail(ExitError, "info: no packages given")
	}
	results, err := e.aur().Info(e.ctx, names)
	if err != nil {
		return e.fail(ExitError, "%v", err)
	}
	if len(results) == 0 {
		return e.fail(1, "info: no AUR packages match %s", strings.Join(names, ", "))
	}
	for _, p := range results {
		fmt.Fprintln(e.out, strings.Repeat("─", 60))
		fmt.Fprintf(e.out, "name        %s\n", p.Name)
		fmt.Fprintf(e.out, "pkgbase     %s\n", p.PackageBase)
		fmt.Fprintf(e.out, "version     %s\n", p.Version)
		if p.Description != nil {
			fmt.Fprintf(e.out, "description %s\n", *p.Description)
		}
		if p.URL != nil {
			fmt.Fprintf(e.out, "url         %s\n", *p.URL)
		}
		fmt.Fprintf(e.out, "votes       %d (popularity %.2f)\n", p.Votes, p.Popularity)
		if p.Orphaned() {
			fmt.Fprintln(e.out, "maintainer  none (orphaned)")
		} else {
			fmt.Fprintf(e.out, "maintainer  %s\n", *p.Maintainer)
		}
		if ts, ok := p.OutOfDateUnix(); ok {
			fmt.Fprintf(e.out, "out-of-date since %s\n", time.Unix(ts, 0).UTC().Format(time.RFC3339))
		}
		if len(p.License) > 0 {
			fmt.Fprintf(e.out, "license     %s\n", strings.Join(p.License, ", "))
		}
		for _, block := range []struct {
			title string
			deps  []string
		}{
			{"depends", p.Depends},
			{"makedepends", p.MakeDepends},
			{"checkdepends", p.CheckDepends},
			{"optdepends", p.OptDepends},
			{"provides", p.Provides},
			{"conflicts", p.Conflicts},
		} {
			if len(block.deps) > 0 {
				fmt.Fprintf(e.out, "%-11s %s\n", block.title, strings.Join(block.deps, ", "))
			}
		}
		fmt.Fprintf(e.out, "web         https://aur.archlinux.org/packages/%s\n", p.PackageBase)
	}
	return ExitOK
}

func cmdList(e *env, args []string) int {
	fs := e.newFlagSet("list")
	managed := fs.Bool("managed", false, "only packages installed by umbrella")
	foreign := fs.Bool("foreign", false, "also foreign packages not installed by umbrella")
	outdated := fs.Bool("outdated", false, "mark packages with newer AUR versions")
	if err := e.parse(fs, args); err != nil {
		return ExitError
	}

	st, code := e.openStore()
	if code != ExitOK {
		return code
	}
	records, err := st.Records()
	if err != nil {
		return e.fail(ExitError, "%v", err)
	}

	pcm := build.NewPacman()
	names := make(map[string]string) // name → installed version
	for name, rec := range records {
		names[name] = rec.Version
	}
	if *foreign || !*managed {
		f, err := pcm.Foreign(e.ctx)
		if err != nil {
			return e.fail(ExitError, "%v", err)
		}
		for name, v := range f {
			if _, managedAlready := names[name]; !managedAlready {
				names[name] = v
			}
		}
	}
	if len(names) == 0 {
		fmt.Fprintln(e.out, "no packages installed")
		return ExitOK
	}

	// outdated marks via the AUR
	outdatedNames := map[string]bool{}
	if *outdated {
		all := make([]string, 0, len(names))
		for name := range names {
			all = append(all, name)
		}
		results, err := e.aur().Info(e.ctx, all)
		if err != nil {
			return e.fail(ExitError, "%v", err)
		}
		for _, p := range results {
			if verOlder(names[p.Name], p.Version) {
				outdatedNames[p.Name] = true
			}
		}
	}

	fmt.Fprintf(e.out, "%-28s %-20s %s\n", "PACKAGE", "INSTALLED", "STATUS")
	sorted := make([]string, 0, len(names))
	for name := range names {
		sorted = append(sorted, name)
	}
	sort.Strings(sorted)
	for _, name := range sorted {
		status := "installed"
		if outdatedNames[name] {
			status = "outdated"
		} else if *outdated {
			status = "up to date"
		}
		fmt.Fprintf(e.out, "%-28s %-20s %s\n", name, names[name], status)
	}
	return ExitOK
}

// verOlder reports whether installed < target in pacman version ordering.
func verOlder(installed, target string) bool {
	return vercmp.Compare(installed, target) < 0
}

// ── hook management ──────────────────────────────────────────────────────

func cmdHooks(e *env, args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(e.errOut, "usage: umbrella hooks list | test ...")
		return ExitError
	}
	switch args[0] {
	case "list":
		cfg, code := e.loadConfig(true)
		if code != ExitOK {
			return code
		}
		if len(cfg.Hooks) == 0 {
			fmt.Fprintln(e.out, "no hooks configured")
			return ExitOK
		}
		for _, h := range cfg.Hooks {
			provider := h.Provider
			if provider == "" {
				provider = cfg.DefaultProvider
			}
			active := "enabled"
			if !h.IsActive() {
				active = "disabled"
			}
			fmt.Fprintf(e.out, "%-20s %-10s %-8s %-10s %s (%s)\n", h.Name, h.Event, h.Mode, provider, active, h.SystemPrompt)
		}
		return ExitOK

	case "test":
		return e.hooksTest(args[1:])
	default:
		return e.fail(ExitError, "unknown hooks subcommand %q", args[0])
	}
}

// hooksTest runs one hook against a PKGBUILD file — the safe development
// loop (docs/hooks.md). Only --file is supported in this version; --pkg
// needs the full fetch machinery and is rejected with a clear message.
func (e *env) hooksTest(args []string) int {
	fs := e.newFlagSet("hooks test")
	event := fs.String("event", "", "hook event to fire")
	file := fs.String("file", "", "path to a PKGBUILD")
	providerName := fs.String("provider", "", "override the hook's provider")
	mode := fs.String("mode", "", "override the hook mode: advisory or gate")
	if err := e.parse(fs, args); err != nil {
		return ExitError
	}
	if *event == "" || *file == "" {
		return e.fail(ExitError, "hooks test: --event and --file are required")
	}

	cfg, code := e.loadConfig(true)
	if code != ExitOK {
		return code
	}
	st, code := e.openStore()
	if code != ExitOK {
		return code
	}

	data, err := os.ReadFile(*file)
	if err != nil {
		return e.fail(ExitError, "hooks test: %v", err)
	}

	// .SRCINFO next to the file, when present, gives the payload its facts
	var info *srcinfo.Info
	var srcRaw []byte
	if srcRaw, err = os.ReadFile(filepath.Join(filepath.Dir(*file), ".SRCINFO")); err == nil {
		info, err = srcinfo.Parse(srcRaw)
		if err != nil {
			return e.fail(ExitError, "hooks test: %v", err)
		}
	}

	payload := &hook.Payload{
		Operation: hook.OpInstall,
		PKGBUILD:  string(data),
	}
	if info != nil {
		payload.Pkg = hook.PkgInfo(info, "", aur.Package{})
		payload.Srcinfo = string(srcRaw)
		payload.Sources = hook.RefsFrom(info.BasePackage().Sources("x86_64"))
		payload.Origin = hook.OriginOf(payload.Sources)
	} else {
		payload.Pkg = hook.Pkg{Name: filepath.Base(strings.TrimSuffix(*file, "/PKGBUILD")), Version: "unknown"}
	}

	// temporary hook override: the requested event/provider/mode
	h := config.Hook{Name: "hooks-test", Event: *event, Mode: *mode, Provider: *providerName}
	if *providerName == "" {
		h.Provider = cfg.DefaultProvider
	}
	cfg.Hooks = []config.Hook{h}
	// one hook against explicit material: auto-accept any gate warn —
	// this is a development loop, not a production gate
	engine := hook.NewEngine(cfg, st)
	engine.CompleterFactory = func(p config.Provider) (hook.Completer, error) {
		return llm.NewClient(p)
	}
	results, _, err := engine.Run(e.ctx, *event, payload, hook.RunOptions{Yes: true})
	if err != nil {
		return e.fail(ExitError, "%v", err)
	}
	for _, res := range results {
		fmt.Fprintln(e.out, describeHookResult(res))
		if e.globals.verbose && res.Raw != "" {
			fmt.Fprintf(e.out, "raw response:\n%s\n", res.Raw)
		}
		if res.Err != nil {
			return ExitHookFail
		}
	}
	return ExitOK
}

func describeHookResult(res hook.Result) string {
	if res.Err != nil {
		return fmt.Sprintf("✗ %s failed: %v", res.HookName, res.Err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s [%s/%s] %s risk %s %d findings\nsummary: %s",
		verdictIcon(res.Report.Verdict), res.HookName, res.Provider, res.Model,
		res.Report.Verdict, res.Report.Risk, len(res.Report.Findings), res.Report.Summary)
	for _, f := range res.Report.Findings {
		fmt.Fprintf(&b, "\n  • %s %s", strings.ToUpper(f.Severity), f.Title)
		if f.Detail != "" {
			fmt.Fprintf(&b, "\n    %s", f.Detail)
		}
		if f.Evidence != "" {
			fmt.Fprintf(&b, "\n    evidence: %s", f.Evidence)
		}
	}
	return b.String()
}

func verdictIcon(v string) string {
	switch v {
	case "pass":
		return "✓"
	case "warn":
		return "!"
	default:
		return "✗"
	}
}

// ── prompts ──────────────────────────────────────────────────────────────

func cmdPrompts(e *env, args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(e.errOut, "usage: umbrella prompts list | show <event> | export <event> [--all] [--out DIR]")
		return ExitError
	}
	switch args[0] {
	case "list":
		for _, event := range prompts.ShippedEvents() {
			tmpl, err := prompts.Shipped(event)
			if err != nil {
				return e.fail(ExitError, "%v", err)
			}
			fmt.Fprintf(e.out, "%-10s %s\n", event, tmpl.Version())
		}
		return ExitOK

	case "show":
		if len(args) != 2 {
			return e.fail(ExitError, "prompts show: exactly one event required")
		}
		tmpl, err := prompts.Shipped(args[1])
		if err != nil {
			return e.fail(ExitError, "%v", err)
		}
		fmt.Fprint(e.out, tmpl.Text())
		return ExitOK

	case "export":
		return e.promptsExport(args[1:])
	default:
		return e.fail(ExitError, "unknown prompts subcommand %q", args[0])
	}
}

func (e *env) promptsExport(args []string) int {
	fs := e.newFlagSet("prompts export")
	all := fs.Bool("all", false, "export every shipped template")
	outDir := fs.String("out", "", "target directory (default: the user config dir)")
	if err := e.parse(fs, args); err != nil {
		return ExitError
	}
	var events []string
	if *all {
		events = prompts.ShippedEvents()
	} else if len(fs.Args()) == 1 {
		events = []string{fs.Args()[0]}
	} else {
		return e.fail(ExitError, "prompts export: one event or --all required")
	}
	if *outDir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return e.fail(ExitError, "%v", err)
		}
		*outDir = filepath.Join(base, "umbrella", "prompts")
	}
	if err := os.MkdirAll(*outDir, 0o700); err != nil {
		return e.fail(ExitError, "%v", err)
	}
	for _, event := range events {
		tmpl, err := prompts.Shipped(event)
		if err != nil {
			return e.fail(ExitError, "%v", err)
		}
		path := filepath.Join(*outDir, event+".tmpl")
		if err := os.WriteFile(path, []byte(tmpl.Text()), 0o600); err != nil {
			return e.fail(ExitError, "%v", err)
		}
		fmt.Fprintf(e.out, "exported %s\n", path)
	}
	fmt.Fprintf(e.out, "\npoint a hook at one with: system_prompt = %q\n", filepath.Join(*outDir, "<event>.tmpl"))
	return ExitOK
}

// ── maintenance ──────────────────────────────────────────────────────────

func cmdConfig(e *env, args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(e.errOut, "usage: umbrella config path | validate")
		return ExitError
	}
	path, err := config.Path(e.globals.config)
	if err != nil {
		return e.fail(ExitError, "%v", err)
	}
	switch args[0] {
	case "path":
		fmt.Fprintln(e.out, path)
		return ExitOK
	case "validate":
		cfg, lerr := config.Load(path)
		if lerr != nil {
			return e.fail(ExitConfig, "%v", lerr)
		}
		for _, w := range cfg.Warnings {
			fmt.Fprintf(e.errOut, "warning: %s\n", w)
		}
		fmt.Fprintf(e.out, "%s: valid (%d providers, %d hooks)\n", path, len(cfg.Providers), len(cfg.Hooks))
		return ExitOK
	default:
		return e.fail(ExitError, "unknown config subcommand %q", args[0])
	}
}

func cmdCache(e *env, args []string) int {
	root, err := vcs.DefaultCacheRoot()
	if err != nil {
		return e.fail(ExitError, "%v", err)
	}
	if len(args) == 0 {
		fmt.Fprintln(e.errOut, "usage: umbrella cache dir | clean [--aur] [--build]")
		return ExitError
	}
	switch args[0] {
	case "dir":
		fmt.Fprintln(e.out, root)
		return ExitOK
	case "clean":
		fs := e.newFlagSet("cache clean")
		aurFlag := fs.Bool("aur", false, "clean AUR clones")
		buildFlag := fs.Bool("build", false, "clean build dirs")
		if err := e.parse(fs, args[1:]); err != nil {
			return ExitError
		}
		cleanBoth := !*aurFlag && !*buildFlag
		if cleanBoth || *aurFlag {
			if err := os.RemoveAll(filepath.Join(root, "aur")); err != nil {
				return e.fail(ExitError, "%v", err)
			}
			fmt.Fprintln(e.out, "cleaned", filepath.Join(root, "aur"))
		}
		if cleanBoth || *buildFlag {
			if err := os.RemoveAll(filepath.Join(root, "build")); err != nil {
				return e.fail(ExitError, "%v", err)
			}
			fmt.Fprintln(e.out, "cleaned", filepath.Join(root, "build"))
		}
		return ExitOK
	default:
		return e.fail(ExitError, "unknown cache subcommand %q", args[0])
	}
}

func cmdDoctor(e *env, args []string) int {
	fs := e.newFlagSet("doctor")
	if err := e.parse(fs, args); err != nil {
		return ExitError
	}
	failed := false
	check := func(ok bool, label string) {
		icon := "✓"
		if !ok {
			icon = "✗"
			failed = true
		}
		fmt.Fprintf(e.out, "%s %s\n", icon, label)
	}

	for _, tool := range []string{"git", "makepkg", "pacman", "sudo"} {
		_, err := exec.LookPath(tool)
		check(err == nil, tool+" available")
	}

	path, err := config.Path(e.globals.config)
	if err != nil {
		check(false, "config path: "+err.Error())
	} else {
		cfg, lerr := config.Load(path)
		check(lerr == nil, "config valid ("+path+")")
		if lerr == nil {
			for _, w := range cfg.Warnings {
				fmt.Fprintf(e.errOut, "  warning: %s\n", w)
			}
			// state and cache writability
			st, serr := store.Open()
			check(serr == nil && stateWritable(st), "state directory writable")
			cacheRoot, cerr := vcs.DefaultCacheRoot()
			check(cerr == nil && dirWritable(cacheRoot), "cache directory writable")

			// AUR RPC reachability: any HTTP answer proves reachability
			_, aerr := aur.NewClient("").Info(e.ctx, []string{"pacman"})
			check(aerr == nil, "AUR RPC reachable")

			// providers: GET /models probe
			for _, name := range providerNames(cfg) {
				p := cfg.Providers[name]
				check(providerAnswers(p), fmt.Sprintf("provider %s answers (%s)", name, p.BaseURL))
			}
		}
	}

	if failed {
		return ExitError
	}
	return ExitOK
}

// stateWritable / dirWritable try a temp write.
func stateWritable(st *store.Store) bool {
	return dirWritable(st.Root())
}

func dirWritable(dir string) bool {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false
	}
	probe := filepath.Join(dir, ".write-probe")
	if err := os.WriteFile(probe, []byte("x"), 0o600); err != nil {
		return false
	}
	return os.Remove(probe) == nil
}

func providerNames(cfg *config.Config) []string {
	names := make([]string, 0, len(cfg.Providers))
	for name := range cfg.Providers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// providerAnswers probes <base_url>/models: any HTTP response (including
// 401/404) proves the server is up; only connection failures fail.
func providerAnswers(p config.Provider) bool {
	key := p.APIKey
	if key == "" && p.APIKeyEnv != "" {
		key = os.Getenv(p.APIKeyEnv)
	}
	url := strings.TrimSuffix(p.BaseURL, "/") + "/models"
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return true
}
