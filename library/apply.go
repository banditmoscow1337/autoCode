package library

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/banditmoscow1337/autoCode/conformance"
	"github.com/banditmoscow1337/autoCode/eval"
	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/verify"
)

type Application struct {
	SchemaVersion          string `json:"schema_version"`
	BlockID                string `json:"block_id"`
	MatchedRoot            int    `json:"matched_root"`
	ArgumentNodes          []int  `json:"argument_nodes"`
	OriginalStructuralHash string `json:"original_structural_hash"`
	ExpandedStructuralHash string `json:"expanded_structural_hash"`
	ExpandedOperations     int    `json:"expanded_operations"`
	CheckedInputs          int    `json:"checked_inputs"`
}

func match(d ir.BlockSpec, g ir.GraphSpec, root int) ([]int, bool) {
	bindings := map[string]int{}
	shared := map[int]int{}
	var visit func(int, int) bool
	visit = func(pattern, target int) bool {
		if old, ok := shared[pattern]; ok {
			return old == target
		}
		a, b := d.Body.Nodes[pattern], g.Nodes[target]
		if a.Type != b.Type {
			return false
		}
		if a.Op == ir.Param {
			if old, ok := bindings[a.Param]; ok {
				return old == target
			}
			bindings[a.Param] = target
			shared[pattern] = target
			return true
		}
		if a.Op != b.Op || len(a.Args) != len(b.Args) {
			return false
		}
		if a.Op == ir.Const && *a.Value != *b.Value {
			return false
		}
		for i, id := range a.Args {
			if !visit(id, b.Args[i]) {
				return false
			}
		}
		shared[pattern] = target
		return true
	}
	if !visit(d.Body.Root, root) {
		return nil, false
	}
	args := make([]int, len(d.Parameters))
	for i, name := range d.Parameters {
		id, ok := bindings[name]
		if !ok {
			return nil, false
		}
		args[i] = id
	}
	return args, true
}

// Apply replaces one deterministic structural match (the first canonical node).
// Parameters may bind arbitrary BV4 expressions, including the same expression.
// Rebuilding from the root preserves any internal nodes used elsewhere. A full
// expansion must match the original exact primitive graph, not just its outputs.
func Apply(ctx context.Context, p *ir.Program, d ir.BlockSpec) (*ir.Program, Application, error) {
	result := Application{SchemaVersion: Version, BlockID: d.ID, MatchedRoot: -1}
	if err := p.CheckSize(); err != nil {
		return nil, result, err
	}
	if len(p.Spec().Blocks) != 0 {
		return nil, result, fmt.Errorf("apply-block expects a primitive target")
	}
	if _, err := CheckDefinition(ctx, d); err != nil {
		return nil, result, err
	}
	g := p.Expanded().Spec()
	selected := -1
	var bindings []int
	for root := range g.Nodes {
		if args, ok := match(d, g, root); ok {
			selected = root
			bindings = args
			break
		}
	}
	if selected < 0 {
		return nil, result, fmt.Errorf("NO_MATCH: no occurrence of %s", d.ID)
	}
	nodes := []ir.NodeSpec{}
	ids := map[int]int{}
	var rebuild func(int) int
	rebuild = func(id int) int {
		if mapped, ok := ids[id]; ok {
			return mapped
		}
		n := g.Nodes[id]
		if id == selected {
			n = ir.CallNode(ir.BlockRef{ID: d.ID, Version: d.Version}, d.OutputType, bindings...)
		}
		n.Args = append([]int(nil), n.Args...)
		for i, a := range n.Args {
			n.Args[i] = rebuild(a)
		}
		mapped := len(nodes)
		nodes = append(nodes, n)
		ids[id] = mapped
		return mapped
	}
	root := rebuild(g.Root)
	compact, err := ir.New(ir.Spec(ir.GraphSpec{Nodes: nodes, Root: root}, d))
	if err != nil {
		return nil, result, err
	}
	if err = compact.CheckSize(); err != nil {
		return nil, result, err
	}
	if !bytes.Equal(jsonBytes(p.ExpandedSpec()), jsonBytes(compact.ExpandedSpec())) {
		return nil, result, fmt.Errorf("substitution changed the primitive graph")
	}
	f, err := eval.Compile(p)
	if err != nil {
		return nil, result, err
	}
	direct, err := verify.CompileCompact(compact)
	if err != nil {
		return nil, result, err
	}
	agreement, err := conformance.Compare(ctx, f, direct)
	if err != nil {
		return nil, result, err
	}
	if _, err = conformance.Audit(ctx, compact); err != nil {
		return nil, result, err
	}
	result = Application{Version, d.ID, selected, bindings, p.StructuralHash(), compact.StructuralHash(), compact.ExpandedSize(), agreement.CheckedInputs}
	return compact, result, nil
}

func ApplyFile(ctx context.Context, poolPath, blockID, graphPath, out string) (Application, error) {
	raw, err := os.ReadFile(poolPath)
	if err != nil {
		return Application{}, err
	}
	pool, err := DecodePool(ctx, raw)
	if err != nil {
		return Application{}, err
	}
	var def *ir.BlockSpec
	for _, c := range pool.Candidates {
		if c.Definition.ID == blockID {
			d := c.Definition
			def = &d
			break
		}
	}
	if def == nil {
		return Application{}, fmt.Errorf("block %q is absent from checked pool", blockID)
	}
	raw, err = os.ReadFile(graphPath)
	if err != nil {
		return Application{}, err
	}
	p, err := ir.Decode(raw)
	if err != nil {
		return Application{}, err
	}
	compressed, result, err := Apply(ctx, p, *def)
	if err != nil {
		return result, err
	}
	if err = os.Mkdir(out, 0755); err != nil {
		return result, err
	}
	for _, f := range []struct {
		name  string
		value any
	}{{"compact.json", compressed.Spec()}, {"expanded.json", compressed.ExpandedSpec()}, {"application.json", result}} {
		if _, err = writeJSON(filepath.Join(out, f.name), f.value); err != nil {
			return result, err
		}
	}
	return result, nil
}
