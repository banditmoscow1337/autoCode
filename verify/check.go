package verify

import (
	"context"
	"fmt"

	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/tasks"
)

const (
	Verified             = "CANDIDATE_VERIFIED"
	Refuted              = "CANDIDATE_REFUTED"
	InvalidCandidate     = "INVALID_CANDIDATE"
	InvalidTask          = "INVALID_TASK"
	Inconclusive         = "VERIFIER_INCONCLUSIVE"
	InvalidConfiguration = "INVALID_RUN_CONFIGURATION"
	InternalError        = "INTERNAL_ERROR"
)

type Failure struct {
	Reason string
	Cause  error
}

func (f *Failure) Error() string             { return fmt.Sprintf("%s: %v", f.Reason, f.Cause) }
func (f *Failure) Unwrap() error             { return f.Cause }
func failure(reason string, err error) error { return &Failure{reason, err} }

type Counterexample struct {
	X        int `json:"x"`
	Y        int `json:"y"`
	Index    int `json:"table_index"`
	Expected int `json:"expected"`
	Actual   int `json:"actual"`
}
type Result struct {
	SchemaVersion  string          `json:"schema_version"`
	SemanticsID    string          `json:"semantics_id"`
	Event          string          `json:"event"`
	TaskID         string          `json:"task_id"`
	TaskDigest     string          `json:"task_digest"`
	CandidateID    string          `json:"candidate_id"`
	ExpandedSize   int             `json:"expanded_size"`
	CheckedInputs  int             `json:"checked_input_count"`
	Counterexample *Counterexample `json:"counterexample,omitempty"`
}

// Check validates all declared candidate nodes before evaluating any input.
func Check(ctx context.Context, candidate ir.ProgramSpec, task *tasks.Task) (Result, error) {
	p, err := ir.New(candidate)
	if err != nil {
		return Result{}, failure(InvalidCandidate, err)
	}
	return CheckProgram(ctx, p, task)
}
func CheckJSON(ctx context.Context, candidate []byte, task *tasks.Task) (Result, error) {
	p, err := ir.Decode(candidate)
	if err != nil {
		return Result{}, failure(InvalidCandidate, err)
	}
	return CheckProgram(ctx, p, task)
}

// CheckProgram accepts only immutable, fully validated ir Programs. The complete
// raw form was checked by ir.New/Decode before unreachable nodes were removed.
// It reports a candidate event, never SOLVED (run/resource acceptance is stage 5).
func CheckProgram(ctx context.Context, p *ir.Program, task *tasks.Task) (Result, error) {
	if ctx == nil {
		return Result{}, failure(InvalidConfiguration, fmt.Errorf("nil context"))
	}
	if err := task.Validate(); err != nil {
		return Result{}, failure(InvalidTask, err)
	}
	interpreter, err := Compile(p)
	if err != nil {
		return Result{}, failure(InvalidCandidate, err)
	}
	outputs, err := task.Outputs()
	if err != nil {
		return Result{}, failure(InvalidTask, err)
	}
	digest, err := task.Digest()
	if err != nil {
		return Result{}, failure(InvalidTask, err)
	}
	result := Result{SchemaVersion: "1.0.0", SemanticsID: ir.SemanticsID, TaskID: task.ID(), TaskDigest: digest, CandidateID: p.StructuralHash(), ExpandedSize: p.ExpandedSize()}
	for x := 0; x < 16; x++ {
		for y := 0; y < 16; y++ {
			if err := ctx.Err(); err != nil {
				return Result{}, failure(Inconclusive, err)
			}
			actual, err := interpreter.Run(x, y)
			if err != nil {
				return Result{}, failure(InternalError, err)
			}
			if err := ctx.Err(); err != nil {
				return Result{}, failure(Inconclusive, err)
			}
			index := 16*x + y
			result.CheckedInputs++
			if expected := int(outputs[index]); actual != expected {
				result.Event = Refuted
				result.Counterexample = &Counterexample{x, y, index, expected, actual}
				return result, nil
			}
		}
	}
	result.Event = Verified
	return result, nil
}
