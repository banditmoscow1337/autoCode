package conformance

import (
	"context"
	"errors"
	"testing"

	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/tasks"
	"github.com/banditmoscow1337/autoCode/verify"
)

type engineFunc func(int, int) (int, error)

func (f engineFunc) Run(x, y int) (int, error) { return f(x, y) }

func TestDisagreementBlocksCandidateEvent(t *testing.T) {
	p, err := ir.New(ir.Spec(ir.GraphSpec{Nodes: []ir.NodeSpec{ir.InputNode("x"), ir.InputNode("y"), ir.Operation(ir.Add, 0, 1)}, Root: 2}))
	if err != nil {
		t.Fatal(err)
	}
	values := make([]int, 256)
	for i := range values {
		values[i] = (i/16 + i%16) % 16
	}
	task, err := tasks.New("sum", values)
	if err != nil {
		t.Fatal(err)
	}
	good := engineFunc(func(x, y int) (int, error) { return (x + y) % 16, nil })
	broken := engineFunc(func(x, y int) (int, error) {
		if x == 15 && y == 1 {
			return 15, nil
		}
		return (x + y) % 16, nil
	})
	r, err := checkWithEngines(context.Background(), p, task, broken, good)
	var d *Disagreement
	if !errors.As(err, &d) || d.X != 15 || d.Y != 1 || d.Fast != 15 || d.Reference != 0 {
		t.Fatalf("missing engine disagreement: %v", err)
	}
	if r.Event != "" || r.EngineAgreementCheckedInputs != 0 {
		t.Fatal("verification continued after engine disagreement")
	}
	r, err = Check(context.Background(), p, task)
	if err != nil || r.Event != verify.Verified || r.EngineAgreementCheckedInputs != 256 {
		t.Fatalf("normal gate failed: %+v %v", r, err)
	}
	if _, err = Check(context.Background(), p, nil); err == nil {
		t.Fatal("invalid task accepted")
	}
	if _, err = Check(context.Background(), nil, task); err == nil {
		t.Fatal("invalid candidate accepted")
	}
	if _, err = checkWithEngines(context.Background(), nil, task, good, good); err == nil {
		t.Fatal("invalid program passed final checker")
	}
}

func TestIncompleteAndInvalidComparisons(t *testing.T) {
	good := engineFunc(func(x, y int) (int, error) { return x, nil })
	bad := engineFunc(func(x, y int) (int, error) { return 0, errors.New("injected execution failure") })
	outOfRange := engineFunc(func(int, int) (int, error) { return 16, nil })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		ctx  context.Context
		a, b Engine
	}{{nil, good, good}, {context.Background(), nil, good}, {context.Background(), good, nil}, {ctx, good, good}, {context.Background(), bad, good}, {context.Background(), good, bad}, {context.Background(), outOfRange, outOfRange}} {
		r, err := Compare(tc.ctx, tc.a, tc.b)
		if err == nil || r.CheckedInputs != 0 {
			t.Fatalf("incomplete audit accepted: %v %v", r, err)
		}
	}
	ctx, cancel = context.WithCancel(context.Background())
	late := engineFunc(func(x, y int) (int, error) {
		if x == 15 && y == 15 {
			cancel()
		}
		return x, nil
	})
	if r, err := Compare(ctx, good, late); err == nil || r.CheckedInputs != 0 {
		t.Fatal("late cancellation accepted")
	}
	if _, err := Audit(context.Background(), nil); err == nil {
		t.Fatal("nil audit accepted")
	}
}
