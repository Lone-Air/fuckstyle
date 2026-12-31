'use strict';

// COMMENT_MARKER_JS_PROJ_CJS_SUB: Directory index CJS helper
function clampNumber(inputVal, minLimit, maxLimit) {
  if (inputVal < minLimit) return minLimit;
  if (inputVal > maxLimit) return maxLimit;
  return inputVal;
}

module.exports = { clampNumber };
