package search

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/banditmoscow1337/autoCode/conformance"
	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/tasks"
	"github.com/banditmoscow1337/autoCode/verify"
)

func fixture(t *testing.T, name string) *tasks.Task {
	t.Helper()
	data, err := os.ReadFile("../examples/tasks/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	task, err := tasks.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	return task
}
func constant(t *testing.T, n int) *tasks.Task {
	t.Helper()
	a := make([]int, 256)
	for i := range a {
		a[i] = n
	}
	task, err := tasks.New("constant", a)
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func TestControlSuite(t *testing.T) {
	for _, name := range []string{"constant7", "identity_x", "identity_y", "not_x", "add", "sub", "shl1", "xor_xy", "shift_sum", "max_u4", "three_ops", "cegis_demo"} {
		t.Run(name, func(t *testing.T) {
			task := fixture(t, name)
			r, err := Solve(context.Background(), task, DefaultConfig())
			if err != nil {
				t.Fatal(err)
			}
			if r.Outcome != Found || r.Solution == nil {
				t.Fatalf("%s %s: %+v", r.Outcome, r.Reason, r.Stats)
			}
			p, err := ir.New(*r.Solution)
			if err != nil {
				t.Fatal(err)
			}
			checked, err := conformance.Check(context.Background(), p, task)
			if err != nil || checked.Event != verify.Verified {
				t.Fatalf("%+v %v", checked, err)
			}
			if len(r.Solution.Blocks) != 0 || p.ExpandedSize() > 3 {
				t.Fatal("outside baseline grammar")
			}
			if name == "three_ops" && p.ExpandedSize() != 3 {
				t.Fatalf("expected three-op demo, got %d", p.ExpandedSize())
			}
			t.Logf("size=%d candidates=%d counterexamples=%d", p.ExpandedSize(), r.Stats.TestedCandidates, r.Stats.Counterexamples)
		})
	}
}

func TestCEGISAndDeterminism(t *testing.T) {
	task := fixture(t, "cegis_demo")
	a, err := Solve(context.Background(), task, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	b, err := Solve(context.Background(), task, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Fatal("identical runs differ")
	}
	if a.Outcome != Found || len(a.Checks) != 2 || a.Stats.Counterexamples != 1 || len(a.Examples) != 9 {
		t.Fatalf("unexpected loop %+v", a.Stats)
	}
	ce := a.Checks[0].Verification.Counterexample
	if ce == nil || *ce != (verify.Counterexample{X: 2, Y: 0, Index: 32, Expected: 2, Actual: 6}) {
		t.Fatalf("%+v", ce)
	}
	if a.Checks[0].CandidateNumber != 960 || a.Checks[1].CandidateNumber != 4899 {
		t.Fatal("unexpected candidate order")
	}
	if a.Checks[1].Verification.CheckedInputs != 256 {
		t.Fatal("incomplete acceptance")
	}
	var log bytes.Buffer
	if err := WriteLog(&log, a); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(log.String()), "\n")
	if len(lines) != 4 {
		t.Fatal(log.String())
	}
	for _, line := range lines {
		if !json.Valid([]byte(line)) {
			t.Fatal("invalid log")
		}
	}
	if err := WriteLog(brokenWriter{}, a); err == nil {
		t.Fatal("swallowed log error")
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("write failure") }

func TestLimitsAndCompleteGrammar(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		modify       func(*Config)
	}{
		{"candidates", "CANDIDATE_LIMIT", func(c *Config) { c.MaxCandidates = 1 }},
		{"construction", "CONSTRUCTION_LIMIT", func(c *Config) { c.MaxConstructionSteps = 1 }},
		{"buffer_count", "BUFFER_CANDIDATE_LIMIT", func(c *Config) { c.MaxBufferedCandidates = 1 }},
		{"buffer_key", "BUFFER_KEY_LIMIT", func(c *Config) { c.MaxBufferedKeyBytes = 1 }},
		{"key", "KEY_LIMIT", func(c *Config) { c.MaxKeyBytes = 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			tc.modify(&cfg)
			r, err := Solve(context.Background(), fixture(t, "identity_y"), cfg)
			if err != nil {
				t.Fatal(err)
			}
			if r.Outcome != Stopped || r.Reason != tc.reason || r.Solution != nil {
				t.Fatalf("%+v", r)
			}
			if r.Stats.TestedCandidates > cfg.MaxCandidates || r.Stats.ConstructionSteps > cfg.MaxConstructionSteps || r.Stats.PeakBufferedCandidates > cfg.MaxBufferedCandidates || r.Stats.PeakBufferedKeyBytes > cfg.MaxBufferedKeyBytes {
				t.Fatal("limit exceeded")
			}
		})
	}
	cfg := DefaultConfig()
	cfg.MaxCandidates = 1
	r, err := Solve(context.Background(), constant(t, 0), cfg)
	if err != nil || r.Outcome != Found || r.Stats.TestedCandidates != 1 {
		t.Fatalf("inclusive candidate limit: %+v %v", r, err)
	}
	cfg = DefaultConfig()
	cfg.MaxOperations = 0
	cfg.MaxCandidates = 18
	r, err = Solve(context.Background(), fixture(t, "add"), cfg)
	if err != nil || r.Outcome != Complete || r.Stats.TestedCandidates != 18 || r.Solution != nil {
		t.Fatalf("leaf grammar: %+v %v", r, err)
	}
	cfg.MaxOperations = 1
	cfg.MaxCandidates = 1692
	r, err = Solve(context.Background(), fixture(t, "max_u4"), cfg)
	if err != nil || r.Outcome != Complete || r.Stats.TestedCandidates != 1692 {
		t.Fatalf("one-op grammar: %+v %v", r, err)
	}
	// A higher bound is supported without silently reducing it to three.
	cfg = DefaultConfig()
	cfg.MaxOperations = 12
	r, err = Solve(context.Background(), constant(t, 0), cfg)
	if err != nil || r.Outcome != Found || r.Config.MaxOperations != 12 {
		t.Fatal(r, err)
	}
}

func TestCancellationAndCheckerFailures(t *testing.T) {
	task := constant(t, 0)
	for _, late := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		if !late {
			cancel()
		}
		checker := func(ctx context.Context, p *ir.Program, task *tasks.Task) (conformance.CheckedResult, error) {
			r, err := conformance.Check(ctx, p, task)
			cancel()
			return r, err
		}
		r, err := solve(ctx, task, DefaultConfig(), checker)
		cancel()
		if err != nil || r.Outcome != Stopped || r.Reason != "CANCELLED" || r.Solution != nil || len(r.Checks) != 0 {
			t.Fatalf("late=%v %+v %v", late, r, err)
		}
	}
	for _, bad := range []string{"error", "disagreement", "incomplete", "missing_audit", "metadata", "unexpected", "bad_counterexample"} {
		t.Run(bad, func(t *testing.T) {
			checker := func(ctx context.Context, p *ir.Program, task *tasks.Task) (conformance.CheckedResult, error) {
				if bad == "error" {
					return conformance.CheckedResult{}, errors.New("checker failed")
				}
				if bad == "disagreement" {
					return conformance.CheckedResult{}, &conformance.Disagreement{X: 2, Y: 0, Fast: 6, Reference: 2}
				}
				r, err := conformance.Check(ctx, p, task)
				if err != nil {
					return r, err
				}
				switch bad {
				case "incomplete":
					r.CheckedInputs = 255
				case "missing_audit":
					r.EngineAgreementCheckedInputs = 255
				case "metadata":
					r.TaskDigest = "wrong"
				case "unexpected":
					r.Event = "SOLVED"
				case "bad_counterexample":
					r.Event = verify.Refuted
					r.Counterexample = &verify.Counterexample{X: 16}
				}
				return r, nil
			}
			r, err := solve(context.Background(), task, DefaultConfig(), checker)
			if err == nil || r.Outcome != Failed || r.Solution != nil {
				t.Fatalf("%+v %v", r, err)
			}
		})
	}
}

func TestInvalidConfigurationAndInputs(t *testing.T) {
	cfg := DefaultConfig()
	data, _ := json.Marshal(cfg)
	parsed, err := DecodeConfig(data)
	if err != nil || !reflect.DeepEqual(parsed, cfg) {
		t.Fatal(parsed, err)
	}
	for _, bad := range []string{`{}`, strings.Replace(string(data), `"A"`, `"B"`, 1), strings.Replace(string(data), `"max_operations":3`, `"max_operations":13`, 1), strings.Replace(string(data), `"max_candidates":200000`, `"max_candidates":0`, 1), strings.Replace(string(data), `"max_operations":3`, `"max_operations":3,"max_operations":2`, 1), strings.Replace(string(data), `"variant"`, `"Variant"`, 1)} {
		if _, err := DecodeConfig([]byte(bad)); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	if _, err := Solve(nil, constant(t, 0), cfg); err == nil {
		t.Fatal("nil context")
	}
	if _, err := Solve(context.Background(), nil, cfg); err == nil {
		t.Fatal("nil task")
	}
	cfg.MaxOperations = -1
	if _, err := Solve(context.Background(), constant(t, 0), cfg); err == nil {
		t.Fatal("negative bound")
	}
}
