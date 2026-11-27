#!/usr/bin/env python3
"""Run stage-5 checks and retain every successful/unsuccessful case in a new directory."""
import argparse
import csv
import hashlib
import io
import json
import platform
import shutil
import subprocess
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
CONTROLS = ["constant7", "identity_x", "identity_y", "not_x", "add", "sub", "shl1",
            "xor_xy", "shift_sum", "max_u4", "three_ops", "cegis_demo"]
COMPONENTS = ["training", "mining", "block_checks", "selection", "search",
              "counterexample_checks", "final_verification", "online_overhead"]

def save(path, value):
    path.write_text(json.dumps(value, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")

def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--go", default=shutil.which("go"))
    ap.add_argument("--out", type=Path, required=True)
    args = ap.parse_args()
    if not args.go:
        ap.error("Go must be on PATH or specified using --go")
    go = str(Path(args.go).resolve())
    out = args.out.resolve()
    out.mkdir(parents=True, exist_ok=False)
    commands, cases, rows = [], [], []

    def run(name, command, code=0, retain=True):
        print(name, flush=True)
        p = subprocess.run(command, cwd=ROOT, text=True, capture_output=True)
        commands.append({"name": name, "args": command, "exit_code": p.returncode})
        if retain:
            (out / (name + ".stdout.log")).write_text(p.stdout, encoding="utf-8")
            (out / (name + ".stderr.log")).write_text(p.stderr, encoding="utf-8")
        if p.returncode != code:
            raise RuntimeError(f"{name}: expected {code}, got {p.returncode}: {p.stderr}\n{p.stdout[-3000:]}")
        return p.stdout

    version = run("go_version", [go, "version"]).strip()
    run("go_test", [go, "test", "-count=1", "-v", "./..."])
    run("go_vet", [go, "vet", "./..."])
    run("go_race", [go, "test", "-race", "-count=1", "-coverpkg=./...",
                    "-coverprofile=" + str(out / "coverage.out"), "./..."])
    base = json.loads((ROOT / "configs/stage5_online.json").read_text())
    required = json.loads((ROOT / "protocol/protocol.json").read_text())["resource_accounting"]["run_manifest_required_fields"]

    with tempfile.TemporaryDirectory(prefix="autocode-stage5-") as temp:
        exe = str(Path(temp) / "bv4tool")
        run("go_build", [go, "build", "-o", exe, "./cmd/bv4tool"])

        def case(name, task, config, expected, reason=None):
            cfg = out / (name + "_config.json")
            save(cfg, config)
            code = 0 if expected == "SOLVED" else 2 if expected == "ERROR" else 1
            text = run(name, [exe, "run", "-config", str(cfg), "-out", str(out / name), str(task)], code, False)
            r = json.loads(text)
            assert r == json.loads((out / name / "result.json").read_text())
            assert r["terminal"]["status"] == expected
            if reason:
                assert r["terminal"]["reason"] == reason
            u = r["resources"]
            assert sum(u["cost_components_cpu_ns"].values()) == u["total_cpu_ns"]
            assert sum(u["worker_phase_cpu_ns"].values()) == u["worker_user_cpu_ns"] + u["worker_system_cpu_ns"]
            assert u["total_cpu_ns"] == sum(u[k] for k in ["worker_user_cpu_ns", "worker_system_cpu_ns", "supervisor_user_cpu_ns", "supervisor_system_cpu_ns"])
            assert set(u["cost_components_cpu_ns"]) == set(COMPONENTS)
            assert r["journal_complete"]
            events = [json.loads(line) for line in (out / name / "events.jsonl").read_text().splitlines()]
            assert [e["sequence"] for e in events] == list(range(1, len(events) + 1))
            terminal = [e for e in events if e["event"] == "RUN_TERMINAL"]
            assert len(terminal) == 1 and terminal[0]["data"] == r["terminal"]
            assert (out / name / "solution.json").exists() == (expected == "SOLVED")
            if "manifest" in r:
                assert all(field in r["manifest"] for field in required)
                expected_collector = "linux-amd64-single-worker-rusage-proc-v1" if platform.system() == "Linux" else f"darwin-{r['manifest']['hardware_and_runtime']['architecture']}-single-worker-rusage-libproc-v1"
                assert r["manifest"]["memory_collector_id"] == expected_collector
                if r["counters_complete"]:
                    assert r["manifest"].get("worker_identity")
            if expected == "SOLVED":
                v = json.loads(run("recheck_" + name, [exe, "verify", str(out / name / "solution.json"), str(task)]))
                assert v["checked_input_count"] == 256 and v["engine_agreement_checked_inputs"] == 256
                assert u["total_cpu_ns"] < config["cpu_limits_with_scopes"][0]["limit_ns"]
                assert u["peak_memory_bytes"] < config["memory_limit_bytes"]
            if expected in ["CPU_LIMIT", "MEMORY_LIMIT"]:
                assert r["terminal"]["observed_value"] >= r["terminal"]["limit_value"]
                assert "solution" not in r
                assert r["terminal"]["observation_point"] in ["live_poll", "worker_ready"]
            rows.extend(list(csv.DictReader(io.StringIO((out / name / "summary.csv").read_text()))))
            cases.append({"name": name, "status": expected, "reason": r["terminal"].get("reason"),
                          "resources": u, "stats": r["stats"], "counters_complete": r["counters_complete"],
                          "event_count": len(events), "expanded_size": r.get("expanded_size")})
            return r

        for name in CONTROLS:
            case("control_" + name, ROOT / "examples/tasks" / (name + ".json"), base, "SOLVED")
        clone = lambda: json.loads(json.dumps(base))
        cfg = clone(); cfg["cpu_limits_with_scopes"][0]["limit_ns"] = 100000000
        case("cpu_limit", ROOT / "examples/tasks/three_ops.json", cfg, "CPU_LIMIT")
        cfg = clone(); cfg["memory_limit_bytes"] = 64 << 20
        case("memory_limit", ROOT / "examples/tasks/three_ops.json", cfg, "MEMORY_LIMIT")
        cfg = clone(); cfg["wall_timeout_ns"] = 50000000
        case("wall_timeout", ROOT / "examples/tasks/three_ops.json", cfg, "ERROR", "EXTERNAL_WALL_TIMEOUT")
        for bound, name in [(0, "add"), (1, "max_u4")]:
            cfg = clone(); cfg["search"]["max_operations"] = bound
            case("exhausted_" + str(bound), ROOT / "examples/tasks" / (name + ".json"), cfg, "EXHAUSTED")
        cfg = clone(); cfg["search"]["max_candidates"] = 1
        case("engineering_guard", ROOT / "examples/tasks/add.json", cfg, "ERROR", "WORKER_FAILURE")
        cfg = clone(); cfg["memory_limit_bytes"] = 0
        case("invalid_config", ROOT / "examples/tasks/add.json", cfg, "ERROR", "INVALID_RUN_CONFIGURATION")
        bad = out / "invalid_task.json"; bad.write_text("null\n")
        case("invalid_task", bad, base, "ERROR", "INVALID_TASK")
        cfg = clone(); cfg["purpose"] = "training"
        training = case("training_solution", ROOT / "examples/tasks/add.json", cfg, "SOLVED")
        assert training["resources"]["cost_components_cpu_ns"]["training"] == training["resources"]["total_cpu_ns"]
        repeat = case("repeat_cegis", ROOT / "examples/tasks/cegis_demo.json", base, "SOLVED")
        first = json.loads((out / "control_cegis_demo/result.json").read_text())
        assert repeat["search_result"] == first["search_result"], "resource logging changed deterministic search"
        assert first["stats"]["counterexamples"] == 1
        assert first["resources"]["cost_components_cpu_ns"]["counterexample_checks"] > 0
        assert first["resources"]["cost_components_cpu_ns"]["final_verification"] > 0

    with (out / "summary.csv").open("w", newline="") as f:
        writer = csv.DictWriter(f, fieldnames=list(rows[0])); writer.writeheader(); writer.writerows(rows)
    assert len(rows) == len(cases), "unsuccessful rows were dropped"
    blocks = {}
    for line in (out / "coverage.out").read_text().splitlines()[1:]:
        span, statements, hits = line.split()
        key = (span, int(statements)); blocks[key] = blocks.get(key, 0) + int(hits)
    total = sum(n for (_, n) in blocks); covered = sum(n for (_, n), hits in blocks.items() if hits)
    files = sorted(set(ROOT.rglob("*.go")) | {ROOT / "go.mod"} | set((ROOT / "scripts").glob("*.py")) |
                   set((ROOT / "configs").glob("*.json")) | set((ROOT / "protocol").glob("*")))
    hashes = {str(p.relative_to(ROOT)): hashlib.sha256(p.read_bytes()).hexdigest() for p in files if p.is_file()}
    summary = {"schema_version": "1.0.0", "stage": 5, "go_version": version, "platform": platform.platform(),
               "controls_passed": len(CONTROLS), "cases_retained": len(rows), "cases": cases,
               "cost_reconciliation_all_cases": True, "search_repeat_equal": True,
               "coverage_percent": round(100 * covered / total, 2), "commands": commands, "source_sha256": hashes,
               "limitations": ["RSS enforcement is sampled and can overshoot; observed overshoot is retained.",
                               "Single Linux amd64 worker; supervisor RSS is outside worker memory scope.",
                               "Abrupt stops retain checkpoint counters with counters_complete=false.",
                               "Final export/build/input file reads are outside the stated accounting window.",
                               "Normal CPU totals reconcile exactly; killed-worker phase tail is charged to last reported phase."]}
    save(out / "summary.json", summary)
    print(json.dumps({"cases": len(rows), "coverage": summary["coverage_percent"], "summary": str(out / "summary.json")}), flush=True)

if __name__ == "__main__":
    main()
