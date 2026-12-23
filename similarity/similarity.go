// Package similarity implements exact Python difflib.SequenceMatcher parity for
// integer fingerprints plus the Wave Twin direct-match rule.
package similarity

import "math"

// Integer is the element type accepted by fingerprint matchers.
type Integer interface {
	~int | ~int64 | ~int32 | ~uint32 | ~uint64 | ~uint
}

// Match is one matching block a[A:A+Size] == b[B:B+Size].
type Match struct {
	A    int
	B    int
	Size int
}

// Matcher mirrors difflib.SequenceMatcher for two integer sequences.
//
// Like Python, autojunk defaults to true: when len(b) >= 200, elements that
// appear more than len(b)/100 + 1 times in b are treated as popular and
// removed from b2j, exactly like Python's SequenceMatcher.
type Matcher[T Integer] struct {
	a        []T
	b        []T
	autojunk bool

	b2j            map[T][]int
	bjunk          map[T]struct{}
	bpopular       map[T]struct{}
	fullbcount     map[T]int
	hasFullCount   bool
	matchingBlocks []Match
	hasBlocks      bool
}

// NewMatcher returns a matcher with Python's default autojunk=true.
func NewMatcher[T Integer](a, b []T) *Matcher[T] {
	return NewMatcherAutojunk(a, b, true)
}

// NewMatcherAutojunk returns a matcher with an explicit autojunk setting.
// isjunk is always nil (no user junk predicate), matching Wave Twin usage.
func NewMatcherAutojunk[T Integer](a, b []T, autojunk bool) *Matcher[T] {
	m := &Matcher[T]{a: a, b: b, autojunk: autojunk}
	m.chainB()
	return m
}

func (m *Matcher[T]) chainB() {
	b := m.b
	b2j := make(map[T][]int, len(b))
	for i, elt := range b {
		b2j[elt] = append(b2j[elt], i)
	}
	m.bjunk = map[T]struct{}{}
	m.bpopular = map[T]struct{}{}
	if m.autojunk && len(b) >= 200 {
		ntest := len(b)/100 + 1
		for elt, idxs := range b2j {
			if len(idxs) > ntest {
				m.bpopular[elt] = struct{}{}
			}
		}
		for elt := range m.bpopular {
			delete(b2j, elt)
		}
	}
	m.b2j = b2j
}

func (m *Matcher[T]) isBJunk(v T) bool {
	_, ok := m.bjunk[v]
	return ok
}

func (m *Matcher[T]) findLongestMatch(alo, ahi, blo, bhi int) Match {
	a, b := m.a, m.b
	besti, bestj, bestsize := alo, blo, 0
	j2len := make(map[int]int)
	// Python dict lookup preserves insertion order of b2j indices, which are
	// appended in ascending order of j; iterating a slice preserves that.
	for i := alo; i < ahi; i++ {
		newj2len := make(map[int]int)
		for _, j := range m.b2j[a[i]] {
			if j < blo {
				continue
			}
			if j >= bhi {
				break
			}
			k := j2len[j-1] + 1
			newj2len[j] = k
			if k > bestsize {
				besti, bestj, bestsize = i-k+1, j-k+1, k
			}
		}
		j2len = newj2len
	}
	// Extend the best by non-junk (and popular non-junk) elements each side.
	for besti > alo && bestj > blo && !m.isBJunk(b[bestj-1]) && a[besti-1] == b[bestj-1] {
		besti, bestj, bestsize = besti-1, bestj-1, bestsize+1
	}
	for besti+bestsize < ahi && bestj+bestsize < bhi && !m.isBJunk(b[bestj+bestsize]) && a[besti+bestsize] == b[bestj+bestsize] {
		bestsize++
	}
	// Suck up matching junk on each side (bjunk is empty here, kept for parity).
	for besti > alo && bestj > blo && m.isBJunk(b[bestj-1]) && a[besti-1] == b[bestj-1] {
		besti, bestj, bestsize = besti-1, bestj-1, bestsize+1
	}
	for besti+bestsize < ahi && bestj+bestsize < bhi && m.isBJunk(b[bestj+bestsize]) && a[besti+bestsize] == b[bestj+bestsize] {
		bestsize++
	}
	return Match{A: besti, B: bestj, Size: bestsize}
}

// MatchingBlocks returns get_matching_blocks() including the trailing dummy
// block (len(a), len(b), 0), exactly like Python difflib.
func (m *Matcher[T]) MatchingBlocks() []Match {
	if m.hasBlocks {
		return m.matchingBlocks
	}
	la, lb := len(m.a), len(m.b)
	queue := [][4]int{{0, la, 0, lb}}
	var blocks []Match
	for len(queue) > 0 {
		item := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		alo, ahi, blo, bhi := item[0], item[1], item[2], item[3]
		x := m.findLongestMatch(alo, ahi, blo, bhi)
		if x.Size != 0 {
			blocks = append(blocks, x)
			if alo < x.A && blo < x.B {
				queue = append(queue, [4]int{alo, x.A, blo, x.B})
			}
			if x.A+x.Size < ahi && x.B+x.Size < bhi {
				queue = append(queue, [4]int{x.A + x.Size, ahi, x.B + x.Size, bhi})
			}
		}
	}
	// Python sorts tuples (i, j, k) lexicographically.
	sortMatches(blocks)
	var nonAdjacent []Match
	i1, j1, k1 := 0, 0, 0
	for _, block := range blocks {
		i2, j2, k2 := block.A, block.B, block.Size
		if i1+k1 == i2 && j1+k1 == j2 {
			k1 += k2
		} else {
			if k1 != 0 {
				nonAdjacent = append(nonAdjacent, Match{A: i1, B: j1, Size: k1})
			}
			i1, j1, k1 = i2, j2, k2
		}
	}
	if k1 != 0 {
		nonAdjacent = append(nonAdjacent, Match{A: i1, B: j1, Size: k1})
	}
	nonAdjacent = append(nonAdjacent, Match{A: la, B: lb, Size: 0})
	m.matchingBlocks = nonAdjacent
	m.hasBlocks = true
	return m.matchingBlocks
}

func sortMatches(blocks []Match) {
	// Insertion sort keeps Python tuple sort order without extra allocations;
	// block counts are small in practice.
	for i := 1; i < len(blocks); i++ {
		cur := blocks[i]
		j := i - 1
		for j >= 0 && matchLess(cur, blocks[j]) {
			blocks[j+1] = blocks[j]
			j--
		}
		blocks[j+1] = cur
	}
}

func matchLess(x, y Match) bool {
	if x.A != y.A {
		return x.A < y.A
	}
	if x.B != y.B {
		return x.B < y.B
	}
	return x.Size < y.Size
}

func calculateRatio(matches, length int) float64 {
	if length == 0 {
		return 1.0
	}
	return 2.0 * float64(matches) / float64(length)
}

// QuickRatio returns quick_ratio(), an upper bound on Ratio.
func (m *Matcher[T]) QuickRatio() float64 {
	if !m.hasFullCount {
		fullbcount := make(map[T]int, len(m.b))
		for _, elt := range m.b {
			fullbcount[elt]++
		}
		m.fullbcount = fullbcount
		m.hasFullCount = true
	}
	fullbcount := m.fullbcount
	avail := make(map[T]int)
	matches := 0
	for _, elt := range m.a {
		numb, seen := avail[elt]
		if !seen {
			numb = fullbcount[elt]
		}
		avail[elt] = numb - 1
		if numb > 0 {
			matches++
		}
	}
	return calculateRatio(matches, len(m.a)+len(m.b))
}

// Ratio returns ratio(), the full SequenceMatcher similarity.
func (m *Matcher[T]) Ratio() float64 {
	matches := 0
	for _, block := range m.MatchingBlocks() {
		matches += block.Size
	}
	return calculateRatio(matches, len(m.a)+len(m.b))
}

// RealQuickRatio returns real_quick_ratio(), the cheapest upper bound.
func (m *Matcher[T]) RealQuickRatio() float64 {
	la, lb := len(m.a), len(m.b)
	shorter := la
	if lb < shorter {
		shorter = lb
	}
	return calculateRatio(shorter, la+lb)
}

// Ratio compares two fingerprints with Python SequenceMatcher parity.
func Ratio[T Integer](a, b []T) float64 {
	return NewMatcher(a, b).Ratio()
}

// QuickRatio compares two fingerprints using quick_ratio upper bound.
func QuickRatio[T Integer](a, b []T) float64 {
	return NewMatcher(a, b).QuickRatio()
}

// MatchingBlocks returns the matching blocks for two fingerprints.
func MatchingBlocks[T Integer](a, b []T) []Match {
	return NewMatcher(a, b).MatchingBlocks()
}

// DirectMatch reports whether two fingerprints with durations are considered
// direct duplicates: non-empty fingerprints, duration difference <= 3.0 s,
// quick_ratio >= 0.60 prefilter and strict ratio > 0.80. Argument order matters
// for autojunk parity, so callers must pass the same order as V1 Python.
func DirectMatch[T Integer](fp1 []T, dur1 float64, fp2 []T, dur2 float64) bool {
	if len(fp1) == 0 || len(fp2) == 0 {
		return false
	}
	if math.Abs(dur1-dur2) > 3.0 {
		return false
	}
	m := NewMatcher(fp1, fp2)
	if m.QuickRatio() < 0.60 {
		return false
	}
	return m.Ratio() > 0.80
}
