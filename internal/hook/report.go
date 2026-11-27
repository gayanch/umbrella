package hook

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Report is the validated verdict schema from docs/hooks.md. It is the
// single gating signal: severity and risk are for humans.
type Report struct {
	Verdict  string    `json:"verdict"`
	Risk     string    `json:"risk"`
	Summary  string    `json:"summary"`
	Findings []Finding `json:"findings"`
	Notes    []string  `json:"notes"`
}

// Finding is one item of the report.
type Finding struct {
	Severity       string `json:"severity"`
	Title          string `json:"title"`
	Detail         string `json:"detail"`
	Evidence       string `json:"evidence,omitempty"`
	Recommendation string `json:"recommendation,omitempty"`
}

var (
	validVerdicts   = map[string]bool{"pass": true, "warn": true, "block": true}
	validRisks      = map[string]bool{"none": true, "low": true, "medium": true, "high": true, "critical": true}
	validSeverities = map[string]bool{"info": true, "low": true, "medium": true, "high": true, "critical": true}
)

// ParseReport parses and validates a model response's content into a
// Report. Missing required fields and unknown enum values make the report
// invalid (hook error, fail closed); unknown *fields* are ignored.
//
// The parse is deliberately tolerant of format noise — one wrapping code
// fence or surrounding prose — because the schema validation below is
// where safety lives, and strict text parsing would turn a correct
// verdict into an analysis outage.
func ParseReport(content string) (Report, error) {
	s := strings.TrimSpace(content)
	if strings.HasPrefix(s, "```") {
		if nl := strings.IndexByte(s, '\n'); nl >= 0 {
			s = s[nl+1:]
		} else {
			s = strings.TrimPrefix(s, "```")
		}
		if idx := strings.LastIndex(s, "```"); idx >= 0 {
			s = s[:idx]
		}
		s = strings.TrimSpace(s)
	}

	var r Report
	if err := json.Unmarshal([]byte(s), &r); err != nil {
		// tolerate prose around the JSON object
		if i := strings.IndexByte(s, '{'); i >= 0 {
			if j := strings.LastIndexByte(s, '}'); j > i {
				var inner Report
				if err2 := json.Unmarshal([]byte(s[i:j+1]), &inner); err2 == nil {
					return validate(inner)
				}
			}
		}
		return Report{}, fmt.Errorf("hook: report is not valid JSON: %w", err)
	}
	return validate(r)
}

// validate enforces the schema: enums and required fields.
func validate(r Report) (Report, error) {
	if !validVerdicts[r.Verdict] {
		return Report{}, fmt.Errorf("hook: report verdict %q invalid (want pass, warn or block)", r.Verdict)
	}
	if !validRisks[r.Risk] {
		return Report{}, fmt.Errorf("hook: report risk %q invalid (want none, low, medium, high or critical)", r.Risk)
	}
	if strings.TrimSpace(r.Summary) == "" {
		return Report{}, errors.New("hook: report summary is required")
	}
	for i, f := range r.Findings {
		if !validSeverities[f.Severity] {
			return Report{}, fmt.Errorf("hook: finding %d severity %q invalid (want info, low, medium, high or critical)", i, f.Severity)
		}
		if f.Title == "" || f.Detail == "" {
			return Report{}, fmt.Errorf("hook: finding %d needs title and detail", i)
		}
	}
	return r, nil
}
