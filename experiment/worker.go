package experiment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime"
	"time"

	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/search"
	"github.com/banditmoscow1337/autoCode/tasks"
	"github.com/banditmoscow1337/autoCode/verify"
)

type meter struct {
	phase string
	last  int64
	costs Costs
	start time.Time
}

func newMeter() *meter {
	return &meter{phase: "online_overhead", costs: zeroCosts(), start: time.Now()}
}
func (m *meter) snapshot(next string, verified bool) (Snapshot, error) {
	u, err := osUsage()
	if err != nil {
		return Snapshot{}, err
	}
	if u.cpu() < m.last {
		return Snapshot{}, fmt.Errorf("CPU counter moved backwards")
	}
	phase := m.phase
	if verified {
		if phase != "counterexample_checks" {
			return Snapshot{}, fmt.Errorf("verification outside check phase")
		}
		phase = "final_verification"
	}
	m.costs[phase] += u.cpu() - m.last
	m.last = u.cpu()
	if next != "" {
		m.phase = next
	}
	copy := zeroCosts()
	for k, v := range m.costs {
		copy[k] = v
	}
	return Snapshot{UserNS: u.user, SystemNS: u.system, PeakRSSBytes: u.peak, WallNS: time.Since(m.start).Nanoseconds(), Phase: m.phase, PhaseCPU: copy}, nil
}

// Worker runs only this project's search and in-process checker. It never
// launches children. The supervisor owns terminal decisions, including when
// this process exits after a provisional positive verification.
func Worker(in io.Reader, out io.Writer) error {
	var request WorkerRequest
	d := json.NewDecoder(io.LimitReader(in, 2<<20))
	d.DisallowUnknownFields()
	if err := d.Decode(&request); err != nil {
		return err
	}
	if err := request.Config.Validate(); err != nil {
		return err
	}
	if err := osWorkerLimit(request.Config.CPULimits[0].LimitNS); err != nil {
		return err
	}
	runtime.GOMAXPROCS(request.Config.GoMaxProcs)
	task, err := tasks.Decode(request.TaskJSON)
	if err != nil {
		return err
	}
	m := newMeter()
	encoder := json.NewEncoder(out)
	var sequence uint64
	var latest search.Stats
	failureReason := ""
	identity, err := osSelfIdentity()
	if err != nil {
		return err
	}
	emit := func(event, next string, verified bool, c *search.Check, r *search.Result, failure string) error {
		s, err := m.snapshot(next, verified)
		if err != nil {
			return err
		}
		sequence++
		var process *ProcessIdentity
		if event == "WORKER_READY" {
			process = &identity
		}
		reason := failureReason
		if failure == "" {
			reason = ""
		}
		return encoder.Encode(WorkerEvent{SchemaVersion: "1.0.0", Sequence: sequence, Event: event, Snapshot: s, Stats: latest, Check: c, SearchResult: r, Failure: failure, FailureReason: reason, Identity: process})
	}
	if err := emit("WORKER_READY", "online_overhead", false, nil, nil, ""); err != nil {
		return err
	}
	// No search starts until the parent verifies procfs/namespace identity and
	// confirms that startup CPU/RSS are within the declared limits.
	var start struct {
		Command string `json:"command"`
	}
	if err := d.Decode(&start); err != nil {
		return err
	}
	if start.Command != "start" {
		return fmt.Errorf("missing supervisor start acknowledgement")
	}
	observe := func(o search.Observation) error {
		latest = o.Stats
		next := ""
		verified := false
		switch o.Event {
		case "SEARCH_STARTED":
			next = "search"
		case "CHECK_STARTED":
			next = "counterexample_checks"
		case verify.Verified:
			next = "search"
			verified = true
		case verify.Refuted:
			next = "search"
		}
		return emit(o.Event, next, verified, o.Check, nil, "")
	}
	result, searchErr := search.SolveObserved(context.Background(), task, request.Config.Search, observe)
	latest = result.Stats
	failureReason = classifyFailure(searchErr)
	if failureReason == verify.InvalidCandidate {
		if err := emit("CANDIDATE_INVALID", "", false, nil, nil, searchErr.Error()); err != nil {
			return err
		}
	}
	if err := emit("SEARCH_FINISHED", "online_overhead", false, nil, nil, ""); err != nil {
		return err
	}
	failure := ""
	if searchErr != nil {
		failure = searchErr.Error()
	}
	return emit("WORKER_RESULT", "online_overhead", false, nil, &result, failure)
}

func classifyFailure(err error) string {
	if err == nil {
		return ""
	}
	var failure *verify.Failure
	if errors.As(err, &failure) {
		switch failure.Reason {
		case verify.InvalidCandidate, verify.InvalidTask, verify.Inconclusive, verify.InvalidConfiguration, verify.InternalError:
			return failure.Reason
		}
	}
	var invalid *ir.Error
	if errors.As(err, &invalid) {
		return verify.InvalidCandidate
	}
	return verify.InternalError
}
