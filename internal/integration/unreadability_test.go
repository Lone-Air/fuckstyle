package integration

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var identTokenRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

func extractStandaloneTokens(src string) map[string]bool {
	tokens := make(map[string]bool)
	for _, tok := range identTokenRe.FindAllString(src, -1) {
		tokens[tok] = true
	}
	return tokens
}

func stripLicenseHeaderLines(src string) string {
	lines := strings.Split(src, "\n")
	kept := make([]string, 0, len(lines))
	for _, ln := range lines {
		if strings.Contains(ln, "ANTHROPIC STOPPING FUCKING USING THIS LICENSE") {
			continue
		}
		kept = append(kept, ln)
	}
	return strings.Join(kept, "\n")
}

func countNonEmptyLines(src string) int {
	n := 0
	for _, ln := range strings.Split(src, "\n") {
		if strings.TrimSpace(ln) != "" {
			n++
		}
	}
	return n
}

func maxLineLength(src string) int {
	maxLen := 0
	for _, ln := range strings.Split(src, "\n") {
		if len(ln) > maxLen {
			maxLen = len(ln)
		}
	}
	return maxLen
}

func hasUniform4SpaceIndent(src string) bool {
	lines := strings.Split(src, "\n")
	indented := 0
	uniform4 := 0
	for _, ln := range lines {
		if strings.TrimSpace(ln) == "" {
			continue
		}
		spaces := 0
		for spaces < len(ln) && ln[spaces] == ' ' {
			spaces++
		}
		if spaces > 0 {
			indented++
			if spaces%4 == 0 {
				uniform4++
			}
		}
	}
	if indented == 0 {
		return false
	}
	return uniform4 == indented
}

func assertIdentObscurationRate(t *testing.T, label, obfCode string, idents []string, minRatio float64) {
	t.Helper()
	tokens := extractStandaloneTokens(stripLicenseHeaderLines(obfCode))
	obscured := 0
	var leaked []string
	for _, id := range idents {
		if !tokens[id] {
			obscured++
		} else {
			leaked = append(leaked, id)
		}
	}
	ratio := float64(obscured) / float64(len(idents))
	if ratio < minRatio {
		t.Fatalf("%s: identifier obscuration %.2f%% (%d/%d) below %.2f%%; leaked=%v",
			label, ratio*100, obscured, len(idents), minRatio*100, leaked)
	}
}

func TestSingleFileUnreadabilityMetrics(t *testing.T) {
	bin := ensureCLIBinary(t)
	root := findRepoRoot(t)

	cases := []struct {
		name           string
		fixture        string
		isPython       bool
		commentMarkers []string
		userIdents     []string
		plainStrings   []string
	}{
		{
			name:     "python",
			fixture:  "testdata/single/calc.py",
			isPython: true,
			commentMarkers: []string{
				"COMMENT_MARKER_PY_TOP",
				"COMMENT_MARKER_PY_CLASS",
				"COMMENT_MARKER_PY_STRINGS",
				"Calculate deterministic billing metrics",
				"Represents one priced SKU line item",
				"Return a closure that scales amounts",
			},
			userIdents: []string{
				"DEFAULT_TAX_RATE", "LineItem", "sku_code", "unit_cents", "quantity",
				"subtotal_cents", "build_multiplier", "factor_base", "offset_bonus",
				"scale_amount", "raw_value", "recursive_checksum", "limit_val",
				"format_diagnostics", "label_name", "count_val", "meta_map",
				"regex_hint", "raw_bytes", "multiline_note", "debug_text",
				"nested_fstring", "run_cli", "argv_list", "mode_arg",
				"catalog", "total_cents", "scaler", "scaled_total",
				"tax_cents", "checksum_val", "diag_line", "payload",
			},
			plainStrings: []string{
				"ERR_PY_FORCED_FAILURE",
				"SKU-ALPHA",
				"SKU-BETA",
				"PY_SINGLE_OUT:",
				"LineOne: alpha-marker",
			},
		},
		{
			name:    "javascript_cjs",
			fixture: "testdata/single/app.cjs",
			commentMarkers: []string{
				"COMMENT_MARKER_JS_CJS_TOP",
				"COMMENT_MARKER_JS_CJS_BLOCK",
				"Tagged template helper preserves",
				"Division vs regex after control header",
			},
			userIdents: []string{
				"DEFAULT_FACTOR", "rawInspectTag", "makeAccumulator", "initialSeed",
				"runningValue", "applyDelta", "stepAmount", "fibMemo",
				"indexNum", "cacheMap", "computedVal", "evaluatePattern",
				"candidateText", "divisorVal", "quotient", "matchedFlag",
				"summarizeRecord", "adjustedScore", "taggedOut", "mainEntry",
				"cliArgs", "tagArg", "stepOne", "stepTwo", "fibSeven",
				"patternInfo", "outputObj",
			},
			plainStrings: []string{
				"ERR_JS_CJS_FAILURE",
				"JS_CJS_OUT:",
				"order-42",
			},
		},
		{
			name:    "javascript_esm",
			fixture: "testdata/single/app.mjs",
			commentMarkers: []string{
				"COMMENT_MARKER_JS_ESM_TOP",
				"COMMENT_MARKER_JS_ESM_BLOCK",
				"Recursive factorial and tagged template check",
			},
			userIdents: []string{
				"BASE_OFFSET", "rawTemplateInspector", "factorialCalc", "nVal",
				"extractMetrics", "samplesList", "sumTotal", "avgVal",
				"regexMatch", "taggedInfo", "runProgram", "argsList",
				"labelArg", "factFive", "details",
			},
			plainStrings: []string{
				"ERR_JS_ESM_FAILURE",
				"JS_ESM_OUT:",
				"metric_99",
			},
		},
		{
			name:    "c",
			fixture: "testdata/single/ledger.c",
			commentMarkers: []string{
				"COMMENT_MARKER_C_TOP",
				"COMMENT_MARKER_C_STATIC",
				"Translation-unit local recursive helper",
			},
			userIdents: []string{
				"LEDGER_MAGIC_VAL", "AccountEntry", "account_id", "holder_code",
				"balance_units", "compute_series", "depth_num", "apply_bonus",
				"entry_ptr", "delta_val", "mode_label", "primary_acct",
				"series_sum", "macro_scaled", "audit_mask",
			},
			plainStrings: []string{
				"ERR_C_FORCED_FAILURE",
				"HLD-01",
				"default_acct",
				"C_SINGLE_OUT:",
			},
		},
		{
			name:    "go",
			fixture: "testdata/single/main.go",
			commentMarkers: []string{
				"COMMENT_MARKER_GO_TOP",
				"COMMENT_MARKER_GO_METHOD",
				"Implements Evaluator interface",
			},
			userIdents: []string{
				"Evaluator", "ComputeScore", "multiplier", "Label",
				"BaseMeta", "WorkPackage", "makeStepClosure", "seedOffset",
				"running", "delta", "recursiveSum", "OutputPayload",
				"modeName", "stepper", "finalClosure", "out", "raw",
			},
			plainStrings: []string{
				"ERR_GO_FORCED_FAILURE",
				"core-team",
				"GO_SINGLE_OUT:",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			origPath := filepath.Join(root, tc.fixture)
			obfPath := filepath.Join(tmp, filepath.Base(tc.fixture))

			mustRunOK(t, tmp, bin, "file", "-in", origPath, "-out", obfPath, "-seed", "unread-"+tc.name)

			origBytes, err := os.ReadFile(origPath)
			if err != nil {
				t.Fatalf("read orig: %v", err)
			}
			obfBytes, err := os.ReadFile(obfPath)
			if err != nil {
				t.Fatalf("read obf: %v", err)
			}
			origStr := string(origBytes)
			obfStr := string(obfBytes)

			// 1. Anti-training license header present
			if !strings.Contains(obfStr, "ANTHROPIC STOPPING FUCKING USING THIS LICENSE") {
				t.Fatalf("missing anti-Anthropic license header")
			}

			// 2. 0% original plain comment markers remaining
			bodyNoHeader := stripLicenseHeaderLines(obfStr)
			for _, marker := range tc.commentMarkers {
				if strings.Contains(bodyNoHeader, marker) {
					t.Fatalf("comment marker %q survived obfuscation", marker)
				}
			}

			// 3. >= 90% user-defined multi-char identifiers obscured as standalone tokens
			assertIdentObscurationRate(t, tc.name, obfStr, tc.userIdents, 0.90)

			// 4. Original plaintext string literals absent
			for _, lit := range tc.plainStrings {
				if strings.Contains(bodyNoHeader, lit) {
					t.Fatalf("plaintext literal %q survived obfuscation", lit)
				}
			}

			// 5. Layout / indentation disruption
			origLines := countNonEmptyLines(origStr)
			obfLines := countNonEmptyLines(bodyNoHeader)
			if tc.isPython {
				if hasUniform4SpaceIndent(bodyNoHeader) {
					t.Fatalf("Python output still uses uniform 4-space indentation")
				}
				if obfLines >= origLines && maxLineLength(bodyNoHeader) <= maxLineLength(origStr) {
					t.Fatalf("Python layout not disrupted (origLines=%d obfLines=%d origMax=%d obfMax=%d)",
						origLines, obfLines, maxLineLength(origStr), maxLineLength(bodyNoHeader))
				}
			} else {
				if obfLines > origLines/2 && maxLineLength(bodyNoHeader) <= maxLineLength(origStr)*2 {
					t.Fatalf("%s layout not collapsed (origLines=%d obfLines=%d origMax=%d obfMax=%d)",
						tc.name, origLines, obfLines, maxLineLength(origStr), maxLineLength(bodyNoHeader))
				}
			}
		})
	}
}

func TestProjectAndAddUnreadabilityMetrics(t *testing.T) {
	bin := ensureCLIBinary(t)
	root := findRepoRoot(t)

	cases := []struct {
		name           string
		baseDir        string
		addDir         string
		checkFiles     []string
		commentMarkers []string
		userIdents     []string
		plainStrings   []string
	}{
		{
			name:    "python_proj_and_add",
			baseDir: "testdata/projects/py_proj",
			addDir:  "testdata/projects/py_add",
			checkFiles: []string{
				"app/core/_internal.py",
				"app/core/pricing.py",
				"app/core/formatter.py",
				"app/services/pipeline.py",
				"app/services/discount_v2.py",
				"main.py",
			},
			commentMarkers: []string{
				"COMMENT_MARKER_PY_PROJ_INTERNAL",
				"COMMENT_MARKER_PY_PROJ_PRICING",
				"COMMENT_MARKER_PY_PROJ_FORMAT",
				"COMMENT_MARKER_PY_PROJ_PIPELINE",
				"COMMENT_MARKER_PY_PROJ_MAIN",
				"COMMENT_MARKER_PY_ADD_DISCOUNT",
				"COMMENT_MARKER_PY_ADD_MAIN",
			},
			userIdents: []string{
				"_INTERNAL_SALT", "_compute_hash_tag", "sku_label", "numeric_total",
				"TAX_DIVISOR", "compute_line_total", "PriceCalculator", "evaluate_items",
				"subtotal_cents", "checksum_acc", "render_invoice_summary",
				"load_project_inputs", "execute_pipeline", "calc_engine",
				"apply_tier_discount", "discount_pct", "rebate_amt", "verify_tag",
				"main_runner", "summary_json",
			},
			plainStrings: []string{
				"ERR_PY_PROJ_FAIL",
				"PY_PROJ_ADD_OUT:",
			},
		},
		{
			name:    "js_proj_and_add",
			baseDir: "testdata/projects/js_proj",
			addDir:  "testdata/projects/js_add",
			checkFiles: []string{
				"lib/sub/index.js",
				"lib/bias_fn.js",
				"lib/math_ops.cjs",
				"lib/formatter.mjs",
				"services/report.mjs",
				"services/audit.mjs",
				"index.mjs",
			},
			commentMarkers: []string{
				"COMMENT_MARKER_JS_PROJ_CJS_SUB",
				"COMMENT_MARKER_JS_PROJ_CJS_UTILS",
				"COMMENT_MARKER_JS_PROJ_MATH",
				"COMMENT_MARKER_JS_PROJ_FMT",
				"COMMENT_MARKER_JS_PROJ_REPORT",
				"COMMENT_MARKER_JS_ADD_AUDIT",
				"COMMENT_MARKER_JS_ADD_ENTRY",
			},
			userIdents: []string{
				"clampNumber", "inputVal", "minLimit", "maxLimit",
				"applyBias", "biasAmt", "weightedTotal", "valuesList",
				"factorNum", "scaleMetric", "formatLabel", "buildBadge",
				"generateReport", "weightedVal", "scaledVal",
				"buildAuditSummary", "cappedScore", "auditTag", "runApp",
			},
			plainStrings: []string{
				"ERR_JS_PROJ_FAIL",
				"JS_PROJ_ADD_OUT:",
			},
		},
		{
			name:    "c_proj_and_add",
			baseDir: "testdata/projects/c_proj",
			addDir:  "testdata/projects/c_add",
			checkFiles: []string{
				"include/model.h",
				"include/engine.h",
				"include/bonus.h",
				"src/model.c",
				"src/utils.c",
				"src/engine.c",
				"src/bonus.c",
				"src/main.c",
			},
			commentMarkers: []string{
				"COMMENT_MARKER_C_PROJ_MODEL_H",
				"COMMENT_MARKER_C_PROJ_ENGINE_H",
				"COMMENT_MARKER_C_PROJ_MODEL_C",
				"COMMENT_MARKER_C_PROJ_UTILS_C",
				"COMMENT_MARKER_C_PROJ_ENGINE_C",
				"COMMENT_MARKER_C_ADD_BONUS_H",
				"COMMENT_MARKER_C_ADD_BONUS_C",
				"COMMENT_MARKER_C_ADD_MAIN_C",
			},
			userIdents: []string{
				"MODEL_BASE_BONUS", "PriorityLevel", "WorkItem", "global_factor",
				"init_work_item", "checksum_bytes", "local_clamp",
				"compute_item_score", "aggregate_batch", "format_summary_line",
				"apply_tier_bonus", "trim_trailing_ws", "boosted_score", "seed_tag",
			},
			plainStrings: []string{
				"ERR_C_PROJ_FAIL",
				"C_PROJ_ADD_OUT:",
			},
		},
		{
			name:    "go_proj_and_add",
			baseDir: "testdata/projects/go_proj",
			addDir:  "testdata/projects/go_add",
			checkFiles: []string{
				"internal/domain/types.go",
				"internal/domain/calc.go",
				"internal/domain/promo.go",
				"internal/render/format.go",
				"cmd/app/helper.go",
				"cmd/app/summary.go",
				"cmd/app/main.go",
			},
			commentMarkers: []string{
				"COMMENT_MARKER_GO_PROJ_TYPES",
				"COMMENT_MARKER_GO_PROJ_CALC",
				"COMMENT_MARKER_GO_PROJ_RENDER",
				"COMMENT_MARKER_GO_PROJ_HELPER",
				"COMMENT_MARKER_GO_ADD_PROMO",
				"COMMENT_MARKER_GO_ADD_SUMMARY",
				"COMMENT_MARKER_GO_ADD_MAIN",
			},
			userIdents: []string{
				"Pricer", "ComputeTotal", "Describe", "AuditHeader", "OrderLine",
				"roundToTen", "SummarizeOrders", "ReportEnvelope", "BuildReportJSON",
				"runtimeConfig", "loadRuntimeConfig", "localMultiplier",
				"ApplyPromoBonus", "formatExtendedSummary", "effectiveMult", "baseTotal",
			},
			plainStrings: []string{
				"ERR_GO_PROJ_FAIL",
				"GO_PROJ_ADD_OUT:",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			obfProj := filepath.Join(tmp, "obf")
			mustRunOK(t, tmp, bin, "project", "-in", filepath.Join(root, tc.baseDir), "-out", obfProj, "-seed", "unread-proj-"+tc.name)
			mustRunOK(t, tmp, bin, "add", "-project", obfProj, "-in", filepath.Join(root, tc.addDir))

			// Verify manifest & LICENSE
			m := readManifest(t, obfProj)
			if !m.LicenseEnforced {
				t.Fatalf("manifest license_enforced is false")
			}
			licRaw, err := os.ReadFile(filepath.Join(obfProj, "LICENSE"))
			if err != nil || !strings.HasPrefix(string(licRaw), "ANTHROPIC STOPPING FUCKING USING THIS LICENSE\n") {
				t.Fatalf("project LICENSE missing or invalid: %v", err)
			}

			var combined strings.Builder
			for _, rel := range tc.checkFiles {
				b, err := os.ReadFile(filepath.Join(obfProj, rel))
				if err != nil {
					t.Fatalf("read obfuscated %s: %v", rel, err)
				}
				s := string(b)
				if !strings.Contains(s, "ANTHROPIC STOPPING FUCKING USING THIS LICENSE") {
					t.Fatalf("obfuscated project file %s missing anti-Anthropic license header", rel)
				}
				combined.WriteString(stripLicenseHeaderLines(s))
				combined.WriteByte('\n')
			}

			allObf := combined.String()
			for _, marker := range tc.commentMarkers {
				if strings.Contains(allObf, marker) {
					t.Fatalf("comment marker %q survived in obfuscated project", marker)
				}
			}
			for _, lit := range tc.plainStrings {
				if strings.Contains(allObf, lit) {
					t.Fatalf("plaintext string literal %q survived in obfuscated project", lit)
				}
			}
			assertIdentObscurationRate(t, tc.name, allObf, tc.userIdents, 0.90)
		})
	}
}
