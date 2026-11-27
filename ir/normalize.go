package ir

// Keys compare complete tuples with interned child identities. They are not
// cryptographic hashes: hash-map collisions cannot merge different structures.
type nodeKey struct {
	op    Op
	typ   Type
	input string
	value int
	param string
	block BlockRef
	arity int
	args  [3]int
}

func keyOf(n Node) nodeKey {
	k := nodeKey{op: n.op, typ: n.typ, input: n.input, value: n.value, param: n.param, block: n.block, arity: len(n.args)}
	copy(k.args[:], n.args)
	return k
}

type interner struct {
	nodes []Node
	ids   map[nodeKey]int
}

func newInterner() *interner { return &interner{ids: map[nodeKey]int{}} }
func (in *interner) add(n Node) int {
	k := keyOf(n)
	if id, ok := in.ids[k]; ok {
		return id
	}
	id := len(in.nodes)
	n.args = append([]int(nil), n.args...)
	in.nodes = append(in.nodes, n)
	in.ids[k] = id
	return id
}

// Ordered DFS postorder gives stable numbering independent of input node IDs.
// An explicit stack also handles long valid chains without recursive descent.
func postorder(g Graph) []int {
	type frame struct{ id, next int }
	stack := []frame{{id: g.root}}
	done := make([]bool, len(g.nodes))
	out := []int{}
	for len(stack) > 0 {
		f := &stack[len(stack)-1]
		if done[f.id] {
			stack = stack[:len(stack)-1]
			continue
		}
		args := g.nodes[f.id].args
		if f.next < len(args) {
			a := args[f.next]
			f.next++
			if !done[a] {
				stack = append(stack, frame{id: a})
			}
			continue
		}
		done[f.id] = true
		out = append(out, f.id)
		stack = stack[:len(stack)-1]
	}
	return out
}

func normalize(g Graph) Graph {
	in := newInterner()
	ids := make([]int, len(g.nodes))
	for _, i := range postorder(g) {
		n := g.nodes[i]
		n.args = append([]int(nil), n.args...)
		for j, a := range n.args {
			n.args[j] = ids[a]
		}
		ids[i] = in.add(n)
	}
	return Graph{nodes: in.nodes, root: ids[g.root]}
}

type block struct {
	spec              BlockSpec
	compact, expanded Graph
}

func expand(g Graph, blocks map[BlockRef]block) Graph {
	in := newInterner()
	ids := make([]int, len(g.nodes))
	calls := map[nodeKey]int{}
	for _, i := range postorder(g) {
		n := g.nodes[i]
		n.args = append([]int(nil), n.args...)
		for j, a := range n.args {
			n.args[j] = ids[a]
		}
		if n.op != Call {
			ids[i] = in.add(n)
			continue
		}
		k := keyOf(n)
		if id, ok := calls[k]; ok {
			ids[i] = id
			continue
		}
		b := blocks[n.block]
		bindings := map[string]int{}
		for j, p := range b.spec.Parameters {
			bindings[p] = n.args[j]
		}
		local := make([]int, len(b.expanded.nodes))
		for j, bodyNode := range b.expanded.nodes {
			if bodyNode.op == Param {
				local[j] = bindings[bodyNode.param]
				continue
			}
			bodyNode.args = append([]int(nil), bodyNode.args...)
			for a, ref := range bodyNode.args {
				bodyNode.args[a] = local[ref]
			}
			local[j] = in.add(bodyNode)
		}
		ids[i] = local[b.expanded.root]
		calls[k] = ids[i]
	}
	return normalize(Graph{nodes: in.nodes, root: ids[g.root]})
}
