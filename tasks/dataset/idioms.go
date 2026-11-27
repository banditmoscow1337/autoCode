package dataset

import "github.com/banditmoscow1337/autoCode/ir"

type idiomSpec struct {
	name  string
	arity int
	cost  int
	emit  func(nodes *[]ir.NodeSpec, args []int) int
}

// Hidden reusable BV4 idioms (2-4 primitive ops, 1-2 BV4 inputs, 1 BV4 output).
// Tasks remain pure primitive DAGs; only the miner sees solved training graphs.
var hiddenIdioms = []idiomSpec{
	{
		name: "max_u4", arity: 2, cost: 2,
		emit: func(nodes *[]ir.NodeSpec, a []int) int {
			c := len(*nodes)
			*nodes = append(*nodes, ir.Operation(ir.Ult, a[0], a[1]))
			r := len(*nodes)
			*nodes = append(*nodes, ir.Operation(ir.Ite, c, a[1], a[0]))
			return r
		},
	},
	{
		name: "min_u4", arity: 2, cost: 2,
		emit: func(nodes *[]ir.NodeSpec, a []int) int {
			c := len(*nodes)
			*nodes = append(*nodes, ir.Operation(ir.Ult, a[0], a[1]))
			r := len(*nodes)
			*nodes = append(*nodes, ir.Operation(ir.Ite, c, a[0], a[1]))
			return r
		},
	},
	{
		name: "default_if_zero", arity: 2, cost: 2,
		emit: func(nodes *[]ir.NodeSpec, a []int) int {
			z := len(*nodes)
			*nodes = append(*nodes, ir.Word(0))
			c := len(*nodes)
			*nodes = append(*nodes, ir.Operation(ir.Eq, a[0], z))
			r := len(*nodes)
			*nodes = append(*nodes, ir.Operation(ir.Ite, c, a[1], a[0]))
			return r
		},
	},
	{
		name: "sat_inc", arity: 1, cost: 3,
		emit: func(nodes *[]ir.NodeSpec, a []int) int {
			c15 := len(*nodes)
			*nodes = append(*nodes, ir.Word(15))
			c1 := len(*nodes)
			*nodes = append(*nodes, ir.Word(1))
			eq := len(*nodes)
			*nodes = append(*nodes, ir.Operation(ir.Eq, a[0], c15))
			inc := len(*nodes)
			*nodes = append(*nodes, ir.Operation(ir.Add, a[0], c1))
			r := len(*nodes)
			*nodes = append(*nodes, ir.Operation(ir.Ite, eq, c15, inc))
			return r
		},
	},
	{
		name: "sat_dec", arity: 1, cost: 3,
		emit: func(nodes *[]ir.NodeSpec, a []int) int {
			c0 := len(*nodes)
			*nodes = append(*nodes, ir.Word(0))
			c1 := len(*nodes)
			*nodes = append(*nodes, ir.Word(1))
			eq := len(*nodes)
			*nodes = append(*nodes, ir.Operation(ir.Eq, a[0], c0))
			dec := len(*nodes)
			*nodes = append(*nodes, ir.Operation(ir.Sub, a[0], c1))
			r := len(*nodes)
			*nodes = append(*nodes, ir.Operation(ir.Ite, eq, c0, dec))
			return r
		},
	},
	{
		name: "abs_diff", arity: 2, cost: 4,
		emit: func(nodes *[]ir.NodeSpec, a []int) int {
			lt := len(*nodes)
			*nodes = append(*nodes, ir.Operation(ir.Ult, a[0], a[1]))
			d1 := len(*nodes)
			*nodes = append(*nodes, ir.Operation(ir.Sub, a[1], a[0]))
			d2 := len(*nodes)
			*nodes = append(*nodes, ir.Operation(ir.Sub, a[0], a[1]))
			r := len(*nodes)
			*nodes = append(*nodes, ir.Operation(ir.Ite, lt, d1, d2))
			return r
		},
	},
}

func emitIdiom(rng *stream, nodes *[]ir.NodeSpec, build func(ir.Type, int) int, budget int) (int, bool) {
	choices := make([]idiomSpec, 0, len(hiddenIdioms))
	for _, id := range hiddenIdioms {
		if id.cost <= budget {
			choices = append(choices, id)
		}
	}
	if len(choices) == 0 {
		return 0, false
	}
	chosen := choices[rng.intn(len(choices))]
	rem := budget - chosen.cost
	budgets := make([]int, chosen.arity)
	for ; rem > 0; rem-- {
		budgets[rng.intn(chosen.arity)]++
	}
	args := make([]int, chosen.arity)
	for i := 0; i < chosen.arity; i++ {
		args[i] = build(ir.BV4, budgets[i])
	}
	return chosen.emit(nodes, args), true
}
