package srcinfo

import (
	"reflect"
	"strings"
	"testing"
)

func mustParse(t *testing.T, data string) *Info {
	t.Helper()
	info, err := Parse([]byte(data))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return info
}

func parseTestdata(t *testing.T) *Info {
	t.Helper()
	info, err := ParseFile("testdata/valid.SRCINFO")
	if err != nil {
		t.Fatalf("ParseFile: %v", err)
	}
	return info
}

func TestParseFileStructure(t *testing.T) {
	info := parseTestdata(t)

	if info.Base != "app" {
		t.Errorf("Base = %q, want app", info.Base)
	}
	if got := info.Version(); got != "1:2.1.0-3" {
		t.Errorf("Version = %q, want 1:2.1.0-3", got)
	}
	if len(info.Packages()) != 2 {
		t.Fatalf("got %d packages, want 2", len(info.Packages()))
	}
	if p := info.Package("app-extra"); p == nil {
		t.Error("Package(app-extra) = nil")
	} else if got := p.Provides("x86_64"); !reflect.DeepEqual(got, []string{"app-plugin"}) {
		t.Errorf("app-extra provides = %v, want [app-plugin]", got)
	}
	if info.Package("nope") != nil {
		t.Error("Package(nope) = non-nil")
	}
}

func TestVersionWithoutEpoch(t *testing.T) {
	info := mustParse(t, "pkgbase = a\npkgver = 1.0\npkgrel = 1\npkgname = a\n")
	if got := info.Version(); got != "1.0-1" {
		t.Errorf("Version = %q, want 1.0-1", got)
	}
}

func TestVersionEpochZeroNotPrefixed(t *testing.T) {
	info := mustParse(t, "pkgbase = a\npkgver = 1.0\npkgrel = 1\nepoch = 0\npkgname = a\n")
	if got := info.Version(); got != "1.0-1" {
		t.Errorf("Version = %q, want 1.0-1", got)
	}
}

func TestDependsMergeArchSpecific(t *testing.T) {
	info := parseTestdata(t)
	p := info.Package("app")

	got := p.Depends("depends", "x86_64")
	want := []string{"glibc", "openssl"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("depends(x86_64) = %v, want %v", got, want)
	}

	got = info.BasePackage().Depends("makedepends", "x86_64")
	want = []string{"cmake", "go", "ninja"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("makedepends(x86_64) = %v, want %v", got, want)
	}

	got = p.Depends("checkdepends", "x86_64")
	if got != nil {
		t.Errorf("checkdepends = %v, want nil", got)
	}
}

func TestOptDependsKeepDescriptions(t *testing.T) {
	p := parseTestdata(t).Package("app")
	got := p.OptDepends("x86_64")
	want := []string{"ffmpeg: for video thumbnails", "yt-dlp: for downloading"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("optdepends = %v, want %v", got, want)
	}
}

func TestSourcesAlignment(t *testing.T) {
	p := parseTestdata(t).BasePackage()
	sources := p.Sources("x86_64")
	if len(sources) != 3 {
		t.Fatalf("got %d sources, want 3", len(sources))
	}

	// global sha256sums align with the three global sources, in order
	first := sources[0]
	if first.Location != "https://example.org/dist/app-2.1.0.tar.gz" {
		t.Errorf("Location = %q", first.Location)
	}
	if first.Protocol != "https" {
		t.Errorf("Protocol = %q, want https", first.Protocol)
	}
	if first.Filename != "app-2.1.0.tar.gz" {
		t.Errorf("Filename = %q", first.Filename)
	}
	if first.Skipped() || !first.Checksummed() {
		t.Error("first source should be checksummed, not skipped")
	}

	// git source: scheme is kept whole, filename from path, checksum SKIP
	git := sources[1]
	if git.Protocol != "git+https" {
		t.Errorf("git Protocol = %q, want git+https", git.Protocol)
	}
	if git.Filename != "extra" {
		t.Errorf("git Filename = %q, want extra", git.Filename)
	}
	if !git.Skipped() || git.Checksummed() {
		t.Error("git source should be SKIP-only")
	}

	// local file
	local := sources[2]
	if local.Protocol != "local" || local.Filename != "example.desktop" {
		t.Errorf("local source = %+v", local)
	}

	// checksums carry their algorithm prefix and align by index
	for i, want := range []string{
		"sha256:4a3b0f2c9d1e8f7a6b5c4d3e2f1a0b9c8d7e6f5a4b3c2d1e0f9a8b7c6d5e4f3a",
		"sha256:SKIP",
		"sha256:1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90a",
	} {
		if got := sources[i].Checksums; len(got) != 1 || got[0] != want {
			t.Errorf("source %d checksums = %v, want [%s]", i, got, want)
		}
	}
}

func TestSourcesExplicitFilenamePrefix(t *testing.T) {
	info := mustParse(t, `pkgbase = a
pkgver = 1
pkgrel = 1
source = renamed.tar.gz::https://example.org/dist/v1/servicename.tar.xz
pkgname = a
`)
	s := info.BasePackage().Sources("x86_64")
	if len(s) != 1 || s[0].Filename != "renamed.tar.gz" {
		t.Fatalf("sources = %+v", s)
	}
	if s[0].Location != "https://example.org/dist/v1/servicename.tar.xz" {
		t.Errorf("Location = %q", s[0].Location)
	}
}

func TestSourcesNoChecksums(t *testing.T) {
	info := mustParse(t, `pkgbase = a
pkgver = 1
pkgrel = 1
source = https://example.org/a.tgz
pkgname = a
`)
	s := info.BasePackage().Sources("x86_64")
	if len(s) != 1 || s[0].Checksums != nil {
		t.Errorf("sources = %+v, want no checksums", s)
	}
}

func TestUnknownKeysPreserved(t *testing.T) {
	info := mustParse(t, `pkgbase = a
pkgver = 1
pkgrel = 1
futurekey = whatever
pkgname = a
`)
	if got := info.BasePackage().Strings("futurekey"); !reflect.DeepEqual(got, []string{"whatever"}) {
		t.Errorf("futurekey = %v, want [whatever]", got)
	}
}

func TestErrors(t *testing.T) {
	tests := map[string]string{
		"empty":            "\n \n",
		"no pkgbase":       "pkgname = a\n",
		"no pkgver":        "pkgbase = a\npkgrel = 1\npkgname = a\n",
		"no pkgrel":        "pkgbase = a\npkgver = 1\npkgname = a\n",
		"pkgname first":    "pkgname = a\npkgver = 1\n",
		"malformed line":   "pkgbase = a\npkgver = 1\npkgrel = 1\ngarbage\npkgname = a\n",
		"duplicate base":   "pkgbase = a\npkgbase = a\npkgver = 1\npkgrel = 1\npkgname = a\n",
		"duplicate name":   "pkgbase = a\npkgver = 1\npkgrel = 1\npkgname = a\npkgname = a\n",
		"pkgver in subpkg": "pkgbase = a\npkgver = 1\npkgrel = 1\npkgname = a\npkgver = 2\n",
	}
	for name, data := range tests {
		if _, err := Parse([]byte(data)); err == nil {
			t.Errorf("%s: Parse succeeded, want error", name)
		}
	}
}

func TestErrorMentionsLine(t *testing.T) {
	_, err := Parse([]byte("pkgbase = a\npkgver = 1\npkgrel = 1\nbad line\n"))
	if err == nil || !strings.Contains(err.Error(), "line 4") {
		t.Errorf("error = %v, want line 4 mentioned", err)
	}
}

func TestPackageInheritsBaseFields(t *testing.T) {
	// sub-package blocks do not repeat pkgdesc; readers go through the base
	info := parseTestdata(t)
	if got := info.Package("app-extra").Pkgdesc(); got != "" {
		t.Errorf("sub-package pkgdesc = %q, want empty (base-only)", got)
	}
	if got := info.BasePackage().URL(); got != "https://example.org/app" {
		t.Errorf("base URL = %q", got)
	}
}
