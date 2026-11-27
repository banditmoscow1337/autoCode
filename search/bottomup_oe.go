package search

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"

	"github.com/banditmoscow1337/autoCode/eval"
	"github.com/banditmoscow1337/autoCode/ir"
	"github.com/banditmoscow1337/autoCode/tasks"
	"github.com/banditmoscow1337/autoCode/verify"
)

const GrammarIDBottomUpOE = "bv4-bottomup-oe-v1"

var errRestartCEGIS = errors.New("internal: restart bottom-up OE with new counterexample")

type oeSym struct {
	op          ir.Op
	arity       int
	typ         ir.Type
	block       *ir.BlockRef
	weight      int
	expandedOps int
	commutative bool
	table       [256]uint8
}

type oeExpr struct {
	id           int
	typ          ir.Type
	cost         int
	symExpanded  int
	minExpanded  int
	treeExpanded int
	minCompact   int
	treeCompact  int
	isConst      bool
	op           ir.Op
	val          int
	inputName    string
	block        *ir.BlockRef
	arity        int
	args         [3]*oeExpr
	vals         []uint8
}

func buildOESymbols(cfg Config) ([]oeSym, int, error) {
	syms := make([]oeSym, 0, len(PrimitiveOrder())+len(cfg.Blocks))
	maxWeight := 1
	for _, op := range PrimitiveOrder() {
		sig, typ, ok := ir.Signature(op)
		if !ok {
			return nil, 0, fmt.Errorf("unknown primitive %s", op)
		}
		w := cfg.operationWeight(op)
		if w > maxWeight {
			maxWeight = w
		}
		comm := op == ir.Add || op == ir.And || op == ir.Or || op == ir.Xor || op == ir.Eq
		syms = append(syms, oeSym{
			op:          op,
			arity:       len(sig),
			typ:         typ,
			weight:      w,
			expandedOps: 1,
			commutative: comm,
		})
	}
	for _, d := range cfg.Blocks {
		ref := ir.BlockRef{ID: d.ID, Version: d.Version}
		arity := len(d.Parameters)
		if arity < 1 || arity > 2 {
			return nil, 0, fmt.Errorf("unsupported block arity %d", arity)
		}
		primOps := 0
		for _, n := range d.Body.Nodes {
			if _, _, ok := ir.Signature(n.Op); ok {
				primOps++
			}
		}
		nodes := []ir.NodeSpec{ir.InputNode("x")}
		callArgs := []int{0}
		if arity == 2 {
			nodes = append(nodes, ir.InputNode("y"))
			callArgs = append(callArgs, 1)
		}
		callID := len(nodes)
		nodes = append(nodes, ir.CallNode(ref, d.OutputType, callArgs...))
		root := callID
		if d.OutputType == ir.Bool {
			c1 := len(nodes)
			nodes = append(nodes, ir.Word(1))
			c0 := len(nodes)
			nodes = append(nodes, ir.Word(0))
			root = len(nodes)
			nodes = append(nodes, ir.Operation(ir.Ite, callID, c1, c0))
		}
		p, err := ir.New(ir.Spec(ir.GraphSpec{Nodes: nodes, Root: root}, d))
		if err != nil {
			return nil, 0, fmt.Errorf("compile block %s: %w", d.ID, err)
		}
		ev, err := eval.Compile(p)
		if err != nil {
			return nil, 0, fmt.Errorf("eval block %s: %w", d.ID, err)
		}
		var tbl [256]uint8
		if arity == 1 {
			for a := 0; a < 16; a++ {
				v, err := ev.Run(a, 0)
				if err != nil {
					return nil, 0, err
				}
				tbl[a] = uint8(v)
			}
		} else {
			for a := 0; a < 16; a++ {
				for b := 0; b < 16; b++ {
					v, err := ev.Run(a, b)
					if err != nil {
						return nil, 0, err
					}
					tbl[16*a+b] = uint8(v)
				}
			}
		}
		w := cfg.blockWeight(d)
		if w > maxWeight {
			maxWeight = w
		}
		syms = append(syms, oeSym{
			op:          ir.Call,
			arity:       arity,
			typ:         d.OutputType,
			block:       &ref,
			weight:      w,
			expandedOps: primOps,
			table:       tbl,
		})
	}
	return syms, maxWeight, nil
}

func (e *oeExpr) exactSizes() (expanded, compact int) {
	seen := map[*oeExpr]struct{}{}
	var walk func(*oeExpr)
	walk = func(cur *oeExpr) {
		if _, ok := seen[cur]; ok {
			return
		}
		seen[cur] = struct{}{}
		if cur.op != ir.Input && cur.op != ir.Const {
			compact++
			expanded += cur.symExpanded
		}
		for i := 0; i < cur.arity; i++ {
			walk(cur.args[i])
		}
	}
	walk(e)
	return expanded, compact
}

func (e *oeExpr) materialize() ir.GraphSpec {
	var nodes []ir.NodeSpec
	memo := map[*oeExpr]int{}
	var build func(*oeExpr) int
	build = func(cur *oeExpr) int {
		if id, ok := memo[cur]; ok {
			return id
		}
		var spec ir.NodeSpec
		switch cur.op {
		case ir.Input:
			spec = ir.InputNode(cur.inputName)
		case ir.Const:
			spec = ir.Word(cur.val)
		case ir.Call:
			argIDs := make([]int, cur.arity)
			for i := 0; i < cur.arity; i++ {
				argIDs[i] = build(cur.args[i])
			}
			spec = ir.CallNode(*cur.block, cur.typ, argIDs...)
		default:
			argIDs := make([]int, cur.arity)
			for i := 0; i < cur.arity; i++ {
				argIDs[i] = build(cur.args[i])
			}
			spec = ir.Operation(cur.op, argIDs...)
		}
		id := len(nodes)
		nodes = append(nodes, spec)
		memo[cur] = id
		return id
	}
	root := build(e)
	return ir.GraphSpec{Nodes: nodes, Root: root}
}

func packNibbleSig(vals []uint8) [2]uint64 {
	var sig [2]uint64
	for i, v := range vals {
		if i < 16 {
			sig[0] |= uint64(v&15) << (uint(i) * 4)
		} else {
			sig[1] |= uint64(v&15) << (uint(i-16) * 4)
		}
	}
	return sig
}

func evalOESym(sym oeSym, a, b, c []uint8, out []uint8) {
	switch sym.op {
	case ir.Add:
		for i := range out {
			out[i] = (a[i] + b[i]) & 15
		}
	case ir.Sub:
		for i := range out {
			out[i] = (a[i] - b[i]) & 15
		}
	case ir.And:
		for i := range out {
			out[i] = a[i] & b[i]
		}
	case ir.Or:
		for i := range out {
			out[i] = a[i] | b[i]
		}
	case ir.Xor:
		for i := range out {
			out[i] = a[i] ^ b[i]
		}
	case ir.Not:
		for i := range out {
			out[i] = (^a[i]) & 15
		}
	case ir.Shl1:
		for i := range out {
			out[i] = (a[i] << 1) & 15
		}
	case ir.Lshr1:
		for i := range out {
			out[i] = a[i] >> 1
		}
	case ir.Eq:
		for i := range out {
			if a[i] == b[i] {
				out[i] = 1
			} else {
				out[i] = 0
			}
		}
	case ir.Ult:
		for i := range out {
			if a[i] < b[i] {
				out[i] = 1
			} else {
				out[i] = 0
			}
		}
	case ir.Ite:
		for i := range out {
			if a[i] != 0 {
				out[i] = b[i]
			} else {
				out[i] = c[i]
			}
		}
	case ir.Call:
		if sym.arity == 1 {
			for i := range out {
				out[i] = sym.table[a[i]]
			}
		} else {
			for i := range out {
				out[i] = sym.table[uint16(a[i])<<4|uint16(b[i])]
			}
		}
	}
}

func matchesTarget(got, target []uint8) bool {
	for i := range target {
		if got[i] != target[i] {
			return false
		}
	}
	return true
}

func solveBottomUpOE(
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
	// Inputs (x, y) have cost 0; constants 0..15 have cost 1; operations pay
	// their symbol weight. This avoids a 16-constant ITE explosion at cost 2.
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
		smallSig := k <= 32
		seenBV4Small := make(map[[2]uint64]struct{}, 256)
		seenBoolSmall := make(map[[2]uint64]struct{}, 64)
		var seenBV4Large, seenBoolLarge map[string]struct{}
		if !smallSig {
			seenBV4Large = make(map[string]struct{}, 256)
			seenBoolLarge = make(map[string]struct{}, 64)
		}

		bv4ByCost := make([][]*oeExpr, maxOpCost+1)
		boolByCost := make([][]*oeExpr, maxOpCost+1)
		nextBV4ID, nextBoolID, totalBank, highestCost := 0, 0, 0, 0
		var scratch [tasks.InputCount]uint8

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
			} else {
				expr.id = nextBoolID
				nextBoolID++
				boolByCost[expr.cost] = append(boolByCost[expr.cost], expr)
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

		// Cost 0: inputs x and y. Cost 1 starts with constants 0..15.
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
				if err := ctx.Err(); err != nil {
					return err
				}
				if cost > 3*highestCost+maxWeight {
					break
				}
				for _, sym := range syms {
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
					case 3: // ITE(Bool, BV4, BV4)
						for c0 := 1; c0 <= rem; c0++ {
							if c0 >= len(boolByCost) || len(boolByCost[c0]) == 0 {
								continue
							}
							for c1 := 0; c1 <= rem-c0; c1++ {
								c2 := rem - c0 - c1
								if c1 >= len(bv4ByCost) || c2 >= len(bv4ByCost) {
									continue
								}
								ts, fs := bv4ByCost[c1], bv4ByCost[c2]
								if len(ts) == 0 || len(fs) == 0 {
									continue
								}
								for _, cond := range boolByCost[c0] {
									for _, tExpr := range ts {
										for _, fExpr := range fs {
											if tExpr == fExpr {
												continue
											}
											minExp := sym.expandedOps + max(cond.minExpanded, max(tExpr.minExpanded, fExpr.minExpanded))
											minCmp := 1 + max(cond.minCompact, max(tExpr.minCompact, fExpr.minCompact))
											if minExp > cfg.MaxOperations || minCmp > cfg.MaxOperations {
												continue
											}
											if err := tick(); err != nil {
												return err
											}
											evalOESym(sym, cond.vals, tExpr.vals, fExpr.vals, scratch[:k])
											seen, sig, strKey := isSeen(sym.typ, scratch[:k])
											if seen {
												continue
											}
											expr := &oeExpr{
												typ:          sym.typ,
												cost:         cost,
												symExpanded:  sym.expandedOps,
												minExpanded:  minExp,
												treeExpanded: sym.expandedOps + cond.treeExpanded + tExpr.treeExpanded + fExpr.treeExpanded,
												minCompact:   minCmp,
												treeCompact:  1 + cond.treeCompact + tExpr.treeCompact + fExpr.treeCompact,
												op:           sym.op,
												arity:        3,
												args:         [3]*oeExpr{cond, tExpr, fExpr},
											}
											if err := recordExpr(expr, sig, strKey); err != nil {
												return err
											}
										}
									}
								}
							}
						}
					}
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
