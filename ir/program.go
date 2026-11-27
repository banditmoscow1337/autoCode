package ir

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// Program owns a frozen library snapshot and two immutable graphs. New accepts
// structurally valid graphs of any size; CheckSize enforces the protocol bound.
// Do not use a zero Program; construct it with New or Decode.
type Program struct {
	compact, expanded Graph
	blocks            map[BlockRef]block
	refs              []BlockRef
}

func New(spec ProgramSpec) (*Program, error) {
	if spec.SchemaVersion != SchemaVersion || spec.ProtocolID != ProtocolID || spec.ProtocolVersion != ProtocolVersion || spec.SemanticsID != SemanticsID {
		return nil, fail(VersionError, "header", "unsupported schema, protocol or semantics version")
	}
	defs := map[BlockRef]BlockSpec{}
	for i, d := range spec.Blocks {
		path := fmt.Sprintf("blocks[%d]", i)
		r := BlockRef{d.ID, d.Version}
		if !identifier.MatchString(d.ID) || !version.MatchString(d.Version) {
			return nil, fail(BlockError, path, "invalid block ID or definition version")
		}
		if _, exists := defs[r]; exists {
			return nil, fail(BlockError, path, "duplicate definition identity %s@%s", d.ID, d.Version)
		}
		if len(d.Parameters) < 1 || len(d.Parameters) > 2 {
			return nil, fail(BlockError, path, "block must have one or two BV4 parameters")
		}
		seen := map[string]bool{}
		for _, p := range d.Parameters {
			if !identifier.MatchString(p) || seen[p] {
				return nil, fail(BlockError, path, "invalid or duplicate parameter %q", p)
			}
			seen[p] = true
		}
		if d.OutputType != BV4 && d.OutputType != Bool {
			return nil, fail(TypeError, path, "block output must be BV4 or Bool")
		}
		d.Parameters = append([]string(nil), d.Parameters...)
		defs[r] = d
	}
	refs := sortedRefs(defs)
	graphs := map[BlockRef]Graph{}
	for _, r := range refs {
		d := defs[r]
		g, err := validateGraph(d.Body, d.OutputType, d.Parameters, defs, "blocks."+r.ID+"@"+r.Version)
		if err != nil {
			return nil, err
		}
		graphs[r] = g
	}
	order, err := blockOrder(refs, graphs)
	if err != nil {
		return nil, err
	}
	p := &Program{blocks: map[BlockRef]block{}, refs: refs}
	for _, r := range order {
		d := defs[r]
		expanded := expand(graphs[r], p.blocks)
		if expanded.PrimitiveSize() == 0 {
			return nil, fail(EmptyBlockError, "blocks."+r.ID, "expanded body must contain a primitive operation")
		}
		used := map[string]bool{}
		for _, n := range expanded.nodes {
			if n.op == Param {
				used[n.param] = true
			}
		}
		for _, param := range d.Parameters {
			if !used[param] {
				return nil, fail(UnusedParameterError, "blocks."+r.ID, "parameter %q is not reachable after expansion", param)
			}
		}
		compact := normalize(graphs[r])
		d.Body = compact.Spec()
		p.blocks[r] = block{spec: d, compact: compact, expanded: expanded}
	}
	g, err := validateGraph(spec.Graph, BV4, nil, defs, "graph")
	if err != nil {
		return nil, err
	}
	p.compact = normalize(g)
	p.expanded = expand(g, p.blocks)
	return p, nil
}

func (p *Program) Compact() Graph    { return p.compact }
func (p *Program) Expanded() Graph   { return p.expanded }
func (p *Program) ExpandedSize() int { return p.expanded.PrimitiveSize() }
func (p *Program) CheckSize() error {
	if p == nil || p.compact.Len() == 0 || p.expanded.Len() == 0 {
		return fail(ReferenceError, "graph", "nil or uninitialized program")
	}
	if n := p.ExpandedSize(); n > MaxExpandedSize {
		return fail(SizeError, "graph", "expanded size %d exceeds %d", n, MaxExpandedSize)
	}
	return nil
}

func (p *Program) definitionSpecs() map[BlockRef]BlockSpec {
	defs := map[BlockRef]BlockSpec{}
	for r, b := range p.blocks {
		d := b.spec
		d.Parameters = append([]string(nil), d.Parameters...)
		d.Body = b.compact.Spec()
		defs[r] = d
	}
	return defs
}
func (p *Program) Spec() ProgramSpec {
	defs := p.definitionSpecs()
	blocks := make([]BlockSpec, 0, len(p.refs))
	for _, r := range p.refs {
		blocks = append(blocks, defs[r])
	}
	return Spec(p.compact.Spec(), blocks...)
}
func (p *Program) ExpandedSpec() ProgramSpec { return Spec(p.expanded.Spec()) }

// Encode emits compact canonical JSON. It removes well-formed unreachable
// nodes, merges exact structures and sorts definitions by ID/version.
func (p *Program) Encode() ([]byte, error) { return json.Marshal(p.Spec()) }

func digest(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		panic("ir: internal non-JSON hash value: " + err.Error())
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
func graphHash(semantics string, g Graph) string {
	return digest(struct {
		Format    string    `json:"format"`
		Semantics string    `json:"semantics_id"`
		Graph     GraphSpec `json:"graph"`
	}{"expanded-dag-sha256-v1", semantics, g.Spec()})
}

// StructuralHash identifies the expanded ordered DAG and its semantics version.
// It is not a truth-table/function hash. Equality alone is not a proof of identity.
func (p *Program) StructuralHash() string { return graphHash(SemanticsID, p.expanded) }

// LibraryDigest covers all definitions, even unused ones, and the semantics.
// A run must freeze this snapshot; run-manifest enforcement belongs to stage 5.
func (p *Program) LibraryDigest() string {
	return digest(struct {
		Format    string      `json:"format"`
		Semantics string      `json:"semantics_id"`
		Blocks    []BlockSpec `json:"blocks"`
	}{"block-library-sha256-v1", SemanticsID, p.Spec().Blocks})
}

// CompactKey emits the exact priority tie-break key from protocol.json.
// maxBytes is an explicit materialization budget, not a program-size bound.
// A shared DAG may have an exponentially larger tree key. On overflow no partial
// key is returned. Hashing and size counting do not materialize this tree key.
func (p *Program) CompactKey(maxBytes int) ([]byte, error) {
	if maxBytes <= 0 {
		return nil, fail(EncodingError, "compact_key", "maxBytes must be positive")
	}
	type part struct {
		text string
		id   int
		node bool
	}
	stack := []part{{text: "]"}, {id: p.compact.root, node: true}, {text: `["` + SemanticsID + `",`}}
	out := make([]byte, 0, min(maxBytes, 1024))
	for len(stack) > 0 {
		v := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if !v.node {
			if len(v.text) > maxBytes-len(out) {
				return nil, fail(EncodingError, "compact_key", "key exceeds explicit byte budget %d", maxBytes)
			}
			out = append(out, v.text...)
			continue
		}
		n := p.compact.nodes[v.id]
		var prefix string
		switch n.op {
		case Input:
			prefix = `["I","` + n.input + `"]`
		case Const:
			prefix = fmt.Sprintf(`["C",%d]`, n.value)
		case Call:
			prefix = `["M","` + n.block.ID + `","` + n.block.Version + `",[`
		default:
			prefix = `["O","` + string(n.op) + `",[`
		}
		if n.op == Input || n.op == Const {
			stack = append(stack, part{text: prefix})
			continue
		}
		stack = append(stack, part{text: "]]"})
		for j := len(n.args) - 1; j >= 0; j-- {
			stack = append(stack, part{id: n.args[j], node: true})
			if j > 0 {
				stack = append(stack, part{text: ","})
			}
		}
		stack = append(stack, part{text: prefix})
	}
	return out, nil
}
