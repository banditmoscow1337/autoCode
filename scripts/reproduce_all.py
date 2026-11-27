#!/usr/bin/env python3
"""Reproduce stages 4 through 10 into a fresh directory from scratch."""
import argparse
import shutil
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--go", default=shutil.which("go"))
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--from-stage", type=int, default=4, choices=range(4, 11))
    parser.add_argument("--to-stage", type=int, default=10, choices=range(4, 11))
    args = parser.parse_args()
    if not args.go:
        parser.error("Go must be on PATH or supplied with --go")
    if args.from_stage > args.to_stage:
        parser.error("--from-stage must be <= --to-stage")

    go = str(Path(args.go).resolve())
    out = args.out.resolve()
    out.mkdir(parents=True, exist_ok=True)

    stage_cmds = {
        4: [sys.executable, str(ROOT / "scripts/validate_stage4.py"), "--go", go, "--out", str(out / "stage4")],
        5: [sys.executable, str(ROOT / "scripts/validate_stage5.py"), "--go", go, "--out", str(out / "stage5")],
        6: [sys.executable, str(ROOT / "scripts/validate_stage6.py"), "--go", go, "--out", str(out / "stage6")],
        7: [
            sys.executable, str(ROOT / "scripts/validate_stage7.py"),
            "--go", go,
            "--dataset", str(out / "stage6/pilot"),
            "--out", str(out / "stage7"),
        ],
        8: [
            sys.executable, str(ROOT / "scripts/validate_stage8.py"),
            "--go", go,
            "--corpora", str(out / "stage7"),
            "--out", str(out / "stage8"),
        ],
        9: [
            sys.executable, str(ROOT / "scripts/validate_stage9.py"),
            "--go", go,
            "--dataset", str(out / "stage6/pilot"),
            "--corpora", str(out / "stage7"),
            "--pools", str(out / "stage8"),
            "--out", str(out / "stage9"),
        ],
        10: [
            sys.executable, str(ROOT / "scripts/validate_stage10.py"),
            "--go", go,
            "--out", str(out / "stage10"),
        ],
    }

    for stage in range(args.from_stage, args.to_stage + 1):
        print(f"=== Stage {stage} ===", flush=True)
        subprocess.run(stage_cmds[stage], cwd=ROOT, check=True)


if __name__ == "__main__":
    main()
