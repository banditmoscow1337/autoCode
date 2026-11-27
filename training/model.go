package training

import (
	"fmt"

	"github.com/banditmoscow1337/autoCode/experiment"
	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/search"
	"github.com/banditmoscow1337/autoCode/tasks"
)

type Frequency struct {
	Op          ir.Op  `json:"op"`
	Count       uint64 `json:"count"`
	Numerator   uint64 `json:"probability_numerator"`
	Denominator uint64 `json:"probability_denominator"`
	Weight      int    `json:"weight"`
}
type Model struct {
	SchemaVersion     string        `json:"schema_version"`
	SemanticsID       string        `json:"semantics_id"`
	Recipe            string        `json:"recipe"`
	Smoothing         uint64        `json:"smoothing"`
	CorpusDigest      string        `json:"corpus_digest"`
	SolvedTasks       int           `json:"solved_tasks"`
	TotalOperations   uint64        `json:"total_operations"`
	State             string        `json:"state"`
	Frequencies       []Frequency   `json:"frequencies"`
	OperationWeights  map[ir.Op]int `json:"operation_weights"`
	WeightTableDigest string        `json:"weight_table_digest"`
}

// relativeWeight = 1+ceil(log2(maxNumerator/numerator)). Exact integer
// arithmetic avoids floating point boundaries. Uniform data gives A's unit
// costs; unseen operations remain finite, positive and in the grammar.
func relativeWeight(maxNumerator, numerator uint64) int {
	w := 1
	for numerator < maxNumerator {
		numerator *= 2
		w++
	}
	return w
}

// Fit consumes only an audited, complete Corpus (LoadCorpus validates receipts
// and independently rechecks every accepted graph). No reference fallback.
func fit(c *Corpus, corpusDigest string) (Model, error) {
	m := Model{SchemaVersion: Version, SemanticsID: ir.SemanticsID, Recipe: c.Config.Recipe, Smoothing: c.Config.Smoothing, CorpusDigest: corpusDigest, State: "trained", Frequencies: []Frequency{}, OperationWeights: map[ir.Op]int{}}
	if err := c.Config.Validate(); err != nil {
		return m, err
	}
	if !c.Complete || len(c.Attempts) != len(c.Inputs) {
		return m, fmt.Errorf("cannot fit incomplete corpus")
	}
	counts := map[ir.Op]uint64{}
	for _, a := range c.Attempts {
		if a.Status != experiment.Solved {
			if a.Accepted != nil {
				return m, fmt.Errorf("unaccepted graph in corpus")
			}
			continue
		}
		if a.Accepted == nil || a.RecheckedInputs != tasks.InputCount {
			return m, fmt.Errorf("missing independent acceptance")
		}
		p, err := ir.New(*a.Accepted)
		if err != nil {
			return m, err
		}
		if len(a.Accepted.Blocks) != 0 || p.CheckSize() != nil || p.ExpandedSize() > c.Config.Run.Search.MaxOperations {
			return m, fmt.Errorf("nonprimitive or oversized training graph")
		}
		m.SolvedTasks++
		for _, n := range p.Expanded().Spec().Nodes {
			if n.Op == ir.Input || n.Op == ir.Const {
				continue
			}
			counts[n.Op]++
			m.TotalOperations++
		}
	}
	if m.TotalOperations > 1<<52 {
		return m, fmt.Errorf("operation counts exceed exact weight domain")
	}
	if m.SolvedTasks == 0 {
		m.State = "prior_only_no_solutions"
	} else if m.TotalOperations == 0 {
		m.State = "prior_only_no_operations"
	}
	maxCount := uint64(0)
	for _, op := range search.PrimitiveOrder() {
		maxCount = max(maxCount, counts[op])
	}
	denominator := m.TotalOperations + uint64(len(search.PrimitiveOrder()))*m.Smoothing
	for _, op := range search.PrimitiveOrder() {
		numerator := counts[op] + m.Smoothing
		weight := relativeWeight(maxCount+m.Smoothing, numerator)
		if c.Config.Recipe == RecipeSoftCap2 && weight > 2 {
			weight = 2
		}
		m.Frequencies = append(m.Frequencies, Frequency{op, counts[op], numerator, denominator, weight})
		m.OperationWeights[op] = weight
	}
	cfg := search.DefaultConfig()
	cfg.Variant = "B"
	cfg.OperationWeights = m.OperationWeights
	if err := cfg.Validate(); err != nil {
		return m, err
	}
	m.WeightTableDigest = cfg.WeightTableDigest()
	return m, nil
}
