#!/usr/bin/env python3
"""Reproduce stage 6 using pilot data; never generate the final main corpus."""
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
    parser.add_argument("--out", type=Path, required=True)
    args = parser.parse_args()
    if not args.go:
        parser.error("Go must be on PATH or specified with --go")
    go = str(Path(args.go).resolve())
    out = args.out.resolve()
    out.mkdir(parents=True, exist_ok=False)
    commands = []

    def run(name, command, expected=0):
        print(name, flush=True)
        p = subprocess.run(command, cwd=ROOT, text=True, capture_output=True)
        commands.append({"name": name, "args": command, "exit_code": p.returncode})
        (out / (name + ".stdout.log")).write_text(p.stdout, encoding="utf-8")
        (out / (name + ".stderr.log")).write_text(p.stderr, encoding="utf-8")
        if p.returncode != expected:
            raise RuntimeError(f"{name}: expected {expected}, got {p.returncode}: {p.stdout[-2000:]}\n{p.stderr}")
        return p.stdout

    version = run("go_version", [go, "version"]).strip()
    run("go_test", [go, "test", "-count=1", "-v", "./..."])
    run("go_vet", [go, "vet", "./..."])
    run("go_race", [go, "test", "-race", "-count=1", "./..."])

    with tempfile.TemporaryDirectory(prefix="autocode-stage6-") as scratch:
        temp = Path(scratch)
        exe = str(temp / "bv4tool")
        run("go_build", [go, "build", "-o", exe, "./cmd/bv4tool"])
        config = ROOT / "configs/stage6_pilot.json"
        pilot = out / "pilot"
        result = json.loads(run("generate_pilot", [exe, "generate", "-config", str(config), "-out", str(pilot)]))
        repeated = temp / "repeat"
        again = json.loads(run("repeat_pilot", [exe, "generate", "-config", str(config), "-out", str(repeated)]))
        assert result == again, "identical config produced different dataset or audit"

        def file_hashes(directory):
            return {p.relative_to(directory).as_posix(): hashlib.sha256(p.read_bytes()).hexdigest()
                    for p in sorted(directory.rglob("*")) if p.is_file()}

        assert file_hashes(pilot) == file_hashes(repeated), "export is not byte-reproducible"
        audit = json.loads(run("audit_pilot", [exe, "audit-dataset", str(pilot)]))
        manifest = json.loads((pilot / "manifest.json").read_text())
        bundle_gz = pilot / "private/bundle.json.gz"
        if bundle_gz.exists():
            with gzip.open(bundle_gz, "rt", encoding="utf-8") as f:
                bundle = json.load(f)
        else:
            bundle = json.loads((pilot / "private/bundle.json").read_text())
        assert audit["task_count"] == 360 and audit["checked_task_inputs"] == 92160

        # An independent implementation of the documented fingerprint encoding.
        fingerprints, families, groups = set(), set(), set()
        counts, sizes, depths, ops = Counter(), {}, {}, {}
        for r, entry in zip(bundle["records"], manifest["tasks"]):
            task = json.loads((pilot / entry["path"]).read_text())
            assert task == r["task"] and set(task) == {"schema_version", "protocol_id", "protocol_version", "semantics_id", "task_id", "expected_outputs"}
            fingerprint = hashlib.sha256(b"bv4-function-sha256-v1\0" + task["semantics_id"].encode() + b"\0" + bytes(task["expected_outputs"])).hexdigest()
            assert fingerprint == r["identity"]["function_fingerprint"]
            assert fingerprint not in fingerprints and r["identity"]["family_id"] not in families and r["group_id"] not in groups
            fingerprints.add(fingerprint); families.add(r["identity"]["family_id"]); groups.add(r["group_id"])
            split, seed = r["origin"]["split"], r["origin"]["seed"]
            counts[(split, seed)] += 1
            sizes.setdefault(split, Counter())[r["expanded_operations"]] += 1
            depths.setdefault(split, Counter())[r["depth"]] += 1
            ops.setdefault(split, Counter()).update(n["op"] for n in r["reference"]["graph"]["nodes"] if n["op"] not in ("INPUT", "CONST"))
        for seed in [17, 29, 43]:
            for split, count in [("train", 40), ("tune", 20), ("test", 40), ("shift", 20)]:
                assert counts[(split, seed)] == count

        # Validation-only main namespace, separate ID and tiny quotas. The
        # actual configs/stage6_main.json is intentionally never used here.
        main_config = json.loads((ROOT / "configs/stage6_main.json").read_text())
        main_config["dataset_id"] = "stage6-validation-main-v1"
        main_config["seeds"] = [17]
        for p in main_config["profiles"]:
            p["count_per_seed"] = 2
        validation_config = out / "validation_main_config.json"
        save(validation_config, main_config)
        main_dir = out / "validation_main"
        run("reject_main_without_pilot", [exe, "generate", "-config", str(validation_config), "-out", str(main_dir)], 2)
        run("generate_validation_main", [exe, "generate", "-config", str(validation_config), "-out", str(main_dir), "-exclude", str(pilot)])
        run("reject_main_audit_without_pilot", [exe, "audit-dataset", str(main_dir)], 2)
        joint_audit = json.loads(run("audit_pilot_and_validation_main", [exe, "audit-dataset", str(main_dir), str(pilot)]))
        assert joint_audit["task_count"] == 368

        tampered = temp / "tampered"
        shutil.copytree(pilot, tampered)
        task_path = tampered / manifest["tasks"][0]["path"]
        bad = json.loads(task_path.read_text()); bad["expected_outputs"][255] ^= 1; save(task_path, bad)
        run("reject_tampered_table", [exe, "audit-dataset", str(tampered)], 2)
        run("reject_overwrite", [exe, "generate", "-config", str(config), "-out", str(pilot)], 2)

    stats = bundle["pool_stats"]
    with (out / "pilot_stats.csv").open("w", newline="", encoding="utf-8") as f:
        writer = csv.DictWriter(f, fieldnames=list(stats[0])); writer.writeheader(); writer.writerows(stats)
    proposals = sum(s["proposed"] for s in stats)
    constants = sum(s["constant_functions"] for s in stats)
    trivial = sum(s["at_most_one_operation_functions"] for s in stats)
    source_files = sorted(set(ROOT.rglob("*.go")) | {ROOT / "go.mod"} |
                          set((ROOT / "scripts").glob("*.py")) | set((ROOT / "configs").glob("*.json")))
    summary = {
        "schema_version": "1.0.0", "stage": 6, "go_version": version, "platform": platform.platform(),
        "pilot_tasks": 360, "independent_selected_groups": len(groups), "pilot_candidates": proposals,
        "constant_candidates": constants, "constant_rate": constants / proposals,
        "at_most_one_operation_candidates": trivial, "at_most_one_operation_rate": trivial / proposals,
        "seen_identity_pairs": len(bundle["seen_identities"]), "byte_reproducible": True,
        "pilot_bundle_digest": result["bundle_digest"], "audit": audit, "joint_validation_audit": joint_audit,
        "selected_size_histograms": sizes, "selected_depth_histograms": depths, "selected_operation_counts": ops,
        "final_main_dataset_generated": False, "solver_run_on_held_out_tasks": False,
        "commands": commands,
        "source_sha256": {p.relative_to(ROOT).as_posix(): hashlib.sha256(p.read_bytes()).hexdigest() for p in source_files},
        "limitations": [
            "Reference size is not proven minimal function complexity; only <=1-operation equivalence is filtered.",
            "Family equivalence is the documented full leaf-template rule, not all mathematical relatedness.",
            "Generate final main data only after stage-10 freeze, excluding EVERY pilot version used in development.",
            "Audit verifies supplied archives; it cannot establish that humans never inspected a final test.",
            "Validation main is an engineering fixture and must never be used for confirmatory comparisons."
        ]
    }
    save(out / "summary.json", summary)
    print(json.dumps({"pilot_tasks": 360, "audit": audit["status"], "summary": str(out / "summary.json")}), flush=True)


if __name__ == "__main__":
    main()
