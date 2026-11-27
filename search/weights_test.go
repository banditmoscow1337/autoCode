package search

import (
	"context"
	"reflect"
	"testing"

	"github.com/banditmoscow1337/autoCode/ir"
)

func weightedConfig() Config {
	c := DefaultConfig()
	c.Variant = "B"
	c.OperationWeights = map[ir.Op]int{}
	for _, op := range PrimitiveOrder() {
		c.OperationWeights[op] = 1
	}
	return c
}

func TestUnitBReproducesA(t *testing.T) {
	for _, name := range []string{"cegis_demo", "max_u4", "three_ops"} {
		a, err := Solve(context.Background(), fixture(t, name), DefaultConfig())
		if err != nil {
			t.Fatal(err)
		}
		b, err := Solve(context.Background(), fixture(t, name), weightedConfig())
		if err != nil {
			t.Fatal(err)
		}
		b.Config = a.Config
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("unit B differs from A: %s", name)
		}
	}
}

func TestWeightedEnumerationAgainstBruteForce(t *testing.T) {
	cfg := weightedConfig()
	cfg.MaxOperations = 2
	for i, op := range PrimitiveOrder() {
		cfg.OperationWeights[op] = 1 + i%4
	}
	e := newEnumerator(context.Background(), cfg, &Stats{})
	e.leaves = []node{e.leaves[0], e.leaves[16], e.leaves[17]}
	want := bruteKeys(t, []ir.NodeSpec{ir.Word(0), ir.InputNode("x"), ir.InputNode("y")}, e.ops, 2)
	got := map[string]bool{}
	var prev candidate
	var prevLeaves int
	mixedBucket := false
	err := e.walk(func(c candidate) error {
		if got[c.key] {
			t.Fatal("duplicate")
		}
		if prev.key != "" && (prev.cost > c.cost || prev.cost == c.cost && (prev.size > c.size || prev.size == c.size && prev.key >= c.key)) {
			t.Fatal("wrong weighted order")
		}
		p, err := ir.New(ir.Spec(c.graph))
		if err != nil {
			t.Fatal(err)
		}
		cost, leaves := 0, 0
		for _, n := range p.Compact().Spec().Nodes {
			if n.Op == ir.Input || n.Op == ir.Const {
				cost++
				leaves++
			} else {
				cost += cfg.OperationWeights[n.Op]
			}
		}
		if cost != c.cost || p.ExpandedSize() != c.size {
			t.Fatal("wrong cost/size")
		}
		if prev.cost == c.cost && prev.size == c.size && prevLeaves != leaves {
			mixedBucket = true
		}
		prev, prevLeaves = c, leaves
		got[c.key] = true
		return nil
	})
	if err != nil || !reflect.DeepEqual(want, got) || !mixedBucket {
		t.Fatalf("completeness/order: %v mixed=%v got=%d want=%d", err, mixedBucket, len(got), len(want))
	}
}

func TestWeightedSharingAndValidation(t *testing.T) {
	c := weightedConfig()
	c.OperationWeights[ir.Not] = 4
	c.OperationWeights[ir.Add] = 2
	p, err := ir.New(ir.Spec(ir.GraphSpec{Nodes: []ir.NodeSpec{ir.InputNode("x"), ir.Operation(ir.Not, 0), ir.Operation(ir.Add, 1, 0), ir.Operation(ir.Add, 1, 2)}, Root: 3}))
	if err != nil {
		t.Fatal(err)
	}
	if cost, err := c.Cost(p); err != nil || cost != 9 {
		t.Fatal(cost, err)
	}
	copy := c.Clone()
	copy.OperationWeights[ir.Not] = 1
	if c.OperationWeights[ir.Not] != 4 {
		t.Fatal("aliased weights")
	}
	for _, mutate := range []func(*Config){
		func(c *Config) { delete(c.OperationWeights, ir.Eq) },
		func(c *Config) { c.OperationWeights[ir.Add] = 0 },
		func(c *Config) { c.OperationWeights[ir.Add] = 65 },
		func(c *Config) { c.OperationWeights[ir.Op("CALL")] = 1 },
		func(c *Config) { c.Variant = "A" },
	} {
		bad := c.Clone()
		mutate(&bad)
		if bad.Validate() == nil {
			t.Fatal("accepted invalid weights")
		}
	}
	c.MaxOperations = 1
	r, err := Solve(context.Background(), fixture(t, "max_u4"), c)
	if err != nil || r.Outcome != Complete || r.Stats.TestedCandidates != 1692 {
		t.Fatal(r.Outcome, r.Stats, err)
	}
	c.MaxConstructionSteps = 1
	r, err = Solve(context.Background(), fixture(t, "max_u4"), c)
	if err != nil || r.Reason != "CONSTRUCTION_LIMIT" || r.Solution != nil {
		t.Fatal(r, err)
	}
}
