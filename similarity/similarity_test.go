package similarity

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
)

type parityFixture struct {
	Name   string   `json:"name"`
	A      []int64  `json:"a"`
	B      []int64  `json:"b"`
	Ratio  float64  `json:"ratio"`
	Quick  float64  `json:"quick_ratio"`
	Real   float64  `json:"real_quick_ratio"`
	Blocks [][3]int `json:"matching_blocks"`
	DurA   float64  `json:"dur_a"`
	DurB   float64  `json:"dur_b"`
	Direct bool     `json:"direct"`
}

func loadFixtures(t *testing.T) []parityFixture {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "parity.json"))
	if err != nil {
		t.Fatalf("read fixtures: %v", err)
	}
	var fixtures []parityFixture
	if err := json.Unmarshal(raw, &fixtures); err != nil {
		t.Fatalf("parse fixtures: %v", err)
	}
	if len(fixtures) < 20 {
		t.Fatalf("expected at least 20 fixtures, got %d", len(fixtures))
	}
	return fixtures
}

func TestSequenceMatcherParityWithPython(t *testing.T) {
	for _, fx := range loadFixtures(t) {
		fx := fx
		t.Run(fx.Name, func(t *testing.T) {
			m := NewMatcher(fx.A, fx.B)
			if got := m.Ratio(); math.Abs(got-fx.Ratio) > 1e-12 {
				t.Errorf("ratio: got %.15f want %.15f", got, fx.Ratio)
			}
			if got := m.QuickRatio(); math.Abs(got-fx.Quick) > 1e-12 {
				t.Errorf("quick_ratio: got %.15f want %.15f", got, fx.Quick)
			}
			if got := m.RealQuickRatio(); math.Abs(got-fx.Real) > 1e-12 {
				t.Errorf("real_quick_ratio: got %.15f want %.15f", got, fx.Real)
			}
			if fx.DurA != 0 || fx.DurB != 0 || fx.Direct {
				if got := DirectMatch(fx.A, fx.DurA, fx.B, fx.DurB); got != fx.Direct {
					t.Errorf("direct: got %v want %v", got, fx.Direct)
				}
			}
			if fx.Blocks != nil {
				got := m.MatchingBlocks()
				if len(got) != len(fx.Blocks) {
					t.Fatalf("blocks len: got %v want %v", got, fx.Blocks)
				}
				for i, b := range fx.Blocks {
					if got[i].A != b[0] || got[i].B != b[1] || got[i].Size != b[2] {
						t.Errorf("block %d: got %+v want %v", i, got[i], b)
					}
				}
			}
			// int and []int slices must give the same results.
			ai := make([]int, len(fx.A))
			bi := make([]int, len(fx.B))
			for i := range fx.A {
				ai[i] = int(fx.A[i])
			}
			for i := range fx.B {
				bi[i] = int(fx.B[i])
			}
			if got := Ratio(ai, bi); math.Abs(got-fx.Ratio) > 1e-12 {
				t.Errorf("int ratio: got %.15f want %.15f", got, fx.Ratio)
			}
		})
	}
}

func TestDirectMatchThresholds(t *testing.T) {
	base := []int64{1, 2, 3, 4, 5}
	if !DirectMatch(base, 10.0, base, 13.0) {
		t.Fatal("duration diff exactly 3.0 should match")
	}
	if DirectMatch(base, 10.0, base, 13.01) {
		t.Fatal("duration diff over 3.0 must not match")
	}
	if DirectMatch([]int64{1, 2, 3, 4, 5}, 10.0, []int64{1, 2, 3, 4, 6}, 10.0) {
		t.Fatal("ratio exactly 0.80 is not strictly above 0.80")
	}
	if !DirectMatch([]int64{1, 2, 3, 4, 5}, 10.0, []int64{1, 2, 3, 4, 5, 6}, 10.0) {
		t.Fatal("ratio 10/11 should match")
	}
	if DirectMatch(nil, 10.0, base, 10.0) || DirectMatch(base, 10.0, nil, 10.0) {
		t.Fatal("empty fingerprints never match")
	}
	if Ratio([]int64{}, []int64{}) != 1.0 {
		t.Fatal("empty ratio parity is 1.0")
	}
	if Ratio([]int64{}, []int64{1}) != 0.0 {
		t.Fatal("empty versus nonempty ratio is 0")
	}
}

func TestAutojunkBoundary(t *testing.T) {
	// Under 200 elements autojunk is disabled.
	short := make([]int64, 199)
	for i := range short {
		short[i] = 1
	}
	m := NewMatcher(short, short)
	if len(m.bpopular) != 0 {
		t.Fatalf("no popular elements below 200, got %d", len(m.bpopular))
	}
	long := make([]int64, 200)
	for i := range long {
		long[i] = 1
	}
	m = NewMatcher(long, long)
	if len(m.bpopular) != 1 {
		t.Fatalf("expected popular element at length 200, got %d", len(m.bpopular))
	}
	if _, ok := m.b2j[int64(1)]; ok {
		t.Fatal("popular element must be removed from b2j")
	}
}
