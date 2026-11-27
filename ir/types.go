// Package ir implements the immutable, typed graph format for protocol 1.0.0.
// It validates structure and expanded size; it does not execute or synthesize programs.
package ir

import "fmt"

const (
	SchemaVersion   = "1.0.0" // Version of the graph encoding, independent of the protocol schema.
	ProtocolID      = "formal-synthesis-bv4-dag"
	ProtocolVersion = "1.0.0"
	SemanticsID     = "bv4-pure-dag-1"
	MaxExpandedSize = 12
)

type Type string

const (
	BV4  Type = "BV4"
	Bool Type = "Bool"
)

type Op string

const (
	Input Op = "INPUT"
	Const Op = "CONST"
	Param Op = "PARAM" // Only inside a block definition.
	Call  Op = "CALL"
	Add   Op = "ADD"
	Sub   Op = "SUB"
	And   Op = "AND"
	Or    Op = "OR"
	Xor   Op = "XOR"
	Not   Op = "NOT"
	Shl1  Op = "SHL1"
	Lshr1 Op = "LSHR1"
	Eq    Op = "EQ"
	Ult   Op = "ULT"
	Ite   Op = "ITE"
)

type signature struct {
	args   []Type
	result Type
}

var signatures = map[Op]signature{
	Add: {[]Type{BV4, BV4}, BV4}, Sub: {[]Type{BV4, BV4}, BV4},
	And: {[]Type{BV4, BV4}, BV4}, Or: {[]Type{BV4, BV4}, BV4},
	Xor: {[]Type{BV4, BV4}, BV4}, Not: {[]Type{BV4}, BV4},
	Shl1: {[]Type{BV4}, BV4}, Lshr1: {[]Type{BV4}, BV4},
	Eq: {[]Type{BV4, BV4}, Bool}, Ult: {[]Type{BV4, BV4}, Bool},
	Ite: {[]Type{Bool, BV4, BV4}, BV4},
}

// Signature returns a defensive copy of a primitive's signature.
func Signature(op Op) (args []Type, result Type, ok bool) {
	s, ok := signatures[op]
	return append([]Type(nil), s.args...), s.result, ok
}

type BlockRef struct {
	ID      string `json:"block_id"`
	Version string `json:"definition_version"`
}

// Specs are mutable construction/serialization values, not the stored graph.
// Node IDs are zero-based positions. Every argument must refer to an earlier node.
type NodeSpec struct {
	Op    Op        `json:"op"`
	Type  Type      `json:"type"`
	Args  []int     `json:"args,omitempty"`
	Input string    `json:"input,omitempty"`
	Value *int      `json:"value,omitempty"`
	Param string    `json:"param,omitempty"`
	Block *BlockRef `json:"block,omitempty"`
}
type GraphSpec struct {
	Nodes []NodeSpec `json:"nodes"`
	Root  int        `json:"root"`
}
type BlockSpec struct {
	ID         string    `json:"block_id"`
	Version    string    `json:"definition_version"`
	Parameters []string  `json:"parameters"`
	OutputType Type      `json:"output_type"`
	Body       GraphSpec `json:"body"`
}
type ProgramSpec struct {
	SchemaVersion   string      `json:"schema_version"`
	ProtocolID      string      `json:"protocol_id"`
	ProtocolVersion string      `json:"protocol_version"`
	SemanticsID     string      `json:"semantics_id"`
	Blocks          []BlockSpec `json:"blocks,omitempty"`
	Graph           GraphSpec   `json:"graph"`
}

// Spec supplies the supported version header. New still validates all data.
func Spec(graph GraphSpec, blocks ...BlockSpec) ProgramSpec {
	return ProgramSpec{SchemaVersion, ProtocolID, ProtocolVersion, SemanticsID, blocks, graph}
}
func Word(value int) NodeSpec        { return NodeSpec{Op: Const, Type: BV4, Value: &value} }
func InputNode(name string) NodeSpec { return NodeSpec{Op: Input, Type: BV4, Input: name} }
func Parameter(name string) NodeSpec { return NodeSpec{Op: Param, Type: BV4, Param: name} }
func Operation(op Op, args ...int) NodeSpec {
	s := signatures[op]
	return NodeSpec{Op: op, Type: s.result, Args: append([]int(nil), args...)}
}
func CallNode(ref BlockRef, output Type, args ...int) NodeSpec {
	return NodeSpec{Op: Call, Type: output, Block: &ref, Args: append([]int(nil), args...)}
}

type Code string

const (
	EncodingError        Code = "ENCODING"
	VersionError         Code = "VERSION"
	ReferenceError       Code = "REFERENCE"
	TopologyError        Code = "TOPOLOGY"
	OpcodeError          Code = "OPCODE"
	TypeError            Code = "TYPE"
	ArityError           Code = "ARITY"
	ConstantError        Code = "CONSTANT"
	FieldError           Code = "FIELD"
	BlockError           Code = "BLOCK"
	BlockCycleError      Code = "BLOCK_CYCLE"
	UnusedParameterError Code = "UNUSED_PARAMETER"
	EmptyBlockError      Code = "EMPTY_BLOCK"
	SizeError            Code = "SIZE_LIMIT"
)

// Error describes an IR error, not an experimental terminal status.
type Error struct {
	Code   Code   `json:"code"`
	Path   string `json:"path"`
	Detail string `json:"detail"`
}

func (e *Error) Error() string { return fmt.Sprintf("%s at %s: %s", e.Code, e.Path, e.Detail) }
func fail(code Code, path, format string, args ...any) error {
	return &Error{code, path, fmt.Sprintf(format, args...)}
}

// Node has no mutable exported state; Arguments always returns a copy.
type Node struct {
	op    Op
	typ   Type
	args  []int
	input string
	value int
	param string
	block BlockRef
}

func (n Node) Opcode() Op              { return n.op }
func (n Node) Type() Type              { return n.typ }
func (n Node) Arguments() []int        { return append([]int(nil), n.args...) }
func (n Node) InputName() string       { return n.input }
func (n Node) ParameterName() string   { return n.param }
func (n Node) Constant() (int, bool)   { return n.value, n.op == Const }
func (n Node) Block() (BlockRef, bool) { return n.block, n.op == Call }

// Graph is an immutable, reachable, structurally shared, topologically ordered DAG.
// A zero Graph is empty. Construct graphs through New or Decode.
type Graph struct {
	nodes []Node
	root  int
}

func (g Graph) Len() int { return len(g.nodes) }
func (g Graph) Root() int {
	if len(g.nodes) == 0 {
		return -1
	}
	return g.root
}
func (g Graph) Node(id int) (Node, bool) {
	if id < 0 || id >= len(g.nodes) {
		return Node{}, false
	}
	return g.nodes[id], true
}
func (g Graph) PrimitiveSize() int {
	n := 0
	for _, node := range g.nodes {
		if _, ok := signatures[node.op]; ok {
			n++
		}
	}
	return n
}
func (g Graph) Spec() GraphSpec {
	out := GraphSpec{Nodes: make([]NodeSpec, len(g.nodes)), Root: g.Root()}
	for i, n := range g.nodes {
		s := NodeSpec{Op: n.op, Type: n.typ, Args: append([]int(nil), n.args...), Input: n.input, Param: n.param}
		if n.op == Const {
			v := n.value
			s.Value = &v
		}
		if n.op == Call {
			b := n.block
			s.Block = &b
		}
		out.Nodes[i] = s
	}
	return out
}
