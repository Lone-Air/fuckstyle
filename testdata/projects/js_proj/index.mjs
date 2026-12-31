#!/usr/bin/env node
// COMMENT_MARKER_JS_PROJ_ENTRY: Main ESM entrypoint

import { generateReport } from './services/report.mjs';

function runApp(cliArgs) {
  if (cliArgs[0] === '--fail') {
    process.stderr.write('ERR_JS_PROJ_FAIL: forced stop\n');
    process.exit(12);
  }
  const modeArg = cliArgs[0] || 'daily';
  const reportObj = generateReport(modeArg);
  console.log('JS_PROJ_OUT:' + JSON.stringify(reportObj));
}

runApp(process.argv.slice(2));
