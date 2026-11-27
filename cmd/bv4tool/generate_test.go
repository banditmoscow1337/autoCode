package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/banditmoscow1337/autoCode/tasks/dataset"
)

func TestDatasetCLI(t *testing.T) {
	temp := t.TempDir()
	cfg := dataset.DefaultConfig("pilot")
	cfg.DatasetID = "cli-pilot"
	cfg.Seeds = []uint64{17}
	for i := range cfg.Profiles {
		cfg.Profiles[i].Count = 1
	}
	configPath := filepath.Join(temp, "config.json")
	data, _ := json.Marshal(cfg)
	if err := os.WriteFile(configPath, data, 0644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(temp, "dataset")
	var out, errOut bytes.Buffer
	call := func(want int, args ...string) {
		t.Helper()
		out.Reset()
		errOut.Reset()
		if got := run(args, &out, &errOut); got != want {
			t.Fatalf("%v: code %d, want %d: %s %s", args, got, want, &out, &errOut)
		}
	}
	call(0, "generate", "-config", configPath, "-out", dir)
	var generated struct {
		TaskCount int `json:"task_count"`
	}
	if err := json.Unmarshal(out.Bytes(), &generated); err != nil || generated.TaskCount != 4 {
		t.Fatal("generation summary", err)
	}
	call(0, "audit-dataset", dir)
	call(2, "generate", "-config", configPath, "-out", dir)
	call(2, "generate")
	call(2, "audit-dataset")
	call(2, "generate", "-unknown")
	cfg.Phase = "main"
	cfg.DatasetID = "cli-main"
	data, _ = json.Marshal(cfg)
	if err := os.WriteFile(configPath, data, 0644); err != nil {
		t.Fatal(err)
	}
	mainDir := filepath.Join(temp, "main")
	call(2, "generate", "-config", configPath, "-out", mainDir)
	if _, err := os.Stat(mainDir); !os.IsNotExist(err) {
		t.Fatal("failed generation published a corpus", err)
	}
	call(0, "generate", "-config", configPath, "-out", mainDir, "-exclude", dir)
	call(2, "audit-dataset", mainDir)
	call(0, "audit-dataset", mainDir, dir)
	if err := os.WriteFile(filepath.Join(dir, "tasks", "injected.json"), []byte("{}"), 0644); err != nil {
		t.Fatal(err)
	}
	call(2, "audit-dataset", dir)
}
