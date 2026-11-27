package library

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/banditmoscow1337/autoCode/experiment"
	"github.com/banditmoscow1337/autoCode/internal/strictjson"
)

type Ledger struct {
	SchemaVersion              string           `json:"schema_version"`
	Complete                   bool             `json:"complete"`
	Failure                    string           `json:"failure,omitempty"`
	CorpusDigest               string           `json:"corpus_digest"`
	PoolDigest                 string           `json:"pool_digest,omitempty"`
	Scope                      string           `json:"scope"`
	CorpusValidationCPUNS      int64            `json:"corpus_validation_cpu_ns"`
	MiningCPUNS                int64            `json:"mining_cpu_ns"`
	BlockChecksCPUNS           int64            `json:"block_checks_cpu_ns"`
	ExportCPUNS                int64            `json:"export_cpu_ns"`
	TotalCPUNS                 int64            `json:"total_cpu_ns"`
	WallNS                     int64            `json:"wall_ns"`
	ParentLifetimePeakRSSBytes int64            `json:"parent_lifetime_peak_rss_bytes"`
	Attribution                map[string]int64 `json:"incremental_attribution_cpu_ns"`
	AccountingWindow           string           `json:"accounting_window"`
}
type Summary struct {
	SchemaVersion      string `json:"schema_version"`
	Complete           bool   `json:"complete"`
	CorpusDigest       string `json:"corpus_digest"`
	PoolDigest         string `json:"pool_digest,omitempty"`
	AcceptedSolutions  int    `json:"accepted_solutions"`
	Candidates         int    `json:"candidates"`
	RepeatedCandidates int    `json:"candidates_in_multiple_tasks"`
	Occurrences        int    `json:"occurrences"`
	CheckedInputs      int    `json:"checked_inputs"`
	TotalCPUNS         int64  `json:"total_cpu_ns"`
}

func summarize(p Pool, l Ledger) Summary {
	s := Summary{SchemaVersion: Version, Complete: l.Complete, CorpusDigest: l.CorpusDigest, PoolDigest: l.PoolDigest, AcceptedSolutions: p.AcceptedSolutions, Candidates: len(p.Candidates), Occurrences: p.Occurrences, TotalCPUNS: l.TotalCPUNS}
	for _, c := range p.Candidates {
		if c.TaskSupport > 1 {
			s.RepeatedCandidates++
		}
		s.CheckedInputs += c.Check.CheckedInputs
	}
	return s
}

// Run is serial and intended for a dedicated CLI process. It reuses the exact
// stage-7 corpus and writes a pool only after every candidate has been checked.
// Failed/incomplete extraction has a ledger but no usable pool.json.
func Run(ctx context.Context, cfg Config, corpusDir, out string) (Summary, error) {
	if ctx == nil {
		return Summary{}, fmt.Errorf("context required")
	}
	if err := cfg.Validate(); err != nil {
		return Summary{}, err
	}
	startCPU, _, err := experiment.ProcessUsage()
	if err != nil {
		return Summary{}, err
	}
	start := time.Now()
	if err = os.Mkdir(out, 0755); err != nil {
		return Summary{}, err
	}
	l := Ledger{SchemaVersion: Version, Scope: "once_per_variant_per_corpus", Attribution: map[string]int64{}, AccountingWindow: "dedicated serial process CPU: corpus receipt/journal validation, extraction, exhaustive block checks, pool export; build and CLI config read before Run, final ledger/summary writes and later audits excluded; incremental to stage-7 preparation for C/D only; RSS is process lifetime peak, no mining resource cap"}
	p := Pool{}
	last := startCPU
	measure := func(dst *int64) error {
		now, peak, e := experiment.ProcessUsage()
		if e != nil {
			return e
		}
		*dst = now - last
		last = now
		l.ParentLifetimePeakRSSBytes = max(l.ParentLifetimePeakRSSBytes, peak)
		return nil
	}
	execute := func() error {
		sources, hash, count, e := loadSolutions(ctx, corpusDir)
		l.CorpusDigest = hash
		if usageErr := measure(&l.CorpusValidationCPUNS); usageErr != nil {
			return errors.Join(e, usageErr)
		}
		if e != nil {
			return e
		}
		p, e = extract(ctx, cfg, sources, "training_receipts", hash, count)
		if usageErr := measure(&l.MiningCPUNS); usageErr != nil {
			return errors.Join(e, usageErr)
		}
		if e != nil {
			return e
		}
		e = checkCandidates(ctx, &p)
		if usageErr := measure(&l.BlockChecksCPUNS); usageErr != nil {
			return errors.Join(e, usageErr)
		}
		if e != nil {
			return e
		}
		data, e := writeJSON(filepath.Join(out, "pool.pending.json"), p)
		if e == nil {
			e = os.Rename(filepath.Join(out, "pool.pending.json"), filepath.Join(out, "pool.json"))
		}
		if usageErr := measure(&l.ExportCPUNS); usageErr != nil {
			return errors.Join(e, usageErr)
		}
		if e != nil {
			return e
		}
		l.PoolDigest = digest(data)
		return nil
	}
	runErr := execute()
	l.Complete = runErr == nil
	if runErr != nil {
		l.Failure = runErr.Error()
	}
	l.TotalCPUNS = l.CorpusValidationCPUNS + l.MiningCPUNS + l.BlockChecksCPUNS + l.ExportCPUNS
	l.WallNS = time.Since(start).Nanoseconds()
	l.Attribution = map[string]int64{"A": 0, "B": 0, "C": l.TotalCPUNS, "D": l.TotalCPUNS}
	_, ledgerErr := writeJSON(filepath.Join(out, "ledger.json"), l)
	s := summarize(p, l)
	_, summaryErr := writeJSON(filepath.Join(out, "summary.json"), s)
	return s, errors.Join(runErr, ledgerErr, summaryErr)
}

// Audit reconstructs the pool from the same audited accepted A solutions. It
// catches changed provenance, omitted candidates, inflated support or receipts.
func Audit(ctx context.Context, corpusDir, dir string) (Summary, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "pool.json"))
	if err != nil {
		return Summary{}, err
	}
	saved, err := DecodePool(ctx, raw)
	if err != nil {
		return Summary{}, err
	}
	if saved.SourceKind != "training_receipts" {
		return Summary{}, fmt.Errorf("engineering controls cannot serve as a training pool")
	}
	sources, hash, count, err := loadSolutions(ctx, corpusDir)
	if err != nil {
		return Summary{}, err
	}
	expected, err := extract(ctx, saved.Config, sources, "training_receipts", hash, count)
	if err != nil {
		return Summary{}, err
	}
	if err = checkCandidates(ctx, &expected); err != nil {
		return Summary{}, err
	}
	if !reflect.DeepEqual(expected, saved) {
		return Summary{}, fmt.Errorf("pool does not match complete extraction from accepted training solutions")
	}
	var l Ledger
	data, err := os.ReadFile(filepath.Join(dir, "ledger.json"))
	if err != nil {
		return Summary{}, err
	}
	if err = strictjson.Decode(data, &l); err != nil {
		return Summary{}, err
	}
	if l.SchemaVersion != Version || !l.Complete || l.Failure != "" || l.Scope != "once_per_variant_per_corpus" || l.CorpusDigest != hash || l.PoolDigest != digest(raw) || l.CorpusValidationCPUNS < 0 || l.MiningCPUNS < 0 || l.BlockChecksCPUNS < 0 || l.ExportCPUNS < 0 || l.TotalCPUNS != l.CorpusValidationCPUNS+l.MiningCPUNS+l.BlockChecksCPUNS+l.ExportCPUNS || l.WallNS < 0 || l.ParentLifetimePeakRSSBytes < 0 || !reflect.DeepEqual(l.Attribution, map[string]int64{"A": 0, "B": 0, "C": l.TotalCPUNS, "D": l.TotalCPUNS}) {
		return Summary{}, fmt.Errorf("mining ledger does not reconcile")
	}
	s := summarize(expected, l)
	data, err = os.ReadFile(filepath.Join(dir, "summary.json"))
	if err != nil {
		return Summary{}, err
	}
	var reported Summary
	if err = strictjson.Decode(data, &reported); err != nil {
		return Summary{}, err
	}
	if !bytes.Equal(jsonBytes(s), jsonBytes(reported)) {
		return Summary{}, fmt.Errorf("mining summary mismatch")
	}
	return s, nil
}
