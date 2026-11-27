package verify_test

import (
	"context"
	"errors"
	"testing"

	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/tasks"
	"github.com/banditmoscow1337/autoCode/verify"
)

func spec(nodes ...ir.NodeSpec) ir.ProgramSpec {
	return ir.Spec(ir.GraphSpec{Nodes: nodes, Root: len(nodes) - 1})
}
func taskFor(t *testing.T, id string, f func(int, int) int) *tasks.Task {
	t.Helper()
	out := make([]int, 256)
	for x := 0; x < 16; x++ {
		for y := 0; y < 16; y++ {
			out[16*x+y] = f(x, y)
		}
	}
	task, err := tasks.New(id, out)
	if err != nil {
		t.Fatal(err)
	}
	return task
}
func sumSpec() ir.ProgramSpec {
	return spec(ir.InputNode("x"), ir.InputNode("y"), ir.Operation(ir.Add, 0, 1))
}
func sumTask(t *testing.T) *tasks.Task {
	return taskFor(t, "sum", func(x, y int) int { return (x + y) % 16 })
}
func reason(t *testing.T, err error, want string) {
	t.Helper()
	var e *verify.Failure
	if !errors.As(err, &e) || e.Reason != want {
		t.Fatalf("want %s got %v", want, err)
	}
}

func TestVerifyCompleteTable(t *testing.T) {
	s := sumSpec()
	task := sumTask(t)
	p, err := ir.New(s)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := p.Encode()
	for _, check := range []func() (verify.Result, error){
		func() (verify.Result, error) { return verify.Check(context.Background(), s, task) },
		func() (verify.Result, error) { return verify.CheckJSON(context.Background(), data, task) },
		func() (verify.Result, error) { return verify.CheckProgram(context.Background(), p, task) },
	} {
		r, err := check()
		if err != nil {
			t.Fatal(err)
		}
		if r.Event != verify.Verified || r.CheckedInputs != 256 || r.Counterexample != nil || r.CandidateID != p.StructuralHash() || r.ExpandedSize != 1 || r.TaskID != "sum" {
			t.Fatalf("bad result: %+v", r)
		}
		digest, _ := task.Digest()
		if r.TaskDigest != digest {
			t.Fatal("task digest")
		}
	}
}

func TestFiveDeliberatelyWrongCandidates(t *testing.T) {
	maxTask := taskFor(t, "max_u4", func(x, y int) int { return max(x, y) })
	cases := []struct {
		name string
		s    ir.ProgramSpec
		task *tasks.Task
		want verify.Counterexample
	}{
		{"min_instead_of_max", spec(ir.InputNode("x"), ir.InputNode("y"), ir.Operation(ir.Ult, 0, 1), ir.Operation(ir.Ite, 2, 0, 1)), maxTask, verify.Counterexample{X: 0, Y: 1, Index: 1, Expected: 1, Actual: 0}},
		{"or_instead_of_add", spec(ir.InputNode("x"), ir.InputNode("y"), ir.Operation(ir.Or, 0, 1)), sumTask(t), verify.Counterexample{X: 1, Y: 1, Index: 17, Expected: 2, Actual: 1}},
		{"right_instead_of_left", spec(ir.InputNode("x"), ir.Operation(ir.Lshr1, 0)), taskFor(t, "shift", func(x, y int) int { return (2 * x) % 16 }), verify.Counterexample{X: 1, Y: 0, Index: 16, Expected: 2, Actual: 0}},
		{"add_instead_of_sub", sumSpec(), taskFor(t, "sub", func(x, y int) int { return (x - y + 16) % 16 }), verify.Counterexample{X: 0, Y: 1, Index: 1, Expected: 15, Actual: 1}},
		{"signed_instead_of_unsigned", spec(ir.InputNode("x"), ir.InputNode("y"), ir.Word(8), ir.Operation(ir.Xor, 0, 2), ir.Operation(ir.Xor, 1, 2), ir.Operation(ir.Ult, 3, 4), ir.Operation(ir.Ite, 5, 1, 0)), maxTask, verify.Counterexample{X: 0, Y: 8, Index: 8, Expected: 8, Actual: 0}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, err := verify.Check(context.Background(), tc.s, tc.task)
			if err != nil {
				t.Fatal(err)
			}
			if r.Event != verify.Refuted || r.Counterexample == nil || *r.Counterexample != tc.want || r.CheckedInputs != tc.want.Index+1 {
				t.Fatalf("unexpected refutation: %+v %+v", r, r.Counterexample)
			}
		})
	}
}

func TestFirstAndLastCounterexamples(t *testing.T) {
	for _, indices := range [][]int{{3, 16, 255}, {255}} {
		out := make([]int, 256)
		for i := range out {
			out[i] = (i/16 + i%16) % 16
		}
		for _, i := range indices {
			out[i] = (out[i] + 1) % 16
		}
		task, err := tasks.New("changed_table", out)
		if err != nil {
			t.Fatal(err)
		}
		r, err := verify.Check(context.Background(), sumSpec(), task)
		if err != nil {
			t.Fatal(err)
		}
		if r.Event != verify.Refuted || r.Counterexample.Index != indices[0] || r.CheckedInputs != indices[0]+1 {
			t.Fatalf("not first lexicographic mismatch: %+v", r)
		}
	}
}

func TestMalformedAndOversizedCandidatesNeverExecute(t *testing.T) {
	bad := sumSpec()
	bad.Graph.Root = 0
	bad.Graph.Nodes[2].Args[0] = 2
	_, err := verify.Check(context.Background(), bad, sumTask(t))
	reason(t, err, verify.InvalidCandidate)
	_, err = verify.CheckJSON(context.Background(), []byte(`{"graph":null}`), sumTask(t))
	reason(t, err, verify.InvalidCandidate)
	large := []ir.NodeSpec{ir.Parameter("a")}
	for i := 0; i < 13; i++ {
		large = append(large, ir.Operation(ir.Shl1, i))
	}
	b := ir.BlockSpec{ID: "large", Version: "1", Parameters: []string{"a"}, OutputType: ir.BV4, Body: ir.GraphSpec{Nodes: large, Root: 13}}
	s := spec(ir.InputNode("x"), ir.CallNode(ir.BlockRef{ID: "large", Version: "1"}, ir.BV4, 0))
	s.Blocks = []ir.BlockSpec{b}
	r, err := verify.Check(context.Background(), s, taskFor(t, "zero", func(int, int) int { return 0 }))
	reason(t, err, verify.InvalidCandidate)
	if r.Event != "" {
		t.Fatal("oversized constant-zero function was accepted")
	}
	for _, p := range []*ir.Program{nil, {}} {
		_, err = verify.CheckProgram(context.Background(), p, sumTask(t))
		reason(t, err, verify.InvalidCandidate)
	}
	for _, task := range []*tasks.Task{nil, {}} {
		_, err = verify.Check(context.Background(), sumSpec(), task)
		reason(t, err, verify.InvalidTask)
	}
}

func TestIncompleteVerificationNeverReturnsAnEvent(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r, err := verify.Check(ctx, sumSpec(), sumTask(t))
	reason(t, err, verify.Inconclusive)
	if r.Event != "" {
		t.Fatal("cancelled check returned an event")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatal("lost cancellation cause")
	}
	// Cancellation at the last post-evaluation check must also block acceptance.
	late := &cancelAfter{Context: context.Background(), limit: 512}
	r, err = verify.Check(late, sumSpec(), sumTask(t))
	reason(t, err, verify.Inconclusive)
	if r.Event != "" {
		t.Fatal("late cancellation returned verified")
	}
	_, err = verify.Check(nil, sumSpec(), sumTask(t))
	reason(t, err, verify.InvalidConfiguration)
}

type cancelAfter struct {
	context.Context
	calls, limit int
}

func (c *cancelAfter) Err() error {
	c.calls++
	if c.calls >= c.limit {
		return context.Canceled
	}
	return nil
}
