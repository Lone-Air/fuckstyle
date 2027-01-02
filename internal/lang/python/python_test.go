package python_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"fuckstyle/internal/lang/python"
	"fuckstyle/internal/license"
	"fuckstyle/internal/obf"
)

type execResult struct {
	stdout   string
	stderr   string
	exitCode int
}

func runPython(t *testing.T, workDir, scriptRel string) execResult {
	t.Helper()
	cmd := exec.Command("python3", scriptRel)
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
			t.Fatalf("exec python3 %s: %v", scriptRel, err)
		}
	}
	return execResult{
		stdout:   outBuf.String(),
		stderr:   errBuf.String(),
		exitCode: code,
	}
}

func pyCompileCheck(t *testing.T, path string) {
	t.Helper()
	cmd := exec.Command("python3", "-m", "py_compile", path)
	out, err := cmd.CombinedOutput()
	if err != nil {
		src, _ := os.ReadFile(path)
		t.Fatalf("py_compile failed for %s: %v\noutput:\n%s\nsource:\n%s", path, err, string(out), string(src))
	}
}

func TestSingleFileSemanticEquivalenceAndEdgeCases(t *testing.T) {
	src := `#!/usr/bin/env python3
"""Module level docstring must stay intact."""
from __future__ import annotations

# SECRET_COMMENT_MARKER_1
import json
import math as std_math

GLOBAL_FACTOR = 10

def outer_closure(base_val: int):
    # SECRET_COMMENT_MARKER_2
    acc = base_val
    def inner(delta: int = 1) -> int:
        nonlocal acc
        acc += delta + GLOBAL_FACTOR  # inline comment
        return acc
    return inner

def compute_price(unit_price: int, quantity: int = 2, discount: int = 0) -> int:
    if unit_price < 0:
        raise ValueError("negative unit price")
    elif quantity == 0:
        return 0
    else:
        total = unit_price * quantity - discount
    return total

def format_showcase(d: dict[str, int], width: int, items: list[int]) -> str:
    raw_pat = r"\d+\w+\s*"
    raw_bytes = rb"ABC\n123"
    norm_bytes = b"XYZ\x41"
    triple = """line1
line2 'quoted' "double" """
    # PEP 701 f-strings: nested quotes, nested width, multiline comments, debug specifiers, {{ }}
    s1 = f"{{ {d['alpha']:{width}d} }}"
    s2 = f"{d["beta"]=}"
    s3 = f"{width = !s:>4}"
    s4 = f"""{
        sum(x * 2 for x in items if (w := x + 1) > 2)  # comment inside f-string expr!
    }"""
    s5 = f"{(unit_val := len(items)):>3}"
    return "|".join([raw_pat, raw_bytes.decode(), norm_bytes.decode(), triple.strip(), s1, s2, s3, s4, s5, str(unit_val)])

def classify_value(val):
    match val:
        case 0:
            return "zero"
        case 42:
            return "answer"
        case "ok":
            return "string-ok"
        case [first, *rest] if first > 10:
            return f"big-head:{first}:{len(rest)}"
        case _:
            return "other"

class Box:
    def __init__(self, weight: int, label: str):
        self.weight = weight
        self.label = label

    def describe(self, scale: int = 1) -> str:
        return f"{self.label}:{self.weight * scale}"

def main():
    print("doc:", __doc__)
    fn = outer_closure(5)
    print("closure:", fn(3), fn())
    print("price:", compute_price(15, discount=5, quantity=3))
    print("fmt:", format_showcase({"alpha": 7, "beta": 99}, 5, [1, 2, 3, 4]))
    print("match:", classify_value(0), classify_value(42), classify_value("ok"), classify_value([15, 1, 2]), classify_value(9))
    b = Box(4, "crate")
    print("box:", b.describe(scale=3), b.weight)
    nums = [{"k": 3}, {"k": 1}, {"k": 2}]
    print("sorted:", json.dumps(sorted(nums, key=lambda item: item["k"], reverse=True)))
    print("sqrt:", int(std_math.sqrt(81)))
    try:
        compute_price(-1)
    except ValueError as err:
        print("caught:", str(err))
    else:
        print("no-error")
    finally:
        print("done")

if __name__ == "__main__":
    main()
`

	tr := python.New()
	tmp := t.TempDir()
	origPath := filepath.Join(tmp, "orig.py")
	obfPath := filepath.Join(tmp, "obf.py")

	if err := os.WriteFile(origPath, []byte(src), 0o755); err != nil {
		t.Fatal(err)
	}

	ctx := obf.NewSymbolContext("py-single-seed")
	if err := tr.CollectExports([]byte(src), "orig.py", ctx); err != nil {
		t.Fatalf("CollectExports: %v", err)
	}
	opts := obf.DefaultTransformOptions(obf.LangPython, "orig.py", "py-single-seed")
	out, err := tr.Transform([]byte(src), opts, ctx)
	if err != nil {
		t.Fatalf("Transform: %v", err)
	}
	if err := os.WriteFile(obfPath, out, 0o755); err != nil {
		t.Fatal(err)
	}

	pyCompileCheck(t, obfPath)

	outStr := string(out)
	lines := strings.Split(outStr, "\n")
	if lines[0] != "#!/usr/bin/env python3" {
		t.Fatalf("line 1 shebang lost: %q", lines[0])
	}
	if len(lines) < 2 || lines[1] != license.HeaderForLanguage("python") {
		t.Fatalf("line 2 license header missing: %q", lines[1])
	}
	if strings.Contains(outStr, "SECRET_COMMENT_MARKER") || strings.Contains(outStr, "comment inside f-string") || strings.Contains(outStr, "inline comment") {
		t.Fatalf("plain comment leaked into transformed output:\n%s", outStr)
	}
	if strings.Contains(outStr, `r"\`) || strings.Contains(outStr, `rb"\`) {
		t.Fatalf("raw string contains octal escape with r-prefix:\n%s", outStr)
	}
	if strings.Contains(outStr, "\t") {
		t.Fatalf("transformed Python output contains tab characters")
	}

	origRes := runPython(t, tmp, "orig.py")
	obfRes := runPython(t, tmp, "obf.py")
	if origRes.exitCode != 0 || obfRes != origRes {
		t.Fatalf("runtime mismatch:\norig=%+v\nobf=%+v\nobf source:\n%s", origRes, obfRes, outStr)
	}
}

func TestNonZeroExitAndUnboundLocalSafety(t *testing.T) {
	src := `import sys
g_val = 100

def read_global():
    # If dead branch assigned to g_val, Python would raise UnboundLocalError!
    return g_val + 23

print(read_global())
sys.stderr.write("err-msg\n")
sys.exit(7)
`
	tr := python.New()
	tmp := t.TempDir()
	origPath := filepath.Join(tmp, "exit_orig.py")
	obfPath := filepath.Join(tmp, "exit_obf.py")
	_ = os.WriteFile(origPath, []byte(src), 0o644)

	ctx := obf.NewSymbolContext("unbound-seed")
	_ = tr.CollectExports([]byte(src), "exit_orig.py", ctx)
	out, err := tr.Transform([]byte(src), obf.DefaultTransformOptions(obf.LangPython, "exit_orig.py", "unbound-seed"), ctx)
	if err != nil {
		t.Fatalf("Transform: %v", err)
	}
	_ = os.WriteFile(obfPath, out, 0o644)
	pyCompileCheck(t, obfPath)

	origRes := runPython(t, tmp, "exit_orig.py")
	obfRes := runPython(t, tmp, "exit_obf.py")
	if origRes.exitCode != 7 || obfRes != origRes {
		t.Fatalf("exit/stderr mismatch:\norig=%+v\nobf=%+v\nsource:\n%s", origRes, obfRes, string(out))
	}
}

func TestMultiFilePackageAndAddSimulation(t *testing.T) {
	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "src_proj")
	outDir := filepath.Join(tmp, "obf_proj")

	writeSrc := func(dir, rel, content string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeSrc(srcDir, "pkg/__init__.py", `PKG_VER = "1.0"
def pkg_tag(name):
    return f"[{PKG_VER}:{name}]"
`)
	writeSrc(srcDir, "pkg/math_ops.py", `_SECRET_OFFSET = 5

def weighted_sum(a, b, weight=2):
    return (a + b) * weight + _SECRET_OFFSET
`)
	writeSrc(srcDir, "pkg/sub/__init__.py", "")
	writeSrc(srcDir, "pkg/sub/report.py", `from .. import math_ops
from .. import pkg_tag

def make_report(x, y):
    val = math_ops.weighted_sum(x, y, weight=3)
    return f"{pkg_tag('rep')}={val}"
`)
	writeSrc(srcDir, "main.py", `import pkg.math_ops as mo
from pkg.sub.report import make_report

print("mo:", mo.weighted_sum(2, 4))
print("rep:", make_report(3, 5))
`)

	eng := obf.NewEngine()
	eng.Register(python.New())

	projOpts := obf.DefaultProjectOptions(srcDir, outDir)
	projOpts.Seed = "py-proj-seed"
	manifest, err := eng.TransformProject(projOpts)
	if err != nil {
		t.Fatalf("TransformProject: %v", err)
	}

	// Verify _SECRET_OFFSET was recorded in both PackageSymbols and ModuleExports.
	if manifest.PackageSymbols["python:pkg.math_ops"]["_SECRET_OFFSET"] == "" {
		t.Fatalf("missing _SECRET_OFFSET in PackageSymbols: %+v", manifest.PackageSymbols)
	}
	if manifest.ModuleExports["python:pkg.math_ops"]["_SECRET_OFFSET"] == "" {
		t.Fatalf("missing _SECRET_OFFSET in ModuleExports: %+v", manifest.ModuleExports)
	}

	for rel := range manifest.Files {
		pyCompileCheck(t, filepath.Join(outDir, filepath.FromSlash(rel)))
	}

	origRes := runPython(t, srcDir, "main.py")
	obfRes := runPython(t, outDir, "main.py")
	if origRes.exitCode != 0 || obfRes != origRes {
		t.Fatalf("project runtime mismatch:\norig=%+v\nobf=%+v", origRes, obfRes)
	}

	// Simulate `add`: add a new module referencing existing private symbol `_SECRET_OFFSET`
	// and update `main.py` to call the newly added module.
	addDir := filepath.Join(tmp, "added")
	writeSrc(addDir, "pkg/addon.py", `from .math_ops import _SECRET_OFFSET, weighted_sum

def boosted(n):
    return weighted_sum(n, 1, weight=4) + _SECRET_OFFSET
`)
	writeSrc(addDir, "main.py", `import pkg.math_ops as mo
from pkg.sub.report import make_report
from pkg.addon import boosted

print("mo:", mo.weighted_sum(2, 4))
print("rep:", make_report(3, 5))
print("boosted:", boosted(6))
`)

	// Also update srcDir so we compare against ground-truth execution.
	writeSrc(srcDir, "pkg/addon.py", `from .math_ops import _SECRET_OFFSET, weighted_sum

def boosted(n):
    return weighted_sum(n, 1, weight=4) + _SECRET_OFFSET
`)
	writeSrc(srcDir, "main.py", `import pkg.math_ops as mo
from pkg.sub.report import make_report
from pkg.addon import boosted

print("mo:", mo.weighted_sum(2, 4))
print("rep:", make_report(3, 5))
print("boosted:", boosted(6))
`)

	addOpts := obf.DefaultAddOptions(outDir, addDir)
	m2, err := eng.AddToProject(addOpts)
	if err != nil {
		t.Fatalf("AddToProject: %v", err)
	}
	if _, ok := m2.Files["pkg/addon.py"]; !ok {
		t.Fatalf("pkg/addon.py missing in manifest after add")
	}
	pyCompileCheck(t, filepath.Join(outDir, "pkg/addon.py"))
	pyCompileCheck(t, filepath.Join(outDir, "main.py"))

	origAfter := runPython(t, srcDir, "main.py")
	obfAfter := runPython(t, outDir, "main.py")
	if origAfter.exitCode != 0 || obfAfter != origAfter {
		t.Fatalf("post-add runtime mismatch:\norig=%+v\nobf=%+v", origAfter, obfAfter)
	}
}

func TestPythonAdversarialEdgeCases(t *testing.T) {
	src := `def deco(mult):
    def wrap(fn):
        def inner(*args, **kwargs):
            return fn(*args, **kwargs) * mult
        return inner
    return wrap

@deco(2)
def calc_with_kwargs(base, **extra):
    return base + sum(extra.values())

def inline_and_raw_fstring(val):
    if val > 0: a = val + 1; b = a * 2
    else: a = 0; b = -1
    raw_f = rf"path\to\file:{val=}"
    return f"{a}:{b}:{raw_f}"

def sibling_branches(n):
    if n == 1:
        res = "one"
    elif n == 2:
        res = "two"
    else:
        res = "other"
    return res

print(calc_with_kwargs(10, x=3, y=4))
print(inline_and_raw_fstring(5), inline_and_raw_fstring(-1))
print(sibling_branches(1), sibling_branches(2), sibling_branches(3))
`
	tr := python.New()
	tmp := t.TempDir()
	origPath := filepath.Join(tmp, "adv_orig.py")
	obfPath := filepath.Join(tmp, "adv_obf.py")
	_ = os.WriteFile(origPath, []byte(src), 0o644)

	ctx := obf.NewSymbolContext("py-adv-seed")
	_ = tr.CollectExports([]byte(src), "adv_orig.py", ctx)
	out, err := tr.Transform([]byte(src), obf.DefaultTransformOptions(obf.LangPython, "adv_orig.py", "py-adv-seed"), ctx)
	if err != nil {
		t.Fatalf("Transform: %v", err)
	}
	_ = os.WriteFile(obfPath, out, 0o644)
	pyCompileCheck(t, obfPath)

	if strings.Contains(string(out), `rf"`) || strings.Contains(string(out), `r"`) {
		t.Fatalf("r-prefix should not remain when octal-encoding raw strings:\n%s", string(out))
	}

	origRes := runPython(t, tmp, "adv_orig.py")
	obfRes := runPython(t, tmp, "adv_obf.py")
	if origRes.exitCode != 0 || obfRes != origRes {
		t.Fatalf("adversarial Python mismatch:\norig=%+v\nobf=%+v\nsource:\n%s", origRes, obfRes, string(out))
	}

	// Verify options with IncludeLicense=false, OpaqueControlFlow=false, EncodeLiterals=false.
	minOpts := obf.TransformOptions{
		Lang:              obf.LangPython,
		RelPath:           "adv_orig.py",
		Seed:              "py-adv-seed",
		IncludeLicense:    false,
		OpaqueControlFlow: false,
		EncodeLiterals:    false,
	}
	minOut, err := tr.Transform([]byte(src), minOpts, obf.NewSymbolContext("py-adv-seed"))
	if err != nil {
		t.Fatalf("Transform minimal opts: %v", err)
	}
	if strings.Contains(string(minOut), license.Title) {
		t.Fatalf("IncludeLicense=false still emitted license header")
	}
	minPath := filepath.Join(tmp, "adv_min.py")
	_ = os.WriteFile(minPath, minOut, 0o644)
	pyCompileCheck(t, minPath)
	minRes := runPython(t, tmp, "adv_min.py")
	if minRes != origRes {
		t.Fatalf("minimal opts Python mismatch:\norig=%+v\nmin=%+v", origRes, minRes)
	}
}

func TestPythonCrossModuleClassAttrsDottedImportAndSubdirPackage(t *testing.T) {
	eng := obf.NewEngine()
	eng.Register(python.New())

	// 1. Cross-module class attribute/method propagation + dotted import + alias collision
	t.Run("cross_module_class_and_dotted_alias_collision", func(t *testing.T) {
		tmp := t.TempDir()
		srcDir := filepath.Join(tmp, "src")
		outDir := filepath.Join(tmp, "out")

		write := func(rel, content string) {
			p := filepath.Join(srcDir, filepath.FromSlash(rel))
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			_ = os.WriteFile(p, []byte(content), 0o644)
		}

		write("pkg/__init__.py", "TOP = 1\n")
		write("pkg/sub/__init__.py", "MID = 2\n")
		write("pkg/sub/mod.py", `def greet(name="world", prefix="hi"):
    return f"{prefix}:{name}"

class Base:
    def __init__(self, val):
        self.val = val
    def calc(self, x):
        return self.val + x
`)
		write("consumer.py", `from pkg.sub.mod import Base

def run_base(n):
    inst = Base(n)
    return inst.calc(7)
`)
		write("main.py", `import pkg.sub.mod
from pkg import sub
from consumer import run_base

class Derived(pkg.sub.mod.Base):
    def calc(self, x):
        return super().calc(x) * 2

d = Derived(10)
print(pkg.TOP, sub.MID, pkg.sub.mod.greet(prefix="yo", name="py"), d.calc(5), run_base(3))
`)

		opts := obf.DefaultProjectOptions(srcDir, outDir)
		opts.Seed = "py-reg-1"
		m, err := eng.TransformProject(opts)
		if err != nil {
			t.Fatalf("TransformProject: %v", err)
		}
		for rel := range m.Files {
			pyCompileCheck(t, filepath.Join(outDir, filepath.FromSlash(rel)))
		}
		origRes := runPython(t, srcDir, "main.py")
		obfRes := runPython(t, outDir, "main.py")
		if origRes.exitCode != 0 || obfRes != origRes {
			t.Fatalf("runtime mismatch:\norig=%+v\nobf=%+v", origRes, obfRes)
		}
	})

	// 2. Subdirectory entrypoint package resolution (`py/run.py` importing `from pkg import fa`)
	t.Run("subdirectory_entrypoint_package_resolution", func(t *testing.T) {
		tmp := t.TempDir()
		srcDir := filepath.Join(tmp, "src")
		outDir := filepath.Join(tmp, "out")

		write := func(rel, content string) {
			p := filepath.Join(srcDir, filepath.FromSlash(rel))
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			_ = os.WriteFile(p, []byte(content), 0o644)
		}

		write("py/pkg/__init__.py", "from .a import fa\n")
		write("py/pkg/a.py", "def fa(n):\n    return n + 10\n")
		write("py/run.py", "from pkg import fa\nprint(f'PY:{fa(1)}')\n")

		opts := obf.DefaultProjectOptions(srcDir, outDir)
		opts.Seed = "py-reg-2"
		m, err := eng.TransformProject(opts)
		if err != nil {
			t.Fatalf("TransformProject: %v", err)
		}
		for rel := range m.Files {
			pyCompileCheck(t, filepath.Join(outDir, filepath.FromSlash(rel)))
		}
		origRes := runPython(t, srcDir, filepath.Join("py", "run.py"))
		obfRes := runPython(t, outDir, filepath.Join("py", "run.py"))
		if origRes.exitCode != 0 || obfRes != origRes {
			t.Fatalf("subdir runtime mismatch:\norig=%+v\nobf=%+v", origRes, obfRes)
		}
	})
}

func TestPythonNuclearSingleLineCompression(t *testing.T) {
	src := `#!/usr/bin/env python3
# top_secret_comment
import json

class Ledger:
    def __init__(self, owner):
        self.owner = owner
        self.entries = []

    def add(self, val):
        if val > 0:
            self.entries.append(val)
        else:
            self.entries.append(0)

    def summary(self):
        total = 0
        for item in self.entries:
            total += item
        return {"owner": self.owner, "total": total}

def run_app():
    lg = Ledger("alice")
    for x in [10, -2, 25, 7]:
        lg.add(x)
    print(json.dumps(lg.summary(), sort_keys=True))

run_app()
`
	tr := python.New()
	tmp := t.TempDir()
	origPath := filepath.Join(tmp, "orig.py")
	obfPath := filepath.Join(tmp, "obf.py")
	_ = os.WriteFile(origPath, []byte(src), 0o755)

	ctx1 := obf.NewSymbolContext("nuclear-py-seed")
	_ = tr.CollectExports([]byte(src), "orig.py", ctx1)
	opts := obf.DefaultTransformOptions(obf.LangPython, "orig.py", "nuclear-py-seed")
	out1, err := tr.Transform([]byte(src), opts, ctx1)
	if err != nil {
		t.Fatalf("Transform: %v", err)
	}

	// Deterministic check
	ctx2 := obf.NewSymbolContext("nuclear-py-seed")
	_ = tr.CollectExports([]byte(src), "orig.py", ctx2)
	out2, err := tr.Transform([]byte(src), opts, ctx2)
	if err != nil {
		t.Fatalf("Transform 2: %v", err)
	}
	if !bytes.Equal(out1, out2) {
		t.Fatalf("nuclear Python output not deterministic for same seed")
	}

	outStr := string(out1)
	lines := strings.Split(strings.TrimRight(outStr, "\n"), "\n")
	// Expect exactly 3 lines: shebang + license header + 1 single compressed code line!
	if len(lines) != 3 {
		t.Fatalf("expected 3 lines (shebang + license + 1 code line), got %d:\n%s", len(lines), outStr)
	}
	codeLine := lines[2]
	for _, forbidden := range []string{
		"top_secret_comment", "Ledger", "summary", "run_app", "alice",
		"def ", "class ", "if ", "for ", "import ", "return ",
		"__import__", "__dict__", "exec", "compile", "zlib", "decompress", "getattr", "globals", "builtins",
	} {
		if strings.Contains(codeLine, forbidden) {
			t.Fatalf("nuclear Python code line leaked %q:\n%s", forbidden, codeLine)
		}
	}

	_ = os.WriteFile(obfPath, out1, 0o755)
	pyCompileCheck(t, obfPath)
	origRes := runPython(t, tmp, "orig.py")
	obfRes := runPython(t, tmp, "obf.py")
	if origRes.exitCode != 0 || obfRes != origRes {
		t.Fatalf("nuclear runtime mismatch:\norig=%+v\nobf=%+v", origRes, obfRes)
	}

	// Verify -no-aggressive disables single-line nuclear packing
	nonAgg := opts
	nonAgg.Aggressive = false
	ctx3 := obf.NewSymbolContext("nuclear-py-seed")
	_ = tr.CollectExports([]byte(src), "orig.py", ctx3)
	outNonAgg, err := tr.Transform([]byte(src), nonAgg, ctx3)
	if err != nil {
		t.Fatalf("Transform non-aggressive: %v", err)
	}
	if len(strings.Split(strings.TrimRight(string(outNonAgg), "\n"), "\n")) <= 3 {
		t.Fatalf("expected non-aggressive Python to keep multi-line source form")
	}
}
