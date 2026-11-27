package dataset

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/banditmoscow1337/autoCode/internal/strictjson"
	"github.com/banditmoscow1337/autoCode/tasks"
)

type Entry struct {
	TaskID             string   `json:"task_id"`
	Path               string   `json:"path"`
	Origin             Origin   `json:"origin"`
	Identity           Identity `json:"identity"`
	GroupID            string   `json:"group_id"`
	StructuralHash     string   `json:"structural_hash"`
	ExpandedOperations int      `json:"expanded_operations"`
	Depth              int      `json:"depth"`
}
type Manifest struct {
	SchemaVersion string      `json:"schema_version"`
	SemanticsID   string      `json:"semantics_id"`
	FamilyVersion string      `json:"family_version"`
	Config        Config      `json:"config"`
	ConfigDigest  string      `json:"config_digest"`
	BundleDigest  string      `json:"bundle_digest"`
	Exclusions    []Exclusion `json:"exclusions"`
	PoolStats     []PoolStats `json:"pool_stats"`
	Tasks         []Entry     `json:"tasks"`
}

func taskPath(c Config, r Record) (string, error) {
	validSplit, validSeed := false, false
	for _, s := range splitOrder {
		if r.Origin.Split == s {
			validSplit = true
		}
	}
	for _, s := range c.Seeds {
		if r.Origin.Seed == s {
			validSeed = true
		}
	}
	if !validSplit || !validSeed || r.Origin.Candidate < 0 || r.Origin.Candidate >= 1000000 {
		return "", fmt.Errorf("invalid task origin")
	}
	if r.Origin.Namespace != namespace(c, Profile{Split: r.Origin.Split}, r.Origin.Seed, r.Origin.Candidate) || r.Task.TaskID != r.Origin.Namespace {
		return "", fmt.Errorf("task_id/namespace mismatch")
	}
	return fmt.Sprintf("tasks/%s/%d/%06d.json", r.Origin.Split, r.Origin.Seed, r.Origin.Candidate), nil
}
func publicManifest(b *Bundle) (Manifest, error) {
	if b == nil {
		return Manifest{}, fmt.Errorf("nil dataset")
	}
	if err := b.Config.Validate(); err != nil {
		return Manifest{}, err
	}
	m := Manifest{SchemaVersion: b.SchemaVersion, SemanticsID: b.SemanticsID, FamilyVersion: b.FamilyVersion, Config: b.Config, ConfigDigest: b.ConfigDigest, BundleDigest: b.Digest(), Exclusions: b.Exclusions, PoolStats: b.PoolStats, Tasks: []Entry{}}
	seen := map[string]bool{}
	for _, r := range b.Records {
		path, err := taskPath(b.Config, r)
		if err != nil {
			return m, err
		}
		if seen[path] {
			return m, fmt.Errorf("duplicate exported path %s", path)
		}
		seen[path] = true
		m.Tasks = append(m.Tasks, Entry{r.Task.TaskID, path, r.Origin, r.Identity, r.GroupID, r.StructuralHash, r.ExpandedOperations, r.Depth})
	}
	return m, nil
}
func writeJSON(path string, value any, mode fs.FileMode) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), mode)
}
func writeJSONGz(path string, value any, mode fs.FileMode) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	zw.ModTime = time.Time{}
	if _, err = zw.Write(append(data, '\n')); err != nil {
		_ = zw.Close()
		return err
	}
	if err = zw.Close(); err != nil {
		return err
	}
	return os.WriteFile(path, buf.Bytes(), mode)
}
func readBundleBytes(dir string) ([]byte, error) {
	compressed, err := os.ReadFile(filepath.Join(dir, "private", "bundle.json.gz"))
	if err == nil {
		zr, err := gzip.NewReader(bytes.NewReader(compressed))
		if err != nil {
			return nil, err
		}
		data, readErr := io.ReadAll(zr)
		closeErr := zr.Close()
		if readErr != nil {
			return nil, readErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
		return data, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return os.ReadFile(filepath.Join(dir, "private", "bundle.json"))
}

// Write writes an already generated/audited bundle to a NEW directory. The
// completion manifest is written last. Failed exports cannot look complete.
func Write(dir string, b *Bundle) error {
	m, err := publicManifest(b)
	if err != nil {
		return err
	}
	if err = os.Mkdir(dir, 0755); err != nil {
		return err
	}
	if err = os.Mkdir(filepath.Join(dir, "private"), 0700); err != nil {
		return err
	}
	if err = writeJSONGz(filepath.Join(dir, "private", "bundle.json.gz"), b, 0600); err != nil {
		return err
	}
	for i, r := range b.Records {
		path := filepath.Join(dir, filepath.FromSlash(m.Tasks[i].Path))
		if err = os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return err
		}
		if err = writeJSON(path, r.Task, 0644); err != nil {
			return err
		}
	}
	return writeJSON(filepath.Join(dir, "manifest.json"), m, 0644)
}

// Read checks both views, exact inventory and strict JSON. Audit must still be
// called to verify semantics and provenance; hashes alone are not validation.
func Read(dir string) (*Bundle, error) {
	data, err := readBundleBytes(dir)
	if err != nil {
		return nil, err
	}
	var b Bundle
	if err = strictjson.Decode(data, &b); err != nil {
		return nil, err
	}
	expected, err := publicManifest(&b)
	if err != nil {
		return nil, err
	}
	data, err = os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, err
	}
	var manifest Manifest
	if err = strictjson.Decode(data, &manifest); err != nil {
		return nil, err
	}
	if !equalJSON(expected, manifest) {
		return nil, fmt.Errorf("manifest does not match private bundle")
	}
	want := map[string]bool{}
	for i, entry := range manifest.Tasks {
		want[entry.Path] = true
		data, err = os.ReadFile(filepath.Join(dir, filepath.FromSlash(entry.Path)))
		if err != nil {
			return nil, err
		}
		t, err := tasks.Decode(data)
		if err != nil {
			return nil, err
		}
		spec, _ := t.Spec()
		if !equalJSON(spec, b.Records[i].Task) {
			return nil, fmt.Errorf("exported task changed: %s", entry.Path)
		}
	}
	err = filepath.WalkDir(filepath.Join(dir, "tasks"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() || !want[filepath.ToSlash(rel)] {
			return fmt.Errorf("unexpected task file %s", strconv.Quote(rel))
		}
		delete(want, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(want) != 0 {
		return nil, fmt.Errorf("incomplete task inventory")
	}
	return &b, nil
}
