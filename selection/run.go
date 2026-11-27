package selection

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
	"github.com/banditmoscow1337/autoCode/search"
)

type Options struct {
	Config                                                Config
	CorpusDir, PoolDir, DatasetDir, OutputDir, Executable string
	WorkerArgs                                            []string
	Progress                                              io.Writer
}

func frozen(s sources, cfg Config, defs []ir.BlockSpec, selectionCPU int64) experiment.Config {
	c := s.base.Clone()
	c.Variant, c.Search.Variant = cfg.Variant, cfg.Variant
	c.Search.Blocks = append([]ir.BlockSpec(nil), defs...)
	p := c.Preparation
	p.WeightTableDigest = c.Search.WeightTableDigest()
	p.PoolDigest = s.poolDigest
	p.LibraryDigest = digest(c.Search.LibraryJSON())
	p.MiningCPUNS = s.mining.CorpusValidationCPUNS + s.mining.MiningCPUNS + s.mining.ExportCPUNS
	p.BlockChecksCPUNS = s.mining.BlockChecksCPUNS
	p.SelectionCPUNS = selectionCPU
	return c
}
func preparationTotal(p *experiment.Preparation) int64 {
	if p == nil {
		return 0
	}
	return p.TrainingCPUNS + p.WeightFittingCPUNS + p.MiningCPUNS + p.BlockChecksCPUNS + p.SelectionCPUNS
}
func trialDir(out string, evaluation, task int) string {
	return filepath.Join(out, "trials", fmt.Sprintf("%04d", evaluation), fmt.Sprintf("%04d", task))
}
func summarize(r Record, l Ledger, poolSize int) Summary {
	n := 0
	for _, e := range r.Evaluations {
		n += len(e.Trials)
	}
	return Summary{Version, r.Config.Variant, l.Complete, poolSize, len(r.CandidateIDs), len(r.Selected), len(r.Evaluations), n, r.StopReason, r.LibraryDigest, r.WeightsDigest, l.SelectionCPUNS, l.PreparationCPUNS}
}

// Run must own its process: self CPU already includes trial supervisors; only
// reaped worker CPU is added. No preparation is charged once per tune task.
func Run(ctx context.Context, o Options) (Summary, error) {
	if ctx == nil {
		return Summary{}, fmt.Errorf("context required")
	}
	if err := o.Config.Validate(); err != nil {
		return Summary{}, err
	}
	startCPU, _, err := experiment.ProcessUsage()
	if err != nil {
		return Summary{}, err
	}
	start := time.Now()
	if o.Executable == "" {
		o.Executable, err = os.Executable()
		if err != nil {
			return Summary{}, err
		}
	}
	if err = os.Mkdir(o.OutputDir, 0755); err != nil {
		return Summary{}, err
	}
	r := Record{SchemaVersion: Version, SemanticsID: ir.SemanticsID, Config: o.Config, Evaluations: []Evaluation{}, Decisions: []Decision{}, TuneTaskIDs: []string{}}
	l := Ledger{SchemaVersion: Version, Scope: "once_per_variant_per_corpus", AccountingWindow: "dedicated serial Run entry through corpus/pool audits, tune loading, all trials and receipt exports, greedy selection and selection.json export; self CPU plus reaped workers exactly once; frozen config, final ledger/summary/CSV exports and later audits excluded; mining and stage-7 preparation attributed once separately"}
	s := sources{}
	var resultConfig experiment.Config
	results := []experiment.Result{}
	spent := func() (int64, error) {
		now, _, e := experiment.ProcessUsage()
		return now - startCPU + l.TrialWorkerCPUNS, e
	}
	execute := func() error {
		var e error
		s, e = load(ctx, o.Config, o.CorpusDir, o.PoolDir, o.DatasetDir)
		if e != nil {
			return e
		}
		r.CorpusDigest, r.PoolDigest = s.corpusDigest, s.poolDigest
		if o.Config.Variant == "D" {
			r.SourceManifestDigest = s.corpus.Source.ManifestDigest
		}
		for _, in := range s.tune {
			r.TuneTaskIDs = append(r.TuneTaskIDs, in.Task.TaskID)
		}
		eval := func(defs []ir.BlockSpec, round int, added string) (Evaluation, error) {
			v := Evaluation{Index: len(r.Evaluations), Trials: []Trial{}}
			used, e := spent()
			if e != nil {
				return v, e
			}
			if used >= o.Config.SelectionCPULimitNS {
				return v, errBudget
			}
			if o.Config.Variant == "C" {
				v.DescriptionLength, e = description(ctx, s.programs, defs)
				v.Complete = e == nil
				used, usageErr := spent()
				if e == nil && usageErr == nil && used >= o.Config.SelectionCPULimitNS {
					v.Complete = false
					return v, errBudget
				}
				return v, errors.Join(e, usageErr)
			}
			cfg := frozen(s, o.Config, defs, 0)
			cfg.Purpose = "selection"
			cfg.CPULimits = []experiment.CPUBudget{{Scope: "run_total", LimitNS: o.Config.TrialCPULimitNS}}
			cfg.WallTimeoutNS = o.Config.TrialWallTimeoutNS
			for index, in := range s.tune {
				if e := ctx.Err(); e != nil {
					return v, e
				}
				used, e := spent()
				if e != nil {
					return v, e
				}
				if o.Config.TrialCPULimitNS > o.Config.SelectionCPULimitNS-used {
					return v, errBudget
				}
				dir := trialDir(o.OutputDir, v.Index, index)
				if e = os.MkdirAll(dir, 0755); e != nil {
					return v, e
				}
				f, e := os.Create(filepath.Join(dir, "events.jsonl.gz"))
				if e != nil {
					return v, e
				}
				z := gzip.NewWriter(f)
				result := experiment.Run(ctx, experiment.Options{Config: cfg, TaskJSON: jsonBytes(in.Task), Executable: o.Executable, WorkerArgs: o.WorkerArgs}, z)
				closeErr := errors.Join(z.Close(), f.Close())
				worker := result.Resources.WorkerUserNS + result.Resources.WorkerSystemNS
				l.TrialWorkerCPUNS += worker
				l.TrialSupervisorCPUNS += result.Resources.SupervisorUserNS + result.Resources.SupervisorSystemNS
				l.TrialTotalCPUNS += result.Resources.TotalCPUNS
				results = append(results, result)
				data, exportErr := writeJSON(filepath.Join(dir, "result.json"), result)
				journal, readErr := os.ReadFile(filepath.Join(dir, "events.jsonl.gz"))
				v.Trials = append(v.Trials, Trial{index, in.Task.TaskID, digest(jsonBytes(in.Task)), digest(data), digest(journal), result.Terminal.Status, result.Resources.TotalCPUNS, worker})
				if e = errors.Join(closeErr, exportErr, readErr); e != nil {
					return v, e
				}
				if !result.JournalComplete {
					return v, fmt.Errorf("incomplete trial journal")
				}
				if result.Terminal.Status == experiment.Error && !(result.Terminal.Reason == "EXTERNAL_WALL_TIMEOUT" || result.SearchResult != nil && result.SearchResult.Outcome == search.Stopped) {
					return v, fmt.Errorf("trial implementation failure: %s: %s", result.Terminal.Reason, result.FailureDetail)
				}
				v.Score.add(result.Terminal.Status, result.Resources.TotalCPUNS, o.Config.TrialCPULimitNS)
				if o.Progress != nil {
					fmt.Fprintf(o.Progress, "%s evaluation %d task %d: %s\n", o.Config.Variant, v.Index, index, result.Terminal.Status)
				}
			}
			v.Complete = true
			return v, nil
		}
		if e = greedy(ctx, o.Config, s.pool.Candidates, &r, eval); e != nil {
			return e
		}
		resultConfig = frozen(s, o.Config, r.Selected, 0)
		r.LibraryDigest = digest(resultConfig.Search.LibraryJSON())
		r.WeightsDigest = resultConfig.Search.WeightTableDigest()
		if e = resultConfig.Validate(); e != nil {
			return e
		}
		return nil
	}
	runErr := execute()
	if runErr != nil {
		r.StopReason = "ERROR"
		l.Failure = runErr.Error()
	}
	raw, exportErr := writeJSON(filepath.Join(o.OutputDir, "selection.json"), r)
	l.RecordDigest = digest(raw)
	now, _, usageErr := experiment.ProcessUsage()
	l.ParentCPUNS = now - startCPU
	l.SelectionCPUNS = l.ParentCPUNS + l.TrialWorkerCPUNS
	l.SelectionOvershootNS = max(int64(0), l.SelectionCPUNS-o.Config.SelectionCPULimitNS)
	l.WallNS = time.Since(start).Nanoseconds()
	runErr = errors.Join(runErr, exportErr, usageErr)
	if runErr == nil {
		resultConfig = frozen(s, o.Config, r.Selected, l.SelectionCPUNS)
		if e := resultConfig.Validate(); e != nil {
			runErr = e
		} else {
			l.Preparation = resultConfig.Preparation
			l.PreparationCPUNS = preparationTotal(l.Preparation)
			b, e := writeJSON(filepath.Join(o.OutputDir, "frozen_config.json"), resultConfig)
			runErr = e
			l.ConfigDigest = digest(b)
		}
	}
	l.Complete = runErr == nil
	if runErr != nil {
		l.Failure = runErr.Error()
	}
	_, ledgerErr := writeJSON(filepath.Join(o.OutputDir, "ledger.json"), l)
	summary := summarize(r, l, len(s.pool.Candidates))
	_, summaryErr := writeJSON(filepath.Join(o.OutputDir, "summary.json"), summary)
	f, csvErr := os.Create(filepath.Join(o.OutputDir, "trials.csv"))
	if csvErr == nil {
		csvErr = errors.Join(experiment.WriteCSV(f, results), f.Close())
	}
	return summary, errors.Join(runErr, ledgerErr, summaryErr, csvErr)
}
