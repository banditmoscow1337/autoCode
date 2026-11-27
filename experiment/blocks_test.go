//go:build (linux && amd64) || darwin

package experiment

import (
	"strings"
	"testing"

	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/search"
)

func TestMeasuredMacroLibraryAndSelectionCosts(t *testing.T) {
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	cfg := config()
	cfg.Variant = "D"
	cfg.Purpose = "selection"
	cfg.Search.Variant = "D"
	cfg.Search.MaxOperations = 2
	cfg.Search.OperationWeights = map[ir.Op]int{}
	for _, op := range search.PrimitiveOrder() {
		cfg.Search.OperationWeights[op] = 1
	}
	cfg.Search.Blocks = []ir.BlockSpec{{ID: "maximum", Version: "1", Parameters: []string{"a", "b"}, OutputType: ir.BV4, Body: ir.GraphSpec{Nodes: []ir.NodeSpec{ir.Parameter("a"), ir.Parameter("b"), ir.Operation(ir.Ult, 0, 1), ir.Operation(ir.Ite, 2, 1, 0)}, Root: 3}}}
	cfg.Preparation = &Preparation{Scope: "once_per_variant_per_corpus", CorpusDigest: strings.Repeat("1", 64), ModelDigest: strings.Repeat("2", 64), PoolDigest: strings.Repeat("3", 64), LibraryDigest: digest(cfg.Search.LibraryJSON()), WeightTableDigest: cfg.Search.WeightTableDigest(), TrainingCPUNS: 10, WeightFittingCPUNS: 20, MiningCPUNS: 30, BlockChecksCPUNS: 40, SelectionCPUNS: 50}
	r, _ := helperRun(t, cfg, "max_u4", "real")
	if r.Terminal.Status != Solved || r.MacroCalls != 1 || r.ExpandedSize == nil || *r.ExpandedSize != 2 || r.Manifest.LibraryManifestDigest != cfg.Preparation.LibraryDigest {
		t.Fatalf("macro not accepted/accounted: %+v", r.Terminal)
	}
	if r.Resources.Costs["selection"] != r.Resources.TotalCPUNS || r.Resources.Costs["training"] != 0 {
		t.Fatal("selection trial cost was lost or preparation charged per task")
	}
	cfg.Preparation.LibraryDigest = strings.Repeat("0", 64)
	if cfg.Validate() == nil {
		t.Fatal("accepted mismatched frozen library")
	}
}
