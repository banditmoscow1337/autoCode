// Package conformance gates candidate checking on agreement of the two engines.
// It owns no primitive evaluation function and no result cache.
package conformance

import (
	"context"
	"fmt"

	"github.com/banditmoscow1337/autoCode/eval"
	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/tasks"
	"github.com/banditmoscow1337/autoCode/verify"
)

type Engine interface{ Run(x, y int) (int, error) }
type Agreement struct {
	CheckedInputs int `json:"checked_input_count"`
}
type Disagreement struct{ X, Y, Fast, Reference int }

func (d *Disagreement) Error() string {
	return fmt.Sprintf("EVALUATOR_DISAGREEMENT at (%d,%d): fast=%d reference=%d", d.X, d.Y, d.Fast, d.Reference)
}

func Compare(ctx context.Context, fast, reference Engine) (Agreement, error) {
	if ctx == nil || fast == nil || reference == nil {
		return Agreement{}, fmt.Errorf("comparison requires context and two engines")
	}
	a := Agreement{}
	for x := 0; x < 16; x++ {
		for y := 0; y < 16; y++ {
			if err := ctx.Err(); err != nil {
				return Agreement{}, err
			}
			f, err := fast.Run(x, y)
			if err != nil {
				return Agreement{}, fmt.Errorf("fast engine: %w", err)
			}
			r, err := reference.Run(x, y)
			if err != nil {
				return Agreement{}, fmt.Errorf("reference engine: %w", err)
			}
			if err := ctx.Err(); err != nil {
				return Agreement{}, err
			}
			if f < 0 || f > 15 || r < 0 || r > 15 {
				return Agreement{}, fmt.Errorf("engine output outside BV4 at (%d,%d): %d, %d", x, y, f, r)
			}
			if f != r {
				return Agreement{}, &Disagreement{x, y, f, r}
			}
			a.CheckedInputs++
		}
	}
	return a, nil
}
func Audit(ctx context.Context, p *ir.Program) (Agreement, error) {
	f, err := eval.Compile(p)
	if err != nil {
		return Agreement{}, err
	}
	r, err := verify.Compile(p)
	if err != nil {
		return Agreement{}, err
	}
	return Compare(ctx, f, r)
}

type CheckedResult struct {
	EngineAgreementCheckedInputs int `json:"engine_agreement_checked_inputs"`
	verify.Result
}

// Check stops before specification checking if engines disagree or an audit is
// incomplete. Its extra work must be charged when measuring this entry point.
func Check(ctx context.Context, p *ir.Program, task *tasks.Task) (CheckedResult, error) {
	if err := task.Validate(); err != nil {
		return CheckedResult{}, &verify.Failure{Reason: verify.InvalidTask, Cause: err}
	}
	f, err := eval.Compile(p)
	if err != nil {
		return CheckedResult{}, &verify.Failure{Reason: verify.InvalidCandidate, Cause: err}
	}
	r, err := verify.Compile(p)
	if err != nil {
		return CheckedResult{}, &verify.Failure{Reason: verify.InvalidCandidate, Cause: err}
	}
	// A frozen macro library must also agree when calls are interpreted
	// directly, independently of the common IR expansion used above.
	if len(p.Spec().Blocks) > 0 {
		direct, err := verify.CompileCompact(p)
		if err != nil {
			return CheckedResult{}, err
		}
		if _, err = Compare(ctx, f, direct); err != nil {
			return CheckedResult{}, err
		}
	}
	return checkWithEngines(ctx, p, task, f, r)
}
func checkWithEngines(ctx context.Context, p *ir.Program, task *tasks.Task, f, r Engine) (CheckedResult, error) {
	agreement, err := Compare(ctx, f, r)
	if err != nil {
		return CheckedResult{}, err
	}
	result, err := verify.CheckProgram(ctx, p, task)
	if err != nil {
		return CheckedResult{}, err
	}
	return CheckedResult{agreement.CheckedInputs, result}, nil
}
