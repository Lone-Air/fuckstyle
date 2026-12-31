#!/usr/bin/env node
'use strict';

// COMMENT_MARKER_JS_CJS_TOP: CommonJS single-file fixture with regexes, templates, destructuring
const DEFAULT_FACTOR = 4;

/* COMMENT_MARKER_JS_CJS_BLOCK:
   Tagged template helper preserves strings.raw verbatim */
function rawInspectTag(strings, ...values) {
  return strings.raw.join('|') + '::' + values.join(',');
}

function makeAccumulator(initialSeed) {
  let runningValue = initialSeed;
  return function applyDelta(stepAmount) {
    runningValue += stepAmount;
    return runningValue;
  };
}

function fibMemo(indexNum, cacheMap) {
  if (indexNum <= 1) {
    return indexNum;
  }
  if (cacheMap.has(indexNum)) {
    return cacheMap.get(indexNum);
  }
  const computedVal = fibMemo(indexNum - 1, cacheMap) + fibMemo(indexNum - 2, cacheMap);
  cacheMap.set(indexNum, computedVal);
  return computedVal;
}

function evaluatePattern(candidateText, divisorVal) {
  // Division vs regex after control header closing paren
  const quotient = 120 / divisorVal;
  let matchedFlag = false;
  if (quotient > 5) /ORDER-\d+/i.test(candidateText) && (matchedFlag = true);
  return { quotient, matchedFlag };
}

function summarizeRecord({ recordName, baseScore }) {
  const adjustedScore = baseScore * DEFAULT_FACTOR;
  const taggedOut = rawInspectTag`line1\nline2:${recordName}:${adjustedScore}`;
  return { recordName, adjustedScore, taggedOut };
}

function mainEntry(cliArgs) {
  if (cliArgs[0] === '--fail') {
    process.stderr.write('ERR_JS_CJS_FAILURE: simulated error\n');
    process.exit(4);
  }
  const tagArg = cliArgs[0] || 'alpha';
  const acc = makeAccumulator(10);
  const stepOne = acc(5);
  const stepTwo = acc(9);
  const fibSeven = fibMemo(7, new Map());
  const patternInfo = evaluatePattern('order-42', 6);
  const summary = summarizeRecord({ recordName: tagArg, baseScore: stepTwo });
  const outputObj = {
    stepOne,
    stepTwo,
    fibSeven,
    patternInfo,
    summary,
  };
  console.log('JS_CJS_OUT:' + JSON.stringify(outputObj));
}

mainEntry(process.argv.slice(2));
