package search

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/banditmoscow1337/autoCode/conformance"
	"github.com/banditmoscow1337/autoCode/eval"
	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/tasks"
	"github.com/banditmoscow1337/autoCode/verify"
)

const (
	Found    = "FOUND"
	Stopped  = "STOPPED"
	Complete = "GRAMMAR_COMPLETE"
	Failed   = "ERROR"
)

type Check struct {
	CandidateNumber uint64                    `json:"candidate_number"`
	SearchCost      int                       `json:"search_cost"`
	CompactKey      string                    `json:"compact_key"`
	Graph           ir.ProgramSpec            `json:"graph"`
	Verification    conformance.CheckedResult `json:"verification"`
}
type Result struct {
	SchemaVersion        string           `json:"schema_version"`
	ProtocolID           string           `json:"protocol_id"`
	ProtocolVersion      string           `json:"protocol_version"`
	SemanticsID          string           `json:"semantics_id"`
	Mode                 string           `json:"mode"`
	TaskID               string           `json:"task_id"`
	TaskDigest           string           `json:"task_digest"`
	Config               Config           `json:"config"`
	Outcome              string           `json:"outcome"`
	Reason               string           `json:"reason,omitempty"`
	Stats                Stats            `json:"stats"`
	CandidateOrderDigest string           `json:"candidate_order_digest"`
	InitialExamples      []verify.Example `json:"initial_examples"`
	Examples             []verify.Example `json:"final_examples"`
	Checks               []Check          `json:"checks"`
	Solution             *ir.ProgramSpec  `json:"solution,omitempty"`
}

type checkFunc func(context.Context, *ir.Program, *tasks.Task) (conformance.CheckedResult, error)

var found = errors.New("internal: verified candidate found")

// Solve only sees checker-supplied examples when filtering. The complete table
// is passed to the independent checker, never used for semantic deduplication.
// The frozen library is task-independent; there are no shared search caches.
func Solve(ctx context.Context, task *tasks.Task, cfg Config) (Result, error) {
	return solve(ctx, task, cfg, conformance.Check)
}

// SolveObserved adds streaming checkpoints for the supervised stage-5 runner.
func SolveObserved(ctx context.Context, task *tasks.Task, cfg Config, observe Observer) (Result, error) {
	return solveObserved(ctx, task, cfg, conformance.Check, observe)
}

func solve(ctx context.Context, task *tasks.Task, cfg Config, check checkFunc) (result Result, err error) {
	return solveObserved(ctx, task, cfg, check, nil)
}

func solveObserved(ctx context.Context, task *tasks.Task, cfg Config, check checkFunc, observe Observer) (result Result, err error) {
	cfg = cfg.Clone()
	result = Result{SchemaVersion: "1.0.0", ProtocolID: ir.ProtocolID, ProtocolVersion: ir.ProtocolVersion, SemanticsID: ir.SemanticsID, Mode: "engineering-stage4", Config: cfg.Clone(), Outcome: Failed, Checks: []Check{}}
	h := sha256.New()
	defer func() {
		result.CandidateOrderDigest = hex.EncodeToString(h.Sum(nil))
		if err != nil {
			result.Reason = err.Error()
		}
	}()
	if ctx == nil || check == nil {
		return result, fmt.Errorf("context and checker are required")
	}
	if err = cfg.Validate(); err != nil {
		return result, err
	}
	if err = task.Validate(); err != nil {
		return result, err
	}
	result.TaskID = task.ID()
	result.TaskDigest, err = task.Digest()
	if err != nil {
		return result, err
	}
	result.InitialExamples, err = verify.InitialExamples(task)
	if err != nil {
		return result, err
	}
	result.Examples = append([]verify.Example(nil), result.InitialExamples...)
	seen := map[int]bool{}
	for _, s := range result.Examples {
		seen[16*s.X+s.Y] = true
	}
	emit := func(kind string, check *Check) error {
		if observe == nil {
			return nil
		}
		if check != nil {
			data, err := json.Marshal(check)
			if err != nil {
				return err
			}
			var copy Check
			if err := json.Unmarshal(data, &copy); err != nil {
				return err
			}
			check = &copy
		}
		return observe(Observation{Event: kind, Stats: result.Stats, Check: check})
	}
	if err = emit("SEARCH_STARTED", nil); err != nil {
		return result, err
	}
	if cfg.GrammarID == GrammarIDEUSolver {
		err = solveEUSolverOE(ctx, task, cfg, check, emit, &result, h, seen)
	} else if cfg.GrammarID == GrammarIDBottomUpOE {
		err = solveBottomUpOE(ctx, task, cfg, check, emit, &result, h, seen)
	} else {
		e := newEnumerator(ctx, cfg, &result.Stats)
		e.checkpoint = func() error { return emit("SEARCH_PROGRESS", nil) }
		err = e.walk(func(c candidate) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if result.Stats.TestedCandidates >= cfg.MaxCandidates {
			return &stopError{"CANDIDATE_LIMIT"}
		}
		p, err := ir.New(ir.Spec(c.graph, cfg.Blocks...))
		if err != nil {
			return fmt.Errorf("enumerator produced invalid graph: %w", err)
		}
		// Cross-check the enumerator's ordering metadata against the IR. A bug
		// must fail this run, not silently change the prescribed order/grammar.
		cost, costErr := cfg.programCost(p)
		if costErr != nil || cost != c.cost || p.ExpandedSize() != c.size || c.size > cfg.MaxOperations {
			return fmt.Errorf("enumerator cost/size mismatch")
		}
		key, err := p.CompactKey(cfg.MaxKeyBytes)
		if err != nil {
			return err
		}
		if string(key) != c.key {
			return fmt.Errorf("enumerator canonical key mismatch")
		}
		result.Stats.TestedCandidates++
		if result.Stats.TestedCandidates%256 == 0 {
			if err := emit("SEARCH_PROGRESS", nil); err != nil {
				return err
			}
		}
		fmt.Fprintf(h, "%d\t%d\t%s\n", c.cost, c.size, c.key)
		fast, err := eval.Compile(p)
		if err != nil {
			return err
		}
		for _, s := range result.Examples {
			if err := ctx.Err(); err != nil {
				return err
			}
			got, err := fast.Run(s.X, s.Y)
			if err != nil {
				return err
			}
			result.Stats.SampleEvaluations++
			if got != s.Expected {
				return nil
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		result.Stats.CheckerCalls++
		if err := emit("CHECK_STARTED", nil); err != nil {
			return err
		}
		checked, err := check(ctx, p, task)
		if err != nil {
			return err
		}
		// In particular, late verification never overrides cancellation.
		if err := ctx.Err(); err != nil {
			return err
		}
		if checked.EngineAgreementCheckedInputs != 256 || checked.TaskDigest != result.TaskDigest || checked.TaskID != result.TaskID || checked.CandidateID != p.StructuralHash() || checked.ExpandedSize != c.size || checked.SchemaVersion != "1.0.0" || checked.SemanticsID != ir.SemanticsID {
			return fmt.Errorf("incomplete or inconsistent checker response")
		}
		switch checked.Event {
		case verify.Verified:
			if checked.CheckedInputs != 256 || checked.Counterexample != nil {
				return fmt.Errorf("incomplete positive check")
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			result.Checks = append(result.Checks, Check{result.Stats.TestedCandidates, c.cost, c.key, p.Spec(), checked})
			if err := emit(verify.Verified, &result.Checks[len(result.Checks)-1]); err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			// No experiment-level SOLVED status is emitted before stage 5.
			s := p.Spec()
			result.Solution = &s
			return found
		case verify.Refuted:
			ce := checked.Counterexample
			if ce == nil || ce.X < 0 || ce.X > 15 || ce.Y < 0 || ce.Y > 15 || ce.Index != 16*ce.X+ce.Y || checked.CheckedInputs != ce.Index+1 || ce.Expected < 0 || ce.Expected > 15 || ce.Actual < 0 || ce.Actual > 15 || ce.Expected == ce.Actual || seen[ce.Index] {
				return fmt.Errorf("invalid or repeated counterexample")
			}
			result.Checks = append(result.Checks, Check{result.Stats.TestedCandidates, c.cost, c.key, p.Spec(), checked})
			result.Examples = append(result.Examples, verify.Example{X: ce.X, Y: ce.Y, Expected: ce.Expected})
			seen[ce.Index] = true
			result.Stats.Counterexamples++
			if err := emit(verify.Refuted, &result.Checks[len(result.Checks)-1]); err != nil {
				return err
			}
			return nil
		default:
			return fmt.Errorf("unexpected checker event %q", checked.Event)
		}
		})
	}
	switch {
	case errors.Is(err, found):
		result.Outcome = Found
		return result, nil
	case err == nil:
		result.Outcome = Complete
		return result, nil
	default:
		var stop *stopError
		switch {
		case errors.As(err, &stop):
			result.Outcome = Stopped
			result.Reason = stop.reason
			return result, nil
		case errors.Is(err, context.DeadlineExceeded):
			result.Outcome = Stopped
			result.Reason = "WALL_DEADLINE"
			return result, nil
		case errors.Is(err, context.Canceled):
			result.Outcome = Stopped
			result.Reason = "CANCELLED"
			return result, nil
		default:
			return result, err
		}
	}
}

// WriteLog records the reproducible CEGIS evidence. Full process/resource event
// logging is deliberately deferred to stage 5. Output errors are propagated.
func WriteLog(w io.Writer, r Result) error {
	e := json.NewEncoder(w)
	start := struct {
		Event      string           `json:"event"`
		TaskID     string           `json:"task_id"`
		TaskDigest string           `json:"task_digest"`
		Config     Config           `json:"config"`
		Examples   []verify.Example `json:"examples"`
	}{"SEARCH_STARTED", r.TaskID, r.TaskDigest, r.Config, r.InitialExamples}
	if err := e.Encode(start); err != nil {
		return err
	}
	for _, c := range r.Checks {
		if err := e.Encode(struct {
			Event string `json:"event"`
			Check Check  `json:"check"`
		}{c.Verification.Event, c}); err != nil {
			return err
		}
	}
	return e.Encode(struct {
		Event   string `json:"event"`
		Outcome string `json:"outcome"`
		Reason  string `json:"reason,omitempty"`
		Stats   Stats  `json:"stats"`
		Digest  string `json:"candidate_order_digest"`
	}{"SEARCH_FINISHED", r.Outcome, r.Reason, r.Stats, r.CandidateOrderDigest})
}
