package dataset

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/banditmoscow1337/autoCode/conformance"
	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/tasks"
	"github.com/banditmoscow1337/autoCode/verify"
)

func smallConfig(phase string) Config {
	c := DefaultConfig(phase)
	c.DatasetID = "stage6-unit-" + phase
	c.Seeds = []uint64{17}
	for i := range c.Profiles {
		c.Profiles[i].Count = 2
	}
	return c
}
func generate(t *testing.T, c Config, pilots ...*Bundle) *Bundle {
	t.Helper()
	b, err := Generate(context.Background(), c, pilots...)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func clone(b *Bundle) *Bundle {
	data, _ := json.Marshal(b)
	var c Bundle
	if err := json.Unmarshal(data, &c); err != nil {
		panic(err)
	}
	return &c
}
func program(t *testing.T, nodes ...ir.NodeSpec) *ir.Program {
	t.Helper()
	p, err := ir.New(ir.Spec(ir.GraphSpec{Nodes: nodes, Root: len(nodes) - 1}))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestFamiliesAbstractWholeTemplates(t *testing.T) {
	a := program(t, ir.InputNode("x"), ir.Word(3), ir.Operation(ir.Add, 0, 1), ir.Operation(ir.Not, 2))
	b := program(t, ir.Word(9), ir.InputNode("y"), ir.Operation(ir.Add, 0, 1), ir.Operation(ir.Not, 2))
	c := program(t, ir.InputNode("x"), ir.Word(3), ir.Operation(ir.Add, 0, 1))
	d := program(t, ir.InputNode("x"), ir.Word(3), ir.Operation(ir.Sub, 0, 1), ir.Operation(ir.Not, 2))
	fa, _ := FamilyID(a)
	fb, _ := FamilyID(b)
	fc, _ := FamilyID(c)
	fd, _ := FamilyID(d)
	if fa != fb {
		t.Fatal("leaf substitutions split a full family")
	}
	if fa == fc || fa == fd {
		t.Fatal("common proper subgraph or different opcode incorrectly equated")
	}
	// Commutative branches and input aliases are ignored, but noncommutative
	// branch order and the entire surrounding context remain significant.
	e := program(t, ir.InputNode("x"), ir.Operation(ir.Not, 0), ir.Operation(ir.Shl1, 0), ir.Operation(ir.Add, 1, 2))
	f := program(t, ir.InputNode("y"), ir.Operation(ir.Not, 0), ir.Operation(ir.Shl1, 0), ir.Operation(ir.Add, 2, 1))
	fe, _ := FamilyID(e)
	ff, _ := FamilyID(f)
	if fe != ff {
		t.Fatal("commutative child order changed family")
	}
	es, fs := e.Spec(), f.Spec()
	es.Graph.Nodes[es.Graph.Root].Op = ir.Sub
	fs.Graph.Nodes[fs.Graph.Root].Op = ir.Sub
	e, _ = ir.New(es)
	f, _ = ir.New(fs)
	fe, _ = FamilyID(e)
	ff, _ = FamilyID(f)
	if fe == ff {
		t.Fatal("noncommutative order erased")
	}
	if _, err := FamilyID(nil); err == nil {
		t.Fatal("nil program accepted")
	}
}

func TestGroupingUsesTransitiveClosureAndExcludedBridges(t *testing.T) {
	ids := []Identity{{"f1", "p1"}, {"f1", "p2"}, {"f2", "p2"}, {"f3", "p3"}}
	groups := groupIdentities(ids, nil)
	if len(groups) != 2 {
		t.Fatalf("expected two components, got %+v", groups)
	}
	found := false
	for _, g := range groups {
		if len(g.members) == 3 {
			found = true
		}
		if g.blocked {
			t.Fatal("unexpected blocked group")
		}
	}
	if !found {
		t.Fatal("function/family bridge not closed transitively")
	}
	groups = groupIdentities(ids, []Identity{{"f2", "pilot-family"}})
	for _, g := range groups {
		if g.blocked != (len(g.members) == 3) {
			t.Fatal("pilot overlap did not block complete component")
		}
	}
}

func TestGenerateDeterministicTypedBoundedAndFullyVerified(t *testing.T) {
	c := smallConfig("pilot")
	a := generate(t, c)
	b := generate(t, c)
	if !equalJSON(a, b) {
		t.Fatal("generation is not reproducible")
	}
	if len(a.Records) != 8 {
		t.Fatal("quotas", len(a.Records))
	}
	functions, families, groups := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, r := range a.Records {
		p, err := ir.New(r.Reference)
		if err != nil {
			t.Fatal(err)
		}
		if p.ExpandedSize() != r.Origin.TargetOperations || p.ExpandedSize() > 12 {
			t.Fatal("incorrect expanded size")
		}
		task, err := tasks.FromSpec(r.Task)
		if err != nil {
			t.Fatal(err)
		}
		check, err := conformance.Check(context.Background(), p, task)
		if err != nil || check.Event != verify.Verified || check.CheckedInputs != 256 || check.EngineAgreementCheckedInputs != 256 {
			t.Fatal("independent check", check, err)
		}
		if functions[r.Identity.Function] || families[r.Identity.Family] || groups[r.GroupID] {
			t.Fatal("duplicate independent unit")
		}
		functions[r.Identity.Function] = true
		families[r.Identity.Family] = true
		groups[r.GroupID] = true
		if r.Origin.Split == "shift" && depth(p) > 6 {
			t.Fatal("shift depth not enforced")
		}
	}
	result, err := Audit(context.Background(), a)
	if err != nil || result.Status != "PASS" || result.CheckedTaskInputs != 2048 {
		t.Fatal(result, err)
	}
}

func TestPilotMainSeparationUsesAllPilotProposals(t *testing.T) {
	ctx := context.Background()
	pilot := generate(t, smallConfig("pilot"))
	c := smallConfig("main")
	if _, err := Generate(ctx, c); err == nil {
		t.Fatal("main accepted without pilot exclusion")
	}
	main := generate(t, c, pilot)
	if _, err := Audit(ctx, main); err == nil {
		t.Fatal("main audit accepted missing pilot archive")
	}
	if _, err := Audit(ctx, main, pilot); err != nil {
		t.Fatal(err)
	}
	if len(pilot.Seen) <= len(pilot.Records) {
		t.Fatal("discarded pilot proposals absent from ledger")
	}
	functions, families := map[string]bool{}, map[string]bool{}
	for _, p := range pilot.Seen {
		functions[p.Function] = true
		families[p.Family] = true
	}
	for _, r := range main.Records {
		if functions[r.Identity.Function] || families[r.Identity.Family] {
			t.Fatal("pilot/main leakage")
		}
	}
	p, po, err := generateGraph(pilot.Config, pilot.Config.Profiles[0], 17, 0)
	if err != nil {
		t.Fatal(err)
	}
	m, mo, err := generateGraph(c, c.Profiles[0], 17, 0)
	if err != nil {
		t.Fatal(err)
	}
	if po.Namespace == mo.Namespace || p.StructuralHash() == m.StructuralHash() {
		t.Fatal("same numeric seed reused same data stream")
	}
	changed := clone(pilot)
	changed.PoolStats[0].Constant++
	if _, err := Audit(ctx, main, changed); err == nil {
		t.Fatal("changed exclusion archive accepted")
	}
	otherConfig := smallConfig("pilot")
	otherConfig.DatasetID = "another-pilot-version"
	other := generate(t, otherConfig)
	if _, err := Audit(ctx, main, pilot, other); err == nil {
		t.Fatal("main audit ignored a supplied but undeclared pilot version")
	}
	a := generate(t, c, pilot, other)
	b := generate(t, c, other, pilot)
	if !equalJSON(a, b) {
		t.Fatal("pilot argument order changed generation")
	}
}

func TestAuditRejectsForgedDataAndMetadata(t *testing.T) {
	b := generate(t, smallConfig("pilot"))
	cases := map[string]func(*Bundle){
		"table": func(b *Bundle) { b.Records[0].Task.ExpectedOutputs[255] ^= 1 },
		"reference": func(b *Bundle) {
			b.Records[0].Reference.Graph = ir.GraphSpec{Nodes: []ir.NodeSpec{ir.InputNode("x")}, Root: 0}
		},
		"fingerprint":   func(b *Bundle) { b.Records[0].Identity.Function = strings.Repeat("0", 64) },
		"family":        func(b *Bundle) { b.Records[0].Identity.Family = strings.Repeat("1", 64) },
		"group":         func(b *Bundle) { b.Records[0].GroupID = "invented" },
		"origin":        func(b *Bundle) { b.Records[0].Origin.Candidate++ },
		"config_digest": func(b *Bundle) { b.ConfigDigest = "invented" },
		"quota":         func(b *Bundle) { b.Records = b.Records[1:] },
		"pool_ledger":   func(b *Bundle) { b.Seen = b.Seen[1:] },
		"stats":         func(b *Bundle) { b.PoolStats[0].Trivial++ },
		"renamed_function_leak": func(b *Bundle) {
			// Copy a train function into a tune task while preserving the latter's
			// ID. Even mutually consistent forged fingerprints do not suffice.
			r := b.Records[2]
			b.Records[2] = b.Records[0]
			b.Records[2].Task.TaskID = r.Task.TaskID
			b.Records[2].Origin = r.Origin
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			bad := clone(b)
			mutate(bad)
			if _, err := Audit(context.Background(), bad); err == nil {
				t.Fatal("forgery accepted")
			}
		})
	}
}

func TestFilteringCountsDegenerateReferencesAndFailsClosed(t *testing.T) {
	c := smallConfig("pilot")
	c.ConstantPercent = 100
	c.ReusePercent = 0
	if _, err := Generate(context.Background(), c); err == nil || !strings.Contains(err.Error(), "INSUFFICIENT_GROUPS") {
		t.Fatal("constant-only corpus did not fail closed", err)
	}
	trivial, err := trivialFunctions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// Three operations syntactically, but the output is always zero.
	p := program(t, ir.InputNode("x"), ir.Operation(ir.Not, 0), ir.Operation(ir.Xor, 1, 1), ir.Operation(ir.Shl1, 2))
	task, err := referenceTask(context.Background(), p, "degenerate")
	if err != nil {
		t.Fatal(err)
	}
	fp, _ := task.FunctionFingerprint()
	if !trivial[fp] || p.ExpandedSize() != 3 {
		t.Fatal("long constant not detected")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Generate(ctx, smallConfig("pilot")); err != context.Canceled {
		t.Fatal("cancellation lost", err)
	}
}

func TestStrictConfigAndProtocolProfiles(t *testing.T) {
	for _, phase := range []string{"pilot", "main"} {
		want := DefaultConfig(phase)
		data, err := os.ReadFile("../../configs/stage6_" + phase + ".json")
		if err != nil {
			t.Fatal(err)
		}
		actual, err := DecodeConfig(data)
		if err != nil || !equalJSON(want, actual) {
			t.Fatal("shipped/default configs differ", err)
		}
	}
	base, _ := json.Marshal(smallConfig("pilot"))
	for _, bad := range []string{"null", string(base) + " {}", strings.Replace(string(base), `"phase":"pilot"`, `"phase":"pilot","phase":"main"`, 1), strings.Replace(string(base), `"reuse_percent":20`, `"reuse_percent":null`, 1)} {
		if _, err := DecodeConfig([]byte(bad)); err == nil {
			t.Fatal("malformed config accepted")
		}
	}
	for _, mutate := range []func(*Config){
		func(c *Config) { c.Seeds = []uint64{17, 17} }, func(c *Config) { c.DatasetID = "../escape" },
		func(c *Config) { c.Profiles[0].MaxOperations = 13 }, func(c *Config) { c.Profiles[0].Weights[0].Weight = 0 },
		func(c *Config) { c.Profiles[3].MaxDepth = c.Profiles[2].MaxDepth }, func(c *Config) { c.Profiles[3].Weights = c.Profiles[2].Weights },
		func(c *Config) { c.PoolMultiplier = 0 }, func(c *Config) { c.ConstantPercent = 101 },
	} {
		c := smallConfig("pilot")
		mutate(&c)
		if c.Validate() == nil {
			t.Fatal("bad config accepted")
		}
	}
}

func TestExportKeepsReferencesPrivateAndDetectsTampering(t *testing.T) {
	b := generate(t, smallConfig("pilot"))
	dir := filepath.Join(t.TempDir(), "corpus")
	if err := Write(dir, b); err != nil {
		t.Fatal(err)
	}
	if err := Write(dir, b); err == nil {
		t.Fatal("existing corpus overwritten")
	}
	read, err := Read(dir)
	if err != nil || !equalJSON(b, read) {
		t.Fatal("roundtrip", err)
	}
	path, _ := taskPath(b.Config, b.Records[0])
	data, err := os.ReadFile(filepath.Join(dir, path))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "reference") || strings.Contains(string(data), "nodes") {
		t.Fatal("reference leaked into public task")
	}
	if _, err := tasks.Decode(data); err != nil {
		t.Fatal(err)
	}
	private, err := os.ReadFile(filepath.Join(dir, "private", "bundle.json.gz"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tasks.Decode(private); err == nil {
		t.Fatal("solver accepts private corpus")
	}
	badTask := b.Records[0].Task
	badTask.ExpectedOutputs = append([]int(nil), badTask.ExpectedOutputs...)
	badTask.ExpectedOutputs[0] ^= 1
	if err := writeJSON(filepath.Join(dir, path), badTask, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(dir); err == nil {
		t.Fatal("changed public task accepted")
	}
	if err := os.WriteFile(filepath.Join(dir, path), data, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tasks", "extra.json"), data, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(dir); err == nil {
		t.Fatal("unmanifested task accepted")
	}
	bad := clone(b)
	bad.Records[0].Origin.Split = "../../escape"
	if err := Write(filepath.Join(t.TempDir(), "bad"), bad); err == nil {
		t.Fatal("path traversal accepted")
	}
}
