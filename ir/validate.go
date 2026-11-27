package ir

import (
	"fmt"
	"regexp"
	"sort"
)

var identifier = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
var version = regexp.MustCompile(`^[0-9]+$`)

func validateGraph(spec GraphSpec, output Type, params []string, defs map[BlockRef]BlockSpec, path string) (Graph, error) {
	if len(spec.Nodes) == 0 {
		return Graph{}, fail(ReferenceError, path, "graph has no nodes")
	}
	if spec.Root < 0 || spec.Root >= len(spec.Nodes) {
		return Graph{}, fail(ReferenceError, path+".root", "root %d is outside nodes", spec.Root)
	}
	allowed := map[string]bool{}
	for _, p := range params {
		allowed[p] = true
	}
	g := Graph{nodes: make([]Node, len(spec.Nodes)), root: spec.Root}
	for i, s := range spec.Nodes {
		p := fmt.Sprintf("%s.nodes[%d]", path, i)
		if s.Type != BV4 && s.Type != Bool {
			return Graph{}, fail(TypeError, p, "unknown type %q", s.Type)
		}
		for _, a := range s.Args {
			if a < 0 || a >= len(spec.Nodes) {
				return Graph{}, fail(ReferenceError, p, "argument %d is outside nodes", a)
			}
			if a >= i {
				return Graph{}, fail(TopologyError, p, "argument %d must precede node %d; forward references and cycles are forbidden", a, i)
			}
		}
		if (s.Op != Input && s.Input != "") || (s.Op != Const && s.Value != nil) || (s.Op != Param && s.Param != "") || (s.Op != Call && s.Block != nil) {
			return Graph{}, fail(FieldError, p, "node carries a field belonging to another opcode")
		}
		n := Node{op: s.Op, typ: s.Type, args: append([]int(nil), s.Args...), input: s.Input, param: s.Param}
		var want signature
		switch s.Op {
		case Input:
			if params != nil || (s.Input != "x" && s.Input != "y") {
				return Graph{}, fail(FieldError, p, "INPUT must be x or y in the main program; blocks have no free inputs")
			}
			want = signature{nil, BV4}
		case Const:
			if s.Value == nil || *s.Value < 0 || *s.Value > 15 {
				return Graph{}, fail(ConstantError, p, "CONST requires an integer in 0..15")
			}
			n.value = *s.Value
			want = signature{nil, BV4}
		case Param:
			if !allowed[s.Param] {
				return Graph{}, fail(FieldError, p, "undeclared parameter %q", s.Param)
			}
			want = signature{nil, BV4}
		case Call:
			if s.Block == nil {
				return Graph{}, fail(BlockError, p, "CALL requires a block reference")
			}
			d, ok := defs[*s.Block]
			if !ok {
				return Graph{}, fail(BlockError, p, "unknown block %s@%s", s.Block.ID, s.Block.Version)
			}
			n.block = *s.Block
			want = signature{make([]Type, len(d.Parameters)), d.OutputType}
			for j := range want.args {
				want.args[j] = BV4
			}
		default:
			var ok bool
			want, ok = signatures[s.Op]
			if !ok {
				return Graph{}, fail(OpcodeError, p, "unknown opcode %q", s.Op)
			}
		}
		if len(s.Args) != len(want.args) {
			return Graph{}, fail(ArityError, p, "%s needs %d arguments, got %d", s.Op, len(want.args), len(s.Args))
		}
		if s.Type != want.result {
			return Graph{}, fail(TypeError, p, "%s returns %s, declared %s", s.Op, want.result, s.Type)
		}
		for j, a := range s.Args {
			if g.nodes[a].typ != want.args[j] {
				return Graph{}, fail(TypeError, p, "argument %d requires %s, got %s", j, want.args[j], g.nodes[a].typ)
			}
		}
		g.nodes[i] = n
	}
	if g.nodes[g.root].typ != output {
		return Graph{}, fail(TypeError, path+".root", "output must be %s, got %s", output, g.nodes[g.root].typ)
	}
	return g, nil
}

// Reachable returns a sorted list of original IDs. It assumes an already valid
// topological graph. Both ITE branches are ordinary argument edges.
func reachable(g Graph) []int {
	live := make([]bool, len(g.nodes))
	live[g.root] = true
	for i := len(g.nodes) - 1; i >= 0; i-- {
		if live[i] {
			for _, a := range g.nodes[i].args {
				live[a] = true
			}
		}
	}
	out := []int{}
	for i, v := range live {
		if v {
			out = append(out, i)
		}
	}
	return out
}

// ReachableIDs validates every declared node before returning original IDs.
// Definitions are validated through New as well. Unreachable malformed nodes fail.
func ReachableIDs(spec ProgramSpec) ([]int, error) {
	p, err := New(spec)
	if err != nil {
		return nil, err
	}
	g, err := validateGraph(spec.Graph, BV4, nil, p.definitionSpecs(), "graph")
	if err != nil {
		return nil, err
	}
	return reachable(g), nil
}

func sortedRefs(defs map[BlockRef]BlockSpec) []BlockRef {
	out := make([]BlockRef, 0, len(defs))
	for r := range defs {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ID != out[j].ID {
			return out[i].ID < out[j].ID
		}
		return out[i].Version < out[j].Version
	})
	return out
}

// Validate dependencies in all declared nodes, not only a block's output cone.
func blockOrder(refs []BlockRef, graphs map[BlockRef]Graph) ([]BlockRef, error) {
	degree := map[BlockRef]int{}
	reverse := map[BlockRef][]BlockRef{}
	for _, r := range refs {
		seen := map[BlockRef]bool{}
		for _, n := range graphs[r].nodes {
			if n.op == Call && !seen[n.block] {
				seen[n.block] = true
				degree[r]++
				reverse[n.block] = append(reverse[n.block], r)
			}
		}
	}
	queue := []BlockRef{}
	for _, r := range refs {
		if degree[r] == 0 {
			queue = append(queue, r)
		}
	}
	order := make([]BlockRef, 0, len(refs))
	for i := 0; i < len(queue); i++ {
		r := queue[i]
		order = append(order, r)
		for _, parent := range reverse[r] {
			degree[parent]--
			if degree[parent] == 0 {
				queue = append(queue, parent)
			}
		}
	}
	if len(order) != len(refs) {
		return nil, fail(BlockCycleError, "blocks", "recursive dependency (including unreachable calls)")
	}
	return order, nil
}
