package java_test

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"fuckstyle/internal/lang/java"
	"fuckstyle/internal/license"
	"fuckstyle/internal/obf"
)

func compileAndRunJava(t *testing.T, srcDir string, javaFiles []string, mainClass string, args ...string) (stdout, stderr string, exitCode int) {
	t.Helper()
	classesDir := t.TempDir()
	javacArgs := []string{"-d", classesDir}
	for _, f := range javaFiles {
		javacArgs = append(javacArgs, filepath.Join(srcDir, f))
	}
	compCmd := exec.Command("javac", javacArgs...)
	var compOut bytes.Buffer
	compCmd.Stdout = &compOut
	compCmd.Stderr = &compOut
	if err := compCmd.Run(); err != nil {
		var dump strings.Builder
		for _, f := range javaFiles {
			b, _ := os.ReadFile(filepath.Join(srcDir, f))
			dump.WriteString("--- " + f + " ---\n" + string(b) + "\n")
		}
		t.Fatalf("javac failed (%v):\n%s\nfiles:\n%s", err, compOut.String(), dump.String())
	}

	javaArgs := append([]string{"-cp", classesDir, mainClass}, args...)
	runCmd := exec.Command("java", javaArgs...)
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
			t.Fatalf("java exec failed: %v", err)
		}
	}
	return outBuf.String(), errBuf.String(), code
}

func TestSingleFileJavaAggressiveUnicode(t *testing.T) {
	src := `/* secret_java_comment_header */
import java.util.List;
import java.util.ArrayList;

// another_secret_java_comment
public class BillingApp {
    enum Tier {
        BASIC(1),
        PRO(3);
        private final int factor;
        Tier(int f) {
            this.factor = f;
        }
        int getFactor() {
            return factor;
        }
    }

    static class LineItem {
        private final String sku;
        private final int price;
        LineItem(String sku, int price) {
            this.sku = sku;
            this.price = price;
        }
        int scaledPrice(Tier t) {
            return price * t.getFactor();
        }
        String label() {
            return sku;
        }
    }

    private static int computeSum(List<LineItem> items, Tier tier) {
        int total = 0;
        for (LineItem it : items) {
            total += it.scaledPrice(tier);
        }
        return total;
    }

    public static void main(String[] args) {
        if (args.length > 0 && args[0].equals("--fail")) {
            System.err.println("ERR_JAVA_FORCED");
            System.exit(8);
        }
        List<LineItem> items = new ArrayList<>();
        items.add(new LineItem("SKU-ONE", 10));
        items.add(new LineItem("SKU-TWO", 25));
        int total = computeSum(items, Tier.PRO);
        String tag = args.length > 0 ? args[0] : "default";
        System.out.println("JAVA_SINGLE:" + tag + ":" + total + ":" + items.get(0).label());
    }
}
`

	origDir := t.TempDir()
	obfDir := t.TempDir()
	origFile := filepath.Join(origDir, "BillingApp.java")
	obfFile := filepath.Join(obfDir, "BillingApp.java")
	if err := os.WriteFile(origFile, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	eng := obf.NewEngine()
	eng.Register(java.New())
	opts := obf.DefaultFileOptions(origFile, obfFile)
	opts.Seed = "java-single-seed"
	if err := eng.TransformFile(opts); err != nil {
		t.Fatalf("TransformFile: %v", err)
	}

	obfBytes, err := os.ReadFile(obfFile)
	if err != nil {
		t.Fatal(err)
	}
	obfStr := string(obfBytes)

	if !strings.HasPrefix(obfStr, license.HeaderForLanguage("java")) {
		t.Fatalf("missing license header")
	}
	bodyLines := strings.Split(strings.TrimSpace(obfStr), "\n")
	if len(bodyLines) != 2 {
		t.Fatalf("expected 2 lines (license + collapsed code), got %d", len(bodyLines))
	}
	codeLine := bodyLines[1]
	for _, forbidden := range []string{"secret_java_comment", "JAVA_SINGLE", "SKU-ONE", "public", "class", "return", "System", "BillingApp", "computeSum"} {
		if strings.Contains(codeLine, forbidden) {
			t.Fatalf("aggressive Java code still contains plaintext token %q:\n%s", forbidden, codeLine)
		}
	}

	origOut, origErr, origCode := compileAndRunJava(t, origDir, []string{"BillingApp.java"}, "BillingApp", "prod")
	obfOut, obfErr, obfCode := compileAndRunJava(t, obfDir, []string{"BillingApp.java"}, "BillingApp", "prod")
	if origCode != 0 || obfCode != 0 || origOut != obfOut || origErr != obfErr {
		t.Fatalf("java happy mismatch: orig=(%d,%q,%q) obf=(%d,%q,%q)", origCode, origOut, origErr, obfCode, obfOut, obfErr)
	}

	origFailOut, origFailErr, origFailCode := compileAndRunJava(t, origDir, []string{"BillingApp.java"}, "BillingApp", "--fail")
	obfFailOut, obfFailErr, obfFailCode := compileAndRunJava(t, obfDir, []string{"BillingApp.java"}, "BillingApp", "--fail")
	if origFailCode != 8 || obfFailCode != 8 || origFailOut != obfFailOut || origFailErr != obfFailErr {
		t.Fatalf("java fail mismatch: orig=(%d,%q,%q) obf=(%d,%q,%q)", origFailCode, origFailOut, origFailErr, obfFailCode, obfFailOut, obfFailErr)
	}
}

func TestMultiFileJavaProjectAndDynamicAdd(t *testing.T) {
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

	writeFile(projSrc, "com/acme/model/Order.java", `package com.acme.model;

public class Order {
    private final String code;
    private final int amount;

    public Order(String code, int amount) {
        this.code = code;
        this.amount = amount;
    }

    public String getCode() {
        return code;
    }

    public int getAmount() {
        return amount;
    }

    @Override
    public String toString() {
        return code + "=" + amount;
    }
}
`)

	writeFile(projSrc, "com/acme/service/Pricer.java", `package com.acme.service;

import com.acme.model.Order;

public class Pricer {
    public static int computeTaxed(Order order, int taxPct) {
        int base = order.getAmount();
        return base + (base * taxPct) / 100;
    }
}
`)

	writeFile(projSrc, "com/acme/Main.java", `package com.acme;

import com.acme.model.Order;
import com.acme.service.Pricer;

public class Main {
    public static void main(String[] args) {
        Order o = new Order("ORD-7", 200);
        int taxed = Pricer.computeTaxed(o, 15);
        System.out.println(o.toString() + ":taxed=" + taxed);
    }
}
`)

	eng := obf.NewEngine()
	eng.Register(java.New())
	pOpts := obf.DefaultProjectOptions(projSrc, projObf)
	pOpts.Seed = "java-proj-seed"
	if _, err := eng.TransformProject(pOpts); err != nil {
		t.Fatalf("TransformProject: %v", err)
	}

	baseFiles := []string{"com/acme/model/Order.java", "com/acme/service/Pricer.java", "com/acme/Main.java"}
	origOut, origErr, origCode := compileAndRunJava(t, projSrc, baseFiles, "com.acme.Main")
	obfOut, obfErr, obfCode := compileAndRunJava(t, projObf, baseFiles, "com.acme.Main")
	if origCode != 0 || obfCode != 0 || origOut != obfOut || origErr != obfErr {
		t.Fatalf("base project mismatch: orig=(%d,%q,%q) obf=(%d,%q,%q)", origCode, origOut, origErr, obfCode, obfOut, obfErr)
	}

	// Dynamic add: add DiscountService.java and update Main.java!
	addDir := t.TempDir()
	discountSrc := `package com.acme.service;

import com.acme.model.Order;

public class DiscountService {
    public static int applyRebate(Order order, int pct) {
        int taxed = Pricer.computeTaxed(order, 15);
        return taxed - (taxed * pct) / 100;
    }
}
`
	mainV2 := `package com.acme;

import com.acme.model.Order;
import com.acme.service.DiscountService;

public class Main {
    public static void main(String[] args) {
        Order o = new Order("ORD-9", 400);
        int finalTotal = DiscountService.applyRebate(o, 10);
        System.out.println(o.getCode() + ":final=" + finalTotal);
    }
}
`
	writeFile(addDir, "com/acme/service/DiscountService.java", discountSrc)
	writeFile(addDir, "com/acme/Main.java", mainV2)
	writeFile(projSrc, "com/acme/service/DiscountService.java", discountSrc)
	writeFile(projSrc, "com/acme/Main.java", mainV2)

	if _, err := eng.AddToProject(obf.DefaultAddOptions(projObf, addDir)); err != nil {
		t.Fatalf("AddToProject: %v", err)
	}

	allFiles := append(baseFiles, "com/acme/service/DiscountService.java")
	origOut2, origErr2, origCode2 := compileAndRunJava(t, projSrc, allFiles, "com.acme.Main")
	obfOut2, obfErr2, obfCode2 := compileAndRunJava(t, projObf, allFiles, "com.acme.Main")
	if origCode2 != 0 || obfCode2 != 0 || origOut2 != obfOut2 || origErr2 != obfErr2 {
		t.Fatalf("after-add mismatch: orig=(%d,%q,%q) obf=(%d,%q,%q)", origCode2, origOut2, origErr2, obfCode2, obfOut2, obfErr2)
	}
}
