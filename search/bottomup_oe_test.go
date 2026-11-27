package search

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/banditmoscow1337/autoCode/conformance"
	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/tasks"
)

func bottomUpConfig(maxOps int) Config {
	cfg := DefaultConfig()
	cfg.GrammarID = GrammarIDBottomUpOE
	cfg.MaxOperations = maxOps
	cfg.MaxCandidates = 200000
	cfg.MaxConstructionSteps = 20000000
	cfg.MaxBufferedCandidates = 50000
	return cfg
}

func TestBottomUpOESolvesAllStage4ControlsDeterministically(t *testing.T) {
	names := []string{"constant7", "identity_x", "identity_y", "not_x", "add", "sub", "shl1", "xor_xy", "shift_sum", "max_u4", "three_ops", "cegis_demo"}
	for _, name := range names {
		raw, err := os.ReadFile(filepath.Join("..", "examples", "tasks", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		task, err := tasks.Decode(raw)
		if err != nil {
			t.Fatal(err)
		}
		cfg := bottomUpConfig(4)
		r1, err := Solve(context.Background(), task, cfg)
		if err != nil || r1.Outcome != Found || r1.Solution == nil {
			t.Fatalf("%s failed: outcome=%s reason=%s err=%v", name, r1.Outcome, r1.Reason, err)
		}
		p, err := ir.New(*r1.Solution)
		if err != nil {
			t.Fatal(err)
		}
		checked, err := conformance.Check(context.Background(), p, task)
		if err != nil || checked.Event != "CANDIDATE_VERIFIED" || checked.CheckedInputs != 256 {
			t.Fatalf("%s verification failed: %+v %v", name, checked, err)
		}
		r2, err := Solve(context.Background(), task, cfg)
		if err != nil || r1.CandidateOrderDigest != r2.CandidateOrderDigest {
			t.Fatalf("%s non-deterministic digest", name)
		}
	}
}

func TestBottomUpOESolvesFourOpAbsDiffFast(t *testing.T) {
	// abs_diff(x, y) = ITE(ULT(x, y), SUB(y, x), SUB(x, y)) (4 ops).
	// Naive enumeration cannot reach this in seconds.
	outputs := make([]int, 256)
	for x := 0; x < 16; x++ {
		for y := 0; y < 16; y++ {
			diff := x - y
			if x < y {
				diff = y - x
			}
			outputs[16*x+y] = diff
		}
	}
	task, err := tasks.New("stage10/test/abs_diff", outputs)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r, err := Solve(ctx, task, bottomUpConfig(4))
	if err != nil || r.Outcome != Found || r.Solution == nil {
		t.Fatalf("failed 4-op abs_diff task: outcome=%s reason=%s stats=%+v err=%v", r.Outcome, r.Reason, r.Stats, err)
	}
	p, err := ir.New(*r.Solution)
	if err != nil {
		t.Fatal(err)
	}
	if p.ExpandedSize() > 4 {
		t.Fatalf("exceeded max_operations: %d", p.ExpandedSize())
	}
}

func TestBottomUpOEUsesLibraryBlockAndMatchesBWhenEmpty(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "examples", "tasks", "max_u4.json"))
	if err != nil {
		t.Fatal(err)
	}
	task, err := tasks.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	unitWeights := map[ir.Op]int{}
	for _, op := range PrimitiveOrder() {
		unitWeights[op] = 1
	}
	bCfg := bottomUpConfig(3)
	bCfg.Variant = "B"
	bCfg.OperationWeights = unitWeights
	rb, err := Solve(context.Background(), task, bCfg)
	if err != nil || rb.Outcome != Found {
		t.Fatalf("B failed: %+v %v", rb, err)
	}

	cEmpty := bCfg.Clone()
	cEmpty.Variant = "C"
	rcEmpty, err := Solve(context.Background(), task, cEmpty)
	if err != nil || rcEmpty.Outcome != Found || rcEmpty.CandidateOrderDigest != rb.CandidateOrderDigest {
		t.Fatalf("empty C diverged from B")
	}

	maxBlock := ir.BlockSpec{
		ID:         "b_max",
		Version:    "1",
		Parameters: []string{"p0", "p1"},
		OutputType: ir.BV4,
		Body: ir.GraphSpec{
			Nodes: []ir.NodeSpec{
				ir.Parameter("p0"),
				ir.Parameter("p1"),
				ir.Operation(ir.Ult, 0, 1),
				ir.Operation(ir.Ite, 2, 1, 0),
			},
			Root: 3,
		},
	}
	cWithBlock := bCfg.Clone()
	cWithBlock.Variant = "C"
	cWithBlock.Blocks = []ir.BlockSpec{maxBlock}
	rc, err := Solve(context.Background(), task, cWithBlock)
	if err != nil || rc.Outcome != Found || rc.Solution == nil {
		t.Fatalf("C with max block failed: %+v %v", rc, err)
	}
	usedCall := false
	for _, n := range rc.Solution.Graph.Nodes {
		if n.Op == ir.Call {
			usedCall = true
		}
	}
	if !usedCall {
		t.Fatalf("expected C to use CALL(b_max), got %+v", rc.Solution.Graph.Nodes)
	}
	if rc.Stats.TestedCandidates >= rb.Stats.TestedCandidates {
		t.Fatalf("expected block to reduce tested candidates: C=%d B=%d", rc.Stats.TestedCandidates, rb.Stats.TestedCandidates)
	}
}

func TestBottomUpOEGrammarCompleteAndStops(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "examples", "tasks", "add.json"))
	if err != nil {
		t.Fatal(err)
	}
	task, err := tasks.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	r, err := Solve(context.Background(), task, bottomUpConfig(0))
	if err != nil || r.Outcome != Complete {
		t.Fatalf("expected GRAMMAR_COMPLETE for 0 ops on add, got %s %s %v", r.Outcome, r.Reason, err)
	}
	lim := bottomUpConfig(3)
	lim.MaxCandidates = 5
	r, err = Solve(context.Background(), task, lim)
	if err != nil || r.Outcome != Stopped || r.Reason != "CANDIDATE_LIMIT" {
		t.Fatalf("expected CANDIDATE_LIMIT, got %s %s %v", r.Outcome, r.Reason, err)
	}
}
