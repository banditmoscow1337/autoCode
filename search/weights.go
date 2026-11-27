package search

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/banditmoscow1337/autoCode/ir"
)

// An explicit finite bound makes the complete cost range fit in int even on
// 32-bit hosts: at most 12*64 primitive cost plus 18 unit-cost terminals.
const MaxOperationWeight = 64

func PrimitiveOrder() []ir.Op {
	return []ir.Op{ir.Add, ir.Sub, ir.And, ir.Or, ir.Xor, ir.Not, ir.Shl1, ir.Lshr1, ir.Eq, ir.Ult, ir.Ite}
}
func (c Config) operationWeight(op ir.Op) int {
	if c.Variant == "A" {
		return 1
	}
	return c.OperationWeights[op]
}

// SymbolWeights includes every terminal explicitly. Only primitive weights are
// learned in stage 7; terminals remain one in A and B.
func (c Config) SymbolWeights() map[string]int {
	weights := map[string]int{"INPUT:x": 1, "INPUT:y": 1}
	for i := 0; i < 16; i++ {
		weights[fmt.Sprintf("CONST:%d", i)] = 1
	}
	for _, op := range PrimitiveOrder() {
		weights[string(op)] = c.operationWeight(op)
	}
	for _, d := range c.Blocks {
		weights["CALL:"+d.ID+"@"+d.Version] = c.blockWeight(d)
	}
	return weights
}
func (c Config) WeightTableJSON() []byte {
	format := "a-unit-symbol-weights-v1"
	if c.Variant != "A" {
		format = "b-primitive-symbol-weights-v1"
	}
	if len(c.Blocks) > 0 {
		format = "cd-mean-primitive-symbol-weights-v1"
	}
	data, err := json.Marshal(struct {
		Format  string         `json:"format"`
		Symbols map[string]int `json:"symbols"`
	}{format, c.SymbolWeights()})
	if err != nil {
		panic(err)
	}
	return data
}
func (c Config) WeightTableDigest() string {
	sum := sha256.Sum256(c.WeightTableJSON())
	return hex.EncodeToString(sum[:])
}
func (c Config) Cost(p *ir.Program) (int, error) {
	if err := c.Validate(); err != nil {
		return 0, err
	}
	if err := p.CheckSize(); err != nil {
		return 0, err
	}
	return c.programCost(p)
}
func (c Config) programCost(p *ir.Program) (int, error) {
	cost := 0
	for _, n := range p.Compact().Spec().Nodes {
		switch n.Op {
		case ir.Input, ir.Const:
			cost++
		case ir.Call:
			found := false
			for _, d := range c.Blocks {
				if n.Block.ID == d.ID && n.Block.Version == d.Version {
					cost += c.blockWeight(d)
					found = true
					break
				}
			}
			if !found {
				return 0, fmt.Errorf("call outside frozen library")
			}
		default:
			if _, _, ok := ir.Signature(n.Op); !ok {
				return 0, fmt.Errorf("symbol %s is outside search grammar", n.Op)
			}
			cost += c.operationWeight(n.Op)
		}
	}
	return cost, nil
}
