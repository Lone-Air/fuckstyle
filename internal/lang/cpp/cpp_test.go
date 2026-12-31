package cpp_test

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"fuckstyle/internal/lang/cpp"
	"fuckstyle/internal/license"
	"fuckstyle/internal/obf"
)

func compileAndRunCpp(t *testing.T, stdFlag, workDir string, cppFiles []string, includeDirs []string, args ...string) (stdout, stderr string, exitCode int) {
	t.Helper()
	binPath := filepath.Join(t.TempDir(), "cppapp")
	gppArgs := []string{"-std=" + stdFlag, "-Wall", "-Wextra"}
	if stdFlag == "c++98" || stdFlag == "c++03" {
		gppArgs = append(gppArgs, "-pedantic")
	}
	for _, inc := range includeDirs {
		gppArgs = append(gppArgs, "-I"+inc)
	}
	gppArgs = append(gppArgs, "-o", binPath)
	for _, f := range cppFiles {
		gppArgs = append(gppArgs, filepath.Join(workDir, f))
	}

	compileCmd := exec.Command("g++", gppArgs...)
	var compOut bytes.Buffer
	compileCmd.Stdout = &compOut
	compileCmd.Stderr = &compOut
	if err := compileCmd.Run(); err != nil {
		var dump strings.Builder
		for _, f := range cppFiles {
			b, _ := os.ReadFile(filepath.Join(workDir, f))
			dump.WriteString("--- " + f + " ---\n" + string(b) + "\n")
		}
		t.Fatalf("g++ -std=%s compile failed (%v):\n%s\nfiles:\n%s", stdFlag, err, compOut.String(), dump.String())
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

func TestCppMultiStandardsAndAggressiveMacros(t *testing.T) {
	cpp98Src := `// secret_cpp98_comment
#include <iostream>
#include <vector>
#include <string>

namespace billing {

template <typename ItemType>
class Accumulator {
public:
    Accumulator(ItemType initial) : total_val(initial) {}
    ~Accumulator() {}
    void add_item(ItemType delta) {
        total_val += delta;
    }
    ItemType current_total() const {
        return total_val;
    }
private:
    ItemType total_val;
};

}

int main() {
    std::vector<std::vector<int> > matrix;
    std::vector<int> row;
    row.push_back(10);
    row.push_back(25);
    matrix.push_back(row);

    billing::Accumulator<int> acc(5);
    for (size_t i = 0; i < matrix[0].size(); ++i) {
        acc.add_item(matrix[0][i]);
    }
    std::cout << "cpp98_total=" << acc.current_total() << "\n";
    return 0;
}
`

	cpp11Src := `/* secret_cpp11_comment */
#include <iostream>
#include <vector>
#include <algorithm>

enum class TierLevel { Basic = 1, Pro = 3 };

static int compute_score(const std::vector<int>& nums, TierLevel tier) {
    int factor = (tier == TierLevel::Pro) ? 3 : 1;
    int sum = 0;
    auto apply = [&](int v) { sum += v * factor; };
    for (auto n : nums) {
        apply(n);
    }
    return sum;
}

int main() {
    const int* empty_ptr = nullptr;
    std::vector<int> vals = {2, 4, 6};
    int score = (empty_ptr == nullptr) ? compute_score(vals, TierLevel::Pro) : 0;
    std::cout << "cpp11_score=" << score << "\n";
    return 0;
}
`

	cpp17Src := `// secret_cpp17_comment
#include <iostream>
#include <optional>
#include <utility>
#include <string>

namespace engine::core {

struct InvoiceRow {
    int units;
    int price;
    int subtotal() const { return units * price; }
};

std::optional<std::pair<int, std::string>> evaluate_batch(const InvoiceRow& row) {
    [[maybe_unused]] int sentinel = 1;
    std::string raw_tag = R"(RAW_SECRET_TAG)";
    return std::make_pair(row.subtotal() + 7, raw_tag);
}

}

int main() {
    engine::core::InvoiceRow row{4, 15};
    auto result = engine::core::evaluate_batch(row);
    if (result.has_value()) {
        auto [total, tag] = result.value();
        std::cout << "cpp17=" << total << ":" << tag << "\n";
    }
    return 0;
}
`

	cpp20Src := `// secret_cpp20_comment
#include <iostream>
#include <concepts>
#include <compare>

template <typename T>
concept IntegralLike = std::integral<T>;

consteval int compile_time_base() {
    return 100;
}

template <IntegralLike Num>
struct Meter {
    Num value;
    auto operator<=>(const Meter&) const = default;
    Num boosted(Num extra) const { return value + extra; }
};

int main() {
    Meter<int> m1{compile_time_base()};
    Meter<int> m2{120};
    bool less = (m1 < m2);
    std::cout << "cpp20=" << m1.boosted(25) << ":" << (less ? 1 : 0) << "\n";
    return 0;
}
`

	cpp23Src := `// secret_cpp23_comment
#include <iostream>
#include <string>

static int check_payload(const std::string& text) {
    if (text.contains("needle")) {
        return 42;
    }
    return 0;
}

int main() {
    std::string s = "haystack_needle_tail";
    std::cout << "cpp23=" << check_payload(s) << "\n";
    return 0;
}
`

	cases := []struct {
		std     string
		src     string
		wantOut string
		secret  string
	}{
		{"c++98", cpp98Src, "cpp98_total=40\n", "cpp98_total="},
		{"c++11", cpp11Src, "cpp11_score=36\n", "cpp11_score="},
		{"c++17", cpp17Src, "cpp17=67:RAW_SECRET_TAG\n", "RAW_SECRET_TAG"},
		{"c++20", cpp20Src, "cpp20=125:1\n", "cpp20="},
		{"c++23", cpp23Src, "cpp23=42\n", "haystack_needle_tail"},
	}

	eng := obf.NewEngine()
	eng.Register(cpp.New())

	for _, tc := range cases {
		t.Run(tc.std, func(t *testing.T) {
			origDir := t.TempDir()
			obfDir := t.TempDir()
			origFile := filepath.Join(origDir, "main.cpp")
			obfFile := filepath.Join(obfDir, "main.cpp")
			if err := os.WriteFile(origFile, []byte(tc.src), 0o644); err != nil {
				t.Fatal(err)
			}

			opts := obf.DefaultFileOptions(origFile, obfFile)
			opts.Standard = tc.std
			opts.Seed = "cpp-std-" + tc.std
			if err := eng.TransformFile(opts); err != nil {
				t.Fatalf("TransformFile(%s): %v", tc.std, err)
			}

			obfBytes, err := os.ReadFile(obfFile)
			if err != nil {
				t.Fatal(err)
			}
			obfStr := string(obfBytes)

			if !strings.HasPrefix(obfStr, license.HeaderForLanguage("cpp")) {
				t.Fatalf("missing license header")
			}
			if strings.Contains(obfStr, tc.secret) {
				t.Fatalf("%s leaked plaintext string %q:\n%s", tc.std, tc.secret, obfStr)
			}
			if !strings.Contains(obfStr, "#define ") {
				t.Fatalf("%s expected aggressive #define keyword aliases", tc.std)
			}
			lines := strings.Split(strings.TrimSpace(obfStr), "\n")
			codeLine := lines[len(lines)-1]
			if strings.Contains(codeLine, "return") || strings.Contains(codeLine, "{") || strings.Contains(codeLine, "}") {
				t.Fatalf("%s code body still contains raw keywords/braces:\n%s", tc.std, codeLine)
			}

			origOut, origErr, origCode := compileAndRunCpp(t, tc.std, origDir, []string{"main.cpp"}, nil)
			obfOut, obfErr, obfCode := compileAndRunCpp(t, tc.std, obfDir, []string{"main.cpp"}, nil)
			if origOut != tc.wantOut || origOut != obfOut || origErr != obfErr || origCode != obfCode {
				t.Fatalf("%s mismatch:\norig=(%d,%q,%q)\nobf=(%d,%q,%q)\nwant=%q",
					tc.std, origCode, origOut, origErr, obfCode, obfOut, obfErr, tc.wantOut)
			}
		})
	}
}

func TestMultiFileCppProjectAndDynamicAdd(t *testing.T) {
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

	writeFile(projSrc, "include/ledger.hpp", `#ifndef LEDGER_HPP
#define LEDGER_HPP

#include <string>

namespace finance {

class Account {
public:
    Account(std::string owner, int initial);
    void deposit(int amount);
    int balance() const;
    std::string label() const;
private:
    std::string owner_name;
    int current_balance;
};

int compute_fee(int base);

}

#endif
`)

	writeFile(projSrc, "src/ledger.cpp", `#include "ledger.hpp"

namespace finance {

Account::Account(std::string owner, int initial)
    : owner_name(std::move(owner)), current_balance(initial) {}

void Account::deposit(int amount) {
    current_balance += amount;
}

int Account::balance() const {
    return current_balance;
}

std::string Account::label() const {
    return owner_name;
}

int compute_fee(int base) {
    return base / 10;
}

}
`)

	writeFile(projSrc, "src/main.cpp", `#include <iostream>
#include "ledger.hpp"

int main() {
    finance::Account acct("alice", 100);
    acct.deposit(50);
    int fee = finance::compute_fee(acct.balance());
    std::cout << acct.label() << ":" << acct.balance() << ":" << fee << "\n";
    return 0;
}
`)

	eng := obf.NewEngine()
	eng.Register(cpp.New())
	pOpts := obf.DefaultProjectOptions(projSrc, projObf)
	pOpts.Standard = "c++17"
	pOpts.Seed = "cpp-proj-seed"
	if _, err := eng.TransformProject(pOpts); err != nil {
		t.Fatalf("TransformProject: %v", err)
	}

	origOut, origErr, origCode := compileAndRunCpp(t, "c++17", projSrc, []string{"src/ledger.cpp", "src/main.cpp"}, []string{filepath.Join(projSrc, "include")})
	obfOut, obfErr, obfCode := compileAndRunCpp(t, "c++17", projObf, []string{"src/ledger.cpp", "src/main.cpp"}, []string{filepath.Join(projObf, "include")})
	if origOut != obfOut || origErr != obfErr || origCode != obfCode {
		t.Fatalf("base project mismatch: orig=(%d,%q,%q) obf=(%d,%q,%q)", origCode, origOut, origErr, obfCode, obfOut, obfErr)
	}

	// Dynamic add: add bonus.hpp, bonus.cpp, and updated main.cpp!
	addDir := t.TempDir()
	bonusH := `#ifndef BONUS_HPP
#define BONUS_HPP
#include "ledger.hpp"
namespace finance {
int apply_bonus(Account& acct, int pct);
}
#endif
`
	bonusCpp := `#include "bonus.hpp"
namespace finance {
int apply_bonus(Account& acct, int pct) {
    int extra = (acct.balance() * pct) / 100;
    acct.deposit(extra);
    return acct.balance();
}
}
`
	mainV2 := `#include <iostream>
#include "ledger.hpp"
#include "bonus.hpp"
int main() {
    finance::Account acct("alice", 200);
    acct.deposit(100);
    int after = finance::apply_bonus(acct, 20);
    std::cout << acct.label() << ":" << after << ":" << finance::compute_fee(after) << "\n";
    return 0;
}
`
	writeFile(addDir, "include/bonus.hpp", bonusH)
	writeFile(addDir, "src/bonus.cpp", bonusCpp)
	writeFile(addDir, "src/main.cpp", mainV2)
	writeFile(projSrc, "include/bonus.hpp", bonusH)
	writeFile(projSrc, "src/bonus.cpp", bonusCpp)
	writeFile(projSrc, "src/main.cpp", mainV2)

	if _, err := eng.AddToProject(obf.DefaultAddOptions(projObf, addDir)); err != nil {
		t.Fatalf("AddToProject: %v", err)
	}

	origOut2, origErr2, origCode2 := compileAndRunCpp(t, "c++17", projSrc, []string{"src/ledger.cpp", "src/bonus.cpp", "src/main.cpp"}, []string{filepath.Join(projSrc, "include")})
	obfOut2, obfErr2, obfCode2 := compileAndRunCpp(t, "c++17", projObf, []string{"src/ledger.cpp", "src/bonus.cpp", "src/main.cpp"}, []string{filepath.Join(projObf, "include")})
	if origOut2 != obfOut2 || origErr2 != obfErr2 || origCode2 != obfCode2 {
		t.Fatalf("after-add mismatch: orig=(%d,%q,%q) obf=(%d,%q,%q)", origCode2, origOut2, origErr2, obfCode2, obfOut2, obfErr2)
	}
}
