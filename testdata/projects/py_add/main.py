#!/usr/bin/env python3
"""Updated main entrypoint calling both existing pipeline and dynamically added discount_v2."""

import json
import sys
from pathlib import Path

from app.services.pipeline import execute_pipeline
from app.services.discount_v2 import apply_tier_discount


# COMMENT_MARKER_PY_ADD_MAIN: Combine base pipeline with tier discount module
def main_runner(cli_args):
    if len(cli_args) > 1 and cli_args[1] == "--fail":
        sys.stderr.write("ERR_PY_PROJ_FAIL: forced abort\n")
        return 11
    project_root = Path(__file__).resolve().parent
    note_val = cli_args[1] if len(cli_args) > 1 else "release"
    base_json = execute_pipeline(project_root, note_label=note_val)
    base_obj = json.loads(base_json)
    discount_info = apply_tier_discount(base_obj["totals"]["grand_total"], "gold")
    combined = {"base": base_obj, "discount": discount_info}
    print("PY_PROJ_ADD_OUT:" + json.dumps(combined, sort_keys=True))
    return 0


if __name__ == "__main__":
    sys.exit(main_runner(sys.argv))
