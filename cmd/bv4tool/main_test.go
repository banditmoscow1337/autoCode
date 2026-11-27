package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/banditmoscow1337/autoCode/conformance"
	"github.com/banditmoscow1337/autoCode/verify"
)

func example(name string) string { return filepath.Join("../../examples", name) }
func TestCLIEndToEnd(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		code     int
		contains string
	}{
		{"fast", []string{"eval", example("max_u4.json"), "7", "12"}, 0, `"output": 12`},
		{"reference", []string{"reference", example("max_u4.json"), "7", "12"}, 0, `"output": 12`},
		{"overflow", []string{"eval", example("add.json"), "15", "1"}, 0, `"output": 0`},
		{"audit", []string{"audit", example("nested_blocks.json")}, 0, `"checked_input_count": 256`},
		{"verified", []string{"verify", example("max_u4.json"), example("tasks/max_u4.json")}, 0, `"event": "CANDIDATE_VERIFIED"`},
		{"refuted", []string{"verify", example("wrong_max.json"), example("tasks/max_u4.json")}, 1, `"event": "CANDIDATE_REFUTED"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, stderr bytes.Buffer
			rc := run(tc.args, &out, &stderr)
			if rc != tc.code || stderr.Len() != 0 || !json.Valid(out.Bytes()) || !strings.Contains(out.String(), tc.contains) {
				t.Fatalf("rc=%d stdout=%s stderr=%s", rc, out.String(), stderr.String())
			}
			if tc.name == "refuted" {
				var r conformance.CheckedResult
				if err := json.Unmarshal(out.Bytes(), &r); err != nil {
					t.Fatal(err)
				}
				if r.Counterexample == nil || r.Counterexample.X != 0 || r.Counterexample.Y != 1 || r.CheckedInputs != 2 || r.EngineAgreementCheckedInputs != 256 {
					t.Fatalf("counterexample %+v", r)
				}
			}
		})
	}
}
func TestCLIRejectsBadInputs(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(bad, []byte(`null`), 0600); err != nil {
		t.Fatal(err)
	}
	cases := [][]string{nil, {"solve"}, {"eval", example("add.json")}, {"eval", "missing.json", "0", "0"}, {"audit", bad}, {"audit", example("invalid_cycle.json")}, {"audit", example("too_large.json")}, {"eval", example("add.json"), "7.0", "0"}, {"eval", example("add.json"), "0", "true"}, {"eval", example("add.json"), "16", "0"}, {"reference", example("add.json"), "-1", "0"}, {"verify", example("max_u4.json"), "missing.json"}, {"verify", example("max_u4.json"), bad}}
	for _, args := range cases {
		var out, stderr bytes.Buffer
		if code := run(args, &out, &stderr); code != 2 || out.Len() != 0 || stderr.Len() == 0 {
			t.Fatalf("args=%v code=%d stdout=%s stderr=%s", args, code, out.String(), stderr.String())
		}
	}
	var stderr bytes.Buffer
	if run([]string{"audit", example("add.json")}, brokenWriter{}, &stderr) != 2 {
		t.Fatal("output error ignored")
	}
	stderr.Reset()
	reportError(&stderr, &conformance.Disagreement{X: 0, Y: 1, Fast: 0, Reference: 1})
	if !strings.Contains(stderr.String(), "EVALUATOR_DISAGREEMENT") {
		t.Fatal("missing disagreement reason")
	}
	stderr.Reset()
	reportError(&stderr, &verify.Failure{Reason: verify.Inconclusive, Cause: errors.New("cancelled")})
	if !strings.Contains(stderr.String(), verify.Inconclusive) {
		t.Fatal("missing failure reason")
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("injected writer failure") }
