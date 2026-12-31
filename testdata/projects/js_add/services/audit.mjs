// COMMENT_MARKER_JS_ADD_AUDIT: Dynamically added audit module calling existing ESM and CJS modules

import * as fmtMod from '../lib/formatter.mjs';
import mathOps from '../lib/math_ops.cjs';

export function buildAuditSummary(baseWeighted, tagName) {
  const cappedScore = mathOps.scaleMetric(baseWeighted, 1);
  const auditTag = fmtMod.formatLabel(tagName, cappedScore);
  return {
    cappedScore,
    auditTag,
  };
}
