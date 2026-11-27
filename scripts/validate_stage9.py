#!/usr/bin/env python3
"""Reproduce stage 9 from the exact saved training corpora and checked pools."""
import argparse
import copy
import hashlib
import json
import platform
import shutil
import subprocess
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


def load(path):
    return json.loads(path.read_text())


def save(path, value):
    path.write_text(json.dumps(value, ensure_ascii=False, indent=2) + "\n")


def sha(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--go", default=shutil.which("go"))
    parser.add_argument("--corpora", type=Path, default=ROOT / "validation/stage7")
    parser.add_argument("--pools", type=Path, default=ROOT / "validation/stage8")
    parser.add_argument("--dataset", type=Path, default=ROOT / "validation/stage6/pilot")
    parser.add_argument("--out", type=Path, required=True)
    args = parser.parse_args()
    if not args.go:
        parser.error("Go required in PATH or --go")
    go = str(Path(args.go).resolve())
    out, corpora, pools, dataset = (p.resolve() for p in (args.out, args.corpora, args.pools, args.dataset))
    out.mkdir(parents=True, exist_ok=False)
    commands, summaries, replays, ablations = [], [], [], []

    def run(name, command, expected=(0,)):
        print(name, flush=True)
        with (out / (name + ".stdout.log")).open("w") as stdout, (out / (name + ".stderr.log")).open("w") as stderr:
            result = subprocess.run(command, cwd=ROOT, stdout=stdout, stderr=stderr, text=True)
        commands.append({"name": name, "args": command, "exit_code": result.returncode})
        save(out / "commands.json", commands)
        if result.returncode not in expected:
            raise RuntimeError(f"{name}: exit {result.returncode}; see saved logs")
        return (out / (name + ".stdout.log")).read_text()

    version = run("go_version", [go, "version"]).strip()
    run("go_test", [go, "test", "-count=1", "-v", "./..."])
    run("go_vet", [go, "vet", "./..."])
    run("go_race", [go, "test", "-race", "-count=1", "./..."])

    with tempfile.TemporaryDirectory(prefix="autocode-stage9-") as temporary:
        temp = Path(temporary)
        exe = str(temp / "bv4tool")
        run("go_build", [go, "build", "-o", exe, "./cmd/bv4tool"])
        executable_hash = sha(Path(exe))
        # The selector can access only the public manifest and 4 tune tables
        # per seed. Reference, train, test and shift files are physically absent.
        view = temp / "tune-only"
        view.mkdir()
        shutil.copyfile(dataset / "manifest.json", view / "manifest.json")
        manifest = load(dataset / "manifest.json")
        for seed in (17, 29, 43):
            entries = sorted((e for e in manifest["tasks"] if e["origin"]["split"] == "tune" and e["origin"]["seed"] == seed), key=lambda e: e["task_id"])[:4]
            for entry in entries:
                destination = view / entry["path"]
                destination.parent.mkdir(parents=True, exist_ok=True)
                shutil.copyfile(dataset / entry["path"], destination)

        for seed in (17, 29, 43):
            corpus, pool = corpora / f"seed_{seed}", pools / f"seed_{seed}"
            source_hash, pool_hash = sha(corpus / "corpus.json"), sha(pool / "pool.json")
            base = ["-corpus", str(corpus), "-pool", str(pool)]
            for variant in ("C", "D"):
                dest = out / f"{variant.lower()}_{seed}"
                config = ROOT / f"configs/stage9_{variant.lower()}.json"
                data_flags = ["-dataset", str(view)] if variant == "D" else []
                selected = json.loads(run(f"select_{variant}_{seed}", [exe, "select", "-config", str(config), *base, *data_flags, "-out", str(dest)]))
                audited = json.loads(run(f"audit_{variant}_{seed}", [exe, "audit-selection", *base, *data_flags, str(dest)]))
                assert selected == audited and selected["complete"]
                record, ledger, frozen = (load(dest / name) for name in ("selection.json", "ledger.json", "frozen_config.json"))
                assert record["corpus_digest"] == source_hash and record["pool_digest"] == pool_hash
                assert selected["selected_blocks"] <= 32 and selected["evaluations"] <= 25
                assert ledger["selection_cpu_ns"] == ledger["parent_cpu_ns"] + ledger["trial_worker_cpu_ns"]
                assert ledger["trial_total_cpu_ns"] == ledger["trial_worker_cpu_ns"] + ledger["trial_supervisor_cpu_ns"]
                assert ledger["preparation_cpu_ns"] == sum(ledger["preparation"].get(k, 0) for k in ("training_cpu_ns", "weight_fitting_cpu_ns", "mining_cpu_ns", "block_checks_cpu_ns", "selection_cpu_ns"))
                assert sha(corpus / "corpus.json") == source_hash and sha(pool / "pool.json") == pool_hash
                summaries.append({"seed": seed, **selected})
                if variant == "C":
                    repeat = temp / f"repeat_c_{seed}"
                    run(f"repeat_C_{seed}", [exe, "select", "-config", str(config), *base, "-out", str(repeat)])
                    assert (dest / "selection.json").read_bytes() == (repeat / "selection.json").read_bytes()
                    replays.append(seed)
                # Alter an objective and rebind the outer file hash: audit must
                # recompute the objective, not just trust a checksum envelope.
                bad = temp / f"tampered_{variant}_{seed}"
                shutil.copytree(dest, bad)
                tampered = load(bad / "selection.json")
                if variant == "C":
                    tampered["evaluations"][0]["description_length"] += 1
                else:
                    tampered["evaluations"][0]["score"]["solved"] += 1
                save(bad / "selection.json", tampered)
                altered_ledger = load(bad / "ledger.json")
                altered_ledger["record_digest"] = sha(bad / "selection.json")
                save(bad / "ledger.json", altered_ledger)
                run(f"reject_objective_{variant}_{seed}", [exe, "audit-selection", *base, *data_flags, str(bad)], (2,))

            # Exercise the real trained B weights and the C/D empty-library
            # path, comparing the complete deterministic search result.
            baseline = load(corpus / "b_config.json")["search"]
            baseline["max_operations"] = 2
            result_b = None
            for variant in ("B", "C", "D"):
                cfg = copy.deepcopy(baseline)
                cfg["variant"] = variant
                cfg.pop("blocks", None)
                config_path = out / f"ablation_{variant}_{seed}.json"
                save(config_path, cfg)
                result = json.loads(run(f"ablation_{variant}_{seed}", [exe, "solve", "-config", str(config_path), str(ROOT / "examples/tasks/add.json")]))
                result["config"]["variant"] = "B"
                if result_b is None:
                    result_b = result
                else:
                    assert result == result_b
            ablations.append(seed)

        # A positive mechanism control with a block actually mined in stage 8.
        # It is explicitly independent of the empirical C/D selection outcome.
        demo = pools / "control_maximum"
        demo_summary, demo_pool = load(demo / "summary.json"), load(demo / "pool.json")
        definition = next(c["definition"] for c in demo_pool["candidates"] if c["definition"]["block_id"] == demo_summary["extracted_block"])
        base = load(corpora / "seed_17/b_config.json")["search"]
        base["max_operations"] = 2
        base["operation_weights"] = {op: 1 for op in base["operation_weights"]}
        controls = []
        for variant in ("C", "D"):
            cfg = copy.deepcopy(base)
            cfg["variant"], cfg["blocks"] = variant, [definition]
            config = out / f"control_{variant}.json"
            save(config, cfg)
            result_dir = out / f"control_{variant}"
            result = json.loads(run(f"control_{variant}", [exe, "solve", "-config", str(config), "-out", str(result_dir), str(ROOT / "examples/tasks/max_u4.json")]))
            assert any(n["op"] == "CALL" for n in result["solution"]["graph"]["nodes"])
            run(f"verify_control_{variant}", [exe, "verify", str(result_dir / "solution.json"), str(ROOT / "examples/tasks/max_u4.json")])
            result["config"]["variant"] = "C"
            controls.append(result)
        assert controls[0] == controls[1]

        # Enforced whole-selection budget leaves a complete, auditable empty
        # result and charges validation overhead, including observed overshoot.
        cfg = load(ROOT / "configs/stage9_d.json")
        cfg["selection_cpu_limit_ns"] = 1000000
        config = out / "budget_stop_config.json"
        save(config, cfg)
        common = ["-corpus", str(corpora / "seed_17"), "-pool", str(pools / "seed_17"), "-dataset", str(view)]
        result_dir = out / "budget_stop"
        stopped = json.loads(run("budget_stop", [exe, "select", "-config", str(config), *common, "-out", str(result_dir)]))
        assert stopped["stop_reason"] == "SELECTION_CPU_LIMIT" and stopped["selected_blocks"] == 0
        run("audit_budget_stop", [exe, "audit-selection", *common, str(result_dir)])

    sources = sorted(set(ROOT.rglob("*.go")) | {ROOT / "go.mod", ROOT / "protocol/protocol.json", ROOT / "protocol/protocol.md"} | set((ROOT / "scripts").glob("*.py")) | set((ROOT / "configs").glob("*.json")))
    summary = {
        "schema_version": "1.0.0", "stage": 9, "go_version": version, "platform": f"{platform.system()} {platform.machine()}",
        "executable_sha256": executable_hash, "variants": summaries,
        "deterministic_C_replays": replays, "exact_B_ablation_seeds": ablations,
        "positive_macro_control": {"C_D_identical": True, "size": controls[0]["checks"][-1]["verification"]["expanded_size"], "candidate_order_digest": controls[0]["candidate_order_digest"]},
        "budget_stop": stopped, "training_repeated": False, "pool_modified": False,
        "test_or_shift_tables_used": False, "private_reference_graphs_used": False,
        "tune_inputs": "public manifest plus first four tune tables for each seed; other dataset files physically absent",
        "source_sha256": {p.relative_to(ROOT).as_posix(): sha(p) for p in sources}, "commands": commands,
        "limitations": [
            "This is stage-9 engineering validation, not the full pilot or equal-total-budget comparison.",
            "The positive mined-maximum control uses unit primitive weights and does not establish empirical selection benefit.",
            "D replays decisions from frozen receipts; live CPU timing and chosen libraries need not be bit-identical on rerun.",
            "C's fixed atom code and occurrence compression are greedy heuristics, not globally minimal encodings.",
            "Library bounds apply to compact representations as well as the expanded primitive size; the full primitive domain remains available.",
        ],
    }
    save(out / "summary.json", summary)
    print(json.dumps({"summary": str(out / "summary.json"), "variants": summaries}))


if __name__ == "__main__":
    main()
