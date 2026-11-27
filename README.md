# Program Synthesis with a Learnable Formal Abstraction Library (`autoCode`)

**Status:** Experiment completed — **negative empirical result** in the `BV4` pure-DAG domain under equal total CPU accounting.

> **TL;DR:** We built a deterministic, zero-leakage, resource-accounted program synthesis benchmark in Go to test whether mining and reusing formally verified subgraph abstractions (`C`: MDL compression, `D`: validation-guided selection) beats a fixed primitive basis (`A`) and learned primitive ordering (`B`) when **all** preparation costs (training, mining, verification, and selection CPU) are accounted for. After upgrading the shared search engine to an EUSolver-style bottom-up observational-equivalence synthesizer (`90%` training solve rate, `65%` held-out test solve rate on 5–10 op tasks), soft primitive weights (`B`) slightly improved online in-distribution accuracy (`79/120` vs `77/120`), while **library learning (`C` and `D`) failed to beat `B` or `A`** — both online and under equal total CPU (`D` used learned blocks `5–10` times in verified solutions, yet solved fewer test tasks and cost `2.0–4.3×` more total CPU). This directly reproduces the compute-and-behavior warning of Berlot-Attwell et al. (EACL 2026) in a fully formal, non-LLM setting.

---

## 1. Core Idea and Hypothesis

Human-readable source text does not have to be the primary working representation of an automated program synthesizer. Computations can be represented as typed directed acyclic graphs (DAGs): nodes denote operations or relations, and edges define value flow and dependencies. A synthesizer searches for a valid graph, an independent checker verifies it, and an executor or compiler runs it.

The central proposal is to evolve the language's vocabulary from experience. After solving a batch of tasks, the system extracts recurring subgraphs, generalizes their boundaries into parameters, verifies their semantics, and adds them to a library of reusable blocks. Over time, the library should adapt to the structure of the task distribution.

**Testable hypothesis:** Extracting and reusing formally verified abstractions reduces the **total** computational cost of obtaining verified solutions on new tasks compared to a fixed primitive basis.

The word **total** is essential:

$$C_{\text{total}}(N) = C_{\text{training}} + C_{\text{mining}} + C_{\text{block\_checks}} + C_{\text{selection}} + \sum_{i=1}^{N} C_{\text{online}}(i)$$

A library only pays off if online search savings across new tasks exceed the upfront cost of generating training solutions, mining candidates, verifying blocks, selecting the library, and paying the extra branching factor of new symbols during search.

---

## 2. Architecture and Scope of Guarantees

The prototype separates responsibilities cleanly without requiring an LLM, an interactive theorem prover, or native code generation in the first stage:

| Component | Package | Responsibility | Independently Checked Property |
| --- | --- | --- | --- |
| Typed IR | `ir/` | Acyclic typed DAG (`BV4`, `Bool`), canonicalization, block expansion, size bounds | Structural validity, acyclicity, expanded size `<= 12` |
| Fast Evaluator | `eval/` | Register-machine interpreter used by search | Agreement with independent verifier on all 256 inputs |
| Independent Verifier | `verify/`, `conformance/` | Separate primitive implementation; exhaustive 256-input check + CEGIS counterexamples | Soundness on the finite `BV4 × BV4 → BV4` model |
| Synthesizer (`A–D`) | `search/` | Shared search engine and CEGIS counterexample loop | Determinism, identical semantics across `A–D` |
| Dataset & Leakage Audit | `tasks/dataset/` | Deterministic SHA-256 task generation, function/family grouping, split isolation | Zero exact-function or full-family leakage across splits |
| Resource Supervisor | `experiment/` | Single-worker OS CPU & peak RSS accounting (Linux `procfs` and macOS `libproc`) | Every run (including timeouts/errors) accounted once |
| Corpus & Weights (`B`) | `training/` | Trains `A` on public train tables only; fits smoothed operation weights | No hidden reference graphs; reproducible model refit |
| Library Miner | `library/` | Extracts single-exit 2–6 op subgraphs (1–2 `BV4` params), verifies on all 16/256 inputs | Equivalence between direct `CALL` and primitive expansion |
| Library Selector (`C`, `D`) | `selection/` | `C`: greedy MDL compression; `D`: greedy tune-set evaluation with CPU-gain margin | Full preparation & selection CPU charged to ledger |

### Boundaries of Verification

- Exhaustive checking over all `256` pairs `(x, y) ∈ [0..15]²` gives complete certainty **within this finite `BV4` model and the two independent Go evaluators**. It does not prove properties of unbounded integers, mutable memory, concurrency, or compiled machine code.
- Adding a named block never bypasses the `12`-primitive limit: every candidate is expanded and checked against the same primitive budget.
- Failed searches (`CPU_LIMIT`, `MEMORY_LIMIT`, `ERROR`) are never dropped from denominators or replaced with hidden generator references.

---

## 3. Experimental Protocol

### Domain and Semantics

- **Inputs / Output:** Two 4-bit unsigned words `x, y ∈ {0..15}` → one 4-bit word (`BV4`). Types `BV4` and `Bool` are strictly separated.
- **Primitives (11 ops + 16 constants):** constants `0..15`, `ADD`, `SUB` (mod 16), `AND`, `OR`, `XOR`, `NOT`, `SHL1`, `LSHR1` (logical), `EQ`, `ULT`, `ITE(Bool, BV4, BV4) → BV4`.
- **CEGIS Loop:** The synthesizer starts from 8 fixed boundary examples `{(0,0), (15,15), (0,15), (15,0), (1,1), (7,8), (8,7), (1,15)}`. Whenever a candidate matches all current examples, the independent verifier checks all 256 inputs and returns either `CANDIDATE_VERIFIED` or the lexicographically first counterexample.

### Compared Variants

| Variant | Available During Online Search | Purpose |
| --- | --- | --- |
| **A** | Fixed primitives, unit weights (`1`), no training | Baseline search cost |
| **B** | Fixed primitives, weights fitted from `A`'s verified training solutions | Effect of search-order statistics without new blocks |
| **C** | Variant `B` + blocks selected greedily by corpus MDL compression | Standard compression-based library learning |
| **D** | Variant `B` + blocks from the same pool selected greedily on `tune` tasks | Validation-guided utility selection |

All four variants share the exact same search implementation, verifier, limits, and frozen split isolation. Libraries are frozen before `test` and `shift` evaluation; online runs rotate variant order (`A, B, C, D`) per task to balance thermal load.

---

## 4. Empirical Results

### 4.1. Search Engine Progression (Why Naive Enumeration Was Not Enough)

Running the protocol on the initial random-DAG pilot (`stage6-pilot-v1`: 360 tasks across seeds `17, 29, 43`, 0 leaks, 92,160 verified inputs) exposed two major engineering bottlenecks before the library-learning hypothesis could even be tested:

1. **Naive DAG enumerator (`bv4-primitives-ordered-dag-a-v1`, Stages 4–9):** Without commutativity pruning, constant folding, or observational equivalence, candidate buckets overflowed `BUFFER_CANDIDATE_LIMIT = 100,000` at 2–3 operations. Across 120 training tasks (`5 s` CPU limit), `A` solved only **15/120 (12.5%)** (14 of size 2, 1 of size 3; 86 buffer errors, 19 CPU timeouts; `151–179 s/seed` on Linux `amd64`, `50–55 s/seed` on Apple M1 `darwin/arm64`). Mining yielded `17` candidates with **0** repeating across tasks, so `C` and `D` selected `0` blocks.
2. **Bottom-up observational equivalence (`bv4-bottomup-oe-v1`, Stage 10 intermediate):** Adding bit-packed observational equivalence on CEGIS examples, commutativity symmetry breaking, and constant folding sped up seed-17 training by **31×** (`50.3 s → 1.61 s` on M1) and raised random-pilot training accuracy from **7/40 → 27/40 (67.5%)**. However:
   - Pure i.i.d. random DAGs still had almost no repeating multi-op idioms (`2` repeated candidates out of `62`).
   - An initial unguarded `D` selection picked `2` blocks on `0.5 ms` of OS scheduling jitter (`614.3 ms → 613.8 ms` with `solved = 1/4`), demonstrating the need for an explicit noise margin (`min_cpu_gain_percent: 5`).
   - On a harder idiom-structured dataset (`stage10-idiom-pilot-v1`, containing 6 hidden 2–4 op idioms: `max_u4`, `min_u4`, `default_if_zero`, `sat_inc`, `sat_dec`, `abs_diff` in `train`/`tune`/`test` and pure random DAGs in `shift`), pure bottom-up OE hit a combinatorial wall around 3–4 ops because `16` constants + `ITE` saturated `500,000` unique 8-example vectors (`12/40 → 14/40` solved even after a 5× buffer / 25× candidate increase).
3. **EUSolver-style synthesizer (`bv4-eusolver-oe-v1`, Stage 10 final):** Separating straight-line terms + learned `CALL` blocks (bottom-up OE) from `ITE` (bounded decision-tree splitting over covering terms and predicates, inspired by EUSolver) broke the 3–4 op wall while keeping all 16 constants and 11 primitives intact. Training accuracy jumped to **108/120 (90.0%)** (`37/40`, `36/40`, `35/40`) in `38.2 s` total CPU across all 3 seeds, yielding **296 mined candidates** and **16 candidates appearing in ≥2 tasks**.

### 4.2. Stage 10 Full Pilot Results (`bv4-eusolver-oe-v1`, `stage10-idiom-pilot-v1`)

Environment: Apple M1 MacBook Air (`darwin/arm64`, Go 1.27.2, `gomaxprocs = 1`, native `libproc` + `mach_timebase_info` resource accounting). Dataset: 360 tasks (`40` train [2–6 ops], `20` tune [4–8 ops], `40` test [5–10 ops], `20` shift [5–10 ops, `idiom_percent = 0`] × 3 seeds `17, 29, 43`; `0` function leaks, `0` family leaks). Online evaluation limit: `1.0 s` CPU per task, round-robin `A–D` order.

#### Run 1: Unbounded `log2` Primitive Weights (`laplace-relative-log2-v1`, `w ∈ {1..4+}`)

| Variant | `test` Solved (of 120) | `shift` Solved (of 60) | Selected Blocks (`17/29/43`) | `CALL`s in Solutions | Prep CPU | Online CPU | **Total CPU** |
| --- | ---: | ---: | :---: | ---: | ---: | ---: | ---: |
| **A** (unit weights) | **78 (65.0%)** | **40 (66.7%)** | — | 0 | **0.0 s** | **65.8 s** | **65.8 s** |
| **B** (`log2` weights) | 73 (60.8%) | 28 (46.7%) | — | 0 | 38.2 s | 90.6 s | 128.8 s |
| **C** (`B` + MDL) | 73 (60.8%) | 28 (46.7%) | `0 / 0 / 0` | 0 | 38.9 s | 90.5 s | 129.4 s |
| **D** (`B` + tune, 5% margin) | 72 (60.0%) | 27 (45.0%) | `1 / 2 / 0` | **10** | 194.1 s | 91.4 s | **285.4 s** |

#### Run 2: Soft-Capped Primitive Weights (`laplace-soft-cap2-v1`, `w ∈ {1, 2}`)

Because unbounded `log2` weights heavily penalized rare operations (hurting `B` by `-5` tasks on `test` and `-12` on `shift`), we ran a controlled follow-up capping learned primitive weights at `2`:

| Variant | `test` Solved (of 120) | `shift` Solved (of 60) | Selected Blocks (`17/29/43`) | `CALL`s in Solutions | Prep CPU | Online CPU | **Total CPU** |
| --- | ---: | ---: | :---: | ---: | ---: | ---: | ---: |
| **A** (unit weights) | 77 (64.2%) | **40 (66.7%)** | — | 0 | **0.0 s** | **65.7 s** | **65.7 s** |
| **B** (`w ∈ {1, 2}`) | **79 (65.8%)** | 36 (60.0%) | — | 0 | 38.1 s | 73.9 s | 112.0 s |
| **C** (`B` + MDL) | **79 (65.8%)** | 36 (60.0%) | `0 / 0 / 0` | 0 | 38.9 s | 73.8 s | 112.7 s |
| **D** (`B` + tune, 5% margin) | 76 (63.3%) | 36 (60.0%) | `1 / 0 / 0` | **5** | 153.6 s | 76.0 s | **229.5 s** |

---

## 5. Analysis: Why Library Learning Failed to Pay Off Here

The negative result is **not** caused by a broken synthesizer (it solves `90%` of training tasks and `65%` of 5–10 op test tasks within 1 second) or a broken mining/substitution mechanism (`D` extracted, verified, selected, and invoked real blocks `5–10` times in verified test solutions). Instead, three structural factors explain the outcome:

1. **Branching tax outweighs depth reduction in a shallow finite domain.** In `BV4`, EUSolver already synthesizes `ITE`-based idioms (`max`, `min`, `abs_diff`, `sat_inc`) in milliseconds via decision-tree splitting. Adding extra `CALL` symbols to the bottom-up term bank increases the branching factor on every cost level enough to slightly degrade online solve rate (`79 → 76/120`) and online CPU (`73.9 s → 76.0 s`), even when the block is genuinely called in verified solutions.
2. **Syntactic mining misses algebraic equivalence.** `library/mine.go` matches exact canonical subgraphs. Because EUSolver synthesizes algebraically equivalent decision trees rather than reproducing the generator's exact syntactic idioms, exact syntactic recurrence stays low (`16` repeated candidates across `108` solved programs) — too low for `C`'s MDL compression to overcome definition-storage cost (`0 / 0 / 0` blocks selected). Addressing this requires equivalence-aware abstraction (e.g., e-graphs as in `babble`), which itself adds mining/verification cost.
3. **Preparation and selection overhead is hard to amortize.** Even when `B`'s soft weights slightly beat `A` online on in-distribution `test` (`79` vs `77`), `B` still cost `+46.3 s` more total CPU (`112.0 s` vs `65.7 s`), and `D`'s validation-guided selection added another `+117.5 s` (`229.5 s` total). Furthermore, `B`'s distribution-specific weights regressed on `shift` (`36` vs `40`).

### What This Does and Does Not Conclude

- **Established:** In finite pure `BV4` DAG synthesis with an EUSolver-style engine and syntactic subgraph mining, library learning (`C` and `D`) does not beat a well-tuned fixed-basis baseline (`A` or soft-weighted `B`) under equal total CPU accounting. Observing non-zero `CALL` usage (`5–10` calls) is not evidence of net benefit.
- **Not claimed:** This does not prove library learning is impossible in general. Library learning is far more likely to pay off in deeper, higher-order, or recursive domains (lists, graphics DSLs, multi-step proofs) where the base synthesizer cannot reach target depth without abstractions, and where semantic/e-graph abstraction uncovers high-support reusable components.

---

## 6. Reproducing the Experiment

Requirements: Go `1.23+` (tested on Go `1.27.2`), Python `3.9+`, and either **Linux `amd64`** (with `procfs`) or **macOS** (`darwin/arm64` or `darwin/amd64` with Xcode Command Line Tools for cgo/`-race`).

Run unit tests and race detector:
```bash
go test -race ./...
```

Reproduce the Stage 10 pilot (`bv4-eusolver-oe-v1`, `stage10-idiom-pilot-v1`, soft weights `B`, 3 seeds, balanced `A–D` evaluation):
```bash
python3 scripts/reproduce_all.py --out repro_s10 --from-stage 10 --to-stage 10
```

Reproduce the full engineering validation chain (Stages 4 through 10) from scratch into a fresh directory:
```bash
python3 scripts/reproduce_all.py --out repro_full
```

All outputs (`summary.json`, `pilot_eval.csv`, per-seed corpora, pools, selections, and SHA-256 digests) are written into the target `--out` directory.

---

## 7. References

1. Ellis K. et al. *DreamCoder: Growing generalizable, interpretable knowledge with wake-sleep Bayesian program learning.* arXiv:2006.08381, 2020.
2. Bowers M. et al. *Top-Down Synthesis for Library Learning (Stitch).* POPL, 2023. DOI: `10.1145/3571234`.
3. Cao D. et al. *babble: Learning Better Abstractions with E-Graphs and Anti-Unification.* POPL, 2023. DOI: `10.1145/3571207`.
4. Grand G. et al. *LILO: Learning Interpretable Libraries by Compressing and Documenting Code.* ICLR, 2024.
5. Berlot-Attwell I., Sesterhenn T., Rudzicz F., Si X. *Is This LLM Library Learning? Evaluation Must Account For Compute and Behaviour.* EACL, 2026, pp. 3534–3568. DOI: `10.18653/v1/2026.eacl-long.163`.
6. Alur R. et al. *Syntax-Guided Synthesis (SyGuS).* FMCAD, 2013. DOI: `10.1109/FMCAD.2013.6679385`.
7. Alur R., Radhakrishna A., Udupa A. *Scaling Enumerative Program Synthesis via Divide and Conquer (EUSolver).* TACAS, 2017.
8. Nigam R., Thomas S., Li Z., Sampson A. *A Compiler Infrastructure for Accelerator Generators (Calyx).* ASPLOS, 2021. arXiv:2102.09713.
9. *Lean Language Reference: Validating a Lean Proof; Axioms.* Official documentation.
10. *CompCert C: A Trustworthy Compiler — Semantic Preservation.* Official manual.
11. Lopes N. P. et al. *Alive2: Bounded Translation Validation for LLVM.* PLDI, 2021.
12. Monniaux D., Boulmé S. *The Trusted Computing Base of the CompCert Verified Compiler.* ESOP, 2022. arXiv:2201.10280.
