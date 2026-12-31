#!/usr/bin/env python3
"""Single-file Python fixture exercising comments, strings, closures, classes, and exit codes."""

import json
import sys

# COMMENT_MARKER_PY_TOP: Calculate deterministic billing metrics for batch records
DEFAULT_TAX_RATE = 0.0825


class LineItem:
    # COMMENT_MARKER_PY_CLASS: Represents one priced SKU line item
    def __init__(self, sku_code, unit_cents, quantity):
        self.sku_code = sku_code
        self.unit_cents = unit_cents
        self.quantity = quantity

    def subtotal_cents(self):
        return self.unit_cents * self.quantity


def build_multiplier(factor_base):
    """Return a closure that scales amounts using a captured multiplier."""
    offset_bonus = 7

    def scale_amount(raw_value):
        return raw_value * factor_base + offset_bonus

    return scale_amount


def recursive_checksum(limit_val):
    if limit_val <= 1:
        return limit_val
    return limit_val + recursive_checksum(limit_val - 1)


def format_diagnostics(label_name, count_val, meta_map):
    # COMMENT_MARKER_PY_STRINGS: Exercise raw strings, multiline strings, and PEP 701 f-strings
    regex_hint = r"^[A-Z]{2,4}-\d+\s*\n?$"
    raw_bytes = rb"\x41\n\t"
    multiline_note = """LineOne: alpha-marker
LineTwo: beta-marker"""
    debug_text = f"{count_val=}"
    nested_fstring = f"label={meta_map['tag']}|pad={count_val:04d}|rx={regex_hint}|bytes={len(raw_bytes)}"
    return f"{debug_text}|{nested_fstring}|{len(multiline_note.splitlines())}"


def run_cli(argv_list):
    if len(argv_list) > 1 and argv_list[1] == "--fail":
        sys.stderr.write("ERR_PY_FORCED_FAILURE: invalid mode requested\n")
        return 3

    mode_arg = argv_list[1] if len(argv_list) > 1 else "standard"
    catalog = [
        LineItem("SKU-ALPHA", 1250, 2),
        LineItem("SKU-BETA", 499, 3),
    ]
    total_cents = sum(entry.subtotal_cents() for entry in catalog)
    scaler = build_multiplier(3)
    scaled_total = scaler(total_cents)
    tax_cents = int(round(total_cents * DEFAULT_TAX_RATE))
    checksum_val = recursive_checksum(6)
    diag_line = format_diagnostics("batch", len(catalog), {"tag": mode_arg})

    payload = {
        "mode": mode_arg,
        "total_cents": total_cents,
        "scaled_total": scaled_total,
        "tax_cents": tax_cents,
        "checksum": checksum_val,
        "diag": diag_line,
    }
    print("PY_SINGLE_OUT:" + json.dumps(payload, sort_keys=True))
    return 0


if __name__ == "__main__":
    sys.exit(run_cli(sys.argv))
