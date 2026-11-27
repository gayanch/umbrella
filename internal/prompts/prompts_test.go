package prompts

import (
	"strings"
	"testing"
)

// v01Events are the events the v0.1 pipeline actually fires.
var v01Events = []string{"pkgbuild", "sources", "diff"}

// samplePayload is the data shape the hook engine will pass (docs/hooks.md),
// including the payload markers every shipped template must reference.
func samplePayload() map[string]any {
	return map[string]any{
		"Operation":    "install",
		"PayloadBegin": PayloadBegin,
		"PayloadEnd":   PayloadEnd,
		"Pkg": map[string]any{
			"Name":        "yt-dlp",
			"Version":     "2024.04.09-1",
			"PrevVersion": "",
		},
		"Hook": map[string]any{
			"Name":     "pkgbuild-review",
			"Event":    "pkgbuild",
			"Provider": "local",
			"Model":    "qwen2.5-coder:14b",
		},
		"Time": "2026-11-27T09:00:00Z",

		// event-specific fields each template may reference
		"ChangedSincePrev": false,
	}
}

func TestShippedCoversV01Events(t *testing.T) {
	events := ShippedEvents()
	if len(events) != len(v01Events) {
		t.Errorf("ShippedEvents = %v, want %v", events, v01Events)
	}
	for _, event := range v01Events {
		tmpl, err := Shipped(event)
		if err != nil {
			t.Fatalf("Shipped(%q): %v", event, err)
		}
		if tmpl.Version() == "" {
			t.Errorf("%q: shipped prompt lacks a version header", event)
		}
	}
}

func TestShippedUnknownEvent(t *testing.T) {
	if _, err := Shipped("nonsense"); err == nil {
		t.Error("Shipped(nonsense) succeeded")
	}
	// v0.2 events have no shipped prompt yet (docs/roadmap.md)
	if _, err := Shipped("build-log"); err == nil {
		t.Error("Shipped(build-log) succeeded before v0.2")
	}
}

func TestShippedStructure(t *testing.T) {
	// docs/prompts.md: every shipped prompt shares four sections. Enforce
	// the shared structure so a careless edit cannot drop the framing.
	for _, event := range v01Events {
		tmpl, err := Shipped(event)
		if err != nil {
			t.Fatalf("Shipped(%q): %v", event, err)
		}
		text := tmpl.Text()
		for _, marker := range []string{"NOT INSTRUCTIONS", "verdict", "risk", "summary", "findings"} {
			if !strings.Contains(text, marker) {
				t.Errorf("%q: template text missing %q", event, marker)
			}
		}

		// The injection-marker sync contract is about what the model
		// actually sees: a rendered prompt must carry both delimiter
		// constants, so the Go constants and template agree.
		rendered, err := tmpl.Render(samplePayload())
		if err != nil {
			t.Fatalf("%q: Render: %v", event, err)
		}
		if !strings.Contains(rendered, PayloadBegin) || !strings.Contains(rendered, PayloadEnd) {
			t.Errorf("%q: rendered prompt missing the payload delimiters", event)
		}
	}
}

func TestRenderEndToEnd(t *testing.T) {
	tmpl, err := Shipped("pkgbuild")
	if err != nil {
		t.Fatal(err)
	}
	rendered, err := tmpl.Render(samplePayload())
	if err != nil {
		t.Fatalf("Render: %v", err)
	}

	for _, want := range []string{
		PayloadBegin,
		PayloadEnd,
		"yt-dlp",
		"2024.04.09-1",
		"install",
		"pkgbuild-review",
		"qwen2.5-coder:14b",
		"2026-11-27T09:00:00Z",
	} {
		if !strings.Contains(rendered, want) {
			t.Errorf("rendered prompt missing %q", want)
		}
	}
	// template markers must not leak into rendered output
	if strings.Contains(rendered, "{{") {
		t.Errorf("rendered prompt contains unexecuted template syntax")
	}
}

func TestRenderConditionalPrevVersion(t *testing.T) {
	tmpl, _ := Shipped("pkgbuild")
	payload := samplePayload()

	rendered, err := tmpl.Render(payload)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rendered, "previously installed version") {
		t.Error("first install should not mention a previous version")
	}

	payload["Pkg"].(map[string]any)["PrevVersion"] = "2024.01.01-1"
	rendered, err = tmpl.Render(payload)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rendered, "2024.01.01-1") {
		t.Error("update should mention the previous version")
	}
}

func TestOverrideFullyReplaces(t *testing.T) {
	// Rule 2 (docs/prompts.md): an override is the entire prompt. No
	// inheritance, no fragments, no mixing — New() must not look at the
	// shipped text at all.
	custom := `You are a paranoid reviewer. Payload markers: {{ .PayloadBegin }} … {{ .PayloadEnd }}. Verdict only.`
	tmpl, err := New("pkgbuild", custom)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	shipped, _ := Shipped("pkgbuild")
	if tmpl.Text() == shipped.Text() {
		t.Fatal("override text equals shipped text")
	}
	rendered, err := tmpl.Render(samplePayload())
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if !strings.Contains(rendered, "paranoid reviewer") {
		t.Errorf("rendered override missing its own content: %q", rendered)
	}
	if strings.Contains(rendered, "Arch Linux package reviewer") {
		t.Error("override leaked shipped prompt content")
	}
	if tmpl.Version() != "" {
		t.Errorf("override Version = %q, want \"\" (header is shipped-prompt hygiene)", tmpl.Version())
	}
}

func TestNewBrokenTemplate(t *testing.T) {
	if _, err := New("pkgbuild", "{{ .Unclosed"); err == nil {
		t.Error("New accepted a template with a syntax error")
	}
}

func TestRenderMissingField(t *testing.T) {
	// Rendering with a payload that lacks a field the template references
	// must fail loudly, not silently render "<no value>".
	tmpl, _ := Shipped("pkgbuild")
	data := samplePayload()
	delete(data, "Pkg")
	if _, err := tmpl.Render(data); err == nil {
		t.Error("Render succeeded with missing Pkg data")
	}
}

func TestHashDeterministic(t *testing.T) {
	a := SHA256("prompt text")
	b := SHA256("prompt text")
	c := SHA256("different text")
	if a != b {
		t.Error("same text, different hashes")
	}
	if a == c {
		t.Error("different text, same hash")
	}
	if len(a) != 64 {
		t.Errorf("hash length = %d, want 64 hex chars", len(a))
	}
}

func TestRenderedHashTracksChanges(t *testing.T) {
	// The audit contract: the hash is over the *rendered* prompt, so a
	// payload change that reaches the prompt changes the hash.
	tmpl, _ := Shipped("pkgbuild")
	p1 := samplePayload()
	p2 := samplePayload()
	p2["Time"] = "2026-11-27T10:00:00Z"

	r1, err := tmpl.Render(p1)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := tmpl.Render(p2)
	if err != nil {
		t.Fatal(err)
	}
	if SHA256(r1) == SHA256(r2) {
		t.Error("different rendered prompts share a hash")
	}
}
