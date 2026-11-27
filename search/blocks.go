package search

import (
	"encoding/json"
	"fmt"
	"reflect"

	"github.com/banditmoscow1337/autoCode/ir"
)

const MaxLibraryBlocks = 32
const BlockWeightRule = "ceil-mean-primitive-weight-v1"

func cloneBlocks(defs []ir.BlockSpec) []ir.BlockSpec {
	if defs == nil {
		return nil
	}
	raw, _ := json.Marshal(defs)
	var result []ir.BlockSpec
	if err := json.Unmarshal(raw, &result); err != nil {
		panic(err)
	}
	return result
}

func (c Config) validateBlocks() error {
	if len(c.Blocks) > MaxLibraryBlocks || (len(c.Blocks) > 0 && c.Variant != "C" && c.Variant != "D") {
		return fmt.Errorf("only C/D may use at most 32 blocks")
	}
	previous := ""
	for _, d := range c.Blocks {
		if d.ID <= previous || d.Version != "1" {
			return fmt.Errorf("blocks must have unique sorted IDs and version 1")
		}
		previous = d.ID
		size := 0
		for _, n := range d.Body.Nodes {
			if n.Op == ir.Call {
				return fmt.Errorf("hierarchical definitions are outside stage 9")
			}
			if _, _, ok := ir.Signature(n.Op); ok {
				size++
			}
		}
		if size < 2 || size > 6 {
			return fmt.Errorf("block body must have 2..6 primitive operations")
		}
		// Validate even unused definitions, including reachability of parameters.
		p, err := ir.New(ir.Spec(ir.GraphSpec{Nodes: []ir.NodeSpec{ir.InputNode("x")}, Root: 0}, d))
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(p.Spec().Blocks[0], d) {
			return fmt.Errorf("block body must be canonical")
		}
	}
	return nil
}

// C and D use exactly the same positive symbol weight. Definition storage is
// accounted by selection; the online cost counts each reachable call once.
func (c Config) blockWeight(d ir.BlockSpec) int {
	sum, count := 0, 0
	for _, n := range d.Body.Nodes {
		if _, _, ok := ir.Signature(n.Op); ok {
			sum += c.operationWeight(n.Op)
			count++
		}
	}
	if count == 0 {
		return 1
	} // Validate rejects this before search.
	return (sum + count - 1) / count
}

func (c Config) LibraryJSON() []byte {
	defs := c.Blocks
	if len(defs) == 0 {
		defs = []ir.BlockSpec{}
	}
	b, err := json.Marshal(struct {
		Format    string         `json:"format"`
		Semantics string         `json:"semantics_id"`
		Blocks    []ir.BlockSpec `json:"blocks"`
	}{"block-library-sha256-v1", ir.SemanticsID, defs})
	if err != nil {
		panic(err)
	}
	return b
}

// Disabling blocks preserves every B primitive weight and engineering limit.
func (c Config) WithoutBlocks() Config {
	c = c.Clone()
	c.Variant = "B"
	c.Blocks = nil
	return c
}

// CheckProgram binds a final candidate to the exact frozen definitions and
// both declared size bounds, including compact calls that share expansions.
func (c Config) CheckProgram(p *ir.Program) error {
	if err := p.CheckSize(); err != nil {
		return err
	}
	compactOperations := 0
	for _, n := range p.Compact().Spec().Nodes {
		if n.Op != ir.Input && n.Op != ir.Const {
			compactOperations++
		}
	}
	if p.ExpandedSize() > c.MaxOperations || compactOperations > c.MaxOperations {
		return fmt.Errorf("candidate outside declared size bounds")
	}
	want := c.Blocks
	if len(want) == 0 {
		want = []ir.BlockSpec{}
	}
	if !reflect.DeepEqual(p.Spec().Blocks, want) {
		return fmt.Errorf("candidate differs from frozen library")
	}
	return nil
}

type symbol struct {
	op     ir.Op
	args   []ir.Type
	typ    ir.Type
	block  *ir.BlockRef
	weight int
	prefix string
}

func (e *enumerator) symbols() []symbol {
	out := []symbol{}
	for _, op := range e.ops {
		args, typ, _ := ir.Signature(op)
		out = append(out, symbol{op, args, typ, nil, e.cfg.operationWeight(op), `["O","` + string(op) + `",[`})
	}
	for _, d := range e.cfg.Blocks {
		args := make([]ir.Type, len(d.Parameters))
		for i := range args {
			args[i] = ir.BV4
		}
		ref := ir.BlockRef{ID: d.ID, Version: d.Version}
		out = append(out, symbol{ir.Call, args, d.OutputType, &ref, e.cfg.blockWeight(d), `["M","` + d.ID + `","` + d.Version + `",[`})
	}
	return out
}
