//go:build (linux && amd64) || darwin

package library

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
	"github.com/banditmoscow1337/autoCode/search"
	"github.com/banditmoscow1337/autoCode/tasks"
	"github.com/banditmoscow1337/autoCode/tasks/dataset"
	"github.com/banditmoscow1337/autoCode/training"
)

func TestMiningTrainingWorker(t *testing.T) {
	if os.Args[len(os.Args)-1] != "mining-training-worker" {
		return
	}
	if err := experiment.Worker(os.Stdin, os.Stdout); err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}
func measuredCorpus(t *testing.T) string {
	t.Helper()
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	dir := t.TempDir()
	cfg := dataset.DefaultConfig("pilot")
	cfg.Seeds = []uint64{17}
	cfg.Profiles[0].Count = 2
	cfg.RejectTrivial = false
	m := dataset.Manifest{SchemaVersion: dataset.SchemaVersion, SemanticsID: ir.SemanticsID, FamilyVersion: dataset.FamilyVersion, Config: cfg, ConfigDigest: cfg.Digest(), BundleDigest: "fixture", Exclusions: []dataset.Exclusion{}, PoolStats: []dataset.PoolStats{}, Tasks: []dataset.Entry{}}
	// One accepted two-operation graph and one deliberately exhausted task.
	for i, name := range []string{"cegis_demo", "three_ops"} {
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
		task, _ = tasks.FromSpec(spec)
		fp, _ := task.FunctionFingerprint()
		path := fmt.Sprintf("tasks/train/17/%06d.json", i)
		if err = os.MkdirAll(filepath.Dir(filepath.Join(dir, path)), 0755); err != nil {
			t.Fatal(err)
		}
		if _, err = writeJSON(filepath.Join(dir, path), spec); err != nil {
			t.Fatal(err)
		}
		m.Tasks = append(m.Tasks, dataset.Entry{TaskID: spec.TaskID, Path: path, Origin: dataset.Origin{Namespace: spec.TaskID, Seed: 17, Split: "train", Candidate: i, TargetOperations: 2}, Identity: dataset.Identity{Function: fp, Family: "fixture"}, GroupID: "fixture", StructuralHash: "unused", ExpandedOperations: 2, Depth: 2})
	}
	if _, err := writeJSON(filepath.Join(dir, "manifest.json"), m); err != nil {
		t.Fatal(err)
	}
	s := search.DefaultConfig()
	s.MaxOperations = 2
	c := training.Config{SchemaVersion: training.Version, Recipe: training.Recipe, Smoothing: 1, Run: experiment.Config{SchemaVersion: Version, Variant: "A", Purpose: "training", Seed: 17, CPULimits: []experiment.CPUBudget{{Scope: "run_total", LimitNS: 10e9}}, MemoryLimitBytes: 512 << 20, WallTimeoutNS: 30e9, PollIntervalNS: 2e6, GoMaxProcs: 1, Search: s}}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "training")
	summary, err := training.Run(context.Background(), training.Options{Config: c, DatasetDir: dir, OutputDir: out, Executable: exe, WorkerArgs: []string{"-test.run=^TestMiningTrainingWorker$", "--", "mining-training-worker"}})
	if err != nil || summary.Solved != 1 || summary.Tasks != 2 {
		t.Fatal(summary, err)
	}
	return out
}
func TestReceiptedCorpusMiningAuditAndFailureAccounting(t *testing.T) {
	corpus := measuredCorpus(t)
	out := filepath.Join(t.TempDir(), "mined")
	s, err := Run(context.Background(), DefaultConfig(), corpus, out)
	if err != nil || !s.Complete || s.AcceptedSolutions != 1 || s.Candidates < 1 || s.TotalCPUNS <= 0 {
		t.Fatal(s, err)
	}
	audited, err := Audit(context.Background(), corpus, out)
	if err != nil || !reflect.DeepEqual(s, audited) {
		t.Fatal(audited, err)
	}
	raw, _ := os.ReadFile(filepath.Join(out, "pool.json"))
	var pool Pool
	if err = json.Unmarshal(raw, &pool); err != nil {
		t.Fatal(err)
	}
	if pool.TrainingTasks != 2 {
		t.Fatal("unsuccessful task vanished")
	}
	// Even a consistently changed ledger digest cannot hide forged provenance.
	pool.Candidates[0].Origins[0].ProgramHash = "forged"
	changed, err := writeJSON(filepath.Join(out, "pool.json"), pool)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(out, "ledger.json"))
	var ledger Ledger
	if err = json.Unmarshal(data, &ledger); err != nil {
		t.Fatal(err)
	}
	ledger.PoolDigest = digest(changed)
	if _, err = writeJSON(filepath.Join(out, "ledger.json"), ledger); err != nil {
		t.Fatal(err)
	}
	if _, err = Audit(context.Background(), corpus, out); err == nil {
		t.Fatal("accepted forged provenance")
	}
	// An existing directory is never overwritten.
	if _, err = Run(context.Background(), DefaultConfig(), corpus, out); err == nil {
		t.Fatal("overwrote output")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	failed := filepath.Join(t.TempDir(), "failed")
	if s, err = Run(ctx, DefaultConfig(), corpus, failed); err == nil || s.Complete {
		t.Fatal(s, err)
	}
	if _, err = os.Stat(filepath.Join(failed, "pool.json")); !os.IsNotExist(err) {
		t.Fatal("cancelled mining published pool")
	}
	if _, err = os.Stat(filepath.Join(failed, "ledger.json")); err != nil {
		t.Fatal("failure costs lost", err)
	}
	// Failed A attempts cannot be replaced by a syntactically valid graph.
	raw, _ = os.ReadFile(filepath.Join(corpus, "corpus.json"))
	var c training.Corpus
	if err = json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	c.Attempts[1].Accepted = c.Attempts[0].Accepted
	if _, err = writeJSON(filepath.Join(corpus, "corpus.json"), c); err != nil {
		t.Fatal(err)
	}
	if _, err = Run(context.Background(), DefaultConfig(), corpus, filepath.Join(t.TempDir(), "injected")); err == nil {
		t.Fatal("used unaccepted graph")
	}
}
