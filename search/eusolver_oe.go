package search

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"math/bits"
	"sort"

	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/tasks"
	"github.com/banditmoscow1337/autoCode/verify"
)

const GrammarIDEUSolver = "bv4-eusolver-oe-v1"

type exMask [4]uint64

func maskAll(k int) exMask {
	var m exMask
	for i := 0; i < k; i++ {
		m[i/64] |= uint64(1) << uint(i%64)
	}
	return m
}
func maskIsZero(m exMask) bool { return m[0]|m[1]|m[2]|m[3] == 0 }
func maskAnd(a, b exMask) exMask {
	return exMask{a[0] & b[0], a[1] & b[1], a[2] & b[2], a[3] & b[3]}
}
func maskAndNot(a, b exMask) exMask {
	return exMask{a[0] &^ b[0], a[1] &^ b[1], a[2] &^ b[2], a[3] &^ b[3]}
}
func maskOr(a, b exMask) exMask {
	return exMask{a[0] | b[0], a[1] | b[1], a[2] | b[2], a[3] | b[3]}
}
func maskPopcount(m exMask) int {
	return bits.OnesCount64(m[0]) + bits.OnesCount64(m[1]) + bits.OnesCount64(m[2]) + bits.OnesCount64(m[3])
}
func maskCovers(cover, need exMask) bool {
	return (cover[0]&need[0]) == need[0] && (cover[1]&need[1]) == need[1] && (cover[2]&need[2]) == need[2] && (cover[3]&need[3]) == need[3]
}

func hitMask(got, target []uint8) exMask {
	var m exMask
	for i := range target {
		if got[i] == target[i] {
			m[i/64] |= uint64(1) << uint(i%64)
		}
	}
	return m
}

func predMask(vals []uint8) exMask {
	var m exMask
	for i, v := range vals {
		if v != 0 {
			m[i/64] |= uint64(1) << uint(i%64)
		}
	}
	return m
}

type coverTerm struct {
	expr *oeExpr
	mask exMask
}

type predEntry struct {
	expr *oeExpr
	mask exMask
}

func solveEUSolverOE(
	ctx context.Context,
	task *tasks.Task,
	cfg Config,
	check checkFunc,
	emit func(string, *Check) error,
	result *Result,
	orderHash hash.Hash,
	seenExamples map[int]bool,
) error {
	syms, maxWeight, err := buildOESymbols(cfg)
	if err != nil {
		return err
	}
	// Keep straight-line terms + learned blocks in bottom-up OE; synthesize ITE
	// via exact decision-tree splitting over the enumerated terms and predicates.
	maxOpCost := cfg.MaxOperations*maxWeight + 2*cfg.MaxOperations + 1
	var hashBuf [24]byte

	tick := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if result.Stats.ConstructionSteps >= cfg.MaxConstructionSteps {
			return &stopError{"CONSTRUCTION_LIMIT"}
		}
		result.Stats.ConstructionSteps++
		if result.Stats.ConstructionSteps%8192 == 0 {
			return emit("SEARCH_PROGRESS", nil)
		}
		return nil
	}

	for {
		k := len(result.Examples)
		targetVals := make([]uint8, k)
		for i, ex := range result.Examples {
			targetVals[i] = uint8(ex.Expected)
		}
		allMask := maskAll(k)
		smallSig := k <= 32
		seenBV4Small := make(map[[2]uint64]struct{}, 256)
		seenBoolSmall := make(map[[2]uint64]struct{}, 64)
		var seenBV4Large, seenBoolLarge map[string]struct{}
		if !smallSig {
			seenBV4Large = make(map[string]struct{}, 256)
			seenBoolLarge = make(map[string]struct{}, 64)
		}

		bv4ByCost := make([][]*oeExpr, maxOpCost+1)
		nextBV4ID, nextBoolID, totalBank, highestCost := 0, 0, 0, 0
		var scratch [tasks.InputCount]uint8

		coverByMask := make(map[exMask]*oeExpr, 256)
		coverList := make([]coverTerm, 0, 256)
		var unionMask exMask
		preds := make([]predEntry, 0, 256)
		triedDT := make(map[string]bool)

		verifyCandidate := func(expr *oeExpr) error {
			p, err := ir.New(ir.Spec(expr.materialize(), cfg.Blocks...))
			if err != nil {
				return fmt.Errorf("enumerator produced invalid graph: %w", err)
			}
			if err := cfg.CheckProgram(p); err != nil {
				return nil
			}
			progCost, err := cfg.programCost(p)
			if err != nil {
				return err
			}
			key, err := p.CompactKey(cfg.MaxKeyBytes)
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			result.Stats.CheckerCalls++
			if err := emit("CHECK_STARTED", nil); err != nil {
				return err
			}
			checked, err := check(ctx, p, task)
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if checked.EngineAgreementCheckedInputs != 256 || checked.TaskDigest != result.TaskDigest || checked.TaskID != result.TaskID || checked.CandidateID != p.StructuralHash() || checked.ExpandedSize != p.ExpandedSize() || checked.SchemaVersion != "1.0.0" || checked.SemanticsID != ir.SemanticsID {
				return fmt.Errorf("incomplete or inconsistent checker response")
			}
			switch checked.Event {
			case verify.Verified:
				if checked.CheckedInputs != 256 || checked.Counterexample != nil {
					return fmt.Errorf("incomplete positive check")
				}
				if err := ctx.Err(); err != nil {
					return err
				}
				result.Checks = append(result.Checks, Check{result.Stats.TestedCandidates, progCost, string(key), p.Spec(), checked})
				if err := emit(verify.Verified, &result.Checks[len(result.Checks)-1]); err != nil {
					return err
				}
				if err := ctx.Err(); err != nil {
					return err
				}
				s := p.Spec()
				result.Solution = &s
				return found
			case verify.Refuted:
				ce := checked.Counterexample
				if ce == nil || ce.X < 0 || ce.X > 15 || ce.Y < 0 || ce.Y > 15 || ce.Index != 16*ce.X+ce.Y || checked.CheckedInputs != ce.Index+1 || ce.Expected < 0 || ce.Expected > 15 || ce.Actual < 0 || ce.Actual > 15 || ce.Expected == ce.Actual || seenExamples[ce.Index] {
					return fmt.Errorf("invalid or repeated counterexample")
				}
				result.Checks = append(result.Checks, Check{result.Stats.TestedCandidates, progCost, string(key), p.Spec(), checked})
				result.Examples = append(result.Examples, verify.Example{X: ce.X, Y: ce.Y, Expected: ce.Expected})
				seenExamples[ce.Index] = true
				result.Stats.Counterexamples++
				if err := emit(verify.Refuted, &result.Checks[len(result.Checks)-1]); err != nil {
					return err
				}
				return errRestartCEGIS
			default:
				return fmt.Errorf("unexpected checker event %q", checked.Event)
			}
		}

		// Bounded decision-tree ITE synthesis over the current coverList and preds.
		var buildDT func(need exMask, depthLeft, opsBudget int) (*oeExpr, error)
		buildDT = func(need exMask, depthLeft, opsBudget int) (*oeExpr, error) {
			if err := tick(); err != nil {
				return nil, err
			}
			var bestTerm *oeExpr
			bestCost := 0
			for _, ct := range coverList {
				if maskCovers(ct.mask, need) && ct.expr.minExpanded <= opsBudget {
					if bestTerm == nil || ct.expr.cost < bestCost || (ct.expr.cost == bestCost && ct.expr.id < bestTerm.id) {
						bestTerm = ct.expr
						bestCost = ct.expr.cost
					}
				}
			}
			if bestTerm != nil {
				return bestTerm, nil
			}
			if depthLeft <= 0 || opsBudget < 2 {
				return nil, nil
			}
			type scoredPred struct {
				p        predEntry
				tMask    exMask
				fMask    exMask
				leafHits int
				balance  int
			}
			seenSplit := make(map[exMask]struct{}, 32)
			candidates := make([]scoredPred, 0, 32)
			for _, pe := range preds {
				if pe.expr.minExpanded+1 > opsBudget {
					continue
				}
				tMask := maskAnd(need, pe.mask)
				if maskIsZero(tMask) || tMask == need {
					continue
				}
				fMask := maskAndNot(need, pe.mask)
				if _, dup := seenSplit[tMask]; dup {
					continue
				}
				seenSplit[tMask] = struct{}{}
				hits := 0
				for _, ct := range coverList {
					if maskCovers(ct.mask, tMask) {
						hits++
						break
					}
				}
				for _, ct := range coverList {
					if maskCovers(ct.mask, fMask) {
						hits++
						break
					}
				}
				tc, fc := maskPopcount(tMask), maskPopcount(fMask)
				bal := tc
				if fc < bal {
					bal = fc
				}
				candidates = append(candidates, scoredPred{p: pe, tMask: tMask, fMask: fMask, leafHits: hits, balance: bal})
			}
			sort.Slice(candidates, func(i, j int) bool {
				a, b := candidates[i], candidates[j]
				if a.leafHits != b.leafHits {
					return a.leafHits > b.leafHits
				}
				if a.p.expr.cost != b.p.expr.cost {
					return a.p.expr.cost < b.p.expr.cost
				}
				if a.balance != b.balance {
					return a.balance > b.balance
				}
				return a.p.expr.id < b.p.expr.id
			})
			limit := len(candidates)
			if limit > 8 {
				limit = 8
			}
			for _, sc := range candidates[:limit] {
				remOps := opsBudget - 1
				tBranch, err := buildDT(sc.tMask, depthLeft-1, remOps)
				if err != nil {
					return nil, err
				}
				if tBranch == nil {
					continue
				}
				fBranch, err := buildDT(sc.fMask, depthLeft-1, remOps)
				if err != nil {
					return nil, err
				}
				if fBranch == nil || tBranch == fBranch {
					continue
				}
				ite := &oeExpr{
					typ:         ir.BV4,
					cost:        sc.p.expr.cost + tBranch.cost + fBranch.cost + 1,
					symExpanded: 1,
					minExpanded: 1 + max(sc.p.expr.minExpanded, max(tBranch.minExpanded, fBranch.minExpanded)),
					minCompact:  1 + max(sc.p.expr.minCompact, max(tBranch.minCompact, fBranch.minCompact)),
					op:          ir.Ite,
					arity:       3,
					args:        [3]*oeExpr{sc.p.expr, tBranch, fBranch},
				}
				exp, cmp := ite.exactSizes()
				if exp <= cfg.MaxOperations && cmp <= cfg.MaxOperations {
					return ite, nil
				}
			}
			return nil, nil
		}

		tryDecisionTree := func() error {
			if cfg.MaxOperations < 2 || unionMask != allMask || len(preds) == 0 {
				return nil
			}
			dt, err := buildDT(allMask, 3, cfg.MaxOperations)
			if err != nil || dt == nil {
				return err
			}
			p, err := ir.New(ir.Spec(dt.materialize(), cfg.Blocks...))
			if err != nil {
				return nil
			}
			hKey := p.StructuralHash()
			if triedDT[hKey] {
				return nil
			}
			triedDT[hKey] = true
			return verifyCandidate(dt)
		}

		isSeen := func(typ ir.Type, vals []uint8) (bool, [2]uint64, string) {
			if smallSig {
				sig := packNibbleSig(vals)
				if typ == ir.BV4 {
					_, ok := seenBV4Small[sig]
					return ok, sig, ""
				}
				_, ok := seenBoolSmall[sig]
				return ok, sig, ""
			}
			key := string(vals)
			if typ == ir.BV4 {
				_, ok := seenBV4Large[key]
				return ok, [2]uint64{}, key
			}
			_, ok := seenBoolLarge[key]
			return ok, [2]uint64{}, key
		}

		addCover := func(expr *oeExpr, vals []uint8) {
			m := hitMask(vals, targetVals)
			if maskIsZero(m) {
				return
			}
			if _, exists := coverByMask[m]; !exists {
				coverByMask[m] = expr
				coverList = append(coverList, coverTerm{expr: expr, mask: m})
				unionMask = maskOr(unionMask, m)
			}
		}

		recordExpr := func(expr *oeExpr, sig [2]uint64, strKey string) error {
			if result.Stats.TestedCandidates >= cfg.MaxCandidates {
				return &stopError{"CANDIDATE_LIMIT"}
			}
			exactExp, exactCmp := expr.treeExpanded, expr.treeCompact
			if exactExp > cfg.MaxOperations || exactCmp > cfg.MaxOperations {
				exactExp, exactCmp = expr.exactSizes()
				if exactExp > cfg.MaxOperations || exactCmp > cfg.MaxOperations {
					return nil
				}
			}
			terminal := exactExp >= cfg.MaxOperations || exactCmp >= cfg.MaxOperations || expr.cost >= maxOpCost
			if terminal {
				if expr.typ != ir.BV4 {
					return nil
				}
				result.Stats.GeneratedCandidates++
				result.Stats.TestedCandidates++
				result.Stats.SampleEvaluations += uint64(k)
				binary.LittleEndian.PutUint64(hashBuf[0:8], uint64(expr.cost))
				binary.LittleEndian.PutUint64(hashBuf[8:16], sig[0])
				binary.LittleEndian.PutUint64(hashBuf[16:24], sig[1])
				_, _ = orderHash.Write(hashBuf[:])
				if result.Stats.TestedCandidates%256 == 0 {
					if err := emit("SEARCH_PROGRESS", nil); err != nil {
						return err
					}
				}
				if matchesTarget(scratch[:k], targetVals) {
					return verifyCandidate(expr)
				}
				return nil
			}
			if totalBank >= cfg.MaxBufferedCandidates {
				return &stopError{"BUFFER_CANDIDATE_LIMIT"}
			}
			if smallSig {
				if expr.typ == ir.BV4 {
					seenBV4Small[sig] = struct{}{}
				} else {
					seenBoolSmall[sig] = struct{}{}
				}
			} else {
				if expr.typ == ir.BV4 {
					seenBV4Large[strKey] = struct{}{}
				} else {
					seenBoolLarge[strKey] = struct{}{}
				}
			}
			valsCopy := make([]uint8, k)
			copy(valsCopy, scratch[:k])
			expr.vals = valsCopy
			if expr.typ == ir.BV4 {
				expr.id = nextBV4ID
				nextBV4ID++
				bv4ByCost[expr.cost] = append(bv4ByCost[expr.cost], expr)
				addCover(expr, valsCopy)
			} else {
				pm := predMask(valsCopy)
				if !maskIsZero(pm) && pm != allMask {
					expr.id = nextBoolID
					nextBoolID++
					preds = append(preds, predEntry{expr: expr, mask: pm})
				}
			}
			totalBank++
			if expr.cost > highestCost {
				highestCost = expr.cost
			}
			result.Stats.GeneratedCandidates++
			result.Stats.TestedCandidates++
			result.Stats.SampleEvaluations += uint64(k)
			if totalBank > result.Stats.PeakBufferedCandidates {
				result.Stats.PeakBufferedCandidates = totalBank
			}
			binary.LittleEndian.PutUint64(hashBuf[0:8], uint64(expr.cost))
			binary.LittleEndian.PutUint64(hashBuf[8:16], sig[0])
			binary.LittleEndian.PutUint64(hashBuf[16:24], sig[1])
			_, _ = orderHash.Write(hashBuf[:])
			if result.Stats.TestedCandidates%256 == 0 {
				if err := emit("SEARCH_PROGRESS", nil); err != nil {
					return err
				}
			}
			if expr.typ == ir.BV4 && matchesTarget(valsCopy, targetVals) {
				return verifyCandidate(expr)
			}
			return nil
		}

		roundErr := func() error {
			for _, name := range []string{"x", "y"} {
				if err := tick(); err != nil {
					return err
				}
				for j, ex := range result.Examples {
					if name == "x" {
						scratch[j] = uint8(ex.X)
					} else {
						scratch[j] = uint8(ex.Y)
					}
				}
				seen, sig, strKey := isSeen(ir.BV4, scratch[:k])
				if seen {
					continue
				}
				expr := &oeExpr{typ: ir.BV4, cost: 0, op: ir.Input, inputName: name}
				if err := recordExpr(expr, sig, strKey); err != nil {
					return err
				}
			}
			result.Stats.CompletedBuckets++

			for cost := 1; cost <= maxOpCost; cost++ {
				if err := ctx.Err(); err != nil {
					return err
				}
				if cost > 2*highestCost+maxWeight {
					break
				}
				if cost == 1 {
					for i := 0; i < 16; i++ {
						if err := tick(); err != nil {
							return err
						}
						for j := 0; j < k; j++ {
							scratch[j] = uint8(i)
						}
						seen, sig, strKey := isSeen(ir.BV4, scratch[:k])
						if seen {
							continue
						}
						expr := &oeExpr{typ: ir.BV4, cost: 1, isConst: true, op: ir.Const, val: i}
						if err := recordExpr(expr, sig, strKey); err != nil {
							return err
						}
					}
				}
				for _, sym := range syms {
					if sym.op == ir.Ite {
						continue // Handled by decision-tree synthesis.
					}
					rem := cost - sym.weight
					if rem < 0 || sym.expandedOps > cfg.MaxOperations {
						continue
					}
					switch sym.arity {
					case 1:
						if rem >= len(bv4ByCost) {
							continue
						}
						for _, a := range bv4ByCost[rem] {
							if a.isConst {
								continue
							}
							if sym.expandedOps+a.minExpanded > cfg.MaxOperations || 1+a.minCompact > cfg.MaxOperations {
								continue
							}
							if err := tick(); err != nil {
								return err
							}
							evalOESym(sym, a.vals, nil, nil, scratch[:k])
							seen, sig, strKey := isSeen(sym.typ, scratch[:k])
							if seen {
								continue
							}
							expr := &oeExpr{
								typ:          sym.typ,
								cost:         cost,
								symExpanded:  sym.expandedOps,
								minExpanded:  sym.expandedOps + a.minExpanded,
								treeExpanded: sym.expandedOps + a.treeExpanded,
								minCompact:   1 + a.minCompact,
								treeCompact:  1 + a.treeCompact,
								op:           sym.op,
								block:        sym.block,
								arity:        1,
								args:         [3]*oeExpr{a},
							}
							if err := recordExpr(expr, sig, strKey); err != nil {
								return err
							}
						}
					case 2:
						for c1 := 0; c1 <= rem; c1++ {
							c2 := rem - c1
							if sym.commutative && c1 > c2 {
								break
							}
							if c1 >= len(bv4ByCost) || c2 >= len(bv4ByCost) {
								continue
							}
							as, bs := bv4ByCost[c1], bv4ByCost[c2]
							if len(as) == 0 || len(bs) == 0 {
								continue
							}
							sameCost := c1 == c2
							for _, a := range as {
								for _, b := range bs {
									if a.isConst && b.isConst {
										continue
									}
									if sym.commutative && sameCost && a.id > b.id {
										continue
									}
									if a == b && (sym.op == ir.Sub || sym.op == ir.Xor || sym.op == ir.And || sym.op == ir.Or || sym.op == ir.Eq || sym.op == ir.Ult) {
										continue
									}
									minExp := sym.expandedOps + max(a.minExpanded, b.minExpanded)
									minCmp := 1 + max(a.minCompact, b.minCompact)
									if minExp > cfg.MaxOperations || minCmp > cfg.MaxOperations {
										continue
									}
									if err := tick(); err != nil {
										return err
									}
									evalOESym(sym, a.vals, b.vals, nil, scratch[:k])
									seen, sig, strKey := isSeen(sym.typ, scratch[:k])
									if seen {
										continue
									}
									expr := &oeExpr{
										typ:          sym.typ,
										cost:         cost,
										symExpanded:  sym.expandedOps,
										minExpanded:  minExp,
										treeExpanded: sym.expandedOps + a.treeExpanded + b.treeExpanded,
										minCompact:   minCmp,
										treeCompact:  1 + a.treeCompact + b.treeCompact,
										op:           sym.op,
										block:        sym.block,
										arity:        2,
										args:         [3]*oeExpr{a, b},
									}
									if err := recordExpr(expr, sig, strKey); err != nil {
										return err
									}
								}
							}
						}
					}
				}
				if err := tryDecisionTree(); err != nil {
					return err
				}
				result.Stats.CompletedBuckets++
			}
			return nil
		}()

		if errors.Is(roundErr, errRestartCEGIS) {
			continue
		}
		return roundErr
	}
}
