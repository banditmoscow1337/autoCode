// bv4tool evaluates BV4 graphs and verifies candidates against complete tables.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/banditmoscow1337/autoCode/experiment"
	"io"
	"os"
	"strconv"

	"github.com/banditmoscow1337/autoCode/conformance"
	"github.com/banditmoscow1337/autoCode/eval"
	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/tasks"
	"github.com/banditmoscow1337/autoCode/verify"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "_worker" {
		if err := experiment.Worker(os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		return
	}
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, out, errOut io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "select", "audit-selection":
			return runSelection(args[0], args[1:], out, errOut)
		case "mine", "audit-library", "apply-block", "block-demo":
			return runLibrary(args[0], args[1:], out, errOut)
		}
	}
	if len(args) > 0 && args[0] == "train" {
		return runTraining(args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "audit-training" {
		return runTrainingAudit(args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "generate" {
		return runGenerate(args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "audit-dataset" {
		return runDatasetAudit(args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "run" {
		return runMeasured(args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "solve" {
		return runSolve(args[1:], out, errOut)
	}
	usage := func() int {
		fmt.Fprintln(errOut, "usage: bv4tool eval|reference GRAPH.json X Y\n       bv4tool audit GRAPH.json\n       bv4tool verify GRAPH.json TASK.json\n       bv4tool solve [flags] TASK.json\n       bv4tool generate -config CONFIG.json -out NEW_DIR [-exclude PILOT_DIR ...]\n       bv4tool audit-dataset DATASET_DIR [PILOT_DIR ...]\n       bv4tool train -config CONFIG.json -dataset DATASET_DIR -out NEW_DIR\n       bv4tool audit-training CORPUS_DIR\n       bv4tool mine -config CONFIG.json -corpus CORPUS_DIR -out NEW_DIR\n       bv4tool audit-library -corpus CORPUS_DIR POOL_DIR\n       bv4tool apply-block -pool POOL.json -block ID -out NEW_DIR GRAPH.json\n       bv4tool block-demo -out NEW_DIR\n       bv4tool select -config CONFIG -corpus CORPUS -pool POOL [-dataset DATASET] -out NEW_DIR\n       bv4tool audit-selection -corpus CORPUS -pool POOL [-dataset DATASET] SELECTION_DIR")
		return 2
	}
	if len(args) == 0 {
		return usage()
	}
	want := map[string]int{"eval": 4, "reference": 4, "audit": 2, "verify": 3}
	if want[args[0]] == 0 || len(args) != want[args[0]] {
		return usage()
	}
	data, err := os.ReadFile(args[1])
	if err != nil {
		return reportError(errOut, err)
	}
	p, err := ir.Decode(data)
	if err != nil {
		return reportError(errOut, &verify.Failure{Reason: verify.InvalidCandidate, Cause: err})
	}
	if err = p.CheckSize(); err != nil {
		return reportError(errOut, &verify.Failure{Reason: verify.InvalidCandidate, Cause: err})
	}
	write := func(value any) int {
		e := json.NewEncoder(out)
		e.SetIndent("", "  ")
		if err := e.Encode(value); err != nil {
			return reportError(errOut, err)
		}
		return 0
	}
	ctx := context.Background()
	switch args[0] {
	case "eval", "reference":
		x, err := strconv.Atoi(args[2])
		if err != nil {
			return reportError(errOut, fmt.Errorf("x must be an integer: %w", err))
		}
		y, err := strconv.Atoi(args[3])
		if err != nil {
			return reportError(errOut, fmt.Errorf("y must be an integer: %w", err))
		}
		var engine conformance.Engine
		if args[0] == "eval" {
			engine, err = eval.Compile(p)
		} else {
			engine, err = verify.Compile(p)
		}
		if err != nil {
			return reportError(errOut, err)
		}
		value, err := engine.Run(x, y)
		if err != nil {
			return reportError(errOut, err)
		}
		return write(struct {
			Schema  string `json:"schema_version"`
			Backend string `json:"backend"`
			X       int    `json:"x"`
			Y       int    `json:"y"`
			Output  int    `json:"output"`
		}{"1.0.0", args[0], x, y, value})
	case "audit":
		result, err := conformance.Audit(ctx, p)
		if err != nil {
			return reportError(errOut, err)
		}
		return write(struct {
			Schema    string                `json:"schema_version"`
			Semantics string                `json:"semantics_id"`
			Agreement conformance.Agreement `json:"engine_agreement"`
		}{"1.0.0", ir.SemanticsID, result})
	default:
		data, err = os.ReadFile(args[2])
		if err != nil {
			return reportError(errOut, err)
		}
		task, err := tasks.Decode(data)
		if err != nil {
			return reportError(errOut, &verify.Failure{Reason: verify.InvalidTask, Cause: err})
		}
		result, err := conformance.Check(ctx, p, task)
		if err != nil {
			return reportError(errOut, err)
		}
		if code := write(result); code != 0 {
			return code
		}
		if result.Event == verify.Refuted {
			return 1
		}
		return 0
	}
}

func reportError(out io.Writer, err error) int {
	reason := "INPUT_OR_EXECUTION_ERROR"
	var failure *verify.Failure
	var mismatch *conformance.Disagreement
	if errors.As(err, &failure) {
		reason = failure.Reason
	} else if errors.As(err, &mismatch) {
		reason = "EVALUATOR_DISAGREEMENT"
	}
	_ = json.NewEncoder(out).Encode(map[string]any{"error": map[string]string{"reason": reason, "detail": err.Error()}})
	return 2
}
