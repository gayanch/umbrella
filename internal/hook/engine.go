package hook

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/gayanch/umbrella/internal/config"
	"github.com/gayanch/umbrella/internal/llm"
	"github.com/gayanch/umbrella/internal/prompts"
)

// Action is what the engine tells the pipeline to do after a run. Exit
// codes per docs/cli.md: aborts map to 2 (verdict) and 4 (hook failure).
type Action int

const (
	ActionProceed    Action = iota
	ActionWarn              // continue, but with a warning to surface
	ActionSkipped           // hook did not run (skip flags) — banner note + audit
	ActionAbortBlock        // gate verdict block, or declined gate warn → exit 2
	ActionAbortFail         // gate hook execution failure → exit 4
)

// ExitCode maps an action to the documented process exit code.
func (a Action) ExitCode() int {
	switch a {
	case ActionAbortBlock:
		return 2
	case ActionAbortFail:
		return 4
	default:
		return 0
	}
}

// rank orders outcomes worst-first for aggregation. A gate block is the
// worst outcome ("worst outcome wins: block > confirm > pass"), ahead of a
// hook failure: both abort, but block is the explicit verdict signal.
func (a Action) rank() int {
	switch a {
	case ActionAbortBlock:
		return 3
	case ActionAbortFail:
		return 2
	case ActionWarn:
		return 1
	default:
		return 0
	}
}

func worst(a, b Action) Action {
	if a.rank() >= b.rank() {
		return a
	}
	return b
}

// Completer is the model-facing surface; *llm.Client satisfies it.
type Completer interface {
	Complete(ctx context.Context, req llm.ChatRequest) (*llm.ChatResponse, error)
}

// CompleterFactory builds a Completer for a provider. The default wraps
// llm.NewClient; tests substitute fakes.
type CompleterFactory func(p config.Provider) (Completer, error)

// Result is one hook's outcome.
type Result struct {
	HookName string
	Event    string
	Provider string // provider name as used
	Model    string // model name as used
	Mode     string // effective mode: advisory or gate (after --strict)
	Action   Action
	Report   *Report
	Raw      string // raw model content, for display and audit
	Err      error
}

// Engine runs hooks for events. It is sequential by design — deterministic
// report order (parallel execution is an opt-in v0.2 feature).
type Engine struct {
	cfg   *config.Config
	audit AuditSink

	// CompleterFactory defaults to real LLM clients; replaceable in tests.
	CompleterFactory CompleterFactory

	// Confirm asks the user to accept a gate warn. nil (or false) means
	// declined → abort; --yes short-circuits without asking.
	Confirm func(report Report) bool
}

// NewEngine builds an engine over a loaded config.
func NewEngine(cfg *config.Config, audit AuditSink) *Engine {
	return &Engine{
		cfg:              cfg,
		audit:            audit,
		CompleterFactory: defaultCompleterFactory,
	}
}

func defaultCompleterFactory(p config.Provider) (Completer, error) {
	return llm.NewClient(p)
}

// RunOptions carry the per-run flags (docs/cli.md shared flags).
type RunOptions struct {
	NoHooks bool     // --no-hooks: banner + audit, no analysis
	Strict  bool     // --strict: advisory hooks run as gate
	Skip    []string // --skip-hook NAME (repeatable)
	Force   bool     // --force: downgrade gate warn (never block)
	Yes     bool     // --yes: auto-accept gate warn
}

// Run executes every active hook bound to event, in config order, against
// the payload. It returns per-hook results (config order) and the overall
// action. An error return means the run itself broke — per-hook problems
// are inside Result, never a panic.
func (e *Engine) Run(ctx context.Context, event string, payload *Payload, opts RunOptions) ([]Result, Action, error) {
	skip := make(map[string]bool, len(opts.Skip))
	for _, name := range opts.Skip {
		skip[name] = true
	}

	var results []Result
	overall := ActionProceed
	for _, h := range e.cfg.Hooks {
		if h.Event != event || !h.IsActive() {
			continue
		}
		var r *Result
		switch {
		case opts.NoHooks:
			r = e.recordSkipped(payload, h, "--no-hooks active")
		case skip[h.Name]:
			r = e.recordSkipped(payload, h, "skipped via --skip-hook")
		default:
			var err error
			r, err = e.runHook(ctx, payload, h, opts)
			if err != nil {
				return nil, ActionProceed, err
			}
		}
		results = append(results, *r)
		overall = worst(overall, r.Action)
	}
	return results, overall, nil
}

// providerName resolves the hook's provider name for display and audit.
func (e *Engine) providerName(h config.Hook) string {
	if h.Provider != "" {
		return h.Provider
	}
	return e.cfg.DefaultProvider
}

// runHook executes one hook: resolve provider, render prompt, assemble the
// truncated user message, call the model, validate the report, apply the
// mode matrix, and always write the audit record.
func (e *Engine) runHook(ctx context.Context, payload *Payload, h config.Hook, opts RunOptions) (*Result, error) {
	started := time.Now()
	mode := "advisory"
	if h.IsGate() || opts.Strict {
		mode = "gate"
	}
	audit := func(r Result, rec AuditRecord) *Result {
		if err := e.audit.Write(rec); err != nil {
			err = fmt.Errorf("audit write: %w", err)
			r.Err = errors.Join(r.Err, err)
			// An unwritable audit trail is a real failure: fail closed.
			if r.Action == ActionProceed {
				r.Action = failureAction(mode)
			}
		}
		return &r
	}
	earlyFailure := func(cause error) (*Result, error) {
		cause = fmt.Errorf("hook %s: %w", h.Name, cause)
		e.audit.Write(AuditRecord{
			Time:      time.Now().Format(time.RFC3339),
			Operation: string(payload.Operation),
			Event:     h.Event,
			Package:   payload.Pkg.Name,
			Version:   payload.Pkg.Version,
			Hook:      h.Name,
			Mode:      mode,
			Error:     cause.Error(),
			LatencyMS: time.Since(started).Milliseconds(),
		})
		return &Result{HookName: h.Name, Event: h.Event, Mode: mode, Action: failureAction(mode), Err: cause}, nil
	}

	provider, err := e.cfg.ResolveProvider(h)
	if err != nil {
		return earlyFailure(err)
	}

	// Identify the run inside the payload — before any serialization, so
	// both the user message and the system prompt see it.
	payload.Hook = HookRef{Name: h.Name, Event: h.Event, Provider: e.providerName(h), Model: provider.Model}

	// System prompt: full override or shipped default (docs/prompts.md).
	var tmpl prompts.Template
	if h.SystemPrompt != "" {
		data, err := os.ReadFile(h.SystemPrompt)
		if err != nil {
			return earlyFailure(fmt.Errorf("read system_prompt: %w", err))
		}
		tmpl, err = prompts.New(h.Event, string(data))
		if err != nil {
			return earlyFailure(err)
		}
	} else {
		tmpl, err = prompts.Shipped(h.Event)
		if err != nil {
			return earlyFailure(err)
		}
	}

	// The payload the model sees: user message with per-field truncation.
	user, err := payload.UserMessage(e.cfg.Analysis.Truncation)
	if err != nil {
		return earlyFailure(err)
	}
	system, err := tmpl.Render(payload)
	if err != nil {
		return earlyFailure(err)
	}

	completer, err := e.CompleterFactory(provider)
	if err != nil {
		return earlyFailure(err)
	}

	// Hard cap per hook run: the smaller of the two timeouts
	// (docs/configuration.md). The LLM client enforces its own as well;
	// an outer deadline already tighter than analysis.timeout stays.
	if d := e.cfg.Analysis.Timeout.D(); d > 0 {
		if dl, ok := ctx.Deadline(); !ok || dl.After(time.Now().Add(d)) {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, d)
			defer cancel()
		}
	}

	resp, err := completer.Complete(ctx, llm.ChatRequest{System: system, User: user})
	latency := time.Since(started).Milliseconds()

	base := AuditRecord{
		Time:         time.Now().Format(time.RFC3339),
		Operation:    string(payload.Operation),
		Event:        h.Event,
		Package:      payload.Pkg.Name,
		Version:      payload.Pkg.Version,
		PrevVersion:  payload.Pkg.PrevVersion,
		Hook:         h.Name,
		Mode:         mode,
		Provider:     e.providerName(h),
		Model:        provider.Model,
		PromptSHA256: prompts.SHA256(system),
		LatencyMS:    latency,
	}

	if err != nil {
		base.Error = err.Error()
		return audit(Result{
			HookName: h.Name, Event: h.Event, Provider: e.providerName(h), Model: provider.Model,
			Mode: mode, Action: failureAction(mode), Err: err,
		}, base), nil
	}
	base.Raw = resp.Content
	if resp.RetriedWithoutJSONMode {
		base.RetriedWithoutJSONMode = true
	}

	report, err := ParseReport(resp.Content)
	if err != nil {
		base.Error = err.Error()
		return audit(Result{
			HookName: h.Name, Event: h.Event, Provider: e.providerName(h), Model: provider.Model,
			Mode: mode, Action: failureAction(mode), Raw: resp.Content, Err: err,
		}, base), nil
	}

	base.Verdict = report.Verdict
	base.Risk = report.Risk
	base.Summary = report.Summary
	base.Findings = report.Findings

	// Outcome matrix (docs/hooks.md), with the bypass notes that keep
	// overrides loud.
	res := Result{
		HookName: h.Name, Event: h.Event,
		Provider: e.providerName(h), Model: provider.Model,
		Mode: mode, Report: &report, Raw: resp.Content,
	}
	switch report.Verdict {
	case "pass":
		res.Action = ActionProceed
	case "block":
		if mode == "gate" {
			res.Action = ActionAbortBlock
		} else {
			res.Action = ActionProceed
		}
	default: // warn
		switch {
		case mode == "advisory":
			res.Action = ActionProceed
		case opts.Force:
			res.Action = ActionProceed
			base.Bypass = "gate warn downgraded via --force"
		case opts.Yes:
			res.Action = ActionProceed
			base.Bypass = "gate warn auto-accepted via --yes"
		case e.Confirm != nil && e.Confirm(report):
			res.Action = ActionProceed
		default:
			res.Action = ActionAbortBlock
			base.Bypass = "gate warn declined (non-interactive or user declined)"
		}
	}
	return audit(res, base), nil
}

// failureAction maps a hook execution failure through the mode matrix:
// advisory → warning banner and continue; gate → abort (exit 4).
func failureAction(mode string) Action {
	if mode == "gate" {
		return ActionAbortFail
	}
	return ActionWarn
}

// recordSkipped writes the bypass audit record for a hook that did not run.
func (e *Engine) recordSkipped(payload *Payload, h config.Hook, why string) *Result {
	model := ""
	if provider, err := e.cfg.ResolveProvider(h); err == nil {
		model = provider.Model
	}
	e.audit.Write(AuditRecord{
		Time:      time.Now().Format(time.RFC3339),
		Operation: string(payload.Operation),
		Event:     h.Event,
		Package:   payload.Pkg.Name,
		Version:   payload.Pkg.Version,
		Hook:      h.Name,
		Provider:  e.providerName(h),
		Model:     model,
		Bypass:    why,
	})
	return &Result{HookName: h.Name, Event: h.Event, Mode: h.Mode, Action: ActionSkipped}
}
