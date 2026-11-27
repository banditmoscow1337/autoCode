package selection

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"

	"github.com/banditmoscow1337/autoCode/conformance"
	"github.com/banditmoscow1337/autoCode/experiment"
	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/search"
	"github.com/banditmoscow1337/autoCode/tasks"
	"github.com/banditmoscow1337/autoCode/verify"
)

// Audit replays C's description calculation or D's decisions from bound trial
// receipts. It never repeats timing-sensitive searches or reads test tables.
func Audit(ctx context.Context, corpusDir, poolDir, datasetDir, dir string) (Summary, error) {
	var saved Record
	raw, err := readJSON(filepath.Join(dir, "selection.json"), &saved)
	if err != nil {
		return Summary{}, err
	}
	if err = saved.Config.Validate(); err != nil {
		return Summary{}, err
	}
	if ctx == nil || saved.SchemaVersion != Version || saved.SemanticsID != ir.SemanticsID {
		return Summary{}, fmt.Errorf("incompatible selection")
	}
	s, err := load(ctx, saved.Config, corpusDir, poolDir, datasetDir)
	if err != nil {
		return Summary{}, err
	}
	if saved.CorpusDigest != s.corpusDigest || saved.PoolDigest != s.poolDigest {
		return Summary{}, fmt.Errorf("selection source mismatch")
	}
	wantIDs := []string{}
	for _, in := range s.tune {
		wantIDs = append(wantIDs, in.Task.TaskID)
	}
	manifest := ""
	if saved.Config.Variant == "D" {
		manifest = s.corpus.Source.ManifestDigest
	}
	if !reflect.DeepEqual(saved.TuneTaskIDs, wantIDs) || saved.SourceManifestDigest != manifest {
		return Summary{}, fmt.Errorf("tune source mismatch")
	}
	var l Ledger
	if _, err = readJSON(filepath.Join(dir, "ledger.json"), &l); err != nil {
		return Summary{}, err
	}
	if !l.Complete || l.Failure != "" || l.SchemaVersion != Version || l.Scope != "once_per_variant_per_corpus" || l.RecordDigest != digest(raw) {
		return Summary{}, fmt.Errorf("incomplete or unbound selection ledger")
	}
	index := 0
	var workers, supervisors, total int64
	replay := saved
	replay.Evaluations = []Evaluation{}
	replay.Decisions = []Decision{}
	replay.StopReason = ""
	err = greedy(ctx, saved.Config, s.pool.Candidates, &replay, func(defs []ir.BlockSpec, round int, added string) (Evaluation, error) {
		if index == len(saved.Evaluations) && saved.StopReason == "SELECTION_CPU_LIMIT" {
			return Evaluation{}, errBudget
		}
		if index >= len(saved.Evaluations) {
			return Evaluation{}, fmt.Errorf("missing greedy evaluation")
		}
		e := saved.Evaluations[index]
		index++
		if e.Index != index-1 || e.Round != round || e.AddedBlock != added || !reflect.DeepEqual(e.BlockIDs, blockIDs(defs)) {
			return e, fmt.Errorf("evaluation order/library mismatch")
		}
		if saved.Config.Variant == "C" {
			n, err := description(ctx, s.programs, defs)
			if err != nil {
				return e, err
			}
			if !e.Complete || len(e.Trials) != 0 || e.Score != (Score{}) || e.DescriptionLength != n {
				return e, fmt.Errorf("MDL evaluation mismatch")
			}
			return e, nil
		}
		if e.DescriptionLength != 0 || len(e.Trials) > len(s.tune) || e.Complete != (len(e.Trials) == len(s.tune)) {
			return e, fmt.Errorf("inconsistent trial completeness")
		}
		cfg := frozen(s, saved.Config, defs, 0)
		cfg.Purpose = "selection"
		cfg.CPULimits = []experiment.CPUBudget{{Scope: "run_total", LimitNS: saved.Config.TrialCPULimitNS}}
		cfg.WallTimeoutNS = saved.Config.TrialWallTimeoutNS
		score := Score{}
		for i, trial := range e.Trials {
			var result experiment.Result
			dir := trialDir(dir, e.Index, i)
			data, err := os.ReadFile(filepath.Join(dir, "result.json"))
			if err == nil {
				err = json.Unmarshal(data, &result)
			}
			if err != nil {
				return e, err
			}
			journal, err := os.ReadFile(filepath.Join(dir, "events.jsonl.gz"))
			if err != nil {
				return e, err
			}
			if trial.Index != i || trial.TaskID != s.tune[i].Task.TaskID || trial.TaskDigest != digest(jsonBytes(s.tune[i].Task)) || trial.ResultDigest != digest(data) || trial.JournalDigest != digest(journal) || trial.Status != result.Terminal.Status || trial.CPUNS != result.Resources.TotalCPUNS || trial.WorkerCPUNS != result.Resources.WorkerUserNS+result.Resources.WorkerSystemNS {
				return e, fmt.Errorf("trial receipt binding mismatch")
			}
			z, err := gzip.NewReader(bytes.NewReader(journal))
			if err != nil {
				return e, err
			}
			_, readErr := io.Copy(io.Discard, z)
			if err = errors.Join(readErr, z.Close()); err != nil {
				return e, err
			}
			if err = auditTrial(ctx, cfg, s.tune[i].Task, result); err != nil {
				return e, err
			}
			workers += trial.WorkerCPUNS
			supervisors += result.Resources.SupervisorUserNS + result.Resources.SupervisorSystemNS
			total += trial.CPUNS
			score.add(trial.Status, trial.CPUNS, saved.Config.TrialCPULimitNS)
		}
		if score != e.Score {
			return e, fmt.Errorf("tune score differs from receipts")
		}
		if !e.Complete {
			return e, errBudget
		}
		return e, nil
	})
	if err != nil {
		return Summary{}, err
	}
	if index != len(saved.Evaluations) || !reflect.DeepEqual(replay, saved) {
		return Summary{}, fmt.Errorf("saved library/decisions do not match greedy replay")
	}
	var cfg experiment.Config
	configRaw, err := readJSON(filepath.Join(dir, "frozen_config.json"), &cfg)
	if err != nil {
		return Summary{}, err
	}
	want := frozen(s, saved.Config, saved.Selected, l.SelectionCPUNS)
	if cfg.Validate() != nil || !reflect.DeepEqual(cfg, want) || l.ConfigDigest != digest(configRaw) || saved.LibraryDigest != digest(cfg.Search.LibraryJSON()) || saved.WeightsDigest != cfg.Search.WeightTableDigest() {
		return Summary{}, fmt.Errorf("frozen configuration or hash mismatch")
	}
	if l.ParentCPUNS < supervisors || l.TrialWorkerCPUNS != workers || l.TrialSupervisorCPUNS != supervisors || l.TrialTotalCPUNS != total || total != workers+supervisors || l.SelectionCPUNS != l.ParentCPUNS+workers || l.SelectionOvershootNS != max(int64(0), l.SelectionCPUNS-saved.Config.SelectionCPULimitNS) || l.PreparationCPUNS != preparationTotal(want.Preparation) || !reflect.DeepEqual(l.Preparation, want.Preparation) || l.WallNS < 0 {
		return Summary{}, fmt.Errorf("selection/preparation ledger does not reconcile")
	}
	if saved.StopReason == "SELECTION_CPU_LIMIT" {
		reserve := int64(0)
		if saved.Config.Variant == "D" {
			reserve = saved.Config.TrialCPULimitNS
		}
		if l.SelectionCPUNS+reserve < saved.Config.SelectionCPULimitNS {
			return Summary{}, fmt.Errorf("unsupported selection budget stop")
		}
	}
	summary := summarize(saved, l, len(s.pool.Candidates))
	var reported Summary
	if _, err = readJSON(filepath.Join(dir, "summary.json"), &reported); err != nil {
		return summary, err
	}
	if !reflect.DeepEqual(summary, reported) {
		return summary, fmt.Errorf("selection summary mismatch")
	}
	return summary, nil
}

func auditTrial(ctx context.Context, cfg experiment.Config, spec tasks.Spec, r experiment.Result) error {
	t, err := tasks.FromSpec(spec)
	if err != nil {
		return err
	}
	taskHash, _ := t.Digest()
	m := r.Manifest
	if m == nil || !r.JournalComplete || !reflect.DeepEqual(m.Config, cfg) || r.TaskID != t.ID() || m.TaskID != t.ID() || m.TaskManifestDigest != taskHash || m.TaskFileDigest != digest(jsonBytes(spec)) || m.LibraryManifestDigest != digest(cfg.Search.LibraryJSON()) || m.WeightTableDigest != cfg.Search.WeightTableDigest() {
		return fmt.Errorf("trial configuration/task mismatch")
	}
	c := r.Resources
	if c.WorkerUserNS < 0 || c.WorkerSystemNS < 0 || c.SupervisorUserNS < 0 || c.SupervisorSystemNS < 0 || c.TotalCPUNS != c.WorkerUserNS+c.WorkerSystemNS+c.SupervisorUserNS+c.SupervisorSystemNS || c.Costs.Total() != c.TotalCPUNS || c.Costs["selection"] != c.TotalCPUNS {
		return fmt.Errorf("trial CPU mismatch")
	}
	if r.Terminal.Status != experiment.Solved {
		if r.Solution != nil {
			return fmt.Errorf("unaccepted trial solution")
		}
		switch r.Terminal.Status {
		case experiment.Exhausted, experiment.CPULimit, experiment.MemoryLimit:
			return nil
		case experiment.Error:
			if r.Terminal.Reason == "EXTERNAL_WALL_TIMEOUT" || r.SearchResult != nil && r.SearchResult.Outcome == search.Stopped {
				return nil
			}
		}
		return fmt.Errorf("unexpected trial failure")
	}
	if r.Solution == nil || r.SearchResult == nil || r.SearchResult.Outcome != search.Found || !r.CountersComplete || !reflect.DeepEqual(r.SearchResult.Config, cfg.Search) || !reflect.DeepEqual(r.SearchResult.Solution, r.Solution) {
		return fmt.Errorf("unverified trial solution")
	}
	p, err := ir.New(*r.Solution)
	if err != nil {
		return err
	}
	if cfg.Search.CheckProgram(p) != nil || p.LibraryDigest() != m.LibraryManifestDigest {
		return fmt.Errorf("trial graph outside frozen grammar")
	}
	checked, err := conformance.Check(ctx, p, t)
	if err != nil {
		return err
	}
	if checked.Event != verify.Verified || checked.CheckedInputs != 256 {
		return fmt.Errorf("trial solution failed recheck")
	}
	return nil
}
