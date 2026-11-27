package deps

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/gayanch/umbrella/internal/aur"
)

// fakeSatisfier: maps expressions to "missing" via a set; records calls.
type fakeSatisfier struct {
	missing map[string]bool
	calls   [][]string
	err     error
}

func (f *fakeSatisfier) Satisfied(_ context.Context, exprs []string) ([]string, error) {
	if f.err != nil {
		return nil, f.err
	}
	c := append([]string{}, exprs...)
	f.calls = append(f.calls, c)
	var out []string
	for _, e := range exprs {
		if f.missing[e] {
			out = append(out, e)
		}
	}
	return out, nil
}

// fakeLookup: fixed metadata; records queries.
type fakeLookup struct {
	pkgs  map[string]aur.Package
	calls [][]string
	err   error
}

func (f *fakeLookup) Lookup(_ context.Context, names []string) (map[string]aur.Package, error) {
	if f.err != nil {
		return nil, f.err
	}
	c := append([]string{}, names...)
	f.calls = append(f.calls, c)
	out := map[string]aur.Package{}
	for _, n := range names {
		if p, ok := f.pkgs[n]; ok {
			out[n] = p
		}
	}
	return out, nil
}

func aPkg(name string, deps ...string) aur.Package {
	return aur.Package{Name: name, PackageBase: name, Version: "1.0-1", Depends: deps}
}

func resolve(t *testing.T, sys Satisfier, lookup Lookup, targets ...string) (*Plan, error) {
	t.Helper()
	return (&Resolver{Sys: sys, Lookup: lookup}).Resolve(context.Background(), targets)
}

func TestSimplePlan(t *testing.T) {
	// dep-a is an AUR package, glibc and cmake are repo packages (absent
	// from the lookup metadata) and all three are unsatisfied.
	sys := &fakeSatisfier{missing: map[string]bool{
		"glibc": true, "cmake": true, "dep-a>=2": true,
	}}
	lookup := &fakeLookup{pkgs: map[string]aur.Package{
		"app":   aPkg("app", "dep-a>=2", "glibc", "cmake"),
		"dep-a": aPkg("dep-a"),
	}}

	plan, err := resolve(t, sys, lookup, "app")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !reflect.DeepEqual(plan.RepoDeps, []string{"glibc", "cmake"}) {
		t.Errorf("RepoDeps = %v, want [glibc cmake]", plan.RepoDeps)
	}
	var order []string
	for _, p := range plan.AURPackages {
		order = append(order, p.Name)
	}
	if !reflect.DeepEqual(order, []string{"dep-a", "app"}) {
		t.Errorf("AUR order = %v, want [dep-a app]", order)
	}
}

func TestSatisfiedDepsSkipped(t *testing.T) {
	sys := &fakeSatisfier{missing: map[string]bool{}} // everything installed
	lookup := &fakeLookup{pkgs: map[string]aur.Package{
		"app": aPkg("app", "dep-a", "glibc"),
	}}

	plan, err := resolve(t, sys, lookup, "app")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(plan.RepoDeps) != 0 || len(plan.AURPackages) != 1 {
		t.Errorf("plan = %+v, want only the target", plan)
	}
}

func TestMissingTargetFails(t *testing.T) {
	lookup := &fakeLookup{pkgs: map[string]aur.Package{}}
	_, err := resolve(t, &fakeSatisfier{}, lookup, "ghost")
	if err == nil || !contains(err.Error(), "ghost") {
		t.Errorf("err = %v, want missing-target error naming ghost", err)
	}
}

func TestCycleFails(t *testing.T) {
	sys := &fakeSatisfier{missing: map[string]bool{"a": true, "b": true}}
	lookup := &fakeLookup{pkgs: map[string]aur.Package{
		"a": aPkg("a", "b"),
		"b": aPkg("b", "a"),
	}}
	_, err := resolve(t, sys, lookup, "a")
	if err == nil || !contains(err.Error(), "cycle") {
		t.Errorf("err = %v, want cycle error", err)
	}
}

func TestSelfReferenceIgnored(t *testing.T) {
	// Some AUR packages (legitimately or not) list themselves; makepkg would
	// choke, but the planner must not.
	sys := &fakeSatisfier{missing: map[string]bool{"weird": true}}
	lookup := &fakeLookup{pkgs: map[string]aur.Package{
		"weird": aPkg("weird", "weird"),
	}}
	plan, err := resolve(t, sys, lookup, "weird")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(plan.AURPackages) != 1 {
		t.Errorf("AURPackages = %+v", plan.AURPackages)
	}
}

func TestDuplicateConstraintEdges(t *testing.T) {
	// Two unsatisfied expressions on the same package must not double the
	// edge and produce a false cycle.
	sys := &fakeSatisfier{missing: map[string]bool{"foo>=1": true, "foo<3": true}}
	lookup := &fakeLookup{pkgs: map[string]aur.Package{
		"app": aPkg("app", "foo>=1", "foo<3"),
		"foo": aPkg("foo"),
	}}
	plan, err := resolve(t, sys, lookup, "app")
	if err != nil {
		t.Fatalf("Resolve: %v (false cycle from duplicate edges?)", err)
	}
	var order []string
	for _, p := range plan.AURPackages {
		order = append(order, p.Name)
	}
	if !reflect.DeepEqual(order, []string{"foo", "app"}) {
		t.Errorf("order = %v, want [foo app]", order)
	}
}

func TestRepoDepsDedupByBaseName(t *testing.T) {
	sys := &fakeSatisfier{missing: map[string]bool{"glibc>=2.0": true, "glibc": true}}
	lookup := &fakeLookup{pkgs: map[string]aur.Package{
		"app":  aPkg("app", "glibc>=2.0"),
		"app2": aPkg("app2", "glibc"),
	}}
	plan, err := resolve(t, sys, lookup, "app", "app2")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !reflect.DeepEqual(plan.RepoDeps, []string{"glibc>=2.0"}) {
		t.Errorf("RepoDeps = %v, want [glibc>=2.0] (deduped, first expression kept)", plan.RepoDeps)
	}
}

func TestDeepRecursionBatchesLookups(t *testing.T) {
	// app → mid → leaf, all unsatisfied; lookups must batch per level.
	sys := &fakeSatisfier{missing: map[string]bool{"mid": true, "leaf": true}}
	lookup := &fakeLookup{pkgs: map[string]aur.Package{
		"app":  aPkg("app", "mid"),
		"mid":  aPkg("mid", "leaf"),
		"leaf": aPkg("leaf"),
	}}
	plan, err := resolve(t, sys, lookup, "app")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	var order []string
	for _, p := range plan.AURPackages {
		order = append(order, p.Name)
	}
	if !reflect.DeepEqual(order, []string{"leaf", "mid", "app"}) {
		t.Errorf("order = %v, want [leaf mid app]", order)
	}
	if len(lookup.calls) != 3 { // targets, then mid, then leaf
		t.Errorf("lookups = %v, want 3 batched calls", lookup.calls)
	}
}

func TestSatisfierErrorPropagates(t *testing.T) {
	sys := &fakeSatisfier{err: errors.New("pacman broken")}
	lookup := &fakeLookup{pkgs: map[string]aur.Package{"app": aPkg("app", "x")}}
	_, err := resolve(t, sys, lookup, "app")
	if err == nil || !contains(err.Error(), "pacman broken") {
		t.Errorf("err = %v, want satisfier error propagated", err)
	}
}

func TestLookupErrorPropagates(t *testing.T) {
	lookup := &fakeLookup{err: errors.New("aur down")}
	_, err := resolve(t, &fakeSatisfier{}, lookup, "app")
	if err == nil || !contains(err.Error(), "aur down") {
		t.Errorf("err = %v, want lookup error propagated", err)
	}
}

func TestEmptyTargets(t *testing.T) {
	plan, err := resolve(t, &fakeSatisfier{}, &fakeLookup{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(plan.RepoDeps) != 0 || len(plan.AURPackages) != 0 {
		t.Errorf("plan = %+v, want empty", plan)
	}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }
