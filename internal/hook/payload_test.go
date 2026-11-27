package hook

import (
	"strings"
	"testing"

	"github.com/gayanch/umbrella/internal/aur"
	"github.com/gayanch/umbrella/internal/prompts"
	"github.com/gayanch/umbrella/internal/srcinfo"
)

func TestUserMessageWrapsPayload(t *testing.T) {
	p := payload()
	msg, err := p.UserMessage(20000)
	if err != nil {
		t.Fatalf("UserMessage: %v", err)
	}
	if !strings.Contains(msg, prompts.PayloadBegin) || !strings.Contains(msg, prompts.PayloadEnd) {
		t.Errorf("user message lacks the injection markers:\n%s", msg)
	}
	if strings.Count(msg, prompts.PayloadBegin) != 1 {
		t.Error("user message should contain exactly one begin marker")
	}
	if !strings.Contains(msg, `"pkgbuild": "build() { make; }"`) {
		t.Errorf("user message lacks the raw material:\n%s", msg)
	}
	// marker fields are excluded from the serialized payload
	if strings.Contains(msg, `"payload_begin"`) {
		t.Error("marker fields must not appear inside the serialized payload")
	}
}

func TestUserMessageTruncation(t *testing.T) {
	p := payload()
	p.PKGBUILD = strings.Repeat("a", 100)
	msg, err := p.UserMessage(10)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg, "[[truncated 90 chars]]") {
		t.Errorf("missing exact truncation marker in:\n%s", msg)
	}
	if strings.Contains(msg, strings.Repeat("a", 100)) {
		t.Error("untruncated field present")
	}
}

func TestUserMessageNoTruncationUnderLimit(t *testing.T) {
	p := payload()
	msg, err := p.UserMessage(1000)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(msg, "[[truncated") {
		t.Errorf("unexpected truncation marker:\n%s", msg)
	}
}

func TestTruncationHitsArraysAndMaps(t *testing.T) {
	p := payload()
	p.Sources = []SourceRef{{Location: strings.Repeat("u", 100), Protocol: "https"}}
	p.InstallScripts = map[string]string{"app.install": strings.Repeat("s", 100)}
	msg, err := p.UserMessage(10)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(msg, "[[truncated 90 chars]]") != 2 {
		t.Errorf("expected both long fields truncated in:\n%s", msg)
	}
}

func TestRefsFromSrcinfo(t *testing.T) {
	info, err := srcinfo.Parse([]byte(`pkgbase = a
pkgver = 1
pkgrel = 1
source = https://example.org/app.tar.gz
source = git+https://github.com/x/y.git#tag=v1
source = local-file.txt
sha256sums = abc
sha256sums = SKIP
sha256sums = def
`))
	if err != nil {
		t.Fatal(err)
	}
	refs := RefsFrom(info.BasePackage().Sources("x86_64"))
	if len(refs) != 3 {
		t.Fatalf("refs = %+v", refs)
	}
	if refs[0].Protocol != "https" || refs[0].Skipped {
		t.Errorf("refs[0] = %+v", refs[0])
	}
	if !refs[1].Skipped {
		t.Error("SKIP checksum not propagated")
	}
	if refs[2].Protocol != "local" {
		t.Errorf("refs[2].Protocol = %q", refs[2].Protocol)
	}
}

func TestOriginOf(t *testing.T) {
	tests := []struct {
		name  string
		refs  []SourceRef
		host  string
		https bool
		empty bool
	}{
		{"https", []SourceRef{{Location: "https://example.org/a", Protocol: "https"}}, "example.org", true, false},
		{"http", []SourceRef{{Location: "http://example.org/a", Protocol: "http"}}, "example.org", false, false},
		{"git+https", []SourceRef{{Location: "https://github.com/x/y", Protocol: "git+https"}}, "github.com", true, false},
		{"git insecure", []SourceRef{{Location: "git://host/x", Protocol: "git"}}, "host", false, false},
		{"local only", []SourceRef{{Location: "f.txt", Protocol: "local"}}, "", false, true},
		{"skips locals", []SourceRef{
			{Location: "f.txt", Protocol: "local"},
			{Location: "https://real.host/a", Protocol: "https"},
		}, "real.host", true, false},
	}
	for _, tc := range tests {
		o := OriginOf(tc.refs)
		if o.Host != tc.host || o.HTTPS != tc.https || o.Empty != tc.empty {
			t.Errorf("%s: origin = %+v, want host %q https %v empty %v", tc.name, o, tc.host, tc.https, tc.empty)
		}
	}
}

func TestPkgInfo(t *testing.T) {
	info, err := srcinfo.Parse([]byte(`pkgbase = app
pkgver = 2.0
pkgrel = 1
epoch = 1
pkgname = app
`))
	if err != nil {
		t.Fatal(err)
	}
	desc := "desc"
	url := "https://app.example"
	maint := "someone"
	ood := int64(1700000000)
	meta := aur.Package{Name: "app", Description: &desc, URL: &url, Maintainer: &maint, Votes: 42, OutOfDate: &ood}

	pkg := PkgInfo(info, "1.0-1", meta)
	if pkg.Name != "app" || pkg.Version != "1:2.0-1" || pkg.PrevVersion != "1.0-1" {
		t.Errorf("pkg = %+v", pkg)
	}
	if pkg.Description != "desc" || pkg.URL != url || pkg.Maintainer != "someone" || pkg.Votes != 42 || !pkg.OutOfDate {
		t.Errorf("AUR metadata not mapped: %+v", pkg)
	}

	// orphan + fresh: empty maintainer, no out-of-date flag
	meta.Maintainer = nil
	meta.OutOfDate = nil
	pkg = PkgInfo(info, "", meta)
	if pkg.Maintainer != "" || pkg.OutOfDate {
		t.Errorf("nil fields must map to zero values: %+v", pkg)
	}
	if pkg.PrevVersion != "" {
		t.Error("first install has no previous version")
	}
}

func TestPayloadJSONIsStable(t *testing.T) {
	// The payload shape is a user-facing contract (additive only). Lock the
	// serialized key set so accidental renames are caught.
	p := payload()
	msg, err := p.UserMessage(1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"operation"`, `"pkg"`, `"hook"`, `"time"`, `"pkgbuild"`} {
		if !strings.Contains(msg, key) {
			t.Errorf("payload JSON missing key %s:\n%s", key, msg)
		}
	}
}
