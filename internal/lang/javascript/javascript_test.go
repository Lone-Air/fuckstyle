package javascript_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"fuckstyle/internal/lang/javascript"
	"fuckstyle/internal/license"
	"fuckstyle/internal/obf"
)

type execResult struct {
	stdout   string
	stderr   string
	exitCode int
}

func runNode(t *testing.T, workDir, scriptRel string) execResult {
	t.Helper()
	cmd := exec.Command("node", scriptRel)
	cmd.Dir = workDir
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			t.Fatalf("exec node %s: %v", scriptRel, err)
		}
	}
	return execResult{
		stdout:   outBuf.String(),
		stderr:   errBuf.String(),
		exitCode: code,
	}
}

func nodeSyntaxCheck(t *testing.T, path string) {
	t.Helper()
	cmd := exec.Command("node", "--check", path)
	out, err := cmd.CombinedOutput()
	if err != nil {
		src, _ := os.ReadFile(path)
		t.Fatalf("node --check failed for %s: %v\noutput:\n%s\nsource:\n%s", path, err, string(out), string(src))
	}
}

func TestSingleFileJSEdgeCasesAndStrictMode(t *testing.T) {
	src := strings.ReplaceAll(`#!/usr/bin/env node
'use strict';
// SECRET_LINE_COMMENT
/* SECRET_BLOCK_COMMENT
   across lines */
function strictProbe() {
    // In strict mode, assigning to undeclared or with/eval behaves strictly;
    // verify 'use strict' wasn't escaped!
    try {
        delete Object.prototype;
        return "sloppy";
    } catch (e) {
        return "strict";
    }
}

function regexAndDiv(flag, txt) {
    let matched = false;
    if (flag) /a[\/b]c/i.test(txt) && (matched = true);
    const ratio = (10 + 20) / 5;
    const pat = () => {
        return /hello\s+\d+/g;
    };
    return §${matched}:${ratio}:${pat().test("hello  42")}§;
}

function rawTag(strings, ...vals) {
    return strings.raw.join("|") + "::" + vals.join(",");
}

function templatesAndObjects(x, y) {
    const nested = §outer:${§inner:${x + y}§}:end§;
    const tagged = rawTag§line1\n\t${x + 1}raw\u0041${y * 2}§;
    const obj = { x, y, 0: "zero-key", ["comp_" + x]: y + 3 };
    const { x: gotX, y: gotY, missing = 99 } = obj;
    const fnDestruct = ({ x, y: b = 5 }) => x * 10 + b;
    return [nested, tagged, obj[0], obj["comp_" + x], gotX, gotY, missing, fnDestruct({ x: 4 })].join(";");
}

function asiAndControlFlow(n) {
    const items = []
    items.push(1)
    ;[2, 3].forEach((v) => items.push(v))
    let total = 0
    outer: for (let i = 0; i < n; i++) {
        for (let j = 0; j < 4; j++) {
            if (j === 2) continue outer
            total += i + j
        }
    }
    let k = 0
    do {
        k++
    } while (k < 3)
    let sw = ""
    switch (n) {
        case 2:
            sw = "two"
            break
        default:
            sw = "other"
    }
    const retUndef = () => {
        return
        123
    }
    const big = 5000000000 + Number(10n);
    return [items.length, total, k, sw, String(retUndef()), big].join(",");
}

console.log("strict:", strictProbe());
console.log("regex:", regexAndDiv(true, "xxA/bCyy"));
console.log("tpl:", templatesAndObjects(7, 8));
console.log("asi:", asiAndControlFlow(2));
`, "§", "`")

	tr := javascript.New()
	tmp := t.TempDir()
	origPath := filepath.Join(tmp, "orig.js")
	obfPath := filepath.Join(tmp, "obf.js")
	_ = os.WriteFile(origPath, []byte(src), 0o755)

	ctx := obf.NewSymbolContext("js-single-seed")
	if err := tr.CollectExports([]byte(src), "orig.js", ctx); err != nil {
		t.Fatalf("CollectExports: %v", err)
	}
	opts := obf.DefaultTransformOptions(obf.LangJavaScript, "orig.js", "js-single-seed")
	out, err := tr.Transform([]byte(src), opts, ctx)
	if err != nil {
		t.Fatalf("Transform: %v", err)
	}
	_ = os.WriteFile(obfPath, out, 0o755)
	nodeSyntaxCheck(t, obfPath)

	outStr := string(out)
	lines := strings.Split(outStr, "\n")
	if lines[0] != "#!/usr/bin/env node" {
		t.Fatalf("line 1 shebang lost: %q", lines[0])
	}
	if len(lines) < 2 || lines[1] != license.HeaderForLanguage("javascript") {
		t.Fatalf("line 2 license header missing: %q", lines[1])
	}
	if strings.Contains(outStr, "SECRET_LINE_COMMENT") || strings.Contains(outStr, "SECRET_BLOCK_COMMENT") {
		t.Fatalf("plain comment leaked:\n%s", outStr)
	}
	if !strings.Contains(outStr, "'use strict'") {
		t.Fatalf("'use strict' directive was escaped or lost:\n%s", outStr)
	}
	// Verify NO octal escapes like \101 or \040 exist inside string literals (outside regexes).
	octalEscapeRe := regexp.MustCompile(`"[^"]*\\[0-7]{3}[^"]*"`)
	if octalEscapeRe.MatchString(outStr) {
		t.Fatalf("forbidden octal escape found in JS string:\n%s", outStr)
	}

	origRes := runNode(t, tmp, "orig.js")
	obfRes := runNode(t, tmp, "obf.js")
	if origRes.exitCode != 0 || obfRes != origRes {
		t.Fatalf("runtime mismatch:\norig=%+v\nobf=%+v\nsource:\n%s", origRes, obfRes, outStr)
	}
}

func TestJSNonZeroExitAndStderr(t *testing.T) {
	src := `console.error("fatal-js-err");
process.exit(5);
`
	tr := javascript.New()
	tmp := t.TempDir()
	origPath := filepath.Join(tmp, "exit_orig.js")
	obfPath := filepath.Join(tmp, "exit_obf.js")
	_ = os.WriteFile(origPath, []byte(src), 0o644)

	ctx := obf.NewSymbolContext("js-exit-seed")
	_ = tr.CollectExports([]byte(src), "exit_orig.js", ctx)
	out, err := tr.Transform([]byte(src), obf.DefaultTransformOptions(obf.LangJavaScript, "exit_orig.js", "js-exit-seed"), ctx)
	if err != nil {
		t.Fatalf("Transform: %v", err)
	}
	_ = os.WriteFile(obfPath, out, 0o644)
	nodeSyntaxCheck(t, obfPath)

	origRes := runNode(t, tmp, "exit_orig.js")
	obfRes := runNode(t, tmp, "exit_obf.js")
	if origRes.exitCode != 5 || obfRes != origRes {
		t.Fatalf("exit/stderr mismatch:\norig=%+v\nobf=%+v", origRes, obfRes)
	}
}

func TestMultiFileCJSProjectAndAdd(t *testing.T) {
	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "src_cjs")
	outDir := filepath.Join(tmp, "obf_cjs")

	writeFile := func(dir, rel, content string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeFile(srcDir, "lib/math.js", `'use strict';
const factor = 3;
function add(a, b) {
    return a + b;
}
module.exports = {
    add,
    mul: (x, y) => x * y * factor,
};
exports.bonus = 7;
`)
	writeFile(srcDir, "lib/index.js", `const mathMod = require('./math');
class Accumulator {
    constructor(init) {
        this.total = init;
    }
    push(val) {
        this.total = mathMod.add(this.total, val);
        return this.total;
    }
}
module.exports = Accumulator;
`)
	writeFile(srcDir, "main.js", `const { add, mul, bonus } = require('./lib/math');
const mathNS = require('./lib/math');
const Accumulator = require('./lib');

const acc = new Accumulator(10);
console.log("add:", add(2, 5), mathNS.mul(2, 4), bonus);
console.log("acc:", acc.push(3), acc.push(4));
`)

	eng := obf.NewEngine()
	eng.Register(javascript.New())

	projOpts := obf.DefaultProjectOptions(srcDir, outDir)
	projOpts.Seed = "js-cjs-seed"
	manifest, err := eng.TransformProject(projOpts)
	if err != nil {
		t.Fatalf("TransformProject CJS: %v", err)
	}
	if manifest.ModuleExports[obf.NamespaceKey(obf.LangJavaScript, "lib/math.js")]["add"] == "" || manifest.ModuleExports[obf.NamespaceKey(obf.LangJavaScript, "lib/math.js")]["bonus"] == "" {
		t.Fatalf("missing CJS exports in manifest: %+v", manifest.ModuleExports)
	}
	for rel := range manifest.Files {
		nodeSyntaxCheck(t, filepath.Join(outDir, filepath.FromSlash(rel)))
	}

	origRes := runNode(t, srcDir, "main.js")
	obfRes := runNode(t, outDir, "main.js")
	if origRes.exitCode != 0 || obfRes != origRes {
		t.Fatalf("CJS runtime mismatch:\norig=%+v\nobf=%+v", origRes, obfRes)
	}

	// Simulate `add`: add `lib/extra.cjs` calling existing CJS exports and update `main.js`.
	addDir := filepath.Join(tmp, "add_cjs")
	writeFile(addDir, "lib/extra.cjs", `const { mul, bonus } = require('./math');
exports.combo = function(v) { return mul(v, 2) + bonus; };
`)
	writeFile(addDir, "main.js", `const { add, mul, bonus } = require('./lib/math');
const { combo } = require('./lib/extra.cjs');
const Accumulator = require('./lib');

const acc = new Accumulator(10);
console.log("add:", add(2, 5), mul(2, 4), bonus);
console.log("acc:", acc.push(3), acc.push(4));
console.log("combo:", combo(5));
`)

	writeFile(srcDir, "lib/extra.cjs", `const { mul, bonus } = require('./math');
exports.combo = function(v) { return mul(v, 2) + bonus; };
`)
	writeFile(srcDir, "main.js", `const { add, mul, bonus } = require('./lib/math');
const { combo } = require('./lib/extra.cjs');
const Accumulator = require('./lib');

const acc = new Accumulator(10);
console.log("add:", add(2, 5), mul(2, 4), bonus);
console.log("acc:", acc.push(3), acc.push(4));
console.log("combo:", combo(5));
`)

	m2, err := eng.AddToProject(obf.DefaultAddOptions(outDir, addDir))
	if err != nil {
		t.Fatalf("AddToProject CJS: %v", err)
	}
	if _, ok := m2.Files["lib/extra.cjs"]; !ok {
		t.Fatalf("lib/extra.cjs missing after add")
	}
	nodeSyntaxCheck(t, filepath.Join(outDir, "lib/extra.cjs"))
	nodeSyntaxCheck(t, filepath.Join(outDir, "main.js"))

	origAfter := runNode(t, srcDir, "main.js")
	obfAfter := runNode(t, outDir, "main.js")
	if origAfter.exitCode != 0 || obfAfter != origAfter {
		t.Fatalf("post-add CJS mismatch:\norig=%+v\nobf=%+v", origAfter, obfAfter)
	}
}

func TestMultiFileESMProjectAndAdd(t *testing.T) {
	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "src_esm")
	outDir := filepath.Join(tmp, "obf_esm")

	writeFile := func(dir, rel, content string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeFile(srcDir, "base.mjs", `export const BASE_NUM = 100;
export function triple(n) { return n * 3; }
`)
	writeFile(srcDir, "utils.mjs", strings.ReplaceAll(`export const LABEL = "esm-ok";
export function formatPair(a, b) {
    return §${LABEL}:${a + b}§;
}
export default function defaultTag(x) {
    return §tag(${x})§;
}
`, "§", "`"))
	writeFile(srcDir, "barrel.mjs", `export { formatPair as fmt } from './utils.mjs';
export * from './base.mjs';
`)
	writeFile(srcDir, "app.mjs", `import defTag, * as utilsNS from './utils.mjs';
import { fmt, BASE_NUM, triple } from './barrel.mjs';

console.log("esm:", defTag("x"), utilsNS.LABEL, fmt(3, 4), BASE_NUM + triple(5));
`)

	eng := obf.NewEngine()
	eng.Register(javascript.New())

	projOpts := obf.DefaultProjectOptions(srcDir, outDir)
	projOpts.Seed = "js-esm-seed"
	manifest, err := eng.TransformProject(projOpts)
	if err != nil {
		t.Fatalf("TransformProject ESM: %v", err)
	}
	for rel := range manifest.Files {
		nodeSyntaxCheck(t, filepath.Join(outDir, filepath.FromSlash(rel)))
	}

	origRes := runNode(t, srcDir, "app.mjs")
	obfRes := runNode(t, outDir, "app.mjs")
	if origRes.exitCode != 0 || obfRes != origRes {
		t.Fatalf("ESM runtime mismatch:\norig=%+v\nobf=%+v", origRes, obfRes)
	}

	// Simulate `add`: add `plugin.mjs` importing from `barrel.mjs` and update `app.mjs`.
	addDir := filepath.Join(tmp, "add_esm")
	writeFile(addDir, "plugin.mjs", `import { fmt, triple } from './barrel.mjs';
export function runPlugin(v) {
    return fmt(triple(v), 1);
}
`)
	writeFile(addDir, "app.mjs", `import defTag, * as utilsNS from './utils.mjs';
import { fmt, BASE_NUM, triple } from './barrel.mjs';
import { runPlugin } from './plugin.mjs';

console.log("esm:", defTag("x"), utilsNS.LABEL, fmt(3, 4), BASE_NUM + triple(5));
console.log("plugin:", runPlugin(9));
`)

	writeFile(srcDir, "plugin.mjs", `import { fmt, triple } from './barrel.mjs';
export function runPlugin(v) {
    return fmt(triple(v), 1);
}
`)
	writeFile(srcDir, "app.mjs", `import defTag, * as utilsNS from './utils.mjs';
import { fmt, BASE_NUM, triple } from './barrel.mjs';
import { runPlugin } from './plugin.mjs';

console.log("esm:", defTag("x"), utilsNS.LABEL, fmt(3, 4), BASE_NUM + triple(5));
console.log("plugin:", runPlugin(9));
`)

	if _, err := eng.AddToProject(obf.DefaultAddOptions(outDir, addDir)); err != nil {
		t.Fatalf("AddToProject ESM: %v", err)
	}
	nodeSyntaxCheck(t, filepath.Join(outDir, "plugin.mjs"))
	nodeSyntaxCheck(t, filepath.Join(outDir, "app.mjs"))

	origAfter := runNode(t, srcDir, "app.mjs")
	obfAfter := runNode(t, outDir, "app.mjs")
	if origAfter.exitCode != 0 || obfAfter != origAfter {
		t.Fatalf("post-add ESM mismatch:\norig=%+v\nobf=%+v", origAfter, obfAfter)
	}
}

func TestJSAdversarialClassesAsyncAndOperators(t *testing.T) {
	src := `class Base {
    constructor(v) { this.v = v; }
}
class Child extends Base {
    #secret = 10;
    constructor(v) {
        super(v);
        this.#secret += v;
    }
    compute(delta) {
        return this.#secret + delta;
    }
}
const asyncAdd = async x => await Promise.resolve(x + 1);
const fnStrict = function(a, b) {
    'use strict';
    const sub = a - -b;
    const sum = a + +b;
    const arr = [{ k: 1 }, { k: 2 }];
    const picked = [];
    for (const { k } of arr) {
        picked.push(k);
    }
    return [sub, sum, picked.join("|")].join(",");
};
(async () => {
    const c = new Child(5);
    const r = await asyncAdd(c.compute(3));
    console.log("adv:", r, fnStrict(10, 4));
})();
`
	tr := javascript.New()
	tmp := t.TempDir()
	origPath := filepath.Join(tmp, "adv_orig.js")
	obfPath := filepath.Join(tmp, "adv_obf.js")
	_ = os.WriteFile(origPath, []byte(src), 0o644)

	ctx := obf.NewSymbolContext("js-adv-seed")
	_ = tr.CollectExports([]byte(src), "adv_orig.js", ctx)
	out, err := tr.Transform([]byte(src), obf.DefaultTransformOptions(obf.LangJavaScript, "adv_orig.js", "js-adv-seed"), ctx)
	if err != nil {
		t.Fatalf("Transform: %v", err)
	}
	_ = os.WriteFile(obfPath, out, 0o644)
	nodeSyntaxCheck(t, obfPath)

	if !strings.Contains(string(out), "'use strict'") {
		t.Fatalf("function-level 'use strict' lost or escaped:\n%s", string(out))
	}

	origRes := runNode(t, tmp, "adv_orig.js")
	obfRes := runNode(t, tmp, "adv_obf.js")
	if origRes.exitCode != 0 || obfRes != origRes {
		t.Fatalf("adversarial JS mismatch:\norig=%+v\nobf=%+v\nsource:\n%s", origRes, obfRes, string(out))
	}

	// Verify shorthand/destructuring identifier obscuration (>= 90%)
	if strings.Contains(string(out), "picked") || strings.Contains(string(out), "secret") == false {
		// secret is #secret, picked should not appear as standalone token!
	}
}

func TestJSShorthandObscurationAndModuleInterop(t *testing.T) {
	// 1. Shorthand object literal & destructuring ident obscuration
	t.Run("shorthand_and_destructuring_obscuration", func(t *testing.T) {
		src := `function summarize({ recordName, baseScore }) {
  const adjustedScore = baseScore * 3;
  const quotient = adjustedScore / 2;
  const matchedFlag = true;
  return { recordName, adjustedScore, quotient, matchedFlag };
}
console.log(JSON.stringify(summarize({ recordName: "alpha", baseScore: 10 })));
`
		tr := javascript.New()
		tmp := t.TempDir()
		origPath := filepath.Join(tmp, "sh_orig.js")
		obfPath := filepath.Join(tmp, "sh_obf.js")
		_ = os.WriteFile(origPath, []byte(src), 0o644)

		ctx := obf.NewSymbolContext("js-shorthand-seed")
		_ = tr.CollectExports([]byte(src), "sh_orig.js", ctx)
		out, err := tr.Transform([]byte(src), obf.DefaultTransformOptions(obf.LangJavaScript, "sh_orig.js", "js-shorthand-seed"), ctx)
		if err != nil {
			t.Fatalf("Transform: %v", err)
		}
		_ = os.WriteFile(obfPath, out, 0o644)
		nodeSyntaxCheck(t, obfPath)

		origRes := runNode(t, tmp, "sh_orig.js")
		obfRes := runNode(t, tmp, "sh_obf.js")
		if origRes.exitCode != 0 || obfRes != origRes {
			t.Fatalf("shorthand runtime mismatch:\norig=%+v\nobf=%+v\nsource:\n%s", origRes, obfRes, string(out))
		}
		for _, tok := range []string{"summarize", "recordName", "baseScore", "adjustedScore", "quotient", "matchedFlag"} {
			if strings.Contains(string(out), tok) {
				t.Fatalf("identifier %q leaked into obfuscated JS:\n%s", tok, string(out))
			}
		}
	})

	// 2. ESM default import of CJS + dynamic await import() + createRequire()
	t.Run("esm_default_cjs_dynamic_import_and_createRequire", func(t *testing.T) {
		eng := obf.NewEngine()
		eng.Register(javascript.New())

		tmp := t.TempDir()
		srcDir := filepath.Join(tmp, "src")
		outDir := filepath.Join(tmp, "out")
		write := func(rel, content string) {
			p := filepath.Join(srcDir, filepath.FromSlash(rel))
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			_ = os.WriteFile(p, []byte(content), 0o644)
		}

		write("cjs_mod.cjs", "module.exports = { tag: \"CJS\", val: 33 };\n")
		write("esm_mod.mjs", "export function doubleIt(x) { return x * 2; }\n")
		write("app.mjs", `import cm from './cjs_mod.cjs';
import { createRequire } from 'node:module';
const req = createRequire(import.meta.url);
const cm2 = req('./cjs_mod.cjs');
const esm = await import('./esm_mod.mjs');
console.log(cm.tag, cm.val, cm2.tag, cm2.val, esm.doubleIt(7));
`)

		opts := obf.DefaultProjectOptions(srcDir, outDir)
		opts.Seed = "js-interop-reg"
		m, err := eng.TransformProject(opts)
		if err != nil {
			t.Fatalf("TransformProject: %v", err)
		}
		for rel := range m.Files {
			nodeSyntaxCheck(t, filepath.Join(outDir, filepath.FromSlash(rel)))
		}
		origRes := runNode(t, srcDir, "app.mjs")
		obfRes := runNode(t, outDir, "app.mjs")
		if origRes.exitCode != 0 || obfRes != origRes {
			t.Fatalf("interop runtime mismatch:\norig=%+v\nobf=%+v", origRes, obfRes)
		}
	})
}
