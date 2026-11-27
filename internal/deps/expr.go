// Package deps splits AUR package dependencies into repository vs AUR
// targets and computes a dependency-first install order for the AUR part
// (docs/architecture.md: internal/deps, pipeline step 4).
//
// It is deliberately pure with respect to the outside world: the local
// system is queried through the Satisfier interface (backed by `pacman -T`)
// and the AUR through the Lookup interface (backed by the AUR RPC client),
// so planning is unit-testable without pacman or network.
package deps

import "strings"

// SplitDep splits a dependency expression into package name and version
// constraint: "foo>=1.2" → "foo", ">=1.2". A bare name has an empty
// constraint. The operators are the ones makepkg accepts: >, <, >=, <=, =.
func SplitDep(expr string) (name, constraint string) {
	for i := 0; i < len(expr); i++ {
		switch expr[i] {
		case '<', '>', '=':
			return strings.TrimSpace(expr[:i]), expr[i:]
		}
	}
	return expr, ""
}
