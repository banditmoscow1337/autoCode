package selection

import (
	"context"
	"errors"
	"sort"

	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/library"
)

var errBudget = errors.New("selection CPU budget reached")

type evaluate func([]ir.BlockSpec, int, string) (Evaluation, error)

func blockIDs(defs []ir.BlockSpec) []string {
	ids := []string{}
	for _, d := range defs {
		ids = append(ids, d.ID)
	}
	return ids
}
func withBlock(defs []ir.BlockSpec, d ir.BlockSpec) []ir.BlockSpec {
	out := append(append([]ir.BlockSpec{}, defs...), d)
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
func better(variant string, a, b Evaluation, minCPUGainPercent int) bool {
	if variant == "C" {
		return a.DescriptionLength < b.DescriptionLength
	}
	return a.Score.BetterWithMargin(b.Score, minCPUGainPercent)
}

// The same bounded greedy schedule is replayed by the audit. Candidate order
// and ties are fixed before viewing tune outcomes; rejected trials stay logged.
func greedy(ctx context.Context, cfg Config, pool []library.Candidate, r *Record, eval evaluate) error {
	r.Selected = []ir.BlockSpec{}
	r.CandidateIDs = []string{}
	pool = pool[:min(len(pool), cfg.MaxCandidates)]
	for _, c := range pool {
		r.CandidateIDs = append(r.CandidateIDs, c.Definition.ID)
	}
	call := func(defs []ir.BlockSpec, round int, added string) (Evaluation, error) {
		e, err := eval(defs, round, added)
		e.Index = len(r.Evaluations)
		e.Round = round
		e.AddedBlock = added
		e.BlockIDs = blockIDs(defs)
		// Keep even incomplete measurements, including interrupted workers.
		if e.Complete || len(e.Trials) > 0 {
			r.Evaluations = append(r.Evaluations, e)
		}
		return e, err
	}
	current, err := call(r.Selected, 0, "")
	if errors.Is(err, errBudget) {
		r.StopReason = "SELECTION_CPU_LIMIT"
		return nil
	}
	if err != nil {
		return err
	}
	selected := map[string]bool{}
	for round := 1; round <= cfg.MaxRounds && len(r.Selected) < cfg.MaxLibrary; round++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		best := current
		var chosen *ir.BlockSpec
		for _, candidate := range pool {
			d := candidate.Definition
			if selected[d.ID] {
				continue
			}
			if len(r.Evaluations) >= cfg.MaxEvaluations {
				r.StopReason = "EVALUATION_LIMIT"
				return nil // partial rounds cannot pick a winner
			}
			e, err := call(withBlock(r.Selected, d), round, d.ID)
			if errors.Is(err, errBudget) {
				r.StopReason = "SELECTION_CPU_LIMIT"
				return nil
			}
			if err != nil {
				return err
			}
			margin := cfg.MinCPUGainPercent
			if chosen != nil {
				margin = 0
			}
			if better(cfg.Variant, e, best, margin) {
				best = e
				copy := d
				chosen = &copy
			}
		}
		if chosen == nil {
			r.StopReason = "NO_POSITIVE_GAIN"
			return nil
		}
		r.Selected = withBlock(r.Selected, *chosen)
		selected[chosen.ID] = true
		r.Decisions = append(r.Decisions, Decision{round, best.Index, chosen.ID})
		current = best
	}
	r.StopReason = "LIBRARY_OR_ROUND_LIMIT"
	return nil
}

func description(ctx context.Context, programs []*ir.Program, defs []ir.BlockSpec) (int, error) {
	n := 0
	for _, d := range defs {
		n += library.DefinitionLength(d)
	}
	for _, p := range programs {
		compact, err := library.Compress(ctx, p, defs)
		if err != nil {
			return 0, err
		}
		n += library.DescriptionLength(compact.Compact().Spec())
	}
	return n, ctx.Err()
}
