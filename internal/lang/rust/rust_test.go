package rust_test

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"fuckstyle/internal/lang/rust"
	"fuckstyle/internal/license"
	"fuckstyle/internal/obf"
)

func compileAndRunRust(t *testing.T, edition, srcFile string, args ...string) (stdout, stderr string, exitCode int) {
	t.Helper()
	binPath := filepath.Join(t.TempDir(), "rsapp")
	compCmd := exec.Command("rustc", "--edition="+edition, "-o", binPath, srcFile)
	var compOut bytes.Buffer
	compCmd.Stdout = &compOut
	compCmd.Stderr = &compOut
	if err := compCmd.Run(); err != nil {
		b, _ := os.ReadFile(srcFile)
		t.Fatalf("rustc --edition=%s failed (%v):\n%s\ncode:\n%s", edition, err, compOut.String(), string(b))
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
			t.Fatalf("run rust bin failed: %v", err)
		}
	}
	return outBuf.String(), errBuf.String(), code
}

func TestSingleFileRustEditionsAndAggressiveMacros(t *testing.T) {
	src := `// secret_rust_top_comment
/* outer /* nested_secret_comment */ comment */
use std::env;
use std::process;

#[derive(Debug, Clone, Copy)]
enum PricingTier {
    Standard = 1,
    Premium = 3,
}

struct LineItem<'a> {
    sku_code: &'a str,
    unit_price: i32,
    quantity: i32,
}

impl<'a> LineItem<'a> {
    fn compute_total(&self, tier: PricingTier) -> i32 {
        let factor: i32 = match tier {
            PricingTier::Standard => 1,
            PricingTier::Premium => 3,
        };
        return self.unit_price * self.quantity * factor;
    }
}

fn fib_calc(limit: i32) -> i32 {
    if limit <= 1 {
        return limit;
    }
    return fib_calc(limit - 1) + fib_calc(limit - 2);
}

fn main() {
    let args: Vec<String> = env::args().collect();
    if args.len() > 1 && args[1] == "--fail" {
        eprintln!("ERR_RUST_FORCED");
        process::exit(9);
    }
    let tag_arg = if args.len() > 1 { args[1].as_str() } else { "default_rs" };
    let item = LineItem {
        sku_code: r#"SKU-RAW-77"#,
        unit_price: 12,
        quantity: 4,
    };
    let total = item.compute_total(PricingTier::Premium);
    let fib6 = fib_calc(6);
    println!("RUST_SINGLE:{tag_arg}:{}:{total}:{fib6}", item.sku_code);
}
`

	eng := obf.NewEngine()
	eng.Register(rust.New())

	for _, edition := range []string{"2021", "2024"} {
		t.Run("edition_"+edition, func(t *testing.T) {
			origDir := t.TempDir()
			obfDir := t.TempDir()
			origFile := filepath.Join(origDir, "main.rs")
			obfFile := filepath.Join(obfDir, "main.rs")
			if err := os.WriteFile(origFile, []byte(src), 0o644); err != nil {
				t.Fatal(err)
			}

			opts := obf.DefaultFileOptions(origFile, obfFile)
			opts.Standard = edition
			opts.Seed = "rust-ed-" + edition
			if err := eng.TransformFile(opts); err != nil {
				t.Fatalf("TransformFile(%s): %v", edition, err)
			}

			obfBytes, err := os.ReadFile(obfFile)
			if err != nil {
				t.Fatal(err)
			}
			obfStr := string(obfBytes)

			if !strings.HasPrefix(obfStr, license.HeaderForLanguage("rust")) {
				t.Fatalf("missing license header")
			}
			for _, leaked := range []string{"secret_rust_top_comment", "nested_secret_comment", "RUST_SINGLE", "SKU-RAW-77", "PricingTier", "LineItem", "compute_total", "fib_calc"} {
				if strings.Contains(obfStr, leaked) {
					t.Fatalf("leaked plaintext %q in obfuscated Rust:\n%s", leaked, obfStr)
				}
			}
			if !strings.Contains(obfStr, "macro_rules!") {
				t.Fatalf("expected aggressive macro_rules! in Rust output")
			}

			origOut, origErr, origCode := compileAndRunRust(t, edition, origFile, "prod_rs")
			obfOut, obfErr, obfCode := compileAndRunRust(t, edition, obfFile, "prod_rs")
			if origCode != 0 || obfCode != 0 || origOut != obfOut || origErr != obfErr {
				t.Fatalf("edition %s happy mismatch: orig=(%d,%q,%q) obf=(%d,%q,%q)", edition, origCode, origOut, origErr, obfCode, obfOut, obfErr)
			}

			origFailOut, origFailErr, origFailCode := compileAndRunRust(t, edition, origFile, "--fail")
			obfFailOut, obfFailErr, obfFailCode := compileAndRunRust(t, edition, obfFile, "--fail")
			if origFailCode != 9 || obfFailCode != 9 || origFailOut != obfFailOut || origFailErr != obfFailErr {
				t.Fatalf("edition %s fail mismatch: orig=(%d,%q,%q) obf=(%d,%q,%q)", edition, origFailCode, origFailOut, origFailErr, obfFailCode, obfFailOut, obfFailErr)
			}
		})
	}
}

func TestMultiFileRustProjectAndDynamicAdd(t *testing.T) {
	projSrc := t.TempDir()
	projObf := t.TempDir()

	writeFile := func(dir, rel, content string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeFile(projSrc, "src/model.rs", `pub struct Order {
    pub code: String,
    pub amount: i32,
}

impl Order {
    pub fn make_order(code: &str, amount: i32) -> Self {
        return Self {
            code: code.to_string(),
            amount,
        };
    }

    pub fn taxed_total(&self, pct: i32) -> i32 {
        return self.amount + (self.amount * pct) / 100;
    }
}
`)

	writeFile(projSrc, "src/main.rs", `mod model;

use model::Order;

fn main() {
    let ord = Order::make_order("RS-01", 200);
    let total = ord.taxed_total(15);
    println!("base:{}:{}", ord.code, total);
}
`)

	eng := obf.NewEngine()
	eng.Register(rust.New())
	pOpts := obf.DefaultProjectOptions(projSrc, projObf)
	pOpts.Standard = "2021"
	pOpts.Seed = "rust-proj-seed"
	if _, err := eng.TransformProject(pOpts); err != nil {
		t.Fatalf("TransformProject: %v", err)
	}

	origOut, origErr, origCode := compileAndRunRust(t, "2021", filepath.Join(projSrc, "src/main.rs"))
	obfOut, obfErr, obfCode := compileAndRunRust(t, "2021", filepath.Join(projObf, "src/main.rs"))
	if origCode != 0 || obfCode != 0 || origOut != obfOut || origErr != obfErr {
		t.Fatalf("base rust project mismatch: orig=(%d,%q,%q) obf=(%d,%q,%q)", origCode, origOut, origErr, obfCode, obfOut, obfErr)
	}

	// Dynamic add: add src/bonus.rs referencing model::Order and update src/main.rs!
	addDir := t.TempDir()
	bonusSrc := `use crate::model::Order;

pub fn apply_rebate(ord: &Order, discount_pct: i32) -> i32 {
    let taxed = ord.taxed_total(15);
    return taxed - (taxed * discount_pct) / 100;
}
`
	mainV2 := `mod model;
mod bonus;

use model::Order;
use bonus::apply_rebate;

fn main() {
    let ord = Order::make_order("RS-02", 400);
    let final_amt = apply_rebate(&ord, 10);
    println!("added:{}:{}", ord.code, final_amt);
}
`
	writeFile(addDir, "src/bonus.rs", bonusSrc)
	writeFile(addDir, "src/main.rs", mainV2)
	writeFile(projSrc, "src/bonus.rs", bonusSrc)
	writeFile(projSrc, "src/main.rs", mainV2)

	if _, err := eng.AddToProject(obf.DefaultAddOptions(projObf, addDir)); err != nil {
		t.Fatalf("AddToProject: %v", err)
	}

	origOut2, origErr2, origCode2 := compileAndRunRust(t, "2021", filepath.Join(projSrc, "src/main.rs"))
	obfOut2, obfErr2, obfCode2 := compileAndRunRust(t, "2021", filepath.Join(projObf, "src/main.rs"))
	if origCode2 != 0 || obfCode2 != 0 || origOut2 != obfOut2 || origErr2 != obfErr2 {
		t.Fatalf("added rust project mismatch: orig=(%d,%q,%q) obf=(%d,%q,%q)", origCode2, origOut2, origErr2, obfCode2, obfOut2, obfErr2)
	}
}
