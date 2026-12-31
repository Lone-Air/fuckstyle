package integration

import (
	"os"
	"path/filepath"
	"testing"
)

func writeRegFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// Regression: C11 compound literals `(Point){ .y = y, .x = x }` must not have
// opaque control-flow injected inside `{ ... }`, and `offsetof(Point, y)` must
// resolve the struct member name even when a local/global variable `y` exists.
func TestRegressionC11CompoundLiteralAndOffsetofCollision(t *testing.T) {
	bin := ensureCLIBinary(t)
	tmp := t.TempDir()

	srcPath := filepath.Join(tmp, "adv_c.c")
	obfPath := filepath.Join(tmp, "adv_c_obf.c")
	origBin := filepath.Join(tmp, "orig_bin")
	obfBin := filepath.Join(tmp, "obf_bin")

	writeRegFile(t, srcPath, `#include <stdio.h>
#include <stddef.h>

typedef struct Point {
    int x;
    int y;
} Point;

int x = 100;

int main(void) {
    int y = 5;
    Point p = { .x = 7, .y = 9 };
    Point q = (Point){ .y = y, .x = x };
    printf("pts:%d,%d;%d,%d;off:%zu\n", p.x, p.y, q.x, q.y, offsetof(Point, y));
    return 0;
}
`)

	mustRunOK(t, tmp, bin, "file", "-in", srcPath, "-out", obfPath, "-seed", "reg-c-compound")
	mustRunOK(t, tmp, "gcc", "-std=c11", srcPath, "-o", origBin)
	origRes := mustRunOK(t, tmp, origBin)

	mustRunOK(t, tmp, "gcc", "-std=c11", "-fsyntax-only", obfPath)
	mustRunOK(t, tmp, "gcc", "-std=c11", obfPath, "-o", obfBin)
	obfRes := mustRunOK(t, tmp, obfBin)

	if obfRes.stdout != origRes.stdout || obfRes.exitCode != origRes.exitCode {
		t.Fatalf("C11 compound literal / offsetof mismatch:\norig: %q\nobf:  %q", origRes.stdout, obfRes.stdout)
	}
}

// Regression: Multi-file C11 project where a header typedef struct is used in
// function parameter lists across multiple .c files.
func TestRegressionC11MultiFileTypedefStructParam(t *testing.T) {
	bin := ensureCLIBinary(t)
	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "src")
	outDir := filepath.Join(tmp, "out")

	writeRegFile(t, filepath.Join(srcDir, "include", "shared.h"), `#ifndef SHARED_H
#define SHARED_H

typedef struct Item {
    int id;
    int value;
} Item;

extern int g_shared_counter;
int process_a(Item *it);
int process_b(Item *it);

#endif
`)
	writeRegFile(t, filepath.Join(srcDir, "src", "a.c"), `#include "shared.h"

int g_shared_counter = 10;

static int helper(int v) {
    return v + 100;
}

int process_a(Item *it) {
    g_shared_counter += it->value;
    return helper(it->id) + g_shared_counter;
}
`)
	writeRegFile(t, filepath.Join(srcDir, "src", "b.c"), `#include "shared.h"

static int helper(int v) {
    return v * 10;
}

int process_b(Item *it) {
    return helper(it->id) + it->value;
}
`)
	writeRegFile(t, filepath.Join(srcDir, "src", "main.c"), `#include <stdio.h>
#include "shared.h"

int main(void) {
    Item it = { .id = 3, .value = 7 };
    printf("proj:%d,%d,%d\n", process_a(&it), process_b(&it), g_shared_counter);
    return 0;
}
`)

	mustRunOK(t, tmp, bin, "project", "-in", srcDir, "-out", outDir, "-seed", "reg-c-proj")

	origBin := filepath.Join(tmp, "orig")
	obfBin := filepath.Join(tmp, "obf")
	mustRunOK(t, srcDir, "gcc", "-std=c11", "-Iinclude", "src/a.c", "src/b.c", "src/main.c", "-o", origBin)
	origRes := mustRunOK(t, srcDir, origBin)

	mustRunOK(t, outDir, "gcc", "-std=c11", "-Iinclude", "src/a.c", "src/b.c", "src/main.c", "-o", obfBin)
	obfRes := mustRunOK(t, outDir, obfBin)

	if obfRes.stdout != origRes.stdout {
		t.Fatalf("C11 multi-file output mismatch:\norig: %q\nobf:  %q", origRes.stdout, obfRes.stdout)
	}
}

// Regression: Go struct with struct tags embedding another struct must rename
// the embedded field key in struct literals (`Worker{Base: Base{...}}`).
func TestRegressionGoEmbeddedStructLiteralWithTags(t *testing.T) {
	bin := ensureCLIBinary(t)
	tmp := t.TempDir()
	srcPath := filepath.Join(tmp, "embed_tags.go")
	obfPath := filepath.Join(tmp, "embed_tags_obf.go")

	writeRegFile(t, srcPath, `package main

import (
	"encoding/json"
	"fmt"
)

type Base struct {
	prefix string
}

func (b Base) Tag() string {
	return "[" + b.prefix + "]"
}

type Worker struct {
	Base
	Count int    `+"`json:\"count\"`"+`
	Label string `+"`json:\"label\"`"+`
}

func main() {
	w := &Worker{Base: Base{prefix: "CORE"}, Count: 10, Label: "alpha"}
	b, err := json.Marshal(w)
	if err != nil {
		panic(err)
	}
	fmt.Println(w.Tag(), string(b))
}
`)

	mustRunOK(t, tmp, bin, "file", "-in", srcPath, "-out", obfPath, "-seed", "reg-go-embed-tags")
	origRes := mustRunOK(t, tmp, "go", "run", srcPath)
	obfRes := mustRunOK(t, tmp, "go", "run", obfPath)

	if obfRes.stdout != origRes.stdout {
		t.Fatalf("Go embedded struct + tags mismatch:\norig: %q\nobf:  %q", origRes.stdout, obfRes.stdout)
	}
}

// Regression: Python dotted `import pkg.sub.mod` alongside `from pkg import sub`,
// and cross-file base class / attribute resolution.
func TestRegressionPythonDottedImportAndSubdirPackage(t *testing.T) {
	bin := ensureCLIBinary(t)

	t.Run("dotted_import_and_alias_collision", func(t *testing.T) {
		tmp := t.TempDir()
		srcDir := filepath.Join(tmp, "src")
		outDir := filepath.Join(tmp, "out")

		writeRegFile(t, filepath.Join(srcDir, "pkg", "__init__.py"), "TOP = 1\n")
		writeRegFile(t, filepath.Join(srcDir, "pkg", "sub", "__init__.py"), "MID = 2\n")
		writeRegFile(t, filepath.Join(srcDir, "pkg", "sub", "mod.py"), `def greet(name="world", prefix="hi"):
    return f"{prefix}:{name}"

class Base:
    def __init__(self, val):
        self.val = val
    def calc(self, x):
        return self.val + x
`)
		writeRegFile(t, filepath.Join(srcDir, "main.py"), `import pkg.sub.mod
from pkg import sub

class Derived(pkg.sub.mod.Base):
    def calc(self, x):
        return super().calc(x) * 2

d = Derived(10)
print(pkg.TOP, sub.MID, pkg.sub.mod.greet(prefix="yo", name="py"), d.calc(5))
`)

		mustRunOK(t, tmp, bin, "project", "-in", srcDir, "-out", outDir, "-seed", "reg-py-dotted")
		origRes := mustRunOK(t, srcDir, "python3", "main.py")
		obfRes := mustRunOK(t, outDir, "python3", "main.py")

		if obfRes.stdout != origRes.stdout {
			t.Fatalf("Python dotted import mismatch:\norig: %q\nobf:  %q", origRes.stdout, obfRes.stdout)
		}
	})

	t.Run("subdirectory_entrypoint_package_resolution", func(t *testing.T) {
		tmp := t.TempDir()
		srcDir := filepath.Join(tmp, "src")
		outDir := filepath.Join(tmp, "out")

		writeRegFile(t, filepath.Join(srcDir, "py", "pkg", "__init__.py"), "from .a import fa\n")
		writeRegFile(t, filepath.Join(srcDir, "py", "pkg", "a.py"), "def fa(n):\n    return n + 10\n")
		writeRegFile(t, filepath.Join(srcDir, "py", "run.py"), "from pkg import fa\nprint(f'PY:{fa(1)}')\n")

		mustRunOK(t, tmp, bin, "project", "-in", srcDir, "-out", outDir, "-seed", "reg-py-subdir")
		origRes := mustRunOK(t, srcDir, "python3", filepath.Join("py", "run.py"))
		obfRes := mustRunOK(t, outDir, "python3", filepath.Join("py", "run.py"))

		if obfRes.stdout != origRes.stdout {
			t.Fatalf("Python subdir package mismatch:\norig: %q\nobf:  %q", origRes.stdout, obfRes.stdout)
		}
	})
}

// Regression: JavaScript ESM importing CommonJS default export (`import cm from './cjs.cjs'`)
// and dynamic `await import(...)` / `createRequire` namespace property resolution.
func TestRegressionJSModuleInterop(t *testing.T) {
	bin := ensureCLIBinary(t)

	t.Run("esm_default_import_from_cjs", func(t *testing.T) {
		tmp := t.TempDir()
		srcDir := filepath.Join(tmp, "src")
		outDir := filepath.Join(tmp, "out")

		writeRegFile(t, filepath.Join(srcDir, "cjs_mod.cjs"), `module.exports = { tag: "CJS", val: 33 };`+"\n")
		writeRegFile(t, filepath.Join(srcDir, "app.mjs"), `import cm from './cjs_mod.cjs';
console.log(cm.tag, cm.val);
`)

		mustRunOK(t, tmp, bin, "project", "-in", srcDir, "-out", outDir, "-seed", "reg-js-esm-cjs")
		origRes := mustRunOK(t, srcDir, "node", "app.mjs")
		obfRes := mustRunOK(t, outDir, "node", "app.mjs")

		if obfRes.stdout != origRes.stdout {
			t.Fatalf("JS ESM->CJS mismatch:\norig: %q\nobf:  %q", origRes.stdout, obfRes.stdout)
		}
	})

	t.Run("dynamic_import_and_createRequire", func(t *testing.T) {
		tmp := t.TempDir()
		srcDir := filepath.Join(tmp, "src")
		outDir := filepath.Join(tmp, "out")

		writeRegFile(t, filepath.Join(srcDir, "esm_mod.mjs"), `export function doubleIt(x) { return x * 2; }`+"\n")
		writeRegFile(t, filepath.Join(srcDir, "cjs_mod.cjs"), `module.exports = { tag: "CJS", val: 33 };`+"\n")
		writeRegFile(t, filepath.Join(srcDir, "main.mjs"), `import { createRequire } from 'node:module';
const req = createRequire(import.meta.url);
const cm = req('./cjs_mod.cjs');
const esm = await import('./esm_mod.mjs');
console.log(cm.tag, cm.val, esm.doubleIt(7));
`)

		mustRunOK(t, tmp, bin, "project", "-in", srcDir, "-out", outDir, "-seed", "reg-js-dyn")
		origRes := mustRunOK(t, srcDir, "node", "main.mjs")
		obfRes := mustRunOK(t, outDir, "node", "main.mjs")

		if obfRes.stdout != origRes.stdout {
			t.Fatalf("JS dynamic import / createRequire mismatch:\norig: %q\nobf:  %q", origRes.stdout, obfRes.stdout)
		}
	})
}

