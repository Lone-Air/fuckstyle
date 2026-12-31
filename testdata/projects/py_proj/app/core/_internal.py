"""Internal helper utilities not exported in __all__."""

# COMMENT_MARKER_PY_PROJ_INTERNAL: Private salt and checksum tag helper
_INTERNAL_SALT = 37


def _compute_hash_tag(sku_label, numeric_total):
    acc_val = _INTERNAL_SALT
    for ch in sku_label:
        acc_val = (acc_val * 31 + ord(ch)) % 100000
    return (acc_val + numeric_total) % 99991
