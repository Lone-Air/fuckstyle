"""Invoice summary formatter."""

import json


# COMMENT_MARKER_PY_PROJ_FORMAT: Render structured invoice output
def render_invoice_summary(region_name, totals_dict, extra_note="base"):
    payload = {
        "region": region_name,
        "note": extra_note,
        "totals": totals_dict,
    }
    return json.dumps(payload, sort_keys=True)
