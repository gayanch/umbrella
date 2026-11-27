// Package vercmp implements pacman's version ordering (vercmp): the rules
// that decide whether an installed package is older than the AUR's target.
// Version strings are "epoch:version-release" or "version-release"; the
// epoch is compared first and numerically, the rest by rpmvercmp rules.
//
// Shelling out to vercmp would add a binary dependency beyond the
// documented tool set (git, makepkg, pacman, sudo), so the algorithm is
// ported: segments of digits or letters, compared pairwise — numerics
// numerically (leading zeros stripped), alphas lexicographically, numeric
// beats alpha, and a longer remaining tail wins unless it starts with '~'.
package vercmp

import "strings"

// Compare returns -1, 0 or 1 as a orders before, equal to, or after b.
func Compare(a, b string) int {
	if a == b {
		return 0
	}
	ae, aRest := splitEpoch(a)
	be, bRest := splitEpoch(b)
	if ae != be {
		return cmpInt(ae, be)
	}
	return rpmCmp(aRest, bRest)
}

// splitEpoch splits "1:2.0-3" into (1, "2.0-3"); a missing epoch is 0.
func splitEpoch(v string) (epoch int, rest string) {
	if i := strings.IndexByte(v, ':'); i >= 0 && allDigits(v[:i]) {
		e, ok := parseUint(v[:i])
		if ok {
			return e, v[i+1:]
		}
	}
	return 0, v
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func parseUint(s string) (int, bool) {
	n := 0
	for _, r := range s {
		n = n*10 + int(r-'0')
		if n < 0 { // overflow; versions never get this big, treat as-is
			return 0, false
		}
	}
	return n, true
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

// rpmCmp is the rpmvercmp algorithm over the version-release remainder.
func rpmCmp(a, b string) int {
	for a != "" && b != "" {
		a, b = trimNonAlnum(a), trimNonAlnum(b)
		if a == "" || b == "" {
			break
		}
		if a[0] == '~' || b[0] == '~' {
			// '~' marks pre-release: a segment starting with '~' sorts lower
			switch {
			case a[0] == '~' && b[0] == '~':
				a, b = a[1:], b[1:]
				continue
			case a[0] == '~':
				return -1
			default:
				return 1
			}
		}

		var segA, segB string
		segA, a = takeSegment(a)
		segB, b = takeSegment(b)
		if c := cmpSegment(segA, segB); c != 0 {
			return c
		}
	}

	// one side is exhausted: skip separators, then the longer tail wins
	// unless it starts with '~' (pre-release sorts below its base version)
	a, b = trimNonAlnum(a), trimNonAlnum(b)
	aHasTilde := strings.HasPrefix(a, "~")
	bHasTilde := strings.HasPrefix(b, "~")
	switch {
	case a == "" && b == "":
		return 0
	case b == "":
		if aHasTilde {
			return -1
		}
		return 1
	case a == "":
		if bHasTilde {
			return 1
		}
		return -1
	}
	return 0
}

func trimNonAlnum(s string) string {
	for len(s) > 0 && !isAlnum(s[0]) && s[0] != '~' {
		s = s[1:]
	}
	return s
}

func isAlnum(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// takeSegment consumes one segment: a run of digits or a run of letters.
func takeSegment(s string) (seg, rest string) {
	digit := s[0] >= '0' && s[0] <= '9'
	i := 1
	for i < len(s) && (s[i] >= '0' && s[i] <= '9') == digit && isAlnum(s[i]) {
		i++
	}
	return s[:i], s[i:]
}

func cmpSegment(a, b string) int {
	aDigit, bDigit := allDigits(a), allDigits(b)
	switch {
	case aDigit && bDigit:
		a, b = strings.TrimLeft(a, "0"), strings.TrimLeft(b, "0")
		switch {
		case len(a) != len(b):
			return cmpInt(len(a), len(b))
		case a == b:
			return 0
		case a < b:
			return -1
		default:
			return 1
		}
	case !aDigit && !bDigit:
		switch {
		case a == b:
			return 0
		case a < b:
			return -1
		default:
			return 1
		}
	case aDigit: // numeric beats alpha
		return 1
	default:
		return -1
	}
}

// Older reports whether a sorts before b (strictly).
func Older(a, b string) bool { return Compare(a, b) < 0 }
