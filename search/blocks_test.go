package search

import (
	"context"
	"reflect"
	"testing"

	"github.com/banditmoscow1337/autoCode/ir"
)

func maximumBlock() ir.BlockSpec {
	return ir.BlockSpec{ID: "maximum", Version: "1", Parameters: []string{"a", "b"}, OutputType: ir.BV4, Body: ir.GraphSpec{Nodes: []ir.NodeSpec{ir.Parameter("a"), ir.Parameter("b"), ir.Operation(ir.Ult, 0, 1), ir.Operation(ir.Ite, 2, 1, 0)}, Root: 3}}
}
func unitBConfig() Config {
	c := DefaultConfig()
	c.Variant = "B"
	c.OperationWeights = map[ir.Op]int{}
	for _, op := range PrimitiveOrder() {
		c.OperationWeights[op] = 1
	}
	return c
}

func TestEmptyLibrariesExactlyReproduceB(t *testing.T) {
	b := unitBConfig()
	b.OperationWeights[ir.Ite] = 3
	want, err := Solve(context.Background(), fixture(t, "cegis_demo"), b)
	if err != nil {
		t.Fatal(err)
	}
	for _, variant := range []string{"C", "D"} {
		c := b.Clone()
		c.Variant = variant
		got, err := Solve(context.Background(), fixture(t, "cegis_demo"), c)
		if err != nil {
			t.Fatal(err)
		}
		if c.WeightTableDigest() != b.WeightTableDigest() || string(c.LibraryJSON()) != string(b.LibraryJSON()) {
			t.Fatal("empty manifest differs from B")
		}
		got.Config.Variant = "B"
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s empty library differs from B", variant)
		}
		c.Blocks = []ir.BlockSpec{maximumBlock()}
		if !reflect.DeepEqual(c.WithoutBlocks(), b) {
			t.Fatal("ablation changed primitive search")
		}
	}
}

func TestCDSameBlocksFindMaximumAndRespectExpansion(t *testing.T) {
	c := unitBConfig()
	c.Variant = "C"
	c.MaxOperations = 2
	c.Blocks = []ir.BlockSpec{maximumBlock()}
	a, err := Solve(context.Background(), fixture(t, "max_u4"), c)
	if err != nil {
		t.Fatal(err)
	}
	if a.Outcome != Found || a.Solution == nil {
		t.Fatalf("%+v", a)
	}
	p, err := ir.New(*a.Solution)
	if err != nil {
		t.Fatal(err)
	}
	if p.ExpandedSize() != 2 || p.Compact().Spec().Nodes[p.Compact().Root()].Op != ir.Call {
		t.Fatal("expected a real two-operation macro solution")
	}
	c.Variant = "D"
	b, err := Solve(context.Background(), fixture(t, "max_u4"), c)
	if err != nil {
		t.Fatal(err)
	}
	b.Config.Variant = "C"
	if !reflect.DeepEqual(a, b) {
		t.Fatal("C/D differ with the same library")
	}
	c.MaxOperations = 1
	r, err := Solve(context.Background(), fixture(t, "max_u4"), c)
	if err != nil {
		t.Fatal(err)
	}
	if r.Outcome != Complete || r.Solution != nil {
		t.Fatal("macro hid the expanded size bound")
	}
	copy := c.Clone()
	copy.Blocks[0].Body.Nodes[2].Args[0] = 1
	if c.Blocks[0].Body.Nodes[2].Args[0] != 0 {
		t.Fatal("mutable library alias")
	}
	for _, mutate := range []func(*Config){
		func(c *Config) { c.Variant = "B" },
		func(c *Config) { c.Blocks = append(c.Blocks, c.Blocks[0]) },
		func(c *Config) { c.Blocks[0].Body.Nodes = append(c.Blocks[0].Body.Nodes, ir.Word(1)) },
		func(c *Config) { c.Blocks[0].Body.Nodes[2].Args[0] = 999 },
	} {
		bad := c.Clone()
		mutate(&bad)
		if bad.Validate() == nil {
			t.Fatal("accepted invalid library")
		}
	}
}

// Independent oracle permits arbitrary topological order and disconnected
// nodes. IR canonicalization, not the enumerator's frontier rules, deduplicates.
func TestMacroEnumerationMatchesBruteForce(t *testing.T) {
	c := unitBConfig()
	c.Variant = "C"
	c.MaxOperations = 2
	c.Blocks = []ir.BlockSpec{{ID: "shift_not", Version: "1", Parameters: []string{"a"}, OutputType: ir.BV4, Body: ir.GraphSpec{Nodes: []ir.NodeSpec{ir.Parameter("a"), ir.Operation(ir.Shl1, 0), ir.Operation(ir.Not, 1)}, Root: 2}}}
	e := newEnumerator(context.Background(), c, &Stats{})
	e.leaves = []node{e.leaves[0], e.leaves[16]}
	e.ops = []ir.Op{ir.Add, ir.Not}
	e.alphabet = e.symbols()
	want := map[string]bool{}
	add := func(nodes []ir.NodeSpec, root int) {
		p, err := ir.New(ir.Spec(ir.GraphSpec{Nodes: nodes, Root: root}, c.Blocks...))
		if err != nil {
			t.Fatal(err)
		}
		if p.ExpandedSize() <= c.MaxOperations {
			k, _ := p.CompactKey(c.MaxKeyBytes)
			want[string(k)] = true
		}
	}
	leaves := []ir.NodeSpec{ir.Word(0), ir.InputNode("x")}
	for i := range leaves {
		add(leaves, i)
	}
	var grow func([]ir.NodeSpec, int)
	grow = func(nodes []ir.NodeSpec, left int) {
		if left == 0 {
			return
		}
		for _, kind := range []string{"add", "not", "call"} {
			for a := range nodes {
				bs := []int{0}
				if kind == "add" {
					bs = make([]int, len(nodes))
					for i := range bs {
						bs[i] = i
					}
				}
				for _, b := range bs {
					var n ir.NodeSpec
					switch kind {
					case "add":
						n = ir.Operation(ir.Add, a, b)
					case "not":
						n = ir.Operation(ir.Not, a)
					case "call":
						n = ir.CallNode(ir.BlockRef{ID: "shift_not", Version: "1"}, ir.BV4, a)
					}
					next := append(append([]ir.NodeSpec{}, nodes...), n)
					add(next, len(next)-1)
					grow(next, left-1)
				}
			}
		}
	}
	grow(leaves, 2)
	got := map[string]bool{}
	var last candidate
	err := e.walk(func(v candidate) error {
		if got[v.key] {
			t.Fatal("duplicate")
		}
		got[v.key] = true
		if last.key != "" && (last.cost > v.cost || last.cost == v.cost && !candidateLess(last, v)) {
			t.Fatal("wrong expanded-size priority")
		}
		p, err := ir.New(ir.Spec(v.graph, c.Blocks...))
		if err != nil {
			t.Fatal(err)
		}
		cost, _ := c.Cost(p)
		key, _ := p.CompactKey(c.MaxKeyBytes)
		if cost != v.cost || p.ExpandedSize() != v.size || string(key) != v.key {
			t.Fatal("incorrect macro metadata")
		}
		last = v
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("enumeration differs: got %d want %d", len(got), len(want))
	}
}
