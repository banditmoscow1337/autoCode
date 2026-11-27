#!/usr/bin/env python3
"""Reproduce stage-4 engineering checks into a NEW directory (stdlib only)."""
import argparse
import hashlib
import json
import os
import platform
import shutil
import subprocess
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
NAMES = ["constant7", "identity_x", "identity_y", "not_x", "add", "sub",
         "shl1", "xor_xy", "shift_sum", "max_u4", "three_ops", "cegis_demo"]

def write_json(path, value):
    path.write_text(json.dumps(value, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")

def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--go", default=shutil.which("go"))
    ap.add_argument("--out", type=Path, required=True)
    args = ap.parse_args()
    if not args.go:
        ap.error("provide --go PATH or install Go on PATH")
    go = str(Path(args.go).resolve())
    out = args.out.resolve()
    out.mkdir(parents=True, exist_ok=False)
    commands = []

    def run(label, cmd, expected=0):
        print(label, flush=True)
        p = subprocess.run(cmd, cwd=ROOT, text=True, capture_output=True)
        (out / (label + ".stdout.log")).write_text(p.stdout, encoding="utf-8")
        (out / (label + ".stderr.log")).write_text(p.stderr, encoding="utf-8")
        commands.append({"name": label, "args": cmd, "exit_code": p.returncode})
        if p.returncode != expected:
            raise RuntimeError(f"{label}: expected exit {expected}, got {p.returncode}: {p.stderr}")
        return p.stdout

    version = run("go_version", [go, "version"]).strip()
    run("go_test", [go, "test", "-count=1", "-v", "./..."])
    run("go_vet", [go, "vet", "./..."])
    run("go_race", [go, "test", "-race", "-count=1", "-coverpkg=./...",
                    "-coverprofile=" + str(out / "coverage.out"), "./..."])
    controls = []
    safeguards = []
    with tempfile.TemporaryDirectory(prefix="autocode-stage4-") as temp:
        exe = str(Path(temp) / ("bv4tool.exe" if os.name == "nt" else "bv4tool"))
        run("go_build", [go, "build", "-o", exe, "./cmd/bv4tool"])

        def solve(label, name, extra=(), expected=0):
            directory = out / label
            text = run(label, [exe, "solve", "-out", str(directory), *extra,
                               "examples/tasks/" + name + ".json"], expected)
            return json.loads(text)

        for name in NAMES:
            r = solve("control_" + name, name)
            assert r["outcome"] == "FOUND" and r["checks"][-1]["verification"]["checked_input_count"] == 256
            v = json.loads(run("recheck_" + name, [exe, "verify", str(out / ("control_" + name) / "solution.json"),
                                                     "examples/tasks/" + name + ".json"]))
            assert v["event"] == "CANDIDATE_VERIFIED" and v["engine_agreement_checked_inputs"] == 256
            controls.append({"name": name, "outcome": r["outcome"], "expanded_size": v["expanded_size"],
                             "stats": r["stats"], "candidate_order_digest": r["candidate_order_digest"]})

        first = json.loads((out / "control_cegis_demo/result.json").read_text())
        second = solve("repeat_cegis_demo", "cegis_demo")
        assert first == second, "same configuration must reproduce the complete result"
        assert first["checks"][0]["verification"]["counterexample"] == {
            "x": 2, "y": 0, "table_index": 32, "expected": 2, "actual": 6}
        assert first["stats"]["counterexamples"] == 1

        base = json.loads((ROOT / "configs/stage4_default.json").read_text())
        limits = [
            ("max_candidates", "CANDIDATE_LIMIT"),
            ("max_construction_steps", "CONSTRUCTION_LIMIT"),
            ("max_buffered_candidates", "BUFFER_CANDIDATE_LIMIT"),
            ("max_buffered_key_bytes", "BUFFER_KEY_LIMIT"),
            ("max_key_bytes", "KEY_LIMIT"),
        ]
        for field, reason in limits:
            cfg = dict(base, **{field: 1})
            path = out / (field + ".json")
            write_json(path, cfg)
            r = solve(field, "add", ["-config", str(path)], 1)
            assert r["outcome"] == "STOPPED" and r["reason"] == reason and "solution" not in r
            safeguards.append({"name": field, "outcome": r["outcome"], "reason": r["reason"]})
        for bound, name, count in [(0, "add", 18), (1, "max_u4", 1692)]:
            r = solve("complete_" + str(bound), name, ["-max-ops", str(bound)], 1)
            assert r["outcome"] == "GRAMMAR_COMPLETE" and r["stats"]["tested_candidates"] == count
            safeguards.append({"name": "complete_" + str(bound), "outcome": r["outcome"], "candidates": count})
        r = solve("wall_deadline", "add", ["-wall-timeout", "1ns"], 1)
        assert r["outcome"] == "STOPPED" and r["reason"] == "WALL_DEADLINE" and "solution" not in r
        safeguards.append({"name": "wall_deadline", "outcome": r["outcome"], "reason": r["reason"]})
        r = solve("bound12", "constant7", ["-max-ops", "12"])
        assert r["outcome"] == "FOUND" and r["config"]["max_operations"] == 12

    blocks = {}
    for line in (out / "coverage.out").read_text().splitlines()[1:]:
        span, statements, count = line.split()
        k = (span, int(statements))
        blocks[k] = blocks.get(k, 0) + int(count)
    total = sum(n for (_, n) in blocks)
    covered = sum(n for (_, n), c in blocks.items() if c)
    packages = {}
    prefix = "github.com/banditmoscow1337/autoCode/"
    for (span, n), count in blocks.items():
        package = str(Path(span.split(":")[0].removeprefix(prefix)).parent)
        row = packages.setdefault(package, {"statements": 0, "covered": 0})
        row["statements"] += n
        row["covered"] += n if count else 0
    source = sorted(set(ROOT.rglob("*.go")) | {ROOT / "go.mod"} |
                    set((ROOT / "scripts").glob("*.py")) | set((ROOT / "configs").glob("*.json")) |
                    set((ROOT / "examples/tasks").glob("*.json")) | set((ROOT / "protocol").glob("*")))
    hashes = {str(p.relative_to(ROOT)): hashlib.sha256(p.read_bytes()).hexdigest() for p in source if p.is_file()}
    summary = {
        "schema_version": "1.0.0", "stage": 4, "mode": "engineering-validation",
        "go_version": version, "os": platform.system(), "machine": platform.machine(),
        "python_version": platform.python_version(), "controls_passed": len(controls), "controls_total": len(NAMES),
        "controls": controls, "deterministic_repeat_equal": True, "safeguards": safeguards,
        "coverage": {"covered_statements": covered, "statements": total,
                     "percent": round(100 * covered / total, 2), "packages": packages},
        "commands": commands, "source_sha256": hashes,
        "limitations": ["No process CPU or RSS measurement/enforcement until stage 5.",
                        "Wall safeguard is not a CPU limit.", "Controls are not an experimental test dataset.",
                        "Support for a bound of 12 does not establish practical exhaustive search to 12."],
    }
    write_json(out / "summary.json", summary)
    print(json.dumps({"controls_passed": len(controls), "coverage": summary["coverage"]["percent"],
                      "summary": str(out / "summary.json")}), flush=True)

if __name__ == "__main__":
    main()
