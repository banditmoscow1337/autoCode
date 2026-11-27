// Package eval compiles a validated BV4 graph into a small register program.
// Its arithmetic and state are independent of package verify.
package eval

import (
	"fmt"

	"github.com/banditmoscow1337/autoCode/ir"
)

const maxRegisters = ir.MaxExpandedSize + 2 + 16 // primitives, inputs, constants

type instruction struct {
	op      ir.Op
	args    [3]int
	literal uint8
	inputY  bool
}
type value struct {
	word  uint8
	truth bool
}

// Evaluator is immutable and safe for concurrent calls. Each Run has fresh
// stack-local registers; no result cache is shared with another call or checker.
type Evaluator struct {
	code []instruction
	root int
}

func Compile(p *ir.Program) (*Evaluator, error) {
	if err := p.CheckSize(); err != nil {
		return nil, err
	}
	g := p.Expanded()
	if g.Len() > maxRegisters {
		return nil, fmt.Errorf("invalid expanded graph: %d registers", g.Len())
	}
	e := &Evaluator{code: make([]instruction, g.Len()), root: g.Root()}
	for i := 0; i < g.Len(); i++ {
		n, _ := g.Node(i)
		op := n.Opcode()
		step := instruction{op: op}
		copy(step.args[:], n.Arguments())
		switch op {
		case ir.Input:
			step.inputY = n.InputName() == "y"
		case ir.Const:
			v, _ := n.Constant()
			step.literal = uint8(v)
		case ir.Add, ir.Sub, ir.And, ir.Or, ir.Xor, ir.Not, ir.Shl1, ir.Lshr1, ir.Eq, ir.Ult, ir.Ite:
		default:
			return nil, fmt.Errorf("unexpanded or unknown opcode %q", op)
		}
		e.code[i] = step
	}
	return e, nil
}

func (e *Evaluator) Run(x, y int) (int, error) {
	if e == nil || len(e.code) == 0 {
		return 0, fmt.Errorf("uninitialized evaluator")
	}
	if x < 0 || x > 15 || y < 0 || y > 15 {
		return 0, fmt.Errorf("BV4 inputs must be integers in 0..15; got (%d,%d)", x, y)
	}
	var r [maxRegisters]value
	for i, s := range e.code {
		a, b := r[s.args[0]], r[s.args[1]]
		switch s.op {
		case ir.Input:
			if s.inputY {
				r[i].word = uint8(y)
			} else {
				r[i].word = uint8(x)
			}
		case ir.Const:
			r[i].word = s.literal
		case ir.Add:
			r[i].word = (a.word + b.word) & 15
		case ir.Sub:
			r[i].word = uint8((int(a.word) - int(b.word) + 16) & 15)
		case ir.And:
			r[i].word = a.word & b.word
		case ir.Or:
			r[i].word = a.word | b.word
		case ir.Xor:
			r[i].word = a.word ^ b.word
		case ir.Not:
			r[i].word = (^a.word) & 15
		case ir.Shl1:
			r[i].word = (a.word << 1) & 15
		case ir.Lshr1:
			r[i].word = a.word >> 1
		case ir.Eq:
			r[i].truth = a.word == b.word
		case ir.Ult:
			r[i].truth = a.word < b.word
		case ir.Ite:
			if a.truth {
				r[i].word = b.word
			} else {
				r[i].word = r[s.args[2]].word
			}
		default:
			return 0, fmt.Errorf("unknown instruction %q", s.op)
		}
	}
	return int(r[e.root].word), nil
}

// Table enumerates x in the outer loop, y in the inner loop (index 16*x+y).
func (e *Evaluator) Table() ([256]uint8, error) {
	var table [256]uint8
	for x := 0; x < 16; x++ {
		for y := 0; y < 16; y++ {
			v, err := e.Run(x, y)
			if err != nil {
				return [256]uint8{}, err
			}
			table[16*x+y] = uint8(v)
		}
	}
	return table, nil
}
