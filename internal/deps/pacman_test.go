package deps

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestSplitDep(t *testing.T) {
	cases := []struct{ expr, name, constraint string }{
		{"glibc", "glibc", ""},
		{"foo>=1.2", "foo", ">=1.2"},
		{"foo<=1.2", "foo", "<=1.2"},
		{"foo>1.2", "foo", ">1.2"},
		{"foo<1.2", "foo", "<1.2"},
		{"foo=1.2", "foo", "=1.2"},
		{"python-foo", "python-foo", ""},
		{"python-foo>=3.11", "python-foo", ">=3.11"},
		{"lib_thing=2", "lib_thing", "=2"},
		{"7zip", "7zip", ""},
	}
	for _, tc := range cases {
		name, constraint := SplitDep(tc.expr)
		if name != tc.name || constraint != tc.constraint {
			t.Errorf("SplitDep(%q) = %q, %q; want %q, %q", tc.expr, name, constraint, tc.name, tc.constraint)
		}
	}
}

func TestPacmanSatisfierParsesMissing(t *testing.T) {
	var gotArgs []string
	s := PacmanSatisfier{Run: func(_ context.Context, binary string, args []string) ([]byte, []byte, error) {
		if binary != "pacman" {
			t.Errorf("binary = %q", binary)
		}
		gotArgs = args
		return []byte("foo>=1.2\nbar\n"), nil, nil
	}}

	missing, err := s.Satisfied(context.Background(), []string{"foo>=1.2", "installed", "bar", "installed"})
	if err != nil {
		t.Fatalf("Satisfied: %v", err)
	}
	if !reflect.DeepEqual(gotArgs, []string{"-T", "foo>=1.2", "installed", "bar", "installed"}) {
		t.Errorf("args = %v", gotArgs)
	}
	if !reflect.DeepEqual(missing, []string{"foo>=1.2", "bar"}) {
		t.Errorf("missing = %v, want [foo>=1.2 bar]", missing)
	}
}

func TestPacmanSatisfierAllSatisfied(t *testing.T) {
	s := PacmanSatisfier{Run: func(_ context.Context, _ string, _ []string) ([]byte, []byte, error) {
		return []byte(""), nil, nil
	}}
	missing, err := s.Satisfied(context.Background(), []string{"glibc"})
	if err != nil || missing != nil {
		t.Errorf("Satisfied = %v, %v; want nil, nil", missing, err)
	}
}

func TestPacmanSatisfierEmpty(t *testing.T) {
	ran := false
	s := PacmanSatisfier{Run: func(_ context.Context, _ string, _ []string) ([]byte, []byte, error) {
		ran = true
		return nil, nil, nil
	}}
	missing, err := s.Satisfied(context.Background(), nil)
	if err != nil || missing != nil {
		t.Errorf("Satisfied = %v, %v; want nil, nil", missing, err)
	}
	if ran {
		t.Error("pacman was invoked for an empty expression list")
	}
}

func TestPacmanSatisfierStderrIsError(t *testing.T) {
	// deptest failing to run is a fact we cannot guess around: fail closed.
	s := PacmanSatisfier{Run: func(_ context.Context, _ string, _ []string) ([]byte, []byte, error) {
		return []byte("something"), []byte("error: could not open database"), nil
	}}
	_, err := s.Satisfied(context.Background(), []string{"foo"})
	if err == nil || !strings.Contains(err.Error(), "could not open database") {
		t.Errorf("err = %v, want stderr surfaced as error", err)
	}
}

func TestPacmanSatisfierCommandError(t *testing.T) {
	s := PacmanSatisfier{Run: func(_ context.Context, _ string, _ []string) ([]byte, []byte, error) {
		return nil, nil, errors.New("exit status 127")
	}}
	if _, err := s.Satisfied(context.Background(), []string{"foo"}); err == nil {
		t.Fatal("Satisfied succeeded despite command failure")
	}
}

// fakeExit signals a process exit code through the ExitCode() interface.
type fakeExit struct{ code int }

func (f fakeExit) Error() string { return "process exited" }
func (f fakeExit) ExitCode() int { return f.code }

func TestPacmanSatisfierExit127MeansMissing(t *testing.T) {
	// pacman -T exits 127 when targets are missing and prints them on
	// stdout — that is the answer, not a failure (docs: makepkg deptest).
	s := PacmanSatisfier{Run: func(_ context.Context, _ string, _ []string) ([]byte, []byte, error) {
		return []byte("foo\nbar\n"), nil, fakeExit{code: 127}
	}}
	missing, err := s.Satisfied(context.Background(), []string{"foo", "installed", "bar"})
	if err != nil {
		t.Fatalf("Satisfied: %v", err)
	}
	if len(missing) != 2 || missing[0] != "foo" || missing[1] != "bar" {
		t.Errorf("missing = %v, want [foo bar]", missing)
	}
}

func TestPacmanSatisfierOtherExitCodesAreErrors(t *testing.T) {
	s := PacmanSatisfier{Run: func(_ context.Context, _ string, _ []string) ([]byte, []byte, error) {
		return nil, []byte("database locked"), fakeExit{code: 2}
	}}
	if _, err := s.Satisfied(context.Background(), []string{"foo"}); err == nil {
		t.Fatal("Satisfied succeeded on exit code 2")
	}
}
