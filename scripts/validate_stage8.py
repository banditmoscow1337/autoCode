#!/usr/bin/env python3
"""Validate stage 8 using the exact saved stage-7 corpora, without retraining."""
import argparse
import hashlib
import json
import platform
import shutil
import subprocess
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


def save(path, value):
    path.write_text(json.dumps(value, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")


def sha(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--go", default=shutil.which("go"))
    parser.add_argument("--corpora", type=Path, default=ROOT / "validation/stage7")
    parser.add_argument("--out", type=Path, required=True)
    args = parser.parse_args()
    if not args.go:
        parser.error("Go must be on PATH or supplied with --go")
    go = str(Path(args.go).resolve())
    out, corpora = args.out.resolve(), args.corpora.resolve()
    out.mkdir(parents=True, exist_ok=False)
    commands = []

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
    config = ROOT / "configs/stage8_mining.json"
    summaries, corpus_digests, transfers, replay = [], {}, [], []
    with tempfile.TemporaryDirectory(prefix="autocode-stage8-") as scratch:
        temporary = Path(scratch)
        exe = str(temporary / "bv4tool")
        run("go_build", [go, "build", "-o", exe, "./cmd/bv4tool"])
        exe_hash = sha(Path(exe))
        for seed in (17, 29, 43):
            corpus = corpora / f"seed_{seed}"
            training = json.loads(run(f"audit_training_{seed}", [exe, "audit-training", str(corpus)]))
            corpus_digests[str(seed)] = sha(corpus / "corpus.json")
            mined = out / f"seed_{seed}"
            summary = json.loads(run(f"mine_{seed}", [exe, "mine", "-config", str(config), "-corpus", str(corpus), "-out", str(mined)]))
            audited = json.loads(run(f"audit_library_{seed}", [exe, "audit-library", "-corpus", str(corpus), str(mined)]))
            assert summary == audited and summary["complete"]
            assert summary["accepted_solutions"] == training["solved"]
            assert summary["corpus_digest"] == corpus_digests[str(seed)]
            assert summary["pool_digest"] == sha(mined / "pool.json")
            summaries.append({"seed": seed, **summary})
            repeat = temporary / f"repeat_{seed}"
            run(f"repeat_{seed}", [exe, "mine", "-config", str(config), "-corpus", str(corpus), "-out", str(repeat)])
            assert (repeat / "pool.json").read_bytes() == (mined / "pool.json").read_bytes()
            replay.append(seed)
            pool = json.loads((mined / "pool.json").read_text())
            c = json.loads((corpus / "corpus.json").read_text())
            for candidate in pool["candidates"]:
                assert candidate["distinct_task_support"] == len({o["task_id"] for o in candidate["origins"]})
                assert candidate["check"]["checked_inputs"] == 16 ** len(candidate["definition"]["parameters"])
                assert candidate["dependencies"] == []
                for origin in candidate["origins"]:
                    attempt = c["attempts"][origin["attempt_index"]]
                    assert attempt["status"] == "SOLVED" and attempt["task_id"] == origin["task_id"]
            if not pool["candidates"]:
                continue
            # Mechanism control: wrap a real accepted source in a new XOR
            # context. Its complete specification follows from the train table.
            selected = pool["candidates"][0]
            index = selected["origins"][0]["attempt_index"]
            target = json.loads(json.dumps(c["attempts"][index]["accepted"]))
            g = target["graph"]
            old_root, constant_id = g["root"], len(g["nodes"])
            g["nodes"] += [{"op": "CONST", "type": "BV4", "value": 7}, {"op": "XOR", "type": "BV4", "args": [old_root, constant_id]}]
            g["root"] = len(g["nodes"]) - 1
            target_path = out / f"transfer_{seed}_target.json"
            save(target_path, target)
            task = json.loads(json.dumps(c["inputs"][index]["task"]))
            task["task_id"] = f"stage8/control/transfer/{seed}"
            task["expected_outputs"] = [v ^ 7 for v in task["expected_outputs"]]
            task_path = out / f"transfer_{seed}_task.json"
            save(task_path, task)
            applied = out / f"transfer_{seed}"
            result = json.loads(run(f"apply_{seed}", [exe, "apply-block", "-pool", str(mined / "pool.json"), "-block", selected["definition"]["block_id"], "-out", str(applied), str(target_path)]))
            assert result["checked_inputs"] == 256 and result["original_structural_hash"] == result["expanded_structural_hash"]
            run(f"verify_transfer_{seed}", [exe, "verify", str(applied / "compact.json"), str(task_path)])
            transfers.append({"seed": seed, **result})
            # Source-aware audit must reject changed support even if the rest of
            # the output directory is intact. Tests also alter digest-bound data.
            bad = temporary / f"tampered_{seed}"
            shutil.copytree(mined, bad)
            pool["candidates"][0]["distinct_task_support"] += 1
            save(bad / "pool.json", pool)
            run(f"reject_tampering_{seed}", [exe, "audit-library", "-corpus", str(corpus), str(bad)], (2,))

        demo_dir = out / "control_maximum"
        demo = json.loads(run("block_demo", [exe, "block-demo", "-out", str(demo_dir)]))
        assert demo["distinct_task_support"] == 2 and demo["application"]["checked_inputs"] == 256
        demo_task = {
            "schema_version": "1.0.0", "protocol_id": "formal-synthesis-bv4-dag", "protocol_version": "1.0.0",
            "semantics_id": "bv4-pure-dag-1", "task_id": "stage8/control/maximum-transfer",
            "expected_outputs": [max((~x) & 15, (y << 1) & 15) ^ 5 for x in range(16) for y in range(16)],
        }
        save(demo_dir / "task.json", demo_task)
        for name in ("target", "compact", "expanded"):
            run("verify_maximum_" + name, [exe, "verify", str(demo_dir / (name + ".json")), str(demo_dir / "task.json")])
        again = temporary / "demo_again"
        run("repeat_demo", [exe, "block-demo", "-out", str(again)])
        for name in ("corpus.json", "pool.json", "target.json", "compact.json", "expanded.json", "summary.json"):
            assert (again / name).read_bytes() == (demo_dir / name).read_bytes()

    sources = sorted(set(ROOT.rglob("*.go")) | {ROOT / "go.mod"} | set((ROOT / "scripts").glob("*.py")) | set((ROOT / "configs").glob("*.json")))
    summary = {
        "schema_version": "1.0.0", "stage": 8, "go_version": version, "platform": f"{platform.system()} {platform.machine()}",
        "executable_sha256": exe_hash, "config_sha256": sha(config), "corpus_sha256": corpus_digests,
        "seeds": summaries, "transfers": transfers, "engineering_maximum_demo": demo,
        "deterministic_pool_replays": replay, "training_repeated": False,
        "reference_graphs_used": False, "held_out_tasks_used": False,
        "source_sha256": {p.relative_to(ROOT).as_posix(): sha(p) for p in sources}, "commands": commands,
        "limitations": [
            "Engineering controls demonstrate extraction and substitution, not search benefit.",
            "The three seed pools remain separate. Support is distinct accepted train tasks within one corpus.",
            "Mining is restricted to primitive single-exit regions, 2-6 operations, 1-2 BV4 boundary values; literal constants stay fixed.",
            "Stage 8 adds only incremental corpus validation, mining, block checks and export CPU to C/D. Stage-7 preparation is charged separately once.",
            "Candidate selection and C/D search integration belong to stage 9; no performance claim is made."
        ],
    }
    save(out / "summary.json", summary)
    print(json.dumps({"accepted_solutions": sum(s["accepted_solutions"] for s in summaries), "candidates": sum(s["candidates"] for s in summaries), "repeated_candidates": sum(s["candidates_in_multiple_tasks"] for s in summaries), "summary": str(out / "summary.json")}))


if __name__ == "__main__":
    main()
