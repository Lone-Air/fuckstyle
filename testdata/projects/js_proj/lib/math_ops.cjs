'use strict';

// COMMENT_MARKER_JS_PROJ_MATH: CJS module using directory and extensionless requires
const { clampNumber } = require('./sub');
const applyBias = require('./bias_fn');

function weightedTotal(valuesList, factorNum) {
  let sumAcc = 0;
  for (const itemVal of valuesList) {
    sumAcc += clampNumber(itemVal, 0, 100);
  }
  return applyBias(sumAcc * factorNum, 7);
}

exports.weightedTotal = weightedTotal;
exports.scaleMetric = function scaleMetric(baseNum, ratioNum) {
  return clampNumber(baseNum * ratioNum, 1, 500);
};
