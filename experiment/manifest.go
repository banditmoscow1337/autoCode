package experiment

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/protocol"
	"github.com/banditmoscow1337/autoCode/tasks"
)

func digest(data []byte) string { s := sha256.Sum256(data); return hex.EncodeToString(s[:]) }
func jsonBytes(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return data
}
func makeManifest(id string, cfg Config, task *tasks.Task, raw []byte, hardware Hardware) *Manifest {
	library := cfg.Search.LibraryJSON()
	weightJSON := cfg.Search.WeightTableJSON()
	taskDigest, _ := task.Digest()
	grammar := jsonBytes(struct {
		ID        string `json:"id"`
		Semantics string `json:"semantics_id"`
		Bound     int    `json:"max_operations"`
		Library   string `json:"library_digest,omitempty"`
	}{cfg.Search.GrammarID, ir.SemanticsID, cfg.Search.MaxOperations, func() string {
		if len(cfg.Search.Blocks) > 0 {
			return digest(library)
		}
		return ""
	}()})
	return &Manifest{
		SchemaVersion: "1.0.0", RunID: id, ProtocolID: ir.ProtocolID, ProtocolVersion: ir.ProtocolVersion, SemanticsID: ir.SemanticsID,
		ProtocolFileDigest: protocol.JSONDigest, ProtocolMarkdownDigest: protocol.MarkdownDigest, Variant: cfg.Variant, Purpose: cfg.Purpose,
		TaskID: task.ID(), TaskManifestDigest: taskDigest, TaskFileDigest: digest(raw), LibraryManifestDigest: digest(library), WeightTableDigest: digest(weightJSON),
		CPULimits: cfg.CPULimits, MemoryLimitBytes: cfg.MemoryLimitBytes, Hardware: hardware, MemoryCollectorID: CollectorID, Seed: cfg.Seed, Config: cfg,
		GrammarFingerprint: digest(grammar), CompletenessJustification: "canonical leaf subsets and strict (depth,key) topological order; docs/stage4.md, docs/stage7.md and docs/stage9.md; implementation identified by executable_sha256",
		AccountingWindow: "supervisor Run entry through worker reap and final validation; final CPU snapshot before terminal/export serialization; input file reads and build excluded",
		MemoryScope:      "one worker including in-process checker; kernel-accounted peak RSS; supervisor RSS excluded", WorkerCount: 1,
		SeedEffect: "recorded; A-D search uses no randomness; weights and definitions are frozen before search", Library: library, Weights: weightJSON,
	}
}
