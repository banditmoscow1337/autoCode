package dataset

import (
	"context"
	"fmt"

	"github.com/banditmoscow1337/autoCode/conformance"
	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/tasks"
	"github.com/banditmoscow1337/autoCode/verify"
)

type AuditResult struct {
	SchemaVersion      string `json:"schema_version"`
	Status             string `json:"status"`
	DatasetCount       int    `json:"dataset_count"`
	TaskCount          int    `json:"task_count"`
	CheckedTaskInputs  int    `json:"checked_task_inputs"`
	ProvenanceReplayed bool   `json:"provenance_replayed"`
	FunctionLeaks      int    `json:"function_leaks"`
	FamilyLeaks        int    `json:"family_leaks"`
}

// Audit replays every proposal from its declared generator/config/namespace.
// This checks references, full tables, fingerprints, families, group IDs,
// quotas, selection, rejection statistics and the ledger of discarded data.
// Main audit requires the exact original pilot archives, not caller-supplied
// hashes alone. No solver or learned state is used during this process.
func Audit(ctx context.Context, bundles ...*Bundle) (AuditResult, error) {
	result := AuditResult{SchemaVersion: SchemaVersion}
	if ctx == nil || len(bundles) == 0 {
		return result, fmt.Errorf("audit needs a context and at least one dataset")
	}
	byID := map[string]*Bundle{}
	for _, b := range bundles {
		if b == nil {
			return result, fmt.Errorf("nil dataset")
		}
		if err := b.Config.Validate(); err != nil {
			return result, err
		}
		if byID[b.Config.DatasetID] != nil {
			return result, fmt.Errorf("duplicate dataset_id %s", b.Config.DatasetID)
		}
		byID[b.Config.DatasetID] = b
	}
	for _, b := range bundles {
		// Check retained functions independently of replay/selection. A bug in
		// the generator must not make its own leaky output pass by reproducing it.
		functions, families, groups := map[string]bool{}, map[string]bool{}, map[string]bool{}
		for _, r := range b.Records {
			task, err := tasks.FromSpec(r.Task)
			if err != nil {
				return result, err
			}
			p, err := ir.New(r.Reference)
			if err != nil {
				return result, err
			}
			checked, err := conformance.Check(ctx, p, task)
			if err != nil {
				return result, err
			}
			if checked.Event != verify.Verified {
				return result, fmt.Errorf("reference does not match task %s", task.ID())
			}
			fp, _ := task.FunctionFingerprint()
			family, err := FamilyID(p)
			if err != nil {
				return result, err
			}
			if functions[fp] {
				result.FunctionLeaks++
			}
			if families[family] {
				result.FamilyLeaks++
			}
			if groups[r.GroupID] {
				return result, fmt.Errorf("repeated selected group in %s", b.Config.DatasetID)
			}
			functions[fp], families[family], groups[r.GroupID] = true, true, true
		}
		if result.FunctionLeaks+result.FamilyLeaks > 0 {
			return result, fmt.Errorf("DATA_LEAKAGE within %s", b.Config.DatasetID)
		}
		exclusions := []*Bundle{}
		declared := map[string]bool{}
		for _, e := range b.Exclusions {
			p := byID[e.DatasetID]
			if p == nil || p.Digest() != e.Digest {
				return result, fmt.Errorf("missing or changed pilot exclusion %s", e.DatasetID)
			}
			exclusions = append(exclusions, p)
			declared[e.DatasetID] = true
		}
		if b.Config.Phase == "main" {
			for id, other := range byID {
				if other.Config.Phase == "pilot" && !declared[id] {
					return result, fmt.Errorf("main corpus omitted supplied pilot exclusion %s", id)
				}
			}
		}
		expected, err := construct(ctx, b.Config, exclusions)
		if err != nil {
			return result, err
		}
		if !equalJSON(expected, b) {
			return result, fmt.Errorf("DATASET_AUDIT_FAILED: %s differs from deterministic replay (graphs, tables, provenance, grouping or metadata)", b.Config.DatasetID)
		}
		result.DatasetCount++
		result.TaskCount += len(b.Records)
	}
	// Cross-check retained main identities against every supplied pilot ledger.
	for _, main := range bundles {
		if main.Config.Phase == "main" {
			for _, pilot := range bundles {
				if pilot.Config.Phase == "pilot" {
					functions, families := map[string]bool{}, map[string]bool{}
					for _, v := range pilot.Seen {
						functions[v.Function] = true
						families[v.Family] = true
					}
					for _, r := range main.Records {
						if functions[r.Identity.Function] {
							result.FunctionLeaks++
						}
						if families[r.Identity.Family] {
							result.FamilyLeaks++
						}
					}
				}
			}
		}
	}
	if result.FunctionLeaks+result.FamilyLeaks > 0 {
		return result, fmt.Errorf("DATA_LEAKAGE: %d functions, %d families", result.FunctionLeaks, result.FamilyLeaks)
	}
	result.Status = "PASS"
	result.CheckedTaskInputs = result.TaskCount * 256
	result.ProvenanceReplayed = true
	return result, nil
}
