//go:build (linux && amd64) || darwin

package training

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/banditmoscow1337/autoCode/experiment"
	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/tasks"
	"github.com/banditmoscow1337/autoCode/tasks/dataset"
)

func TestTrainingWorker(t *testing.T) {
	if os.Args[len(os.Args)-1] != "training-worker" {
		return
	}
	if err := experiment.Worker(os.Stdin, os.Stdout); err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}

// Intentionally contains no private bundle, tune/test/shift files or reference
// graphs. A public manifest + this seed's train tables suffice for training.
func publicFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	cfg := dataset.DefaultConfig("pilot")
	cfg.Seeds = []uint64{17}
	cfg.Profiles[0].Count = 3
	cfg.RejectTrivial = false
	m := dataset.Manifest{SchemaVersion: dataset.SchemaVersion, SemanticsID: ir.SemanticsID, FamilyVersion: dataset.FamilyVersion, Config: cfg, ConfigDigest: cfg.Digest(), BundleDigest: "fixture", Exclusions: []dataset.Exclusion{}, PoolStats: []dataset.PoolStats{}, Tasks: []dataset.Entry{}}
	for i, name := range []string{"not_x", "cegis_demo", "add"} {
		raw, err := os.ReadFile("../examples/tasks/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		task, err := tasks.Decode(raw)
		if err != nil {
			t.Fatal(err)
		}
		spec, _ := task.Spec()
		spec.TaskID = fmt.Sprintf("pilot/train/17/%s/%06d", cfg.DatasetID, i)
		task, err = tasks.FromSpec(spec)
		if err != nil {
			t.Fatal(err)
		}
		fp, _ := task.FunctionFingerprint()
		path := fmt.Sprintf("tasks/train/17/%06d.json", i)
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, path)), 0755); err != nil {
			t.Fatal(err)
		}
		if _, err := writeJSON(filepath.Join(dir, path), spec); err != nil {
			t.Fatal(err)
		}
		m.Tasks = append(m.Tasks, dataset.Entry{TaskID: spec.TaskID, Path: path, Origin: dataset.Origin{Namespace: spec.TaskID, Seed: 17, Split: "train", Candidate: i, TargetOperations: 2}, Identity: dataset.Identity{Function: fp, Family: "fixture"}, GroupID: "fixture", StructuralHash: "unused", ExpandedOperations: 2, Depth: 2})
	}
	if _, err := writeJSON(filepath.Join(dir, "manifest.json"), m); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestTrainingReceiptsRecheckAndAccounting(t *testing.T) {
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	dir := filepath.Join(t.TempDir(), "corpus")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	summary, err := Run(context.Background(), Options{Config: testConfig(), DatasetDir: publicFixture(t), OutputDir: dir, Executable: exe, WorkerArgs: []string{"-test.run=^TestTrainingWorker$", "--", "training-worker"}})
	if err != nil {
		t.Fatal(err)
	}
	if !summary.Complete || summary.Tasks != 3 || summary.Solved != 2 || summary.Statuses[experiment.Exhausted] != 1 {
		t.Fatal(summary)
	}
	audit, err := Audit(context.Background(), dir)
	if err != nil || !reflect.DeepEqual(audit, summary) {
		t.Fatal(audit, err)
	}
	c, _, results, err := LoadCorpus(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if c.Attempts[1].Accepted != nil {
		t.Fatal("reference fallback")
	}
	wrong := ir.Spec(ir.GraphSpec{Nodes: []ir.NodeSpec{ir.Word(0)}, Root: 0})
	r := results[0]
	r.Solution = &wrong
	if _, err = validateAcceptance(context.Background(), c.Config.Run, c.Inputs[0], r); err == nil {
		t.Fatal("accepted changed graph")
	}
	// Even if the receipt is changed consistently, the independent full-table
	// recheck must reject a graph that computes the wrong function.
	r.SearchResult.Solution = &wrong
	r.SearchResult.Checks[len(r.SearchResult.Checks)-1].Graph = wrong
	if _, err = validateAcceptance(context.Background(), c.Config.Run, c.Inputs[0], r); err == nil {
		t.Fatal("missing independent recheck")
	}
	c.Attempts[1].Accepted = &wrong
	if _, err = writeJSON(filepath.Join(dir, "corpus.json"), c); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err = LoadCorpus(context.Background(), dir); err == nil {
		t.Fatal("accepted corpus injection")
	}
}

func TestSourceRejectsMissingAndEscapingEntries(t *testing.T) {
	dir := publicFixture(t)
	_, in, err := LoadInputs(dir, 17)
	if err != nil || len(in) != 3 {
		t.Fatal(err)
	}
	if _, _, err = LoadInputs(dir, 29); err == nil {
		t.Fatal("accepted absent seed")
	}
	path := filepath.Join(dir, "manifest.json")
	raw, _ := os.ReadFile(path)
	var m dataset.Manifest
	if err = json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	m.Tasks[0].Path = "../../reference.json"
	if _, err = writeJSON(path, m); err != nil {
		t.Fatal(err)
	}
	if _, _, err = LoadInputs(dir, 17); err == nil {
		t.Fatal("accepted unsafe path")
	}
}

func TestCancelledTrainingHasNoModel(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cancelled")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s, err := Run(ctx, Options{Config: testConfig(), DatasetDir: publicFixture(t), OutputDir: dir})
	if err == nil || s.Complete {
		t.Fatal(s, err)
	}
	for _, file := range []string{"corpus.json", "ledger.json", "summary.json"} {
		if _, err := os.Stat(filepath.Join(dir, file)); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"model.json", "b_config.json"} {
		if _, err := os.Stat(filepath.Join(dir, file)); !os.IsNotExist(err) {
			t.Fatal("incomplete corpus produced model")
		}
	}
}
