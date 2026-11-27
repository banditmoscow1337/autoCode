// Package selection freezes C/D libraries from a single audited training pool.
package selection

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"

	"github.com/banditmoscow1337/autoCode/experiment"
	"github.com/banditmoscow1337/autoCode/internal/strictjson"
	"github.com/banditmoscow1337/autoCode/ir"
)

const Version = "1.0.0"
const Recipe = "greedy-mdl-or-tune-v1"

type Config struct {
	SchemaVersion       string `json:"schema_version"`
	Recipe              string `json:"recipe"`
	Variant             string `json:"variant"`
	MaxLibrary          int    `json:"max_library"`
	MaxCandidates       int    `json:"max_candidates"`
	MaxRounds           int    `json:"max_rounds"`
	TuneTasks           int    `json:"tune_tasks"`
	MaxEvaluations      int    `json:"max_evaluations"`
	TrialCPULimitNS     int64  `json:"trial_cpu_limit_ns"`
	TrialWallTimeoutNS  int64  `json:"trial_wall_timeout_ns"`
	SelectionCPULimitNS int64  `json:"selection_cpu_limit_ns"`
	MinCPUGainPercent   int    `json:"min_cpu_gain_percent,omitempty"`
}

func DefaultConfig(variant string) Config {
	return Config{Version, Recipe, variant, 32, 8, 4, 4, 25, 200000000, 5000000000, 20000000000, 0}
}
func (c Config) Validate() error {
	if c.SchemaVersion != Version || c.Recipe != Recipe || (c.Variant != "C" && c.Variant != "D") || c.MaxLibrary < 0 || c.MaxLibrary > 32 || c.MaxCandidates < 1 || c.MaxCandidates > 128 || c.MaxRounds < 0 || c.MaxRounds > 32 || c.TuneTasks < 1 || c.TuneTasks > 100 || c.MaxEvaluations < 1 || c.MaxEvaluations > 4097 || c.TrialCPULimitNS < 1000000 || c.TrialCPULimitNS > 30000000000 || c.TrialWallTimeoutNS < c.TrialCPULimitNS || c.TrialWallTimeoutNS > 120000000000 || c.SelectionCPULimitNS < 1000000 || c.SelectionCPULimitNS > 3600000000000 || c.MinCPUGainPercent < 0 || c.MinCPUGainPercent > 50 {
		return fmt.Errorf("invalid bounded stage-9 selection configuration")
	}
	return nil
}
func DecodeConfig(raw []byte) (Config, error) {
	var c Config
	if err := strictjson.Decode(raw, &c); err != nil {
		return c, err
	}
	return c, c.Validate()
}

type Score struct {
	Solved         int   `json:"solved"`
	PenalizedCPUNS int64 `json:"penalized_cpu_ns"`
}

// Quality first; unsuccessful searches receive the fixed allotted CPU penalty.
// Polling overshoot is paid in Ledger, never rewarded as an optimization signal.
// All trial CPU, including rejected proposals, is additionally paid in Ledger.
func (s Score) Better(other Score) bool {
	return s.BetterWithMargin(other, 0)
}

func (s Score) BetterWithMargin(other Score, minCPUGainPercent int) bool {
	if s.Solved != other.Solved {
		return s.Solved > other.Solved
	}
	if s.PenalizedCPUNS >= other.PenalizedCPUNS {
		return false
	}
	if minCPUGainPercent <= 0 {
		return true
	}
	if s.Solved == 0 {
		return false
	}
	gain := other.PenalizedCPUNS - s.PenalizedCPUNS
	return gain*100 >= other.PenalizedCPUNS*int64(minCPUGainPercent)
}

func (s *Score) add(status string, cpu, limit int64) {
	if status == experiment.Solved {
		s.Solved++
		s.PenalizedCPUNS += cpu
	} else {
		s.PenalizedCPUNS += limit
	}
}

type Trial struct {
	Index         int    `json:"index"`
	TaskID        string `json:"task_id"`
	TaskDigest    string `json:"task_digest"`
	ResultDigest  string `json:"result_digest"`
	JournalDigest string `json:"journal_digest"`
	Status        string `json:"status"`
	CPUNS         int64  `json:"cpu_ns"`
	WorkerCPUNS   int64  `json:"worker_cpu_ns"`
}
type Evaluation struct {
	Index             int      `json:"index"`
	Round             int      `json:"round"`
	AddedBlock        string   `json:"added_block,omitempty"`
	BlockIDs          []string `json:"block_ids"`
	Complete          bool     `json:"complete"`
	DescriptionLength int      `json:"description_length,omitempty"`
	Score             Score    `json:"score"`
	Trials            []Trial  `json:"trials"`
}
type Decision struct {
	Round      int    `json:"round"`
	Evaluation int    `json:"evaluation"`
	BlockID    string `json:"block_id"`
}
type Record struct {
	SchemaVersion        string         `json:"schema_version"`
	SemanticsID          string         `json:"semantics_id"`
	Config               Config         `json:"config"`
	CorpusDigest         string         `json:"corpus_digest"`
	PoolDigest           string         `json:"pool_digest"`
	SourceManifestDigest string         `json:"source_manifest_digest,omitempty"`
	CandidateIDs         []string       `json:"candidate_ids"`
	TuneTaskIDs          []string       `json:"tune_task_ids"`
	Evaluations          []Evaluation   `json:"evaluations"`
	Decisions            []Decision     `json:"decisions"`
	Selected             []ir.BlockSpec `json:"selected"`
	LibraryDigest        string         `json:"library_digest"`
	WeightsDigest        string         `json:"weight_table_digest"`
	StopReason           string         `json:"stop_reason"`
}
type Ledger struct {
	SchemaVersion        string                  `json:"schema_version"`
	Complete             bool                    `json:"complete"`
	Failure              string                  `json:"failure,omitempty"`
	Scope                string                  `json:"scope"`
	RecordDigest         string                  `json:"record_digest"`
	ConfigDigest         string                  `json:"config_digest"`
	ParentCPUNS          int64                   `json:"parent_cpu_ns"`
	TrialWorkerCPUNS     int64                   `json:"trial_worker_cpu_ns"`
	TrialSupervisorCPUNS int64                   `json:"trial_supervisor_cpu_ns"`
	TrialTotalCPUNS      int64                   `json:"trial_total_cpu_ns"`
	SelectionCPUNS       int64                   `json:"selection_cpu_ns"`
	SelectionOvershootNS int64                   `json:"selection_overshoot_ns"`
	PreparationCPUNS     int64                   `json:"preparation_cpu_ns"`
	WallNS               int64                   `json:"wall_ns"`
	Preparation          *experiment.Preparation `json:"preparation"`
	AccountingWindow     string                  `json:"accounting_window"`
}
type Summary struct {
	SchemaVersion        string `json:"schema_version"`
	Variant              string `json:"variant"`
	Complete             bool   `json:"complete"`
	PoolCandidates       int    `json:"pool_candidates"`
	ConsideredCandidates int    `json:"considered_candidates"`
	SelectedBlocks       int    `json:"selected_blocks"`
	Evaluations          int    `json:"evaluations"`
	TrialRuns            int    `json:"trial_runs"`
	StopReason           string `json:"stop_reason"`
	LibraryDigest        string `json:"library_digest"`
	WeightsDigest        string `json:"weight_table_digest"`
	SelectionCPUNS       int64  `json:"selection_cpu_ns"`
	PreparationCPUNS     int64  `json:"preparation_cpu_ns"`
}

func digest(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func jsonBytes(v any) []byte {
	b, e := json.Marshal(v)
	if e != nil {
		panic(e)
	}
	return b
}
func writeJSON(path string, v any) ([]byte, error) {
	b, e := json.Marshal(v)
	if e != nil {
		return nil, e
	}
	b = append(b, '\n')
	return b, os.WriteFile(path, b, 0644)
}
func readJSON(path string, v any) ([]byte, error) {
	b, e := os.ReadFile(path)
	if e != nil {
		return nil, e
	}
	return b, strictjson.Decode(b, v)
}
