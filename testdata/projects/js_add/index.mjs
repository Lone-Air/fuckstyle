#!/usr/bin/env node
// COMMENT_MARKER_JS_ADD_ENTRY: Updated entrypoint calling both existing report and newly added audit

import { generateReport } from './services/report.mjs';
import { buildAuditSummary } from './services/audit.mjs';

function runApp(cliArgs) {
  if (cliArgs[0] === '--fail') {
    process.stderr.write('ERR_JS_PROJ_FAIL: forced stop\n');
    process.exit(12);
  }
  const modeArg = cliArgs[0] || 'daily';
  const reportObj = generateReport(modeArg);
  const auditObj = buildAuditSummary(reportObj.weighted, 'audit');
  console.log('JS_PROJ_ADD_OUT:' + JSON.stringify({ report: reportObj, audit: auditObj }));
}

runApp(process.argv.slice(2));
