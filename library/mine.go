package library

import (
	"context"
	"fmt"
	"math/bits"
	"sort"

	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/training"
)

func loadSolutions(ctx context.Context, dir string) ([]solution, string, int, error) {
	c, hash, _, err := training.LoadCorpus(ctx, dir)
	if err != nil {
		return nil, "", 0, err
	}
	out := []solution{}
	for _, a := range c.Attempts {
		if a.Accepted == nil {
			continue
		}
		p, err := ir.New(*a.Accepted)
		if err != nil {
			return nil, "", 0, err
		}
		out = append(out, solution{a.TaskID, a.Index, p})
	}
	return out, hash, len(c.Inputs), nil
}

// extract enumerates every primitive-node subset in the configured size range.
// At most 12 primitives makes this finite (4095 subsets per accepted graph).
// Literals belong to the body, not the parameter boundary. A valid region has
// one root, reaches all selected nodes, and no other output to outside users.
func extract(ctx context.Context, cfg Config, sources []solution, kind, corpus string, taskCount int) (Pool, error) {
	pool := Pool{SchemaVersion: Version, SemanticsID: ir.SemanticsID, SourceKind: kind, CorpusDigest: corpus, Config: cfg, TrainingTasks: taskCount, AcceptedSolutions: len(sources), Candidates: []Candidate{}}
	if ctx == nil {
		return pool, fmt.Errorf("context required")
	}
	if err := cfg.Validate(); err != nil {
		return pool, err
	}
	if err := ctx.Err(); err != nil {
		return pool, err
	}
	sources = append([]solution(nil), sources...)
	sort.Slice(sources, func(i, j int) bool { return sources[i].taskID < sources[j].taskID })
	byKey := map[string]int{}
	identities := map[string]string{}
	seenTasks := map[string]bool{}
	for _, s := range sources {
		if s.program == nil || s.program.CheckSize() != nil || len(s.program.Spec().Blocks) != 0 || s.taskID == "" || seenTasks[s.taskID] {
			return pool, fmt.Errorf("mining requires distinct accepted primitive programs")
		}
		seenTasks[s.taskID] = true
		g := s.program.Expanded().Spec()
		primitive := []int{}
		users := make([][]int, len(g.Nodes))
		for id, n := range g.Nodes {
			if _, _, ok := ir.Signature(n.Op); ok {
				primitive = append(primitive, id)
			}
			for _, a := range n.Args {
				users[a] = append(users[a], id)
			}
		}
		for mask := 1; mask < 1<<len(primitive); mask++ {
			if err := ctx.Err(); err != nil {
				return pool, err
			}
			size := bits.OnesCount(uint(mask))
			if size < cfg.MinOperations || size > cfg.MaxOperations {
				continue
			}
			pool.ExaminedSubsets++
			selected := make([]bool, len(g.Nodes))
			nodes := []int{}
			for bit, id := range primitive {
				if mask&(1<<bit) != 0 {
					selected[id] = true
					nodes = append(nodes, id)
				}
			}
			root := nodes[len(nodes)-1] // Every argument precedes its consumer.
			valid := true
			for _, id := range nodes {
				if id == root {
					continue
				}
				for _, u := range users[id] {
					if !selected[u] {
						valid = false
					}
				}
			}
			if !valid {
				continue
			}
			def, args, ok := cut(g, root, selected, size)
			if !ok {
				continue
			}
			key := string(definitionKey(def))
			hash := digest([]byte(key))
			def.ID = "b_" + hash
			if other, exists := identities[hash]; exists && other != key {
				return pool, fmt.Errorf("structural digest collision")
			}
			identities[hash] = key
			index, exists := byKey[key]
			if !exists {
				if len(pool.Candidates) >= cfg.MaxCandidates {
					return pool, fmt.Errorf("CANDIDATE_LIMIT: incomplete pool")
				}
				index = len(pool.Candidates)
				byKey[key] = index
				types := make([]ir.Type, len(args))
				for i := range types {
					types[i] = ir.BV4
				}
				pool.Candidates = append(pool.Candidates, Candidate{Definition: def, StructuralDigest: hash, ParameterTypes: types, Dependencies: []ir.BlockRef{}, ExpandedOperations: size, Origins: []Origin{}})
			}
			if pool.Occurrences >= cfg.MaxOccurrences {
				return pool, fmt.Errorf("OCCURRENCE_LIMIT: incomplete pool")
			}
			c := &pool.Candidates[index]
			// Sources are processed in task order; multiple occurrences count once.
			if len(c.Origins) == 0 || c.Origins[len(c.Origins)-1].TaskID != s.taskID {
				c.TaskSupport++
			}
			c.Origins = append(c.Origins, Origin{s.taskID, s.attempt, s.program.StructuralHash(), root, nodes, args})
			pool.Occurrences++
		}
	}
	sort.Slice(pool.Candidates, func(i, j int) bool { return pool.Candidates[i].Definition.ID < pool.Candidates[j].Definition.ID })
	return pool, nil
}

// cut uses ordered DFS postorder and first boundary use for alpha-renaming.
// One outside node always maps to one parameter, even through many edges.
func cut(g ir.GraphSpec, root int, selected []bool, wantSize int) (ir.BlockSpec, []int, bool) {
	d := ir.BlockSpec{Version: "1", Parameters: []string{}, OutputType: g.Nodes[root].Type, Body: ir.GraphSpec{Nodes: []ir.NodeSpec{}}}
	ids := map[int]int{}
	params := map[int]string{}
	arguments := []int{}
	visited := 0
	valid := true
	var visit func(int) int
	visit = func(id int) int {
		if out, ok := ids[id]; ok {
			return out
		}
		n := g.Nodes[id]
		switch {
		case n.Op == ir.Const: // Keep literal terminals fixed in this first protocol.
		case !selected[id]:
			if n.Type != ir.BV4 {
				valid = false
				return 0
			}
			name, ok := params[id]
			if !ok {
				name = fmt.Sprintf("p%d", len(params))
				params[id] = name
				arguments = append(arguments, id)
				d.Parameters = append(d.Parameters, name)
			}
			n = ir.Parameter(name)
		default:
			visited++
			n.Args = append([]int(nil), n.Args...)
			for i, a := range n.Args {
				n.Args[i] = visit(a)
			}
		}
		out := len(d.Body.Nodes)
		ids[id] = out
		d.Body.Nodes = append(d.Body.Nodes, n)
		return out
	}
	d.Body.Root = visit(root)
	return d, arguments, valid && visited == wantSize && len(arguments) >= 1 && len(arguments) <= 2
}
