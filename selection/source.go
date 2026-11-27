package selection

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/banditmoscow1337/autoCode/experiment"
	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/library"
	"github.com/banditmoscow1337/autoCode/tasks"
	"github.com/banditmoscow1337/autoCode/tasks/dataset"
	"github.com/banditmoscow1337/autoCode/training"
)

type sources struct {
	corpus                   *training.Corpus
	pool                     library.Pool
	base                     experiment.Config
	mining                   library.Ledger
	corpusDigest, poolDigest string
	programs                 []*ir.Program
	tune                     []training.Input
}

func load(ctx context.Context, cfg Config, corpusDir, poolDir, datasetDir string) (sources, error) {
	s := sources{}
	if _, err := training.Audit(ctx, corpusDir); err != nil {
		return s, err
	}
	var err error
	s.corpus, s.corpusDigest, _, err = training.LoadCorpus(ctx, corpusDir)
	if err != nil {
		return s, err
	}
	if _, err = library.Audit(ctx, corpusDir, poolDir); err != nil {
		return s, err
	}
	raw, err := os.ReadFile(filepath.Join(poolDir, "pool.json"))
	if err != nil {
		return s, err
	}
	s.pool, err = library.DecodePool(ctx, raw)
	if err != nil {
		return s, err
	}
	s.poolDigest = digest(raw)
	if s.pool.CorpusDigest != s.corpusDigest {
		return s, fmt.Errorf("pool/corpus mismatch")
	}
	if _, err = readJSON(filepath.Join(poolDir, "ledger.json"), &s.mining); err != nil {
		return s, err
	}
	raw, err = os.ReadFile(filepath.Join(corpusDir, "b_config.json"))
	if err != nil {
		return s, err
	}
	s.base, err = experiment.DecodeConfig(raw)
	if err != nil {
		return s, err
	}
	for _, a := range s.corpus.Attempts {
		if a.Accepted != nil {
			p, e := ir.New(*a.Accepted)
			if e != nil {
				return s, e
			}
			s.programs = append(s.programs, p)
		}
	}
	if cfg.Variant == "D" {
		s.tune, err = loadTune(datasetDir, s.corpus, cfg.TuneTasks)
	}
	return s, err
}

// Only the public manifest and this seed's selected tune tables are opened.
// The manifest must be byte-identical to the one bound by the training corpus.
// Private references and test/shift task files are never read.
func loadTune(dir string, c *training.Corpus, count int) ([]training.Input, error) {
	var m dataset.Manifest
	raw, err := readJSON(filepath.Join(dir, "manifest.json"), &m)
	if err != nil {
		return nil, err
	}
	if digest(raw) != c.Source.ManifestDigest || m.Config.Validate() != nil || m.SchemaVersion != dataset.SchemaVersion || m.SemanticsID != ir.SemanticsID || m.ConfigDigest != c.Source.ConfigDigest || m.BundleDigest != c.Source.BundleDigest || m.FamilyVersion != dataset.FamilyVersion {
		return nil, fmt.Errorf("tune dataset is not the corpus-bound manifest")
	}
	trainFunctions, trainFamilies, trainGroups := map[string]bool{}, map[string]bool{}, map[string]bool{}
	entries := []dataset.Entry{}
	for _, e := range m.Tasks {
		if e.Origin.Split == "train" {
			trainFunctions[e.Identity.Function] = true
			trainFamilies[e.Identity.Family] = true
			trainGroups[e.GroupID] = true
		}
		if e.Origin.Split == "tune" && e.Origin.Seed == c.Source.Seed {
			entries = append(entries, e)
		}
	}
	if len(entries) != m.Config.Profiles[1].Count || count > len(entries) {
		return nil, fmt.Errorf("incomplete or insufficient tuning inventory")
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].TaskID < entries[j].TaskID })
	inputs := []training.Input{}
	seen := map[string]bool{}
	for _, e := range entries {
		wantPath := fmt.Sprintf("tasks/tune/%d/%06d.json", c.Source.Seed, e.Origin.Candidate)
		wantID := fmt.Sprintf("%s/tune/%d/%s/%06d", c.Source.Phase, c.Source.Seed, c.Source.DatasetID, e.Origin.Candidate)
		if e.Origin.Candidate < 0 || e.Origin.Candidate >= 1000000 || e.Path != wantPath || e.TaskID != wantID || e.Origin.Namespace != wantID || seen[e.TaskID] || seen[e.Identity.Function] || trainFunctions[e.Identity.Function] || trainFamilies[e.Identity.Family] || trainGroups[e.GroupID] {
			return nil, fmt.Errorf("tune identity, duplicate, or train/tune leakage")
		}
		seen[e.TaskID], seen[e.Identity.Function] = true, true
		if len(inputs) >= count {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Path))
		if err != nil {
			return nil, err
		}
		t, err := tasks.Decode(raw)
		if err != nil {
			return nil, err
		}
		fp, _ := t.FunctionFingerprint()
		if t.ID() != e.TaskID || fp != e.Identity.Function {
			return nil, fmt.Errorf("tune table fingerprint mismatch")
		}
		spec, _ := t.Spec()
		inputs = append(inputs, training.Input{Path: e.Path, Fingerprint: fp, Task: spec})
	}
	return inputs, nil
}
