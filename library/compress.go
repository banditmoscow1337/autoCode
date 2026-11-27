package library

import (
	"context"
	"fmt"
	"sort"

	"github.com/banditmoscow1337/autoCode/ir"
)

// DescriptionLength counts one root reference, one atom per symbol, and one
// atom per argument reference. A call therefore costs 1+arity, not zero.
// This fixed alphabet code is a description-length proxy, not JSON byte size.
func DescriptionLength(g ir.GraphSpec) int {
	n := 1
	for _, node := range g.Nodes {
		n += 1 + len(node.Args)
	}
	return n
}

// Store the name, output type, parameter declarations and complete body once.
func DefinitionLength(d ir.BlockSpec) int {
	return 2 + len(d.Parameters) + DescriptionLength(d.Body)
}

// Compress greedily chooses the largest actual reduction of the reachable
// compact DAG, recomputing overlaps and shared uses after every replacement.
// Ties use definition ID then canonical primitive node ID. It is deliberately
// a deterministic heuristic, not a claim of globally minimal description.
func Compress(ctx context.Context, p *ir.Program, defs []ir.BlockSpec) (*ir.Program, error) {
	if ctx == nil {
		return nil, fmt.Errorf("context required")
	}
	if err := p.CheckSize(); err != nil {
		return nil, err
	}
	g := p.Expanded().Spec()
	defs = append([]ir.BlockSpec(nil), defs...)
	sort.Slice(defs, func(i, j int) bool { return defs[i].ID < defs[j].ID })
	type replacement struct {
		def  ir.BlockSpec
		args []int
	}
	replacements := map[int]replacement{}
	build := func(extraRoot int, extra replacement) (*ir.Program, error) {
		nodes := []ir.NodeSpec{}
		ids := map[int]int{}
		var visit func(int) int
		visit = func(id int) int {
			if value, ok := ids[id]; ok {
				return value
			}
			n := g.Nodes[id]
			r, ok := replacements[id]
			if id == extraRoot {
				r, ok = extra, true
			}
			if ok {
				n = ir.CallNode(ir.BlockRef{ID: r.def.ID, Version: r.def.Version}, r.def.OutputType, r.args...)
			}
			n.Args = append([]int(nil), n.Args...)
			for i, a := range n.Args {
				n.Args[i] = visit(a)
			}
			ids[id] = len(nodes)
			nodes = append(nodes, n)
			return ids[id]
		}
		root := visit(g.Root)
		return ir.New(ir.Spec(ir.GraphSpec{Nodes: nodes, Root: root}, defs...))
	}
	current, err := build(-1, replacement{})
	if err != nil {
		return nil, err
	}
	for {
		bestRoot, gain := -1, 0
		var best replacement
		var bestProgram *ir.Program
		before := DescriptionLength(current.Compact().Spec())
		for _, d := range defs {
			for root := range g.Nodes {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				if _, ok := replacements[root]; ok {
					continue
				}
				args, ok := match(d, g, root)
				if !ok {
					continue
				}
				r := replacement{d, args}
				trial, err := build(root, r)
				if err != nil {
					return nil, err
				}
				delta := before - DescriptionLength(trial.Compact().Spec())
				if delta > gain {
					gain, bestRoot, best, bestProgram = delta, root, r, trial
				}
			}
		}
		if bestRoot < 0 {
			break
		}
		replacements[bestRoot] = best
		current = bestProgram
	}
	if string(jsonBytes(current.ExpandedSpec())) != string(jsonBytes(p.ExpandedSpec())) {
		return nil, fmt.Errorf("compression changed expanded graph")
	}
	return current, ctx.Err()
}
