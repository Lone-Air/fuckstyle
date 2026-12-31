package clang_test

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"fuckstyle/internal/lang/clang"
	"fuckstyle/internal/license"
	"fuckstyle/internal/obf"
)

func compileAndRunC(t *testing.T, workDir string, cFiles []string, includeDirs []string, args ...string) (stdout, stderr string, exitCode int) {
	t.Helper()
	binPath := filepath.Join(t.TempDir(), "app")
	gccArgs := []string{"-std=c11", "-Wall", "-Wextra"}
	for _, inc := range includeDirs {
		gccArgs = append(gccArgs, "-I"+inc)
	}
	gccArgs = append(gccArgs, "-o", binPath)
	for _, f := range cFiles {
		gccArgs = append(gccArgs, filepath.Join(workDir, f))
	}

	compileCmd := exec.Command("gcc", gccArgs...)
	var compOut bytes.Buffer
	compileCmd.Stdout = &compOut
	compileCmd.Stderr = &compOut
	if err := compileCmd.Run(); err != nil {
		var filesDump strings.Builder
		for _, f := range cFiles {
			b, _ := os.ReadFile(filepath.Join(workDir, f))
			filesDump.WriteString("--- " + f + " ---\n" + string(b) + "\n")
		}
		t.Fatalf("gcc compile failed (%v):\n%s\nfiles:\n%s", err, compOut.String(), filesDump.String())
	}

	runCmd := exec.Command(binPath, args...)
	var outBuf, errBuf bytes.Buffer
	runCmd.Stdout = &outBuf
	runCmd.Stderr = &errBuf
	err := runCmd.Run()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			t.Fatalf("run binary failed: %v", err)
		}
	}
	return outBuf.String(), errBuf.String(), code
}

func assertPreprocessorNewlines(t *testing.T, src string) {
	t.Helper()
	lines := strings.Split(src, "\n")
	for idx, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.Contains(trimmed, "#") && !strings.HasPrefix(trimmed, "#") && !strings.HasPrefix(trimmed, "//") {
			// Ensure '#' is not glued after ';' on the same line (outside string literals)
			if strings.Contains(trimmed, ";#") {
				t.Fatalf("line %d has preprocessor directive glued to semicolon: %q", idx+1, line)
			}
		}
	}
}

func TestSingleFileC11EdgeCases(t *testing.T) {
	src := `/* secret_comment_marker_alpha */
#include <stdio.h>
#include <stdlib.h>
#include <stdint.h>
#include <stdbool.h>
#include <string.h>
#include <time.h>

// another_secret_comment_beta
#define MULTI_ADD(a, b) \
    ((a) + (b))
#define STR_IT(x) #x
#define PASTE(a, b) a##b
#define MAGIC_NUM 42

typedef enum ColorKind {
    COLOR_RED = 1,
    COLOR_GREEN = 2,
    COLOR_BLUE = 4
} ColorKind;

typedef struct ConfigBox {
    int width;
    int height;
    unsigned flags : 3;
    ColorKind color;
} ConfigBox;

static int s_call_count = 0;

static int fib_calc(int n) {
    s_call_count++;
    if (n <= 1) return n;
    return fib_calc(n - 1) + fib_calc(n - 2);
}

static uint64_t shift_test(void) {
    uint64_t v = 1ULL << 40;
    return v + 0xffULL;
}

int main(int argc, char **argv) {
    (void)argc;
    (void)argv;
    ConfigBox box = { .width = 12, .height = 7, .flags = 5, .color = COLOR_GREEN };
    int sum = 0;
    for (int i = 0; i < 4; i++) {
        sum += i;
    }
    for (int i = 10; i < 12; i++) {
        sum += i;
    }

    int neg = -1;
    if (neg >= 0) {
        fprintf(stderr, "unexpected_unsigned_wrap\n");
        return 9;
    }

    struct tm tm_val;
    memset(&tm_val, 0, sizeof(tm_val));
    tm_val.tm_year = 126;
    tm_val.tm_mon = 5;
    tm_val.tm_mday = 15;

    int PASTE(loc, val) = 77;
    if (locval == 77) {
        goto done_lbl;
    }
    return 2;

done_lbl:
    printf("secret_banner: %s #not_pp //not_comment\n", STR_IT(hello_macro));
    printf("box=%d,%d,%u,%d sum=%d fib=%d calls=%d shift=%llu tm=%d-%d-%d magic=%d\n",
        box.width, box.height, box.flags, (int)box.color,
        sum, fib_calc(6), s_call_count, (unsigned long long)shift_test(),
        tm_val.tm_year, tm_val.tm_mon, tm_val.tm_mday,
        MULTI_ADD(MAGIC_NUM, 8));
    fprintf(stderr, "stderr_probe_ok\n");
    return 3;
}
`

	origDir := t.TempDir()
	obfDir := t.TempDir()
	origFile := filepath.Join(origDir, "edge.c")
	obfFile := filepath.Join(obfDir, "edge.c")
	if err := os.WriteFile(origFile, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	eng := obf.NewEngine()
	eng.Register(clang.New())
	opts := obf.DefaultFileOptions(origFile, obfFile)
	opts.Seed = "c-edge-seed-001"
	if err := eng.TransformFile(opts); err != nil {
		t.Fatalf("TransformFile failed: %v", err)
	}

	obfBytes, err := os.ReadFile(obfFile)
	if err != nil {
		t.Fatal(err)
	}
	obfStr := string(obfBytes)

	if !strings.HasPrefix(obfStr, license.HeaderForLanguage("c")) {
		t.Fatalf("missing license header:\n%s", obfStr)
	}
	if strings.Contains(obfStr, "secret_comment_marker_alpha") || strings.Contains(obfStr, "another_secret_comment_beta") {
		t.Fatalf("plain comments leaked into output")
	}
	if strings.Contains(obfStr, "secret_banner") || strings.Contains(obfStr, "stderr_probe_ok") {
		t.Fatalf("plaintext string literal leaked into output")
	}
	if !strings.Contains(obfStr, "#include <stdio.h>") {
		t.Fatalf("#include <stdio.h> corrupted:\n%s", obfStr)
	}
	assertPreprocessorNewlines(t, obfStr)

	origOut, origErr, origCode := compileAndRunC(t, origDir, []string{"edge.c"}, nil)
	obfOut, obfErr, obfCode := compileAndRunC(t, obfDir, []string{"edge.c"}, nil)

	if origOut != obfOut || origErr != obfErr || origCode != obfCode {
		t.Fatalf("semantic mismatch!\norig: code=%d out=%q err=%q\nobf:  code=%d out=%q err=%q\nobf source:\n%s",
			origCode, origOut, origErr, obfCode, obfOut, obfErr, obfStr)
	}
	if origCode != 3 {
		t.Fatalf("expected exit code 3, got %d", origCode)
	}
}

func TestMultiFileCProjectAndAdd(t *testing.T) {
	projSrc := t.TempDir()
	projObf := t.TempDir()

	writeProj := func(dir, rel, content string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeProj(projSrc, "include/geom.h", `#ifndef GEOM_H
#define GEOM_H

#define SCALE_FACTOR 3

typedef struct Vec2 {
    int x;
    int y;
} Vec2;

extern int g_total_ops;
Vec2 vec_add(Vec2 a, Vec2 b);
int vec_dot(Vec2 a, Vec2 b);

#endif
`)

	writeProj(projSrc, "src/geom.c", `#include "geom.h"

int g_total_ops = 0;

static int internal_clamp(int v) {
    return v * SCALE_FACTOR;
}

Vec2 vec_add(Vec2 a, Vec2 b) {
    g_total_ops++;
    Vec2 r = { .x = internal_clamp(a.x + b.x), .y = internal_clamp(a.y + b.y) };
    return r;
}

int vec_dot(Vec2 a, Vec2 b) {
    g_total_ops++;
    return a.x * b.x + a.y * b.y;
}
`)

	writeProj(projSrc, "src/main.c", `#include <stdio.h>
#include "geom.h"

/* Same static name as in geom.c! */
static int internal_clamp(int v) {
    return v + 100;
}

int main(void) {
    Vec2 a = { .x = 2, .y = 5 };
    Vec2 b = { .x = 4, .y = 1 };
    Vec2 c = vec_add(a, b);
    int d = vec_dot(a, b);
    printf("c=(%d,%d) d=%d ops=%d local=%d\n", c.x, c.y, d, g_total_ops, internal_clamp(7));
    return 0;
}
`)

	eng := obf.NewEngine()
	eng.Register(clang.New())
	pOpts := obf.DefaultProjectOptions(projSrc, projObf)
	pOpts.Seed = "c-proj-seed-42"

	manifest, err := eng.TransformProject(pOpts)
	if err != nil {
		t.Fatalf("TransformProject failed: %v", err)
	}

	// Verify static symbols did NOT leak into GlobalSymbols
	if _, leaked := manifest.GlobalSymbols["c:internal_clamp"]; leaked {
		t.Fatalf("static symbol internal_clamp leaked into GlobalSymbols: %v", manifest.GlobalSymbols)
	}
	// Verify include guard GEOM_H was preserved
	obfHdr, err := os.ReadFile(filepath.Join(projObf, "include/geom.h"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(obfHdr), "#ifndef GEOM_H") || !strings.Contains(string(obfHdr), "#define GEOM_H") {
		t.Fatalf("include guard GEOM_H was altered:\n%s", string(obfHdr))
	}

	origOut, origErr, origCode := compileAndRunC(t, projSrc, []string{"src/geom.c", "src/main.c"}, []string{filepath.Join(projSrc, "include")})
	obfOut, obfErr, obfCode := compileAndRunC(t, projObf, []string{"src/geom.c", "src/main.c"}, []string{filepath.Join(projObf, "include")})
	if origOut != obfOut || origErr != obfErr || origCode != obfCode {
		t.Fatalf("project mismatch: orig=(%q,%q,%d) obf=(%q,%q,%d)", origOut, origErr, origCode, obfOut, obfErr, obfCode)
	}

	// Now test dynamic `add`:
	// 1. Add src/extra.c using an `extern` prototype (NOT including geom.h) for vec_dot and g_total_ops!
	// 2. Update src/main.c (or add src/runner.c) calling the new extra function!
	extraDir := t.TempDir()
	extraC := filepath.Join(extraDir, "extra.c")
	extraSrc := `extern int g_total_ops;
int vec_dot_raw_unused_proto;
typedef struct Vec2 Vec2;
int extra_calc(int x, int y) {
    g_total_ops += 2;
    return x * 10 + y;
}
`
	if err := os.WriteFile(extraC, []byte(extraSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	writeProj(projSrc, "src/extra.c", extraSrc)

	runnerC := filepath.Join(extraDir, "main.c")
	runnerSrc := `#include <stdio.h>
#include "geom.h"
extern int extra_calc(int x, int y);
int main(void) {
    Vec2 a = { .x = 3, .y = 4 };
    Vec2 b = { .x = 5, .y = 6 };
    Vec2 c = vec_add(a, b);
    int e = extra_calc(vec_dot(a, b), c.x);
    printf("after_add: e=%d ops=%d\n", e, g_total_ops);
    return 0;
}
`
	if err := os.WriteFile(runnerC, []byte(runnerSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	writeProj(projSrc, "src/main.c", runnerSrc)

	addExtra := obf.DefaultAddOptions(projObf, extraC)
	addExtra.RelPath = "src/extra.c"
	if _, err := eng.AddToProject(addExtra); err != nil {
		t.Fatalf("AddToProject extra.c failed: %v", err)
	}

	addMain := obf.DefaultAddOptions(projObf, runnerC)
	addMain.RelPath = "src/main.c"
	if _, err := eng.AddToProject(addMain); err != nil {
		t.Fatalf("AddToProject main.c failed: %v", err)
	}

	origOut2, origErr2, origCode2 := compileAndRunC(t, projSrc, []string{"src/geom.c", "src/extra.c", "src/main.c"}, []string{filepath.Join(projSrc, "include")})
	obfOut2, obfErr2, obfCode2 := compileAndRunC(t, projObf, []string{"src/geom.c", "src/extra.c", "src/main.c"}, []string{filepath.Join(projObf, "include")})
	if origOut2 != obfOut2 || origErr2 != obfErr2 || origCode2 != obfCode2 {
		t.Fatalf("after-add mismatch: orig=(%q,%q,%d) obf=(%q,%q,%d)", origOut2, origErr2, origCode2, obfOut2, obfErr2, obfCode2)
	}
}

func TestC11AdditionalCornerCases(t *testing.T) {
	src := `#include <stdio.h>
#include <stdlib.h>

#if 0
#error "do_not_octal_encode_error"
#line 123 "fake_file.c"
#endif

_Pragma("GCC diagnostic push")
_Pragma("GCC diagnostic ignored \"-Wunused-parameter\"")

typedef struct Node {
    int val;
    struct Node *next;
} Node;

typedef int (*BinOp)(int, int);

static int apply_op(int a, int b, BinOp op) {
    return op(a, b);
}

static int mul_op(int a, int b) {
    return a * b;
}

int main(void) {
    Node n2 = { .val = 20, .next = NULL };
    Node n1 = { .val = 10, .next = &n2 };
    int acc = 0;
    for (Node *cur = &n1; cur != NULL; cur = cur->next) {
        switch (cur->val) {
        case 10:
            acc += apply_op(cur->val, 3, mul_op);
            break;
        default:
            acc += cur->val;
            break;
        }
    }
    const char *adj = "partA" "partB";
    printf("acc=%d adj=%s\n", acc, adj);
    return 0;
}

_Pragma("GCC diagnostic pop")
`
	origDir := t.TempDir()
	obfDir := t.TempDir()
	origFile := filepath.Join(origDir, "corner.c")
	obfFile := filepath.Join(obfDir, "corner.c")
	if err := os.WriteFile(origFile, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	eng := obf.NewEngine()
	eng.Register(clang.New())
	opts := obf.DefaultFileOptions(origFile, obfFile)
	opts.Seed = "c-corner-seed"
	if err := eng.TransformFile(opts); err != nil {
		t.Fatalf("TransformFile failed: %v", err)
	}

	obfBytes, err := os.ReadFile(obfFile)
	if err != nil {
		t.Fatal(err)
	}
	obfStr := string(obfBytes)

	if !strings.Contains(obfStr, `#error "do_not_octal_encode_error"`) {
		t.Fatalf("#error string literal was altered:\n%s", obfStr)
	}
	if !strings.Contains(obfStr, `#line 123 "fake_file.c"`) {
		t.Fatalf("#line directive was altered:\n%s", obfStr)
	}
	if !strings.Contains(obfStr, `_Pragma("GCC diagnostic push")`) {
		t.Fatalf("_Pragma string was altered:\n%s", obfStr)
	}
	assertPreprocessorNewlines(t, obfStr)

	origOut, origErr, origCode := compileAndRunC(t, origDir, []string{"corner.c"}, nil)
	obfOut, obfErr, obfCode := compileAndRunC(t, obfDir, []string{"corner.c"}, nil)
	if origOut != obfOut || origErr != obfErr || origCode != obfCode {
		t.Fatalf("corner mismatch: orig=(%q,%q,%d) obf=(%q,%q,%d)", origOut, origErr, origCode, obfOut, obfErr, obfCode)
	}
}

func TestRegressionTypedefParamCompoundLiteralAndOffsetof(t *testing.T) {
	src := `#include <stdio.h>
#include <stddef.h>
#include <stdint.h>

typedef struct AccountEntry {
    int account_id;
    uint64_t balance_units;
} AccountEntry;

typedef struct Point {
    int x;
    int y;
} Point;

static void apply_bonus(AccountEntry *entry_ptr, const AccountEntry *src_ptr, uint64_t delta_val) {
    entry_ptr->balance_units += src_ptr->balance_units + delta_val;
}

int x = 100;

int main(void) {
    int y = 5;
    AccountEntry a = { .account_id = 1, .balance_units = 50ULL };
    AccountEntry b = { .account_id = 2, .balance_units = 20ULL };
    apply_bonus(&a, &b, 5ULL);
    Point p = { .x = 7, .y = 9 };
    Point q = (Point){ .y = y, .x = x };
    printf("acct=%llu pts=%d,%d;%d,%d off=%zu\n",
        (unsigned long long)a.balance_units, p.x, p.y, q.x, q.y, offsetof(Point, y));
    return 0;
}
`
	origDir := t.TempDir()
	obfDir1 := t.TempDir()
	obfDir2 := t.TempDir()
	origFile := filepath.Join(origDir, "reg.c")
	obfFile1 := filepath.Join(obfDir1, "reg.c")
	obfFile2 := filepath.Join(obfDir2, "reg.c")
	if err := os.WriteFile(origFile, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	eng := obf.NewEngine()
	eng.Register(clang.New())
	opts1 := obf.DefaultFileOptions(origFile, obfFile1)
	opts1.Seed = "reg-c-det"
	if err := eng.TransformFile(opts1); err != nil {
		t.Fatalf("TransformFile 1 failed: %v", err)
	}
	opts2 := obf.DefaultFileOptions(origFile, obfFile2)
	opts2.Seed = "reg-c-det"
	if err := eng.TransformFile(opts2); err != nil {
		t.Fatalf("TransformFile 2 failed: %v", err)
	}
	b1, _ := os.ReadFile(obfFile1)
	b2, _ := os.ReadFile(obfFile2)
	if !bytes.Equal(b1, b2) {
		t.Fatalf("C transform not deterministic for same seed")
	}
	if strings.Contains(string(b1), "entry_ptr") || strings.Contains(string(b1), "src_ptr") {
		t.Fatalf("typedef pointer parameter name was not obfuscated:\n%s", string(b1))
	}

	origOut, origErr, origCode := compileAndRunC(t, origDir, []string{"reg.c"}, nil)
	obfOut, obfErr, obfCode := compileAndRunC(t, obfDir1, []string{"reg.c"}, nil)
	if origOut != obfOut || origErr != obfErr || origCode != obfCode {
		t.Fatalf("regression mismatch: orig=(%q,%q,%d) obf=(%q,%q,%d)", origOut, origErr, origCode, obfOut, obfErr, obfCode)
	}
}

func TestCMultiStandardsAndAggressiveMacros(t *testing.T) {
	c89Src := `/* c89 comment */
#include <stdio.h>

typedef struct Pair {
    int left;
    int right;
} Pair;

static int sum_pair(Pair p) {
    int total;
    int i;
    total = p.left + p.right;
    for (i = 0; i < 4; i++) {
        total += i;
    }
    return total;
}

int main(void) {
    Pair p;
    p.left = 10;
    p.right = 20;
    printf("c89=%d\n", sum_pair(p));
    return 0;
}
`
	c99Src := `#include <stdio.h>
#include <stdbool.h>

static inline int calc_sum(int limit) {
    int acc = 0;
    for (int i = 1; i <= limit; i++) {
        acc += i;
    }
    return acc;
}

int main(void) {
    bool ok = calc_sum(5) == 15;
    printf("c99=%d\n", ok ? 15 : 0);
    return 0;
}
`
	c23Src := `#include <stdio.h>

constexpr int BASE_VAL = 0b1010;

static int check_ptr(const int *ptr) {
    if (ptr == nullptr) {
        return BASE_VAL + 1'000;
    }
    return *ptr;
}

int main(void) {
    bool flag = true;
    int val = check_ptr(nullptr);
    printf("c23=%d:%d\n", flag ? 1 : 0, val);
    return 0;
}
`

	cases := []struct {
		std      string
		gccStd   string
		src      string
		wantOut  string
		blockHdr bool
	}{
		{"c89", "-std=c89", c89Src, "c89=36\n", true},
		{"c90", "-std=c90", c89Src, "c89=36\n", true},
		{"c99", "-std=c99", c99Src, "c99=15\n", false},
		{"c11", "-std=c11", c99Src, "c99=15\n", false},
		{"c17", "-std=c17", c99Src, "c99=15\n", false},
		{"c23", "-std=c23", c23Src, "c23=1:1010\n", false},
	}

	eng := obf.NewEngine()
	eng.Register(clang.New())

	for _, tc := range cases {
		t.Run(tc.std, func(t *testing.T) {
			tmp := t.TempDir()
			inPath := filepath.Join(tmp, "in.c")
			outPath := filepath.Join(tmp, "out.c")
			if err := os.WriteFile(inPath, []byte(tc.src), 0o644); err != nil {
				t.Fatal(err)
			}
			opts := obf.DefaultFileOptions(inPath, outPath)
			opts.Standard = tc.std
			opts.Seed = "cstd-" + tc.std
			if err := eng.TransformFile(opts); err != nil {
				t.Fatalf("TransformFile(%s): %v", tc.std, err)
			}
			obfBytes, err := os.ReadFile(outPath)
			if err != nil {
				t.Fatal(err)
			}
			obfStr := string(obfBytes)
			if tc.blockHdr && !strings.HasPrefix(obfStr, "/* ") {
				t.Fatalf("%s expected /* ... */ license header, got:\n%s", tc.std, obfStr)
			}
			// Verify aggressive #define keyword obfuscation happened
			if !strings.Contains(obfStr, "#define ") {
				t.Fatalf("%s expected aggressive #define keyword aliases:\n%s", tc.std, obfStr)
			}
			// Verify code line (last non-empty line) has no plain `return` or `if` or `{`
			lines := strings.Split(strings.TrimSpace(obfStr), "\n")
			codeLine := lines[len(lines)-1]
			if strings.Contains(codeLine, "return") || strings.Contains(codeLine, "{") || strings.Contains(codeLine, "}") {
				t.Fatalf("%s code body still contains raw keywords/braces:\n%s", tc.std, codeLine)
			}

			// Compile with strict -pedantic using the target standard
			binPath := filepath.Join(tmp, "app_"+tc.std)
			cmd := exec.Command("gcc", tc.gccStd, "-pedantic", "-Wall", "-Wextra", "-o", binPath, outPath)
			if compOut, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("gcc %s -pedantic failed: %v\n%s\ncode:\n%s", tc.gccStd, err, string(compOut), obfStr)
			}
			runOut, err := exec.Command(binPath).CombinedOutput()
			if err != nil {
				t.Fatalf("run %s failed: %v\n%s", tc.std, err, string(runOut))
			}
			if string(runOut) != tc.wantOut {
				t.Fatalf("%s output = %q, want %q", tc.std, string(runOut), tc.wantOut)
			}
		})
	}
}



