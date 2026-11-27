package library

import (
	"context"
	"fmt"
	"reflect"

	"github.com/banditmoscow1337/autoCode/eval"
	"github.com/banditmoscow1337/autoCode/internal/strictjson"
	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/verify"
)

// invocation embeds Bool outputs in ITE(result,1,0). This wrapper is solely a
// check harness, not part of the stored definition or its expansion cost.
func invocation(d ir.BlockSpec) (*ir.Program, error) {
	if len(d.Parameters) < 1 || len(d.Parameters) > 2 {
		return nil, fmt.Errorf("one or two BV4 parameters required")
	}
	nodes := []ir.NodeSpec{ir.InputNode("x")}
	args := []int{0}
	if len(d.Parameters) == 2 {
		nodes = append(nodes, ir.InputNode("y"))
		args = append(args, 1)
	}
	root := len(nodes)
	nodes = append(nodes, ir.CallNode(ir.BlockRef{ID: d.ID, Version: d.Version}, d.OutputType, args...))
	if d.OutputType == ir.Bool {
		nodes = append(nodes, ir.Word(1), ir.Word(0), ir.Operation(ir.Ite, root, root+1, root+2))
		root = len(nodes) - 1
	}
	return ir.New(ir.Spec(ir.GraphSpec{Nodes: nodes, Root: root}, d))
}

// CheckDefinition independently executes the compact call and its expanded
// graph on all 16 or 256 parameter bindings, with both primitive engines.
// Alternative definitions and hierarchical mining are deliberately unsupported.
func CheckDefinition(ctx context.Context, d ir.BlockSpec) (Check, error) {
	if ctx == nil {
		return Check{}, fmt.Errorf("context required")
	}
	if err := ctx.Err(); err != nil {
		return Check{}, err
	}
	for _, n := range d.Body.Nodes {
		if n.Op == ir.Call {
			return Check{}, fmt.Errorf("stage 8 definitions must be primitive; dependencies must be empty")
		}
	}
	p, err := invocation(d)
	if err != nil {
		return Check{}, err
	}
	if err = p.CheckSize(); err != nil {
		return Check{}, err
	}
	direct, err := verify.CompileCompact(p)
	if err != nil {
		return Check{}, err
	}
	fast, err := eval.Compile(p)
	if err != nil {
		return Check{}, err
	}
	ref, err := verify.Compile(p)
	if err != nil {
		return Check{}, err
	}
	result := Check{Method: CheckMethod, Status: "VERIFIED", ExpandedStructuralHash: p.StructuralHash()}
	table := []byte{}
	ys := 16
	if len(d.Parameters) == 1 {
		ys = 1
	}
	for x := 0; x < 16; x++ {
		for y := 0; y < ys; y++ {
			if err := ctx.Err(); err != nil {
				return Check{}, err
			}
			a, err := direct.Run(x, y)
			if err != nil {
				return Check{}, err
			}
			b, err := fast.Run(x, y)
			if err != nil {
				return Check{}, err
			}
			c, err := ref.Run(x, y)
			if err != nil {
				return Check{}, err
			}
			if a != b || b != c {
				return Check{}, fmt.Errorf("block execution/expansion disagreement at (%d,%d): %d/%d/%d", x, y, a, b, c)
			}
			table = append(table, byte(a))
			result.CheckedInputs++
		}
	}
	result.TableDigest = digest(table)
	return result, nil
}

func checkCandidates(ctx context.Context, p *Pool) error {
	for i := range p.Candidates {
		c := &p.Candidates[i]
		checked, err := CheckDefinition(ctx, c.Definition)
		if err != nil {
			return fmt.Errorf("%s: %w", c.Definition.ID, err)
		}
		c.Check = checked
	}
	return ctx.Err()
}

// DecodePool validates definitions and recomputes every exhaustive check. Source
// provenance additionally requires Audit with the original receipted corpus.
func DecodePool(ctx context.Context, raw []byte) (Pool, error) {
	var p Pool
	if err := strictjson.Decode(raw, &p); err != nil {
		return p, err
	}
	if ctx == nil {
		return p, fmt.Errorf("context required")
	}
	if err := p.Config.Validate(); err != nil {
		return p, err
	}
	if p.SchemaVersion != Version || p.SemanticsID != ir.SemanticsID || (p.SourceKind != "training_receipts" && p.SourceKind != "engineering_control") || p.AcceptedSolutions < 0 || p.TrainingTasks < p.AcceptedSolutions || p.ExaminedSubsets < 0 || len(p.Candidates) > p.Config.MaxCandidates {
		return p, fmt.Errorf("incompatible pool")
	}
	previous := ""
	occurrences := 0
	for _, c := range p.Candidates {
		d := c.Definition
		hash := digest(definitionKey(d))
		if hash != c.StructuralDigest || d.ID != "b_"+hash || d.ID <= previous || d.Version != "1" || len(c.Dependencies) != 0 || len(c.ParameterTypes) != len(d.Parameters) {
			return p, fmt.Errorf("noncanonical definition identity or dependency")
		}
		previous = d.ID
		for i, name := range d.Parameters {
			if name != fmt.Sprintf("p%d", i) || c.ParameterTypes[i] != ir.BV4 {
				return p, fmt.Errorf("noncanonical parameter")
			}
		}
		program, err := invocation(d)
		if err != nil {
			return p, err
		}
		if !reflect.DeepEqual(program.Spec().Blocks[0], d) {
			return p, fmt.Errorf("noncanonical definition body")
		}
		size := 0
		for _, n := range d.Body.Nodes {
			if _, _, ok := ir.Signature(n.Op); ok {
				size++
			}
		}
		if size != c.ExpandedOperations || size < p.Config.MinOperations || size > p.Config.MaxOperations {
			return p, fmt.Errorf("invalid expansion cost")
		}
		checked, err := CheckDefinition(ctx, d)
		if err != nil {
			return p, err
		}
		if !reflect.DeepEqual(checked, c.Check) {
			return p, fmt.Errorf("saved check differs from exhaustive replay")
		}
		tasks := map[string]bool{}
		for _, o := range c.Origins {
			if o.TaskID == "" || o.Attempt < 0 || o.Root < 0 || len(o.Arguments) != len(d.Parameters) || len(o.Operations) != size {
				return p, fmt.Errorf("invalid occurrence")
			}
			tasks[o.TaskID] = true
		}
		if len(tasks) == 0 || len(tasks) != c.TaskSupport || c.TaskSupport > p.AcceptedSolutions {
			return p, fmt.Errorf("invalid distinct task support")
		}
		occurrences += len(c.Origins)
	}
	if occurrences != p.Occurrences || occurrences > p.Config.MaxOccurrences {
		return p, fmt.Errorf("occurrence count mismatch")
	}
	return p, ctx.Err()
}
