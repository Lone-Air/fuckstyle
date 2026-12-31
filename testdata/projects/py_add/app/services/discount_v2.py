"""Dynamically added tier discount module referencing existing core modules."""

from app.core._internal import _compute_hash_tag
from ..core.pricing import compute_line_total


# COMMENT_MARKER_PY_ADD_DISCOUNT: Compute loyalty tier rebate and verification tag
def apply_tier_discount(base_subtotal, tier_code):
    discount_pct = 10 if tier_code == "gold" else 5
    rebate_amt = compute_line_total(base_subtotal, discount_pct) // 100
    net_amount = base_subtotal - rebate_amt
    verify_tag = _compute_hash_tag(tier_code, net_amount)
    return {
        "tier": tier_code,
        "rebate": rebate_amt,
        "net_amount": net_amount,
        "verify_tag": verify_tag,
    }
