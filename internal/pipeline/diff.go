package pipeline

import (
	"fmt"
	"strings"
)

// unifiedDiff renders a unified diff (context 3) between two texts, with
// the given file labels for the ---/+++ headers. Equal texts yield "".
// PKGBUILDs are small, so the O(len(a)*len(b)) LCS table is fine.
func unifiedDiff(label, a, b string) string {
	aLines := splitLines(a)
	bLines := splitLines(b)
	if equal(aLines, bLines) {
		return ""
	}

	ops := diffOps(aLines, bLines)
	var out strings.Builder
	fmt.Fprintf(&out, "--- a/%s\n+++ b/%s\n", label, label)

	const context = 3
	for start := 0; start < len(ops); {
		// find the next hunk: a change with its context window
		if ops[start].kind == opEqual {
			start++
			continue
		}
		// hunk start includes leading context
		from := start - context
		if from < 0 {
			from = 0
		}
		// extend while changes are within 2*context of each other
		end := start
		for i := start; i < len(ops); i++ {
			if ops[i].kind != opEqual {
				end = i
				continue
			}
			// count consecutive equals; stop if the gap exceeds 2*context
			j := i
			for j < len(ops) && ops[j].kind == opEqual {
				j++
			}
			if j-i > 2*context {
				break
			}
			if j < len(ops) {
				end = j - 1
				i = j - 1
			}
		}
		// trailing context
		to := end + context
		if to >= len(ops) {
			to = len(ops) - 1
		}
		hunkStart := from
		hunkEnd := to
		hunk := ops[hunkStart : hunkEnd+1]

		// compute header numbers
		aStart, bStart := 1, 1
		for i := 0; i < hunkStart; i++ {
			if ops[i].kind != opAdd {
				aStart++
			}
			if ops[i].kind != opDel {
				bStart++
			}
		}
		aCount, bCount := 0, 0
		for _, op := range hunk {
			if op.kind != opAdd {
				aCount++
			}
			if op.kind != opDel {
				bCount++
			}
		}
		fmt.Fprintf(&out, "@@ -%d +%d @@\n", aStart, bStart)
		for _, op := range hunk {
			switch op.kind {
			case opEqual:
				fmt.Fprintf(&out, " %s\n", op.line)
			case opDel:
				fmt.Fprintf(&out, "-%s\n", op.line)
			case opAdd:
				fmt.Fprintf(&out, "+%s\n", op.line)
			}
		}
		start = hunkEnd + 1
	}
	return out.String()
}

func splitLines(s string) []string {
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

type opKind int

const (
	opEqual opKind = iota
	opDel
	opAdd
)

type diffOp struct {
	kind opKind
	line string
}

// diffOps produces the line-level operation sequence via LCS.
func diffOps(a, b []string) []diffOp {
	n, m := len(a), len(b)
	// lcs[i][j] = LCS length of a[i:], b[j:]
	lcs := make([][]int, n+1)
	for i := range lcs {
		lcs[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else if lcs[i+1][j] >= lcs[i][j+1] {
				lcs[i][j] = lcs[i+1][j]
			} else {
				lcs[i][j] = lcs[i][j+1]
			}
		}
	}

	var ops []diffOp
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case a[i] == b[j]:
			ops = append(ops, diffOp{opEqual, a[i]})
			i++
			j++
		case lcs[i+1][j] >= lcs[i][j+1]:
			ops = append(ops, diffOp{opDel, a[i]})
			i++
		default:
			ops = append(ops, diffOp{opAdd, b[j]})
			j++
		}
	}
	for ; i < n; i++ {
		ops = append(ops, diffOp{opDel, a[i]})
	}
	for ; j < m; j++ {
		ops = append(ops, diffOp{opAdd, b[j]})
	}
	return ops
}

// countChanged counts +/- lines in a unified diff — the FilesChanged
// field. Headers and hunk markers start with the same characters and are
// excluded.
func countChanged(diff string) int {
	n := 0
	for _, line := range strings.Split(diff, "\n") {
		switch {
		case strings.HasPrefix(line, "---"), strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "@@"):
			continue
		case strings.HasPrefix(line, "+"), strings.HasPrefix(line, "-"):
			n++
		}
	}
	return n
}
