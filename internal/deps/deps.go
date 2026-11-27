package deps

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/gayanch/umbrella/internal/aur"
)

// Satisfier answers whether dependency expressions are already fulfilled by
// the local system (installed packages and their provides, with the version
// constraints applied — pacman -T semantics).
type Satisfier interface {
	// Satisfied returns the subset of exprs NOT fulfilled. It receives full
	// expressions ("foo>=1.2"), never bare names, and must not report an
	// expression as missing just because another one for the same package
	// is fulfilled — pacman -T handles that per expression.
	Satisfied(ctx context.Context, exprs []string) (missing []string, err error)
}

// Lookup resolves package names to AUR metadata; unknown names are absent
// from the returned map. Satisfied by *aur.Client.Lookup.
type Lookup interface {
	Lookup(ctx context.Context, names []string) (map[string]aur.Package, error)
}

// Plan is the result of resolving a set of AUR targets.
type Plan struct {
	// RepoDeps holds the distinct repository dependency expressions that
	// are not yet satisfied, in discovery order — one batched
	// `pacman -S --needed` before any build (pipeline step 4).
	RepoDeps []string

	// AURPackages are the AUR packages to build and install, dependencies
	// before dependents, targets included. Each dependency runs the full
	// install pipeline, hooks included (docs/architecture.md).
	AURPackages []aur.Package
}

// Resolver plans AUR installs: it walks the AUR dependency graph from the
// targets, classifies every unsatisfied dependency as repo (not an AUR
// package) or AUR (recursive build), and emits the AUR subset in
// dependency-first order.
//
// Version constraints are honored for system satisfaction (via Satisfier)
// but never checked against AUR-declared versions: whether a built AUR
// dependency satisfies a constraint is pacman's judgment at install time,
// and mispredicting it here would mean a second-guessing pipeline.
type Resolver struct {
	Lookup Lookup
	Sys    Satisfier
}

// Resolve computes the install plan for targets (AUR package names, no
// constraints). Every target must exist in the AUR — names resolving to
// repository packages are rejected earlier, in pipeline step 1.
func (r *Resolver) Resolve(ctx context.Context, targets []string) (*Plan, error) {
	if len(targets) == 0 {
		return &Plan{}, nil
	}
	byName, err := r.Lookup.Lookup(ctx, targets)
	if err != nil {
		return nil, fmt.Errorf("deps: resolve targets: %w", err)
	}
	var missing []string
	for _, t := range targets {
		if _, ok := byName[t]; !ok {
			missing = append(missing, t)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return nil, fmt.Errorf("deps: target(s) not found in the AUR: %s", strings.Join(missing, ", "))
	}

	plan := &Plan{}
	edges := map[string][]string{} // pkg → names of AUR packages it depends on
	known := map[string]bool{}     // names already classified as AUR
	repoSeen := map[string]bool{}  // base names already added to RepoDeps

	addRepo := func(expr string) {
		name, _ := SplitDep(expr)
		if !repoSeen[name] {
			repoSeen[name] = true
			plan.RepoDeps = append(plan.RepoDeps, expr)
		}
	}
	addEdge := func(name, dep string) {
		for _, existing := range edges[name] {
			if existing == dep {
				return
			}
		}
		edges[name] = append(edges[name], dep)
	}

	// BFS over levels; each level is one AUR lookup batch and one
	// satisfier call, keeping remote and local calls batched.
	level := append([]string{}, targets...)
	for _, t := range targets {
		known[t] = true
	}
	for len(level) > 0 {
		// Collect the dependency expressions of this level.
		var exprs []string
		for _, name := range level {
			exprs = append(exprs, buildDepends(byName[name])...)
		}

		missing, err := r.Sys.Satisfied(ctx, dedup(exprs))
		if err != nil {
			return nil, fmt.Errorf("deps: check installed state: %w", err)
		}
		missingSet := make(map[string]bool, len(missing))
		for _, m := range missing {
			missingSet[m] = true
		}

		// Classify unsatisfied dependencies: AUR candidates get looked up,
		// everything else is a repository dependency.
		var candidates []string // base names to check against the AUR
		seenCandidate := map[string]bool{}
		for _, name := range level {
			for _, expr := range buildDepends(byName[name]) {
				if !missingSet[expr] {
					continue
				}
				base, _ := SplitDep(expr)
				if base == name {
					continue // self-references are pacman's problem at build time
				}
				if known[base] {
					addEdge(name, base)
					continue
				}
				if seenCandidate[base] {
					continue
				}
				seenCandidate[base] = true
				candidates = append(candidates, base)
			}
		}

		if len(candidates) > 0 {
			found, err := r.Lookup.Lookup(ctx, candidates)
			if err != nil {
				return nil, fmt.Errorf("deps: look up AUR dependencies: %w", err)
			}
			for _, name := range level {
				for _, expr := range buildDepends(byName[name]) {
					if !missingSet[expr] {
						continue
					}
					base, _ := SplitDep(expr)
					if base == name {
						continue
					}
					if pkg, ok := found[base]; ok {
						byName[base] = pkg
						known[base] = true
						addEdge(name, base)
					} else {
						addRepo(expr)
					}
				}
			}
			next := make([]string, 0, len(found))
			for _, base := range candidates {
				if _, ok := found[base]; ok {
					next = append(next, base)
				}
			}
			level = next
		} else {
			level = nil
		}
	}

	order, err := topo(slices.Collect(maps.Keys(byName)), edges)
	if err != nil {
		return nil, err
	}
	for _, name := range order {
		plan.AURPackages = append(plan.AURPackages, byName[name])
	}
	return plan, nil
}

// buildDepends returns the build-time dependency expressions of an AUR
// package: depends, makedepends and checkdepends, as declared.
func buildDepends(p aur.Package) []string {
	out := make([]string, 0, len(p.Depends)+len(p.MakeDepends)+len(p.CheckDepends))
	out = append(out, p.Depends...)
	out = append(out, p.MakeDepends...)
	out = append(out, p.CheckDepends...)
	return out
}

// dedup keeps the first occurrence of each expression, preserving order.
func dedup(exprs []string) []string {
	seen := make(map[string]bool, len(exprs))
	out := exprs[:0:0]
	for _, e := range exprs {
		if !seen[e] {
			seen[e] = true
			out = append(out, e)
		}
	}
	return out
}

// topo orders the dependency graph so that every package comes after the
// AUR packages it depends on. nodes is the full node set (targets included
// even when they have no AUR dependencies); edges only carries packages
// with AUR dependencies. Deterministic: lexicographically smallest ready
// node first. Cycles fail with the participants named (exit code 6 class).
func topo(nodes []string, edges map[string][]string) ([]string, error) {
	pending := map[string]int{} // node → unsatisfied dependency count
	dependents := map[string][]string{}
	for _, node := range nodes {
		pending[node] = 0
	}
	for node, deps := range edges {
		for _, dep := range deps {
			pending[node]++
			dependents[dep] = append(dependents[dep], node)
		}
	}

	var ready []string
	for node, count := range pending {
		if count == 0 {
			ready = append(ready, node)
		}
	}
	sort.Strings(ready)

	out := make([]string, 0, len(pending))
	for len(ready) > 0 {
		// pop lexicographically smallest ready node
		node := ready[0]
		ready = ready[1:]
		out = append(out, node)
		for _, dependent := range dependents[node] {
			pending[dependent]--
			if pending[dependent] == 0 {
				// insert keeping the slice sorted
				i := sort.SearchStrings(ready, dependent)
				if i == len(ready) || ready[i] != dependent {
					ready = append(ready, "")
					copy(ready[i+1:], ready[i:])
					ready[i] = dependent
				}
			}
		}
	}

	if len(out) < len(pending) {
		var stuck []string
		for node, count := range pending {
			if count > 0 {
				stuck = append(stuck, node)
			}
		}
		sort.Strings(stuck)
		return nil, fmt.Errorf("deps: unresolvable dependency cycle involving: %s", strings.Join(stuck, ", "))
	}
	return out, nil
}
