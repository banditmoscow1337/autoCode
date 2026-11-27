#!/usr/bin/env python3
"""Reproduce stage 7: A on all pilot train tasks, frozen B, no held-out search."""
import argparse
import csv
import gzip
import hashlib
import json
import platform
import shutil
import subprocess
import tempfile
from collections import Counter
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


def save(path, value):
    path.write_text(json.dumps(value, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--go", default=shutil.which("go"))
    parser.add_argument("--dataset", type=Path, default=ROOT / "validation/stage6/pilot")
    parser.add_argument("--out", type=Path, required=True)
    args = parser.parse_args()
    if not args.go:
        parser.error("Go must be on PATH or supplied with --go")
    go = str(Path(args.go).resolve())
    out = args.out.resolve()
    out.mkdir(parents=True, exist_ok=False)
    commands, rows, summaries, controls = [], [], [], []

    def run(name, command, expected=(0,)):
        print(name, flush=True)
        # Files are preserved even when a command fails or the script stops.
        with (out / (name + ".stdout.log")).open("w") as stdout, (out / (name + ".stderr.log")).open("w") as stderr:
            p = subprocess.run(command, cwd=ROOT, text=True, stdout=stdout, stderr=stderr)
        commands.append({"name": name, "args": command, "exit_code": p.returncode})
        save(out / "commands.json", commands)
        if p.returncode not in expected:
            raise RuntimeError(f"{name}: unexpected exit {p.returncode}; see saved logs")
        return (out / (name + ".stdout.log")).read_text()

    version = run("go_version", [go, "version"]).strip()
    run("go_test", [go, "test", "-count=1", "-v", "./..."])
    run("go_vet", [go, "vet", "./..."])
    run("go_race", [go, "test", "-race", "-count=1", "./..."])
    dataset = args.dataset.resolve()
    manifest = json.loads((dataset / "manifest.json").read_text())
    config = ROOT / "configs/stage7_training.json"

    with tempfile.TemporaryDirectory(prefix="autocode-stage7-") as scratch:
        temp = Path(scratch)
        exe = str(temp / "bv4tool")
        run("go_build", [go, "build", "-o", exe, "./cmd/bv4tool"])
        executable_digest = hashlib.sha256(Path(exe).read_bytes()).hexdigest()
        # Physically exclude private graphs and every held-out table. Copy only
        # the public manifest and train tables, using observed manifest paths.
        public = temp / "train-only"
        public.mkdir()
        shutil.copyfile(dataset / "manifest.json", public / "manifest.json")
        for entry in manifest["tasks"]:
            if entry["origin"]["split"] == "train":
                target = public / entry["path"]
                target.parent.mkdir(parents=True, exist_ok=True)
                shutil.copyfile(dataset / entry["path"], target)

        for seed in manifest["config"]["seeds"]:
            directory = out / f"seed_{seed}"
            summary = json.loads(run(f"train_{seed}", [exe, "train", "-config", str(config), "-dataset", str(public), "-seed", str(seed), "-out", str(directory)]))
            audited = json.loads(run(f"audit_{seed}", [exe, "audit-training", str(directory)]))
            assert summary == audited and summary["tasks"] == 40 and summary["attempted"] == 40
            corpus = json.loads((directory / "corpus.json").read_text())
            model = json.loads((directory / "model.json").read_text())
            counts = Counter()
            expected_ids = [e["task_id"] for e in manifest["tasks"] if e["origin"]["split"] == "train" and e["origin"]["seed"] == seed]
            assert [x["task"]["task_id"] for x in corpus["inputs"]] == expected_ids
            for attempt in corpus["attempts"]:
                rd = directory / "runs" / f"{attempt['index']:06d}"
                result = json.loads((rd / "result.json").read_text())
                with gzip.open(rd / "events.jsonl.gz", "rt") as f:
                    events = [json.loads(line) for line in f]
                assert [e["sequence"] for e in events] == list(range(1, len(events) + 1))
                assert all(e["run_id"] == result["run_id"] for e in events)
                terminals = [e["data"] for e in events if e["event"] == "RUN_TERMINAL"]
                assert terminals == [result["terminal"]]
                assert events[-1]["event"] == "RUN_ACCOUNTED"
                assert events[-1]["data"]["resources"] == result["resources"]
                with (rd / "summary.csv").open(newline="") as f:
                    rows.extend(csv.DictReader(f))
                if attempt["status"] == "SOLVED":
                    assert attempt["accepted"] == result["solution"]
                    counts.update(n["op"] for n in attempt["accepted"]["graph"]["nodes"] if n["op"] not in ("INPUT", "CONST"))
                else:
                    assert "accepted" not in attempt and "solution" not in result
            # Independent exact-integer implementation of the frozen recipe.
            maximum = max(counts.values(), default=0) + 1
            for f in model["frequencies"]:
                numerator = counts[f["op"]] + 1
                k = 0
                while numerator * 2**k < maximum:
                    k += 1
                assert f["count"] == counts[f["op"]]
                assert f["probability_numerator"] == numerator
                assert f["probability_denominator"] == sum(counts.values()) + 11
                assert f["weight"] == k + 1 == model["operation_weights"][f["op"]]
            summaries.append({"seed": seed, **summary, "model_state": model["state"], "operation_counts": dict(counts), "operation_weights": model["operation_weights"]})

            # Known engineering controls, outside experimental split tables.
            b_path = directory / "b_config.json"
            a = json.loads(config.read_text())["run"]
            a["purpose"], a["seed"] = "online", seed
            a_path = directory / "a_control_config.json"
            save(a_path, a)
            for name in ["add", "cegis_demo"]:
                pair = {}
                for variant, cfg_path in [("A", a_path), ("B", b_path)]:
                    rd = out / f"control_{seed}_{variant}_{name}"
                    r = json.loads(run(rd.name, [exe, "run", "-config", str(cfg_path), "-out", str(rd), str(ROOT / "examples/tasks" / (name + ".json"))], (0, 1, 2)))
                    # A known easy control should still finish; a changed search
                    # order may stop on a harder control and must remain visible.
                    if name == "add":
                        assert r["terminal"]["status"] == "SOLVED"
                    if r["terminal"]["status"] == "SOLVED":
                        run(rd.name + "_verify", [exe, "verify", str(rd / "solution.json"), str(ROOT / "examples/tasks" / (name + ".json"))])
                    assert r["resources"]["cost_components_cpu_ns"]["training"] == 0
                    pair[variant] = r
                    controls.append({"seed": seed, "task": name, "variant": variant, "status": r["terminal"]["status"], "candidates": r["stats"]["tested_candidates"], "cpu_ns": r["resources"]["total_cpu_ns"]})
                assert pair["A"]["manifest"]["grammar_fingerprint"] == pair["B"]["manifest"]["grammar_fingerprint"]
                assert pair["A"]["manifest"]["library_manifest_digest"] == pair["B"]["manifest"]["library_manifest_digest"]

    with (out / "training_runs.csv").open("w", newline="") as f:
        writer = csv.DictWriter(f, fieldnames=list(rows[0]))
        writer.writeheader(); writer.writerows(rows)
    source_files = sorted(set(ROOT.rglob("*.go")) | {ROOT / "go.mod"} | set((ROOT / "scripts").glob("*.py")) | set((ROOT / "configs").glob("*.json")))
    summary = {
        "schema_version": "1.0.0", "stage": 7, "go_version": version, "platform": platform.platform(),
        "executable_sha256": executable_digest,
        "dataset_manifest_sha256": hashlib.sha256((dataset / "manifest.json").read_bytes()).hexdigest(),
        "pilot_bundle_digest": manifest["bundle_digest"],
        "training_tasks": len(rows), "solved": sum(s["solved"] for s in summaries),
        "seeds": summaries, "controls": controls,
        "reference_graphs_available_to_training": False,
        "solver_run_on_held_out_tasks": False, "final_main_dataset_generated": False,
        "model_refits_identical": True, "preparation_scope": "once_per_variant_per_corpus",
        "commands": commands,
        "source_sha256": {p.relative_to(ROOT).as_posix(): hashlib.sha256(p.read_bytes()).hexdigest() for p in source_files},
        "limitations": [
            "Pilot training only; controls do not establish a B-versus-A performance benefit.",
            "Resource timing is measured, not byte-reproducible; weighted search is deterministic for a fixed configuration.",
            "Engineering stops remain ERROR, not EXHAUSTED; unsuccessful runs are retained.",
            "C/D attribution here covers shared preparation only; later stages must add mining, checks and selection."
        ],
    }
    save(out / "summary.json", summary)
    print(json.dumps({"training_tasks": len(rows), "solved": summary["solved"], "summary": str(out / "summary.json")}), flush=True)


if __name__ == "__main__":
    main()
