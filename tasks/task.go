// Package tasks defines a complete immutable table of 256 expected BV4 outputs.
// Task files contain no hidden reference graph or learned state.
package tasks

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/banditmoscow1337/autoCode/internal/strictjson"
	"github.com/banditmoscow1337/autoCode/ir"
)

const SchemaVersion = "1.0.0"
const InputCount = 256

type Spec struct {
	SchemaVersion   string `json:"schema_version"`
	ProtocolID      string `json:"protocol_id"`
	ProtocolVersion string `json:"protocol_version"`
	SemanticsID     string `json:"semantics_id"`
	TaskID          string `json:"task_id"`
	ExpectedOutputs []int  `json:"expected_outputs"`
}

type Task struct {
	id          string
	outputs     [InputCount]uint8
	initialized bool
}

func New(id string, outputs []int) (*Task, error) {
	return FromSpec(Spec{SchemaVersion, ir.ProtocolID, ir.ProtocolVersion, ir.SemanticsID, id, outputs})
}
func FromSpec(s Spec) (*Task, error) {
	if s.SchemaVersion != SchemaVersion || s.ProtocolID != ir.ProtocolID || s.ProtocolVersion != ir.ProtocolVersion || s.SemanticsID != ir.SemanticsID {
		return nil, fmt.Errorf("unsupported task schema, protocol or semantics version")
	}
	if strings.TrimSpace(s.TaskID) == "" {
		return nil, fmt.Errorf("task_id must not be empty")
	}
	if len(s.ExpectedOutputs) != InputCount {
		return nil, fmt.Errorf("expected exactly 256 outputs, got %d", len(s.ExpectedOutputs))
	}
	t := &Task{id: s.TaskID, initialized: true}
	for i, v := range s.ExpectedOutputs {
		if v < 0 || v > 15 {
			return nil, fmt.Errorf("expected_outputs[%d] must be an integer in 0..15, got %d", i, v)
		}
		t.outputs[i] = uint8(v)
	}
	return t, nil
}
func Decode(data []byte) (*Task, error) {
	var s Spec
	if err := strictjson.Decode(data, &s); err != nil {
		return nil, err
	}
	return FromSpec(s)
}
func (t *Task) Validate() error {
	if t == nil || !t.initialized {
		return fmt.Errorf("nil or uninitialized task")
	}
	return nil
}
func (t *Task) ID() string {
	if t == nil {
		return ""
	}
	return t.id
}
func (t *Task) Outputs() ([InputCount]uint8, error) {
	if err := t.Validate(); err != nil {
		return [InputCount]uint8{}, err
	}
	return t.outputs, nil
}
func (t *Task) Spec() (Spec, error) {
	if err := t.Validate(); err != nil {
		return Spec{}, err
	}
	values := make([]int, InputCount)
	for i, v := range t.outputs {
		values[i] = int(v)
	}
	return Spec{SchemaVersion, ir.ProtocolID, ir.ProtocolVersion, ir.SemanticsID, t.id, values}, nil
}
func (t *Task) Encode() ([]byte, error) {
	s, err := t.Spec()
	if err != nil {
		return nil, err
	}
	return json.Marshal(s)
}
func (t *Task) Digest() (string, error) {
	data, err := t.Encode()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// FunctionFingerprint identifies the complete function, independently of task
// names and provenance. Digest remains the identity of the original task file.
func (t *Task) FunctionFingerprint() (string, error) {
	if err := t.Validate(); err != nil {
		return "", err
	}
	h := sha256.New()
	h.Write([]byte("bv4-function-sha256-v1\x00" + ir.SemanticsID + "\x00"))
	h.Write(t.outputs[:]) // Exactly 256 bytes, in order index = 16*x + y.
	return hex.EncodeToString(h.Sum(nil)), nil
}
