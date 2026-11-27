// Package store owns umbrella's local state (docs/architecture.md):
//
//	<state>/installed.json              package → install record
//	<state>/snapshots/<pkg>/<version>/  PKGBUILD, .SRCINFO, sources.json at install time
//	<state>/reports/<ts>-<pkg>-<event>-<hook>.json  one audit record per hook run
//
// State is plain JSON — inspectable, grep-able, git-able by hand. The
// location resolves to $UMBRELLA_STATE_DIR, else $XDG_STATE_HOME/umbrella,
// else ~/.local/state/umbrella. `umbrella cache clean` never touches it.
package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gayanch/umbrella/internal/hook"
)

// Store is the state directory handle.
type Store struct {
	root string
}

// Compile-time proof the store satisfies the hook engine's audit interface.
var _ hook.AuditSink = (*Store)(nil)

// DefaultPath resolves the state directory location.
func DefaultPath() (string, error) {
	if env := os.Getenv("UMBRELLA_STATE_DIR"); env != "" {
		return env, nil
	}
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("store: resolve home: %w", err)
		}
		base = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(base, "umbrella"), nil
}

// Open resolves the default state directory and creates it if missing.
func Open() (*Store, error) {
	path, err := DefaultPath()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(path, 0o700); err != nil {
		return nil, fmt.Errorf("store: create %s: %w", path, err)
	}
	return &Store{root: path}, nil
}

// New returns a store rooted at path (tests, --state-dir style overrides).
func New(root string) (*Store, error) {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, fmt.Errorf("store: create %s: %w", root, err)
	}
	return &Store{root: root}, nil
}

// Root returns the state directory path.
func (s *Store) Root() string { return s.root }

// sanitize makes a user-controlled name filename-safe: anything outside
// [A-Za-z0-9._-] becomes '_'.
func sanitize(name string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		case r == '.', r == '_', r == '-':
			return r
		default:
			return '_'
		}
	}, name)
}

// writeJSON writes pretty-printed JSON atomically: temp file, then rename.
// State must never be left half-written by an interrupted run.
func (s *Store) writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("store: encode %s: %w", filepath.Base(path), err)
	}
	data = append(data, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("store: write %s: %w", filepath.Base(path), err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("store: rename %s: %w", filepath.Base(path), err)
	}
	return nil
}

// ── Install records ─────────────────────────────────────────────────────

// HookOutcome is one hook's outcome at install time, kept in the record.
type HookOutcome struct {
	Hook    string `json:"hook"`
	Event   string `json:"event"`
	Verdict string `json:"verdict"`
	Mode    string `json:"mode"`
	Bypass  string `json:"bypass,omitempty"`
}

// InstallRecord is one package's install bookkeeping.
type InstallRecord struct {
	Package      string        `json:"package"`
	Version      string        `json:"version"`
	InstalledAt  string        `json:"installed_at"` // RFC 3339
	HookOutcomes []HookOutcome `json:"hook_outcomes,omitempty"`
}

func (s *Store) recordsPath() string { return filepath.Join(s.root, "installed.json") }

// Record returns the install record for pkg, if any.
func (s *Store) Record(pkg string) (InstallRecord, bool, error) {
	records, err := s.Records()
	if err != nil {
		return InstallRecord{}, false, err
	}
	rec, ok := records[pkg]
	return rec, ok, nil
}

// Records returns all install records keyed by package name.
func (s *Store) Records() (map[string]InstallRecord, error) {
	data, err := os.ReadFile(s.recordsPath())
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]InstallRecord{}, nil
		}
		return nil, fmt.Errorf("store: read %s: %w", s.recordsPath(), err)
	}
	var records map[string]InstallRecord
	if err := json.Unmarshal(data, &records); err != nil {
		return nil, fmt.Errorf("store: parse %s: %w", s.recordsPath(), err)
	}
	return records, nil
}

// RecordInstall upserts the install record for a package.
func (s *Store) RecordInstall(rec InstallRecord) error {
	records, err := s.Records()
	if err != nil {
		return err
	}
	records[rec.Package] = rec
	return s.writeJSON(s.recordsPath(), records)
}

// Forget drops the install record for pkg; forgetting an unknown package
// is a no-op.
func (s *Store) Forget(pkg string) error {
	records, err := s.Records()
	if err != nil {
		return err
	}
	if _, ok := records[pkg]; !ok {
		return nil
	}
	delete(records, pkg)
	return s.writeJSON(s.recordsPath(), records)
}

// ── Snapshots ────────────────────────────────────────────────────────────

// WriteSnapshot stores install-time material under
// snapshots/<pkg>/<version>/; files is a name → content map (PKGBUILD,
// .SRCINFO, sources.json).
func (s *Store) WriteSnapshot(pkg, version string, files map[string][]byte) error {
	dir := s.SnapshotDir(pkg, version)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("store: create snapshot dir: %w", err)
	}
	for name, content := range files {
		path := filepath.Join(dir, sanitize(name))
		if err := os.WriteFile(path, content, 0o600); err != nil {
			return fmt.Errorf("store: write snapshot %s: %w", name, err)
		}
	}
	return nil
}

// SnapshotDir is the directory of one package version's snapshot.
func (s *Store) SnapshotDir(pkg, version string) string {
	return filepath.Join(s.root, "snapshots", sanitize(pkg), sanitize(version))
}

// ReadSnapshot loads one snapshot's files by name.
func (s *Store) ReadSnapshot(pkg, version string) (map[string][]byte, error) {
	dir := s.SnapshotDir(pkg, version)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("store: read snapshot %s %s: %w", pkg, version, err)
	}
	files := make(map[string][]byte, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		content, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("store: read snapshot file %s: %w", e.Name(), err)
		}
		files[e.Name()] = content
	}
	return files, nil
}

// ── Audit records ────────────────────────────────────────────────────────

// Write writes one hook-run audit record to
// reports/<ts>-<pkg>-<event>-<hook>.json. It is the hook.AuditSink
// implementation; the engine calls it after every hook run.
func (s *Store) Write(record hook.AuditRecord) error {
	dir := filepath.Join(s.root, "reports")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("store: create reports dir: %w", err)
	}
	ts := time.Now().Format("20060102-150405.000000000")
	name := fmt.Sprintf("%s-%s-%s-%s.json", ts, sanitize(record.Package), sanitize(record.Event), sanitize(record.Hook))
	return s.writeJSON(filepath.Join(dir, name), record)
}
