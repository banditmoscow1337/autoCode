package training

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/banditmoscow1337/autoCode/conformance"
	"github.com/banditmoscow1337/autoCode/experiment"
	"github.com/banditmoscow1337/autoCode/internal/strictjson"
	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/search"
	"github.com/banditmoscow1337/autoCode/tasks"
	"github.com/banditmoscow1337/autoCode/verify"
)

func validateAcceptance(ctx context.Context, cfg experiment.Config, in Input, r experiment.Result) (*ir.ProgramSpec, error) {
	if r.TaskID != in.Task.TaskID || r.Manifest == nil || !reflect.DeepEqual(r.Manifest.Config, cfg) || r.Manifest.Variant != "A" || r.Manifest.Purpose != "training" || !r.JournalComplete {
		return nil, fmt.Errorf("training receipt/configuration mismatch: %s", in.Task.TaskID)
	}
	t, err := tasks.FromSpec(in.Task)
	if err != nil {
		return nil, err
	}
	taskDigest, _ := t.Digest()
	if r.Manifest.TaskManifestDigest != taskDigest || r.Manifest.TaskFileDigest != Digest(jsonData(in.Task)) || r.Manifest.WeightTableDigest != cfg.Search.WeightTableDigest() {
		return nil, fmt.Errorf("training receipt input/weights mismatch")
	}
	res := r.Resources
	if res.WorkerUserNS < 0 || res.WorkerSystemNS < 0 || res.SupervisorUserNS < 0 || res.SupervisorSystemNS < 0 || res.TotalCPUNS != res.WorkerUserNS+res.WorkerSystemNS+res.SupervisorUserNS+res.SupervisorSystemNS || res.Costs.Total() != res.TotalCPUNS || res.Costs["training"] != res.TotalCPUNS {
		return nil, fmt.Errorf("training resource accounting mismatch")
	}
	switch r.Terminal.Status {
	case experiment.Solved:
	case experiment.Exhausted, experiment.CPULimit, experiment.MemoryLimit, experiment.Error:
		if r.Solution != nil {
			return nil, fmt.Errorf("unaccepted solution in failed run")
		}
		return nil, nil
	default:
		return nil, fmt.Errorf("unknown terminal status")
	}
	s := r.SearchResult
	if r.Solution == nil || s == nil || s.Outcome != search.Found || !r.CountersComplete || !reflect.DeepEqual(s.Config, cfg.Search) || s.TaskDigest != taskDigest || s.TaskID != t.ID() || s.Solution == nil || !bytes.Equal(jsonData(s.Solution), jsonData(r.Solution)) || len(s.Checks) == 0 {
		return nil, fmt.Errorf("missing accepted A search result")
	}
	last := s.Checks[len(s.Checks)-1]
	if last.Verification.Event != verify.Verified || last.Verification.CheckedInputs != tasks.InputCount || last.Verification.EngineAgreementCheckedInputs != tasks.InputCount || !bytes.Equal(jsonData(last.Graph), jsonData(r.Solution)) {
		return nil, fmt.Errorf("missing full independent verification in receipt")
	}
	p, err := ir.New(*r.Solution)
	if err != nil {
		return nil, err
	}
	if len(r.Solution.Blocks) != 0 || p.CheckSize() != nil || p.ExpandedSize() > cfg.Search.MaxOperations {
		return nil, fmt.Errorf("training graph outside A grammar")
	}
	checked, err := conformance.Check(ctx, p, t)
	if err != nil {
		return nil, err
	}
	if checked.Event != verify.Verified || checked.CheckedInputs != tasks.InputCount || checked.EngineAgreementCheckedInputs != tasks.InputCount {
		return nil, fmt.Errorf("saved training solution failed independent recheck")
	}
	accepted := p.Spec()
	return &accepted, nil
}

// LoadCorpus verifies task binding, every saved receipt/journal digest, and all
// accepted solutions. A valid graph without an accepted A receipt is rejected.
func LoadCorpus(ctx context.Context, dir string) (*Corpus, string, []experiment.Result, error) {
	b, err := os.ReadFile(filepath.Join(dir, "corpus.json"))
	if err != nil {
		return nil, "", nil, err
	}
	var c Corpus
	if err = strictjson.Decode(b, &c); err != nil {
		return nil, "", nil, err
	}
	if err = c.Config.Validate(); err != nil {
		return nil, "", nil, err
	}
	if c.SchemaVersion != Version || c.SemanticsID != ir.SemanticsID || !c.Complete || c.Failure != "" || len(c.Inputs) != c.Source.TaskCount || len(c.Inputs) == 0 || len(c.Attempts) != len(c.Inputs) || c.Source.Seed != uint64(c.Config.Run.Seed) {
		return nil, "", nil, fmt.Errorf("incomplete or incompatible corpus")
	}
	results := []experiment.Result{}
	seen := map[string]bool{}
	for i, in := range c.Inputs {
		if err := ctx.Err(); err != nil {
			return nil, "", nil, err
		}
		t, err := tasks.FromSpec(in.Task)
		if err != nil {
			return nil, "", nil, err
		}
		fp, _ := t.FunctionFingerprint()
		prefix := fmt.Sprintf("%s/train/%d/%s/", c.Source.Phase, c.Source.Seed, c.Source.DatasetID)
		if !strings.HasPrefix(t.ID(), prefix) || fp != in.Fingerprint || seen[t.ID()] || seen[fp] {
			return nil, "", nil, fmt.Errorf("corpus task identity mismatch")
		}
		seen[t.ID()], seen[fp] = true, true
		a := c.Attempts[i]
		if a.Index != i || a.TaskID != t.ID() {
			return nil, "", nil, fmt.Errorf("corpus attempt order mismatch")
		}
		raw, err := os.ReadFile(filepath.Join(runDir(dir, i), "result.json"))
		if err != nil {
			return nil, "", nil, err
		}
		if Digest(raw) != a.ResultDigest {
			return nil, "", nil, fmt.Errorf("receipt digest mismatch")
		}
		var r experiment.Result
		if err = json.Unmarshal(raw, &r); err != nil {
			return nil, "", nil, err
		}
		if r.RunID != a.RunID || r.Terminal.Status != a.Status || r.Terminal.Reason != a.Reason {
			return nil, "", nil, fmt.Errorf("attempt receipt mismatch")
		}
		journal, err := os.ReadFile(filepath.Join(runDir(dir, i), "events.jsonl.gz"))
		if err != nil {
			return nil, "", nil, err
		}
		if Digest(journal) != a.JournalDigest {
			return nil, "", nil, fmt.Errorf("journal digest mismatch")
		}
		z, err := gzip.NewReader(bytes.NewReader(journal))
		if err != nil {
			return nil, "", nil, err
		}
		_, readErr := io.Copy(io.Discard, z)
		closeErr := z.Close()
		if readErr != nil {
			return nil, "", nil, readErr
		}
		if closeErr != nil {
			return nil, "", nil, closeErr
		}
		accepted, err := validateAcceptance(ctx, c.Config.Run, in, r)
		if err != nil {
			return nil, "", nil, err
		}
		if !bytes.Equal(jsonData(accepted), jsonData(a.Accepted)) || (accepted != nil && a.RecheckedInputs != tasks.InputCount) || (accepted == nil && a.RecheckedInputs != 0) {
			return nil, "", nil, fmt.Errorf("corpus acceptance mismatch")
		}
		results = append(results, r)
	}
	return &c, Digest(b), results, nil
}

// Audit replays the deterministic fit and checks the once-per-variant ledger.
// No search is rerun and no other dataset split is accessed.
func Audit(ctx context.Context, dir string) (Summary, error) {
	summary := Summary{Statuses: map[string]int{}}
	c, corpusDigest, results, err := LoadCorpus(ctx, dir)
	if err != nil {
		return summary, err
	}
	m, err := fit(c, corpusDigest)
	if err != nil {
		return summary, err
	}
	modelBytes, err := os.ReadFile(filepath.Join(dir, "model.json"))
	if err != nil {
		return summary, err
	}
	var saved Model
	if err = strictjson.Decode(modelBytes, &saved); err != nil {
		return summary, err
	}
	if !reflect.DeepEqual(saved, m) {
		return summary, fmt.Errorf("frozen model differs from deterministic refit")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "ledger.json"))
	if err != nil {
		return summary, err
	}
	var l Ledger
	if err = strictjson.Decode(raw, &l); err != nil {
		return summary, err
	}
	var workers, supervisors, runCPU, peak int64
	for _, r := range results {
		workers += r.Resources.WorkerUserNS + r.Resources.WorkerSystemNS
		supervisors += r.Resources.SupervisorUserNS + r.Resources.SupervisorSystemNS
		runCPU += r.Resources.TotalCPUNS
		peak = max(peak, r.Resources.PeakMemoryBytes)
		summary.Statuses[r.Terminal.Status]++
	}
	if l.SchemaVersion != Version || !l.Complete || l.CorpusDigest != corpusDigest || l.ModelDigest != Digest(modelBytes) || l.Scope != "once_per_variant_per_corpus" || l.TrainingWorkerCPUNS != workers || l.MeasuredRunsCPUNS != runCPU || l.PeakWorkerRSSBytes != peak || l.TrainingParentCPUNS < supervisors || l.TrainingOverheadCPUNS != l.TrainingParentCPUNS-supervisors || l.TrainingCPUNS != l.TrainingParentCPUNS+workers || l.WeightFittingCPUNS < 0 || l.PreparationCPUNS != l.TrainingCPUNS+l.WeightFittingCPUNS || !reflect.DeepEqual(l.Attribution, map[string]int64{"A": 0, "B": l.PreparationCPUNS, "C": l.PreparationCPUNS, "D": l.PreparationCPUNS}) {
		return summary, fmt.Errorf("preparation ledger does not reconcile")
	}
	raw, err = os.ReadFile(filepath.Join(dir, "b_config.json"))
	if err != nil {
		return summary, err
	}
	b, err := experiment.DecodeConfig(raw)
	if err != nil {
		return summary, err
	}
	want := c.Config.Run.Clone()
	want.Purpose = "online"
	want.Variant = "B"
	want.Search.Variant = "B"
	want.Search.OperationWeights = m.OperationWeights
	want.Preparation = &experiment.Preparation{Scope: l.Scope, CorpusDigest: corpusDigest, ModelDigest: l.ModelDigest, WeightTableDigest: m.WeightTableDigest, TrainingCPUNS: l.TrainingCPUNS, WeightFittingCPUNS: l.WeightFittingCPUNS}
	if !reflect.DeepEqual(b, want) {
		return summary, fmt.Errorf("B configuration differs from fitted model or baseline limits")
	}
	summary = Summary{Complete: true, Tasks: len(c.Inputs), Attempted: len(c.Attempts), Solved: m.SolvedTasks, Statuses: summary.Statuses, CorpusDigest: corpusDigest, ModelDigest: l.ModelDigest, PreparationCPUNS: l.PreparationCPUNS}
	return summary, nil
}
