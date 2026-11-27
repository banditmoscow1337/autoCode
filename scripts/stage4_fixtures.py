#!/usr/bin/env python3
"""Rebuild engineering fixtures from formulas, independently of both Go engines.

These are hand-selected development controls, not train/dev/test datasets.
The CEGIS example was selected to expose an initial-sample collision; its
success rate is not research evidence. The search input contains tables only.
"""
import json
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
FIXTURES = {
    "constant7": lambda x, y: 7,
    "identity_x": lambda x, y: x,
    "identity_y": lambda x, y: y,
    "not_x": lambda x, y: 15 - x,
    "xor_xy": lambda x, y: x ^ y,
    "shift_sum": lambda x, y: ((x + y) << 1) & 15,
    "three_ops": lambda x, y: 15 - ((x + (x >> 1)) & 15),
    "cegis_demo": lambda x, y: (10 + (10 ^ x)) & 15,
}

def main():
    for name, formula in FIXTURES.items():
        spec = {
            "schema_version": "1.0.0",
            "protocol_id": "formal-synthesis-bv4-dag",
            "protocol_version": "1.0.0",
            "semantics_id": "bv4-pure-dag-1",
            "task_id": "stage4_" + name,
            "expected_outputs": [formula(x, y) for x in range(16) for y in range(16)],
        }
        (ROOT / "examples" / "tasks" / (name + ".json")).write_text(
            json.dumps(spec, separators=(",", ":")) + "\n", encoding="utf-8"
        )

if __name__ == "__main__":
    main()
