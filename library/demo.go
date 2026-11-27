package library

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/banditmoscow1337/autoCode/ir"
)

type DemoResult struct {
	SchemaVersion       string      `json:"schema_version"`
	SourceKind          string      `json:"source_kind"`
	Candidates          int         `json:"candidates"`
	ExtractedBlock      string      `json:"extracted_block"`
	DistinctTaskSupport int         `json:"distinct_task_support"`
	Application         Application `json:"application"`
}

func controlPrograms() ([]solution, *ir.Program, error) {
	graphs := []ir.GraphSpec{
		{Nodes: []ir.NodeSpec{ir.InputNode("x"), ir.InputNode("y"), ir.Operation(ir.Ult, 0, 1), ir.Operation(ir.Ite, 2, 1, 0)}, Root: 3},
		{Nodes: []ir.NodeSpec{ir.InputNode("y"), ir.InputNode("x"), ir.Operation(ir.Ult, 0, 1), ir.Operation(ir.Ite, 2, 1, 0), ir.Word(1), ir.Operation(ir.Add, 3, 4)}, Root: 5},
	}
	sources := []solution{}
	for i, g := range graphs {
		p, err := ir.New(ir.Spec(g))
		if err != nil {
			return nil, nil, err
		}
		sources = append(sources, solution{fmt.Sprintf("control_%d", i), i, p})
	}
	// Neither training example has these argument expressions or this context.
	target, err := ir.New(ir.Spec(ir.GraphSpec{Nodes: []ir.NodeSpec{
		ir.InputNode("x"), ir.InputNode("y"), ir.Operation(ir.Not, 0), ir.Operation(ir.Shl1, 1), ir.Operation(ir.Ult, 2, 3), ir.Operation(ir.Ite, 4, 3, 2), ir.Word(5), ir.Operation(ir.Xor, 5, 6),
	}, Root: 7}))
	return sources, target, err
}

// Demo uses the same extractor and checker on an explicitly artificial corpus.
// It does not masquerade as an A training run or performance measurement.
func Demo(ctx context.Context, out string) (DemoResult, error) {
	sources, target, err := controlPrograms()
	if err != nil {
		return DemoResult{}, err
	}
	specs := []ir.ProgramSpec{}
	for _, s := range sources {
		specs = append(specs, s.program.Spec())
	}
	fixture := struct {
		Schema   string           `json:"schema_version"`
		Kind     string           `json:"source_kind"`
		Programs []ir.ProgramSpec `json:"programs"`
	}{Version, "engineering_control", specs}
	pool, err := extract(ctx, DefaultConfig(), sources, "engineering_control", digest(jsonBytes(fixture)), len(sources))
	if err != nil {
		return DemoResult{}, err
	}
	if err = checkCandidates(ctx, &pool); err != nil {
		return DemoResult{}, err
	}
	var selected *Candidate
	for i, c := range pool.Candidates {
		for _, o := range c.Origins {
			if o.TaskID == "control_0" && o.Root == sources[0].program.Expanded().Root() && c.ExpandedOperations == 2 {
				selected = &pool.Candidates[i]
			}
		}
	}
	if selected == nil || selected.TaskSupport != 2 {
		return DemoResult{}, fmt.Errorf("failed to discover repeated maximum")
	}
	compressed, applied, err := Apply(ctx, target, selected.Definition)
	if err != nil {
		return DemoResult{}, err
	}
	result := DemoResult{Version, "engineering_control", len(pool.Candidates), selected.Definition.ID, selected.TaskSupport, applied}
	if err = os.Mkdir(out, 0755); err != nil {
		return result, err
	}
	for _, f := range []struct {
		name string
		v    any
	}{{"corpus.json", fixture}, {"pool.json", pool}, {"target.json", target.Spec()}, {"compact.json", compressed.Spec()}, {"expanded.json", compressed.ExpandedSpec()}, {"summary.json", result}} {
		if _, err = writeJSON(filepath.Join(out, f.name), f.v); err != nil {
			return result, err
		}
	}
	return result, nil
}
