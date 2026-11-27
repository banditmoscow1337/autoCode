package selection

import (
	"context"
	"github.com/banditmoscow1337/autoCode/experiment"
	"reflect"
	"testing"

	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/library"
)

func TestFailedTrialTimingCannotChooseUselessBlock(t *testing.T) {
	a, b := Score{}, Score{}
	a.add(experiment.CPULimit, 220, 200)
	b.add(experiment.CPULimit, 205, 200)
	if a != b || a.PenalizedCPUNS != 200 || a.Better(b) || b.Better(a) {
		t.Fatal("polling noise selected an unsolved library")
	}
	b.add(experiment.Error, 1, 200)
	if b.PenalizedCPUNS != 400 {
		t.Fatal("fast failure rewarded")
	}
}

func control(t *testing.T) (*ir.Program, []library.Candidate) {
	t.Helper()
	d := ir.BlockSpec{ID: "a_max", Version: "1", Parameters: []string{"a", "b"}, OutputType: ir.BV4, Body: ir.GraphSpec{Nodes: []ir.NodeSpec{ir.Parameter("a"), ir.Parameter("b"), ir.Operation(ir.Ult, 0, 1), ir.Operation(ir.Ite, 2, 1, 0)}, Root: 3}}
	p, err := ir.New(ir.Spec(ir.GraphSpec{Nodes: []ir.NodeSpec{ir.InputNode("x"), ir.InputNode("y"), ir.Operation(ir.Ult, 0, 1), ir.Operation(ir.Ite, 2, 1, 0)}, Root: 3}))
	if err != nil {
		t.Fatal(err)
	}
	second := d
	second.ID = "b_equivalent"
	return p, []library.Candidate{{Definition: d}, {Definition: second}}
}

func TestCGreedyChargesStorageAndRecomputesOverlaps(t *testing.T) {
	p, pool := control(t)
	for _, count := range []int{1, 10} {
		programs := make([]*ir.Program, count)
		for i := range programs {
			programs[i] = p
		}
		r := Record{}
		cfg := DefaultConfig("C")
		err := greedy(context.Background(), cfg, pool, &r, func(defs []ir.BlockSpec, _ int, _ string) (Evaluation, error) {
			n, e := description(context.Background(), programs, defs)
			return Evaluation{Complete: e == nil, DescriptionLength: n}, e
		})
		if err != nil {
			t.Fatal(err)
		}
		if count == 1 && len(r.Selected) != 0 {
			t.Fatal("unamortized definition was selected")
		}
		if count == 10 && (len(r.Selected) != 1 || r.Selected[0].ID != "a_max" || r.Evaluations[1].DescriptionLength != 74 || len(r.Decisions) != 1) {
			t.Fatalf("wrong recalculated selection %+v", r)
		}
	}
}

func TestDGreedyQualityThenPenalizedCostAndPartialRound(t *testing.T) {
	_, pool := control(t)
	cfg := DefaultConfig("D")
	evaluate := func(defs []ir.BlockSpec, _ int, added string) (Evaluation, error) {
		s := Score{0, 200}
		if len(defs) > 0 {
			s = Score{1, 30}
		}
		if added == "b_equivalent" || len(defs) == 2 {
			s.PenalizedCPUNS = 20
		}
		return Evaluation{Complete: true, Score: s}, nil
	}
	r := Record{}
	if err := greedy(context.Background(), cfg, pool, &r, evaluate); err != nil {
		t.Fatal(err)
	}
	if len(r.Selected) != 1 || r.Selected[0].ID != "b_equivalent" || len(r.Evaluations) != 4 {
		t.Fatalf("wrong D decision %+v", r)
	}
	cfg.MaxEvaluations = 2
	r = Record{}
	if err := greedy(context.Background(), cfg, pool, &r, evaluate); err != nil {
		t.Fatal(err)
	}
	if len(r.Selected) != 0 || r.StopReason != "EVALUATION_LIMIT" {
		t.Fatal("selected from partial round")
	}
	cfg = DefaultConfig("D")
	r = Record{}
	calls := 0
	if err := greedy(context.Background(), cfg, pool, &r, func(d []ir.BlockSpec, round int, id string) (Evaluation, error) {
		calls++
		if calls == 3 {
			return Evaluation{Trials: []Trial{{Index: 0}}}, errBudget
		}
		return evaluate(d, round, id)
	}); err != nil {
		t.Fatal(err)
	}
	if r.StopReason != "SELECTION_CPU_LIMIT" || len(r.Selected) != 0 || len(r.Evaluations) != 3 || r.Evaluations[2].Complete {
		t.Fatal("lost partial trial or accepted partial round")
	}
}

func TestFrozenEmptyLibraryRetainsBSearch(t *testing.T) {
	cfg := DefaultConfig("C")
	if cfg.Validate() != nil {
		t.Fatal("invalid default")
	}
	for _, mutate := range []func(*Config){func(c *Config) { c.MaxLibrary = 33 }, func(c *Config) { c.MaxEvaluations = 0 }, func(c *Config) { c.Variant = "A" }, func(c *Config) { c.TrialCPULimitNS = -1 }} {
		bad := cfg
		mutate(&bad)
		if bad.Validate() == nil {
			t.Fatal("accepted invalid limits")
		}
	}
	if (Score{0, 0}).Better(Score{1, 999}) || (Score{1, 20}).Better(Score{1, 20}) {
		t.Fatal("quality or strict gain rule broken")
	}
	_, pool := control(t)
	r := Record{}
	cfg.MaxLibrary = 0
	if err := greedy(context.Background(), cfg, pool, &r, func([]ir.BlockSpec, int, string) (Evaluation, error) { return Evaluation{Complete: true}, nil }); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r.Selected, []ir.BlockSpec{}) || len(r.Evaluations) != 1 {
		t.Fatal("disabled library not empty")
	}
}
