// Package verify independently interprets a BV4 candidate and checks its
// outputs against a complete specification. It never imports package eval.
package verify

import (
	"fmt"

	"github.com/banditmoscow1337/autoCode/ir"
)

// The reference representation is four Boolean bits, least significant first.
// Arithmetic uses ripple carry/borrow, separate from eval's integer arithmetic.
type word [4]bool
type cell struct {
	bits  word
	truth bool
}
type Interpreter struct {
	graph  ir.GraphSpec
	blocks map[ir.BlockRef]ir.BlockSpec
}

func Compile(p *ir.Program) (*Interpreter, error) {
	if err := p.CheckSize(); err != nil {
		return nil, err
	}
	return &Interpreter{graph: p.Expanded().Spec()}, nil
}

// CompileCompact evaluates CALL/PARAM directly, without using Expanded. It
// provides a separate check of substitution against the expanded fast engine.
// Structural validation and size limits still come from the shared IR.
func CompileCompact(p *ir.Program) (*Interpreter, error) {
	if err := p.CheckSize(); err != nil {
		return nil, err
	}
	spec := p.Spec()
	v := &Interpreter{graph: spec.Graph, blocks: map[ir.BlockRef]ir.BlockSpec{}}
	for _, b := range spec.Blocks {
		v.blocks[ir.BlockRef{ID: b.ID, Version: b.Version}] = b
	}
	return v, nil
}

func encodeWord(n int) word {
	var bits word
	for i := range bits {
		bits[i] = n%2 == 1
		n /= 2
	}
	return bits
}
func decodeWord(bits word) int {
	n := 0
	for i := len(bits) - 1; i >= 0; i-- {
		n *= 2
		if bits[i] {
			n++
		}
	}
	return n
}

func (v *Interpreter) Run(x, y int) (int, error) {
	if v == nil || len(v.graph.Nodes) == 0 {
		return 0, fmt.Errorf("uninitialized reference interpreter")
	}
	if x < 0 || x > 15 || y < 0 || y > 15 {
		return 0, fmt.Errorf("reference input is outside BV4: (%d,%d)", x, y)
	}
	xBits, yBits := encodeWord(x), encodeWord(y)
	var visit func(ir.GraphSpec, int, map[string]cell) (cell, error)
	visit = func(g ir.GraphSpec, id int, params map[string]cell) (cell, error) {
		n := g.Nodes[id]
		switch n.Op {
		case ir.Input:
			if n.Input == "x" {
				return cell{bits: xBits}, nil
			}
			return cell{bits: yBits}, nil
		case ir.Const:
			return cell{bits: encodeWord(*n.Value)}, nil
		case ir.Param:
			value, ok := params[n.Param]
			if !ok {
				return cell{}, fmt.Errorf("unbound parameter %q", n.Param)
			}
			return value, nil
		case ir.Call:
			b, ok := v.blocks[*n.Block]
			if !ok {
				return cell{}, fmt.Errorf("missing block %v", n.Block)
			}
			local := make(map[string]cell, len(b.Parameters))
			for i, name := range b.Parameters {
				value, err := visit(g, n.Args[i], params)
				if err != nil {
					return cell{}, err
				}
				local[name] = value
			}
			return visit(b.Body, b.Body.Root, local)
		}
		a, err := visit(g, n.Args[0], params)
		if err != nil {
			return cell{}, err
		}
		if n.Op == ir.Ite {
			if a.truth {
				return visit(g, n.Args[1], params)
			}
			return visit(g, n.Args[2], params)
		}
		var b cell
		if len(n.Args) > 1 {
			b, err = visit(g, n.Args[1], params)
			if err != nil {
				return cell{}, err
			}
		}
		var out cell
		switch n.Op {
		case ir.Add:
			carry := false
			for i := 0; i < 4; i++ {
				aBit, bBit := a.bits[i], b.bits[i]
				out.bits[i] = (aBit != bBit) != carry
				carry = (aBit && bBit) || (carry && (aBit != bBit))
			}
		case ir.Sub:
			borrow := false
			for i := 0; i < 4; i++ {
				aBit, bBit := a.bits[i], b.bits[i]
				out.bits[i] = (aBit != bBit) != borrow
				borrow = (!aBit && (bBit || borrow)) || (bBit && borrow)
			}
		case ir.And:
			for i := 0; i < 4; i++ {
				out.bits[i] = a.bits[i] && b.bits[i]
			}
		case ir.Or:
			for i := 0; i < 4; i++ {
				out.bits[i] = a.bits[i] || b.bits[i]
			}
		case ir.Xor:
			for i := 0; i < 4; i++ {
				out.bits[i] = a.bits[i] != b.bits[i]
			}
		case ir.Not:
			for i := 0; i < 4; i++ {
				out.bits[i] = !a.bits[i]
			}
		case ir.Shl1:
			for i := 1; i < 4; i++ {
				out.bits[i] = a.bits[i-1]
			}
		case ir.Lshr1:
			for i := 0; i < 3; i++ {
				out.bits[i] = a.bits[i+1]
			}
		case ir.Eq:
			out.truth = a.bits == b.bits
		case ir.Ult:
			for i := 3; i >= 0; i-- {
				if a.bits[i] != b.bits[i] {
					out.truth = !a.bits[i]
					break
				}
			}
		default:
			return cell{}, fmt.Errorf("unsupported reference opcode %q", n.Op)
		}
		return out, nil
	}
	result, err := visit(v.graph, v.graph.Root, nil)
	if err != nil {
		return 0, err
	}
	return decodeWord(result.bits), nil
}
