// COMMENT_MARKER_JS_PROJ_FMT: ESM formatting helpers

export function formatLabel(prefixText, valueNum) {
  return `${prefixText.toUpperCase()}-${valueNum}`;
}

export function buildBadge(envName, noteLine) {
  return `[${envName}:${noteLine.trim()}]`;
}
