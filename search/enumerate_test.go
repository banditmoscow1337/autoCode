package search

import (
	"context"
	"reflect"
	"testing"

	"github.com/banditmoscow1337/autoCode/ir"
)

// The comparison oracle deliberately permits all topological numberings,
// disconnected nodes, and repeated structures. The existing IR normalizes it.
// It does not reuse enumerator depth/frontier/canonical-order logic.
func bruteKeys(t *testing.T, leaves []ir.NodeSpec, ops []ir.Op, maxOps int) map[string]bool {
	t.Helper()
	keys := map[string]bool{}
	add := func(nodes []ir.NodeSpec, root int) {
		p, err := ir.New(ir.Spec(ir.GraphSpec{Nodes: nodes, Root: root}))
		if err != nil {
			t.Fatal(err)
		}
		k, err := p.CompactKey(1 << 20)
		if err != nil {
			t.Fatal(err)
		}
		keys[string(k)] = true
	}
	for i := range leaves {
		add(leaves, i)
	}
	var grow func([]ir.NodeSpec, int)
	grow = func(nodes []ir.NodeSpec, left int) {
		if left == 0 {
			return
		}
		for _, op := range ops {
			sig, typ, _ := ir.Signature(op)
			var args [3]int
			var choose func(int)
			choose = func(i int) {
				if i == len(sig) {
					next := append(append([]ir.NodeSpec(nil), nodes...), ir.Operation(op, args[:len(sig)]...))
					if typ == ir.BV4 {
						add(next, len(next)-1)
					}
					grow(next, left-1)
					return
				}
				for id, n := range nodes {
					if n.Type == sig[i] {
						args[i] = id
						choose(i + 1)
					}
				}
			}
			choose(0)
		}
	}
	grow(leaves, maxOps)
	return keys
}

func TestEnumeratorMatchesIndependentBruteForce(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxOperations = 2
	e := newEnumerator(context.Background(), cfg, &Stats{})
	e.leaves = []node{e.leaves[0], e.leaves[16], e.leaves[17]}
	want := bruteKeys(t, []ir.NodeSpec{ir.Word(0), ir.InputNode("x"), ir.InputNode("y")}, e.ops, 2)
	got := map[string]bool{}
	var previous candidate
	err := e.walk(func(c candidate) error {
		if got[c.key] {
			t.Fatalf("duplicate %s", c.key)
		}
		if previous.key != "" && (previous.cost > c.cost || previous.cost == c.cost && (previous.size > c.size || previous.size == c.size && previous.key >= c.key)) {
			t.Fatal("not in protocol order")
		}
		p, err := ir.New(ir.Spec(c.graph))
		if err != nil {
			t.Fatal(err)
		}
		key, err := p.CompactKey(1 << 20)
		if err != nil {
			t.Fatal(err)
		}
		if string(key) != c.key || p.Compact().Len() != c.cost || p.ExpandedSize() != c.size {
			t.Fatal("incorrect metadata")
		}
		got[c.key] = true
		previous = c
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		for k := range want {
			if !got[k] {
				t.Errorf("missing %s", k)
			}
		}
		for k := range got {
			if !want[k] {
				t.Errorf("extra %s", k)
			}
		}
		t.FailNow()
	}
	t.Logf("matched %d unique typed DAGs", len(got))
}

func TestOneOperationFullGrammarCount(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxOperations = 1
	e := newEnumerator(context.Background(), cfg, &Stats{})
	count := 0
	keys := map[string]bool{}
	if err := e.walk(func(c candidate) error {
		count++
		if keys[c.key] {
			t.Fatal("duplicate")
		}
		keys[c.key] = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// 18 leaves + 5 word binary ops * 18² + 3 unary ops * 18.
	// Comparisons return Bool; ITE needs at least a second primitive.
	if count != 1692 {
		t.Fatalf("got %d want 1692", count)
	}
}

func TestSharedDAGAndNoSemanticPruning(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxOperations = 3
	e := newEnumerator(context.Background(), cfg, &Stats{})
	e.leaves = e.leaves[16:17]
	// A four-occurrence expression has only three unique primitive nodes:
	// ADD(NOT(x), ADD(NOT(x),x)). The NOT is shared, not counted twice.
	p, err := ir.New(ir.Spec(ir.GraphSpec{Nodes: []ir.NodeSpec{ir.InputNode("x"), ir.Operation(ir.Not, 0), ir.Operation(ir.Add, 1, 0), ir.Operation(ir.Add, 1, 2)}, Root: 3}))
	if err != nil {
		t.Fatal(err)
	}
	want, _ := p.CompactKey(1 << 20)
	foundShared := false
	identity := 0
	err = e.walk(func(c candidate) error {
		if c.key == string(want) {
			foundShared = true
			if c.size != 3 || c.cost != 4 {
				t.Fatal("sharing count")
			}
		}
		// Both x and NOT(NOT(x)) must survive.
		if c.key == `["bv4-pure-dag-1",["I","x"]]` || c.key == `["bv4-pure-dag-1",["O","NOT",[["O","NOT",[["I","x"]]]]]]` {
			identity++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !foundShared || identity != 2 {
		t.Fatalf("shared=%v identities=%d", foundShared, identity)
	}
}
