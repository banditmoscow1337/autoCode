package conformance_test

import (
	"context"
	"testing"

	"github.com/banditmoscow1337/autoCode/conformance"
	"github.com/banditmoscow1337/autoCode/ir"
)

// Every fuzz input generates a well-typed candidate within the bound, rather
// than spending most iterations on rejecting malformed encodings.
func FuzzEvaluatorAgreement(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10})
	f.Add([]byte{255, 8, 13, 21, 34, 55})
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		ops := []ir.Op{ir.Add, ir.Sub, ir.And, ir.Or, ir.Xor, ir.Not, ir.Shl1, ir.Lshr1, ir.Eq, ir.Ult, ir.Ite}
		nodes := []ir.NodeSpec{ir.InputNode("x"), ir.InputNode("y"), ir.Word(0), ir.Operation(ir.Eq, 0, 1)}
		byType := map[ir.Type][]int{ir.BV4: {0, 1, 2}, ir.Bool: {3}}
		for i, b := range data[:min(len(data), 10)] {
			op := ops[int(b)%len(ops)]
			inputs, output, _ := ir.Signature(op)
			args := []int{}
			for j, typ := range inputs {
				pool := byType[typ]
				args = append(args, pool[(int(b)+i+j*7)%len(pool)])
			}
			nodes = append(nodes, ir.Operation(op, args...))
			byType[output] = append(byType[output], len(nodes)-1)
		}
		pool := byType[ir.BV4]
		p, err := ir.New(ir.Spec(ir.GraphSpec{Nodes: nodes, Root: pool[len(pool)-1]}))
		if err != nil {
			t.Fatal(err)
		}
		r, err := conformance.Audit(context.Background(), p)
		if err != nil || r.CheckedInputs != 256 {
			t.Fatalf("engine mismatch: %v", err)
		}
	})
}
