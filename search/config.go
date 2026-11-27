// Package search implements A-D using one enumerator and counterexample loop.
// Engineering outcomes here are not the resource-accounted experiment statuses.
package search

import (
	"fmt"
	"github.com/banditmoscow1337/autoCode/internal/strictjson"
	"github.com/banditmoscow1337/autoCode/ir"
)

const GrammarID = "bv4-primitives-ordered-dag-a-v1"

// Config bounds an engineering run. None of these counts is a CPU/RSS limit.
// Every limit is explicit in the serialized result, including defaults.
type Config struct {
	SchemaVersion         string         `json:"schema_version"`
	Variant               string         `json:"variant"`
	GrammarID             string         `json:"grammar_id"`
	MaxOperations         int            `json:"max_operations"`
	MaxCandidates         uint64         `json:"max_candidates"`
	MaxConstructionSteps  uint64         `json:"max_construction_steps"`
	MaxBufferedCandidates int            `json:"max_buffered_candidates"`
	MaxBufferedKeyBytes   int            `json:"max_buffered_key_bytes"`
	MaxKeyBytes           int            `json:"max_key_bytes"`
	OperationWeights      map[ir.Op]int  `json:"operation_weights,omitempty"`
	Blocks                []ir.BlockSpec `json:"blocks,omitempty"`
}

func DefaultConfig() Config {
	return Config{SchemaVersion: "1.0.0", Variant: "A", GrammarID: GrammarID, MaxOperations: 3, MaxCandidates: 200000, MaxConstructionSteps: 20000000, MaxBufferedCandidates: 100000, MaxBufferedKeyBytes: 64 << 20, MaxKeyBytes: 1 << 20}
}
func (c Config) Validate() error {
	if c.SchemaVersion != "1.0.0" || (c.Variant != "A" && c.Variant != "B" && c.Variant != "C" && c.Variant != "D") || (c.GrammarID != GrammarID && c.GrammarID != GrammarIDBottomUpOE && c.GrammarID != GrammarIDEUSolver) {
		return fmt.Errorf("unsupported search schema, variant or grammar")
	}
	if c.MaxOperations < 0 || c.MaxOperations > ir.MaxExpandedSize {
		return fmt.Errorf("max_operations must be in 0..%d", ir.MaxExpandedSize)
	}
	if c.MaxCandidates == 0 || c.MaxConstructionSteps == 0 || c.MaxBufferedCandidates <= 0 || c.MaxBufferedKeyBytes <= 0 || c.MaxKeyBytes <= 0 {
		return fmt.Errorf("all work and buffer limits must be positive")
	}
	if c.Variant == "A" && len(c.OperationWeights) != 0 {
		return fmt.Errorf("A requires unit symbol weights; operation_weights must be absent")
	}
	if c.Variant != "A" {
		if len(c.OperationWeights) != len(PrimitiveOrder()) {
			return fmt.Errorf("learned variants require all eleven operation weights")
		}
		for _, op := range PrimitiveOrder() {
			if c.OperationWeights[op] < 1 || c.OperationWeights[op] > MaxOperationWeight {
				return fmt.Errorf("weight for %s must be in 1..%d", op, MaxOperationWeight)
			}
		}
	}
	return c.validateBlocks()
}

// Clone freezes mutable weight maps before a run or an observer can retain them.
func (c Config) Clone() Config {
	c.Blocks = cloneBlocks(c.Blocks)
	if c.OperationWeights != nil {
		weights := make(map[ir.Op]int, len(c.OperationWeights))
		for op, weight := range c.OperationWeights {
			weights[op] = weight
		}
		c.OperationWeights = weights
	}
	return c
}
func DecodeConfig(data []byte) (Config, error) {
	var c Config
	if err := strictjson.Decode(data, &c); err != nil {
		return Config{}, err
	}
	return c, c.Validate()
}

type stopError struct{ reason string }

func (e *stopError) Error() string { return e.reason }

// Stats distinguishes constructing a whole priority bucket from testing its
// BV4-root candidates. A stopped partial bucket is never tested out of order.
type Stats struct {
	ConstructionSteps      uint64 `json:"construction_steps"`
	GeneratedCandidates    uint64 `json:"generated_candidates"`
	TestedCandidates       uint64 `json:"tested_candidates"`
	SampleEvaluations      uint64 `json:"sample_evaluations"`
	CheckerCalls           uint64 `json:"checker_calls"`
	Counterexamples        int    `json:"counterexamples"`
	PeakBufferedCandidates int    `json:"peak_buffered_candidates"`
	PeakBufferedKeyBytes   int    `json:"peak_buffered_key_bytes"`
	CompletedBuckets       int    `json:"completed_buckets"`
}
