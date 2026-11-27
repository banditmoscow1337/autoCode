package library

import (
	"context"
	"encoding/json"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/banditmoscow1337/autoCode/ir"
)

func graph(t *testing.T, nodes []ir.NodeSpec) *ir.Program {
	t.Helper()
	p, err := ir.New(ir.Spec(ir.GraphSpec{Nodes: nodes, Root: len(nodes) - 1}))
	if err != nil {
		t.Fatal(err)
	}
	return p
}
func poolFor(t *testing.T, cfg Config, programs ...*ir.Program) Pool {
	t.Helper()
	sources := []solution{}
	for i, p := range programs {
		sources = append(sources, solution{string(rune('a' + i)), i, p})
	}
	p, err := extract(context.Background(), cfg, sources, "engineering_control", "fixture", len(programs))
	if err != nil {
		t.Fatal(err)
	}
	if err = checkCandidates(context.Background(), &p); err != nil {
		t.Fatal(err)
	}
	return p
}
func TestChainCutsAreCompleteAndTaskSupportIsNotOccurrences(t *testing.T) {
	nodes := []ir.NodeSpec{ir.InputNode("x")}
	for i := 0; i < 5; i++ {
		nodes = append(nodes, ir.Operation(ir.Not, i))
	}
	p := poolFor(t, DefaultConfig(), graph(t, nodes))
	if len(p.Candidates) != 4 || p.Occurrences != 10 {
		t.Fatalf("expected all 10 contiguous regions: %+v", p)
	}
	for _, c := range p.Candidates {
		if len(c.Origins) != 6-c.ExpandedOperations || c.TaskSupport != 1 || len(c.Definition.Parameters) != 1 || c.Check.CheckedInputs != 16 {
			t.Fatal(c)
		}
	}
}
func TestAlphaRenamingSharingAndDistinctTasks(t *testing.T) {
	x := graph(t, []ir.NodeSpec{ir.InputNode("x"), ir.Operation(ir.Not, 0), ir.Operation(ir.Add, 1, 0)})
	y := graph(t, []ir.NodeSpec{ir.InputNode("y"), ir.Operation(ir.Not, 0), ir.Operation(ir.Add, 1, 0)})
	p := poolFor(t, DefaultConfig(), x, y)
	if len(p.Candidates) != 1 || p.Candidates[0].TaskSupport != 2 {
		t.Fatal(p)
	}
	c := p.Candidates[0]
	if len(c.Definition.Parameters) != 1 || c.Definition.Body.Nodes[c.Definition.Body.Root].Args[1] != 0 {
		t.Fatal("lost repeated parameter identity", c)
	}
	shared := graph(t, []ir.NodeSpec{ir.InputNode("x"), ir.Operation(ir.Not, 0), ir.Operation(ir.Add, 1, 1)})
	q := poolFor(t, DefaultConfig(), shared)
	if len(q.Candidates) != 1 || q.Candidates[0].ExpandedOperations != 2 || q.Candidates[0].Definition.Body.Nodes[2].Args[0] != q.Candidates[0].Definition.Body.Nodes[2].Args[1] {
		t.Fatal("shared operation counted twice", q)
	}
	// A reordered construction and duplicate input/operation nodes normalize to
	// the same definition; two semantically equal NOT chains still have distinct
	// structural identities from other algebraic implementations.
	duplicated := graph(t, []ir.NodeSpec{ir.InputNode("y"), ir.InputNode("x"), ir.InputNode("x"), ir.Operation(ir.Not, 1), ir.Operation(ir.Not, 2), ir.Operation(ir.Add, 3, 4)})
	if got := poolFor(t, DefaultConfig(), duplicated); got.Candidates[0].StructuralDigest != q.Candidates[0].StructuralDigest {
		t.Fatal("node numbering affected identity")
	}
}
func TestNoClosedProgramsOrBooleanBoundaryAndConstantsStayLiteral(t *testing.T) {
	closed := graph(t, []ir.NodeSpec{ir.Word(1), ir.Operation(ir.Not, 0), ir.Operation(ir.Shl1, 1)})
	if p := poolFor(t, DefaultConfig(), closed); len(p.Candidates) != 0 {
		t.Fatal("accepted zero-parameter program")
	}
	tricky := graph(t, []ir.NodeSpec{ir.InputNode("x"), ir.InputNode("y"), ir.Operation(ir.Ult, 0, 1), ir.Operation(ir.Not, 0), ir.Operation(ir.Ite, 2, 3, 1)})
	cfg := DefaultConfig()
	cfg.MaxOperations = 2
	if p := poolFor(t, cfg, tricky); len(p.Candidates) != 0 {
		t.Fatal("accepted Bool boundary or three BV4 boundary values", p)
	}
	for _, literal := range []int{1, 2} {
		p := poolFor(t, cfg, graph(t, []ir.NodeSpec{ir.InputNode("x"), ir.Word(literal), ir.Operation(ir.Add, 0, 1), ir.Operation(ir.Not, 2)}))
		c := p.Candidates[0]
		if len(c.Definition.Parameters) != 1 || c.Definition.Body.Nodes[1].Value == nil || *c.Definition.Body.Nodes[1].Value != literal {
			t.Fatal("generalized literal", c)
		}
	}
}
func TestSingleOutputRejectsEscapingInternalNode(t *testing.T) {
	// NOT(x) has users in both branches. The cut {NOT,SHL1} has two exits.
	p := graph(t, []ir.NodeSpec{ir.InputNode("x"), ir.Operation(ir.Not, 0), ir.Operation(ir.Shl1, 1), ir.Operation(ir.Add, 1, 2)})
	cfg := DefaultConfig()
	cfg.MaxOperations = 2
	pool := poolFor(t, cfg, p)
	if len(pool.Candidates) != 1 || pool.Candidates[0].Definition.Body.Nodes[1].Op != ir.Shl1 {
		t.Fatal("accepted multi-exit region", pool)
	}
}
func TestBooleanBlockAndAliasedArguments(t *testing.T) {
	p := graph(t, []ir.NodeSpec{ir.InputNode("x"), ir.InputNode("y"), ir.Operation(ir.Add, 0, 1), ir.Operation(ir.Eq, 2, 1), ir.Word(1), ir.Word(0), ir.Operation(ir.Ite, 3, 4, 5)})
	pool := poolFor(t, DefaultConfig(), p)
	found := false
	for _, c := range pool.Candidates {
		if c.Definition.OutputType == ir.Bool {
			found = true
			if c.ExpandedOperations != 2 || c.Check.CheckedInputs != 256 {
				t.Fatal(c)
			}
			if _, r, err := Apply(context.Background(), p, c.Definition); err != nil || r.CheckedInputs != 256 {
				t.Fatal(r, err)
			}
		}
	}
	if !found {
		t.Fatal("no Bool-output definition")
	}
	two := graph(t, []ir.NodeSpec{ir.InputNode("x"), ir.InputNode("y"), ir.Operation(ir.Not, 0), ir.Operation(ir.Not, 1), ir.Operation(ir.Add, 2, 3)})
	q := poolFor(t, DefaultConfig(), two)
	var d ir.BlockSpec
	for _, c := range q.Candidates {
		if c.ExpandedOperations == 3 {
			d = c.Definition
		}
	}
	alias := graph(t, []ir.NodeSpec{ir.InputNode("x"), ir.Operation(ir.Not, 0), ir.Operation(ir.Add, 1, 1)})
	_, r, err := Apply(context.Background(), alias, d)
	if err != nil || r.ArgumentNodes[0] != r.ArgumentNodes[1] || r.ExpandedOperations != 2 {
		t.Fatal("aliased bindings must share after expansion", r, err)
	}
}
func TestApplyPreservesExternalUsersAndRejectsFalseParameterMatch(t *testing.T) {
	p := graph(t, []ir.NodeSpec{ir.InputNode("x"), ir.Operation(ir.Not, 0), ir.Operation(ir.Add, 1, 0)})
	d := poolFor(t, DefaultConfig(), p).Candidates[0].Definition
	external := graph(t, []ir.NodeSpec{ir.InputNode("x"), ir.Operation(ir.Not, 0), ir.Operation(ir.Add, 1, 0), ir.Operation(ir.Xor, 2, 1)})
	if _, _, err := Apply(context.Background(), external, d); err != nil {
		t.Fatal(err)
	}
	wrong := graph(t, []ir.NodeSpec{ir.InputNode("x"), ir.InputNode("y"), ir.Operation(ir.Not, 0), ir.Operation(ir.Add, 2, 1)})
	if _, _, err := Apply(context.Background(), wrong, d); err == nil || !strings.Contains(err.Error(), "NO_MATCH") {
		t.Fatal("two values matched one parameter", err)
	}
}
func TestLimitsCancellationAndEmptyPool(t *testing.T) {
	sources, _, err := controlPrograms()
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"candidates", "occurrences"} {
		cfg := DefaultConfig()
		if field == "candidates" {
			cfg.MaxCandidates = 1
		} else {
			cfg.MaxOccurrences = 1
		}
		if _, err := extract(context.Background(), cfg, sources, "engineering_control", "fixture", 2); err == nil {
			t.Fatal("silent truncation")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := extract(ctx, DefaultConfig(), nil, "training_receipts", "fixture", 5); err == nil {
		t.Fatal("cancellation ignored")
	}
	p := poolFor(t, DefaultConfig())
	if len(p.Candidates) != 0 || p.Occurrences != 0 {
		t.Fatal(p)
	}
	if _, err := DecodePool(context.Background(), jsonBytes(p)); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	cfg.MaxOperations = 7
	if cfg.Validate() == nil {
		t.Fatal("size bound ignored")
	}
}
func TestPoolReplayRejectsTampering(t *testing.T) {
	sources, _, _ := controlPrograms()
	p := poolFor(t, DefaultConfig(), sources[0].program, sources[1].program)
	if _, err := DecodePool(context.Background(), jsonBytes(p)); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Pool){
		func(p *Pool) { p.SemanticsID = "other" },
		func(p *Pool) { p.Candidates[0].Definition.Body.Nodes[0].Param = "wrong" },
		func(p *Pool) { p.Candidates[0].Check.TableDigest = "wrong" },
		func(p *Pool) { p.Candidates[0].ExpandedOperations++ },
		func(p *Pool) { p.Candidates[0].TaskSupport++ },
		func(p *Pool) { p.Candidates[0].Dependencies = []ir.BlockRef{{ID: "x", Version: "1"}} },
	} {
		var altered Pool
		if err := json.Unmarshal(jsonBytes(p), &altered); err != nil {
			t.Fatal(err)
		}
		change(&altered)
		if _, err := DecodePool(context.Background(), jsonBytes(altered)); err == nil {
			t.Fatal("tampered pool accepted")
		}
	}
}
func TestDemoTransfersAndIsDeterministic(t *testing.T) {
	a, b := filepath.Join(t.TempDir(), "a"), filepath.Join(t.TempDir(), "b")
	r, err := Demo(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	if r.DistinctTaskSupport != 2 || r.Application.CheckedInputs != 256 || r.Application.OriginalStructuralHash != r.Application.ExpandedStructuralHash {
		t.Fatal(r)
	}
	if _, err = Demo(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"corpus.json", "pool.json", "target.json", "compact.json", "expanded.json", "summary.json"} {
		x, _ := os.ReadFile(filepath.Join(a, file))
		y, _ := os.ReadFile(filepath.Join(b, file))
		if !reflect.DeepEqual(x, y) {
			t.Fatal("nondeterministic", file)
		}
	}
}
func TestExtractedRandomOccurrencesReexpandExactly(t *testing.T) {
	rng := rand.New(rand.NewSource(809))
	ops := []ir.Op{ir.Add, ir.Sub, ir.And, ir.Or, ir.Xor, ir.Not, ir.Shl1, ir.Lshr1}
	for iteration := 0; iteration < 60; iteration++ {
		nodes := []ir.NodeSpec{ir.InputNode("x"), ir.InputNode("y"), ir.Word(rng.Intn(16))}
		for i := 0; i < 7; i++ {
			op := ops[rng.Intn(len(ops))]
			sig, _, _ := ir.Signature(op)
			args := make([]int, len(sig))
			for j := range args {
				args[j] = rng.Intn(len(nodes))
			}
			nodes = append(nodes, ir.Operation(op, args...))
		}
		p := graph(t, nodes)
		pool := poolFor(t, DefaultConfig(), p)
		for _, c := range pool.Candidates {
			_, r, err := Apply(context.Background(), p, c.Definition)
			if err != nil || r.ExpandedStructuralHash != p.StructuralHash() {
				t.Fatal(iteration, c.Definition.ID, r, err)
			}
		}
	}
}
