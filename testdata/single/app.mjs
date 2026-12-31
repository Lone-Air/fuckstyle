#!/usr/bin/env node
// COMMENT_MARKER_JS_ESM_TOP: ESM single-file fixture exercising template literals, regex, closures

const BASE_OFFSET = 11;

/* COMMENT_MARKER_JS_ESM_BLOCK:
   Recursive factorial and tagged template check */
function rawTemplateInspector(parts, ...subs) {
  return `${parts.raw.length}:${parts.raw[0]}:${subs.join(';')}`;
}

function factorialCalc(nVal) {
  if (nVal <= 1) {
    return 1;
  }
  return nVal * factorialCalc(nVal - 1);
}

function extractMetrics({ metricLabel, samplesList }) {
  const sumTotal = samplesList.reduce((acc, item) => acc + item, 0);
  const avgVal = sumTotal / samplesList.length;
  const regexMatch = /^[a-z]+_[0-9]+$/.test(metricLabel);
  const taggedInfo = rawTemplateInspector`raw\tsegment${metricLabel}${avgVal}`;
  return {
    metricLabel,
    sumTotal,
    avgVal,
    regexMatch,
    taggedInfo,
    adjusted: sumTotal + BASE_OFFSET,
  };
}

function runProgram(argsList) {
  if (argsList.includes('--fail')) {
    process.stderr.write('ERR_JS_ESM_FAILURE: bad option\n');
    process.exit(5);
  }
  const labelArg = argsList[0] || 'metric_99';
  const factFive = factorialCalc(5);
  const details = extractMetrics({ metricLabel: labelArg, samplesList: [4, 8, 12] });
  console.log('JS_ESM_OUT:' + JSON.stringify({ factFive, details }));
}

runProgram(process.argv.slice(2));
