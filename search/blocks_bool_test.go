package search

import (
	"context"
	"testing"

	"github.com/banditmoscow1337/autoCode/ir"
)

func TestBoolBlockCanFeedITEAndExpandedSharingIsCounted(t *testing.T) {
	c := weightedConfig()
	c.Variant = "C"
	c.MaxOperations = 3
	c.Blocks = []ir.BlockSpec{{ID: "shift_less", Version: "1", Parameters: []string{"a", "b"}, OutputType: ir.Bool, Body: ir.GraphSpec{Nodes: []ir.NodeSpec{ir.Parameter("a"), ir.Operation(ir.Shl1, 0), ir.Parameter("b"), ir.Operation(ir.Ult, 1, 2)}, Root: 3}}}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	e := newEnumerator(context.Background(), c, &Stats{})
	e.leaves = []node{e.leaves[16], e.leaves[17]}
	e.ops = []ir.Op{ir.Ite}
	e.alphabet = e.symbols()
	nodes := []ir.NodeSpec{ir.InputNode("x"), ir.InputNode("y"), ir.CallNode(ir.BlockRef{ID: "shift_less", Version: "1"}, ir.Bool, 0, 1), ir.Operation(ir.Ite, 2, 1, 0)}
	want, err := ir.New(ir.Spec(ir.GraphSpec{Nodes: nodes, Root: 3}, c.Blocks...))
	if err != nil {
		t.Fatal(err)
	}
	key, _ := want.CompactKey(c.MaxKeyBytes)
	seen := false
	if err = e.walk(func(v candidate) error {
		if v.key == string(key) {
			seen = true
			if v.size != 3 {
				t.Fatal("incorrect Bool expansion size")
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !seen {
		t.Fatal("Bool macro not usable as ITE argument")
	}
	// A body using one primitive both directly and through the call must
	// count the shared primitive once after substitution, not add body costs.
	d := ir.BlockSpec{ID: "double_shift", Version: "1", Parameters: []string{"a"}, OutputType: ir.BV4, Body: ir.GraphSpec{Nodes: []ir.NodeSpec{ir.Parameter("a"), ir.Operation(ir.Shl1, 0), ir.Operation(ir.Shl1, 1)}, Root: 2}}
	p, err := ir.New(ir.Spec(ir.GraphSpec{Nodes: []ir.NodeSpec{ir.InputNode("x"), ir.Operation(ir.Shl1, 0), ir.CallNode(ir.BlockRef{ID: d.ID, Version: d.Version}, ir.BV4, 0), ir.Operation(ir.Xor, 1, 2)}, Root: 3}, d))
	if err != nil {
		t.Fatal(err)
	}
	if p.ExpandedSize() != 3 {
		t.Fatal("shared primitive expansion counted more than once")
	}
}
