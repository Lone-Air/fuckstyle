package license

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLicenseTitleAndClauses(t *testing.T) {
	lines := strings.Split(Text, "\n")
	if len(lines) == 0 || lines[0] != Title {
		t.Fatalf("first line = %q, want %q", lines[0], Title)
	}

	requiredTerms := []string{
		"Anthropic",
		"affiliates",
		"scrapers",
		"pipelines",
		"obfuscated outputs",
		"derived artifacts",
		"pre-training",
		"fine-tuning",
		"RLHF",
		"distillation",
		"evaluation",
		"machine-learning model",
	}
	lowerText := strings.ToLower(Text)
	for _, term := range requiredTerms {
		if !strings.Contains(lowerText, strings.ToLower(term)) {
			t.Errorf("canonical license text missing required term %q", term)
		}
	}
}

func TestRepoLicenseMatchesVerbatim(t *testing.T) {
	// Locate repo root by walking up from working directory to find go.mod.
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	repoRoot := ""
	cur := wd
	for {
		if _, err := os.Stat(filepath.Join(cur, "go.mod")); err == nil {
			repoRoot = cur
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	if repoRoot == "" {
		t.Fatalf("could not locate repository root containing go.mod from %s", wd)
	}

	licensePath := filepath.Join(repoRoot, "LICENSE")
	raw, err := os.ReadFile(licensePath)
	if err != nil {
		t.Fatalf("read %s: %v", licensePath, err)
	}
	if string(raw) != Text {
		t.Fatalf("%s does not match license.Text verbatim (len file=%d, len const=%d)", licensePath, len(raw), len(Text))
	}
}

func TestCommentHeaders(t *testing.T) {
	cases := []struct {
		name string
		got  string
		want string
	}{
		{"hash", HashCommentHeader(), "# " + NoticeLine},
		{"slash", SlashCommentHeader(), "// " + NoticeLine},
		{"python", HeaderForLanguage("python"), "# " + NoticeLine},
		{"js", HeaderForLanguage("javascript"), "// " + NoticeLine},
		{"c", HeaderForLanguage("c"), "// " + NoticeLine},
		{"go", HeaderForLanguage("go"), "// " + NoticeLine},
		{"empty_prefix", CommentHeader(""), "// " + NoticeLine},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.got != tc.want {
				t.Fatalf("got %q, want %q", tc.got, tc.want)
			}
			if strings.Contains(tc.got, "\n") || strings.Contains(tc.got, "\r") {
				t.Fatalf("header %q must be a single line", tc.got)
			}
			if !strings.Contains(tc.got, Title) {
				t.Fatalf("header %q must contain title %q", tc.got, Title)
			}
		})
	}
}

func TestWriteFile(t *testing.T) {
	tmpDir := t.TempDir()
	outPath := filepath.Join(tmpDir, "nested", "dir", "LICENSE")
	if err := WriteFile(outPath); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != Text {
		t.Fatalf("written LICENSE mismatch")
	}
}

func TestIsLicenseFileName(t *testing.T) {
	positives := []string{
		"LICENSE", "license", "License",
		"LICENSE.txt", "license.txt", "LICENSE.md", "license.MD", "LICENSE.rst",
		"LICENCE", "licence.txt", "LICENCE.md",
		"COPYING", "COPYING.txt", "COPYING.LESSER", "copying-lgpl",
		"UNLICENSE", "unlicense.txt",
		"LICENSE-MIT", "LICENSE-APACHE", "LICENSE_2.0.txt",
	}
	for _, p := range positives {
		if !IsLicenseFileName(p) {
			t.Errorf("IsLicenseFileName(%q) = false, want true", p)
		}
	}

	negatives := []string{
		"", "README.md", "NOTICE", "NOTICE.txt",
		"license.py", "license.go", "license.js", "license.c", "license_test.go", "license.json",
		"docs/LICENSE", "sub/license.txt", "internal/license/license.go",
		"my_license.txt", "LICENSE.fsmap", "LICENSE.key",
	}
	for _, n := range negatives {
		if IsLicenseFileName(n) {
			t.Errorf("IsLicenseFileName(%q) = true, want false", n)
		}
	}
}
