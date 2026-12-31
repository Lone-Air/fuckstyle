"""Order processing pipeline orchestrating assets and core modules."""

import json
from pathlib import Path

from ..core.pricing import PriceCalculator
from ..core.formatter import render_invoice_summary


# COMMENT_MARKER_PY_PROJ_PIPELINE: Load config and item rows from project directory
def load_project_inputs(root_dir):
    cfg_path = Path(root_dir) / "config.json"
    data_path = Path(root_dir) / "data" / "items.txt"
    cfg_obj = json.loads(cfg_path.read_text(encoding="utf-8"))
    parsed_items = []
    for raw_line in data_path.read_text(encoding="utf-8").splitlines():
        clean_line = raw_line.strip()
        if not clean_line:
            continue
        sku_str, price_str, qty_str = clean_line.split(",")
        parsed_items.append((sku_str, int(price_str), int(qty_str)))
    return cfg_obj, parsed_items


def execute_pipeline(root_dir, note_label="base"):
    cfg_obj, item_rows = load_project_inputs(root_dir)
    calc_engine = PriceCalculator(cfg_obj["tax_bps"], cfg_obj["currency"])
    totals_map = calc_engine.evaluate_items(item_rows)
    return render_invoice_summary(cfg_obj["region"], totals_map, extra_note=note_label)
