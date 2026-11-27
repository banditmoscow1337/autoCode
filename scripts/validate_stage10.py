#!/usr/bin/env python3
"""Run full stage-10 pilot: idiom dataset, EUSolver training, mining, C/D selection, and balanced A-D test/shift evaluation."""
import argparse
import copy
import csv
import hashlib
import json
import platform
import shutil
import subprocess
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


def load(path):
    return json.loads(path.read_text(encoding="utf-8"))


def save(path, value):
    path.write_text(json.dumps(value, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")


def sha(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--go", default=shutil.which("go"))
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--online-limit-ns", type=int, default=1_000_000_000, help="Per-task CPU limit in ns for A-D pilot evaluation (default 1s)")
    parser.add_argument("--skip-tests", action="store_true", help="Skip go test/vet/race prelude")
    args = parser.parse_args()
    if not args.go:
        parser.error("Go must be on PATH or supplied with --go")

    go = str(Path(args.go).resolve())
    out = args.out.resolve()
    out.mkdir(parents=True, exist_ok=False)
    commands = []

    def run(name, command, expected=(0,), save_logs=True):
        print(name, flush=True)
        p = subprocess.run(command, cwd=ROOT, text=True, capture_output=True)
        commands.append({"name": name, "args": command, "exit_code": p.returncode})
        if save_logs:
            (out / (name + ".stdout.log")).write_text(p.stdout, encoding="utf-8")
            (out / (name + ".stderr.log")).write_text(p.stderr, encoding="utf-8")
        if p.returncode not in expected:
            raise RuntimeError(f"{name}: exit {p.returncode}\nSTDOUT:\n{p.stdout[-2000:]}\nSTDERR:\n{p.stderr[-2000:]}")
        return p.stdout

    version = run("go_version", [go, "version"]).strip()
    if not args.skip_tests:
        run("go_test", [go, "test", "-count=1", "./..."])
        run("go_vet", [go, "vet", "./..."])
        run("go_race", [go, "test", "-race", "-count=1", "./..."])

    dataset_cfg = ROOT / "configs/stage10_pilot_dataset.json"
    train_cfg = ROOT / "configs/stage10_pilot_training.json"
    mine_cfg = ROOT / "configs/stage8_mining.json"
    c_cfg = ROOT / "configs/stage10_c.json"
    d_cfg = ROOT / "configs/stage10_d.json"

    pilot_dir = out / "pilot"
    train_root = out / "train"
    pool_root = out / "pool"
    select_root = out / "select"
    eval_root = out / "eval"
    for d in (train_root, pool_root, select_root, eval_root):
        d.mkdir(parents=True, exist_ok=True)

    train_summaries, mine_summaries, select_summaries = [], [], []
    eval_rows = []
    prep_cpu_by_variant = {"A": 0, "B": 0, "C": 0, "D": 0}
    selected_blocks_by_variant = {"C": [], "D": []}

    with tempfile.TemporaryDirectory(prefix="autocode-stage10-") as scratch:
        temp = Path(scratch)
        exe = str(temp / "bv4tool")
        run("go_build", [go, "build", "-o", exe, "./cmd/bv4tool"])
        exe_hash = sha(Path(exe))

        # 1. Generate and audit stage-10 idiom pilot dataset.
        gen = json.loads(run("generate_pilot", [exe, "generate", "-config", str(dataset_cfg), "-out", str(pilot_dir)]))
        audit = json.loads(run("audit_pilot", [exe, "audit-dataset", str(pilot_dir)]))
        assert audit["status"] == "PASS" and audit["function_leaks"] == 0 and audit["family_leaks"] == 0
        manifest = load(pilot_dir / "manifest.json")
        seeds = manifest["config"]["seeds"]

        # 2. Physically isolated train-only and tune-only views.
        train_view = temp / "train-only"
        tune_view = temp / "tune-only"
        for view, split in ((train_view, "train"), (tune_view, "tune")):
            view.mkdir()
            shutil.copyfile(pilot_dir / "manifest.json", view / "manifest.json")
            for entry in manifest["tasks"]:
                if entry["origin"]["split"] == split:
                    dst = view / entry["path"]
                    dst.parent.mkdir(parents=True, exist_ok=True)
                    shutil.copyfile(pilot_dir / entry["path"], dst)

        base_a_template = load(train_cfg)["run"]

        # 3. Per-seed training, mining, C/D selection, and balanced A-D evaluation on test & shift.
        for seed in seeds:
            tr_dir = train_root / f"seed_{seed}"
            tr = json.loads(run(f"train_{seed}", [exe, "train", "-config", str(train_cfg), "-dataset", str(train_view), "-seed", str(seed), "-out", str(tr_dir)]))
            tr_audit = json.loads(run(f"audit_train_{seed}", [exe, "audit-training", str(tr_dir)]))
            assert tr == tr_audit and tr["complete"]
            train_summaries.append({"seed": seed, **tr})
            prep_cpu_by_variant["B"] += tr["preparation_cpu_ns"]

            pl_dir = pool_root / f"seed_{seed}"
            pl = json.loads(run(f"mine_{seed}", [exe, "mine", "-config", str(mine_cfg), "-corpus", str(tr_dir), "-out", str(pl_dir)]))
            pl_audit = json.loads(run(f"audit_pool_{seed}", [exe, "audit-library", "-corpus", str(tr_dir), str(pl_dir)]))
            assert pl == pl_audit and pl["complete"]
            mine_summaries.append({"seed": seed, **pl})

            c_dir = select_root / f"c_{seed}"
            c_sel = json.loads(run(f"select_C_{seed}", [exe, "select", "-config", str(c_cfg), "-corpus", str(tr_dir), "-pool", str(pl_dir), "-out", str(c_dir)]))
            c_audit = json.loads(run(f"audit_C_{seed}", [exe, "audit-selection", "-corpus", str(tr_dir), "-pool", str(pl_dir), str(c_dir)]))
            assert c_sel == c_audit and c_sel["complete"]
            select_summaries.append({"seed": seed, **c_sel})
            prep_cpu_by_variant["C"] += c_sel["preparation_cpu_ns"]
            selected_blocks_by_variant["C"].append(c_sel["selected_blocks"])

            d_dir = select_root / f"d_{seed}"
            d_sel = json.loads(run(f"select_D_{seed}", [exe, "select", "-config", str(d_cfg), "-corpus", str(tr_dir), "-pool", str(pl_dir), "-dataset", str(tune_view), "-out", str(d_dir)]))
            d_audit = json.loads(run(f"audit_D_{seed}", [exe, "audit-selection", "-corpus", str(tr_dir), "-pool", str(pl_dir), "-dataset", str(tune_view), str(d_dir)]))
            assert d_sel == d_audit and d_sel["complete"]
            select_summaries.append({"seed": seed, **d_sel})
            prep_cpu_by_variant["D"] += d_sel["preparation_cpu_ns"]
            selected_blocks_by_variant["D"].append(d_sel["selected_blocks"])

            # Prepare frozen online configs for A, B, C, D with identical online CPU limit.
            cfg_a = copy.deepcopy(base_a_template)
            cfg_a["purpose"] = "online"
            cfg_a["seed"] = seed
            cfg_a["cpu_limits_with_scopes"][0]["limit_ns"] = args.online_limit_ns

            cfg_b = load(tr_dir / "b_config.json")
            cfg_b["cpu_limits_with_scopes"][0]["limit_ns"] = args.online_limit_ns

            cfg_c = load(c_dir / "frozen_config.json")
            cfg_c["cpu_limits_with_scopes"][0]["limit_ns"] = args.online_limit_ns

            cfg_d = load(d_dir / "frozen_config.json")
            cfg_d["cpu_limits_with_scopes"][0]["limit_ns"] = args.online_limit_ns

            cfg_paths = {}
            for variant, cfg_obj in (("A", cfg_a), ("B", cfg_b), ("C", cfg_c), ("D", cfg_d)):
                cp = eval_root / f"online_{variant}_{seed}.json"
                save(cp, cfg_obj)
                cfg_paths[variant] = cp

            variants = ("A", "B", "C", "D")
            eval_entries = [e for e in manifest["tasks"] if e["origin"]["seed"] == seed and e["origin"]["split"] in ("test", "shift")]
            for idx, entry in enumerate(eval_entries):
                split = entry["origin"]["split"]
                task_path = pilot_dir / entry["path"]
                # Rotate variant order per task to balance thermal throttling on passive-cooled hosts.
                order = [variants[(idx + k) % 4] for k in range(4)]
                for variant in order:
                    rd = eval_root / f"s{seed}_{split}_{idx:03d}_{variant}"
                    out_txt = run(
                        f"eval_s{seed}_{split}_{idx:03d}_{variant}",
                        [exe, "run", "-config", str(cfg_paths[variant]), "-out", str(rd), str(task_path)],
                        expected=(0, 1, 2),
                        save_logs=False,
                    )
                    res = json.loads(out_txt)
                    eval_rows.append({
                        "seed": seed,
                        "split": split,
                        "task_id": entry["task_id"],
                        "variant": variant,
                        "status": res["terminal"]["status"],
                        "reason": res["terminal"].get("reason", ""),
                        "cpu_ns": res["resources"]["total_cpu_ns"],
                        "wall_ns": res["resources"]["wall_ns"],
                        "peak_memory_bytes": res["resources"]["peak_memory_bytes"],
                        "candidates": res["stats"]["tested_candidates"],
                        "counterexamples": res["stats"]["counterexamples"],
                        "expanded_size": res.get("expanded_size", ""),
                        "actual_macro_calls": res.get("actual_macro_calls", 0),
                    })

    csv_path = out / "pilot_eval.csv"
    with csv_path.open("w", newline="", encoding="utf-8") as f:
        writer = csv.DictWriter(f, fieldnames=list(eval_rows[0]))
        writer.writeheader()
        writer.writerows(eval_rows)

    aggregate = {}
    for variant in ("A", "B", "C", "D"):
        v_rows = [r for r in eval_rows if r["variant"] == variant]
        test_rows = [r for r in v_rows if r["split"] == "test"]
        shift_rows = [r for r in v_rows if r["split"] == "shift"]
        online_cpu = sum(r["cpu_ns"] for r in v_rows)
        aggregate[variant] = {
            "test_solved": sum(1 for r in test_rows if r["status"] == "SOLVED"),
            "test_total": len(test_rows),
            "shift_solved": sum(1 for r in shift_rows if r["status"] == "SOLVED"),
            "shift_total": len(shift_rows),
            "macro_calls": sum(r["actual_macro_calls"] for r in v_rows),
            "prep_cpu_ns": prep_cpu_by_variant[variant],
            "online_cpu_ns": online_cpu,
            "total_cpu_ns": prep_cpu_by_variant[variant] + online_cpu,
        }

    summary = {
        "schema_version": "1.0.0",
        "stage": 10,
        "go_version": version,
        "platform": platform.platform(),
        "executable_sha256": exe_hash,
        "online_limit_ns": args.online_limit_ns,
        "pilot_dataset": gen,
        "training": train_summaries,
        "mining": mine_summaries,
        "selection": select_summaries,
        "selected_blocks": selected_blocks_by_variant,
        "aggregate_eval": aggregate,
        "eval_csv": str(csv_path),
    }
    save(out / "summary.json", summary)
    print(json.dumps({
        "stage": 10,
        "train_solved": sum(s["solved"] for s in train_summaries),
        "train_total": sum(s["tasks"] for s in train_summaries),
        "repeated_candidates": sum(s["candidates_in_multiple_tasks"] for s in mine_summaries),
        "selected_blocks": selected_blocks_by_variant,
        "aggregate_eval": aggregate,
        "summary": str(out / "summary.json"),
    }, indent=2), flush=True)


if __name__ == "__main__":
    main()
