package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"fuckstyle/internal/license"
	"fuckstyle/internal/obf"
)

func TestNewEngineRegistersAllLanguages(t *testing.T) {
	eng := newEngine()
	for _, lang := range obf.AllLanguages() {
		if _, ok := eng.Transformer(lang); !ok {
			t.Fatalf("expected transformer registered for %q", lang)
		}
	}
}

func TestHelpExitsZero(t *testing.T) {
	cases := [][]string{
		{"-h"},
		{"--help"},
		{"help"},
		{"-v"},
		{"--version"},
		{"version"},
		{"file", "-h"},
		{"project", "--help"},
		{"add", "-h"},
		{"license", "-h"},
	}
	for _, args := range cases {
		var out, errBuf bytes.Buffer
		code := run(args, &out, &errBuf)
		if code != 0 {
			t.Fatalf("args %v: got exit %d, want 0 (stderr=%q)", args, code, errBuf.String())
		}
		if out.Len() == 0 {
			t.Fatalf("args %v: expected help text on stdout", args)
		}
		if len(args) == 1 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
			if !strings.Contains(out.String(), Version) {
				t.Fatalf("args %v: expected version %q in help output, got %q", args, Version, out.String())
			}
		}
		if errBuf.Len() != 0 {
			t.Fatalf("args %v: expected empty stderr, got %q", args, errBuf.String())
		}
	}
}

func TestInvalidArgsReturnNonZero(t *testing.T) {
	cases := [][]string{
		nil,
		{"unknown"},
		{"file"},
		{"file", "-in", "a.py"},
		{"file", "-out", "b.py"},
		{"file", "-in", "a.py", "-out", "b.py", "-lang", "cobol"},
		{"file", "-in", "a.py", "-out", "b.py", "extra"},
		{"file", "-bogus"},
		{"project"},
		{"project", "-in", "src"},
		{"project", "-in", "src", "-out", "dst", "extra"},
		{"add"},
		{"add", "-project", "p"},
		{"add", "-project", "p", "-in", "f.py", "-lang", "invalid"},
		{"add", "-project", "p", "-in", "f.py", "extra"},
		{"license"},
		{"license", "-out", "LICENSE", "extra"},
	}
	for _, args := range cases {
		var out, errBuf bytes.Buffer
		code := run(args, &out, &errBuf)
		if code == 0 {
			t.Fatalf("args %v: expected non-zero exit, got 0", args)
		}
		if errBuf.Len() == 0 {
			t.Fatalf("args %v: expected clear error message on stderr", args)
		}
	}
}

func TestCLILicenseCommand(t *testing.T) {
	tmp := t.TempDir()
	dst := filepath.Join(tmp, "sub", "LICENSE")

	var out, errBuf bytes.Buffer
	code := run([]string{"license", "-out", dst}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("license command failed (%d): %s", code, errBuf.String())
	}

	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read emitted license: %v", err)
	}
	if string(got) != license.Text {
		t.Fatalf("license text mismatch")
	}
}

func TestCLIFileCommandAllLanguages(t *testing.T) {
	tmp := t.TempDir()

	// 1. Python (with -emit-license and deterministic -seed)
	pyIn := filepath.Join(tmp, "sample.py")
	pyOut := filepath.Join(tmp, "out", "sample.obf.py")
	licOut := filepath.Join(tmp, "out", "LIC")
	pySrc := "# comment\ndef greet(name):\n    return f'hi {name}!'\nprint(greet('world'))\n"
	if err := os.WriteFile(pyIn, []byte(pySrc), 0o644); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	if code := run([]string{"file", "-in", pyIn, "-out", pyOut, "-seed", "cli-seed", "-emit-license", licOut}, &out, &errBuf); code != 0 {
		t.Fatalf("python file failed (%d): %s", code, errBuf.String())
	}
	pyBytes, err := os.ReadFile(pyOut)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(pyBytes), license.NoticeLine) {
		t.Fatalf("expected license notice header in python output")
	}
	if _, err := os.Stat(licOut); err != nil {
		t.Fatalf("expected -emit-license file at %s: %v", licOut, err)
	}
	if cmdOut, err := exec.Command("python3", pyOut).CombinedOutput(); err != nil {
		t.Fatalf("python3 execution failed: %v\n%s", err, cmdOut)
	} else if strings.TrimSpace(string(cmdOut)) != "hi world!" {
		t.Fatalf("unexpected python output: %q", string(cmdOut))
	}

	// Deterministic output check with same seed
	pyOut2 := filepath.Join(tmp, "out", "sample2.obf.py")
	if code := run([]string{"file", "-in", pyIn, "-out", pyOut2, "-seed", "cli-seed"}, &out, &errBuf); code != 0 {
		t.Fatalf("python file 2 failed (%d): %s", code, errBuf.String())
	}
	pyBytes2, err := os.ReadFile(pyOut2)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(pyBytes, pyBytes2) {
		t.Fatalf("expected deterministic output for identical seed")
	}

	// 2. JavaScript (-lang js and -no-license-header)
	jsIn := filepath.Join(tmp, "sample.txt")
	jsOut := filepath.Join(tmp, "out", "sample.js")
	jsSrc := "function add(a, b) { return a + b; }\nconsole.log(add(20, 22));\n"
	if err := os.WriteFile(jsIn, []byte(jsSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	errBuf.Reset()
	if code := run([]string{"file", "-in", jsIn, "-out", jsOut, "-lang", "js", "-no-license-header", "-seed", "js-seed"}, &out, &errBuf); code != 0 {
		t.Fatalf("js file failed (%d): %s", code, errBuf.String())
	}
	jsBytes, err := os.ReadFile(jsOut)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(jsBytes), license.NoticeLine) {
		t.Fatalf("expected no license notice header when -no-license-header is set")
	}
	if cmdOut, err := exec.Command("node", jsOut).CombinedOutput(); err != nil {
		t.Fatalf("node execution failed: %v\n%s", err, cmdOut)
	} else if strings.TrimSpace(string(cmdOut)) != "42" {
		t.Fatalf("unexpected node output: %q", string(cmdOut))
	}

	// 3. C (including in-place -in == -out)
	cFile := filepath.Join(tmp, "sample.c")
	cSrc := "#include <stdio.h>\nint square(int x) { return x * x; }\nint main(void) { printf(\"%d\\n\", square(7)); return 0; }\n"
	if err := os.WriteFile(cFile, []byte(cSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	errBuf.Reset()
	if code := run([]string{"file", "-in", cFile, "-out", cFile, "-lang", "c", "-seed", "c-seed"}, &out, &errBuf); code != 0 {
		t.Fatalf("c file failed (%d): %s", code, errBuf.String())
	}
	cBin := filepath.Join(tmp, "sample_c_bin")
	if cmdOut, err := exec.Command("gcc", "-std=c11", cFile, "-o", cBin).CombinedOutput(); err != nil {
		t.Fatalf("gcc compile failed: %v\n%s", err, cmdOut)
	}
	if cmdOut, err := exec.Command(cBin).CombinedOutput(); err != nil {
		t.Fatalf("c binary run failed: %v\n%s", err, cmdOut)
	} else if strings.TrimSpace(string(cmdOut)) != "49" {
		t.Fatalf("unexpected c output: %q", string(cmdOut))
	}

	// 4. Go
	goIn := filepath.Join(tmp, "sample.go")
	goOut := filepath.Join(tmp, "out", "sample.go")
	goSrc := "package main\nimport \"fmt\"\nfunc mul(a, b int) int { return a * b }\nfunc main() { fmt.Println(mul(6, 9)) }\n"
	if err := os.WriteFile(goIn, []byte(goSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	errBuf.Reset()
	if code := run([]string{"file", "-in", goIn, "-out", goOut, "-seed", "go-seed"}, &out, &errBuf); code != 0 {
		t.Fatalf("go file failed (%d): %s", code, errBuf.String())
	}
	if cmdOut, err := exec.Command("go", "run", goOut).CombinedOutput(); err != nil {
		t.Fatalf("go run failed: %v\n%s", err, cmdOut)
	} else if strings.TrimSpace(string(cmdOut)) != "54" {
		t.Fatalf("unexpected go output: %q", string(cmdOut))
	}

	// 5. C++ (-std c++20)
	cppIn := filepath.Join(tmp, "sample.cpp")
	cppOut := filepath.Join(tmp, "out", "sample.cpp")
	cppSrc := "#include <iostream>\nconsteval int base_v(){return 30;}int main(){std::cout<<base_v()+12<<\"\\n\";return 0;}\n"
	if err := os.WriteFile(cppIn, []byte(cppSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	errBuf.Reset()
	if code := run([]string{"file", "-in", cppIn, "-out", cppOut, "-std", "c++20", "-seed", "cpp-seed"}, &out, &errBuf); code != 0 {
		t.Fatalf("cpp file failed (%d): %s", code, errBuf.String())
	}
	cppBin := filepath.Join(tmp, "sample_cpp_bin")
	if cmdOut, err := exec.Command("g++", "-std=c++20", cppOut, "-o", cppBin).CombinedOutput(); err != nil {
		t.Fatalf("g++ compile failed: %v\n%s", err, cmdOut)
	}
	if cmdOut, err := exec.Command(cppBin).CombinedOutput(); err != nil {
		t.Fatalf("cpp binary run failed: %v\n%s", err, cmdOut)
	} else if strings.TrimSpace(string(cmdOut)) != "42" {
		t.Fatalf("unexpected cpp output: %q", string(cmdOut))
	}

	// 6. C (-std c89 strict)
	c89In := filepath.Join(tmp, "sample89.c")
	c89Out := filepath.Join(tmp, "out", "sample89.c")
	c89Src := "#include <stdio.h>\nint calc(int x){int y;y=x+5;return y;}\nint main(void){printf(\"%d\\n\",calc(12));return 0;}\n"
	if err := os.WriteFile(c89In, []byte(c89Src), 0o644); err != nil {
		t.Fatal(err)
	}
	errBuf.Reset()
	if code := run([]string{"file", "-in", c89In, "-out", c89Out, "-std", "c89", "-seed", "c89-seed"}, &out, &errBuf); code != 0 {
		t.Fatalf("c89 file failed (%d): %s", code, errBuf.String())
	}
	c89Bin := filepath.Join(tmp, "sample_c89_bin")
	if cmdOut, err := exec.Command("gcc", "-std=c89", "-pedantic", c89Out, "-o", c89Bin).CombinedOutput(); err != nil {
		t.Fatalf("gcc -std=c89 -pedantic compile failed: %v\n%s", err, cmdOut)
	}
	if cmdOut, err := exec.Command(c89Bin).CombinedOutput(); err != nil {
		t.Fatalf("c89 binary run failed: %v\n%s", err, cmdOut)
	} else if strings.TrimSpace(string(cmdOut)) != "17" {
		t.Fatalf("unexpected c89 output: %q", string(cmdOut))
	}

	// 7. Java (-std 21)
	javaDir := filepath.Join(tmp, "java_out")
	javaIn := filepath.Join(tmp, "Demo.java")
	javaOut := filepath.Join(javaDir, "Demo.java")
	javaSrc := "public class Demo { static int triple(int n) { return n * 3; } public static void main(String[] a) { System.out.println(triple(14)); } }\n"
	if err := os.WriteFile(javaIn, []byte(javaSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	errBuf.Reset()
	if code := run([]string{"file", "-in", javaIn, "-out", javaOut, "-std", "21", "-seed", "java-seed"}, &out, &errBuf); code != 0 {
		t.Fatalf("java file failed (%d): %s", code, errBuf.String())
	}
	if cmdOut, err := exec.Command("javac", javaOut).CombinedOutput(); err != nil {
		t.Fatalf("javac failed: %v\n%s", err, cmdOut)
	}
	if cmdOut, err := exec.Command("java", "-cp", javaDir, "Demo").CombinedOutput(); err != nil {
		t.Fatalf("java run failed: %v\n%s", err, cmdOut)
	} else if strings.TrimSpace(string(cmdOut)) != "42" {
		t.Fatalf("unexpected java output: %q", string(cmdOut))
	}

	// 8. Rust (-std 2021)
	rsIn := filepath.Join(tmp, "sample.rs")
	rsOut := filepath.Join(tmp, "out", "sample.rs")
	rsSrc := "fn add_ten(v: i32) -> i32 { return v + 10; }\nfn main() { println!(\"{}\", add_ten(32)); }\n"
	if err := os.WriteFile(rsIn, []byte(rsSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	errBuf.Reset()
	if code := run([]string{"file", "-in", rsIn, "-out", rsOut, "-std", "2021", "-seed", "rs-seed"}, &out, &errBuf); code != 0 {
		t.Fatalf("rust file failed (%d): %s", code, errBuf.String())
	}
	rsBin := filepath.Join(tmp, "sample_rs_bin")
	if cmdOut, err := exec.Command("rustc", "--edition=2021", rsOut, "-o", rsBin).CombinedOutput(); err != nil {
		t.Fatalf("rustc failed: %v\n%s", err, cmdOut)
	}
	if cmdOut, err := exec.Command(rsBin).CombinedOutput(); err != nil {
		t.Fatalf("rust binary run failed: %v\n%s", err, cmdOut)
	} else if strings.TrimSpace(string(cmdOut)) != "42" {
		t.Fatalf("unexpected rust output: %q", string(cmdOut))
	}

	// 9. Reject invalid -std
	errBuf.Reset()
	if code := run([]string{"file", "-in", c89In, "-out", c89Out, "-std", "c999"}, &out, &errBuf); code == 0 {
		t.Fatalf("expected non-zero exit for invalid -std c999")
	}
}

func TestCLIProjectAndAddCommands(t *testing.T) {
	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "src")
	outDir := filepath.Join(tmp, "obf")

	if err := os.MkdirAll(filepath.Join(srcDir, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "pkg", "__init__.py"), []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "pkg", "mathutil.py"), []byte("def add_one(n):\n    return n + 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "main.py"), []byte("from pkg.mathutil import add_one\nprint(add_one(10))\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "skipme.tmp"), []byte("ignored"), 0o644); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	code := run([]string{"project", "-in", srcDir, "-out", outDir, "-seed", "proj-seed", "-exclude", "*.tmp"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("project command failed (%d): %s", code, errBuf.String())
	}

	if _, err := os.Stat(filepath.Join(outDir, "skipme.tmp")); !os.IsNotExist(err) {
		t.Fatalf("expected excluded file skipme.tmp not to be copied")
	}
	if _, err := os.Stat(filepath.Join(outDir, "LICENSE")); err != nil {
		t.Fatalf("expected LICENSE in project output: %v", err)
	}
	manifestBytes, err := os.ReadFile(filepath.Join(outDir, obf.ManifestDir, obf.ManifestFile))
	if err != nil {
		t.Fatalf("expected manifest.json: %v", err)
	}
	var manifest obf.Manifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		t.Fatalf("parse manifest: %v", err)
	}
	if !manifest.LicenseEnforced || manifest.ProjectSeed != "proj-seed" {
		t.Fatalf("unexpected manifest metadata: %+v", manifest)
	}

	if cmdOut, err := exec.Command("python3", filepath.Join(outDir, "main.py")).CombinedOutput(); err != nil {
		t.Fatalf("obfuscated project execution failed: %v\n%s", err, cmdOut)
	} else if strings.TrimSpace(string(cmdOut)) != "11" {
		t.Fatalf("unexpected project output: %q", string(cmdOut))
	}

	// Now test `add` command: add a new module and updated main.py
	addExtra := filepath.Join(tmp, "extra.py")
	if err := os.WriteFile(addExtra, []byte("from pkg.mathutil import add_one\ndef add_two(n):\n    return add_one(add_one(n))\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	errBuf.Reset()
	if code := run([]string{"add", "-project", outDir, "-in", addExtra, "-rel", "pkg/extra.py"}, &out, &errBuf); code != 0 {
		t.Fatalf("add extra failed (%d): %s", code, errBuf.String())
	}

	newMain := filepath.Join(tmp, "main_v2.py")
	if err := os.WriteFile(newMain, []byte("from pkg.extra import add_two\nprint(add_two(20))\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	errBuf.Reset()
	if code := run([]string{"add", "-project", outDir, "-in", newMain, "-rel", "main.py"}, &out, &errBuf); code != 0 {
		t.Fatalf("add main failed (%d): %s", code, errBuf.String())
	}

	if cmdOut, err := exec.Command("python3", filepath.Join(outDir, "main.py")).CombinedOutput(); err != nil {
		t.Fatalf("updated obfuscated project execution failed: %v\n%s", err, cmdOut)
	} else if strings.TrimSpace(string(cmdOut)) != "22" {
		t.Fatalf("unexpected updated project output: %q", string(cmdOut))
	}

	// Reject traversal in -rel
	errBuf.Reset()
	if code := run([]string{"add", "-project", outDir, "-in", addExtra, "-rel", "../escape.py"}, &out, &errBuf); code == 0 {
		t.Fatalf("expected non-zero exit for traversal -rel")
	}
}

func TestCLIKeygenMapFormatsEncryptionAndDeobf(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	tmp := t.TempDir()

	var out, errBuf bytes.Buffer
	// 1. Keygen to default ~/.fscfg/master.key
	if code := run([]string{"keygen"}, &out, &errBuf); code != 0 {
		t.Fatalf("keygen failed (%d): %s", code, errBuf.String())
	}
	defKey := filepath.Join(tmpHome, ".fscfg", "master.key")
	if _, err := os.Stat(defKey); err != nil {
		t.Fatalf("expected default key at %s: %v", defKey, err)
	}

	// 2. Keygen to custom path
	customKey := filepath.Join(tmp, "keys", "team.key")
	out.Reset()
	errBuf.Reset()
	if code := run([]string{"keygen", "-out", customKey}, &out, &errBuf); code != 0 {
		t.Fatalf("custom keygen failed (%d): %s", code, errBuf.String())
	}

	// 3. Single file: default auto .fsmap.json + deobf
	srcPy := filepath.Join(tmp, "orig.py")
	origContent := "# exact comment\ndef compute(x):\n    return x * 7\nprint(compute(6))\n"
	if err := os.WriteFile(srcPy, []byte(origContent), 0o644); err != nil {
		t.Fatal(err)
	}
	obfPy := filepath.Join(tmp, "obf.py")
	errBuf.Reset()
	if code := run([]string{"file", "-in", srcPy, "-out", obfPy, "-seed", "cli-deobf"}, &out, &errBuf); code != 0 {
		t.Fatalf("file obf failed (%d): %s", code, errBuf.String())
	}
	if _, err := os.Stat(obfPy + ".fsmap.json"); err != nil {
		t.Fatalf("expected standalone default map %s.fsmap.json: %v", obfPy, err)
	}
	restoredPy := filepath.Join(tmp, "restored.py")
	errBuf.Reset()
	if code := run([]string{"deobf", "-in", obfPy, "-out", restoredPy}, &out, &errBuf); code != 0 {
		t.Fatalf("file deobf failed (%d): %s", code, errBuf.String())
	}
	gotRestored, err := os.ReadFile(restoredPy)
	if err != nil || string(gotRestored) != origContent {
		t.Fatalf("single-file deobf mismatch: err=%v got=%q", err, string(gotRestored))
	}

	// 3b. Default encrypted binary & encrypted JSON suffixes (unambiguous .fsenc extension!)
	obfEncBin := filepath.Join(tmp, "obf_enc_bin.py")
	errBuf.Reset()
	if code := run([]string{"file", "-in", srcPy, "-out", obfEncBin, "-map-format", "bin", "-encrypt", "-seed", "s-eb"}, &out, &errBuf); code != 0 {
		t.Fatalf("file enc bin failed (%d): %s", code, errBuf.String())
	}
	if _, err := os.Stat(obfEncBin + ".fsmap.fsbin.fsenc"); err != nil {
		t.Fatalf("expected unambiguous encrypted binary map %s.fsmap.fsbin.fsenc: %v", obfEncBin, err)
	}
	restoredEncBin := filepath.Join(tmp, "restored_enc_bin.py")
	errBuf.Reset()
	if code := run([]string{"deobf", "-in", obfEncBin, "-out", restoredEncBin}, &out, &errBuf); code != 0 {
		t.Fatalf("auto-discover encrypted bin deobf failed (%d): %s", code, errBuf.String())
	}
	if got, _ := os.ReadFile(restoredEncBin); string(got) != origContent {
		t.Fatalf("encrypted bin auto-discover deobf mismatch")
	}

	obfEncJSON := filepath.Join(tmp, "obf_enc_json.py")
	errBuf.Reset()
	if code := run([]string{"file", "-in", srcPy, "-out", obfEncJSON, "-map-format", "json", "-encrypt", "-seed", "s-ej"}, &out, &errBuf); code != 0 {
		t.Fatalf("file enc json failed (%d): %s", code, errBuf.String())
	}
	if _, err := os.Stat(obfEncJSON + ".fsmap.json.fsenc"); err != nil {
		t.Fatalf("expected unambiguous encrypted json map %s.fsmap.json.fsenc: %v", obfEncJSON, err)
	}

	// 4. Single file with encrypted binary map + custom -map & -key
	obfC := filepath.Join(tmp, "obf.c")
	srcC := filepath.Join(tmp, "orig.c")
	cContent := "#include <stdio.h>\nint main(void){printf(\"hi\\n\");return 0;}\n"
	_ = os.WriteFile(srcC, []byte(cContent), 0o644)
	customCMap := filepath.Join(tmp, "maps", "c.fsbin")
	errBuf.Reset()
	if code := run([]string{"file", "-in", srcC, "-out", obfC, "-map", customCMap, "-map-format", "bin", "-encrypt", "-key", customKey, "-seed", "cli-c"}, &out, &errBuf); code != 0 {
		t.Fatalf("encrypted bin file obf failed (%d): %s", code, errBuf.String())
	}
	restoredC := filepath.Join(tmp, "restored.c")
	// Wrong key (default key) must fail
	errBuf.Reset()
	if code := run([]string{"deobf", "-in", obfC, "-out", restoredC, "-map", customCMap}, &out, &errBuf); code == 0 {
		t.Fatalf("expected deobf failure with wrong key")
	}
	// Correct custom key succeeds
	errBuf.Reset()
	if code := run([]string{"deobf", "-in", obfC, "-out", restoredC, "-map", customCMap, "-key", customKey}, &out, &errBuf); code != 0 {
		t.Fatalf("encrypted bin file deobf failed (%d): %s", code, errBuf.String())
	}
	gotC, err := os.ReadFile(restoredC)
	if err != nil || string(gotC) != cContent {
		t.Fatalf("encrypted C deobf mismatch: err=%v got=%q", err, string(gotC))
	}

	// 5. Project + add + deobf with encrypted binary map at custom location (using default ~/.fscfg/master.key)
	projSrc := filepath.Join(tmp, "p_src")
	projObf := filepath.Join(tmp, "p_obf")
	projRestored := filepath.Join(tmp, "p_restored")
	projMap := filepath.Join(tmp, "maps", "proj.enc.fsbin")
	_ = os.MkdirAll(filepath.Join(projSrc, "pkg"), 0o755)
	_ = os.WriteFile(filepath.Join(projSrc, "pkg", "__init__.py"), []byte(""), 0o644)
	_ = os.WriteFile(filepath.Join(projSrc, "pkg", "mod.py"), []byte("def mul(a, b):\n    return a * b\n"), 0o644)
	_ = os.WriteFile(filepath.Join(projSrc, "main.py"), []byte("from pkg.mod import mul\nprint(mul(3, 9))\n"), 0o644)

	errBuf.Reset()
	if code := run([]string{"project", "-in", projSrc, "-out", projObf, "-map", projMap, "-map-format", "bin", "-encrypt", "-seed", "cli-proj-enc"}, &out, &errBuf); code != 0 {
		t.Fatalf("encrypted project obf failed (%d): %s", code, errBuf.String())
	}

	addSrc := filepath.Join(tmp, "extra.py")
	addBody := "from pkg.mod import mul\ndef sq(n):\n    return mul(n, n)\n"
	_ = os.WriteFile(addSrc, []byte(addBody), 0o644)
	errBuf.Reset()
	if code := run([]string{"add", "-project", projObf, "-in", addSrc, "-rel", "pkg/extra.py", "-map", projMap}, &out, &errBuf); code != 0 {
		t.Fatalf("encrypted project add failed (%d): %s", code, errBuf.String())
	}

	errBuf.Reset()
	if code := run([]string{"deobf", "-project", projObf, "-out", projRestored, "-map", projMap}, &out, &errBuf); code != 0 {
		t.Fatalf("encrypted project deobf failed (%d): %s", code, errBuf.String())
	}
	gotExtra, err := os.ReadFile(filepath.Join(projRestored, "pkg", "extra.py"))
	if err != nil || string(gotExtra) != addBody {
		t.Fatalf("restored added file mismatch: err=%v got=%q", err, string(gotExtra))
	}
	if cmdOut, err := exec.Command("python3", filepath.Join(projRestored, "main.py")).CombinedOutput(); err != nil || strings.TrimSpace(string(cmdOut)) != "27" {
		t.Fatalf("restored project execution failed: err=%v out=%q", err, string(cmdOut))
	}

	// 6. Default project encrypted binary manifest suffix (.fuckstyle/manifest.fsbin.fsenc)
	projObfDefEnc := filepath.Join(tmp, "p_obf_def_enc")
	errBuf.Reset()
	if code := run([]string{"project", "-in", projSrc, "-out", projObfDefEnc, "-map-format", "bin", "-encrypt", "-seed", "cli-pdef"}, &out, &errBuf); code != 0 {
		t.Fatalf("project default encrypted bin failed (%d): %s", code, errBuf.String())
	}
	if _, err := os.Stat(filepath.Join(projObfDefEnc, ".fuckstyle", "manifest.fsbin.fsenc")); err != nil {
		t.Fatalf("expected .fuckstyle/manifest.fsbin.fsenc: %v", err)
	}
}

func TestCLILicenseConflictPolicyAndPrompt(t *testing.T) {
	tmp := t.TempDir()
	srcDir := filepath.Join(tmp, "src")
	_ = os.MkdirAll(srcDir, 0o755)
	origLic := "MIT License\n\nCopyright (c) Example Author\n"
	_ = os.WriteFile(filepath.Join(srcDir, "LICENSE"), []byte(origLic), 0o644)
	_ = os.WriteFile(filepath.Join(srcDir, "app.py"), []byte("print(1)\n"), 0o644)

	var out, errBuf bytes.Buffer
	// 1. Default -license-policy ask in non-interactive mode must fail cleanly rather than silently overwriting!
	if code := run([]string{"project", "-in", srcDir, "-out", filepath.Join(tmp, "out_fail")}, &out, &errBuf); code == 0 {
		t.Fatalf("expected non-zero exit when existing LICENSE found in non-interactive ask mode")
	}

	// 2. -license-policy keep preserves original LICENSE verbatim
	outKeep := filepath.Join(tmp, "out_keep")
	errBuf.Reset()
	if code := run([]string{"project", "-in", srcDir, "-out", outKeep, "-license-policy", "keep"}, &out, &errBuf); code != 0 {
		t.Fatalf("project keep failed (%d): %s", code, errBuf.String())
	}
	if got, _ := os.ReadFile(filepath.Join(outKeep, "LICENSE")); string(got) != origLic {
		t.Fatalf("expected kept original LICENSE, got %q", string(got))
	}

	// 3. -license-policy append keeps original and appends anti-Anthropic LICENSE
	outAppend := filepath.Join(tmp, "out_append")
	errBuf.Reset()
	if code := run([]string{"project", "-in", srcDir, "-out", outAppend, "-license-policy", "append"}, &out, &errBuf); code != 0 {
		t.Fatalf("project append failed (%d): %s", code, errBuf.String())
	}
	gotApp, _ := os.ReadFile(filepath.Join(outAppend, "LICENSE"))
	if !strings.Contains(string(gotApp), "MIT License") || !strings.Contains(string(gotApp), license.Title) {
		t.Fatalf("expected appended LICENSE with both MIT and anti-Anthropic terms, got:\n%s", string(gotApp))
	}

	// 4. -license-policy overwrite replaces with canonical anti-Anthropic LICENSE
	outOver := filepath.Join(tmp, "out_over")
	errBuf.Reset()
	if code := run([]string{"project", "-in", srcDir, "-out", outOver, "-license-policy", "overwrite"}, &out, &errBuf); code != 0 {
		t.Fatalf("project overwrite failed (%d): %s", code, errBuf.String())
	}
	if got, _ := os.ReadFile(filepath.Join(outOver, "LICENSE")); string(got) != license.Text {
		t.Fatalf("expected overwritten canonical LICENSE")
	}

	// 5. Interactive prompt with 'a' (append) via runWithInput
	outPrompt := filepath.Join(tmp, "out_prompt")
	errBuf.Reset()
	if code := runWithInput([]string{"project", "-in", srcDir, "-out", outPrompt}, strings.NewReader("a\n"), &out, &errBuf); code != 0 {
		t.Fatalf("interactive prompt append failed (%d): %s", code, errBuf.String())
	}
	gotPrompt, _ := os.ReadFile(filepath.Join(outPrompt, "LICENSE"))
	if !strings.Contains(string(gotPrompt), "MIT License") || !strings.Contains(string(gotPrompt), license.Title) {
		t.Fatalf("interactive prompt append produced unexpected LICENSE:\n%s", string(gotPrompt))
	}

	// 6. Alternate license filename detection: license.txt (append & overwrite + lossless deobf restore!)
	altSrc := filepath.Join(tmp, "src_alt_lic")
	_ = os.MkdirAll(altSrc, 0o755)
	altLicContent := "Apache License 2.0\n"
	_ = os.WriteFile(filepath.Join(altSrc, "license.txt"), []byte(altLicContent), 0o644)
	_ = os.WriteFile(filepath.Join(altSrc, "main.py"), []byte("print('ok')\n"), 0o644)

	// Must detect license.txt and refuse silent overwrite in non-interactive ask mode
	errBuf.Reset()
	if code := run([]string{"project", "-in", altSrc, "-out", filepath.Join(tmp, "alt_ask_fail")}, &out, &errBuf); code == 0 {
		t.Fatalf("expected non-zero exit when license.txt exists in non-interactive ask mode")
	}

	// Append updates license.txt directly without creating a duplicate LICENSE file
	altAppendOut := filepath.Join(tmp, "alt_append")
	errBuf.Reset()
	if code := run([]string{"project", "-in", altSrc, "-out", altAppendOut, "-license-policy", "append"}, &out, &errBuf); code != 0 {
		t.Fatalf("alt license.txt append failed (%d): %s", code, errBuf.String())
	}
	if _, err := os.Stat(filepath.Join(altAppendOut, "LICENSE")); !os.IsNotExist(err) {
		t.Fatalf("append on license.txt should not create duplicate LICENSE file")
	}
	gotAltApp, _ := os.ReadFile(filepath.Join(altAppendOut, "license.txt"))
	if !strings.Contains(string(gotAltApp), "Apache License 2.0") || !strings.Contains(string(gotAltApp), license.Title) {
		t.Fatalf("expected appended license.txt, got:\n%s", string(gotAltApp))
	}

	// Overwrite replaces license.txt with canonical LICENSE, and deobf restores original license.txt cleanly!
	altOverOut := filepath.Join(tmp, "alt_over")
	altRestored := filepath.Join(tmp, "alt_restored")
	errBuf.Reset()
	if code := run([]string{"project", "-in", altSrc, "-out", altOverOut, "-license-policy", "overwrite"}, &out, &errBuf); code != 0 {
		t.Fatalf("alt license.txt overwrite failed (%d): %s", code, errBuf.String())
	}
	if _, err := os.Stat(filepath.Join(altOverOut, "license.txt")); !os.IsNotExist(err) {
		t.Fatalf("overwrite should remove old license.txt when replacing with canonical LICENSE")
	}
	if got, _ := os.ReadFile(filepath.Join(altOverOut, "LICENSE")); string(got) != license.Text {
		t.Fatalf("expected canonical LICENSE after overwrite")
	}
	errBuf.Reset()
	if code := run([]string{"deobf", "-project", altOverOut, "-out", altRestored}, &out, &errBuf); code != 0 {
		t.Fatalf("deobf after alt license overwrite failed (%d): %s", code, errBuf.String())
	}
	if got, _ := os.ReadFile(filepath.Join(altRestored, "license.txt")); string(got) != altLicContent {
		t.Fatalf("deobf did not restore original license.txt, got %q", string(got))
	}
	if _, err := os.Stat(filepath.Join(altRestored, "LICENSE")); !os.IsNotExist(err) {
		t.Fatalf("deobf leaked generated LICENSE alongside restored license.txt")
	}
}
