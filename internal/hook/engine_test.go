package hook

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gayanch/umbrella/internal/config"
	"github.com/gayanch/umbrella/internal/llm"
	"github.com/gayanch/umbrella/internal/prompts"
)

// fakeCompleter answers with canned content or error; records requests.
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
	return &llm.ChatResponse{Content: f.content, FinishReason: "stop"}, nil
}

// memSink keeps every audit record.
type memSink struct {
	records []AuditRecord
	err     error
}

func (m *memSink) Write(r AuditRecord) error {
	if m.err != nil {
		return m.err
	}
	m.records = append(m.records, r)
	return nil
}

// testEnv wires an engine with one hook and returns everything to inspect.
type testEnv struct {
	engine *Engine
	compl  *fakeCompleter
	sink   *memSink
	cfg    *config.Config
}

func newEnv(t *testing.T, mutate func(*config.Config)) *testEnv {
	t.Helper()
	cfg := &config.Config{
		DefaultProvider: "local",
		Providers: map[string]config.Provider{
			"local": {BaseURL: "http://127.0.0.1:11434/v1", Model: "test-model"},
		},
		Hooks: []config.Hook{{Name: "review", Event: "pkgbuild", Mode: "advisory"}},
		Analysis: config.Analysis{
			Timeout:    config.Duration(120 * time.Second),
			Truncation: 20000,
		},
	}
	if mutate != nil {
		mutate(cfg)
	}
	env := &testEnv{compl: &fakeCompleter{}, sink: &memSink{}, cfg: cfg}
	env.engine = NewEngine(cfg, env.sink)
	env.engine.CompleterFactory = func(p config.Provider) (Completer, error) {
		return env.compl, nil
	}
	return env
}

func passReport() string {
	return `{"verdict":"pass","risk":"low","summary":"nothing found","findings":[],"notes":[]}`
}

func blockReport() string {
	return `{"verdict":"block","risk":"critical","summary":"evil","findings":[{"severity":"critical","title":"backdoor","detail":"curl | sh"}]}`
}

func warnReport() string {
	return `{"verdict":"warn","risk":"medium","summary":"suspicious","findings":[{"severity":"low","title":"http","detail":"plain http source"}]}`
}

func payload() *Payload {
	return &Payload{
		Operation:    OpInstall,
		PayloadBegin: "<<<BEGIN>>>",
		PayloadEnd:   "<<<END>>>",
		Pkg:          Pkg{Name: "app", Version: "1.0-1"},
		PKGBUILD:     "build() { make; }",
	}
}

func run(env *testEnv, payload *Payload, opts RunOptions) ([]Result, Action, error) {
	return env.engine.Run(context.Background(), "pkgbuild", payload, opts)
}

func TestHappyPassAdvisory(t *testing.T) {
	env := newEnv(t, nil)
	env.compl.content = passReport()

	results, overall, err := run(env, payload(), RunOptions{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if overall != ActionProceed {
		t.Errorf("overall = %v, want proceed", overall)
	}
	if len(results) != 1 || results[0].Action != ActionProceed || results[0].Report == nil {
		t.Fatalf("results = %+v", results)
	}
	if results[0].Report.Verdict != "pass" {
		t.Errorf("verdict = %q", results[0].Report.Verdict)
	}

	// audit record completeness (docs/hooks.md)
	if len(env.sink.records) != 1 {
		t.Fatalf("audit records = %d", len(env.sink.records))
	}
	rec := env.sink.records[0]
	if rec.Verdict != "pass" || rec.Risk != "low" || rec.Hook != "review" || rec.Mode != "advisory" {
		t.Errorf("audit = %+v", rec)
	}
	if rec.PromptSHA256 == "" || rec.Provider != "local" || rec.Model != "test-model" {
		t.Errorf("audit metadata incomplete: %+v", rec)
	}
	if rec.Package != "app" || rec.Version != "1.0-1" || rec.Operation != "install" {
		t.Errorf("audit package block: %+v", rec)
	}
	if rec.Bypass != "" {
		t.Errorf("clean run has bypass note %q", rec.Bypass)
	}
}

func TestGateBlockAborts(t *testing.T) {
	env := newEnv(t, func(c *config.Config) { c.Hooks[0].Mode = "gate" })
	env.compl.content = blockReport()

	_, overall, err := run(env, payload(), RunOptions{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if overall != ActionAbortBlock || overall.ExitCode() != 2 {
		t.Errorf("overall = %v, want abort block (exit 2)", overall)
	}
}

func TestAdvisoryBlockContinues(t *testing.T) {
	// advisory mode prints the report and continues even on block
	env := newEnv(t, nil)
	env.compl.content = blockReport()
	_, overall, err := run(env, payload(), RunOptions{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if overall != ActionProceed {
		t.Errorf("overall = %v, want proceed (advisory never aborts)", overall)
	}
}

func TestGateEndpointErrorAborts(t *testing.T) {
	env := newEnv(t, func(c *config.Config) { c.Hooks[0].Mode = "gate" })
	env.compl.err = errors.New("connection refused")

	results, overall, err := run(env, payload(), RunOptions{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if overall != ActionAbortFail || overall.ExitCode() != 4 {
		t.Errorf("overall = %v, want abort fail (exit 4)", overall)
	}
	if results[0].Err == nil {
		t.Error("result should carry the error")
	}
	rec := env.sink.records[0]
	if rec.Error == "" || rec.Verdict != "" {
		t.Errorf("audit should record the failure without a verdict: %+v", rec)
	}
}

func TestAdvisoryEndpointErrorWarns(t *testing.T) {
	env := newEnv(t, nil)
	env.compl.err = errors.New("connection refused")
	_, overall, err := run(env, payload(), RunOptions{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if overall != ActionWarn {
		t.Errorf("overall = %v, want warn (advisory failure is a banner, not an abort)", overall)
	}
}

func TestInvalidReportGateAborts(t *testing.T) {
	env := newEnv(t, func(c *config.Config) { c.Hooks[0].Mode = "gate" })
	env.compl.content = "not json at all"
	_, overall, _ := run(env, payload(), RunOptions{})
	if overall != ActionAbortFail {
		t.Errorf("overall = %v, want abort fail", overall)
	}
}

func TestGateWarnNeedsConfirmation(t *testing.T) {
	env := newEnv(t, func(c *config.Config) { c.Hooks[0].Mode = "gate" })
	env.compl.content = warnReport()

	// no Confirm callback and no --yes: non-interactive → declined (abort)
	_, overall, _ := run(env, payload(), RunOptions{})
	if overall != ActionAbortBlock {
		t.Errorf("overall = %v, want abort (declined gate warn)", overall)
	}

	// explicit decline
	env2 := newEnv(t, func(c *config.Config) { c.Hooks[0].Mode = "gate" })
	env2.compl.content = warnReport()
	env2.engine.Confirm = func(Report) bool { return false }
	_, overall, _ = run(env2, payload(), RunOptions{})
	if overall != ActionAbortBlock {
		t.Errorf("overall = %v, want abort (user declined)", overall)
	}

	// acceptance
	env3 := newEnv(t, func(c *config.Config) { c.Hooks[0].Mode = "gate" })
	env3.compl.content = warnReport()
	var asked Report
	env3.engine.Confirm = func(r Report) bool { asked = r; return true }
	_, overall, _ = run(env3, payload(), RunOptions{})
	if overall != ActionProceed {
		t.Errorf("overall = %v, want proceed (confirmed)", overall)
	}
	if asked.Verdict != "warn" {
		t.Errorf("confirm received verdict %q, want warn", asked.Verdict)
	}
}

func TestYesAutoAcceptsWarn(t *testing.T) {
	env := newEnv(t, func(c *config.Config) { c.Hooks[0].Mode = "gate" })
	env.compl.content = warnReport()
	_, overall, _ := run(env, payload(), RunOptions{Yes: true})
	if overall != ActionProceed {
		t.Errorf("overall = %v, want proceed", overall)
	}
	if env.sink.records[0].Bypass == "" {
		t.Error("--yes must leave an audit note (bypasses are never silent)")
	}
}

func TestForceDowngradesWarnNotBlock(t *testing.T) {
	env := newEnv(t, func(c *config.Config) { c.Hooks[0].Mode = "gate" })
	env.compl.content = warnReport()
	_, overall, _ := run(env, payload(), RunOptions{Force: true})
	if overall != ActionProceed {
		t.Errorf("warn+force: overall = %v, want proceed", overall)
	}
	if env.sink.records[0].Bypass == "" {
		t.Error("--force must leave an audit note")
	}

	env2 := newEnv(t, func(c *config.Config) { c.Hooks[0].Mode = "gate" })
	env2.compl.content = blockReport()
	_, overall, _ = run(env2, payload(), RunOptions{Force: true})
	if overall != ActionAbortBlock {
		t.Errorf("block+force: overall = %v, want abort (force never downgrades block)", overall)
	}
}

func TestStrictEscalatesAdvisory(t *testing.T) {
	env := newEnv(t, nil)
	env.compl.content = blockReport()
	_, overall, _ := run(env, payload(), RunOptions{Strict: true})
	if overall != ActionAbortBlock {
		t.Errorf("overall = %v, want abort under --strict", overall)
	}
	if env.sink.records[0].Mode != "gate" {
		t.Errorf("audit mode = %q, want gate under strict", env.sink.records[0].Mode)
	}
}

func TestSkipHookRecordsBypass(t *testing.T) {
	env := newEnv(t, nil)
	env.compl.content = passReport()
	results, overall, _ := run(env, payload(), RunOptions{Skip: []string{"review"}})
	if overall != ActionProceed || results[0].Action != ActionSkipped {
		t.Errorf("results/overall = %+v/%v, want skipped", results, overall)
	}
	if len(env.compl.reqs) != 0 {
		t.Error("skipped hook must not call the model")
	}
	if len(env.sink.records) != 1 || !strings.Contains(env.sink.records[0].Bypass, "--skip-hook") {
		t.Errorf("audit = %+v, want bypass note", env.sink.records)
	}
}

func TestNoHooksRecordsAndSkips(t *testing.T) {
	env := newEnv(t, func(c *config.Config) {
		c.Hooks = append(c.Hooks, config.Hook{Name: "second", Event: "pkgbuild"})
	})
	results, overall, _ := run(env, payload(), RunOptions{NoHooks: true})
	if overall != ActionProceed || len(results) != 2 {
		t.Fatalf("results = %+v, overall = %v", results, overall)
	}
	if len(env.compl.reqs) != 0 {
		t.Error("--no-hooks must not call the model")
	}
	for _, rec := range env.sink.records {
		if !strings.Contains(rec.Bypass, "--no-hooks") {
			t.Errorf("audit record %+v lacks --no-hooks note", rec)
		}
	}
}

func TestDisabledHooksRunNothing(t *testing.T) {
	env := newEnv(t, func(c *config.Config) {
		enabled := true
		disabled := false
		c.Hooks = []config.Hook{
			{Name: "off", Event: "pkgbuild", Enabled: &disabled},
			{Name: "on", Event: "pkgbuild", Mode: "gate", Enabled: &enabled},
		}
	})
	env.compl.content = passReport()
	results, overall, _ := run(env, payload(), RunOptions{})
	if len(results) != 1 || results[0].HookName != "on" {
		t.Fatalf("results = %+v, want only the enabled hook", results)
	}
	if overall != ActionProceed {
		t.Errorf("overall = %v", overall)
	}
	if len(env.sink.records) != 1 {
		t.Errorf("disabled hooks must be silent (no audit): %d records", len(env.sink.records))
	}
}

func TestWorstOutcomeWins(t *testing.T) {
	env := newEnv(t, func(c *config.Config) {
		c.Hooks = []config.Hook{
			{Name: "one", Event: "pkgbuild", Mode: "advisory"},
			{Name: "two", Event: "pkgbuild", Mode: "gate"},
		}
	})
	// first hook passes, second blocks — one block aborts regardless
	env.compl.content = passReport()
	env.engine.CompleterFactory = func(p config.Provider) (Completer, error) {
		if len(env.compl.reqs) == 0 {
			return env.compl, nil
		}
		return &fakeCompleter{content: blockReport()}, nil
	}
	_, overall, _ := run(env, payload(), RunOptions{})
	if overall != ActionAbortBlock {
		t.Errorf("overall = %v, want abort (one block wins)", overall)
	}
}

func TestResultsInConfigOrder(t *testing.T) {
	env := newEnv(t, func(c *config.Config) {
		c.Hooks = []config.Hook{
			{Name: "zeta", Event: "pkgbuild"},
			{Name: "alpha", Event: "pkgbuild"},
		}
	})
	env.compl.content = passReport()
	results, _, _ := run(env, payload(), RunOptions{})
	if results[0].HookName != "zeta" || results[1].HookName != "alpha" {
		t.Errorf("order = [%s, %s], want config order", results[0].HookName, results[1].HookName)
	}
}

func TestPromptOverrideIsWhole(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "override.tmpl")
	if err := os.WriteFile(path, []byte("CUSTOM PROMPT {{ .Pkg.Name }} {{ .PayloadBegin }}"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := newEnv(t, func(c *config.Config) {
		c.Hooks[0].SystemPrompt = path
		c.Hooks[0].Mode = "gate"
	})
	env.compl.content = passReport()
	_, _, err := run(env, payload(), RunOptions{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	system := env.compl.reqs[0].System
	if !strings.Contains(system, "CUSTOM PROMPT app") {
		t.Errorf("override not used as-is: %q", system)
	}
	if strings.Contains(system, "Arch Linux package reviewer") {
		t.Error("override leaked shipped prompt content")
	}
}

func TestPromptSHA256InAudit(t *testing.T) {
	env := newEnv(t, nil)
	env.compl.content = passReport()
	_, _, _ = run(env, payload(), RunOptions{})
	// the audit hash must be over the rendered system prompt the model saw
	req := env.compl.reqs[0]
	if env.sink.records[0].PromptSHA256 != promptsSHA(req.System) {
		t.Errorf("audit prompt hash %q does not match rendered prompt", env.sink.records[0].PromptSHA256)
	}
}

func TestTruncationAppliedToUserMessage(t *testing.T) {
	env := newEnv(t, func(c *config.Config) { c.Analysis.Truncation = 100 })
	env.compl.content = passReport()
	long := strings.Repeat("x", 300)
	p := payload()
	p.PKGBUILD = long
	_, _, _ = run(env, p, RunOptions{})

	user := env.compl.reqs[0].User
	if strings.Contains(user, long) {
		t.Error("user message carries the untruncated field")
	}
	if !strings.Contains(user, "[[truncated ") {
		t.Errorf("user message lacks truncation marker: %q", user[:min(200, len(user))])
	}
}

func TestAnalysisTimeoutSetsDeadline(t *testing.T) {
	env := newEnv(t, nil)
	env.compl.content = passReport()
	var sawDeadline bool
	env.engine.CompleterFactory = func(p config.Provider) (Completer, error) {
		return deadlineChecker{fn: func(ctx context.Context) { _, sawDeadline = ctx.Deadline() }}, nil
	}
	_, _, _ = run(env, payload(), RunOptions{})
	if !sawDeadline {
		t.Error("completer did not receive a context with a deadline")
	}
}

type deadlineChecker struct {
	fn func(ctx context.Context)
}

func (d deadlineChecker) Complete(ctx context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	d.fn(ctx)
	return &llm.ChatResponse{Content: passReport()}, nil
}

func TestProviderResolutionFailureIsHookFailure(t *testing.T) {
	env := newEnv(t, func(c *config.Config) {
		c.Hooks[0].Provider = "ghost"
		c.Hooks[0].Mode = "gate"
	})
	results, overall, err := run(env, payload(), RunOptions{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if overall != ActionAbortFail {
		t.Errorf("overall = %v, want abort fail", overall)
	}
	if results[0].Err == nil {
		t.Error("result should carry the error")
	}
	if len(env.compl.reqs) != 0 {
		t.Error("no model call should happen")
	}
	if len(env.sink.records) != 1 || env.sink.records[0].Error == "" {
		t.Errorf("audit should record the failure: %+v", env.sink.records)
	}
}

func TestAuditWriteFailureFailsClosed(t *testing.T) {
	env := newEnv(t, func(c *config.Config) { c.Hooks[0].Mode = "gate" })
	env.compl.content = passReport()
	env.sink.err = errors.New("disk full")
	results, overall, _ := run(env, payload(), RunOptions{})
	if overall != ActionAbortFail {
		t.Errorf("overall = %v, want abort fail (unwritable audit trail)", overall)
	}
	if results[0].Err == nil || !strings.Contains(results[0].Err.Error(), "disk full") {
		t.Errorf("err = %v, want audit error surfaced", results[0].Err)
	}
}

func TestEventsOnlyRunTheirHooks(t *testing.T) {
	env := newEnv(t, func(c *config.Config) {
		c.Hooks = []config.Hook{{Name: "sources-hook", Event: "sources"}}
	})
	results, overall, _ := run(env, payload(), RunOptions{})
	if len(results) != 0 || overall != ActionProceed {
		t.Errorf("results = %+v overall = %v, want no hooks fired", results, overall)
	}
}

func TestLatencyAndTimeRecorded(t *testing.T) {
	env := newEnv(t, nil)
	env.compl.content = passReport()
	_, _, _ = run(env, payload(), RunOptions{})
	rec := env.sink.records[0]
	if rec.LatencyMS < 0 {
		t.Errorf("latency = %d", rec.LatencyMS)
	}
	if _, err := time.Parse(time.RFC3339, rec.Time); err != nil {
		t.Errorf("audit time %q not RFC 3339: %v", rec.Time, err)
	}
}

// promptsSHA hashes the rendered system prompt exactly as the engine does.
func promptsSHA(s string) string { return prompts.SHA256(s) }
