package library

import (
	"context"
	"reflect"
	"testing"

	"github.com/banditmoscow1337/autoCode/conformance"
	"github.com/banditmoscow1337/autoCode/ir"
)

func TestCompressionPreservesSharedInteriorAndChargesCalls(t *testing.T) {
	d := ir.BlockSpec{ID: "maximum", Version: "1", Parameters: []string{"a", "b"}, OutputType: ir.BV4, Body: ir.GraphSpec{Nodes: []ir.NodeSpec{ir.Parameter("a"), ir.Parameter("b"), ir.Operation(ir.Ult, 0, 1), ir.Operation(ir.Ite, 2, 1, 0)}, Root: 3}}
	p, err := ir.New(ir.Spec(ir.GraphSpec{Nodes: []ir.NodeSpec{ir.InputNode("x"), ir.InputNode("y"), ir.Operation(ir.Ult, 0, 1), ir.Operation(ir.Ite, 2, 1, 0), ir.Word(3), ir.Word(5), ir.Operation(ir.Ite, 2, 4, 5), ir.Operation(ir.Xor, 3, 6)}, Root: 7}))
	if err != nil {
		t.Fatal(err)
	}
	compact, err := Compress(context.Background(), p, []ir.BlockSpec{d})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(p.ExpandedSpec(), compact.ExpandedSpec()) {
		t.Fatal("shared interior lost")
	}
	calls, comparisons := 0, 0
	for _, n := range compact.Compact().Spec().Nodes {
		if n.Op == ir.Call {
			calls++
		}
		if n.Op == ir.Ult {
			comparisons++
		}
	}
	if calls != 1 || comparisons != 1 {
		t.Fatal("expected call plus independently retained comparison")
	}
	if DescriptionLength(compact.Compact().Spec()) >= DescriptionLength(p.Compact().Spec()) {
		t.Fatal("no compression")
	}
	if DefinitionLength(d) != 14 {
		t.Fatal("definition must include body, parameters, name and type")
	}
	if _, err = conformance.Audit(context.Background(), compact); err != nil {
		t.Fatal(err)
	}
	again, err := Compress(context.Background(), compact, []ir.BlockSpec{d})
	if err != nil || !reflect.DeepEqual(again.Spec(), compact.Spec()) {
		t.Fatal("compression not stable", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = Compress(ctx, p, []ir.BlockSpec{d}); err == nil {
		t.Fatal("ignored cancellation")
	}
}
