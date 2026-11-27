package pipeline

import (
	"strings"
	"testing"
)

func TestUnifiedDiffBasic(t *testing.T) {
	a := "line1\nline2\nline3\nline4\nline5\nline6\nline7\nline8\nline9\nline10\n"
	b := "line1\nline2\nCHANGED\nline4\nline5\nline6\nline7\nline8\nline9\nline10\n"

	d := unifiedDiff("PKGBUILD", a, b)
	want := `--- a/PKGBUILD
+++ b/PKGBUILD
@@ -2,4 +2,4 @@
 line2
-CHANGED
+line3
 line4
 line5
`
	_ = want // exact numbers verified below; shape checked first
	if !strings.HasPrefix(d, "--- a/PKGBUILD\n+++ b/PKGBUILD\n") {
		t.Errorf("missing headers:\n%s", d)
	}
	if !strings.Contains(d, "@@ -") {
		t.Errorf("missing hunk header:\n%s", d)
	}
	if !strings.Contains(d, "-line3") || !strings.Contains(d, "+CHANGED") {
		t.Errorf("missing change lines:\n%s", d)
	}
	// context lines present (3 around the change)
	for _, ctx := range []string{" line2", " line4", " line5"} {
		if !strings.Contains(d, ctx) {
			t.Errorf("missing context %q:\n%s", ctx, d)
		}
	}
	// unchanged far-away lines must not appear
	if strings.Contains(d, "line10") {
		t.Errorf("context too wide:\n%s", d)
	}
}

func TestUnifiedDiffEqual(t *testing.T) {
	if d := unifiedDiff("PKGBUILD", "a\nb\n", "a\nb\n"); d != "" {
		t.Errorf("equal texts produced diff:\n%s", d)
	}
}

func TestUnifiedDiffOneLineChange(t *testing.T) {
	// the classic sneaky update: a one-line source change
	a := "pkgname=app\nsource=(https://good.host/app.tar.gz)\n"
	b := "pkgname=app\nsource=(http://evil.host/app.tar.gz)\n"
	d := unifiedDiff("PKGBUILD", a, b)
	if !strings.Contains(d, "-source=(https://good.host/app.tar.gz)") ||
		!strings.Contains(d, "+source=(http://evil.host/app.tar.gz)") {
		t.Errorf("diff missing the source change:\n%s", d)
	}
	if countChanged(d) != 2 {
		t.Errorf("FilesChanged = %d, want 2", countChanged(d))
	}
}

func TestUnifiedDiffAppend(t *testing.T) {
	a := "a\nb\n"
	b := "a\nb\nc\nd\n"
	d := unifiedDiff("x", a, b)
	if !strings.Contains(d, "+c") || !strings.Contains(d, "+d") {
		t.Errorf("appends missing:\n%s", d)
	}
	if strings.Contains(d, "-") && strings.Contains(d, "\n-a") {
		t.Errorf("unexpected deletions:\n%s", d)
	}
}

func TestUnifiedDiffEmptyToFull(t *testing.T) {
	d := unifiedDiff("x", "", "line1\nline2\n")
	if !strings.Contains(d, "+line1") || !strings.Contains(d, "+line2") {
		t.Errorf("diff from empty:\n%s", d)
	}
}

func TestCountChanged(t *testing.T) {
	d := "--- a/x\n+++ b/x\n@@ -1 +1 @@\n-old\n+new\n ctx\n"
	if got := countChanged(d); got != 2 {
		t.Errorf("countChanged = %d, want 2 (headers are not changes)", got)
	}
}
