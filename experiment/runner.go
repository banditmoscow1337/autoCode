package experiment

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/protocol"
	"github.com/banditmoscow1337/autoCode/search"
	"github.com/banditmoscow1337/autoCode/tasks"
	"github.com/banditmoscow1337/autoCode/verify"
)

// Only one worker runs at a time in a supervisor process. Use a dedicated CLI
// process for measurements: unrelated goroutines would also consume its CPU.
var runMutex sync.Mutex

type Options struct {
	Config             Config
	TaskJSON           []byte
	Executable         string
	WorkerArgs         []string
	InputFailureReason string
	InputFailureDetail string
}
type supervisor struct {
	options           Options
	result            Result
	log               *journal
	start             time.Time
	base              usage
	task              *tasks.Task
	last              WorkerEvent
	worker            usage
	workerSeenCPU     int64
	peak              int64
	process           *os.Process
	journalOK         bool
	workerResultSeen  bool
	workerProtocolErr error
	identity          *ProcessIdentity
	parentIdentity    ProcessIdentity
	input             *os.File
}

func Run(ctx context.Context, options Options, events io.Writer) Result {
	runMutex.Lock()
	defer runMutex.Unlock()
	start := time.Now()
	base, baseErr := osUsage()
	options.Config = options.Config.Clone()
	options.TaskJSON = append([]byte(nil), options.TaskJSON...)
	options.WorkerArgs = append([]string(nil), options.WorkerArgs...)
	var random [8]byte
	_, randErr := rand.Read(random[:])
	id := start.UTC().Format("20060102T150405.000000000Z") + "-" + hex.EncodeToString(random[:])
	s := &supervisor{options: options, start: start, base: base, journalOK: true}
	if events == nil {
		s.journalOK = false
	}
	s.result = Result{SchemaVersion: "1.0.0", RunID: id, TaskID: "unresolved:" + digest(options.TaskJSON)[:12], WorkerExitCode: -1}
	s.log = newJournal(events, id, start)
	if baseErr != nil {
		s.fail("INVALID_RUN_CONFIGURATION", baseErr)
	} else if randErr != nil {
		s.fail("INTERNAL_ERROR", randErr)
	} else if ctx == nil || events == nil {
		s.fail("INVALID_RUN_CONFIGURATION", fmt.Errorf("context and journal required"))
	} else {
		s.execute(ctx)
	}
	s.seal()
	s.result.JournalComplete = s.journalOK && s.log.err == nil
	return s.result
}
func (s *supervisor) phase() string {
	if s.last.Snapshot.Phase != "" {
		return s.last.Snapshot.Phase
	}
	return "online_overhead"
}
func (s *supervisor) latch(stop Stop) {
	if s.result.Terminal.Status != "" {
		return
	}
	if err := s.log.write("RUN_TERMINAL", stop); err != nil {
		s.journalOK = false
		stop = Stop{Status: Error, Phase: s.phase(), Reason: "INTERNAL_ERROR"}
		s.result.FailureDetail = "journal: " + err.Error()
	}
	s.result.Terminal = stop
}
func (s *supervisor) fail(reason string, err error) {
	if err != nil {
		s.result.FailureDetail = err.Error()
	}
	s.latch(Stop{Status: Error, Phase: s.phase(), Reason: reason})
}
func (s *supervisor) kill() {
	if s.process != nil {
		_ = s.process.Kill()
	}
}
func (s *supervisor) parentUsage() (usage, error) {
	u, err := osUsage()
	if err != nil {
		return u, err
	}
	u.user -= s.base.user
	u.system -= s.base.system
	if u.user < 0 || u.system < 0 {
		return u, fmt.Errorf("supervisor CPU went backwards")
	}
	return u, nil
}

// Order at a common observation point is CPU, memory, wall. Once latched, the
// terminal event is immutable even if a verified worker result arrives later.
func (s *supervisor) limits(cpu, peak int64, point string) bool {
	if s.result.Terminal.Status != "" {
		return true
	}
	cfg := s.options.Config
	if cpu >= cfg.CPULimits[0].LimitNS {
		s.latch(Stop{ObservationPoint: point, Status: CPULimit, Phase: s.phase(), Scope: "run_total", Limit: cfg.CPULimits[0].LimitNS, Observed: cpu, Evidence: "OS process CPU; supervisor self plus worker counted once"})
	} else if peak >= cfg.MemoryLimitBytes {
		s.latch(Stop{ObservationPoint: point, Status: MemoryLimit, Phase: s.phase(), Scope: "worker_peak_rss", Limit: cfg.MemoryLimitBytes, Observed: peak, Evidence: "kernel worker RSS high-water observation"})
	} else if time.Since(s.start).Nanoseconds() >= cfg.WallTimeoutNS {
		s.latch(Stop{Status: Error, Phase: s.phase(), Reason: "EXTERNAL_WALL_TIMEOUT", Scope: "run_wall", Limit: cfg.WallTimeoutNS, Observed: time.Since(s.start).Nanoseconds()})
	}
	return s.result.Terminal.Status != ""
}

func (s *supervisor) execute(ctx context.Context) {
	task, taskErr := tasks.Decode(s.options.TaskJSON)
	if taskErr == nil {
		s.task = task
		s.result.TaskID = task.ID()
	}
	if s.options.InputFailureReason != "" {
		s.fail(s.options.InputFailureReason, fmt.Errorf("%s", s.options.InputFailureDetail))
		return
	}
	if err := s.options.Config.Validate(); err != nil {
		s.fail("INVALID_RUN_CONFIGURATION", err)
		return
	}
	if err := protocol.Validate(); err != nil {
		s.fail("INVALID_PROTOCOL", err)
		return
	}
	if taskErr != nil {
		s.fail("INVALID_TASK", taskErr)
		return
	}
	hardware, err := osHardware(s.options.Executable, s.options.Config.GoMaxProcs)
	if err != nil {
		s.fail("INVALID_RUN_CONFIGURATION", err)
		return
	}
	s.parentIdentity, err = osSelfIdentity()
	if err != nil {
		s.fail("INVALID_RUN_CONFIGURATION", err)
		return
	}
	s.result.Manifest = makeManifest(s.result.RunID, s.options.Config, task, s.options.TaskJSON, hardware)
	if err = s.log.write("RUN_STARTED", s.result.Manifest); err != nil {
		s.fail("INTERNAL_ERROR", err)
		return
	}
	p, err := s.parentUsage()
	if err != nil {
		s.fail("INTERNAL_ERROR", err)
		return
	}
	if s.limits(p.cpu(), 0, "pre_worker") {
		return
	}
	if err := ctx.Err(); err != nil {
		s.fail("WORKER_FAILURE", err)
		return
	}
	request := jsonBytes(WorkerRequest{s.options.Config, s.options.TaskJSON})
	if len(request) > 2<<20 {
		s.fail("INVALID_RUN_CONFIGURATION", fmt.Errorf("worker request exceeds 2 MiB transport limit"))
		return
	}
	args := s.options.WorkerArgs
	if len(args) == 0 {
		args = []string{"_worker"}
	}
	cmd := exec.Command(s.options.Executable, args...)
	cmd.WaitDelay = time.Second
	cmd.Env = append(os.Environ(), "GOMAXPROCS=1")
	inputReader, inputWriter, err := os.Pipe()
	if err != nil {
		s.fail("WORKER_FAILURE", err)
		return
	}
	defer inputWriter.Close()
	defer inputReader.Close()
	cmd.Stdin = inputReader
	s.input = inputWriter
	reader, writer, err := os.Pipe()
	if err != nil {
		s.fail("WORKER_FAILURE", err)
		return
	}
	defer reader.Close()
	cmd.Stdout = writer
	stderr := &cappedBuffer{limit: 64 << 10}
	cmd.Stderr = stderr
	if err = cmd.Start(); err != nil {
		writer.Close()
		s.fail("WORKER_FAILURE", err)
		return
	}
	s.process = cmd.Process
	writer.Close()
	inputReader.Close()
	if _, err := inputWriter.Write(append(request, '\n')); err != nil {
		s.fail("WORKER_FAILURE", err)
		s.kill()
	}
	type decoded struct {
		event WorkerEvent
		err   error
	}
	wire := make(chan decoded, 32)
	go func() {
		defer close(wire)
		scanner := bufio.NewScanner(reader)
		scanner.Buffer(make([]byte, 64<<10), 64<<20)
		for scanner.Scan() {
			var event WorkerEvent
			d := json.NewDecoder(bytes.NewReader(scanner.Bytes()))
			d.DisallowUnknownFields()
			err := d.Decode(&event)
			if err == nil {
				var trailing any
				if d.Decode(&trailing) != io.EOF {
					err = fmt.Errorf("trailing worker JSON")
				}
			}
			wire <- decoded{event, err}
			if err != nil {
				return
			}
		}
		if err := scanner.Err(); err != nil {
			wire <- decoded{err: err}
		}
	}()
	wait := make(chan error, 1)
	go func() { wait <- cmd.Wait() }()
	ticker := time.NewTicker(time.Duration(s.options.Config.PollIntervalNS))
	defer ticker.Stop()
	timer := time.NewTimer(time.Duration(max(int64(1), s.options.Config.WallTimeoutNS-time.Since(s.start).Nanoseconds())))
	defer timer.Stop()
	done := ctx.Done()
	var waitErr error
	for wait != nil || wire != nil {
		select {
		case message, ok := <-wire:
			if !ok {
				wire = nil
				continue
			}
			if message.err != nil {
				s.workerProtocolErr = message.err
				s.fail("WORKER_FAILURE", message.err)
				s.kill()
				continue
			}
			if s.workerProtocolErr != nil {
				continue
			}
			if err := s.consume(message.event); err != nil {
				s.workerProtocolErr = err
				s.fail("WORKER_FAILURE", err)
				s.kill()
			}
		case waitErr = <-wait:
			wait = nil
			u, signal, err := osExit(cmd.ProcessState)
			if err != nil {
				s.fail("WORKER_FAILURE", err)
			} else {
				s.worker = u
				s.peak = max(s.peak, u.peak)
				s.result.WorkerSignal = signal
				s.result.WorkerExitCode = cmd.ProcessState.ExitCode()
			}
		case <-ticker.C:
			if wait == nil {
				continue
			}
			var cpu, peak int64
			var err error
			if s.identity != nil {
				cpu, peak, err = osObserve(*s.identity, hardware.ClockTicksPerSecond)
			}
			if err == nil {
				s.workerSeenCPU = max(s.workerSeenCPU, cpu)
				s.peak = max(s.peak, peak)
			} else if !errors.Is(err, os.ErrNotExist) {
				s.fail("INTERNAL_ERROR", err)
				s.kill()
			}
			// A short-lived/exiting process may no longer expose procfs fields.
			// Final Wait rusage remains mandatory before acceptance.
			parent, e := s.parentUsage()
			if e != nil {
				s.fail("INTERNAL_ERROR", e)
				s.kill()
				continue
			}
			observation := struct {
				WorkerCPUNS     int64  `json:"worker_cpu_ns"`
				SupervisorCPUNS int64  `json:"supervisor_cpu_ns"`
				PeakRSS         int64  `json:"worker_peak_rss_bytes"`
				ReadError       string `json:"collector_read_error,omitempty"`
			}{s.workerSeenCPU, parent.cpu(), s.peak, ""}
			if err != nil {
				observation.ReadError = err.Error()
			}
			if e = s.log.write("RESOURCE_SAMPLE", observation); e != nil {
				s.fail("INTERNAL_ERROR", e)
			}
			if s.limits(parent.cpu()+s.workerSeenCPU, s.peak, "live_poll") {
				s.kill()
			}
		case <-timer.C:
			s.latch(Stop{Status: Error, Phase: s.phase(), Reason: "EXTERNAL_WALL_TIMEOUT", Scope: "run_wall", Limit: s.options.Config.WallTimeoutNS, Observed: time.Since(s.start).Nanoseconds()})
			s.kill()
			_ = reader.Close()
		case <-done:
			done = nil
			s.fail("WORKER_FAILURE", fmt.Errorf("external cancellation: %w", ctx.Err()))
			s.kill()
			_ = reader.Close()
		}
	}
	s.result.WorkerStderr = stderr.String()
	if s.result.Terminal.Status == "" && waitErr != nil {
		// First give positive resource evidence precedence over unknown death.
		p, err := s.parentUsage()
		if err != nil {
			s.fail("INTERNAL_ERROR", err)
		} else if !s.limits(p.cpu()+s.worker.cpu(), s.peak, "worker_exit") {
			s.fail("WORKER_FAILURE", waitErr)
		}
	}
}

func (s *supervisor) consume(e WorkerEvent) error {
	if e.SchemaVersion != "1.0.0" || e.Sequence != s.last.Sequence+1 || s.workerResultSeen {
		return fmt.Errorf("invalid worker event ordering")
	}
	if e.Snapshot.UserNS < s.last.Snapshot.UserNS || e.Snapshot.SystemNS < s.last.Snapshot.SystemNS || e.Snapshot.PeakRSSBytes < 0 || e.Snapshot.WallNS < s.last.Snapshot.WallNS || e.Snapshot.UserNS > int64(^uint64(0)>>1)-e.Snapshot.SystemNS {
		return fmt.Errorf("invalid resource snapshot")
	}
	if e.Snapshot.Phase != "search" && e.Snapshot.Phase != "counterexample_checks" && e.Snapshot.Phase != "online_overhead" {
		return fmt.Errorf("invalid active phase")
	}
	if len(e.Snapshot.PhaseCPU) != len(components) || e.Snapshot.PhaseCPU.Total() != e.Snapshot.CPU() {
		return fmt.Errorf("phase CPU does not reconcile")
	}
	for _, name := range components {
		if _, ok := e.Snapshot.PhaseCPU[name]; !ok {
			return fmt.Errorf("missing phase component")
		}
		if e.Snapshot.PhaseCPU[name] < s.last.Snapshot.PhaseCPU[name] {
			return fmt.Errorf("phase CPU decreased")
		}
	}
	if e.Stats.TestedCandidates < s.last.Stats.TestedCandidates || e.Stats.Counterexamples < s.last.Stats.Counterexamples {
		return fmt.Errorf("counters decreased")
	}
	if s.last.Sequence == 0 && e.Event != "WORKER_READY" {
		return fmt.Errorf("worker identity handshake required")
	}
	if e.Event == "WORKER_READY" {
		if e.Sequence != 1 || e.Identity == nil {
			return fmt.Errorf("missing worker identity")
		}
		if err := osVerifyIdentity(*e.Identity, s.parentIdentity, s.process.Pid); err != nil {
			return err
		}
		s.identity = e.Identity
		s.result.Manifest.WorkerIdentity = e.Identity
	}
	switch e.Event {
	case "WORKER_READY", "SEARCH_STARTED", "SEARCH_PROGRESS", "CHECK_STARTED", "SEARCH_FINISHED", "CANDIDATE_INVALID", verify.Refuted, verify.Verified:
	case "WORKER_RESULT":
		if e.SearchResult == nil || e.SearchResult.Stats != e.Stats {
			return fmt.Errorf("missing search result or mismatched counters")
		}
		s.workerResultSeen = true
		s.result.SearchResult = e.SearchResult
		s.result.CountersComplete = true
	default:
		return fmt.Errorf("unknown worker event %q", e.Event)
	}
	s.last = e
	s.result.Stats = e.Stats
	s.peak = max(s.peak, e.Snapshot.PeakRSSBytes)
	if err := s.log.write(e.Event, e); err != nil {
		return err
	}
	if e.Event == "WORKER_READY" {
		if err := s.log.write("WORKER_IDENTITY_CONFIRMED", s.identity); err != nil {
			return err
		}
		parent, err := s.parentUsage()
		if err != nil {
			return err
		}
		if s.limits(parent.cpu()+e.Snapshot.CPU(), s.peak, "worker_ready") {
			s.kill()
			return nil
		}
		if err := json.NewEncoder(s.input).Encode(struct {
			Command string `json:"command"`
		}{"start"}); err != nil {
			return err
		}
	}
	if e.FailureReason != "" {
		switch e.FailureReason {
		case "INVALID_CANDIDATE", "INVALID_TASK", "VERIFIER_INCONCLUSIVE", "INVALID_RUN_CONFIGURATION", "INTERNAL_ERROR":
		default:
			return fmt.Errorf("unknown worker failure reason")
		}
		s.fail(e.FailureReason, fmt.Errorf("%s", e.Failure))
		s.kill()
	}
	return nil
}

func (s *supervisor) validateAnswer() error {
	r := s.result.SearchResult
	if !s.workerResultSeen || r == nil || s.result.WorkerExitCode != 0 || s.last.Failure != "" {
		return fmt.Errorf("worker did not finish a successful result: %s", s.last.Failure)
	}
	m := s.result.Manifest
	if r.TaskID != m.TaskID || r.TaskDigest != m.TaskManifestDigest || r.SemanticsID != ir.SemanticsID || !reflect.DeepEqual(r.Config, m.Config.Search) || r.Stats != s.result.Stats {
		return fmt.Errorf("worker result identity/counters mismatch")
	}
	if r.Outcome == search.Found {
		if r.Solution == nil || len(r.Checks) == 0 {
			return fmt.Errorf("missing positive candidate")
		}
		p, err := ir.New(*r.Solution)
		if err != nil {
			return err
		}
		if err = p.CheckSize(); err != nil {
			return err
		}
		if m.Config.Search.CheckProgram(p) != nil || p.LibraryDigest() != m.LibraryManifestDigest {
			return fmt.Errorf("solution outside declared grammar")
		}
		check := r.Checks[len(r.Checks)-1].Verification
		if check.Event != verify.Verified || check.CheckedInputs != 256 || check.EngineAgreementCheckedInputs != 256 || check.Counterexample != nil || check.CandidateID != p.StructuralHash() || check.TaskDigest != m.TaskManifestDigest || check.TaskID != m.TaskID || check.ExpandedSize != p.ExpandedSize() || check.SchemaVersion != "1.0.0" || check.SemanticsID != ir.SemanticsID {
			return fmt.Errorf("incomplete final verification")
		}
	} else if r.Outcome != search.Complete {
		return fmt.Errorf("engineering stop is not exhaustion: %s %s", r.Outcome, r.Reason)
	}
	return nil
}

func (s *supervisor) seal() {
	var answerErr error
	if s.result.Terminal.Status == "" {
		answerErr = s.validateAnswer()
	}
	parent, err := s.parentUsage()
	if err != nil {
		s.fail("INTERNAL_ERROR", err)
	}
	phases := zeroCosts()
	for k, v := range s.last.Snapshot.PhaseCPU {
		phases[k] = v
	}
	tail := s.worker.cpu() - s.last.Snapshot.CPU()
	if tail < 0 {
		s.fail("INTERNAL_ERROR", fmt.Errorf("worker accounting exceeds Wait CPU"))
		tail = 0
	}
	phases[s.phase()] += tail
	s.result.WorkerTailCPUNS = tail
	s.result.WorkerTailPhase = s.phase()
	costs := zeroCosts()
	for k, v := range phases {
		costs[k] = v
	}
	costs["online_overhead"] += parent.cpu()
	if s.options.Config.Purpose == "training" || s.options.Config.Purpose == "selection" {
		total := costs.Total()
		costs = zeroCosts()
		costs[s.options.Config.Purpose] = total
	}
	total := s.worker.cpu() + parent.cpu()
	s.result.Resources = Resource{WorkerUserNS: s.worker.user, WorkerSystemNS: s.worker.system, SupervisorUserNS: parent.user, SupervisorSystemNS: parent.system, TotalCPUNS: total, WallNS: time.Since(s.start).Nanoseconds(), PeakMemoryBytes: s.peak, Costs: costs, WorkerPhases: phases}
	if costs.Total() != total {
		s.fail("INTERNAL_ERROR", fmt.Errorf("lifecycle CPU does not reconcile"))
	}
	if s.options.Config.Validate() == nil {
		s.result.Resources.CPULimitOvershootNS = max(int64(0), total-s.options.Config.CPULimits[0].LimitNS)
		s.result.Resources.MemoryOvershootBytes = max(int64(0), s.peak-s.options.Config.MemoryLimitBytes)
		if s.result.Terminal.Status == "" {
			s.limits(total, s.peak, "final_acceptance")
		}
	}
	if s.result.Terminal.Status == "" {
		if answerErr != nil {
			s.fail("WORKER_FAILURE", answerErr)
		} else if s.result.SearchResult.Outcome == search.Found {
			s.latch(Stop{Status: Solved, Phase: "final_verification"})
			if s.result.Terminal.Status == Solved {
				s.result.Solution = s.result.SearchResult.Solution
				p, _ := ir.New(*s.result.Solution)
				size := p.ExpandedSize()
				s.result.ExpandedSize = &size
				for i := 0; i < p.Compact().Len(); i++ {
					n, _ := p.Compact().Node(i)
					if n.Opcode() == ir.Call {
						s.result.MacroCalls++
					}
				}
			}
		} else {
			s.latch(Stop{Status: Exhausted, Phase: "search"})
		}
	}
	if err := s.log.write("RUN_ACCOUNTED", struct {
		Resources           Resource `json:"resources"`
		CountersComplete    bool     `json:"counters_complete"`
		PhaseTailNS         int64    `json:"phase_tail_cpu_ns"`
		PhaseTailAssignment string   `json:"phase_tail_assigned_to"`
	}{s.result.Resources, s.result.CountersComplete, tail, s.phase()}); err != nil {
		s.journalOK = false
		s.result.FailureDetail = "journal: " + err.Error()
	}
}

type cappedBuffer struct {
	buffer bytes.Buffer
	limit  int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if b.buffer.Len() < b.limit {
		_, _ = b.buffer.Write(p[:min(len(p), b.limit-b.buffer.Len())])
	}
	return n, nil
}
func (b *cappedBuffer) String() string { return strings.TrimSpace(b.buffer.String()) }
