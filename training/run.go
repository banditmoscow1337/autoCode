package training

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/banditmoscow1337/autoCode/experiment"
	"github.com/banditmoscow1337/autoCode/ir"
)

type Ledger struct {
	SchemaVersion              string           `json:"schema_version"`
	CorpusDigest               string           `json:"corpus_digest"`
	ModelDigest                string           `json:"model_digest,omitempty"`
	Complete                   bool             `json:"complete"`
	TrainingCPUNS              int64            `json:"training_cpu_ns"`
	TrainingParentCPUNS        int64            `json:"training_parent_cpu_ns"`
	TrainingWorkerCPUNS        int64            `json:"training_worker_cpu_ns"`
	MeasuredRunsCPUNS          int64            `json:"measured_runs_cpu_ns"`
	TrainingOverheadCPUNS      int64            `json:"training_overhead_cpu_ns"`
	WeightFittingCPUNS         int64            `json:"weight_fitting_cpu_ns"`
	PreparationCPUNS           int64            `json:"preparation_cpu_ns"`
	TrainingWallNS             int64            `json:"training_wall_ns"`
	WeightFittingWallNS        int64            `json:"weight_fitting_wall_ns"`
	PeakWorkerRSSBytes         int64            `json:"peak_worker_rss_bytes"`
	ParentLifetimePeakRSSBytes int64            `json:"parent_lifetime_peak_rss_bytes"`
	Scope                      string           `json:"scope"`
	AccountingWindow           string           `json:"accounting_window"`
	Attribution                map[string]int64 `json:"attribution_cpu_ns"`
}
type Summary struct {
	Complete         bool           `json:"complete"`
	Tasks            int            `json:"tasks"`
	Attempted        int            `json:"attempted"`
	Solved           int            `json:"solved"`
	Statuses         map[string]int `json:"statuses"`
	CorpusDigest     string         `json:"corpus_digest"`
	ModelDigest      string         `json:"model_digest,omitempty"`
	PreparationCPUNS int64          `json:"preparation_cpu_ns"`
}
type Options struct {
	Config                            Config
	DatasetDir, OutputDir, Executable string
	WorkerArgs                        []string // Tests may use the same supervised worker protocol.
	Progress                          io.Writer
}

func runDir(base string, index int) string {
	return filepath.Join(base, "runs", fmt.Sprintf("%06d", index))
}

// Run uses a fresh directory and a dedicated supervisor process, serially.
// Even interrupted/failed attempts retain receipts and a partial corpus. Only
// a complete corpus produces model.json and b_config.json.
func Run(ctx context.Context, o Options) (Summary, error) {
	summary := Summary{Statuses: map[string]int{}}
	if ctx == nil {
		return summary, fmt.Errorf("context required")
	}
	if err := o.Config.Validate(); err != nil {
		return summary, err
	}
	o.Config.Run = o.Config.Run.Clone()
	base, _, err := experiment.ProcessUsage()
	if err != nil {
		return summary, err
	}
	start := time.Now()
	if err = os.Mkdir(o.OutputDir, 0755); err != nil {
		return summary, err
	}
	source, inputs, err := LoadInputs(o.DatasetDir, uint64(o.Config.Run.Seed))
	if err != nil {
		return summary, err
	}
	c := &Corpus{SchemaVersion: Version, SemanticsID: ir.SemanticsID, Config: o.Config, Source: source, Inputs: inputs, Attempts: []Attempt{}}
	l := Ledger{SchemaVersion: Version, Scope: "once_per_variant_per_corpus", Attribution: map[string]int64{}, AccountingWindow: "training: Run entry through input loading, all A workers, independent corpus rechecks, receipts/journal compression and corpus export; fitting: next parent CPU interval through model export; build, CLI config read, ledger/B-config/summary exports excluded; parent lifetime RSS is descriptive, worker RSS is limited per run"}
	var runSupervisor int64
	execute := func() error {
		for i, in := range inputs {
			if err := ctx.Err(); err != nil {
				return err
			}
			dir := runDir(o.OutputDir, i)
			if err := os.MkdirAll(dir, 0755); err != nil {
				return err
			}
			file, err := os.Create(filepath.Join(dir, "events.jsonl.gz"))
			if err != nil {
				return err
			}
			z := gzip.NewWriter(file)
			r := experiment.Run(ctx, experiment.Options{Config: o.Config.Run, TaskJSON: jsonData(in.Task), Executable: o.Executable, WorkerArgs: o.WorkerArgs}, z)
			closeErr := errors.Join(z.Close(), file.Close())
			l.TrainingWorkerCPUNS += r.Resources.WorkerUserNS + r.Resources.WorkerSystemNS
			runSupervisor += r.Resources.SupervisorUserNS + r.Resources.SupervisorSystemNS
			l.MeasuredRunsCPUNS += r.Resources.TotalCPUNS
			l.PeakWorkerRSSBytes = max(l.PeakWorkerRSSBytes, r.Resources.PeakMemoryBytes)
			if err = experiment.Export(dir, r); err != nil {
				return err
			}
			resultBytes, err := os.ReadFile(filepath.Join(dir, "result.json"))
			if err != nil {
				return err
			}
			journalBytes, err := os.ReadFile(filepath.Join(dir, "events.jsonl.gz"))
			if err != nil {
				return err
			}
			a := Attempt{Index: i, TaskID: in.Task.TaskID, RunID: r.RunID, Status: r.Terminal.Status, Reason: r.Terminal.Reason, ResultDigest: Digest(resultBytes), JournalDigest: Digest(journalBytes)}
			c.Attempts = append(c.Attempts, a)
			if closeErr != nil {
				return closeErr
			}
			if !r.JournalComplete {
				return fmt.Errorf("incomplete journal: %s", in.Task.TaskID)
			}
			accepted, err := validateAcceptance(ctx, c.Config.Run, in, r)
			if err != nil {
				return err
			}
			if accepted != nil {
				c.Attempts[i].Accepted = accepted
				c.Attempts[i].RecheckedInputs = 256
				summary.Solved++
			}
			summary.Statuses[r.Terminal.Status]++
			if o.Progress != nil {
				if _, err = fmt.Fprintf(o.Progress, "seed=%d train=%d/%d status=%s solved=%d\n", source.Seed, i+1, len(inputs), r.Terminal.Status, summary.Solved); err != nil {
					return err
				}
			}
		}
		return ctx.Err()
	}
	runErr := execute()
	c.Complete = runErr == nil && len(c.Attempts) == len(inputs)
	if runErr != nil {
		c.Failure = runErr.Error()
	}
	corpusBytes, writeErr := writeJSON(filepath.Join(o.OutputDir, "corpus.json"), c)
	if writeErr != nil {
		return summary, errors.Join(runErr, writeErr)
	}
	end, peak, err := experiment.ProcessUsage()
	if err != nil {
		return summary, errors.Join(runErr, err)
	}
	l.Complete = c.Complete
	l.CorpusDigest = Digest(corpusBytes)
	l.TrainingParentCPUNS = end - base
	l.TrainingCPUNS = l.TrainingParentCPUNS + l.TrainingWorkerCPUNS
	l.TrainingOverheadCPUNS = l.TrainingParentCPUNS - runSupervisor
	l.TrainingWallNS = time.Since(start).Nanoseconds()
	l.ParentLifetimePeakRSSBytes = peak
	if l.TrainingOverheadCPUNS < 0 || l.TrainingCPUNS != l.MeasuredRunsCPUNS+l.TrainingOverheadCPUNS {
		return summary, fmt.Errorf("training CPU does not reconcile")
	}
	var model Model
	if c.Complete {
		fitStart := time.Now()
		model, err = fit(c, l.CorpusDigest)
		if err == nil {
			var modelBytes []byte
			modelBytes, err = writeJSON(filepath.Join(o.OutputDir, "model.json"), model)
			l.ModelDigest = Digest(modelBytes)
		}
		fitEnd, fitPeak, usageErr := experiment.ProcessUsage()
		l.WeightFittingCPUNS = fitEnd - end
		l.WeightFittingWallNS = time.Since(fitStart).Nanoseconds()
		l.ParentLifetimePeakRSSBytes = max(peak, fitPeak)
		runErr = errors.Join(err, usageErr)
		l.Complete = runErr == nil
	}
	l.PreparationCPUNS = l.TrainingCPUNS + l.WeightFittingCPUNS
	l.Attribution = map[string]int64{"A": 0, "B": l.PreparationCPUNS, "C": l.PreparationCPUNS, "D": l.PreparationCPUNS}
	if _, err = writeJSON(filepath.Join(o.OutputDir, "ledger.json"), l); err != nil {
		return summary, errors.Join(runErr, err)
	}
	if l.Complete {
		b := c.Config.Run.Clone()
		b.Purpose = "online"
		b.Variant = "B"
		b.Search.Variant = "B"
		b.Search.OperationWeights = model.OperationWeights
		b.Preparation = &experiment.Preparation{Scope: l.Scope, CorpusDigest: l.CorpusDigest, ModelDigest: l.ModelDigest, WeightTableDigest: model.WeightTableDigest, TrainingCPUNS: l.TrainingCPUNS, WeightFittingCPUNS: l.WeightFittingCPUNS}
		if err = b.Validate(); err != nil {
			return summary, err
		}
		if _, err = writeJSON(filepath.Join(o.OutputDir, "b_config.json"), b); err != nil {
			return summary, err
		}
	}
	summary.Complete, summary.Tasks, summary.Attempted = l.Complete, len(inputs), len(c.Attempts)
	summary.CorpusDigest, summary.ModelDigest, summary.PreparationCPUNS = l.CorpusDigest, l.ModelDigest, l.PreparationCPUNS
	_, err = writeJSON(filepath.Join(o.OutputDir, "summary.json"), summary)
	return summary, errors.Join(runErr, err)
}
