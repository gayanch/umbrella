package hook

// AuditRecord is one hook run's audit trail entry (docs/hooks.md): package
// and versions, operation, hook config snapshot, provider and model, prompt
// SHA-256, verdict and findings, raw response, latency, and any bypass
// flags in effect. Bypasses are never silent.
type AuditRecord struct {
	Time        string `json:"time"` // RFC 3339
	Operation   string `json:"operation"`
	Event       string `json:"event"`
	Package     string `json:"package"`
	Version     string `json:"version"`
	PrevVersion string `json:"prev_version,omitempty"`

	Hook     string `json:"hook"`
	Mode     string `json:"mode"`
	Provider string `json:"provider"`
	Model    string `json:"model"`

	PromptSHA256 string `json:"prompt_sha256"`

	Verdict  string    `json:"verdict,omitempty"`
	Risk     string    `json:"risk,omitempty"`
	Summary  string    `json:"summary,omitempty"`
	Findings []Finding `json:"findings,omitempty"`

	Raw   string `json:"raw,omitempty"`
	Error string `json:"error,omitempty"`

	LatencyMS int64 `json:"latency_ms"`

	// Bypass notes: skipped via --skip-hook, disabled by --no-hooks,
	// warn auto-accepted via --yes or --force. Empty for clean runs.
	Bypass string `json:"bypass,omitempty"`

	RetriedWithoutJSONMode bool `json:"retried_without_json_mode,omitempty"`
}

// AuditSink receives one record per hook run. The state store implements
// it on disk (~/.local/state/umbrella/reports/, docs/architecture.md);
// tests use in-memory sinks.
type AuditSink interface {
	Write(record AuditRecord) error
}
