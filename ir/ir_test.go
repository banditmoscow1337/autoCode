package ir

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func mustNew(t *testing.T, s ProgramSpec) *Program {
	t.Helper()
	p, err := New(s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}
func graph(nodes ...NodeSpec) GraphSpec { return GraphSpec{nodes, len(nodes) - 1} }
func addition() ProgramSpec             { return Spec(graph(InputNode("x"), InputNode("y"), Operation(Add, 0, 1))) }
func doubleBlock() BlockSpec {
	return BlockSpec{"double", "1", []string{"a"}, BV4, graph(Parameter("a"), Operation(Add, 0, 0))}
}
func maxBlock() BlockSpec {
	return BlockSpec{"max_u4", "1", []string{"a", "b"}, BV4, graph(Parameter("a"), Parameter("b"), Operation(Ult, 0, 1), Operation(Ite, 2, 1, 0))}
}
func lessBlock() BlockSpec {
	return BlockSpec{"less", "1", []string{"a", "b"}, Bool, graph(Parameter("a"), Parameter("b"), Operation(Ult, 0, 1))}
}
func ref(b BlockSpec) BlockRef { return BlockRef{b.ID, b.Version} }
func chain(n int, leaf NodeSpec) GraphSpec {
	g := graph(leaf)
	for i := 0; i < n; i++ {
		g.Nodes = append(g.Nodes, Operation(Shl1, i))
		g.Root = i + 1
	}
	return g
}
func requireCode(t *testing.T, err error, want Code) {
	t.Helper()
	var got *Error
	if !errors.As(err, &got) || got.Code != want {
		t.Fatalf("wanted %s; got %v", want, err)
	}
}

func TestInvalidPrograms(t *testing.T) {
	cases := []struct {
		name   string
		code   Code
		change func(*ProgramSpec)
	}{
		{"unknown opcode", OpcodeError, func(s *ProgramSpec) { s.Graph.Nodes[2].Op = "MUL" }},
		{"unknown input", FieldError, func(s *ProgramSpec) { s.Graph.Nodes[0].Input = "z" }},
		{"unknown type", TypeError, func(s *ProgramSpec) { s.Graph.Nodes[0].Type = "Int" }},
		{"wrong result type", TypeError, func(s *ProgramSpec) { s.Graph.Nodes[2].Type = Bool }},
		{"arity", ArityError, func(s *ProgramSpec) { s.Graph.Nodes[2].Args = []int{0} }},
		{"leaf with args", ArityError, func(s *ProgramSpec) { s.Graph.Nodes[1].Args = []int{0} }},
		{"negative ref", ReferenceError, func(s *ProgramSpec) { s.Graph.Nodes[2].Args[0] = -1 }},
		{"missing ref", ReferenceError, func(s *ProgramSpec) { s.Graph.Nodes[2].Args[0] = 99 }},
		{"self cycle", TopologyError, func(s *ProgramSpec) { s.Graph.Nodes[2].Args[0] = 2 }},
		{"forward ref", TopologyError, func(s *ProgramSpec) { s.Graph.Nodes[0] = Operation(Add, 1, 1) }},
		{"two node cycle", TopologyError, func(s *ProgramSpec) { s.Graph.Nodes[1] = Operation(Not, 2); s.Graph.Nodes[2] = Operation(Not, 1) }},
		{"unreachable cycle", TopologyError, func(s *ProgramSpec) { s.Graph.Root = 0; s.Graph.Nodes[2].Args[0] = 2 }},
		{"unreachable bad ref", ReferenceError, func(s *ProgramSpec) { s.Graph.Root = 0; s.Graph.Nodes[2].Args[0] = 99 }},
		{"bool root", TypeError, func(s *ProgramSpec) { s.Graph.Nodes[2] = Operation(Eq, 0, 1) }},
		{"word as condition", TypeError, func(s *ProgramSpec) { s.Graph.Nodes[2] = Operation(Ite, 0, 0, 1) }},
		{"NOT Bool", TypeError, func(s *ProgramSpec) {
			s.Graph.Nodes[2] = Operation(Eq, 0, 1)
			s.Graph.Nodes = append(s.Graph.Nodes, Operation(Not, 2))
			s.Graph.Root = 3
		}},
		{"Bool as ADD operand", TypeError, func(s *ProgramSpec) {
			s.Graph.Nodes[2] = Operation(Eq, 0, 1)
			s.Graph.Nodes = append(s.Graph.Nodes, Operation(Add, 2, 0))
			s.Graph.Root = 3
		}},
		{"EQ Bool", TypeError, func(s *ProgramSpec) {
			s.Graph.Nodes[2] = Operation(Eq, 0, 1)
			s.Graph.Nodes = append(s.Graph.Nodes, Operation(Eq, 2, 2))
		}},
		{"bad constant low", ConstantError, func(s *ProgramSpec) { s.Graph.Nodes[0] = Word(-1) }},
		{"bad constant high", ConstantError, func(s *ProgramSpec) { s.Graph.Nodes[0] = Word(16) }},
		{"missing constant", ConstantError, func(s *ProgramSpec) { s.Graph.Nodes[0] = NodeSpec{Op: Const, Type: BV4} }},
		{"parameter in program", FieldError, func(s *ProgramSpec) { s.Graph.Nodes[0] = Parameter("a") }},
		{"irrelevant value field", FieldError, func(s *ProgramSpec) { v := 0; s.Graph.Nodes[0].Value = &v }},
		{"empty graph", ReferenceError, func(s *ProgramSpec) { s.Graph = GraphSpec{} }},
		{"bad root low", ReferenceError, func(s *ProgramSpec) { s.Graph.Root = -1 }},
		{"bad root high", ReferenceError, func(s *ProgramSpec) { s.Graph.Root = 3 }},
		{"unknown schema", VersionError, func(s *ProgramSpec) { s.SchemaVersion = "2" }},
		{"unknown protocol", VersionError, func(s *ProgramSpec) { s.ProtocolID = "other" }},
		{"unknown protocol version", VersionError, func(s *ProgramSpec) { s.ProtocolVersion = "2.0.0" }},
		{"unknown semantics", VersionError, func(s *ProgramSpec) { s.SemanticsID = "other" }},
		{"unknown block", BlockError, func(s *ProgramSpec) { s.Graph.Nodes[2] = CallNode(BlockRef{"missing", "1"}, BV4, 0) }},
		{"missing block ref", BlockError, func(s *ProgramSpec) { s.Graph.Nodes[2] = NodeSpec{Op: Call, Type: BV4, Args: []int{0}} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { s := addition(); tc.change(&s); _, err := New(s); requireCode(t, err, tc.code) })
	}
}

func TestInvalidBlocks(t *testing.T) {
	cases := []struct {
		name   string
		code   Code
		change func(*ProgramSpec)
	}{
		{"bad id", BlockError, func(s *ProgramSpec) { s.Blocks[0].ID = "bad-ID" }},
		{"bad version", BlockError, func(s *ProgramSpec) { s.Blocks[0].Version = "v1" }},
		{"no parameters", BlockError, func(s *ProgramSpec) { s.Blocks[0].Parameters = nil }},
		{"three parameters", BlockError, func(s *ProgramSpec) { s.Blocks[0].Parameters = []string{"a", "b", "c"} }},
		{"duplicate parameter", BlockError, func(s *ProgramSpec) { s.Blocks[0].Parameters = []string{"a", "a"} }},
		{"invalid parameter name", BlockError, func(s *ProgramSpec) { s.Blocks[0].Parameters = []string{"A"} }},
		{"invalid output type", TypeError, func(s *ProgramSpec) { s.Blocks[0].OutputType = "Int" }},
		{"output type mismatch", TypeError, func(s *ProgramSpec) { s.Blocks[0].OutputType = Bool }},
		{"free input", FieldError, func(s *ProgramSpec) { s.Blocks[0].Body.Nodes[0] = InputNode("x") }},
		{"undeclared param", FieldError, func(s *ProgramSpec) { s.Blocks[0].Body.Nodes[0] = Parameter("b") }},
		{"unused parameter", UnusedParameterError, func(s *ProgramSpec) { s.Blocks[0].Parameters = []string{"a", "b"} }},
		{"unreachable parameter", UnusedParameterError, func(s *ProgramSpec) {
			s.Blocks[0].Parameters = []string{"a", "b"}
			s.Blocks[0].Body.Nodes = append(s.Blocks[0].Body.Nodes, Parameter("b"))
		}},
		{"identity body", EmptyBlockError, func(s *ProgramSpec) { s.Blocks[0].Body = graph(Parameter("a")) }},
		{"constant body", EmptyBlockError, func(s *ProgramSpec) { s.Blocks[0].Body = graph(Word(1)) }},
		{"unreachable operation", EmptyBlockError, func(s *ProgramSpec) { s.Blocks[0].Body.Root = 0 }},
		{"unknown dependency", BlockError, func(s *ProgramSpec) { s.Blocks[0].Body.Nodes[1] = CallNode(BlockRef{"missing", "1"}, BV4, 0) }},
		{"recursive", BlockCycleError, func(s *ProgramSpec) { s.Blocks[0].Body.Nodes[1] = CallNode(ref(s.Blocks[0]), BV4, 0) }},
		{"unreachable recursive", BlockCycleError, func(s *ProgramSpec) {
			s.Blocks[0].Body.Nodes = append(s.Blocks[0].Body.Nodes, CallNode(ref(s.Blocks[0]), BV4, 0))
		}},
		{"mutual recursion", BlockCycleError, func(s *ProgramSpec) {
			b := doubleBlock()
			b.ID = "other"
			b.Body.Nodes[1] = CallNode(ref(s.Blocks[0]), BV4, 0)
			s.Blocks[0].Body.Nodes[1] = CallNode(ref(b), BV4, 0)
			s.Blocks = append(s.Blocks, b)
		}},
		{"duplicate identity", BlockError, func(s *ProgramSpec) {
			b := doubleBlock()
			b.Body.Nodes[1] = Operation(Sub, 0, 0)
			s.Blocks = append(s.Blocks, b)
		}},
		{"unreachable bad node", TopologyError, func(s *ProgramSpec) { s.Blocks[0].Body.Nodes = append(s.Blocks[0].Body.Nodes, Operation(Not, 2)) }},
		{"call wrong arity", ArityError, func(s *ProgramSpec) { s.Graph = graph(InputNode("x"), CallNode(ref(s.Blocks[0]), BV4, 0, 0)) }},
		{"call wrong result", TypeError, func(s *ProgramSpec) { s.Graph = graph(InputNode("x"), CallNode(ref(s.Blocks[0]), Bool, 0)) }},
		{"call Bool parameter", TypeError, func(s *ProgramSpec) {
			s.Graph = graph(InputNode("x"), Operation(Eq, 0, 0), CallNode(ref(s.Blocks[0]), BV4, 1))
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := addition()
			s.Blocks = []BlockSpec{doubleBlock()}
			tc.change(&s)
			_, err := New(s)
			requireCode(t, err, tc.code)
		})
	}
}

func TestSizeAndSharing(t *testing.T) {
	for _, n := range []int{0, 1, 12, 13, 100} {
		p := mustNew(t, Spec(chain(n, InputNode("x"))))
		if p.ExpandedSize() != n {
			t.Fatalf("chain %d size %d", n, p.ExpandedSize())
		}
		if (p.CheckSize() == nil) != (n <= 12) {
			t.Fatalf("chain %d boundary", n)
		}
	}
	s := Spec(graph(InputNode("x"), InputNode("y"), Operation(Add, 0, 1), Operation(Add, 0, 1), Operation(Add, 2, 3)))
	p := mustNew(t, s)
	if p.ExpandedSize() != 2 || p.Compact().Len() != 4 {
		t.Fatal("duplicate subgraph not shared")
	}
	s.Graph.Nodes[3] = Operation(Add, 1, 0)
	if mustNew(t, s).ExpandedSize() != 3 {
		t.Fatal("argument order was lost")
	}
	s = Spec(graph(InputNode("x"), Operation(Eq, 0, 0), Word(1), Operation(Add, 0, 2), Operation(Ite, 1, 0, 3)))
	if mustNew(t, s).ExpandedSize() != 3 {
		t.Fatal("ITE branch was folded")
	}
	s = Spec(chain(13, InputNode("x")))
	s.Graph.Root = 0
	if mustNew(t, s).ExpandedSize() != 0 {
		t.Fatal("unreachable nodes counted")
	}
	ids, err := ReachableIDs(s)
	if err != nil || !reflect.DeepEqual(ids, []int{0}) {
		t.Fatalf("reachability: %v %v", ids, err)
	}
	s.Graph.Nodes[13].Args[0] = 13
	if _, err = ReachableIDs(s); err == nil {
		t.Fatal("reachability hid invalid node")
	}
	// No constant folding, even when evaluation would be trivial.
	if mustNew(t, Spec(graph(Word(1), Word(2), Operation(Add, 0, 1)))).ExpandedSize() != 1 {
		t.Fatal("constant folding")
	}
}

func TestMacroExpansion(t *testing.T) {
	d, m, l := doubleBlock(), maxBlock(), lessBlock()
	nested := BlockSpec{"twice_max", "1", []string{"a", "b"}, BV4, graph(Parameter("a"), Parameter("b"), CallNode(ref(m), BV4, 0, 1), CallNode(ref(d), BV4, 2))}
	s := Spec(graph(InputNode("x"), InputNode("y"), CallNode(ref(nested), BV4, 0, 1)), nested, d, m, l)
	p := mustNew(t, s)
	if p.ExpandedSize() != 3 {
		t.Fatalf("nested size: %d", p.ExpandedSize())
	}
	for _, n := range p.Expanded().nodes {
		if n.op == Call || n.op == Param {
			t.Fatal("unexpanded node")
		}
	}
	assertEquivalent(t, s, p)
	for x := 0; x < 16; x++ {
		for y := 0; y < 16; y++ {
			want := 2 * max(x, y) % 16
			if got := oracle(p.ExpandedSpec(), x, y); got != want {
				t.Fatalf("max (%d,%d): %v != %d", x, y, got, want)
			}
		}
	}
	// Bool outputs may feed ITE, and repeated arguments retain identity.
	s = Spec(graph(InputNode("x"), InputNode("y"), CallNode(ref(l), Bool, 0, 1), CallNode(ref(d), BV4, 0), Operation(Ite, 2, 3, 1)), d, l)
	assertEquivalent(t, s, mustNew(t, s))
	s = Spec(graph(InputNode("x"), CallNode(ref(m), BV4, 0, 0)), m)
	assertEquivalent(t, s, mustNew(t, s))
	// Reuse across calls and explicit primitive occurrences after substitution.
	s = Spec(graph(InputNode("x"), CallNode(ref(d), BV4, 0), Operation(Add, 0, 0), Operation(Add, 1, 2)), d)
	if mustNew(t, s).ExpandedSize() != 2 {
		t.Fatal("macro/primitive sharing lost")
	}
	// An oversized macro cannot hide its primitive body behind one CALL.
	big := BlockSpec{"big", "1", []string{"a"}, BV4, chain(13, Parameter("a"))}
	p = mustNew(t, Spec(graph(InputNode("x"), CallNode(ref(big), BV4, 0)), big))
	if p.Compact().Len() != 2 || p.ExpandedSize() != 13 {
		t.Fatal("macro size")
	}
	requireCode(t, p.CheckSize(), SizeError)
	// A valid but unused oversized definition does not enlarge the program.
	p = mustNew(t, Spec(graph(Word(7)), big))
	if p.ExpandedSize() != 0 {
		t.Fatal("unused definition counted")
	}
	// Same ID, distinct explicit versions are allowed.
	d2 := doubleBlock()
	d2.Version = "2"
	d2.Body.Nodes[1] = Operation(Sub, 0, 0)
	s = Spec(graph(InputNode("x"), CallNode(ref(d), BV4, 0), CallNode(ref(d2), BV4, 0), Operation(Add, 1, 2)), d2, d)
	assertEquivalent(t, s, mustNew(t, s))
}

func TestCanonicalRoundTripAndHashes(t *testing.T) {
	a := mustNew(t, addition())
	b := mustNew(t, Spec(graph(InputNode("y"), Word(7), InputNode("x"), Operation(Add, 2, 0))))
	ab, _ := a.Encode()
	bb, _ := b.Encode()
	if !bytes.Equal(ab, bb) || a.StructuralHash() != b.StructuralHash() {
		t.Fatal("renumbering changed canonical representation")
	}
	if graphHash("other-semantics", a.Expanded()) == a.StructuralHash() {
		t.Fatal("hash omits semantics")
	}
	c := mustNew(t, Spec(graph(InputNode("y"), InputNode("x"), Operation(Add, 0, 1))))
	if c.StructuralHash() == a.StructuralHash() {
		t.Fatal("hash folded commutativity")
	}
	d := doubleBlock()
	s := Spec(graph(InputNode("x"), CallNode(ref(d), BV4, 0)), d)
	p := mustNew(t, s)
	expanded := mustNew(t, p.ExpandedSpec())
	if p.StructuralHash() != expanded.StructuralHash() {
		t.Fatal("hash depends on macro spelling")
	}
	if p.LibraryDigest() == expanded.LibraryDigest() {
		t.Fatal("library digest ignores definitions")
	}
	d2 := doubleBlock()
	d2.Body.Nodes[1] = Operation(Sub, 0, 0)
	p2 := mustNew(t, Spec(graph(InputNode("x"), CallNode(ref(d2), BV4, 0)), d2))
	if p.LibraryDigest() == p2.LibraryDigest() {
		t.Fatal("library digest ignores body")
	}
	for _, p := range []*Program{a, b, c, p, p2, expanded} {
		data, err := p.Encode()
		if err != nil {
			t.Fatal(err)
		}
		q, err := Decode(data)
		if err != nil {
			t.Fatal(err)
		}
		again, _ := q.Encode()
		if !bytes.Equal(data, again) || p.StructuralHash() != q.StructuralHash() || p.LibraryDigest() != q.LibraryDigest() {
			t.Fatal("roundtrip mismatch")
		}
	}
	// Definitions in different input orders serialize identically.
	m := maxBlock()
	p = mustNew(t, Spec(graph(Word(7)), d, m))
	q := mustNew(t, Spec(graph(Word(7)), m, d))
	x, _ := p.Encode()
	y, _ := q.Encode()
	if !bytes.Equal(x, y) {
		t.Fatal("definition ordering")
	}
}

func TestImmutabilityAndConcurrentRead(t *testing.T) {
	d := doubleBlock()
	s := Spec(graph(Word(7), CallNode(ref(d), BV4, 0)), d)
	p := mustNew(t, s)
	before, _ := p.Encode()
	hash := p.StructuralHash()
	*s.Graph.Nodes[0].Value = 3
	s.Graph.Nodes[1].Args[0] = 999
	s.Graph.Nodes[1].Block.ID = "changed"
	s.Blocks[0].Parameters[0] = "changed"
	s.Blocks[0].Body.Nodes[1].Args[0] = 999
	copySpec := p.Spec()
	*copySpec.Graph.Nodes[0].Value = 2
	copySpec.Graph.Nodes[1].Args[0] = 999
	copySpec.Blocks[0].Parameters[0] = "changed"
	copySpec.Blocks[0].Body.Nodes[1].Args[0] = 999
	n, ok := p.Compact().Node(1)
	if !ok {
		t.Fatal("missing node")
	}
	args := n.Arguments()
	args[0] = 999
	argsType, _, _ := Signature(Add)
	argsType[0] = Bool
	after, _ := p.Encode()
	if !bytes.Equal(before, after) || p.StructuralHash() != hash {
		t.Fatal("external mutation reached immutable state")
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				data, _ := p.Encode()
				if !bytes.Equal(data, before) || p.StructuralHash() != hash {
					t.Error("concurrent read changed data")
				}
			}
		}()
	}
	wg.Wait()
}

func TestCompactKey(t *testing.T) {
	p := mustNew(t, addition())
	want := `["bv4-pure-dag-1",["O","ADD",[["I","x"],["I","y"]]]]`
	k, err := p.CompactKey(len(want))
	if err != nil || string(k) != want {
		t.Fatalf("key: %s %v", k, err)
	}
	if k, err = p.CompactKey(len(want) - 1); err == nil || k != nil {
		t.Fatal("partial key leaked")
	}
	if _, err = p.CompactKey(0); err == nil {
		t.Fatal("missing explicit key budget")
	}
	d := doubleBlock()
	p = mustNew(t, Spec(graph(Word(7), CallNode(ref(d), BV4, 0)), d))
	want = `["bv4-pure-dag-1",["M","double","1",[["C",7]]]]`
	k, err = p.CompactKey(1024)
	if err != nil || string(k) != want {
		t.Fatalf("macro key: %s %v", k, err)
	}
}

func TestStrictJSON(t *testing.T) {
	p := mustNew(t, Spec(graph(Word(7))))
	b, _ := p.Encode()
	base := string(b)
	cases := map[string]string{
		"duplicate":           strings.Replace(base, `"root":0`, `"root":0,"root":0`, 1),
		"escaped duplicate":   strings.Replace(base, `"root":0`, `"root":0,"\u0072oot":0`, 1),
		"missing root":        strings.Replace(base, `,"root":0`, "", 1),
		"unknown":             strings.Replace(base, `"root":0`, `"root":0,"extra":1`, 1),
		"case mismatch":       strings.Replace(base, `"root"`, `"Root"`, 1),
		"null root":           strings.Replace(base, `"root":0`, `"root":null`, 1),
		"null blocks":         strings.Replace(base, `"graph":`, `"blocks":null,"graph":`, 1),
		"null optional value": strings.Replace(base, `"value":7`, `"value":null`, 1),
		"float":               strings.Replace(base, `"value":7`, `"value":7.0`, 1),
		"exponent":            strings.Replace(base, `"value":7`, `"value":7e0`, 1),
		"bool":                strings.Replace(base, `"value":7`, `"value":true`, 1),
		"string":              strings.Replace(base, `"value":7`, `"value":"7"`, 1),
		"overflow":            strings.Replace(base, `"value":7`, `"value":9999999999999999999999999999`, 1),
		"float root":          strings.Replace(base, `"root":0`, `"root":0.0`, 1),
		"trailing":            base + ` {}`,
		"garbage":             base + ` x`,
		"empty":               "",
		"null":                "null",
		"array":               "[]",
		"nested wrong shape":  strings.Replace(base, `"nodes":[`, `"nodes":{`, 1),
		"bad UTF8":            base + string([]byte{255}),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) { _, err := Decode([]byte(data)); requireCode(t, err, EncodingError) })
	}
}

// This small test-only oracle reads raw specs directly and substitutes CALLs.
// It does not use the normalizer, interner or expansion implementation.
// It is not the independent production verifier planned for stage 3.
func oracle(s ProgramSpec, x, y int) any {
	defs := map[BlockRef]BlockSpec{}
	for _, b := range s.Blocks {
		defs[ref(b)] = b
	}
	var evalGraph func(GraphSpec, map[string]int) any
	evalGraph = func(g GraphSpec, params map[string]int) any {
		values := make([]any, len(g.Nodes))
		for i, n := range g.Nodes {
			a := make([]any, len(n.Args))
			for j, id := range n.Args {
				a[j] = values[id]
			}
			switch n.Op {
			case Input:
				if n.Input == "x" {
					values[i] = x
				} else {
					values[i] = y
				}
			case Const:
				values[i] = *n.Value
			case Param:
				values[i] = params[n.Param]
			case Call:
				b := defs[*n.Block]
				env := map[string]int{}
				for j, p := range b.Parameters {
					env[p] = a[j].(int)
				}
				values[i] = evalGraph(b.Body, env)
			case Add:
				values[i] = (a[0].(int) + a[1].(int)) % 16
			case Sub:
				values[i] = (a[0].(int) - a[1].(int) + 16) % 16
			case And:
				values[i] = a[0].(int) & a[1].(int)
			case Or:
				values[i] = a[0].(int) | a[1].(int)
			case Xor:
				values[i] = a[0].(int) ^ a[1].(int)
			case Not:
				values[i] = 15 - a[0].(int)
			case Shl1:
				values[i] = (2 * a[0].(int)) % 16
			case Lshr1:
				values[i] = a[0].(int) / 2
			case Eq:
				values[i] = a[0].(int) == a[1].(int)
			case Ult:
				values[i] = a[0].(int) < a[1].(int)
			case Ite:
				if a[0].(bool) {
					values[i] = a[1]
				} else {
					values[i] = a[2]
				}
			default:
				panic(n.Op)
			}
		}
		return values[g.Root]
	}
	return evalGraph(s.Graph, nil)
}

func assertEquivalent(t *testing.T, s ProgramSpec, p *Program) {
	t.Helper()
	encoded, err := p.Encode()
	if err != nil {
		t.Fatal(err)
	}
	q, err := Decode(encoded)
	if err != nil {
		t.Fatal(err)
	}
	variants := []ProgramSpec{p.Spec(), p.ExpandedSpec(), q.Spec(), q.ExpandedSpec()}
	for x := 0; x < 16; x++ {
		for y := 0; y < 16; y++ {
			want := oracle(s, x, y)
			for i, v := range variants {
				if got := oracle(v, x, y); got != want {
					t.Fatalf("(%d,%d), variant %d: %v != %v", x, y, i, got, want)
				}
			}
		}
	}
}

func TestGeneratedGraphsPreserveBehavior(t *testing.T) {
	r := rand.New(rand.NewSource(17))
	ops := []Op{Add, Sub, And, Or, Xor, Not, Shl1, Lshr1, Eq, Ult, Ite}
	for trial := 0; trial < 200; trial++ {
		g := graph(InputNode("x"), InputNode("y"), Word(r.Intn(16)), Operation(Eq, 0, 1))
		byType := map[Type][]int{BV4: {0, 1, 2}, Bool: {3}}
		for j := 0; j < 24; j++ {
			op := ops[r.Intn(len(ops))]
			sig := signatures[op]
			args := []int{}
			for _, typ := range sig.args {
				pool := byType[typ]
				args = append(args, pool[r.Intn(len(pool))])
			}
			g.Nodes = append(g.Nodes, Operation(op, args...))
			id := len(g.Nodes) - 1
			byType[sig.result] = append(byType[sig.result], id)
		}
		pool := byType[BV4]
		g.Root = pool[r.Intn(len(pool))]
		s := Spec(g)
		p := mustNew(t, s)
		assertEquivalent(t, s, p)
		encoded, _ := p.Encode()
		q, err := Decode(encoded)
		if err != nil {
			t.Fatal(err)
		}
		again, _ := q.Encode()
		if !bytes.Equal(encoded, again) {
			t.Fatalf("trial %d unstable numbering", trial)
		}
	}
}

func TestDeepGraphDoesNotUnrollForSizeOrHash(t *testing.T) {
	g := graph(InputNode("x"))
	for i := 0; i < 10000; i++ {
		g.Nodes = append(g.Nodes, Operation(Add, i, i))
		g.Root = i + 1
	}
	p := mustNew(t, Spec(g))
	if p.ExpandedSize() != 10000 || len(p.StructuralHash()) != 64 {
		t.Fatal("large shared DAG")
	}
	if _, err := p.CompactKey(2048); err == nil {
		t.Fatal("tree key must respect byte budget")
	}
}

func TestProtocolSignaturesAndSizeFixtures(t *testing.T) {
	data, err := os.ReadFile("../protocol/protocol.json")
	if err != nil {
		t.Fatal(err)
	}
	var contract struct {
		Semantics string `json:"semantics_id"`
		Version   string `json:"protocol_version"`
		Operators []struct {
			Op     Op     `json:"opcode"`
			Args   []Type `json:"input_types"`
			Result Type   `json:"output_type"`
		} `json:"operators"`
		ProgramSize struct {
			Max int `json:"max_inclusive"`
		} `json:"program_size"`
		Conformance struct {
			Cases []struct {
				ID          string  `json:"id"`
				Expression  []any   `json:"expression"`
				Unreachable [][]any `json:"unreachable_expressions"`
				Size        int     `json:"expected_size"`
				Admissible  bool    `json:"admissible"`
				Priority    *int    `json:"A_priority"`
			} `json:"size_cases"`
		} `json:"conformance"`
	}
	if err = json.Unmarshal(data, &contract); err != nil {
		t.Fatal(err)
	}
	if contract.Semantics != SemanticsID || contract.Version != ProtocolVersion || contract.ProgramSize.Max != MaxExpandedSize || len(contract.Operators) != len(signatures) {
		t.Fatal("protocol metadata mismatch")
	}
	for _, op := range contract.Operators {
		sig, ok := signatures[op.Op]
		if !ok || !reflect.DeepEqual(sig.args, op.Args) || sig.result != op.Result {
			t.Fatalf("signature mismatch: %s", op.Op)
		}
	}
	for _, tc := range contract.Conformance.Cases {
		t.Run(tc.ID, func(t *testing.T) {
			g := GraphSpec{}
			g.Root = appendExpression(&g, tc.Expression)
			for _, e := range tc.Unreachable {
				appendExpression(&g, e)
			}
			s := Spec(g, doubleBlock(), maxBlock())
			p := mustNew(t, s)
			if p.ExpandedSize() != tc.Size || (p.CheckSize() == nil) != tc.Admissible {
				t.Fatalf("size %d admissible %v", p.ExpandedSize(), p.CheckSize())
			}
			if tc.Priority != nil && p.Compact().Len() != *tc.Priority {
				t.Fatal("unit-weight symbol count mismatch")
			}
			assertEquivalent(t, s, p)
		})
	}
}

func appendExpression(g *GraphSpec, e []any) int {
	op := Op(e[0].(string))
	var n NodeSpec
	switch op {
	case Input:
		n = InputNode(e[1].(string))
	case Const:
		n = Word(int(e[1].(float64)))
	default:
		start := 1
		if op == Call {
			start = 2
		}
		args := []int{}
		for _, child := range e[start:] {
			args = append(args, appendExpression(g, child.([]any)))
		}
		if op == Call {
			n = CallNode(BlockRef{e[1].(string), "1"}, BV4, args...)
		} else {
			n = Operation(op, args...)
		}
	}
	g.Nodes = append(g.Nodes, n)
	return len(g.Nodes) - 1
}

func ExampleNew() {
	p, err := New(addition())
	if err != nil {
		panic(err)
	}
	fmt.Println(p.ExpandedSize(), p.CheckSize() == nil)
	// Output: 1 true
}
