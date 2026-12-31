#!/usr/bin/env python3
"""Main entrypoint for Python multi-file project fixture."""

import sys
from pathlib import Path

from app.services.pipeline import execute_pipeline


# COMMENT_MARKER_PY_PROJ_MAIN: Execute billing pipeline and handle failure flag
def main_runner(cli_args):
    if len(cli_args) > 1 and cli_args[1] == "--fail":
        sys.stderr.write("ERR_PY_PROJ_FAIL: forced abort\n")
        return 11
    project_root = Path(__file__).resolve().parent
    note_val = cli_args[1] if len(cli_args) > 1 else "release"
    summary_json = execute_pipeline(project_root, note_label=note_val)
    print("PY_PROJ_OUT:" + summary_json)
    return 0


if __name__ == "__main__":
    sys.exit(main_runner(sys.argv))
