package selection

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/banditmoscow1337/autoCode/tasks/dataset"
	"github.com/banditmoscow1337/autoCode/training"
)

func TestTuneLoadingNeedsOnlyBoundTuneFiles(t *testing.T) {
	cfg := dataset.DefaultConfig("pilot")
	cfg.DatasetID = "stage9-unit-pilot"
	cfg.Seeds = []uint64{17}
	for i := range cfg.Profiles {
		cfg.Profiles[i].Count = 4
	}
	bundle, err := dataset.Generate(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), "pilot")
	if err := dataset.Write(source, bundle); err != nil {
		t.Fatal(err)
	}
	var m dataset.Manifest
	manifestRaw, err := readJSON(filepath.Join(source, "manifest.json"), &m)
	if err != nil {
		t.Fatal(err)
	}
	c := training.Corpus{
		Source: training.Source{
			DatasetID:      cfg.DatasetID,
			Phase:          cfg.Phase,
			Seed:           17,
			ManifestDigest: digest(manifestRaw),
			BundleDigest:   m.BundleDigest,
			ConfigDigest:   m.ConfigDigest,
			TaskCount:      cfg.Profiles[0].Count,
		},
	}
	want, err := loadTune(source, &c, 4)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	copyFile := func(rel string) {
		t.Helper()
		raw, e := os.ReadFile(filepath.Join(source, rel))
		if e != nil {
			t.Fatal(e)
		}
		dst := filepath.Join(dir, rel)
		if e = os.MkdirAll(filepath.Dir(dst), 0755); e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(dst, raw, 0644); e != nil {
			t.Fatal(e)
		}
	}
	copyFile("manifest.json")
	for _, in := range want {
		copyFile(in.Path)
	}
	if got, e := loadTune(dir, &c, 4); e != nil || len(got) != 4 {
		t.Fatalf("loaded private/train/test/shift data: %v", e)
	}
	if _, e := loadTune(dir, &c, 5); e == nil {
		t.Fatal("accepted too many tune tasks")
	}
	changed := want[0].Task
	changed.ExpectedOutputs[0] = (changed.ExpectedOutputs[0] + 1) % 16
	raw, _ := json.Marshal(changed)
	if e := os.WriteFile(filepath.Join(dir, want[0].Path), raw, 0644); e != nil {
		t.Fatal(e)
	}
	if _, e := loadTune(dir, &c, 4); e == nil {
		t.Fatal("accepted altered tune table")
	}
	copyFile(want[0].Path)
	raw, e := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dir, "manifest.json"), append(raw, ' '), 0644); e != nil {
		t.Fatal(e)
	}
	if _, e := loadTune(dir, &c, 4); e == nil {
		t.Fatal("accepted a different manifest")
	}
}
