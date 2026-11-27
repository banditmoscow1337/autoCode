package training

import (
	"reflect"
	"testing"

	"github.com/banditmoscow1337/autoCode/experiment"
	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/search"
)

func testConfig() Config {
	s := search.DefaultConfig()
	s.MaxOperations = 1
	return Config{SchemaVersion: Version, Recipe: Recipe, Smoothing: 1, Run: experiment.Config{SchemaVersion: Version, Variant: "A", Purpose: "training", Seed: 17, CPULimits: []experiment.CPUBudget{{Scope: "run_total", LimitNS: 5e9}}, MemoryLimitBytes: 512 << 20, WallTimeoutNS: 30e9, PollIntervalNS: 2e6, GoMaxProcs: 1, Search: s}}
}
func TestExactRelativeWeights(t *testing.T) {
	for _, tc := range []struct {
		max, n uint64
		want   int
	}{{1, 1, 1}, {2, 1, 2}, {3, 1, 3}, {4, 1, 3}, {5, 1, 4}, {5, 3, 2}, {1 << 52, 1, 53}, {(1 << 52) + 1, 1, 54}} {
		if got := relativeWeight(tc.max, tc.n); got != tc.want {
			t.Fatal(tc, got)
		}
	}
}
func TestFitCountsOnlyAcceptedUniqueNodes(t *testing.T) {
	p := ir.Spec(ir.GraphSpec{Nodes: []ir.NodeSpec{ir.InputNode("x"), ir.Operation(ir.Not, 0), ir.Operation(ir.Add, 1, 0), ir.Operation(ir.Add, 1, 2)}, Root: 3})
	c := &Corpus{Config: testConfig(), Complete: true, Inputs: make([]Input, 2), Attempts: []Attempt{{Status: experiment.Solved, Accepted: &p, RecheckedInputs: 256}, {Status: experiment.CPULimit}}}
	c.Config.Run.Search.MaxOperations = 3
	m, err := fit(c, "corpus")
	if err != nil {
		t.Fatal(err)
	}
	if m.TotalOperations != 3 || m.SolvedTasks != 1 || m.OperationWeights[ir.Add] != 1 || m.OperationWeights[ir.Not] != 2 || m.OperationWeights[ir.Ite] != 3 {
		t.Fatal(m)
	}
	for _, f := range m.Frequencies {
		if f.Denominator != 14 || f.Numerator < 1 || f.Weight < 1 {
			t.Fatal(f)
		}
	}
	copy, err := fit(c, "corpus")
	if err != nil || !reflect.DeepEqual(m, copy) {
		t.Fatal("nondeterministic fit")
	}
	c.Attempts[1].Accepted = &p
	if _, err := fit(c, "corpus"); err == nil {
		t.Fatal("used unaccepted solution")
	}
	c.Attempts[1].Accepted = nil
	c.Complete = false
	if _, err := fit(c, "corpus"); err == nil {
		t.Fatal("used incomplete corpus")
	}
}
func TestEmptyCorpusUsesUnitPrior(t *testing.T) {
	c := &Corpus{Config: testConfig(), Complete: true, Inputs: []Input{{}}, Attempts: []Attempt{{Status: experiment.Exhausted}}}
	m, err := fit(c, "corpus")
	if err != nil {
		t.Fatal(err)
	}
	if m.State != "prior_only_no_solutions" || m.TotalOperations != 0 {
		t.Fatal(m)
	}
	for _, f := range m.Frequencies {
		if f.Numerator != 1 || f.Denominator != 11 || f.Weight != 1 {
			t.Fatal(f)
		}
	}
	c.Config.Smoothing = 0
	if _, err := fit(c, "corpus"); err == nil {
		t.Fatal("accepted zero smoothing")
	}
}
