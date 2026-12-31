package obf

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode"

	"fuckstyle/internal/license"
)

type mockTransformer struct {
	lang            Language
	exts            []string
	collectCalls    []string
	transformCalls  []string
	failCollectOn   string
	failTransformOn string
	onCollect       func(src []byte, relPath string, ctx *SymbolContext) error
	onTransform     func(src []byte, opts TransformOptions, ctx *SymbolContext) ([]byte, error)
}

func (m *mockTransformer) Language() Language   { return m.lang }
func (m *mockTransformer) Extensions() []string { return m.exts }

func (m *mockTransformer) CollectExports(src []byte, relPath string, ctx *SymbolContext) error {
	m.collectCalls = append(m.collectCalls, relPath)
	if m.failCollectOn != "" && relPath == m.failCollectOn {
		return errors.New("injected collect failure")
	}
	if m.onCollect != nil {
		return m.onCollect(src, relPath, ctx)
	}
	return nil
}

func (m *mockTransformer) Transform(src []byte, opts TransformOptions, ctx *SymbolContext) ([]byte, error) {
	m.transformCalls = append(m.transformCalls, opts.RelPath)
	if m.failTransformOn != "" && opts.RelPath == m.failTransformOn {
		return nil, errors.New("injected transform failure")
	}
	if m.onTransform != nil {
		return m.onTransform(src, opts, ctx)
	}
	return append([]byte("/*OBF:"+opts.RelPath+"*/\n"), src...), nil
}

func TestTypesAndNamespaceHelpers(t *testing.T) {
	if ns := NamespaceKey(LangGo, "example.com/app/calc"); ns != "go:example.com/app/calc" {
		t.Fatalf("NamespaceKey = %q", ns)
	}
	if ns := NamespaceKey(LangGo, "go:example.com/app/calc"); ns != "go:example.com/app/calc" {
		t.Fatalf("NamespaceKey idempotency = %q", ns)
	}
	lang, rest, ok := ParseNamespaceKey("python:pkg/mod")
	if !ok || lang != LangPython || rest != "pkg/mod" {
		t.Fatalf("ParseNamespaceKey = (%q, %q, %v)", lang, rest, ok)
	}
	if p := NormalizeRelPath("./a/b/../c.py"); p != "a/c.py" {
		t.Fatalf("NormalizeRelPath = %q", p)
	}
	for _, s := range []string{"py", "Python", "js", "JavaScript", "c", "cpp", "c++", "go", "Go", "java", "rust", "rs"} {
		if _, err := ParseLanguage(s); err != nil {
			t.Fatalf("ParseLanguage(%q) unexpected err: %v", s, err)
		}
	}
	if _, err := ParseLanguage("cobol"); err == nil {
		t.Fatalf("expected error for unsupported language")
	}
	for _, tc := range []struct {
		lang Language
		in   string
		want string
	}{
		{LangC, "c89", "c89"},
		{LangC, "c99", "c99"},
		{LangC, "c23", "c23"},
		{LangCpp, "c++98", "c++98"},
		{LangCpp, "cpp20", "c++20"},
		{LangCpp, "c++23", "c++23"},
		{LangRust, "rust2024", "2024"},
		{LangJava, "java17", "17"},
	} {
		got, err := NormalizeStandard(tc.lang, tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("NormalizeStandard(%s, %q) = (%q, %v), want %q", tc.lang, tc.in, got, err, tc.want)
		}
	}
	if _, err := NormalizeStandard(LangC, "c999"); err == nil {
		t.Fatalf("expected error for invalid C standard")
	}

	ctx := NewSymbolContext("seed-1")
	ctx.ProjectFiles["a.py"] = LangPython
	ctx.Metadata["k"] = "v"
	ctx.EnsureModuleExports(LangPython, "a")["fn"] = "_obf"
	ctx.EnsurePackageSymbols(LangPython, "a")["priv"] = "_priv"
	ctx.GlobalSymbols["c:g"] = "_g"
	ctx.UsedNames["_obf"] = true
	ctx.ProjectRawSources["a.py"] = []byte("def fn(): pass")

	cloned := ctx.Clone()
	cloned.EnsureModuleExports(LangPython, "a")["fn"] = "_mutated"
	cloned.ProjectRawSources["a.py"][0] = 'X'
	if ctx.ModuleExports["python:a"]["fn"] != "_obf" {
		t.Fatalf("Clone aliased ModuleExports")
	}
	if ctx.ProjectRawSources["a.py"][0] != 'd' {
		t.Fatalf("Clone aliased ProjectRawSources")
	}
}

func TestIdentGenerationAndCollisions(t *testing.T) {
	ctx1 := NewSymbolContext("fixed-seed")
	ctx2 := NewSymbolContext("fixed-seed")
	ctx3 := NewSymbolContext("other-seed")

	id1 := EnsureModuleExport(ctx1, LangGo, "example.com/pkg", "ComputeSum", true)
	id2 := EnsureModuleExport(ctx2, LangGo, "example.com/pkg", "ComputeSum", true)
	id3 := EnsureModuleExport(ctx3, LangGo, "example.com/pkg", "ComputeSum", true)

	if id1 != id2 {
		t.Fatalf("determinism failed: %q != %q", id1, id2)
	}
	if id1 == id3 {
		t.Fatalf("different seeds collided: %q", id1)
	}
	if !unicode.IsUpper(rune(id1[0])) {
		t.Fatalf("exportUpper=true must start with [A-Z], got %q", id1)
	}

	// Idempotent second lookup returns same symbol.
	again := EnsureModuleExport(ctx1, LangGo, "example.com/pkg", "ComputeSum", true)
	if again != id1 {
		t.Fatalf("EnsureModuleExport not idempotent: %q != %q", again, id1)
	}

	unexp := EnsurePackageSymbol(ctx1, LangGo, "example.com/pkg", "helper", false)
	if unexp[0] != '_' || unexp[1] == '_' || (unexp[1] >= 'A' && unexp[1] <= 'Z') {
		t.Fatalf("unexported ident %q violates _[a-z]... convention", unexp)
	}

	// Pre-populate UsedNames with candidate from ctx2 to force collision retry.
	ctxCollision := NewSymbolContext("fixed-seed")
	first := NextIdent(ctxCollision, "ns", "varA", false)
	ctxForced := NewSymbolContext("fixed-seed")
	ctxForced.UsedNames[first] = true
	second := NextIdent(ctxForced, "ns", "varA", false)
	if second == first {
		t.Fatalf("collision retry failed to pick distinct name")
	}

	// FreshDecoyIdent must always return distinct unused names.
	seen := make(map[string]bool)
	for i := 0; i < 20; i++ {
		d := FreshDecoyIdent(ctx1, "py:mod", "decoy")
		if seen[d] {
			t.Fatalf("FreshDecoyIdent produced duplicate %q", d)
		}
		if IsReservedWord(LangPython, d) || IsReservedWord(LangGo, d) || IsReservedWord(LangC, d) || IsReservedWord(LangJavaScript, d) {
			t.Fatalf("FreshDecoyIdent collided with reserved word %q", d)
		}
		seen[d] = true
	}

	// EnsureGlobalSymbol
	g1 := EnsureGlobalSymbol(ctx1, LangC, "compute_crc", false)
	g2 := EnsureGlobalSymbol(ctx1, LangC, "compute_crc", false)
	if g1 != g2 {
		t.Fatalf("EnsureGlobalSymbol not idempotent: %q != %q", g1, g2)
	}
}

func TestManifestRoundTrip(t *testing.T) {
	dir := t.TempDir()
	ctx := NewSymbolContext("seed-xyz")
	ctx.ProjectFiles["main.go"] = LangGo
	ctx.Metadata["go_module"] = "example.com/proj"
	EnsureModuleExport(ctx, LangGo, "example.com/proj", "Run", true)
	EnsurePackageSymbol(ctx, LangGo, "example.com/proj", "state", false)
	EnsureGlobalSymbol(ctx, LangC, "ext_fn", false)

	m := NewManifest(ctx.Seed, true)
	m.Files["main.go"] = FileRecord{
		RelPath:    "main.go",
		Language:   LangGo,
		SourceHash: SHA256Hex([]byte("src")),
		OutputHash: SHA256Hex([]byte("out")),
		AddedAt:    "2026-01-01T00:00:00Z",
	}
	UpdateManifestFromContext(m, ctx)

	if err := SaveManifest(dir, m); err != nil {
		t.Fatalf("SaveManifest: %v", err)
	}
	loaded, err := LoadManifest(dir)
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}
	if loaded.Version != 1 || loaded.ProjectSeed != "seed-xyz" || !loaded.LicenseEnforced {
		t.Fatalf("unexpected manifest header: %+v", loaded)
	}
	if !slices.IsSorted(loaded.UsedNames) || len(loaded.UsedNames) != 3 {
		t.Fatalf("UsedNames not sorted/preserved: %v", loaded.UsedNames)
	}
	reconstructed := loaded.ToSymbolContext()
	if len(reconstructed.UsedNames) != 3 {
		t.Fatalf("reconstructed UsedNames len = %d, want 3", len(reconstructed.UsedNames))
	}
	if reconstructed.Metadata["go_module"] != "example.com/proj" {
		t.Fatalf("reconstructed Metadata = %v", reconstructed.Metadata)
	}

	// Reject bad version.
	if err := os.WriteFile(ManifestPath(dir), []byte(`{"version":99}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadManifest(dir); err == nil {
		t.Fatalf("expected error for unsupported manifest version")
	}
}

func TestTransformFileAndSamePathSafety(t *testing.T) {
	eng := NewEngine()
	eng.Register(&mockTransformer{
		lang: LangPython,
		exts: []string{".py"},
		onTransform: func(src []byte, opts TransformOptions, ctx *SymbolContext) ([]byte, error) {
			return []byte("# " + license.NoticeLine + "\nprint('" + opts.Seed + "')\n"), nil
		},
	})

	tmp := t.TempDir()
	inPath := filepath.Join(tmp, "hello.py")
	orig := []byte("print('hello')\n")
	if err := os.WriteFile(inPath, orig, 0o644); err != nil {
		t.Fatal(err)
	}

	// In-place overwrite (-in == -out) + emit-license.
	opts := DefaultFileOptions(inPath, inPath)
	opts.Seed = "s123"
	opts.EmitLicensePath = filepath.Join(tmp, "sub", "LICENSE")
	if err := eng.TransformFile(opts); err != nil {
		t.Fatalf("TransformFile in-place: %v", err)
	}
	got, err := os.ReadFile(inPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "s123") || !strings.Contains(string(got), license.Title) {
		t.Fatalf("unexpected transformed output: %q", string(got))
	}
	lic, err := os.ReadFile(opts.EmitLicensePath)
	if err != nil || string(lic) != license.Text {
		t.Fatalf("emitted LICENSE mismatch or err=%v", err)
	}

	// Random seed when Seed is omitted.
	out2 := filepath.Join(tmp, "out2.py")
	opts2 := DefaultFileOptions(inPath, out2)
	if err := eng.TransformFile(opts2); err != nil {
		t.Fatalf("TransformFile random seed: %v", err)
	}
	got2, err := os.ReadFile(out2)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got2), "s123") {
		t.Fatalf("expected fresh random seed, got %q", string(got2))
	}
}

func TestTransformProjectTwoPassAssetsAndPathSafety(t *testing.T) {
	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "src")
	outDir := filepath.Join(tmp, "out")

	mustWrite := func(rel, content string) {
		p := filepath.Join(srcDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite("go.mod", "module example.com/demo // main module\n\ngo 1.27\n")
	mustWrite("main.go", "package main\nfunc main() {}\n")
	mustWrite("pkg/b.go", "package pkg\nfunc B() {}\n")
	mustWrite("pkg/a.go", "package pkg\nfunc A() {}\n")
	mustWrite("config.json", `{"ok":true}`)
	mustWrite(".git/HEAD", "ref: refs/heads/main\n")
	mustWrite("node_modules/ignored.js", "console.log(1);")

	goMock := &mockTransformer{
		lang: LangGo,
		exts: []string{".go"},
		onCollect: func(src []byte, relPath string, ctx *SymbolContext) error {
			if ctx.Metadata["go_module"] != "example.com/demo" {
				t.Errorf("expected Metadata[go_module], got %q", ctx.Metadata["go_module"])
			}
			if len(ctx.ProjectRawSources[relPath]) == 0 {
				t.Errorf("expected ProjectRawSources[%s]", relPath)
			}
			EnsureModuleExport(ctx, LangGo, "example.com/demo/pkg", "Exported_"+relPath, true)
			return nil
		},
		onTransform: func(src []byte, opts TransformOptions, ctx *SymbolContext) ([]byte, error) {
			exp := ctx.ModuleExports["go:example.com/demo/pkg"]["Exported_pkg/a.go"]
			return []byte("// " + exp + "\n" + string(src)), nil
		},
	}

	eng := NewEngine()
	eng.Register(goMock)

	// Reject -in == -out.
	if _, err := eng.TransformProject(DefaultProjectOptions(srcDir, srcDir)); err == nil {
		t.Fatalf("expected error when inDir == outDir")
	}

	// Reject symlink pointing to srcDir.
	linkOut := filepath.Join(tmp, "src-link")
	if err := os.Symlink(srcDir, linkOut); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.TransformProject(DefaultProjectOptions(srcDir, linkOut)); err == nil {
		t.Fatalf("expected error when outDir symlinks to inDir")
	}

	// Reject outDir as ancestor of srcDir.
	if _, err := eng.TransformProject(DefaultProjectOptions(srcDir, tmp)); err == nil {
		t.Fatalf("expected error when outDir contains srcDir")
	}

	// Run valid TransformProject.
	opts := DefaultProjectOptions(srcDir, outDir)
	opts.Seed = "proj-seed"
	manifest, err := eng.TransformProject(opts)
	if err != nil {
		t.Fatalf("TransformProject: %v", err)
	}

	// Verify deterministic sorted order in Pass 1 and Pass 2.
	wantOrder := []string{"main.go", "pkg/a.go", "pkg/b.go"}
	if !slices.Equal(goMock.collectCalls, wantOrder) {
		t.Fatalf("collectCalls = %v, want %v", goMock.collectCalls, wantOrder)
	}
	if !slices.Equal(goMock.transformCalls, wantOrder) {
		t.Fatalf("transformCalls = %v, want %v", goMock.transformCalls, wantOrder)
	}

	// Verify LICENSE, manifest, assets, and excludes.
	licBytes, err := os.ReadFile(filepath.Join(outDir, "LICENSE"))
	if err != nil || string(licBytes) != license.Text {
		t.Fatalf("project LICENSE missing/mismatch: %v", err)
	}
	cfgBytes, err := os.ReadFile(filepath.Join(outDir, "config.json"))
	if err != nil || string(cfgBytes) != `{"ok":true}` {
		t.Fatalf("asset config.json missing/mismatch: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outDir, ".git")); !os.IsNotExist(err) {
		t.Fatalf(".git should have been excluded")
	}
	if _, err := os.Stat(filepath.Join(outDir, "node_modules")); !os.IsNotExist(err) {
		t.Fatalf("node_modules should have been excluded")
	}
	if len(manifest.Files) != 3 {
		t.Fatalf("manifest.Files count = %d, want 3", len(manifest.Files))
	}

	// Verify nested outDir inside srcDir skips itself cleanly.
	nestedOut := filepath.Join(srcDir, "nested_out")
	if _, err := eng.TransformProject(DefaultProjectOptions(srcDir, nestedOut)); err != nil {
		t.Fatalf("TransformProject nested outDir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(nestedOut, "nested_out")); !os.IsNotExist(err) {
		t.Fatalf("nested outDir recursively copied itself")
	}
}

func TestTransformProjectAtomicOnFailure(t *testing.T) {
	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "src")
	outDir := filepath.Join(tmp, "out")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "a.py"), []byte("x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "b.py"), []byte("y = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	eng := NewEngine()
	eng.Register(&mockTransformer{
		lang:            LangPython,
		exts:            []string{".py"},
		failTransformOn: "b.py",
	})

	if _, err := eng.TransformProject(DefaultProjectOptions(srcDir, outDir)); err == nil {
		t.Fatalf("expected error on b.py")
	}
	if _, err := os.Stat(outDir); !os.IsNotExist(err) {
		t.Fatalf("outDir should not exist after failed TransformProject")
	}
}

func TestAddToProjectPreservesSymbolsAndPathSafety(t *testing.T) {
	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "src")
	outDir := filepath.Join(tmp, "out")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "lib.py"), []byte("def helper(): return 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	pyMock := &mockTransformer{
		lang: LangPython,
		exts: []string{".py"},
		onCollect: func(src []byte, relPath string, ctx *SymbolContext) error {
			if relPath == "lib.py" {
				EnsureModuleExport(ctx, LangPython, "lib", "helper", false)
				EnsurePackageSymbol(ctx, LangPython, "lib", "_secret", false)
			} else if relPath == "extra/app.py" {
				EnsureModuleExport(ctx, LangPython, "extra.app", "run", false)
			}
			return nil
		},
		onTransform: func(src []byte, opts TransformOptions, ctx *SymbolContext) ([]byte, error) {
			helperName := ctx.ModuleExports["python:lib"]["helper"]
			secretName := ctx.PackageSymbols["python:lib"]["_secret"]
			return []byte("# helper=" + helperName + " secret=" + secretName + "\n"), nil
		},
	}

	eng := NewEngine()
	eng.Register(pyMock)

	projOpts := DefaultProjectOptions(srcDir, outDir)
	projOpts.Seed = "stable-seed"
	m1, err := eng.TransformProject(projOpts)
	if err != nil {
		t.Fatalf("TransformProject: %v", err)
	}
	origHelper := m1.ModuleExports["python:lib"]["helper"]
	origSecret := m1.PackageSymbols["python:lib"]["_secret"]

	// Path safety checks on AddToProject.
	newFile := filepath.Join(tmp, "app.py")
	if err := os.WriteFile(newFile, []byte("from lib import helper\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	badRels := []string{"/etc/passwd", "../escape.py", "a/../../escape.py", ".fuckstyle/manifest.json", "LICENSE"}
	for _, bad := range badRels {
		addOpts := DefaultAddOptions(outDir, newFile)
		addOpts.RelPath = bad
		if _, err := eng.AddToProject(addOpts); err == nil {
			t.Fatalf("expected error for unsafe -rel %q", bad)
		}
	}

	// Missing manifest fails cleanly.
	if _, err := eng.AddToProject(DefaultAddOptions(filepath.Join(tmp, "missing"), newFile)); err == nil {
		t.Fatalf("expected error for missing project manifest")
	}

	// Atomic rollback if transform fails during add.
	pyMock.failTransformOn = "extra/app.py"
	failAdd := DefaultAddOptions(outDir, newFile)
	failAdd.RelPath = "extra/app.py"
	if _, err := eng.AddToProject(failAdd); err == nil {
		t.Fatalf("expected injected add failure")
	}
	if _, err := os.Stat(filepath.Join(outDir, "extra/app.py")); !os.IsNotExist(err) {
		t.Fatalf("failed AddToProject wrote output file")
	}
	mAfterFail, err := LoadManifest(outDir)
	if err != nil || len(mAfterFail.Files) != 1 {
		t.Fatalf("manifest mutated after failed add: %+v, err=%v", mAfterFail, err)
	}

	// Successful add preserving existing mappings and restoring LICENSE if missing.
	pyMock.failTransformOn = ""
	_ = os.Remove(filepath.Join(outDir, "LICENSE"))
	okAdd := DefaultAddOptions(outDir, newFile)
	okAdd.RelPath = "extra/app.py"
	m2, err := eng.AddToProject(okAdd)
	if err != nil {
		t.Fatalf("AddToProject: %v", err)
	}
	if m2.ModuleExports["python:lib"]["helper"] != origHelper {
		t.Fatalf("existing ModuleExports mutated: %q != %q", m2.ModuleExports["python:lib"]["helper"], origHelper)
	}
	if m2.PackageSymbols["python:lib"]["_secret"] != origSecret {
		t.Fatalf("existing PackageSymbols mutated")
	}
	if m2.ModuleExports["python:extra.app"]["run"] == "" {
		t.Fatalf("new export not recorded")
	}
	appBytes, err := os.ReadFile(filepath.Join(outDir, "extra/app.py"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(appBytes), origHelper) || !strings.Contains(string(appBytes), origSecret) {
		t.Fatalf("added file did not resolve existing project symbols: %q", string(appBytes))
	}
	if _, err := os.Stat(filepath.Join(outDir, "LICENSE")); err != nil {
		t.Fatalf("AddToProject did not restore enforced LICENSE: %v", err)
	}

	// Directory add with assets and -rel prefix.
	dirAddSrc := filepath.Join(tmp, "bundle")
	if err := os.MkdirAll(dirAddSrc, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirAddSrc, "mod.py"), []byte("x = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirAddSrc, "meta.json"), []byte(`{"v":2}`), 0o644); err != nil {
		t.Fatal(err)
	}
	dirAddOpts := DefaultAddOptions(outDir, dirAddSrc)
	dirAddOpts.RelPath = "plugins"
	m3, err := eng.AddToProject(dirAddOpts)
	if err != nil {
		t.Fatalf("AddToProject dir: %v", err)
	}
	if _, ok := m3.Files["plugins/mod.py"]; !ok {
		t.Fatalf("missing plugins/mod.py in manifest: %v", m3.Files)
	}
	metaBytes, err := os.ReadFile(filepath.Join(outDir, "plugins/meta.json"))
	if err != nil || string(metaBytes) != `{"v":2}` {
		t.Fatalf("asset plugins/meta.json missing/mismatch: %v", err)
	}
}
