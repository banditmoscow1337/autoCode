// Package training builds a reusable corpus from measured A runs, then fits B.
// It never imports generator reference graphs or reads private/tune/test files.
package training

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"

	"github.com/banditmoscow1337/autoCode/experiment"
	"github.com/banditmoscow1337/autoCode/internal/strictjson"
	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/tasks"
)

const Version = "1.0.0"
const Recipe = "laplace-relative-log2-v1"
const RecipeSoftCap2 = "laplace-soft-cap2-v1"

type Config struct {
	SchemaVersion string            `json:"schema_version"`
	Recipe        string            `json:"recipe"`
	Smoothing     uint64            `json:"smoothing"`
	Run           experiment.Config `json:"run"`
}

func (c Config) Validate() error {
	if c.SchemaVersion != Version || (c.Recipe != Recipe && c.Recipe != RecipeSoftCap2) || c.Smoothing != 1 {
		return fmt.Errorf("unsupported training recipe or smoothing (require smoothing=1)")
	}
	if c.Run.Variant != "A" || c.Run.Purpose != "training" || c.Run.Seed < 0 {
		return fmt.Errorf("training requires A, purpose=training and nonnegative seed")
	}
	return c.Run.Validate()
}
func DecodeConfig(data []byte) (Config, error) {
	var c Config
	if err := strictjson.Decode(data, &c); err != nil {
		return c, err
	}
	return c, c.Validate()
}

type Source struct {
	DatasetID      string `json:"dataset_id"`
	Phase          string `json:"phase"`
	Seed           uint64 `json:"seed"`
	ManifestDigest string `json:"manifest_digest"`
	BundleDigest   string `json:"bundle_digest"`
	ConfigDigest   string `json:"config_digest"`
	TaskCount      int    `json:"task_count"`
}
type Input struct {
	Path        string     `json:"source_path"`
	Fingerprint string     `json:"function_fingerprint"`
	Task        tasks.Spec `json:"task"`
}
type Attempt struct {
	Index           int             `json:"index"`
	TaskID          string          `json:"task_id"`
	RunID           string          `json:"run_id"`
	Status          string          `json:"status"`
	Reason          string          `json:"reason,omitempty"`
	ResultDigest    string          `json:"result_digest"`
	JournalDigest   string          `json:"journal_digest"`
	Accepted        *ir.ProgramSpec `json:"accepted,omitempty"`
	RecheckedInputs int             `json:"rechecked_inputs"`
}
type Corpus struct {
	SchemaVersion string    `json:"schema_version"`
	SemanticsID   string    `json:"semantics_id"`
	Config        Config    `json:"config"`
	Source        Source    `json:"source"`
	Inputs        []Input   `json:"inputs"`
	Attempts      []Attempt `json:"attempts"`
	Complete      bool      `json:"complete"`
	Failure       string    `json:"failure,omitempty"`
}

func Digest(data []byte) string { s := sha256.Sum256(data); return hex.EncodeToString(s[:]) }
func jsonData(v any) []byte {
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
