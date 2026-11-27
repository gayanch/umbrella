package hook

import (
	"strings"
	"testing"
)

func TestParseReportValid(t *testing.T) {
	r, err := ParseReport(`{"verdict":"warn","risk":"medium","summary":"s","findings":[{"severity":"high","title":"t","detail":"d","evidence":"e","recommendation":"r"}],"notes":["n"]}`)
	if err != nil {
		t.Fatalf("ParseReport: %v", err)
	}
	if r.Verdict != "warn" || r.Risk != "medium" || len(r.Findings) != 1 || len(r.Notes) != 1 {
		t.Errorf("report = %+v", r)
	}
}

func TestParseReportEmptyFindingsOK(t *testing.T) {
	// findings is "required, may be empty"; absent ≡ empty
	r, err := ParseReport(`{"verdict":"pass","risk":"none","summary":"clean"}`)
	if err != nil {
		t.Fatalf("ParseReport: %v", err)
	}
	if len(r.Findings) != 0 {
		t.Errorf("findings = %v", r.Findings)
	}
}

func TestParseReportUnknownFieldsIgnored(t *testing.T) {
	_, err := ParseReport(`{"verdict":"pass","risk":"low","summary":"s","surprise":true,"findings":[{"severity":"info","title":"t","detail":"d","extra":1}]}`)
	if err != nil {
		t.Errorf("ParseReport rejected unknown fields: %v", err)
	}
}

func TestParseReportFenceWrapped(t *testing.T) {
	for _, content := range []string{
		"```json\n{\"verdict\":\"pass\",\"risk\":\"low\",\"summary\":\"s\"}\n```",
		"```\n{\"verdict\":\"pass\",\"risk\":\"low\",\"summary\":\"s\"}\n```",
		"Here is my report: {\"verdict\":\"pass\",\"risk\":\"low\",\"summary\":\"s\"} hope it helps",
	} {
		if _, err := ParseReport(content); err != nil {
			t.Errorf("ParseReport(%q) = %v", content, err)
		}
	}
}

func TestParseReportInvalid(t *testing.T) {
	tests := map[string]string{
		"not json":          "hello world",
		"empty":             "",
		"missing verdict":   `{"risk":"low","summary":"s"}`,
		"missing risk":      `{"verdict":"pass","summary":"s"}`,
		"missing summary":   `{"verdict":"pass","risk":"low"}`,
		"empty summary":     `{"verdict":"pass","risk":"low","summary":"  "}`,
		"bad verdict":       `{"verdict":"maybe","risk":"low","summary":"s"}`,
		"bad risk":          `{"verdict":"pass","risk":"catastrophic","summary":"s"}`,
		"bad severity":      `{"verdict":"pass","risk":"low","summary":"s","findings":[{"severity":"urgent","title":"t","detail":"d"}]}`,
		"finding no title":  `{"verdict":"pass","risk":"low","summary":"s","findings":[{"severity":"low","detail":"d"}]}`,
		"finding no detail": `{"verdict":"pass","risk":"low","summary":"s","findings":[{"severity":"low","title":"t"}]}`,
		"empty object":      `{}`,
	}
	for name, content := range tests {
		if _, err := ParseReport(content); err == nil {
			t.Errorf("%s: ParseReport succeeded, want invalid", name)
		}
	}
}

func TestParseReportErrorMentionsField(t *testing.T) {
	_, err := ParseReport(`{"verdict":"whatever","risk":"low","summary":"s"}`)
	if err == nil || !strings.Contains(err.Error(), "verdict") {
		t.Errorf("err = %v, want verdict mentioned", err)
	}
}
