//go:build (linux && amd64) || darwin

package experiment

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/banditmoscow1337/autoCode/search"
)

func config() Config {
	return Config{SchemaVersion: "1.0.0", Variant: "A", Purpose: "online", Seed: 17, CPULimits: []CPUBudget{{"run_total", 5e9}}, MemoryLimitBytes: 512 << 20, WallTimeoutNS: 15e9, PollIntervalNS: 2e6, GoMaxProcs: 1, Search: search.DefaultConfig()}
}
func taskBytes(t *testing.T, name string) []byte {
	t.Helper()
	p, err := os.ReadFile("../examples/tasks/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// A real child process provides OS evidence, rather than mocking a timeout
// into CPU_LIMIT or treating an arbitrary signal as out-of-memory.
func TestWorkerProcess(t *testing.T) {
	if len(os.Args) < 2 || !strings.HasPrefix(os.Args[len(os.Args)-1], "helper-") {
		return
	}
	mode := strings.TrimPrefix(os.Args[len(os.Args)-1], "helper-")
	if mode == "real" || mode == "late-cpu" || mode == "late-wall" {
		if err := Worker(os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		if mode == "real" {
			os.Exit(0)
		}
		if mode == "late-wall" {
			time.Sleep(5 * time.Second)
			os.Exit(0)
		}
	} else {
		var req WorkerRequest
		decoder := json.NewDecoder(os.Stdin)
		if err := decoder.Decode(&req); err != nil {
			os.Exit(3)
		}
		if err := osWorkerLimit(req.Config.CPULimits[0].LimitNS); err != nil {
			os.Exit(4)
		}
		m := newMeter()
		snap, err := m.snapshot("search", false)
		if err != nil {
			os.Exit(5)
		}
		identity, err := osSelfIdentity()
		if err != nil {
			os.Exit(8)
		}
		if mode == "wrong-identity" {
			identity.ProcPID = identity.ParentProcPID
		}
		_ = json.NewEncoder(os.Stdout).Encode(WorkerEvent{SchemaVersion: "1.0.0", Sequence: 1, Event: "WORKER_READY", Snapshot: snap, Identity: &identity})
		var ack map[string]string
		if err := decoder.Decode(&ack); err != nil || ack["command"] != "start" {
			os.Exit(9)
		}
	}
	switch mode {
	case "sleep":
		time.Sleep(5 * time.Second)
	case "crash":
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
	case "malformed":
		fmt.Fprintln(os.Stdout, "not JSON")
		time.Sleep(time.Second)
	case "memory":
		var all [][]byte
		for i := 0; i < 256; i++ {
			b := make([]byte, 1<<20)
			for p := 0; p < len(b); p += 4096 {
				b[p] = 1
			}
			all = append(all, b)
			time.Sleep(time.Millisecond)
		}
		time.Sleep(5 * time.Second)
		runtime.KeepAlive(all)
	case "memory-burst":
		b := make([]byte, 96<<20)
		for i := 0; i < len(b); i += 4096 {
			b[i] = 1
		}
		runtime.KeepAlive(b)
	case "busy", "late-cpu":
		var b [4096]byte
		for {
			sum := sha256.Sum256(b[:])
			b[0] = sum[0]
			runtime.KeepAlive(b)
		}
	default:
		os.Exit(6)
	}
	os.Exit(0)
}

func helperRun(t *testing.T, cfg Config, task, mode string) (Result, []map[string]json.RawMessage) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	r := Run(context.Background(), Options{Config: cfg, TaskJSON: taskBytes(t, task), Executable: exe, WorkerArgs: []string{"-test.run=^TestWorkerProcess$", "--", "helper-" + mode}}, &log)
	t.Logf("mode=%s status=%s phase=%s CPU worker=%d supervisor=%d wall=%d peak=%d detail=%s", mode, r.Terminal.Status, r.Terminal.Phase, r.Resources.WorkerUserNS+r.Resources.WorkerSystemNS, r.Resources.SupervisorUserNS+r.Resources.SupervisorSystemNS, r.Resources.WallNS, r.Resources.PeakMemoryBytes, r.FailureDetail)
	var events []map[string]json.RawMessage
	d := json.NewDecoder(&log)
	terminal := 0
	var seq uint64
	for {
		var e map[string]json.RawMessage
		if err := d.Decode(&e); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		var n uint64
		_ = json.Unmarshal(e["sequence"], &n)
		if n != seq+1 {
			t.Fatal("journal sequence")
		}
		seq = n
		if string(e["event"]) == `"RUN_TERMINAL"` {
			terminal++
		}
		events = append(events, e)
	}
	if terminal != 1 || !r.JournalComplete {
		t.Fatalf("journal terminal=%d complete=%v detail=%s", terminal, r.JournalComplete, r.FailureDetail)
	}
	assertAccounting(t, r)
	return r, events
}
func assertAccounting(t *testing.T, r Result) {
	t.Helper()
	u := r.Resources
	if u.TotalCPUNS != u.WorkerUserNS+u.WorkerSystemNS+u.SupervisorUserNS+u.SupervisorSystemNS || u.Costs.Total() != u.TotalCPUNS || u.WorkerPhases.Total() != u.WorkerUserNS+u.WorkerSystemNS {
		t.Fatalf("CPU mismatch: %+v", u)
	}
	if u.TotalCPUNS < 0 || u.WallNS < 0 || u.PeakMemoryBytes < 0 {
		t.Fatal("negative resource")
	}
	if r.Terminal.Status != Solved && r.Solution != nil {
		t.Fatal("unaccepted solution exposed")
	}
}

func TestRunSolvedExhaustedAndTraining(t *testing.T) {
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	r, events := helperRun(t, config(), "add", "real")
	if r.Terminal.Status != Solved || r.Solution == nil || !r.CountersComplete || r.Stats.TestedCandidates != 451 || *r.ExpandedSize != 1 || r.MacroCalls != 0 {
		t.Fatalf("%+v", r)
	}
	if r.Resources.WorkerUserNS+r.Resources.WorkerSystemNS == 0 || r.Resources.PeakMemoryBytes == 0 || r.Resources.Costs["search"] == 0 {
		t.Fatal("missing resource measurements")
	}
	if len(events) < 6 {
		t.Fatal("missing live phase events")
	}
	var protocolData map[string]any
	raw, _ := os.ReadFile("../protocol/protocol.json")
	_ = json.Unmarshal(raw, &protocolData)
	manifestData := jsonBytes(r.Manifest)
	var fields map[string]any
	_ = json.Unmarshal(manifestData, &fields)
	for _, field := range protocolData["resource_accounting"].(map[string]any)["run_manifest_required_fields"].([]any) {
		if _, ok := fields[field.(string)]; !ok {
			t.Fatal("manifest missing", field)
		}
	}
	cfg := config()
	cfg.Search.MaxOperations = 0
	r, _ = helperRun(t, cfg, "add", "real")
	if r.Terminal.Status != Exhausted || r.Stats.TestedCandidates != 18 {
		t.Fatal(r.Terminal, r.Stats)
	}
	cfg = config()
	cfg.Search.MaxCandidates = 1
	r, _ = helperRun(t, cfg, "add", "real")
	if r.Terminal.Status != Error || r.Terminal.Reason != "WORKER_FAILURE" {
		t.Fatal("engineering limit must not claim exhaustion", r.Terminal)
	}
	cfg = config()
	cfg.Purpose = "training"
	r, _ = helperRun(t, cfg, "add", "real")
	if r.Terminal.Status != Solved || r.Resources.Costs["training"] != r.Resources.TotalCPUNS || r.Resources.Costs["search"] != 0 {
		t.Fatal("training double charged", r)
	}
}

func TestRealResourceStops(t *testing.T) {
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	cfg := config()
	cfg.CPULimits[0].LimitNS = 150e6
	r, _ := helperRun(t, cfg, "add", "busy")
	if r.Terminal.Status != CPULimit || r.Terminal.Observed < r.Terminal.Limit || r.CountersComplete {
		t.Fatal(r.Terminal, r.FailureDetail)
	}
	if r.Terminal.ObservationPoint != "live_poll" {
		t.Fatal("CPU polling did not stop the live worker", r.Terminal)
	}
	cfg = config()
	cfg.MemoryLimitBytes = 64 << 20
	r, _ = helperRun(t, cfg, "add", "memory")
	if r.Terminal.Status != MemoryLimit || r.Resources.PeakMemoryBytes < cfg.MemoryLimitBytes {
		t.Fatal(r.Terminal, r.FailureDetail)
	}
	if r.Terminal.ObservationPoint != "live_poll" && r.Terminal.ObservationPoint != "worker_ready" {
		t.Fatal("RSS control failed to stop live worker", r.Terminal)
	}
	cfg.PollIntervalNS = 100e6
	r, _ = helperRun(t, cfg, "add", "memory-burst")
	if r.Terminal.Status != MemoryLimit || r.Resources.PeakMemoryBytes < cfg.MemoryLimitBytes {
		t.Fatal("missed short-lived peak", r.Terminal, r.FailureDetail)
	}
	cfg = config()
	cfg.WallTimeoutNS = 150e6
	r, _ = helperRun(t, cfg, "add", "sleep")
	if r.Terminal.Status != Error || r.Terminal.Reason != "EXTERNAL_WALL_TIMEOUT" || r.Resources.TotalCPUNS >= cfg.CPULimits[0].LimitNS {
		t.Fatal("wall is not CPU", r.Terminal)
	}
	for _, mode := range []string{"crash", "malformed", "wrong-identity"} {
		r, _ = helperRun(t, config(), "add", mode)
		if r.Terminal.Status != Error || r.Terminal.Reason != "WORKER_FAILURE" {
			t.Fatal(mode, r.Terminal)
		}
	}
}

func TestLatePositiveNeverOverridesResourceStop(t *testing.T) {
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	for _, mode := range []string{"late-cpu", "late-wall"} {
		cfg := config()
		want := CPULimit
		if mode == "late-cpu" {
			cfg.CPULimits[0].LimitNS = 300e6
		} else {
			cfg.WallTimeoutNS = 300e6
			want = Error
		}
		r, _ := helperRun(t, cfg, "constant7", mode)
		if r.Terminal.Status != want || r.Solution != nil || r.SearchResult == nil || r.SearchResult.Outcome != search.Found {
			t.Fatalf("mode=%s status=%+v detail=%s", mode, r.Terminal, r.FailureDetail)
		}
	}
}

func TestInvalidTaskConfigAndJournal(t *testing.T) {
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	exe, _ := os.Executable()
	for _, raw := range [][]byte{nil, []byte(`{}`), []byte(`null`)} {
		var log bytes.Buffer
		r := Run(context.Background(), Options{Config: config(), TaskJSON: raw, Executable: exe}, &log)
		if r.Terminal.Status != Error || r.Terminal.Reason != "INVALID_TASK" || r.CountersComplete {
			t.Fatal(r)
		}
		assertAccounting(t, r)
	}
	cfg := config()
	cfg.MemoryLimitBytes = 0
	var log bytes.Buffer
	r := Run(context.Background(), Options{Config: cfg}, &log)
	if r.Terminal.Reason != "INVALID_RUN_CONFIGURATION" {
		t.Fatal(r.Terminal)
	}
	r = Run(context.Background(), Options{Config: config(), TaskJSON: taskBytes(t, "add"), Executable: exe}, badWriter{})
	if r.Terminal.Status != Error || r.JournalComplete {
		t.Fatal("ignored journal failure")
	}
	r = Run(nil, Options{}, nil)
	if r.Terminal.Status != Error {
		t.Fatal("nil inputs")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	log.Reset()
	r = Run(ctx, Options{Config: config(), TaskJSON: taskBytes(t, "add"), Executable: exe}, &log)
	if r.Terminal.Status != Error || r.Terminal.Reason != "WORKER_FAILURE" {
		t.Fatal(r.Terminal)
	}
}

type badWriter struct{}

func (badWriter) Write([]byte) (int, error) { return 0, errors.New("injected writer failure") }

func TestCSVAndArtifactSafety(t *testing.T) {
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	solved, _ := helperRun(t, config(), "add", "real")
	cfg := config()
	cfg.Search.MaxOperations = 0
	exhausted, _ := helperRun(t, cfg, "add", "real")
	for _, r := range []Result{solved, exhausted} {
		dir := t.TempDir()
		if err := Export(dir, r); err != nil {
			t.Fatal(err)
		}
		_, err := os.Stat(filepath.Join(dir, "solution.json"))
		if (r.Terminal.Status == Solved) != (err == nil) {
			t.Fatal("solution artifact acceptance")
		}
	}
	var out bytes.Buffer
	if err := WriteCSV(&out, []Result{solved, exhausted}); err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(&out).ReadAll()
	if err != nil || len(rows) != 3 {
		t.Fatal(rows, err)
	}
	if rows[1][7] != Solved || rows[2][7] != Exhausted {
		t.Fatal("unsuccessful run disappeared")
	}
	if err := WriteCSV(badWriter{}, []Result{solved}); err == nil {
		t.Fatal("ignored CSV error")
	}
}

func TestStrictConfigurationAndCollectors(t *testing.T) {
	data, err := json.Marshal(config())
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := DecodeConfig(data)
	if err != nil || cfg.Seed != 17 {
		t.Fatal(cfg, err)
	}
	for _, bad := range []string{`{}`, strings.Replace(string(data), `"variant":"A"`, `"variant":"B"`, 1), strings.Replace(string(data), `"seed":17`, `"seed":17,"seed":18`, 1), strings.Replace(string(data), `"memory_limit_bytes":536870912`, `"memory_limit_bytes":0`, 1), strings.Replace(string(data), `"run_total"`, `"search_only"`, 1)} {
		if _, err := DecodeConfig([]byte(bad)); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	c := zeroCosts()
	c["training"] = int64(^uint64(0) >> 1)
	c["mining"] = 1
	if c.Total() != -1 {
		t.Fatal("overflow wrapped")
	}
}
