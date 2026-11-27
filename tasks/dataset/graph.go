package dataset

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"sort"

	"github.com/banditmoscow1337/autoCode/eval"
	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/tasks"
	"github.com/banditmoscow1337/autoCode/verify"
)

// Fixed counter-based stream avoids reliance on Go's global random state or
// random library versions. Each candidate has its own domain-separated stream.
type stream struct {
	domain  string
	counter uint64
}

func (s *stream) intn(n int) int {
	for {
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], s.counter)
		s.counter++
		h := sha256.New()
		h.Write([]byte(s.domain))
		h.Write([]byte{0})
		h.Write(b[:])
		v := binary.BigEndian.Uint64(h.Sum(nil))
		bound := uint64(n)
		if v >= -bound%bound {
			return int(v % bound)
		}
	}
}

type Origin struct {
	Namespace        string `json:"namespace"`
	Seed             uint64 `json:"seed"`
	Split            string `json:"split"`
	Candidate        int    `json:"candidate_index"`
	TargetOperations int    `json:"target_operations"`
}

func namespace(c Config, p Profile, seed uint64, index int) string {
	return fmt.Sprintf("%s/%s/%d/%s/%06d", c.Phase, p.Split, seed, c.DatasetID, index)
}

func generateGraph(c Config, p Profile, seed uint64, index int) (*ir.Program, Origin, error) {
	o := Origin{Namespace: namespace(c, p, seed, index), Seed: seed, Split: p.Split, Candidate: index}
	rng := &stream{domain: c.GeneratorVersion + "/" + c.Digest() + "/" + o.Namespace}
	o.TargetOperations = p.MinOperations + rng.intn(p.MaxOperations-p.MinOperations+1)
	nodes := []ir.NodeSpec{}
	var build func(ir.Type, int) int
	build = func(typ ir.Type, budget int) int {
		if budget == 0 {
			available := []int{}
			for i, n := range nodes {
				if n.Type == ir.BV4 {
					available = append(available, i)
				}
			}
			if len(available) > 0 && rng.intn(100) < c.ReusePercent {
				return available[rng.intn(len(available))]
			}
			n := ir.InputNode("x")
			if rng.intn(100) < c.ConstantPercent {
				n = ir.Word(rng.intn(16))
			} else if rng.intn(2) == 1 {
				n = ir.InputNode("y")
			}
			nodes = append(nodes, n)
			return len(nodes) - 1
		}
		if c.GeneratorVersion == GeneratorVersionIdiom && typ == ir.BV4 && p.IdiomPercent > 0 && budget >= 2 && rng.intn(100) < p.IdiomPercent {
			if id, ok := emitIdiom(rng, &nodes, build, budget); ok {
				return id
			}
		}
		eligible := []Weight{}
		total := 0
		for _, w := range p.Weights {
			_, result, _ := ir.Signature(w.Op)
			if result != typ || (w.Op == ir.Ite && budget < 2) {
				continue
			}
			eligible = append(eligible, w)
			total += w.Weight
		}
		pick := rng.intn(total)
		op := eligible[0].Op
		for _, w := range eligible {
			if pick < w.Weight {
				op = w.Op
				break
			}
			pick -= w.Weight
		}
		sig, _, _ := ir.Signature(op)
		budgets := make([]int, len(sig))
		remaining := budget - 1
		for i, t := range sig {
			if t == ir.Bool {
				budgets[i] = 1
				remaining--
			}
		}
		for ; remaining > 0; remaining-- {
			budgets[rng.intn(len(sig))]++
		}
		args := make([]int, len(sig))
		for i, t := range sig {
			args[i] = build(t, budgets[i])
		}
		nodes = append(nodes, ir.Operation(op, args...))
		return len(nodes) - 1
	}
	root := build(ir.BV4, o.TargetOperations)
	program, err := ir.New(ir.Spec(ir.GraphSpec{Nodes: nodes, Root: root}))
	return program, o, err
}

// FamilyID is deliberately conservative: the complete expanded expression is
// abstracted, every BV4 leaf is a wildcard, commutative children are sorted,
// and sharing is unfolded. Common proper subexpressions alone do not match.
// It does not claim to classify all algebraically related functions.
func FamilyID(p *ir.Program) (string, error) {
	if err := p.CheckSize(); err != nil {
		return "", err
	}
	g := p.Expanded().Spec()
	keys := make([]string, len(g.Nodes))
	for i, n := range g.Nodes {
		if n.Op == ir.Input || n.Op == ir.Const {
			keys[i] = "BV4_LEAF"
			continue
		}
		args := make([]string, len(n.Args))
		for j, a := range n.Args {
			args[j] = keys[a]
		}
		switch n.Op {
		case ir.Add, ir.And, ir.Or, ir.Xor, ir.Eq:
			sort.Strings(args)
		}
		keys[i] = hashJSON(struct {
			Op   ir.Op
			Type ir.Type
			Args []string
		}{n.Op, n.Type, args})
	}
	return hashJSON([]string{FamilyVersion, ir.SemanticsID, keys[g.Root]}), nil
}
func depth(p *ir.Program) int {
	g := p.Expanded().Spec()
	depths := make([]int, len(g.Nodes))
	for i, n := range g.Nodes {
		for _, a := range n.Args {
			if depths[a]+1 > depths[i] {
				depths[i] = depths[a] + 1
			}
		}
	}
	return depths[g.Root]
}

// The oracle supplies all expected outputs. The independent fast evaluator is
// only a consistency gate; disagreement aborts generation rather than filtering.
func referenceTask(ctx context.Context, p *ir.Program, id string) (*tasks.Task, error) {
	r, err := verify.Compile(p)
	if err != nil {
		return nil, err
	}
	f, err := eval.Compile(p)
	if err != nil {
		return nil, err
	}
	values := make([]int, tasks.InputCount)
	for x := 0; x < 16; x++ {
		for y := 0; y < 16; y++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			v, err := r.Run(x, y)
			if err != nil {
				return nil, err
			}
			fast, err := f.Run(x, y)
			if err != nil {
				return nil, err
			}
			if v != fast {
				return nil, fmt.Errorf("EVALUATOR_DISAGREEMENT at (%d,%d)", x, y)
			}
			values[16*x+y] = v
		}
	}
	return tasks.New(id, values)
}

// Exhaustively enumerate all legal BV4 programs with zero or one operation.
// This detects trivial long references without claiming general minimality.
func trivialFunctions(ctx context.Context) (map[string]bool, error) {
	result := map[string]bool{}
	leaves := []ir.NodeSpec{ir.InputNode("x"), ir.InputNode("y")}
	for i := 0; i < 16; i++ {
		leaves = append(leaves, ir.Word(i))
	}
	add := func(nodes []ir.NodeSpec) error {
		p, err := ir.New(ir.Spec(ir.GraphSpec{Nodes: nodes, Root: len(nodes) - 1}))
		if err != nil {
			return err
		}
		t, err := referenceTask(ctx, p, "trivial")
		if err != nil {
			return err
		}
		fp, _ := t.FunctionFingerprint()
		result[fp] = true
		return nil
	}
	for _, a := range leaves {
		if err := add([]ir.NodeSpec{a}); err != nil {
			return nil, err
		}
	}
	for _, op := range operations {
		sig, resultType, _ := ir.Signature(op)
		if resultType != ir.BV4 || op == ir.Ite {
			continue
		}
		for _, a := range leaves {
			if len(sig) == 1 {
				if err := add([]ir.NodeSpec{a, ir.Operation(op, 0)}); err != nil {
					return nil, err
				}
				continue
			}
			for _, b := range leaves {
				if err := add([]ir.NodeSpec{a, b, ir.Operation(op, 0, 1)}); err != nil {
					return nil, err
				}
			}
		}
	}
	return result, nil
}
