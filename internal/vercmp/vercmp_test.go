package vercmp

import "testing"

// Cases from pacman's vercmp documentation and known real-world orderings.
func TestCompare(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"1.0-1", "1.0-1", 0},
		{"1.0-1", "1.0-2", -1},
		{"1.0-2", "1.0-1", 1},
		{"1.0", "1.0", 0},

		// epoch dominates everything
		{"1:1.0-1", "2:1.0-1", -1},
		{"2:1.0-1", "1:9.0-1", 1},
		{"1:1.0-1", "1.0-1", 1},
		{"0:1.0-1", "1.0-1", 0},

		// rpmvercmp ordering
		{"1.0a-1", "1.0-1", -1},
		{"1.0-1", "1.0a-1", 1},
		{"1.0rc1-1", "1.0-1", -1},
		{"1.0-1", "1.1-1", -1},
		{"1.10-1", "1.9-1", 1},
		{"1.01-1", "1.1-1", 0},  // leading zeros equal numerically
		{"1.0.1-1", "1.0-1", 1}, // longer tail wins
		{"2.0", "10.0", -1},
		{"r100-1", "r99-1", 1},
		{"20241213-1", "2024.12.13-1", 1}, // longer numeric segment wins
		{"4.9.9-1", "5.0-1", -1},

		// pre-release tilde (pacman 6.0+)
		{"1.0~rc1-1", "1.0-1", -1},
		{"1.0-1", "1.0~rc1-1", 1},
		{"1.0~rc1-1", "1.0~rc2-1", -1},

		// real AUR shapes
		{"2024.12.13-1", "2025.01.05-1", -1},
		{"6.10.r1738.g4c2e5-1", "6.10.r1738.g4c2e5-2", -1},
		{"6.10.r1738.g4c2e5-1", "6.10.r2000.gabcd1-1", -1},
		{"1.2.3_beta-1", "1.2.3-1", -1},
	}
	for _, tc := range tests {
		if got := Compare(tc.a, tc.b); got != tc.want {
			t.Errorf("Compare(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestOlder(t *testing.T) {
	if !Older("1.0-1", "2.0-1") {
		t.Error("1.0-1 should be older than 2.0-1")
	}
	if Older("2.0-1", "1.0-1") || Older("1.0-1", "1.0-1") {
		t.Error("Older must be strict")
	}
}

func TestEpochEdgeCases(t *testing.T) {
	// a colon that does not head an all-digit epoch is not an epoch
	if got := Compare("1:2-1", "1:2-1"); got != 0 {
		t.Errorf("equal with epochs = %d", got)
	}
	if got := Compare("abc:1", "abc:2"); got != -1 {
		// "abc" is not an epoch: the strings compare by rpm rules
		t.Errorf("non-numeric colon treated as epoch: %d", got)
	}
}
