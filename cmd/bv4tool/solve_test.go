package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/search"
)

func TestSolveCLIArtifacts(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "demo")
	var out, stderr bytes.Buffer
	code := run([]string{"solve", "-out", dir, example("tasks/cegis_demo.json")}, &out, &stderr)
	if code != 0 || stderr.Len() != 0 {
		t.Fatalf("code=%d err=%s out=%s", code, stderr.String(), out.String())
	}
	var r search.Result
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if r.Outcome != search.Found || r.Stats.Counterexamples != 1 {
		t.Fatal(r)
	}
	saved, err := os.ReadFile(filepath.Join(dir, "result.json"))
	if err != nil || !bytes.Equal(saved, out.Bytes()) {
		t.Fatal("result output mismatch", err)
	}
	graph, err := os.ReadFile(filepath.Join(dir, "solution.json"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := ir.Decode(graph)
	if err != nil {
		t.Fatal(err)
	}
	if p.ExpandedSize() != 2 {
		t.Fatal("wrong graph")
	}
	log, err := os.ReadFile(filepath.Join(dir, "search.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if len(strings.Split(strings.TrimSpace(string(log)), "\n")) != 4 {
		t.Fatal("missing CEGIS events")
	}
	// A second invocation must not leave/overwrite stale evidence.
	out.Reset()
	stderr.Reset()
	if run([]string{"solve", "-out", dir, example("tasks/add.json")}, &out, &stderr) != 2 {
		t.Fatal("overwrote existing output directory")
	}
}

func TestSolveCLIStoppedAndComplete(t *testing.T) {
	for _, tc := range []struct {
		name  string
		flags []string
		want  string
	}{
		{"complete", []string{"-max-ops", "0"}, search.Complete},
		{"deadline", []string{"-wall-timeout", "1ns"}, search.Stopped},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "run")
			args := append([]string{"solve", "-out", dir}, tc.flags...)
			args = append(args, example("tasks/add.json"))
			var out, stderr bytes.Buffer
			code := run(args, &out, &stderr)
			var r search.Result
			if err := json.Unmarshal(out.Bytes(), &r); err != nil {
				t.Fatal(err)
			}
			if code != 1 || stderr.Len() != 0 || r.Outcome != tc.want || r.Solution != nil {
				t.Fatalf("%d %s %+v", code, stderr.String(), r)
			}
			if tc.name == "deadline" && r.Reason != "WALL_DEADLINE" {
				t.Fatal(r.Reason)
			}
			if _, err := os.Stat(filepath.Join(dir, "solution.json")); !os.IsNotExist(err) {
				t.Fatal("stale solution")
			}
		})
	}
	cfg := search.DefaultConfig()
	cfg.MaxCandidates = 1
	data, _ := json.Marshal(cfg)
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if run([]string{"solve", "-config", path, example("tasks/add.json")}, &out, &stderr) != 1 || !strings.Contains(out.String(), "CANDIDATE_LIMIT") {
		t.Fatal(out.String(), stderr.String())
	}
}

func TestSolveCLIBadInputsAndOutputFailure(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(bad, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"-max-ops", "13", example("tasks/add.json")},
		{"-max-ops", "-1", example("tasks/add.json")},
		{"-wall-timeout", "0", example("tasks/add.json")},
		{"-config", bad, example("tasks/add.json")},
		{"-config", "missing", example("tasks/add.json")},
		{"-no-such-flag", example("tasks/add.json")},
		{bad}, {"missing"}, {},
	} {
		var out, stderr bytes.Buffer
		if run(append([]string{"solve"}, args...), &out, &stderr) != 2 || out.Len() != 0 || stderr.Len() == 0 {
			t.Fatalf("args %v: %s %s", args, out.String(), stderr.String())
		}
	}
	var stderr bytes.Buffer
	if run([]string{"solve", example("tasks/constant7.json")}, brokenWriter{}, &stderr) != 2 {
		t.Fatal("ignored write failure")
	}
}
