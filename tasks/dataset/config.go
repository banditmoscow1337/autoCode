// Package dataset generates and audits experimental corpora. It lives below
// tasks to keep reference graphs out of the task format consumed by search.
package dataset

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"

	"github.com/banditmoscow1337/autoCode/internal/strictjson"
	"github.com/banditmoscow1337/autoCode/ir"
)

const SchemaVersion = "1.0.0"
const GeneratorVersion = "bv4-typed-dag-sha256-v1"
const GeneratorVersionIdiom = "bv4-idiom-dag-sha256-v1"
const FamilyVersion = "bv4-full-leaf-template-v1"

var splitOrder = []string{"train", "tune", "test", "shift"}
var operations = []ir.Op{ir.Add, ir.Sub, ir.And, ir.Or, ir.Xor, ir.Not, ir.Shl1, ir.Lshr1, ir.Eq, ir.Ult, ir.Ite}
var identifier = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

type Weight struct {
	Op     ir.Op `json:"op"`
	Weight int   `json:"weight"`
}
type Profile struct {
	Split         string   `json:"split"`
	Count         int      `json:"count_per_seed"`
	MinOperations int      `json:"min_operations"`
	MaxOperations int      `json:"max_operations"`
	MaxDepth      int      `json:"max_depth"`
	IdiomPercent  int      `json:"idiom_percent,omitempty"`
	Weights       []Weight `json:"operation_weights"`
}
type Config struct {
	SchemaVersion    string    `json:"schema_version"`
	GeneratorVersion string    `json:"generator_version"`
	DatasetID        string    `json:"dataset_id"`
	Phase            string    `json:"phase"`
	Seeds            []uint64  `json:"seeds"`
	PoolMultiplier   int       `json:"pool_multiplier"`
	ConstantPercent  int       `json:"constant_percent"`
	ReusePercent     int       `json:"reuse_percent"`
	RejectTrivial    bool      `json:"reject_at_most_one_operation"`
	Profiles         []Profile `json:"profiles"`
}

func DecodeConfig(data []byte) (Config, error) {
	var c Config
	if err := strictjson.Decode(data, &c); err != nil {
		return c, err
	}
	return c, c.Validate()
}
func (c Config) Validate() error {
	if c.SchemaVersion != SchemaVersion || (c.GeneratorVersion != GeneratorVersion && c.GeneratorVersion != GeneratorVersionIdiom) {
		return fmt.Errorf("unsupported dataset schema or generator")
	}
	if !identifier.MatchString(c.DatasetID) || (c.Phase != "pilot" && c.Phase != "main") {
		return fmt.Errorf("invalid dataset_id or phase")
	}
	if len(c.Seeds) < 1 || len(c.Seeds) > 20 || len(c.Profiles) != 4 {
		return fmt.Errorf("need 1..20 seeds and exactly four profiles")
	}
	seen := map[uint64]bool{}
	for _, seed := range c.Seeds {
		if seen[seed] {
			return fmt.Errorf("duplicate seed %d", seed)
		}
		seen[seed] = true
	}
	if c.PoolMultiplier < 1 || c.PoolMultiplier > 100 || c.ConstantPercent < 0 || c.ConstantPercent > 100 || c.ReusePercent < 0 || c.ReusePercent > 100 {
		return fmt.Errorf("invalid pool multiplier or leaf probabilities")
	}
	total := 0
	for i, p := range c.Profiles {
		if p.Split != splitOrder[i] || p.Count < 1 || p.Count > 10000 || p.MinOperations < 2 || p.MaxOperations > ir.MaxExpandedSize || p.MinOperations > p.MaxOperations || p.MaxDepth < 1 || p.MaxDepth > ir.MaxExpandedSize || p.IdiomPercent < 0 || p.IdiomPercent > 100 || (c.GeneratorVersion == GeneratorVersion && p.IdiomPercent != 0) {
			return fmt.Errorf("invalid profile %d", i)
		}
		if len(p.Weights) != len(operations) {
			return fmt.Errorf("profile %s must specify all eleven weights in protocol order", p.Split)
		}
		for j, w := range p.Weights {
			if w.Op != operations[j] || w.Weight < 1 || w.Weight > 1000 {
				return fmt.Errorf("invalid operation weight in %s", p.Split)
			}
		}
		total += p.Count * c.PoolMultiplier * len(c.Seeds)
	}
	if total > 500000 {
		return fmt.Errorf("candidate pool exceeds engineering limit of 500000")
	}
	test, shift := c.Profiles[2], c.Profiles[3]
	if equalJSON(test.Weights, shift.Weights) || test.MaxDepth == shift.MaxDepth {
		return fmt.Errorf("shift must change both operation weights and maximum depth")
	}
	return nil
}
func (c Config) Digest() string { return hashJSON(c) }
func hashJSON(value any) string {
	b, err := json.Marshal(value)
	if err != nil {
		panic(err)
	} // Internal concrete structs contain only JSON values.
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
func equalJSON(a, b any) bool { return hashJSON(a) == hashJSON(b) }

func DefaultConfig(phase string) Config {
	c := Config{SchemaVersion: SchemaVersion, GeneratorVersion: GeneratorVersion,
		DatasetID: "stage6-" + phase + "-v1", Phase: phase, Seeds: []uint64{17, 29, 43},
		PoolMultiplier: 12, ConstantPercent: 25, ReusePercent: 20, RejectTrivial: true}
	counts := []int{40, 20, 40, 20}
	if phase == "main" {
		c.Seeds = []uint64{17, 29, 43, 71, 101}
		counts = []int{300, 100, 200, 100}
	}
	mins, maxs, depths := []int{2, 4, 6, 6}, []int{6, 10, 12, 12}, []int{6, 10, 12, 6}
	for i, split := range splitOrder {
		p := Profile{Split: split, Count: counts[i], MinOperations: mins[i], MaxOperations: maxs[i], MaxDepth: depths[i]}
		weights := []int{4, 4, 2, 2, 2, 1, 1, 1, 1, 2, 3}
		if split == "shift" {
			weights = []int{1, 1, 4, 4, 4, 2, 4, 4, 3, 1, 2}
		}
		for j, op := range operations {
			p.Weights = append(p.Weights, Weight{op, weights[j]})
		}
		c.Profiles = append(c.Profiles, p)
	}
	return c
}
