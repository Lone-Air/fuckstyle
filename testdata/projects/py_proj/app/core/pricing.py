"""Pricing calculations using internal checksum helpers."""

from ._internal import _compute_hash_tag

# COMMENT_MARKER_PY_PROJ_PRICING: Compute line totals and tax adjustments
TAX_DIVISOR = 10000


def compute_line_total(unit_cents, quantity_num):
    return unit_cents * quantity_num


class PriceCalculator:
    def __init__(self, tax_bps, currency_code):
        self.tax_bps = tax_bps
        self.currency_code = currency_code

    def evaluate_items(self, item_records):
        subtotal_cents = 0
        checksum_acc = 0
        for sku_name, unit_price, qty_val in item_records:
            line_amt = compute_line_total(unit_price, qty_val)
            subtotal_cents += line_amt
            checksum_acc ^= _compute_hash_tag(sku_name, line_amt)
        tax_cents = (subtotal_cents * self.tax_bps) // TAX_DIVISOR
        return {
            "currency": self.currency_code,
            "subtotal": subtotal_cents,
            "tax": tax_cents,
            "grand_total": subtotal_cents + tax_cents,
            "checksum": checksum_acc,
        }
