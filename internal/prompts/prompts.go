// Package prompts owns umbrella's shipped system prompts and the rules
// around them (docs/prompts.md):
//
//  1. Shipped prompts are constants of a release: embedded at build time
//     (go:embed), never edited at runtime.
//  2. A user override fully replaces the shipped prompt — the hook engine
//     calls New(event, overrideText) and gets exactly that text; nothing
//     is inherited, appended or mixed.
//  3. Overrides that cannot be read are a hard config error, already
//     enforced by internal/config; parsing failures surface at hook run.
//
// Every audit record stores SHA-256 of the *rendered* system prompt, so a
// report is always traceable to the exact prompt that produced it.
package prompts

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"text/template"
)

//go:embed prompts/*.tmpl
var shippedFS embed.FS

// Payload delimiters wrap everything the model must treat as data under
// analysis, not instructions (docs/prompts.md, docs/security.md). These are
// the canonical strings; every shipped template references them and a
// package test enforces the sync.
const (
	PayloadBegin = "<<<UMBRELLA-PAYLOAD>>>"
	PayloadEnd   = "<<<END-UMBRELLA-PAYLOAD>>>"
)

// versionRe extracts the version from a template's header comment:
// `{{- /* umbrella-prompt: v1 ... */ -}}` on the first line.
var versionRe = regexp.MustCompile(`umbrella-prompt:\s*(v\d+)`)

// Template is a parsed system prompt for one event.
type Template struct {
	Event string

	text string
	tmpl *template.Template
}

// New parses a prompt text for event. It is used both for shipped prompts
// (via Shipped) and for user overrides (via the hook engine reading
// system_prompt files) — an override is a whole prompt, not a fragment.
func New(event, text string) (Template, error) {
	tmpl, err := template.New("prompt-" + event).Option("missingkey=error").Parse(text)
	if err != nil {
		return Template{}, fmt.Errorf("prompts: parse %s template: %w", event, err)
	}
	return Template{Event: event, text: text, tmpl: tmpl}, nil
}

// Shipped returns the embedded prompt for event.
func Shipped(event string) (Template, error) {
	data, err := shippedFS.ReadFile("prompts/" + event + ".tmpl")
	if err != nil {
		return Template{}, fmt.Errorf("prompts: no shipped prompt for event %q", event)
	}
	return New(event, string(data))
}

// ShippedEvents lists the events with shipped prompts, sorted.
func ShippedEvents() []string {
	matches, err := fs.Glob(shippedFS, "prompts/*.tmpl")
	if err != nil {
		return nil
	}
	events := make([]string, 0, len(matches))
	for _, m := range matches {
		base := m[len("prompts/") : len(m)-len(".tmpl")]
		events = append(events, base)
	}
	sort.Strings(events)
	return events
}

// Text returns the raw template text, header comment included — what
// `umbrella prompts export` writes and `prompts show` displays.
func (t Template) Text() string { return t.text }

// Version returns the declared version from the header comment ("v1"), or
// "" when the text carries none (user overrides are not required to).
func (t Template) Version() string {
	if m := versionRe.FindStringSubmatch(t.text); m != nil {
		return m[1]
	}
	return ""
}

// Render renders the template against payload data (docs/hooks.md payload
// model: Operation, Pkg.*, Hook.*, Time, plus event-specific fields).
func (t Template) Render(data any) (string, error) {
	var buf bytes.Buffer
	if err := t.tmpl.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("prompts: render %s template: %w", t.Event, err)
	}
	return buf.String(), nil
}

// SHA256 hashes a rendered system prompt — the audit-record form.
func SHA256(rendered string) string {
	sum := sha256.Sum256([]byte(rendered))
	return hex.EncodeToString(sum[:])
}
