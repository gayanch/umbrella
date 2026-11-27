// Package srcinfo implements a pure-Go parser for the .SRCINFO format that
// makepkg --printsrcinfo generates (docs/architecture.md: internal/srcinfo).
//
// The format is one pkgbase section followed by one or more pkgname sections;
// every line is `key = value`, array values repeat the key on their own line,
// and arch-specific values use a `_arch` suffix (e.g. `source_x86_64`).
// The parser is strict about structure (fail-closed, see docs/security.md)
// and lenient about unknown keys, which are preserved but not interpreted.
package srcinfo

import (
	"fmt"
	"os"
	"strings"
)

// Info is a parsed .SRCINFO document. The first (pkgbase) section holds the
// global values; each pkgname section describes one split package and only
// its own, non-inherited fields.
type Info struct {
	Base   string // pkgbase
	Pkgver string
	Pkgrel string
	Epoch  string // empty when not set

	base     *Package   // global fields from the pkgbase section
	packages []*Package // pkgname sections, in file order
}

// Package is one package definition. Fields the pkgbase section already
// carries (pkgver, pkgdesc, ...) are not repeated here; use the BasePackage
// to read global values.
type Package struct {
	Name   string // pkgname
	fields map[string][]string
}

// BasePackage returns the pkgbase section, holder of the global fields.
func (i *Info) BasePackage() *Package { return i.base }

// Packages returns the pkgname sections in file order.
func (i *Info) Packages() []*Package { return i.packages }

// Package returns the package with the given pkgname, or nil.
func (i *Info) Package(name string) *Package {
	for _, p := range i.packages {
		if p.Name == name {
			return p
		}
	}
	return nil
}

// Version returns the full version in pacman form: `epoch:pkgver-pkgrel`,
// with the epoch prefix omitted when unset or zero.
func (i *Info) Version() string {
	v := i.Pkgver + "-" + i.Pkgrel
	if i.Epoch != "" && i.Epoch != "0" {
		v = i.Epoch + ":" + v
	}
	return v
}

// Source is one declared source entry with its origin facts and any aligned
// checksums. Checksum values are prefixed with their algorithm, e.g.
// `sha256:abc...`; a value of `SKIP` means no verification is declared.
type Source struct {
	Location  string   // URL (or local path) as declared, without a `name::` prefix
	Filename  string   // local file name makepkg uses for this entry
	Protocol  string   // "https", "git+https", "git", "local", ... — the declared scheme
	Checksums []string // all declared checksums for this entry, in declared order
}

// Skipped reports whether any checksum for this source is declared SKIP,
// i.e. upstream ships no verifiable checksum for it.
func (s Source) Skipped() bool {
	for _, c := range s.Checksums {
		if checksumValue(c) == "SKIP" {
			return true
		}
	}
	return false
}

// Checksummed reports whether at least one real (non-SKIP) checksum exists.
func (s Source) Checksummed() bool {
	for _, c := range s.Checksums {
		if checksumValue(c) != "SKIP" {
			return true
		}
	}
	return false
}

// checksumValue strips the `algo:` prefix from a stored checksum value.
func checksumValue(c string) string {
	if i := strings.IndexByte(c, ':'); i >= 0 {
		return c[i+1:]
	}
	return c
}

// DepKinds lists the build-time dependency kinds umbrella resolves.
var DepKinds = []string{"depends", "makedepends", "checkdepends"}

// Depends returns the dependencies of the given kind, merging the global
// values with the arch-specific ones (global first, arch appended).
// kind is one of DepKinds, without any arch suffix.
func (p *Package) Depends(kind, arch string) []string {
	return merge(p.fields[kind], p.fields[kind+"_"+arch])
}

// Sources returns the declared sources for arch, global entries first,
// with checksum arrays aligned to them. When a checksum array's length does
// not match the source count, that algorithm is not attached (lenient,
// never guessed — alignment must be a fact of the document).
func (p *Package) Sources(arch string) []Source {
	globals := p.fields["source"]
	archSpecific := p.fields["source_"+arch]
	if len(globals)+len(archSpecific) == 0 {
		return nil
	}
	sources := make([]Source, 0, len(globals)+len(archSpecific))
	for _, e := range globals {
		sources = append(sources, newSource(e))
	}
	for _, e := range archSpecific {
		sources = append(sources, newSource(e))
	}

	for _, algo := range checksumAlgos {
		all := merge(p.fields[algo], p.fields[algo+"_"+arch])
		if len(all) != len(sources) {
			continue
		}
		name := strings.TrimSuffix(algo, "sums") // sha256sums → sha256
		for j := range sources {
			sources[j].Checksums = append(sources[j].Checksums, name+":"+all[j])
		}
	}
	return sources
}

// String returns the single value of a scalar key (first occurrence), or "".
func (p *Package) String(key string) string {
	if v := p.fields[key]; len(v) > 0 {
		return v[0]
	}
	return ""
}

// Strings returns the raw declared values of an array key, or nil.
func (p *Package) Strings(key string) []string {
	return p.fields[key]
}

// Pkgdesc, URL and Install read their scalar keys for convenience.
func (p *Package) Pkgdesc() string { return p.String("pkgdesc") }
func (p *Package) URL() string     { return p.String("url") }
func (p *Package) Install() string { return p.String("install") }

// OptDepends returns optional dependencies as declared, including their
// descriptions (`foo: for frobnication`); splitting is the caller's job.
func (p *Package) OptDepends(arch string) []string {
	return merge(p.fields["optdepends"], p.fields["optdepends_"+arch])
}

// License, Provides, Conflicts and Replaces merge global and arch-specific
// values, as tools like makepkg resolve them.
func (p *Package) License(arch string) []string {
	return merge(p.fields["license"], p.fields["license_"+arch])
}
func (p *Package) Provides(arch string) []string {
	return merge(p.fields["provides"], p.fields["provides_"+arch])
}
func (p *Package) Conflicts(arch string) []string {
	return merge(p.fields["conflicts"], p.fields["conflicts_"+arch])
}
func (p *Package) Replaces(arch string) []string {
	return merge(p.fields["replaces"], p.fields["replaces_"+arch])
}

// merge concatenates without modifying the underlying field slices.
func merge(a, b []string) []string {
	if len(a) == 0 {
		return b
	}
	if len(b) == 0 {
		return a
	}
	out := make([]string, 0, len(a)+len(b))
	out = append(out, a...)
	return append(out, b...)
}

// ParseFile parses the .SRCINFO file at path.
func ParseFile(path string) (*Info, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("srcinfo: read %s: %w", path, err)
	}
	info, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("srcinfo: %s: %w", path, err)
	}
	return info, nil
}

// Parse parses .SRCINFO content. It returns an error on structural problems:
// malformed lines, a missing pkgbase/pkgver/pkgrel, or duplicate pkgnames.
func Parse(data []byte) (*Info, error) {
	info := &Info{}
	var current *Package // block currently being filled; nil before pkgbase

	lines := strings.Split(string(data), "\n")
	for n, raw := range lines {
		n++ // 1-based, for error messages
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		eq := strings.Index(line, " = ")
		if eq < 0 {
			if strings.HasSuffix(line, "=") {
				// tolerate a key with no value at all
				continue
			}
			return nil, fmt.Errorf("line %d: malformed (want `key = value`): %q", n, line)
		}
		key, value := strings.TrimSpace(line[:eq]), strings.TrimSpace(line[eq+3:])
		if value == "" {
			continue
		}

		switch key {
		case "pkgbase":
			if info.Base != "" {
				return nil, fmt.Errorf("line %d: duplicate pkgbase", n)
			}
			if current != nil {
				return nil, fmt.Errorf("line %d: pkgbase after pkgname sections", n)
			}
			info.Base = value
			current = &Package{fields: map[string][]string{}}
			info.base = current
		case "pkgname":
			if info.Base == "" {
				return nil, fmt.Errorf("line %d: pkgname before pkgbase", n)
			}
			if info.Package(value) != nil {
				return nil, fmt.Errorf("line %d: duplicate pkgname %q", n, value)
			}
			current = &Package{Name: value, fields: map[string][]string{}}
			info.packages = append(info.packages, current)
		case "pkgver", "pkgrel", "epoch":
			if current != info.base {
				return nil, fmt.Errorf("line %d: %q belongs in the pkgbase section", n, key)
			}
			current.fields[key] = []string{value}
			switch key {
			case "pkgver":
				info.Pkgver = value
			case "pkgrel":
				info.Pkgrel = value
			case "epoch":
				info.Epoch = value
			}
		default:
			if current == nil {
				return nil, fmt.Errorf("line %d: field %q before any section", n, key)
			}
			current.fields[key] = append(current.fields[key], value)
		}
	}

	if info.Base == "" {
		return nil, fmt.Errorf("missing pkgbase")
	}
	if len(info.packages) == 0 {
		// makepkg --printsrcinfo always emits pkgname, but a bare pkgbase
		// section is accepted as a single package named after the base.
		info.packages = []*Package{{Name: info.Base, fields: info.base.fields}}
	}
	if info.Pkgver == "" || info.Pkgrel == "" {
		return nil, fmt.Errorf("missing pkgver/pkgrel in pkgbase section")
	}
	return info, nil
}
