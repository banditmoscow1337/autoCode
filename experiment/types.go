// Package experiment supervises one worker and produces resource-accounted runs.
package experiment

import (
	"encoding/json"
	"fmt"
	"github.com/banditmoscow1337/autoCode/internal/strictjson"
	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/search"
)

const (
	Solved      = "SOLVED"
	Exhausted   = "EXHAUSTED"
	CPULimit    = "CPU_LIMIT"
	MemoryLimit = "MEMORY_LIMIT"
	Error       = "ERROR"
)

var CollectorID = osCollectorID

type CPUBudget struct {
	Scope   string `json:"scope"`
	LimitNS int64  `json:"limit_ns"`
}
type Config struct {
	SchemaVersion    string        `json:"schema_version"`
	Variant          string        `json:"variant"`
	Purpose          string        `json:"purpose"`
	Seed             int64         `json:"seed"`
	CPULimits        []CPUBudget   `json:"cpu_limits_with_scopes"`
	MemoryLimitBytes int64         `json:"memory_limit_bytes"`
	WallTimeoutNS    int64         `json:"wall_timeout_ns"`
	PollIntervalNS   int64         `json:"poll_interval_ns"`
	GoMaxProcs       int           `json:"gomaxprocs"`
	Search           search.Config `json:"search"`
	Preparation      *Preparation  `json:"preparation,omitempty"`
}

func (c Config) Validate() error {
	if c.SchemaVersion != "1.0.0" || (c.Variant != "A" && c.Variant != "B" && c.Variant != "C" && c.Variant != "D") || (c.Purpose != "online" && c.Purpose != "training" && c.Purpose != "selection") {
		return fmt.Errorf("unsupported schema, variant or purpose")
	}
	if c.Variant != c.Search.Variant || c.Purpose == "training" && c.Variant != "A" {
		return fmt.Errorf("variant mismatch or non-A training")
	}
	if c.Variant == "A" && c.Preparation != nil {
		return fmt.Errorf("A must not be charged for training")
	}
	if c.Variant != "A" {
		if err := c.Preparation.Validate(c.Search.WeightTableDigest()); err != nil {
			return err
		}
		if c.Variant == "B" && c.Preparation.LibraryDigest != "" {
			return fmt.Errorf("B must not have library preparation")
		}
		if c.Variant == "C" || c.Variant == "D" {
			if c.Preparation.LibraryDigest != digest(c.Search.LibraryJSON()) {
				return fmt.Errorf("frozen library digest mismatch")
			}
		}
	}
	if len(c.CPULimits) != 1 || c.CPULimits[0].Scope != "run_total" || c.CPULimits[0].LimitNS <= 0 {
		return fmt.Errorf("one explicit positive run_total CPU limit is required")
	}
	if c.MemoryLimitBytes <= 0 || c.WallTimeoutNS <= 0 || c.PollIntervalNS < 1000000 || c.PollIntervalNS > 100000000 || c.GoMaxProcs != 1 {
		return fmt.Errorf("positive memory/wall limits, polling in 1..100 ms and gomaxprocs=1 required")
	}
	return c.Search.Validate()
}
func DecodeConfig(data []byte) (Config, error) {
	var c Config
	if err := strictjson.Decode(data, &c); err != nil {
		return c, err
	}
	return c, c.Validate()
}

var components = []string{"training", "mining", "block_checks", "selection", "search", "counterexample_checks", "final_verification", "online_overhead"}

type Costs map[string]int64

func zeroCosts() Costs {
	c := Costs{}
	for _, name := range components {
		c[name] = 0
	}
	return c
}
func (c Costs) Total() int64 {
	var n int64
	for _, name := range components {
		v := c[name]
		if v < 0 || v > int64(^uint64(0)>>1)-n {
			return -1
		}
		n += v
	}
	return n
}

type Hardware struct {
	OS                  string `json:"os"`
	Architecture        string `json:"architecture"`
	Kernel              string `json:"kernel"`
	CPUModel            string `json:"cpu_model"`
	AvailableCPUs       int    `json:"available_cpus"`
	Affinity            string `json:"cpu_affinity"`
	GoVersion           string `json:"go_version"`
	GoMaxProcs          int    `json:"gomaxprocs"`
	ClockTicksPerSecond int64  `json:"clock_ticks_per_second"`
	BuildRevision       string `json:"build_revision"`
	BuildModified       bool   `json:"build_modified"`
	ExecutableSHA256    string `json:"executable_sha256"`
}
type Manifest struct {
	WorkerIdentity            *ProcessIdentity `json:"worker_identity,omitempty"`
	SchemaVersion             string           `json:"schema_version"`
	RunID                     string           `json:"run_id"`
	ProtocolID                string           `json:"protocol_id"`
	ProtocolVersion           string           `json:"protocol_version"`
	SemanticsID               string           `json:"semantics_id"`
	ProtocolFileDigest        string           `json:"protocol_file_digest"`
	ProtocolMarkdownDigest    string           `json:"protocol_markdown_digest"`
	Variant                   string           `json:"variant"`
	Purpose                   string           `json:"purpose"`
	TaskID                    string           `json:"task_id"`
	TaskManifestDigest        string           `json:"task_manifest_digest"`
	TaskFileDigest            string           `json:"task_file_digest"`
	LibraryManifestDigest     string           `json:"library_manifest_digest"`
	WeightTableDigest         string           `json:"weight_table_digest"`
	CPULimits                 []CPUBudget      `json:"cpu_limits_with_scopes"`
	MemoryLimitBytes          int64            `json:"memory_limit_bytes"`
	Hardware                  Hardware         `json:"hardware_and_runtime"`
	MemoryCollectorID         string           `json:"memory_collector_id"`
	Seed                      int64            `json:"seed"`
	Config                    Config           `json:"config"`
	GrammarFingerprint        string           `json:"grammar_fingerprint"`
	CompletenessJustification string           `json:"completeness_justification"`
	AccountingWindow          string           `json:"accounting_window"`
	MemoryScope               string           `json:"memory_scope"`
	WorkerCount               int              `json:"worker_count"`
	SeedEffect                string           `json:"seed_effect"`
	Library                   json.RawMessage  `json:"library"`
	Weights                   json.RawMessage  `json:"weights"`
}
type Snapshot struct {
	UserNS       int64  `json:"user_cpu_ns"`
	SystemNS     int64  `json:"system_cpu_ns"`
	PeakRSSBytes int64  `json:"peak_rss_bytes"`
	WallNS       int64  `json:"worker_wall_ns"`
	Phase        string `json:"phase"`
	PhaseCPU     Costs  `json:"phase_cpu_ns"`
}

func (s Snapshot) CPU() int64 { return s.UserNS + s.SystemNS }

type WorkerEvent struct {
	Identity      *ProcessIdentity `json:"identity,omitempty"`
	SchemaVersion string           `json:"schema_version"`
	Sequence      uint64           `json:"sequence"`
	Event         string           `json:"event"`
	Snapshot      Snapshot         `json:"snapshot"`
	Stats         search.Stats     `json:"stats"`
	Check         *search.Check    `json:"check,omitempty"`
	SearchResult  *search.Result   `json:"search_result,omitempty"`
	Failure       string           `json:"failure,omitempty"`
	FailureReason string           `json:"failure_reason,omitempty"`
}
type WorkerRequest struct {
	Config   Config          `json:"config"`
	TaskJSON json.RawMessage `json:"task_json"`
}
type ProcessIdentity struct {
	NamespacePID  int    `json:"namespace_pid"`
	ProcPID       int    `json:"proc_pid"`
	ParentProcPID int    `json:"parent_proc_pid"`
	PIDNamespace  string `json:"pid_namespace"`
	StartTicks    string `json:"start_ticks"`
}
type Stop struct {
	ObservationPoint string `json:"observation_point,omitempty"`
	Status           string `json:"status"`
	Phase            string `json:"phase"`
	Reason           string `json:"reason,omitempty"`
	Scope            string `json:"limit_scope,omitempty"`
	Limit            int64  `json:"limit_value,omitempty"`
	Observed         int64  `json:"observed_value,omitempty"`
	Evidence         string `json:"evidence,omitempty"`
}
type Resource struct {
	WorkerUserNS         int64 `json:"worker_user_cpu_ns"`
	WorkerSystemNS       int64 `json:"worker_system_cpu_ns"`
	SupervisorUserNS     int64 `json:"supervisor_user_cpu_ns"`
	SupervisorSystemNS   int64 `json:"supervisor_system_cpu_ns"`
	TotalCPUNS           int64 `json:"total_cpu_ns"`
	WallNS               int64 `json:"wall_ns"`
	PeakMemoryBytes      int64 `json:"peak_memory_bytes"`
	Costs                Costs `json:"cost_components_cpu_ns"`
	WorkerPhases         Costs `json:"worker_phase_cpu_ns"`
	CPULimitOvershootNS  int64 `json:"cpu_limit_overshoot_ns"`
	MemoryOvershootBytes int64 `json:"memory_limit_overshoot_bytes"`
}
type Result struct {
	SchemaVersion    string          `json:"schema_version"`
	RunID            string          `json:"run_id"`
	TaskID           string          `json:"task_id"`
	Manifest         *Manifest       `json:"manifest,omitempty"`
	Terminal         Stop            `json:"terminal"`
	Resources        Resource        `json:"resources"`
	Stats            search.Stats    `json:"stats"`
	CountersComplete bool            `json:"counters_complete"`
	SearchResult     *search.Result  `json:"search_result,omitempty"`
	Solution         *ir.ProgramSpec `json:"solution,omitempty"`
	ExpandedSize     *int            `json:"expanded_size,omitempty"`
	MacroCalls       int             `json:"actual_macro_calls"`
	WorkerExitCode   int             `json:"worker_exit_code"`
	WorkerSignal     string          `json:"worker_signal,omitempty"`
	WorkerStderr     string          `json:"worker_stderr,omitempty"`
	FailureDetail    string          `json:"failure_detail,omitempty"`
	JournalComplete  bool            `json:"journal_complete"`
	WorkerTailCPUNS  int64           `json:"worker_tail_cpu_ns"`
	WorkerTailPhase  string          `json:"worker_tail_phase"`
}
