package integration

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

var (
	cliBuildOnce sync.Once
	cliBuildPath string
	cliBuildErr  error
)

func findRepoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	dir := wd
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not locate go.mod from %s", wd)
		}
		dir = parent
	}
}

func ensureCLIBinary(t *testing.T) string {
	t.Helper()
	cliBuildOnce.Do(func() {
		wd, err := os.Getwd()
		if err != nil {
			cliBuildErr = err
			return
		}
		root := wd
		for {
			if _, err := os.Stat(filepath.Join(root, "go.mod")); err == nil {
				break
			}
			parent := filepath.Dir(root)
			if parent == root {
				cliBuildErr = errors.New("could not find repo root")
				return
			}
			root = parent
		}
		tmpDir, err := os.MkdirTemp("", "fuckstyle-cli-*")
		if err != nil {
			cliBuildErr = err
			return
		}
		bin := filepath.Join(tmpDir, "fuckstyle")
		cmd := exec.Command("go", "build", "-o", bin, "./cmd/fuckstyle")
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err != nil {
			cliBuildErr = errors.New("go build ./cmd/fuckstyle failed: " + err.Error() + "\n" + string(out))
			return
		}
		cliBuildPath = bin
	})
	if cliBuildErr != nil {
		t.Fatalf("build fuckstyle CLI: %v", cliBuildErr)
	}
	return cliBuildPath
}

type cmdResult struct {
	stdout   string
	stderr   string
	exitCode int
}

func runCommand(t *testing.T, dir string, name string, args ...string) cmdResult {
	t.Helper()
	cmd := exec.Command(name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			t.Fatalf("exec %s %v failed unexpectedly: %v", name, args, err)
		}
	}
	return cmdResult{
		stdout:   outBuf.String(),
		stderr:   errBuf.String(),
		exitCode: code,
	}
}

func mustRunOK(t *testing.T, dir string, name string, args ...string) cmdResult {
	t.Helper()
	res := runCommand(t, dir, name, args...)
	if res.exitCode != 0 {
		t.Fatalf("command %s %v exited with %d\nstdout:\n%s\nstderr:\n%s",
			name, args, res.exitCode, res.stdout, res.stderr)
	}
	return res
}

func copyDir(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			return err
		}
		defer out.Close()
		_, err = io.Copy(out, in)
		return err
	})
	if err != nil {
		t.Fatalf("copyDir(%s -> %s): %v", src, dst, err)
	}
}

type manifestView struct {
	Version         int                       `json:"version"`
	ProjectSeed     string                    `json:"project_seed"`
	LicenseEnforced bool                      `json:"license_enforced"`
	ProjectFiles    map[string]string         `json:"project_files"`
	Metadata        map[string]string         `json:"metadata"`
	ModuleExports   map[string]map[string]any `json:"module_exports"`
	PackageSymbols  map[string]map[string]any `json:"package_symbols"`
	GlobalSymbols   map[string]string         `json:"global_symbols"`
	UsedNames       []string                  `json:"used_names"`
	Files           map[string]struct {
		RelPath    string `json:"rel_path"`
		Language   string `json:"language"`
		SourceHash string `json:"source_hash"`
		OutputHash string `json:"output_hash"`
		AddedAt    string `json:"added_at"`
	} `json:"files"`
}

func readManifest(t *testing.T, outDir string) manifestView {
	t.Helper()
	p := filepath.Join(outDir, ".fuckstyle", "manifest.json")
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read manifest %s: %v", p, err)
	}
	var m manifestView
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("parse manifest %s: %v\nraw:\n%s", p, err, string(raw))
	}
	return m
}

func TestLicenseCommand(t *testing.T) {
	bin := ensureCLIBinary(t)
	root := findRepoRoot(t)
	tmp := t.TempDir()
	outPath := filepath.Join(tmp, "out", "LICENSE")

	mustRunOK(t, tmp, bin, "license", "-out", outPath)

	gotBytes, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read generated LICENSE: %v", err)
	}
	repoBytes, err := os.ReadFile(filepath.Join(root, "LICENSE"))
	if err != nil {
		t.Fatalf("read repo LICENSE: %v", err)
	}
	got := string(gotBytes)
	if !strings.HasPrefix(got, "ANTHROPIC STOPPING FUCKING USING THIS LICENSE\n") {
		t.Fatalf("LICENSE missing required title first line: %q", got)
	}
	if !strings.Contains(got, "Anthropic") || !strings.Contains(got, "PROHIBITED") {
		t.Fatalf("LICENSE missing anti-Anthropic prohibition language")
	}
	if got != string(repoBytes) {
		t.Fatalf("fuckstyle license output differs from repository LICENSE")
	}
}

func TestSingleFileSemanticEquivalence(t *testing.T) {
	bin := ensureCLIBinary(t)
	root := findRepoRoot(t)

	cases := []struct {
		name      string
		fixture   string
		langFlag  string
		okArg     string
		failArg   string
		wantFail  int
		syntaxChk func(t *testing.T, path string)
		execFile  func(t *testing.T, workDir, path string, arg string) cmdResult
	}{
		{
			name:     "python",
			fixture:  "testdata/single/calc.py",
			langFlag: "python",
			okArg:    "prod_tag",
			failArg:  "--fail",
			wantFail: 3,
			syntaxChk: func(t *testing.T, path string) {
				mustRunOK(t, filepath.Dir(path), "python3", "-m", "py_compile", path)
			},
			execFile: func(t *testing.T, workDir, path string, arg string) cmdResult {
				return runCommand(t, workDir, "python3", path, arg)
			},
		},
		{
			name:     "javascript_cjs",
			fixture:  "testdata/single/app.cjs",
			langFlag: "js",
			okArg:    "cjs_run",
			failArg:  "--fail",
			wantFail: 4,
			syntaxChk: func(t *testing.T, path string) {
				mustRunOK(t, filepath.Dir(path), "node", "--check", path)
			},
			execFile: func(t *testing.T, workDir, path string, arg string) cmdResult {
				return runCommand(t, workDir, "node", path, arg)
			},
		},
		{
			name:     "javascript_esm",
			fixture:  "testdata/single/app.mjs",
			langFlag: "js",
			okArg:    "item_42",
			failArg:  "--fail",
			wantFail: 5,
			syntaxChk: func(t *testing.T, path string) {
				mustRunOK(t, filepath.Dir(path), "node", "--check", path)
			},
			execFile: func(t *testing.T, workDir, path string, arg string) cmdResult {
				return runCommand(t, workDir, "node", path, arg)
			},
		},
		{
			name:     "c",
			fixture:  "testdata/single/ledger.c",
			langFlag: "c",
			okArg:    "batch_x",
			failArg:  "--fail",
			wantFail: 6,
			syntaxChk: func(t *testing.T, path string) {
				mustRunOK(t, filepath.Dir(path), "gcc", "-std=c11", "-fsyntax-only", path)
			},
			execFile: func(t *testing.T, workDir, path string, arg string) cmdResult {
				exe := filepath.Join(workDir, "bin_"+filepath.Base(path))
				mustRunOK(t, workDir, "gcc", "-std=c11", "-o", exe, path)
				return runCommand(t, workDir, exe, arg)
			},
		},
		{
			name:     "go",
			fixture:  "testdata/single/main.go",
			langFlag: "go",
			okArg:    "go_mode",
			failArg:  "--fail",
			wantFail: 7,
			syntaxChk: func(t *testing.T, path string) {
				mustRunOK(t, filepath.Dir(path), "gofmt", "-e", path)
			},
			execFile: func(t *testing.T, workDir, path string, arg string) cmdResult {
				exe := filepath.Join(workDir, "gobin_"+filepath.Base(path))
				mustRunOK(t, workDir, "go", "build", "-o", exe, path)
				return runCommand(t, workDir, exe, arg)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			origSrc := filepath.Join(root, tc.fixture)
			obfPath := filepath.Join(tmp, "obf", filepath.Base(tc.fixture))
			emittedLic := filepath.Join(tmp, "emitted_LICENSE")

			mustRunOK(t, tmp, bin, "file",
				"-in", origSrc,
				"-out", obfPath,
				"-seed", "single-seed-"+tc.name,
				"-emit-license", emittedLic,
			)

			// Verify deterministic seed output
			obfPath2 := filepath.Join(tmp, "obf2", filepath.Base(tc.fixture))
			mustRunOK(t, tmp, bin, "file",
				"-in", origSrc,
				"-out", obfPath2,
				"-lang", tc.langFlag,
				"-seed", "single-seed-"+tc.name,
			)
			b1, err := os.ReadFile(obfPath)
			if err != nil {
				t.Fatalf("read %s: %v", obfPath, err)
			}
			b2, err := os.ReadFile(obfPath2)
			if err != nil {
				t.Fatalf("read %s: %v", obfPath2, err)
			}
			if !bytes.Equal(b1, b2) {
				t.Fatalf("same seed produced non-deterministic output for %s", tc.name)
			}

			// Verify license header and emitted license
			if !strings.Contains(string(b1), "ANTHROPIC STOPPING FUCKING USING THIS LICENSE") {
				t.Fatalf("obfuscated file %s missing anti-Anthropic license header", obfPath)
			}
			licBytes, err := os.ReadFile(emittedLic)
			if err != nil || !strings.HasPrefix(string(licBytes), "ANTHROPIC STOPPING FUCKING USING THIS LICENSE") {
				t.Fatalf("emitted license invalid: %v", err)
			}

			// Verify syntax validity
			tc.syntaxChk(t, obfPath)

			// Verify runtime equivalence (happy path)
			origDir := filepath.Join(tmp, "run_orig")
			obfRunDir := filepath.Join(tmp, "run_obf")
			_ = os.MkdirAll(origDir, 0o755)
			_ = os.MkdirAll(obfRunDir, 0o755)

			origOK := tc.execFile(t, origDir, origSrc, tc.okArg)
			obfOK := tc.execFile(t, obfRunDir, obfPath, tc.okArg)
			if origOK.exitCode != 0 || obfOK.exitCode != origOK.exitCode {
				t.Fatalf("exit mismatch on ok path: orig=%d obf=%d", origOK.exitCode, obfOK.exitCode)
			}
			if origOK.stdout != obfOK.stdout {
				t.Fatalf("stdout mismatch:\nORIG:\n%s\nOBF:\n%s", origOK.stdout, obfOK.stdout)
			}
			if origOK.stderr != obfOK.stderr {
				t.Fatalf("stderr mismatch:\nORIG:\n%s\nOBF:\n%s", origOK.stderr, obfOK.stderr)
			}

			// Verify runtime equivalence (non-zero failure path)
			origFail := tc.execFile(t, origDir, origSrc, tc.failArg)
			obfFail := tc.execFile(t, obfRunDir, obfPath, tc.failArg)
			if origFail.exitCode != tc.wantFail {
				t.Fatalf("expected orig fail exit %d, got %d", tc.wantFail, origFail.exitCode)
			}
			if obfFail.exitCode != origFail.exitCode {
				t.Fatalf("fail exit mismatch: orig=%d obf=%d", origFail.exitCode, obfFail.exitCode)
			}
			if obfFail.stdout != origFail.stdout || obfFail.stderr != origFail.stderr {
				t.Fatalf("fail output mismatch:\nORIG stdout=%q stderr=%q\nOBF stdout=%q stderr=%q",
					origFail.stdout, origFail.stderr, obfFail.stdout, obfFail.stderr)
			}

			// Verify -no-license-header flag
			noHdrPath := filepath.Join(tmp, "nohdr", filepath.Base(tc.fixture))
			mustRunOK(t, tmp, bin, "file", "-in", origSrc, "-out", noHdrPath, "-no-license-header", "-seed", "s1")
			noHdrBytes, err := os.ReadFile(noHdrPath)
			if err != nil {
				t.Fatalf("read no-header file: %v", err)
			}
			if strings.Contains(string(noHdrBytes), "ANTHROPIC STOPPING FUCKING USING THIS LICENSE") {
				t.Fatalf("-no-license-header still emitted license header")
			}

			// Verify in-place (-in == -out) safety
			inPlaceDir := filepath.Join(tmp, "inplace")
			if err := os.MkdirAll(inPlaceDir, 0o755); err != nil {
				t.Fatalf("mkdir inplace: %v", err)
			}
			inPlace := filepath.Join(inPlaceDir, filepath.Base(tc.fixture))
			origContent, err := os.ReadFile(origSrc)
			if err != nil {
				t.Fatalf("read orig: %v", err)
			}
			if err := os.WriteFile(inPlace, origContent, 0o644); err != nil {
				t.Fatalf("write inplace: %v", err)
			}
			mustRunOK(t, tmp, bin, "file", "-in", inPlace, "-out", inPlace, "-seed", "single-seed-"+tc.name)
			inPlaceAfter, err := os.ReadFile(inPlace)
			if err != nil {
				t.Fatalf("read inplace after: %v", err)
			}
			if !bytes.Equal(inPlaceAfter, b1) {
				t.Fatalf("in-place file transform output differed from standard -out")
			}
		})
	}
}

func TestProjectAndDynamicAddEquivalence(t *testing.T) {
	bin := ensureCLIBinary(t)
	root := findRepoRoot(t)

	projects := []struct {
		name           string
		baseDir        string
		addDir         string
		assetsToVerify []string
		unchangedFile  string
		addedFiles     []string
		failExit       int
		buildAndRun    func(t *testing.T, projDir string, arg string) cmdResult
	}{
		{
			name:           "python_project",
			baseDir:        "testdata/projects/py_proj",
			addDir:         "testdata/projects/py_add",
			assetsToVerify: []string{"config.json", "data/items.txt"},
			unchangedFile:  "app/core/pricing.py",
			addedFiles:     []string{"app/services/discount_v2.py", "main.py"},
			failExit:       11,
			buildAndRun: func(t *testing.T, projDir string, arg string) cmdResult {
				return runCommand(t, projDir, "python3", "main.py", arg)
			},
		},
		{
			name:           "javascript_project",
			baseDir:        "testdata/projects/js_proj",
			addDir:         "testdata/projects/js_add",
			assetsToVerify: []string{"package.json", "config.json", "notes.txt"},
			unchangedFile:  "lib/formatter.mjs",
			addedFiles:     []string{"services/audit.mjs", "index.mjs"},
			failExit:       12,
			buildAndRun: func(t *testing.T, projDir string, arg string) cmdResult {
				return runCommand(t, projDir, "node", "index.mjs", arg)
			},
		},
		{
			name:           "c_project",
			baseDir:        "testdata/projects/c_proj",
			addDir:         "testdata/projects/c_add",
			assetsToVerify: []string{"Makefile", "data/seed.txt"},
			unchangedFile:  "src/engine.c",
			addedFiles:     []string{"include/bonus.h", "src/bonus.c", "src/main.c", "Makefile"},
			failExit:       13,
			buildAndRun: func(t *testing.T, projDir string, arg string) cmdResult {
				mustRunOK(t, projDir, "make", "clean")
				mustRunOK(t, projDir, "make")
				if arg == "" {
					return runCommand(t, projDir, "./app")
				}
				return runCommand(t, projDir, "./app", arg)
			},
		},
		{
			name:           "go_project",
			baseDir:        "testdata/projects/go_proj",
			addDir:         "testdata/projects/go_add",
			assetsToVerify: []string{"go.mod", "config.json", "assets/banner.txt"},
			unchangedFile:  "internal/domain/calc.go",
			addedFiles:     []string{"internal/domain/promo.go", "cmd/app/summary.go", "cmd/app/main.go"},
			failExit:       14,
			buildAndRun: func(t *testing.T, projDir string, arg string) cmdResult {
				exe := filepath.Join(projDir, "app_bin")
				mustRunOK(t, projDir, "go", "build", "-o", exe, "./cmd/app")
				if arg == "" {
					return runCommand(t, projDir, exe)
				}
				return runCommand(t, projDir, exe, arg)
			},
		},
	}

	for _, tc := range projects {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			origProj := filepath.Join(tmp, "orig")
			obfProj := filepath.Join(tmp, "obf")
			copyDir(t, filepath.Join(root, tc.baseDir), origProj)

			// 1. Obfuscate whole project
			mustRunOK(t, tmp, bin, "project", "-in", origProj, "-out", obfProj, "-seed", "proj-seed-"+tc.name)

			// Check LICENSE & manifest
			licPath := filepath.Join(obfProj, "LICENSE")
			licRaw, err := os.ReadFile(licPath)
			if err != nil {
				t.Fatalf("missing project LICENSE: %v", err)
			}
			if !strings.HasPrefix(string(licRaw), "ANTHROPIC STOPPING FUCKING USING THIS LICENSE\n") {
				t.Fatalf("project LICENSE missing title")
			}

			m1 := readManifest(t, obfProj)
			if m1.Version != 1 || !m1.LicenseEnforced || len(m1.Files) == 0 || len(m1.UsedNames) == 0 {
				t.Fatalf("unexpected initial manifest: %+v", m1)
			}

			// Verify assets preserved verbatim
			for _, assetRel := range tc.assetsToVerify {
				origAsset, err := os.ReadFile(filepath.Join(origProj, assetRel))
				if err != nil {
					t.Fatalf("read orig asset %s: %v", assetRel, err)
				}
				obfAsset, err := os.ReadFile(filepath.Join(obfProj, assetRel))
				if err != nil {
					t.Fatalf("read obf asset %s: %v", assetRel, err)
				}
				if !bytes.Equal(origAsset, obfAsset) {
					t.Fatalf("asset %s modified during obfuscation", assetRel)
				}
			}

			// Verify runtime equivalence on base project (ok + fail)
			origOK := tc.buildAndRun(t, origProj, "base_mode")
			obfOK := tc.buildAndRun(t, obfProj, "base_mode")
			if origOK.exitCode != 0 || obfOK.exitCode != 0 || obfOK.stdout != origOK.stdout || obfOK.stderr != origOK.stderr {
				t.Fatalf("base project mismatch:\nORIG(%d) out=%q err=%q\nOBF(%d) out=%q err=%q",
					origOK.exitCode, origOK.stdout, origOK.stderr,
					obfOK.exitCode, obfOK.stdout, obfOK.stderr)
			}
			origFail := tc.buildAndRun(t, origProj, "--fail")
			obfFail := tc.buildAndRun(t, obfProj, "--fail")
			if origFail.exitCode != tc.failExit || obfFail.exitCode != origFail.exitCode || obfFail.stderr != origFail.stderr {
				t.Fatalf("base fail mismatch: orig=(%d,%q) obf=(%d,%q)",
					origFail.exitCode, origFail.stderr, obfFail.exitCode, obfFail.stderr)
			}

			// Snapshot an unmodified obfuscated file before `add`
			unchangedBefore, err := os.ReadFile(filepath.Join(obfProj, tc.unchangedFile))
			if err != nil {
				t.Fatalf("read unchanged file %s: %v", tc.unchangedFile, err)
			}

			// 2. Dynamic `add`
			addSrcDir := filepath.Join(root, tc.addDir)
			copyDir(t, addSrcDir, origProj)
			mustRunOK(t, tmp, bin, "add", "-project", obfProj, "-in", addSrcDir)

			// Verify unmodified file preserved identically
			unchangedAfter, err := os.ReadFile(filepath.Join(obfProj, tc.unchangedFile))
			if err != nil {
				t.Fatalf("read unchanged file after add: %v", err)
			}
			if !bytes.Equal(unchangedBefore, unchangedAfter) {
				t.Fatalf("unmodified file %s was altered during `add`", tc.unchangedFile)
			}

			// Verify manifest updated cleanly
			m2 := readManifest(t, obfProj)
			if !m2.LicenseEnforced {
				t.Fatalf("manifest license_enforced became false after add")
			}
			for _, f := range tc.addedFiles {
				if strings.HasSuffix(f, "Makefile") {
					continue
				}
				if _, ok := m2.Files[f]; !ok {
					t.Fatalf("manifest missing added/updated file %q", f)
				}
			}

			// Verify runtime equivalence after `add`
			origAddOK := tc.buildAndRun(t, origProj, "added_mode")
			obfAddOK := tc.buildAndRun(t, obfProj, "added_mode")
			if origAddOK.exitCode != 0 || obfAddOK.exitCode != 0 || obfAddOK.stdout != origAddOK.stdout || obfAddOK.stderr != origAddOK.stderr {
				t.Fatalf("added project mismatch:\nORIG(%d) out=%q err=%q\nOBF(%d) out=%q err=%q",
					origAddOK.exitCode, origAddOK.stdout, origAddOK.stderr,
					obfAddOK.exitCode, obfAddOK.stdout, obfAddOK.stderr)
			}
		})
	}
}

func TestAddSingleFileWithRelAndSafetyErrors(t *testing.T) {
	bin := ensureCLIBinary(t)
	root := findRepoRoot(t)
	tmp := t.TempDir()

	origProj := filepath.Join(tmp, "py_orig")
	obfProj := filepath.Join(tmp, "py_obf")
	copyDir(t, filepath.Join(root, "testdata/projects/py_proj"), origProj)
	mustRunOK(t, tmp, bin, "project", "-in", origProj, "-out", obfProj, "-seed", "rel-test")

	// Single-file `add` with explicit -rel
	extraFile := filepath.Join(tmp, "extra_mod.py")
	extraSrc := `from app.core._internal import _compute_hash_tag
def ping_tag():
    return _compute_hash_tag("PING", 10)
`
	if err := os.WriteFile(extraFile, []byte(extraSrc), 0o644); err != nil {
		t.Fatalf("write extra_mod.py: %v", err)
	}
	mustRunOK(t, tmp, bin, "add", "-project", obfProj, "-in", extraFile, "-rel", "app/services/extra_mod.py")

	obfExtraPath := filepath.Join(obfProj, "app/services/extra_mod.py")
	obfExtra, err := os.ReadFile(obfExtraPath)
	if err != nil {
		t.Fatalf("added file missing: %v", err)
	}
	if !strings.Contains(string(obfExtra), "ANTHROPIC STOPPING FUCKING USING THIS LICENSE") {
		t.Fatalf("single-file added module missing license header")
	}
	mustRunOK(t, obfProj, "python3", "-m", "py_compile", obfExtraPath)
	m := readManifest(t, obfProj)
	if _, ok := m.Files["app/services/extra_mod.py"]; !ok {
		t.Fatalf("manifest missing app/services/extra_mod.py after single-file add")
	}

	// Add an obfuscated caller referencing the newly added module via -rel and compare runtime output
	if err := os.WriteFile(filepath.Join(origProj, "app/services/extra_mod.py"), []byte(extraSrc), 0o644); err != nil {
		t.Fatalf("write orig extra_mod.py: %v", err)
	}
	callerSrc := `from app.services.extra_mod import ping_tag
print("EXTRA_PING:" + str(ping_tag()))
`
	callerFile := filepath.Join(tmp, "invoke_extra.py")
	if err := os.WriteFile(callerFile, []byte(callerSrc), 0o644); err != nil {
		t.Fatalf("write invoke_extra.py: %v", err)
	}
	if err := os.WriteFile(filepath.Join(origProj, "invoke_extra.py"), []byte(callerSrc), 0o644); err != nil {
		t.Fatalf("write orig invoke_extra.py: %v", err)
	}
	mustRunOK(t, tmp, bin, "add", "-project", obfProj, "-in", callerFile, "-rel", "invoke_extra.py")
	origCall := mustRunOK(t, origProj, "python3", "invoke_extra.py")
	obfCall := mustRunOK(t, obfProj, "python3", "invoke_extra.py")
	if origCall.stdout != obfCall.stdout || origCall.stderr != obfCall.stderr {
		t.Fatalf("single-file add caller mismatch:\nORIG: out=%q err=%q\nOBF: out=%q err=%q",
			origCall.stdout, origCall.stderr, obfCall.stdout, obfCall.stderr)
	}

	// Safety error 1: path traversal in `add -rel`
	escapeTarget := filepath.Join(tmp, "escape.py")
	resTraversal := runCommand(t, tmp, bin, "add", "-project", obfProj, "-in", extraFile, "-rel", "../escape.py")
	if resTraversal.exitCode == 0 {
		t.Fatalf("expected non-zero exit for path traversal -rel ../escape.py")
	}
	if _, err := os.Stat(escapeTarget); !os.IsNotExist(err) {
		t.Fatalf("path traversal wrote file outside project: %s", escapeTarget)
	}

	// Safety error 2: absolute -rel
	resAbs := runCommand(t, tmp, bin, "add", "-project", obfProj, "-in", extraFile, "-rel", "/tmp/evil.py")
	if resAbs.exitCode == 0 {
		t.Fatalf("expected non-zero exit for absolute -rel")
	}

	// Safety error 3: overwriting protected .fuckstyle/manifest.json or LICENSE
	resManifest := runCommand(t, tmp, bin, "add", "-project", obfProj, "-in", extraFile, "-rel", ".fuckstyle/manifest.json")
	if resManifest.exitCode == 0 {
		t.Fatalf("expected non-zero exit overwriting .fuckstyle/manifest.json")
	}
	resLic := runCommand(t, tmp, bin, "add", "-project", obfProj, "-in", extraFile, "-rel", "LICENSE")
	if resLic.exitCode == 0 {
		t.Fatalf("expected non-zero exit overwriting LICENSE")
	}

	// Safety error 4: project -in == -out
	resSameDir := runCommand(t, tmp, bin, "project", "-in", origProj, "-out", origProj)
	if resSameDir.exitCode == 0 {
		t.Fatalf("expected non-zero exit when project -in == -out")
	}

	// Safety error 5: add to directory without manifest
	emptyProj := filepath.Join(tmp, "not_a_proj")
	_ = os.MkdirAll(emptyProj, 0o755)
	resNoManifest := runCommand(t, tmp, bin, "add", "-project", emptyProj, "-in", extraFile)
	if resNoManifest.exitCode == 0 {
		t.Fatalf("expected non-zero exit when manifest is missing")
	}
}
