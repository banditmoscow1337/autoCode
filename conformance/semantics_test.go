package conformance_test

import (
	"context"
	"encoding/json"
	"math/rand"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/banditmoscow1337/autoCode/conformance"
	"github.com/banditmoscow1337/autoCode/eval"
	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/verify"
)

func makeProgram(t *testing.T, nodes []ir.NodeSpec, blocks ...ir.BlockSpec) *ir.Program {
	t.Helper()
	p, err := ir.New(ir.Spec(ir.GraphSpec{Nodes: nodes, Root: len(nodes) - 1}, blocks...))
	if err != nil {
		t.Fatal(err)
	}
	return p
}
func engines(t *testing.T, p *ir.Program) (*eval.Evaluator, *verify.Interpreter) {
	t.Helper()
	f, err := eval.Compile(p)
	if err != nil {
		t.Fatal(err)
	}
	r, err := verify.Compile(p)
	if err != nil {
		t.Fatal(err)
	}
	return f, r
}
func checkPair(t *testing.T, f *eval.Evaluator, r *verify.Interpreter, x, y, want int) {
	t.Helper()
	a, err := f.Run(x, y)
	if err != nil {
		t.Fatal(err)
	}
	b, err := r.Run(x, y)
	if err != nil {
		t.Fatal(err)
	}
	if a != want || b != want {
		t.Fatalf("(%d,%d): fast=%d reference=%d expected=%d", x, y, a, b, want)
	}
}
func primitive(t *testing.T, op ir.Op, condition bool) *ir.Program {
	n := []ir.NodeSpec{ir.InputNode("x"), ir.InputNode("y")}
	args, result, _ := ir.Signature(op)
	if op == ir.Ite {
		// Explicit Bool creation; never cast a numeric leaf to Bool.
		n = append(n, ir.Word(0), ir.Word(1))
		other := 3
		if condition {
			other = 2
		}
		n = append(n, ir.Operation(ir.Eq, 2, other), ir.Operation(ir.Ite, 4, 0, 1))
	} else if len(args) == 1 {
		n = append(n, ir.Operation(op, 0))
	} else {
		n = append(n, ir.Operation(op, 0, 1))
	}
	if result == ir.Bool {
		n = append(n, ir.Word(1), ir.Word(0), ir.Operation(ir.Ite, 2, 3, 4))
	}
	return makeProgram(t, n)
}

func TestAll2352PrimitiveInputs(t *testing.T) {
	count := 0
	binary := []struct {
		op   ir.Op
		want func(int, int) int
	}{
		{ir.Add, func(a, b int) int { return (a + b) % 16 }},
		{ir.Sub, func(a, b int) int {
			v := a - b
			if v < 0 {
				v += 16
			}
			return v
		}},
		{ir.And, func(a, b int) int { return a & b }},
		{ir.Or, func(a, b int) int { return a | b }},
		{ir.Xor, func(a, b int) int { return a ^ b }},
		{ir.Eq, func(a, b int) int {
			if a == b {
				return 1
			}
			return 0
		}},
		{ir.Ult, func(a, b int) int {
			if a < b {
				return 1
			}
			return 0
		}},
	}
	for _, tc := range binary {
		t.Run(string(tc.op), func(t *testing.T) {
			f, r := engines(t, primitive(t, tc.op, false))
			for a := 0; a < 16; a++ {
				for b := 0; b < 16; b++ {
					checkPair(t, f, r, a, b, tc.want(a, b))
					count++
				}
			}
		})
	}
	unary := []struct {
		op   ir.Op
		want func(int) int
	}{{ir.Not, func(a int) int { return 15 - a }}, {ir.Shl1, func(a int) int { return (2 * a) % 16 }}, {ir.Lshr1, func(a int) int { return a / 2 }}}
	for _, tc := range unary {
		t.Run(string(tc.op), func(t *testing.T) {
			f, r := engines(t, primitive(t, tc.op, false))
			for a := 0; a < 16; a++ {
				checkPair(t, f, r, a, 0, tc.want(a))
				count++
			}
		})
	}
	for _, condition := range []bool{false, true} {
		f, r := engines(t, primitive(t, ir.Ite, condition))
		for a := 0; a < 16; a++ {
			for b := 0; b < 16; b++ {
				want := b
				if condition {
					want = a
				}
				checkPair(t, f, r, a, b, want)
				count++
			}
		}
	}
	if count != 2352 {
		t.Fatal(count)
	}
	t.Logf("Checked %d primitive operand valuations against independent expected values", count)
}

func TestProtocolBoundaryExamples(t *testing.T) {
	data, err := os.ReadFile("../protocol/protocol.json")
	if err != nil {
		t.Fatal(err)
	}
	var contract struct {
		Conformance struct {
			Operations []struct {
				Op       ir.Op `json:"op"`
				Args     []any `json:"args"`
				Expected any   `json:"expected"`
			} `json:"operation_cases"`
		} `json:"conformance"`
	}
	if err = json.Unmarshal(data, &contract); err != nil {
		t.Fatal(err)
	}
	for _, tc := range contract.Conformance.Operations {
		condition := false
		a, b := 0, 0
		if tc.Op == ir.Ite {
			condition = tc.Args[0].(bool)
			a = int(tc.Args[1].(float64))
			b = int(tc.Args[2].(float64))
		} else {
			a = int(tc.Args[0].(float64))
			if len(tc.Args) > 1 {
				b = int(tc.Args[1].(float64))
			}
		}
		want := 0
		if flag, ok := tc.Expected.(bool); ok {
			if flag {
				want = 1
			}
		} else {
			want = int(tc.Expected.(float64))
		}
		f, r := engines(t, primitive(t, tc.Op, condition))
		checkPair(t, f, r, a, b, want)
	}
	if len(contract.Conformance.Operations) != 33 {
		t.Fatal("boundary fixture count changed")
	}
}

func TestExamplesAndRoundTrips(t *testing.T) {
	for _, name := range []string{"add.json", "shared_macro.json", "max_u4.json", "nested_blocks.json"} {
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("../examples", name))
			if err != nil {
				t.Fatal(err)
			}
			p, err := ir.Decode(data)
			if err != nil {
				t.Fatal(err)
			}
			agreement, err := conformance.Audit(context.Background(), p)
			if err != nil || agreement.CheckedInputs != 256 {
				t.Fatalf("audit %v %v", agreement, err)
			}
			encoded, _ := p.Encode()
			q, err := ir.Decode(encoded)
			if err != nil {
				t.Fatal(err)
			}
			f, r := engines(t, q)
			for x := 0; x < 16; x++ {
				for y := 0; y < 16; y++ {
					want := 0
					switch name {
					case "add.json":
						want = (x + y) % 16
					case "shared_macro.json":
						want = (4 * x) % 16
					case "max_u4.json":
						want = max(x, y)
					case "nested_blocks.json":
						want = (2 * max(x, y)) % 16
					}
					checkPair(t, f, r, x, y, want)
				}
			}
		})
	}
}

func TestGeneratedGraphsAgreeOnAllInputs(t *testing.T) {
	rng := rand.New(rand.NewSource(29))
	ops := []ir.Op{ir.Add, ir.Sub, ir.And, ir.Or, ir.Xor, ir.Not, ir.Shl1, ir.Lshr1, ir.Eq, ir.Ult, ir.Ite}
	for trial := 0; trial < 200; trial++ {
		nodes := []ir.NodeSpec{ir.InputNode("x"), ir.InputNode("y"), ir.Word(rng.Intn(16)), ir.Operation(ir.Eq, 0, 1)}
		byType := map[ir.Type][]int{ir.BV4: {0, 1, 2}, ir.Bool: {3}}
		for j := 0; j < 10; j++ {
			op := ops[rng.Intn(len(ops))]
			inputs, output, _ := ir.Signature(op)
			args := []int{}
			for _, typ := range inputs {
				pool := byType[typ]
				args = append(args, pool[rng.Intn(len(pool))])
			}
			nodes = append(nodes, ir.Operation(op, args...))
			byType[output] = append(byType[output], len(nodes)-1)
		}
		pool := byType[ir.BV4]
		root := pool[rng.Intn(len(pool))]
		p, err := ir.New(ir.Spec(ir.GraphSpec{Nodes: nodes, Root: root}))
		if err != nil {
			t.Fatal(err)
		}
		a, err := conformance.Audit(context.Background(), p)
		if err != nil || a.CheckedInputs != 256 {
			t.Fatalf("trial %d: %v", trial, err)
		}
	}
}

func TestInvalidInputsProgramsAndIsolation(t *testing.T) {
	for _, p := range []*ir.Program{nil, {}, mustOversized(t)} {
		if _, err := eval.Compile(p); err == nil {
			t.Fatal("fast accepts invalid program")
		}
		if _, err := verify.Compile(p); err == nil {
			t.Fatal("reference accepts invalid program")
		}
	}
	f, r := engines(t, primitive(t, ir.Add, false))
	for _, pair := range [][2]int{{-1, 0}, {16, 0}, {0, -1}, {0, 16}, {1 << 30, 0}} {
		if _, err := f.Run(pair[0], pair[1]); err == nil {
			t.Fatal("fast truncates input")
		}
		if _, err := r.Run(pair[0], pair[1]); err == nil {
			t.Fatal("reference truncates input")
		}
	}
	var emptyF *eval.Evaluator
	var emptyR *verify.Interpreter
	if _, err := emptyF.Run(0, 0); err == nil {
		t.Fatal("nil fast")
	}
	if _, err := emptyR.Run(0, 0); err == nil {
		t.Fatal("nil reference")
	}
	if _, err := (&eval.Evaluator{}).Run(0, 0); err == nil {
		t.Fatal("zero fast")
	}
	if _, err := (&verify.Interpreter{}).Run(0, 0); err == nil {
		t.Fatal("zero reference")
	}
	table, err := f.Table()
	if err != nil {
		t.Fatal(err)
	}
	for x := 0; x < 16; x++ {
		for y := 0; y < 16; y++ {
			if int(table[16*x+y]) != (x+y)%16 {
				t.Fatal("table index")
			}
		}
	}
	table[0] = 15
	again, _ := f.Table()
	if again[0] != 0 {
		t.Fatal("mutable table cache")
	}
	if _, err := emptyF.Table(); err == nil {
		t.Fatal("nil table evaluator")
	}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for x := 0; x < 16; x++ {
				for y := 0; y < 16; y++ {
					a, e := f.Run(x, y)
					b, e2 := r.Run(x, y)
					if e != nil || e2 != nil || a != (x+y)%16 || b != a {
						t.Error("state leaked across calls")
					}
				}
			}
		}()
	}
	wg.Wait()
}
func mustOversized(t *testing.T) *ir.Program {
	nodes := []ir.NodeSpec{ir.InputNode("x")}
	for i := 0; i < 13; i++ {
		nodes = append(nodes, ir.Operation(ir.Shl1, i))
	}
	return makeProgram(t, nodes)
}
