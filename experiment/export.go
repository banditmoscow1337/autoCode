package experiment

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
)

func WriteCSV(w io.Writer, results []Result) error {
	c := csv.NewWriter(w)
	header := []string{"run_id", "task_id", "variant", "purpose", "semantics_id", "library_manifest_digest", "seed", "status", "reason", "phase", "candidates", "counterexamples", "counters_complete", "expanded_size", "actual_macro_calls", "cpu_ns", "wall_ns", "peak_memory_bytes", "worker_user_cpu_ns", "worker_system_cpu_ns", "supervisor_user_cpu_ns", "supervisor_system_cpu_ns", "cpu_limit_ns", "memory_limit_bytes", "journal_complete", "weight_table_digest"}
	for _, component := range components {
		header = append(header, component+"_cpu_ns")
	}
	if err := c.Write(header); err != nil {
		return err
	}
	for _, r := range results {
		variant, purpose, semantics, library, weights, seed, cpuLimit, memoryLimit := "", "", "", "", "", "", "", ""
		if m := r.Manifest; m != nil {
			variant = m.Variant
			purpose = m.Purpose
			semantics = m.SemanticsID
			library = m.LibraryManifestDigest
			weights = m.WeightTableDigest
			seed = strconv.FormatInt(m.Seed, 10)
			cpuLimit = strconv.FormatInt(m.CPULimits[0].LimitNS, 10)
			memoryLimit = strconv.FormatInt(m.MemoryLimitBytes, 10)
		}
		size := ""
		if r.ExpandedSize != nil {
			size = strconv.Itoa(*r.ExpandedSize)
		}
		row := []string{r.RunID, r.TaskID, variant, purpose, semantics, library, seed, r.Terminal.Status, r.Terminal.Reason, r.Terminal.Phase, strconv.FormatUint(r.Stats.TestedCandidates, 10), strconv.Itoa(r.Stats.Counterexamples), strconv.FormatBool(r.CountersComplete), size, strconv.Itoa(r.MacroCalls), strconv.FormatInt(r.Resources.TotalCPUNS, 10), strconv.FormatInt(r.Resources.WallNS, 10), strconv.FormatInt(r.Resources.PeakMemoryBytes, 10), strconv.FormatInt(r.Resources.WorkerUserNS, 10), strconv.FormatInt(r.Resources.WorkerSystemNS, 10), strconv.FormatInt(r.Resources.SupervisorUserNS, 10), strconv.FormatInt(r.Resources.SupervisorSystemNS, 10), cpuLimit, memoryLimit, strconv.FormatBool(r.JournalComplete), weights}
		for _, component := range components {
			row = append(row, strconv.FormatInt(r.Resources.Costs[component], 10))
		}
		if err := c.Write(row); err != nil {
			return err
		}
	}
	c.Flush()
	return c.Error()
}

// Export writes into an already-created fresh directory, after accounting has
// closed. It never writes solution.json for unaccepted worker candidates.
func Export(dir string, r Result) error {
	write := func(name string, value any) error {
		data, err := json.Marshal(value)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, name), append(data, '\n'), 0644)
	}
	if err := write("result.json", r); err != nil {
		return err
	}
	if r.Manifest != nil {
		if err := write("manifest.json", r.Manifest); err != nil {
			return err
		}
	}
	if r.SearchResult != nil {
		if err := write("search_result.json", r.SearchResult); err != nil {
			return err
		}
	}
	if r.Terminal.Status == Solved {
		if r.Solution == nil {
			return fmt.Errorf("SOLVED without graph")
		}
		if err := write("solution.json", r.Solution); err != nil {
			return err
		}
	}
	f, err := os.Create(filepath.Join(dir, "summary.csv"))
	if err != nil {
		return err
	}
	err = WriteCSV(f, []Result{r})
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}
