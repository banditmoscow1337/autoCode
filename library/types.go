// Package library mines a frozen, checked pool of primitive block definitions.
// It does not select a C/D library or change the search grammar.
package library

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"

	"github.com/banditmoscow1337/autoCode/internal/strictjson"
	"github.com/banditmoscow1337/autoCode/ir"
)

const Version = "1.0.0"
const Algorithm = "primitive-single-exit-cuts-v1"
const CheckMethod = "direct-call-vs-expanded-two-engines-v1"

type Config struct {
	SchemaVersion  string `json:"schema_version"`
	Algorithm      string `json:"algorithm"`
	MinOperations  int    `json:"min_operations"`
	MaxOperations  int    `json:"max_operations"`
	MaxCandidates  int    `json:"max_candidates"`
	MaxOccurrences int    `json:"max_occurrences"`
}

func DefaultConfig() Config { return Config{Version, Algorithm, 2, 6, 10000, 100000} }
func (c Config) Validate() error {
	if c.SchemaVersion != Version || c.Algorithm != Algorithm || c.MinOperations < 2 || c.MaxOperations < c.MinOperations || c.MaxOperations > 6 || c.MaxCandidates < 1 || c.MaxCandidates > 100000 || c.MaxOccurrences < 1 || c.MaxOccurrences > 1000000 {
		return fmt.Errorf("invalid mining config: require version 1.0.0, %s, 2 <= min <= max <= 6 and bounded positive pool limits", Algorithm)
	}
	return nil
}
func DecodeConfig(b []byte) (Config, error) {
	var c Config
	if err := strictjson.Decode(b, &c); err != nil {
		return c, err
	}
	return c, c.Validate()
}

type Origin struct {
	TaskID      string `json:"task_id"`
	Attempt     int    `json:"attempt_index"`
	ProgramHash string `json:"program_structural_hash"`
	Root        int    `json:"root_node"`
	Operations  []int  `json:"operation_nodes"`
	Arguments   []int  `json:"argument_nodes"`
}
type Check struct {
	Method                 string `json:"method"`
	Status                 string `json:"status"`
	CheckedInputs          int    `json:"checked_inputs"`
	TableDigest            string `json:"table_sha256"`
	ExpandedStructuralHash string `json:"expanded_structural_hash"`
}
type Candidate struct {
	Definition         ir.BlockSpec  `json:"definition"`
	StructuralDigest   string        `json:"structural_digest"`
	ParameterTypes     []ir.Type     `json:"parameter_types"`
	Dependencies       []ir.BlockRef `json:"dependencies"`
	ExpandedOperations int           `json:"expanded_operations"`
	TaskSupport        int           `json:"distinct_task_support"`
	Origins            []Origin      `json:"origins"`
	Check              Check         `json:"check"`
}
type Pool struct {
	SchemaVersion     string      `json:"schema_version"`
	SemanticsID       string      `json:"semantics_id"`
	SourceKind        string      `json:"source_kind"`
	CorpusDigest      string      `json:"corpus_digest"`
	Config            Config      `json:"config"`
	TrainingTasks     int         `json:"training_tasks"`
	AcceptedSolutions int         `json:"accepted_solutions"`
	ExaminedSubsets   int         `json:"examined_subsets"`
	Occurrences       int         `json:"occurrences"`
	Candidates        []Candidate `json:"candidates"`
}

// Solutions are only constructed internally after auditing training receipts or
// by the explicitly separate engineering demo. Mining never loads raw references.
type solution struct {
	taskID  string
	attempt int
	program *ir.Program
}

func digest(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func jsonBytes(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}
func writeJSON(path string, v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	b = append(b, '\n')
	return b, os.WriteFile(path, b, 0644)
}

// Definition identity excludes the assigned name, provenance, and observations.
// Ordered operands and literal constants are retained; no algebraic equivalence
// or truth-table deduplication changes the primitive representation.
func definitionKey(d ir.BlockSpec) []byte {
	return jsonBytes(struct {
		Schema     string       `json:"schema_version"`
		Semantics  string       `json:"semantics_id"`
		Parameters []string     `json:"parameters"`
		Output     ir.Type      `json:"output_type"`
		Body       ir.GraphSpec `json:"body"`
	}{Version, ir.SemanticsID, d.Parameters, d.OutputType, d.Body})
}
