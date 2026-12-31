import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

// COMMENT_MARKER_JS_PROJ_REPORT: Report builder combining CJS, ESM, and project assets
import mathOps from '../lib/math_ops.cjs';
import { formatLabel, makeBadge } from '../lib/reexport.mjs';

export function generateReport(modeLabel) {
  const currentDir = path.dirname(fileURLToPath(import.meta.url));
  const rootDir = path.resolve(currentDir, '..');
  const cfgRaw = fs.readFileSync(path.join(rootDir, 'config.json'), 'utf8');
  const noteRaw = fs.readFileSync(path.join(rootDir, 'notes.txt'), 'utf8');
  const cfgObj = JSON.parse(cfgRaw);

  const weightedVal = mathOps.weightedTotal([12, 150, 25, -4], cfgObj.multiplier);
  const scaledVal = mathOps.scaleMetric(18, 3);
  const labelStr = formatLabel(modeLabel, weightedVal);
  const badgeStr = makeBadge(cfgObj.env, noteRaw);

  return {
    label: labelStr,
    badge: badgeStr,
    weighted: weightedVal,
    scaled: scaledVal,
  };
}
