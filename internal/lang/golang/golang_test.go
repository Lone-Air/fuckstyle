package golang_test

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode"

	"fuckstyle/internal/lang/golang"
	"fuckstyle/internal/license"
	"fuckstyle/internal/obf"
)

func buildAndRunGoDir(t *testing.T, dir, pkgTarget string, args ...string) (stdout, stderr string, exitCode int) {
	t.Helper()
	binPath := filepath.Join(t.TempDir(), "gobin")
	buildCmd := exec.Command("go", "build", "-o", binPath, pkgTarget)
	buildCmd.Dir = dir
	var buildOut bytes.Buffer
	buildCmd.Stdout = &buildOut
	buildCmd.Stderr = &buildOut
	if err := buildCmd.Run(); err != nil {
		t.Fatalf("go build failed in %s (%v):\n%s", dir, err, buildOut.String())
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

func TestSingleFileGoEdgeCases(t *testing.T) {
	src := `//go:build linux || darwin
// +build linux darwin

// secret_go_comment_header
package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"iter"
	"os"
	"sort"
	"strings"
)

//go:embed data.txt
var embeddedGreeting string

type Number interface {
	~int | ~float64
}

func sumSlice[T Number](items []T) T {
	var total T
	for _, v := range items {
		total += v
	}
	return total
}

type Box[T any] struct {
	Value T
}

func (b *Box[T]) Unpack() T {
	return b.Value
}

type CustomRunner interface {
	RunTask(x int) int
}

type TaskImpl struct {
	strings.Builder
	Factor int
}

func (t *TaskImpl) RunTask(x int) int {
	return t.Factor * x
}

func (t *TaskImpl) String() string {
	return fmt.Sprintf("TaskImpl(%d)", t.Factor)
}

type ApiPayload struct {
	UserID  int    ` + "`json:\"user_id\"`" + `
	TagName string ` + "`json:\"tag_name\"`" + `
	hidden  int
}

type PlainDto struct {
	Code int
	Msg  string
}

type ByLen []string

func (a ByLen) Len() int           { return len(a) }
func (a ByLen) Less(i, j int) bool { return len(a[i]) < len(a[j]) }
func (a ByLen) Swap(i, j int)      { a[i], a[j] = a[j], a[i] }

func countSeq(n int) iter.Seq[int] {
	return func(yield func(int) bool) {
		for i := range n {
			if !yield(i + 1) {
				return
			}
		}
	}
}

func describeAny(val any) string {
	switch v := val.(type) {
	case int:
		return fmt.Sprintf("int:%d", v)
	case string:
		return fmt.Sprintf("str:%s", v)
	default:
		return fmt.Sprintf("other:%v", v)
	}
}

var initMagic int

func init() {
	initMagic = 11
}

//go:noinline
func namedReturnRec(n int) (res int) {
	if n <= 1 {
		res = 1
		return
	}
	res = n * namedReturnRec(n-1)
	return
}

func main() {
	// operator spacing edge cases: < <-ch and < -1
	ch := make(chan int, 1)
	ch <- 5
	if 2 < <-ch && -2 < -1 {
		fmt.Println("chan_ok")
	}

	b := &Box[int]{Value: 9}
	var runner CustomRunner = &TaskImpl{Factor: 3}
	runner.(*TaskImpl).WriteString("raw_builder")

	payload := ApiPayload{UserID: 7, TagName: "alpha", hidden: 99}
	jb, _ := json.Marshal(payload)

	dto := PlainDto{Code: 200, Msg: "ok"}
	fmt.Printf("dto=%+v\n", dto)

	words := ByLen{"pear", "a", "kiwi"}
	sort.Sort(words)

	seqSum := 0
	for v := range countSeq(4) {
		seqSum += v
	}

	rawRegex := ` + "`^[a-z]+\\d+$`" + `
	methodFn := (*TaskImpl).RunTask
	fmt.Printf("embed=%s sum=%d box=%d run=%d mfn=%d init=%d str=%s json=%s words=%v seq=%d desc=%s,%s fact=%d re=%s\n",
		strings.TrimSpace(embeddedGreeting),
		sumSlice([]int{1, 2, 3}),
		b.Unpack(),
		runner.RunTask(4),
		methodFn(&TaskImpl{Factor: 2}, 5),
		initMagic,
		runner.(*TaskImpl).String(),
		string(jb),
		words,
		seqSum,
		describeAny(42),
		describeAny("hi"),
		namedReturnRec(5),
		rawRegex,
	)
	fmt.Fprintln(os.Stderr, "go_stderr_ok")
	os.Exit(4)
}
`

	origDir := t.TempDir()
	obfDir := t.TempDir()

	writeFile := func(dir, name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	goMod := "module example.com/single\n\ngo 1.27\n"
	writeFile(origDir, "go.mod", goMod)
	writeFile(origDir, "data.txt", "hello_embed_world\n")
	writeFile(origDir, "main.go", src)

	writeFile(obfDir, "go.mod", goMod)
	writeFile(obfDir, "data.txt", "hello_embed_world\n")

	eng := obf.NewEngine()
	eng.Register(golang.New())
	opts := obf.DefaultFileOptions(filepath.Join(origDir, "main.go"), filepath.Join(obfDir, "main.go"))
	opts.Seed = "go-edge-seed-001"
	if err := eng.TransformFile(opts); err != nil {
		t.Fatalf("TransformFile failed: %v", err)
	}

	obfBytes, err := os.ReadFile(filepath.Join(obfDir, "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	obfStr := string(obfBytes)

	if !strings.HasPrefix(obfStr, "//go:build linux || darwin") {
		t.Fatalf("missing //go:build at top of file:\n%s", obfStr)
	}
	if !strings.Contains(obfStr, license.HeaderForLanguage("go")) {
		t.Fatalf("missing license header:\n%s", obfStr)
	}
	if strings.Contains(obfStr, "secret_go_comment_header") {
		t.Fatalf("plain comment leaked:\n%s", obfStr)
	}
	if !strings.Contains(obfStr, "//go:embed data.txt\nvar ") {
		t.Fatalf("//go:embed and var declaration separated:\n%s", obfStr)
	}
	if !strings.Contains(obfStr, "`json:\"user_id\"`") {
		t.Fatalf("struct tag was altered:\n%s", obfStr)
	}
	if strings.Contains(obfStr, "\"chan_ok\"") || strings.Contains(obfStr, "\"go_stderr_ok\"") {
		t.Fatalf("plaintext string literal leaked:\n%s", obfStr)
	}

	origOut, origErr, origCode := buildAndRunGoDir(t, origDir, ".")
	obfOut, obfErr, obfCode := buildAndRunGoDir(t, obfDir, ".")

	if origOut != obfOut || origErr != obfErr || origCode != obfCode {
		t.Fatalf("semantic mismatch!\norig: code=%d out=%q err=%q\nobf:  code=%d out=%q err=%q\nobf source:\n%s",
			origCode, origOut, origErr, obfCode, obfOut, obfErr, obfStr)
	}
	if origCode != 4 {
		t.Fatalf("expected exit code 4, got %d", origCode)
	}
}

func TestMultiPackageGoProjectAndAdd(t *testing.T) {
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

	writeProj(projSrc, "go.mod", "module example.com/demo\n\ngo 1.27\n")
	writeProj(projSrc, "iface/iface.go", `package iface

type Processor interface {
	Process(v int) int
	Label() string
}
`)

	writeProj(projSrc, "model/base.go", `package model

type BaseUnit struct {
	Offset int
}

func (b BaseUnit) Label() string {
	return "base"
}

func unexportedBonus(x int) int {
	return x + 10
}
`)

	writeProj(projSrc, "model/worker.go", `package model

type Worker struct {
	BaseUnit
	Scale int
}

func (w Worker) Process(v int) int {
	return unexportedBonus(v*w.Scale) + w.Offset
}

type JsonSummary struct {
	Title string `+"`json:\"title\"`"+`
	Total int    `+"`json:\"total\"`"+`
}
`)

	writeProj(projSrc, "cmd/app/main.go", `package main

import (
	"encoding/json"
	"fmt"

	"example.com/demo/iface"
	"example.com/demo/model"
)

func runProc(p iface.Processor, x int) (int, string) {
	return p.Process(x), p.Label()
}

func main() {
	w := model.Worker{
		BaseUnit: model.BaseUnit{Offset: 5},
		Scale:    3,
	}
	val, lbl := runProc(w, 4)
	sum := model.JsonSummary{Title: lbl, Total: val}
	raw, _ := json.Marshal(sum)
	fmt.Printf("init: val=%d json=%s\n", val, string(raw))
}
`)

	eng := obf.NewEngine()
	eng.Register(golang.New())
	pOpts := obf.DefaultProjectOptions(projSrc, projObf)
	pOpts.Seed = "go-proj-seed-99"

	manifest, err := eng.TransformProject(pOpts)
	if err != nil {
		t.Fatalf("TransformProject failed: %v", err)
	}

	// Verify exported vs unexported naming rules in manifest
	modExp := manifest.ModuleExports["go:example.com/demo/model"]
	if obfW, ok := modExp["Worker"]; !ok || !unicode.IsUpper(rune(obfW[0])) {
		t.Fatalf("exported Worker missing or not uppercase-prefixed: %q", obfW)
	}
	pkgSym := manifest.PackageSymbols["go:example.com/demo/model"]
	if obfBonus, ok := pkgSym["unexportedBonus"]; !ok || obfBonus[0] != '_' || unicode.IsUpper(rune(obfBonus[1])) {
		t.Fatalf("unexportedBonus missing or invalid prefix: %q", obfBonus)
	}

	origOut, origErr, origCode := buildAndRunGoDir(t, projSrc, "./cmd/app")
	obfOut, obfErr, obfCode := buildAndRunGoDir(t, projObf, "./cmd/app")
	if origOut != obfOut || origErr != obfErr || origCode != obfCode {
		t.Fatalf("project mismatch: orig=(%q,%q,%d) obf=(%q,%q,%d)", origOut, origErr, origCode, obfOut, obfErr, obfCode)
	}

	// Dynamic `add`:
	// 1. Add model/extra.go into EXISTING package `model`, calling unexported `unexportedBonus` and using `Worker`!
	// 2. Add plugin/plugin.go in a NEW package `plugin`, implementing `iface.Processor`!
	// 3. Update cmd/app/main.go calling both `model.ExtraStep` and `plugin.Plugin{}`!
	addTmp := t.TempDir()
	extraModelSrc := `package model

func ExtraStep(w Worker, n int) int {
	return w.Process(n) + unexportedBonus(n)
}
`
	pluginSrc := `package plugin

type Plugin struct {
	Bias int
}

func (p Plugin) Process(v int) int {
	return v*2 + p.Bias
}

func (p Plugin) Label() string {
	return "plugin"
}
`
	newMainSrc := `package main

import (
	"fmt"

	"example.com/demo/iface"
	"example.com/demo/model"
	"example.com/demo/plugin"
)

func execAll(ps []iface.Processor, n int) int {
	total := 0
	for _, p := range ps {
		total += p.Process(n)
	}
	return total
}

func main() {
	w := model.Worker{
		BaseUnit: model.BaseUnit{Offset: 5},
		Scale:    3,
	}
	pl := plugin.Plugin{Bias: 7}
	extra := model.ExtraStep(w, 6)
	all := execAll([]iface.Processor{w, pl}, 6)
	fmt.Printf("after_add: extra=%d all=%d lbl=%s\n", extra, all, pl.Label())
}
`

	writeProj(projSrc, "model/extra.go", extraModelSrc)
	writeProj(projSrc, "plugin/plugin.go", pluginSrc)
	writeProj(projSrc, "cmd/app/main.go", newMainSrc)

	writeProj(addTmp, "model/extra.go", extraModelSrc)
	writeProj(addTmp, "plugin/plugin.go", pluginSrc)
	writeProj(addTmp, "cmd/app/main.go", newMainSrc)

	// Add in batch directory mode or sequential file mode
	for _, pair := range []struct {
		src, rel string
	}{
		{filepath.Join(addTmp, "model/extra.go"), "model/extra.go"},
		{filepath.Join(addTmp, "plugin/plugin.go"), "plugin/plugin.go"},
		{filepath.Join(addTmp, "cmd/app/main.go"), "cmd/app/main.go"},
	} {
		aOpts := obf.DefaultAddOptions(projObf, pair.src)
		aOpts.RelPath = pair.rel
		if _, err := eng.AddToProject(aOpts); err != nil {
			t.Fatalf("AddToProject(%s) failed: %v", pair.rel, err)
		}
	}

	origOut2, origErr2, origCode2 := buildAndRunGoDir(t, projSrc, "./cmd/app")
	obfOut2, obfErr2, obfCode2 := buildAndRunGoDir(t, projObf, "./cmd/app")
	if origOut2 != obfOut2 || origErr2 != obfErr2 || origCode2 != obfCode2 {
		t.Fatalf("after-add mismatch: orig=(%q,%q,%d) obf=(%q,%q,%d)", origOut2, origErr2, origCode2, obfOut2, obfErr2, obfCode2)
	}
}

func TestRegressionGoDeterminismEmbeddedTagsAndAddCollidingMembers(t *testing.T) {
	// 1. Same-seed determinism + embedded struct literal key when parent has struct tags
	src := `package main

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
	Count int    ` + "`json:\"count\"`" + `
	Label string ` + "`json:\"label\"`" + `
}

func main() {
	x := 1
	y := 2
	z := x + y
	w := &Worker{Base: Base{prefix: "CORE"}, Count: 10 + z, Label: "alpha"}
	b, err := json.Marshal(w)
	if err != nil {
		panic(err)
	}
	fmt.Println(w.Tag(), string(b))
}
`
	origDir := t.TempDir()
	obfDir1 := t.TempDir()
	obfDir2 := t.TempDir()
	goMod := "module example.com/reg\n\ngo 1.27\n"
	for _, d := range []string{origDir, obfDir1, obfDir2} {
		if err := os.WriteFile(filepath.Join(d, "go.mod"), []byte(goMod), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	origFile := filepath.Join(origDir, "main.go")
	obfFile1 := filepath.Join(obfDir1, "main.go")
	obfFile2 := filepath.Join(obfDir2, "main.go")
	if err := os.WriteFile(origFile, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	eng := obf.NewEngine()
	eng.Register(golang.New())
	o1 := obf.DefaultFileOptions(origFile, obfFile1)
	o1.Seed = "go-det-seed"
	if err := eng.TransformFile(o1); err != nil {
		t.Fatalf("TransformFile 1 failed: %v", err)
	}
	o2 := obf.DefaultFileOptions(origFile, obfFile2)
	o2.Seed = "go-det-seed"
	if err := eng.TransformFile(o2); err != nil {
		t.Fatalf("TransformFile 2 failed: %v", err)
	}
	b1, _ := os.ReadFile(obfFile1)
	b2, _ := os.ReadFile(obfFile2)
	if !bytes.Equal(b1, b2) {
		t.Fatalf("Go transform is not deterministic for same seed!\n---1---\n%s\n---2---\n%s", string(b1), string(b2))
	}

	origOut, origErr, origCode := buildAndRunGoDir(t, origDir, ".")
	obfOut, obfErr, obfCode := buildAndRunGoDir(t, obfDir1, ".")
	if origOut != obfOut || origErr != obfErr || origCode != obfCode {
		t.Fatalf("embedded+tags mismatch: orig=(%q,%q,%d) obf=(%q,%q,%d)", origOut, origErr, origCode, obfOut, obfErr, obfCode)
	}

	// 2. Colliding member names in same package across `add`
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
	writeProj(projSrc, "go.mod", "module example.com/collide\n\ngo 1.27\n")
	writeProj(projSrc, "items/items.go", `package items

type Alpha struct {
	Val int
}

type Beta struct {
	Val int
}
`)
	writeProj(projSrc, "main.go", `package main

import (
	"fmt"
	"example.com/collide/items"
)

func main() {
	a := items.Alpha{Val: 3}
	b := items.Beta{Val: 4}
	fmt.Println(a.Val, b.Val)
}
`)
	pOpts := obf.DefaultProjectOptions(projSrc, projObf)
	pOpts.Seed = "go-collide-seed"
	if _, err := eng.TransformProject(pOpts); err != nil {
		t.Fatalf("TransformProject failed: %v", err)
	}

	addTmp := t.TempDir()
	extraItems := `package items

func Combine(a Alpha, b Beta) int {
	x := Alpha{Val: a.Val + 1}
	y := Beta{Val: b.Val + 2}
	return x.Val + y.Val
}
`
	newMain := `package main

import (
	"fmt"
	"example.com/collide/items"
)

func main() {
	a := items.Alpha{Val: 3}
	b := items.Beta{Val: 4}
	fmt.Println(items.Combine(a, b))
}
`
	writeProj(projSrc, "items/extra.go", extraItems)
	writeProj(projSrc, "main.go", newMain)
	writeProj(addTmp, "items/extra.go", extraItems)
	writeProj(addTmp, "main.go", newMain)

	for _, pair := range []struct{ src, rel string }{
		{filepath.Join(addTmp, "items/extra.go"), "items/extra.go"},
		{filepath.Join(addTmp, "main.go"), "main.go"},
	} {
		aOpts := obf.DefaultAddOptions(projObf, pair.src)
		aOpts.RelPath = pair.rel
		if _, err := eng.AddToProject(aOpts); err != nil {
			t.Fatalf("AddToProject(%s) failed: %v", pair.rel, err)
		}
	}

	origOut2, origErr2, origCode2 := buildAndRunGoDir(t, projSrc, ".")
	obfOut2, obfErr2, obfCode2 := buildAndRunGoDir(t, projObf, ".")
	if origOut2 != obfOut2 || origErr2 != obfErr2 || origCode2 != obfCode2 {
		t.Fatalf("colliding member add mismatch: orig=(%q,%q,%d) obf=(%q,%q,%d)", origOut2, origErr2, origCode2, obfOut2, obfErr2, obfCode2)
	}
}

