package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gayanch/umbrella/internal/hook"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := New(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s
}

func TestRecordInstallRoundtrip(t *testing.T) {
	s := newStore(t)

	if _, ok, err := s.Record("app"); err != nil || ok {
		t.Fatalf("Record on empty store = %v, %v; want not-found", ok, err)
	}

	rec := InstallRecord{
		Package:     "app",
		Version:     "1:2.0-1",
		InstalledAt: "2026-11-27T09:00:00Z",
		HookOutcomes: []HookOutcome{
			{Hook: "review", Event: "pkgbuild", Verdict: "pass", Mode: "gate"},
		},
	}
	if err := s.RecordInstall(rec); err != nil {
		t.Fatalf("RecordInstall: %v", err)
	}
	got, ok, err := s.Record("app")
	if err != nil || !ok {
		t.Fatalf("Record = %v, %v", ok, err)
	}
	if got.Version != "1:2.0-1" || len(got.HookOutcomes) != 1 || got.HookOutcomes[0].Verdict != "pass" {
		t.Errorf("record = %+v", got)
	}
}

func TestRecordInstallUpsert(t *testing.T) {
	s := newStore(t)
	if err := s.RecordInstall(InstallRecord{Package: "app", Version: "1.0-1", InstalledAt: "t1"}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordInstall(InstallRecord{Package: "app", Version: "2.0-1", InstalledAt: "t2"}); err != nil {
		t.Fatal(err)
	}
	rec, _, _ := s.Record("app")
	if rec.Version != "2.0-1" {
		t.Errorf("upsert did not replace: %+v", rec)
	}
	records, _ := s.Records()
	if len(records) != 1 {
		t.Errorf("records = %d, want 1", len(records))
	}
}

func TestForget(t *testing.T) {
	s := newStore(t)
	if err := s.Forget("ghost"); err != nil {
		t.Fatalf("Forget unknown: %v (want no-op)", err)
	}
	if err := s.RecordInstall(InstallRecord{Package: "app", Version: "1.0-1", InstalledAt: "t"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Forget("app"); err != nil {
		t.Fatalf("Forget: %v", err)
	}
	if _, ok, _ := s.Record("app"); ok {
		t.Error("record survived Forget")
	}
}

func TestRecordsMissingFileIsEmpty(t *testing.T) {
	s := newStore(t)
	records, err := s.Records()
	if err != nil {
		t.Fatalf("Records: %v", err)
	}
	if len(records) != 0 {
		t.Errorf("records = %v, want empty", records)
	}
}

func TestCorruptInstalledJSON(t *testing.T) {
	s := newStore(t)
	if err := os.WriteFile(filepath.Join(s.Root(), "installed.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Records(); err == nil {
		t.Fatal("Records succeeded on corrupt file")
	}
}

func TestInstalledJSONIsReadable(t *testing.T) {
	// docs/architecture.md: plain JSON, inspectable, grep-able.
	s := newStore(t)
	if err := s.RecordInstall(InstallRecord{Package: "app", Version: "1.0-1", InstalledAt: "2026-11-27T09:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(s.Root(), "installed.json"))
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("not plain JSON: %v", err)
	}
	if !strings.Contains(string(data), "\n  ") {
		t.Error("expected pretty-printed (indented) JSON")
	}
}

func TestSnapshotRoundtrip(t *testing.T) {
	s := newStore(t)
	files := map[string][]byte{
		"PKGBUILD":     []byte("pkgname=app\n"),
		".SRCINFO":     []byte("pkgbase = app\n"),
		"sources.json": []byte(`{"sources":[]}`),
	}
	if err := s.WriteSnapshot("app", "1.0-1", files); err != nil {
		t.Fatalf("WriteSnapshot: %v", err)
	}
	got, err := s.ReadSnapshot("app", "1.0-1")
	if err != nil {
		t.Fatalf("ReadSnapshot: %v", err)
	}
	for name, content := range files {
		if string(got[name]) != string(content) {
			t.Errorf("snapshot %s = %q, want %q", name, got[name], content)
		}
	}
}

func TestSnapshotSanitizesNames(t *testing.T) {
	s := newStore(t)
	evil := map[string][]byte{"../../escape": []byte("x")}
	if err := s.WriteSnapshot("../pkg", "1.0/2", evil); err != nil {
		t.Fatalf("WriteSnapshot: %v", err)
	}
	// nothing escaped the snapshots tree: no path segment may be ".."
	root := filepath.Join(s.Root(), "snapshots")
	var found []string
	filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			found = append(found, strings.TrimPrefix(path, s.Root()+"/"))
		}
		return nil
	})
	if len(found) != 1 {
		t.Fatalf("found %v, want exactly one file", found)
	}
	for _, segment := range strings.Split(found[0], string(filepath.Separator)) {
		if segment == ".." {
			t.Errorf("path traversal survived sanitization: %v", found)
		}
	}
	if _, err := s.ReadSnapshot("../pkg", "1.0/2"); err != nil {
		t.Errorf("ReadSnapshot of sanitized names failed: %v", err)
	}
}

func TestWriteAuditRecord(t *testing.T) {
	s := newStore(t)
	rec := hook.AuditRecord{
		Time:         "2026-11-27T09:00:00Z",
		Operation:    "install",
		Event:        "pkgbuild",
		Package:      "app/pkg?weird", // sanitization exercise
		Version:      "1.0-1",
		Hook:         "review/..x",
		Mode:         "gate",
		Verdict:      "block",
		PromptSHA256: "abc",
	}
	if err := s.Write(rec); err != nil {
		t.Fatalf("Write: %v", err)
	}
	dir := filepath.Join(s.Root(), "reports")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("reports = %d, want 1", len(entries))
	}
	name := entries[0].Name()
	if !strings.HasSuffix(name, "-app_pkg_weird-pkgbuild-review_..x.json") {
		t.Errorf("filename = %q, want sanitized ts-pkg-event-hook.json", name)
	}
	data, _ := os.ReadFile(filepath.Join(dir, name))
	var got hook.AuditRecord
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("audit file not valid JSON: %v", err)
	}
	if got.Verdict != "block" || got.PromptSHA256 != "abc" {
		t.Errorf("audit content = %+v", got)
	}
}

func TestWriteAuditUniqueFilenames(t *testing.T) {
	// two runs within the same second must not overwrite each other
	s := newStore(t)
	rec := hook.AuditRecord{Event: "pkgbuild", Package: "app", Hook: "review"}
	if err := s.Write(rec); err != nil {
		t.Fatal(err)
	}
	if err := s.Write(rec); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(filepath.Join(s.Root(), "reports"))
	if len(entries) != 2 {
		t.Errorf("reports = %d, want 2 (fractional-second timestamps)", len(entries))
	}
}

func TestDefaultPathOverrides(t *testing.T) {
	t.Setenv("UMBRELLA_STATE_DIR", "/explicit/state")
	p, err := DefaultPath()
	if err != nil || p != "/explicit/state" {
		t.Errorf("DefaultPath = %q, %v; want env override", p, err)
	}

	os.Unsetenv("UMBRELLA_STATE_DIR")
	t.Setenv("XDG_STATE_HOME", "/xdg/state")
	p, _ = DefaultPath()
	if p != "/xdg/state/umbrella" {
		t.Errorf("DefaultPath = %q, want XDG_STATE_HOME/umbrella", p)
	}

	os.Unsetenv("XDG_STATE_HOME")
	p, err = DefaultPath()
	if err != nil {
		t.Fatalf("DefaultPath: %v", err)
	}
	if !strings.HasSuffix(p, filepath.Join(".local", "state", "umbrella")) {
		t.Errorf("DefaultPath = %q, want ~/.local/state/umbrella", p)
	}
}

func TestStoreImplementsAuditSink(t *testing.T) {
	var _ hook.AuditSink = (*Store)(nil)
}
