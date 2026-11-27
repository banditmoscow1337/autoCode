package search

import (
	"context"
	"fmt"
	"math/bits"
	"sort"
	"strconv"
	"strings"

	"github.com/banditmoscow1337/autoCode/ir"
)

type node struct {
	spec  ir.NodeSpec
	depth int
	key   string
}
type candidate struct {
	graph      ir.GraphSpec
	key        string
	cost, size int
}
type enumerator struct {
	ctx        context.Context
	cfg        Config
	stats      *Stats
	leaves     []node
	ops        []ir.Op
	alphabet   []symbol
	possible   [][]bool
	checkpoint func() error
}

func newEnumerator(ctx context.Context, cfg Config, stats *Stats) *enumerator {
	e := &enumerator{ctx: ctx, cfg: cfg, stats: stats}
	// Construction order is fixed. The final order uses the protocol JSON key,
	// which deliberately puts e.g. constant 10 before constant 2.
	for i := 0; i < 16; i++ {
		e.leaves = append(e.leaves, node{spec: ir.Word(i), key: `["C",` + strconv.Itoa(i) + `]`})
	}
	for _, name := range []string{"x", "y"} {
		e.leaves = append(e.leaves, node{spec: ir.InputNode(name), key: `["I","` + name + `"]`})
	}
	e.ops = []ir.Op{ir.Add, ir.And, ir.Eq, ir.Ite, ir.Lshr1, ir.Not, ir.Or, ir.Shl1, ir.Sub, ir.Ult, ir.Xor}
	e.alphabet = e.symbols()
	return e
}

func (e *enumerator) tick() error {
	if err := e.ctx.Err(); err != nil {
		return err
	}
	if e.stats.ConstructionSteps >= e.cfg.MaxConstructionSteps {
		return &stopError{"CONSTRUCTION_LIMIT"}
	}
	e.stats.ConstructionSteps++
	if e.checkpoint != nil && e.stats.ConstructionSteps%8192 == 0 {
		return e.checkpoint()
	}
	return nil
}

// walk emits every rooted compact DAG within both declared size bounds once,
// in (C_search, expanded S, key) order. With no blocks this is the original A/B
// primitive enumeration, including its exact checkpoints and statistics.
// A bucket contains ALL leaf counts with C=L+sum(operation weights). Within a
// graph, primitive nodes have the unique order (depth, structural key).
// No commutation, constant folding or observational equivalence is used.
func (e *enumerator) walk(visit func(candidate) error) error {
	maxWeight := 1
	for _, sym := range e.alphabet {
		maxWeight = max(maxWeight, sym.weight)
	}
	// Exact attainable sums ignore types/reachability, so this is only safe
	// cost pruning. It never removes a graph based on observed behaviour.
	e.possible = make([][]bool, e.cfg.MaxOperations+1)
	for size := range e.possible {
		e.possible[size] = make([]bool, e.cfg.MaxOperations*maxWeight+1)
		if size == 0 {
			e.possible[0][0] = true
			continue
		}
		for cost, yes := range e.possible[size-1] {
			if yes {
				for _, sym := range e.alphabet {
					next := cost + sym.weight
					if next < len(e.possible[size]) {
						e.possible[size][next] = true
					}
				}
			}
		}
	}
	for cost := 1; cost <= e.cfg.MaxOperations*maxWeight+len(e.leaves); cost++ {
		var combined []candidate
		for size := 0; size <= e.cfg.MaxOperations; size++ {
			if err := e.ctx.Err(); err != nil {
				return err
			}
			leafCounts := []int{}
			for leaves := 1; leaves <= min(len(e.leaves), 2*size+1); leaves++ {
				if e.possibleCost(size, cost-leaves) {
					leafCounts = append(leafCounts, leaves)
				}
			}
			if len(leafCounts) == 0 {
				continue
			}
			bucket, err := e.bucket(cost, size, leafCounts, combined)
			if err != nil {
				return err
			}
			if len(e.cfg.Blocks) > 0 {
				combined = bucket
				continue
			}
			// Context-aware merge sort keeps cancellation live while ordering.
			if err = e.sortBucket(bucket); err != nil {
				return err
			}
			for _, c := range bucket {
				if err = visit(c); err != nil {
					return err
				}
			}
			e.stats.CompletedBuckets++
		}
		if len(e.cfg.Blocks) > 0 && len(combined) > 0 {
			if err := e.sortBucket(combined); err != nil {
				return err
			}
			for _, c := range combined {
				if err := visit(c); err != nil {
					return err
				}
			}
			e.stats.CompletedBuckets++
		}
	}
	return e.ctx.Err()
}

func (e *enumerator) possibleCost(size, cost int) bool {
	return cost >= 0 && cost < len(e.possible[size]) && e.possible[size][cost]
}

func candidateLess(a, b candidate) bool {
	if a.size != b.size {
		return a.size < b.size
	}
	return a.key < b.key
}

func (e *enumerator) sortBucket(b []candidate) error {
	// Sort small chunks first, checking cancellation between bounded chunks.
	const chunk = 256
	for i := 0; i < len(b); i += chunk {
		if err := e.ctx.Err(); err != nil {
			return err
		}
		s := b[i:min(i+chunk, len(b))]
		sort.Slice(s, func(i, j int) bool { return candidateLess(s[i], s[j]) })
	}
	tmp := make([]candidate, len(b))
	for width := chunk; width < len(b); width *= 2 {
		for lo := 0; lo < len(b); lo += 2 * width {
			mid, hi := min(lo+width, len(b)), min(lo+2*width, len(b))
			i, j := lo, mid
			for k := lo; k < hi; k++ {
				if k%chunk == 0 {
					if err := e.ctx.Err(); err != nil {
						return err
					}
				}
				if i < mid && (j >= hi || candidateLess(b[i], b[j])) {
					tmp[k] = b[i]
					i++
				} else {
					tmp[k] = b[j]
					j++
				}
			}
		}
		copy(b, tmp)
	}
	return e.ctx.Err()
}

func (e *enumerator) bucket(cost, size int, leafCounts []int, result []candidate) ([]candidate, error) {
	var leafCount int
	keyBytes := 0
	for _, c := range result {
		keyBytes += len(c.key)
	}
	add := func(nodes []node) error {
		if err := e.ctx.Err(); err != nil {
			return err
		}
		key := `["` + ir.SemanticsID + `",` + nodes[len(nodes)-1].key + `]`
		if len(key) > e.cfg.MaxKeyBytes {
			return &stopError{"KEY_LIMIT"}
		}
		g := ir.GraphSpec{Nodes: make([]ir.NodeSpec, len(nodes)), Root: len(nodes) - 1}
		for i, n := range nodes {
			g.Nodes[i] = n.spec
			g.Nodes[i].Args = append([]int(nil), n.spec.Args...)
		}
		expandedSize := size
		if len(e.cfg.Blocks) > 0 {
			p, err := ir.New(ir.Spec(g, e.cfg.Blocks...))
			if err != nil {
				return err
			}
			expandedSize = p.ExpandedSize()
			if expandedSize > e.cfg.MaxOperations {
				return nil
			}
		}
		if len(result) >= e.cfg.MaxBufferedCandidates {
			return &stopError{"BUFFER_CANDIDATE_LIMIT"}
		}
		if len(key) > e.cfg.MaxBufferedKeyBytes-keyBytes {
			return &stopError{"BUFFER_KEY_LIMIT"}
		}
		result = append(result, candidate{g, key, cost, expandedSize})
		keyBytes += len(key)
		e.stats.GeneratedCandidates++
		e.stats.PeakBufferedCandidates = max(e.stats.PeakBufferedCandidates, len(result))
		e.stats.PeakBufferedKeyBytes = max(e.stats.PeakBufferedKeyBytes, keyBytes)
		return nil
	}
	var extend func([]node, uint32, int, int) error
	extend = func(nodes []node, frontier uint32, left, remainingCost int) error {
		if err := e.tick(); err != nil {
			return err
		}
		// Every future op consumes at most three frontier nodes and adds one.
		if bits.OnesCount32(frontier) > 2*left+1 {
			return nil
		}
		if left == 0 {
			if frontier != uint32(1)<<(len(nodes)-1) {
				return fmt.Errorf("internal reachability failure")
			}
			return add(nodes)
		}
		for _, sym := range e.alphabet {
			weight := sym.weight
			if !e.possibleCost(left-1, remainingCost-weight) {
				continue
			}
			signature, typ := sym.args, sym.typ
			if left == 1 && typ != ir.BV4 {
				continue
			}
			if left == 1 && bits.OnesCount32(frontier) > len(signature) {
				continue
			}
			var args [3]int
			var arguments func(int) error
			arguments = func(index int) error {
				if index < len(signature) {
					for id, n := range nodes {
						if n.spec.Type == signature[index] {
							args[index] = id
							if err := arguments(index + 1); err != nil {
								return err
							}
						}
					}
					return nil
				}
				if err := e.tick(); err != nil {
					return err
				}
				used := uint32(0)
				depth := 0
				for _, a := range args[:len(signature)] {
					used |= uint32(1) << a
					depth = max(depth, nodes[a].depth+1)
				}
				if left == 1 && frontier&^used != 0 {
					return nil
				}
				if len(nodes) > leafCount && depth < nodes[len(nodes)-1].depth {
					return nil
				}
				// Check length before concatenation, including repeated DAG edges.
				prefix := sym.prefix
				nbytes := len(prefix) + 2 + len(signature) - 1
				for _, a := range args[:len(signature)] {
					if len(nodes[a].key) > e.cfg.MaxKeyBytes-nbytes {
						return &stopError{"KEY_LIMIT"}
					}
					nbytes += len(nodes[a].key)
				}
				var b strings.Builder
				b.Grow(nbytes)
				b.WriteString(prefix)
				for i, a := range args[:len(signature)] {
					if i > 0 {
						b.WriteByte(',')
					}
					b.WriteString(nodes[a].key)
				}
				b.WriteString("]]")
				key := b.String()
				if len(nodes) > leafCount {
					last := nodes[len(nodes)-1]
					if depth == last.depth && key <= last.key {
						return nil
					}
				}
				var spec ir.NodeSpec
				if sym.block != nil {
					spec = ir.CallNode(*sym.block, typ, args[:len(signature)]...)
				} else {
					spec = ir.Operation(sym.op, args[:len(signature)]...)
				}
				n := node{spec, depth, key}
				return extend(append(nodes, n), (frontier&^used)|(uint32(1)<<len(nodes)), left-1, remainingCost-weight)
			}
			if err := arguments(0); err != nil {
				return err
			}
		}
		return nil
	}
	var choose func(int, []node) error
	choose = func(start int, nodes []node) error {
		if err := e.tick(); err != nil {
			return err
		}
		if len(nodes) == leafCount {
			return extend(nodes, (uint32(1)<<len(nodes))-1, size, cost-leafCount)
		}
		for i := start; i <= len(e.leaves)-(leafCount-len(nodes)); i++ {
			if err := choose(i+1, append(nodes, e.leaves[i])); err != nil {
				return err
			}
		}
		return nil
	}
	for _, leafCount = range leafCounts {
		if err := choose(0, make([]node, 0, leafCount+size)); err != nil {
			return nil, err
		}
	}
	return result, nil
}
