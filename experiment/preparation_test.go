//go:build (linux && amd64) || darwin

package experiment

import (
	"bytes"
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/search"
)

func TestMeasuredBAndPreparation(t *testing.T) {
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	a, _ := helperRun(t, config(), "cegis_demo", "real")
	cfg := config()
	cfg.Variant = "B"
	cfg.Search.Variant = "B"
	cfg.Search.OperationWeights = map[ir.Op]int{}
	for i, op := range search.PrimitiveOrder() {
		cfg.Search.OperationWeights[op] = 1 + i%3
	}
	cfg.Preparation = &Preparation{Scope: "once_per_variant_per_corpus", CorpusDigest: strings.Repeat("1", 64), ModelDigest: strings.Repeat("2", 64), WeightTableDigest: cfg.Search.WeightTableDigest(), TrainingCPUNS: 1234, WeightFittingCPUNS: 56}
	b, _ := helperRun(t, cfg, "add", "real")
	if b.Terminal.Status != Solved || !bytes.Equal(b.Manifest.Weights, cfg.Search.WeightTableJSON()) || b.Manifest.WeightTableDigest != cfg.Search.WeightTableDigest() || b.Manifest.GrammarFingerprint != a.Manifest.GrammarFingerprint || b.Manifest.LibraryManifestDigest != a.Manifest.LibraryManifestDigest {
		t.Fatal("A/B manifest or grammar mismatch")
	}
	if b.Resources.Costs["training"] != 0 || b.Resources.Costs.Total() != b.Resources.TotalCPUNS || !reflect.DeepEqual(b.Manifest.Config.Preparation, cfg.Preparation) || a.Manifest.Config.Preparation != nil {
		t.Fatal("preparation charged per task or to A")
	}
	copy := cfg.Clone()
	copy.Search.OperationWeights[ir.Add] = 19
	copy.Preparation.TrainingCPUNS = 19
	if cfg.Search.OperationWeights[ir.Add] == 19 || cfg.Preparation.TrainingCPUNS == 19 {
		t.Fatal("mutable configuration alias")
	}
	for _, mutate := range []func(*Config){
		func(c *Config) { c.Variant = "A" },
		func(c *Config) { c.Search.Variant = "A"; c.Search.OperationWeights = nil },
		func(c *Config) { c.Purpose = "training" },
		func(c *Config) { c.Preparation = nil },
		func(c *Config) { c.Preparation.WeightTableDigest = strings.Repeat("0", 64) },
		func(c *Config) { c.Preparation.TrainingCPUNS = -1 },
	} {
		bad := cfg.Clone()
		mutate(&bad)
		if bad.Validate() == nil {
			t.Fatal("accepted invalid configuration")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var journal bytes.Buffer
	_ = Run(ctx, Options{Config: cfg, TaskJSON: taskBytes(t, "add")}, &journal)
}
