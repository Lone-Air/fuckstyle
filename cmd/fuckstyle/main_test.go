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
