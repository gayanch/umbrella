// Package hook is umbrella's analysis engine (docs/hooks.md): it assembles
// payloads, renders prompts, calls providers, validates reports, applies
// the advisory/gate outcome matrix and writes audit records.
//
// The rules that matter most (docs/security.md):
//
//   - Gate hooks fail closed: transport errors, timeouts and invalid
//     reports abort the operation (exit 4).
//   - The verdict is the single gating signal; severity and risk are for
//     humans and coloring.
//   - Every run — including failures, skips and bypasses — writes an audit
//     record. Bypasses are never silent.
package hook

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/gayanch/umbrella/internal/aur"
	"github.com/gayanch/umbrella/internal/prompts"
	"github.com/gayanch/umbrella/internal/srcinfo"
)

// Operation is the pipeline operation firing the event.
type Operation string

const (
	OpInstall Operation = "install"
	OpUpdate  Operation = "update"
)

// Pkg is the common package identity block (docs/hooks.md payload model).
type Pkg struct {
	Name        string `json:"name"`
	Version     string `json:"version"`      // target, pkgver-pkgrel, epoch prefixed
	PrevVersion string `json:"prev_version"` // "" on first install
	Description string `json:"description"`
	URL         string `json:"url"`
	Maintainer  string `json:"maintainer"`
	Votes       int    `json:"votes"`
	OutOfDate   bool   `json:"out_of_date"`
}

// HookRef identifies the hook and its provider for this run.
type HookRef struct {
	Name     string `json:"name"`
	Event    string `json:"event"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

// SourceRef is one declared source with origin facts (sources event).
type SourceRef struct {
	Location  string   `json:"location"`
	Protocol  string   `json:"protocol"`
	Filename  string   `json:"filename"`
	Checksums []string `json:"checksums,omitempty"`
	Skipped   bool     `json:"skipped,omitempty"`
}

// OriginFacts summarizes where the sources come from: the first remote
// source's host and whether it is served over TLS.
type OriginFacts struct {
	Host  string `json:"host"`
	HTTPS bool   `json:"https"`
	Empty bool   `json:"empty"` // no remote sources declared
}

// Payload is the analysis payload for one hook run. It is a single additive
// struct (docs/hooks.md contract: fields are added, never removed or
// renamed); templates and the user message read only the fields their
// event populates. PayloadBegin/End carry the injection markers and are
// excluded from the serialized user message.
type Payload struct {
	Operation    Operation `json:"operation"`
	Pkg          Pkg       `json:"pkg"`
	Hook         HookRef   `json:"hook"`
	Time         string    `json:"time"` // RFC 3339
	PayloadBegin string    `json:"-"`
	PayloadEnd   string    `json:"-"`

	// pkgbuild event
	PKGBUILD       string            `json:"pkgbuild,omitempty"`
	Srcinfo        string            `json:"srcinfo,omitempty"`
	InstallScripts map[string]string `json:"install_scripts,omitempty"`

	// sources event
	Sources          []SourceRef `json:"sources,omitempty"`
	Origin           OriginFacts `json:"origin,omitempty"`
	PrevSources      []SourceRef `json:"prev_sources,omitempty"`
	ChangedSincePrev bool        `json:"changed_since_prev,omitempty"`

	// diff event
	Diff         string `json:"diff,omitempty"`
	SrcinfoDiff  string `json:"srcinfo_diff,omitempty"`
	FilesChanged int    `json:"files_changed,omitempty"`
}

// TruncationMarker is appended to any payload field cut to the analysis
// truncation limit (docs/hooks.md: the model must know it sees a truncated
// view). The format is fixed: [[truncated N chars]].
const TruncationMarker = "[[truncated %d chars]]"

// UserMessage renders the user message for a hook call: a short header,
// then the payload serialized as JSON inside the injection markers.
// Every string longer than truncation is cut with an explicit marker —
// silently shrinking data would misrepresent what the model saw.
func (p *Payload) UserMessage(truncation int) (string, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return "", fmt.Errorf("hook: serialize payload: %w", err)
	}
	var generic any
	if err := json.Unmarshal(raw, &generic); err != nil {
		return "", fmt.Errorf("hook: reparse payload: %w", err)
	}
	generic = truncateAny(generic, truncation)

	data, err := json.MarshalIndent(generic, "", "  ")
	if err != nil {
		return "", fmt.Errorf("hook: encode payload: %w", err)
	}
	header := fmt.Sprintf("Umbrella %s payload for %s %s (hook %s, event %s).",
		p.Operation, p.Pkg.Name, p.Pkg.Version, p.Hook.Name, p.Hook.Event)
	return header + "\n\n" + prompts.PayloadBegin + "\n" + string(data) + "\n" + prompts.PayloadEnd, nil
}

// truncateAny walks a decoded JSON value and truncates every string.
func truncateAny(v any, limit int) any {
	switch t := v.(type) {
	case string:
		return truncateString(t, limit)
	case map[string]any:
		for k, val := range t {
			t[k] = truncateAny(val, limit)
		}
		return t
	case []any:
		for i, val := range t {
			t[i] = truncateAny(val, limit)
		}
		return t
	default:
		return v
	}
}

func truncateString(s string, limit int) string {
	if limit <= 0 || len(s) <= limit {
		return s
	}
	cut := len(s) - limit
	return s[:limit] + fmt.Sprintf(TruncationMarker, cut)
}

// RefsFrom converts parsed .SRCINFO sources into payload source refs.
func RefsFrom(sources []srcinfo.Source) []SourceRef {
	if len(sources) == 0 {
		return nil
	}
	refs := make([]SourceRef, 0, len(sources))
	for _, s := range sources {
		refs = append(refs, SourceRef{
			Location:  s.Location,
			Protocol:  s.Protocol,
			Filename:  s.Filename,
			Checksums: s.Checksums,
			Skipped:   s.Skipped(),
		})
	}
	return refs
}

// OriginOf derives the origin facts from source refs: the first remote
// (non-local) source defines host and TLS status.
func OriginOf(refs []SourceRef) OriginFacts {
	for _, r := range refs {
		if r.Protocol == "local" {
			continue
		}
		u, err := url.Parse(r.Location)
		if err != nil {
			continue
		}
		// VCS compounds carry their transport: git+https is TLS, git is not.
		return OriginFacts{Host: u.Hostname(), HTTPS: strings.Contains(r.Protocol, "https"), Empty: false}
	}
	return OriginFacts{Empty: true}
}

// PkgInfo assembles the common package block: target version from the
// parsed .SRCINFO, freshness metadata from the AUR, previous version from
// the installed record.
func PkgInfo(target *srcinfo.Info, prevVersion string, meta aur.Package) Pkg {
	p := Pkg{
		Name:        target.Base,
		Version:     target.Version(),
		PrevVersion: prevVersion,
	}
	if meta.Name != "" {
		if meta.Description != nil {
			p.Description = *meta.Description
		}
		if meta.URL != nil {
			p.URL = *meta.URL
		}
		if meta.Maintainer != nil {
			p.Maintainer = *meta.Maintainer
		}
		p.Votes = meta.Votes
		_, p.OutOfDate = meta.OutOfDateUnix()
	}
	return p
}
