package experiment

import (
	"encoding/hex"
	"fmt"
	"math"
)

// Preparation is attributed once per variant/corpus, never once per task.
// Run.Resources remains the online cost; adding this to every run would count
// the shared corpus repeatedly. A deliberately has no Preparation.
type Preparation struct {
	Scope              string `json:"scope"`
	CorpusDigest       string `json:"corpus_digest"`
	ModelDigest        string `json:"model_digest"`
	WeightTableDigest  string `json:"weight_table_digest"`
	TrainingCPUNS      int64  `json:"training_cpu_ns"`
	WeightFittingCPUNS int64  `json:"weight_fitting_cpu_ns"`
	PoolDigest         string `json:"pool_digest,omitempty"`
	LibraryDigest      string `json:"library_digest,omitempty"`
	MiningCPUNS        int64  `json:"mining_cpu_ns,omitempty"`
	BlockChecksCPUNS   int64  `json:"block_checks_cpu_ns,omitempty"`
	SelectionCPUNS     int64  `json:"selection_cpu_ns,omitempty"`
}

func (p *Preparation) Validate(weightDigest string) error {
	if p == nil || p.Scope != "once_per_variant_per_corpus" {
		return fmt.Errorf("learned variants require preparation attributed once per variant/corpus")
	}
	for _, s := range []string{p.CorpusDigest, p.ModelDigest, p.WeightTableDigest} {
		b, err := hex.DecodeString(s)
		if err != nil || len(b) != 32 {
			return fmt.Errorf("invalid preparation digest")
		}
	}
	if p.WeightTableDigest != weightDigest || p.TrainingCPUNS < 0 || p.WeightFittingCPUNS < 0 || p.TrainingCPUNS > math.MaxInt64-p.WeightFittingCPUNS {
		return fmt.Errorf("preparation weights mismatch or invalid CPU accounting")
	}
	if p.LibraryDigest != "" {
		for _, s := range []string{p.LibraryDigest, p.PoolDigest} {
			b, err := hex.DecodeString(s)
			if err != nil || len(b) != 32 {
				return fmt.Errorf("invalid library preparation digest")
			}
		}
	} else if p.PoolDigest != "" || p.MiningCPUNS != 0 || p.BlockChecksCPUNS != 0 || p.SelectionCPUNS != 0 {
		return fmt.Errorf("library preparation without library")
	}
	total := p.TrainingCPUNS + p.WeightFittingCPUNS
	for _, n := range []int64{p.MiningCPUNS, p.BlockChecksCPUNS, p.SelectionCPUNS} {
		if n < 0 || n > math.MaxInt64-total {
			return fmt.Errorf("invalid preparation CPU total")
		}
		total += n
	}
	return nil
}
func (c Config) Clone() Config {
	c.CPULimits = append([]CPUBudget(nil), c.CPULimits...)
	c.Search = c.Search.Clone()
	if c.Preparation != nil {
		p := *c.Preparation
		c.Preparation = &p
	}
	return c
}

// ProcessUsage uses the same OS collector as Run. A dedicated CLI process is
// required: this CPU includes all goroutines, but excludes child processes.
func ProcessUsage() (cpuNS, lifetimePeakRSSBytes int64, err error) {
	u, err := osUsage()
	return u.cpu(), u.peak, err
}
