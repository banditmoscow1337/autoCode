package training

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/banditmoscow1337/autoCode/internal/strictjson"
	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/tasks"
	"github.com/banditmoscow1337/autoCode/tasks/dataset"
)

// LoadInputs reads the public manifest and only this seed's train tables. The
// full generator/provenance audit belongs to stage 6; it is not repeated here
// because doing so would expose reference solutions to the training pipeline.
func LoadInputs(dir string, seed uint64) (Source, []Input, error) {
	var source Source
	b, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return source, nil, err
	}
	var m dataset.Manifest
	if err = strictjson.Decode(b, &m); err != nil {
		return source, nil, err
	}
	if err = m.Config.Validate(); err != nil {
		return source, nil, err
	}
	if m.SchemaVersion != dataset.SchemaVersion || m.SemanticsID != ir.SemanticsID || m.FamilyVersion != dataset.FamilyVersion || m.ConfigDigest != m.Config.Digest() || !slices.Contains(m.Config.Seeds, seed) {
		return source, nil, fmt.Errorf("invalid public dataset manifest or missing seed")
	}
	source = Source{m.Config.DatasetID, m.Config.Phase, seed, Digest(b), m.BundleDigest, m.ConfigDigest, m.Config.Profiles[0].Count}
	inputs := []Input{}
	seen := map[string]bool{}
	for _, e := range m.Tasks {
		if e.Origin.Split != "train" || e.Origin.Seed != seed {
			continue
		}
		wantPath := fmt.Sprintf("tasks/train/%d/%06d.json", seed, e.Origin.Candidate)
		wantID := fmt.Sprintf("%s/train/%d/%s/%06d", m.Config.Phase, seed, m.Config.DatasetID, e.Origin.Candidate)
		if e.Origin.Candidate < 0 || e.Origin.Candidate >= 1000000 || e.Path != wantPath || e.TaskID != wantID || e.Origin.Namespace != wantID || seen[e.TaskID] {
			return source, nil, fmt.Errorf("invalid or duplicate train entry %s", e.TaskID)
		}
		seen[e.TaskID] = true
		raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(e.Path)))
		if err != nil {
			return source, nil, err
		}
		t, err := tasks.Decode(raw)
		if err != nil {
			return source, nil, err
		}
		fp, _ := t.FunctionFingerprint()
		if t.ID() != e.TaskID || fp != e.Identity.Function || seen[fp] {
			return source, nil, fmt.Errorf("train task identity/fingerprint mismatch or duplicate: %s", e.TaskID)
		}
		seen[fp] = true
		spec, _ := t.Spec()
		inputs = append(inputs, Input{e.Path, fp, spec})
	}
	if len(inputs) != source.TaskCount {
		return source, nil, fmt.Errorf("incomplete train inventory: %d/%d", len(inputs), source.TaskCount)
	}
	return source, inputs, nil
}
