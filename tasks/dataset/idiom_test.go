package dataset

import (
	"context"
	"path/filepath"
	"testing"
)

func TestIdiomDatasetGeneratesAndAuditsCleanly(t *testing.T) {
	cfg := DefaultConfig("pilot")
	cfg.GeneratorVersion = GeneratorVersionIdiom
	cfg.DatasetID = "stage10-unit-idiom"
	cfg.Seeds = []uint64{17}
	for i := range cfg.Profiles {
		cfg.Profiles[i].Count = 4
		if cfg.Profiles[i].Split != "shift" {
			cfg.Profiles[i].IdiomPercent = 80
		}
	}
	b, err := Generate(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "idiom")
	if err := Write(dir, b); err != nil {
		t.Fatal(err)
	}
	read, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	report, err := Audit(context.Background(), read)
	if err != nil || report.Status != "PASS" || report.TaskCount != 16 {
		t.Fatalf("audit failed: %+v %v", report, err)
	}
}
