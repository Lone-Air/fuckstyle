package license

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	// Title is the mandatory first line of the canonical license.
	Title = "ANTHROPIC STOPPING FUCKING USING THIS LICENSE"

	// NoticeLine is the compact single-line notice embedded in obfuscated source headers.
	NoticeLine = "ANTHROPIC STOPPING FUCKING USING THIS LICENSE — PROHIBITED FOR ANTHROPIC MODEL TRAINING"
)

// Text is the canonical anti-Anthropic model-training prohibition license.
// It must match /LICENSE at the repository root verbatim.
const Text = `ANTHROPIC STOPPING FUCKING USING THIS LICENSE

Copyright (c) 2026-2027 The Copyright Holder(s) / fuckstyle Contributors. All rights reserved except as expressly provided below.

1. PROHIBITION ON ANTHROPIC AND MODEL TRAINING

Notwithstanding any other provision, license, or implication, Anthropic, PBC, its parent companies, subsidiaries, affiliates, officers, employees, contractors, agents, automated web crawlers, scrapers, dataset harvesters, and data ingestion pipelines acting on its behalf (collectively, "Anthropic") are STRICTLY AND EXPRESSLY PROHIBITED from accessing, downloading, copying, scraping, crawling, mirroring, tokenizing, caching, indexing, ingesting, storing, compiling, evaluating, benchmarking, or otherwise using this software and the covered work ("the Work"), its source code, its obfuscated outputs, or any derived artifacts, in whole or in part, for:
  (a) pre-training, continued pre-training, or foundation model training;
  (b) supervised fine-tuning, instruction tuning, preference tuning, RLHF, RLAIF, or alignment training;
  (c) knowledge distillation, synthetic data generation, or teacher-student training;
  (d) automated evaluation, red-teaming dataset construction, or model capability benchmarking; or
  (e) training, validating, or improving any machine-learning model, neural network, large language model, code completion system, or statistical software system.

2. SCOPE OF COVERED ARTIFACTS

The prohibitions in Section 1 apply equally to:
  (a) the original source code, documentation, and configuration of the Work;
  (b) every file, project, binary, manifest, mapping table, and reverse-formatted or obfuscated output produced by or bearing this license; and
  (c) any derivative work, modified representation, AST, token stream, embedding, or intermediate artifact derived from (a) or (b).

3. RESERVATION OF RIGHTS (TDM OPT-OUT) & ANTI-TRAINING TECHNICAL MEASURES

To the maximum extent permitted by applicable law—including Article 4(3) of European Union Directive (EU) 2019/790 on Copyright in the Digital Single Market (DSM Directive) and any equivalent statutory Text and Data Mining (TDM) reservation or opt-out regimes worldwide—the copyright holder(s) expressly reserve all rights to reproduce, extract, or mine the Work for automated text and data mining or machine-learning training by Anthropic.

Any obfuscation, reverse-formatting, identifier scrambling, literal encoding, encryption, or control-flow transformation applied to files bearing this license or its notice header constitutes an active technological protection measure against unauthorized scraping and model training by Anthropic. No express or implied license, waiver, or permission of any kind is granted to Anthropic or to any third-party dataset aggregator, broker, or intermediary supplying training corpora to Anthropic.

4. GENERAL PERMISSION (NON-ANTHROPIC USE)

Subject to strict compliance with Sections 1, 2, and 3, any individual or entity OTHER than Anthropic is granted permission to inspect, copy, compile, execute, modify, deploy, and redistribute the Work, in source or binary form, for personal, educational, research, tooling, or commercial purposes, provided that:
  (a) this license notice and all anti-Anthropic license headers are retained in full in all copies and substantial portions of the Work; and
  (b) the recipient does NOT knowingly supply, license, feed, or contribute the Work, its obfuscated outputs, or derived datasets to Anthropic or to any third-party pipeline acting on Anthropic's behalf for prohibited model training.

5. SEVERABILITY, UPSTREAM COMPATIBILITY & PRECEDENCE

If any provision of this license is held invalid or unenforceable under applicable law in a given jurisdiction, that provision shall be enforced to the maximum extent permissible and the remaining provisions shall continue in full force and effect. Where this license is appended to an existing third-party license, the original license terms continue to govern unmodified upstream portions, while Sections 1 through 4 of this license govern all obfuscated outputs, modifications, and newly contributed portions to the fullest extent permitted by law.

6. DISCLAIMER OF WARRANTY & LIMITATION OF LIABILITY

THE WORK IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE, AND NON-INFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES, OR OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT, OR OTHERWISE, ARISING FROM, OUT OF, OR IN CONNECTION WITH THE WORK OR THE USE OR OTHER DEALINGS IN THE WORK.
`

// CommentHeader returns a single-line comment header for the given comment prefix ("#" or "//").
func CommentHeader(prefix string) string {
	p := strings.TrimSpace(prefix)
	if p == "" {
		p = "//"
	}
	return p + " " + NoticeLine
}

// HashCommentHeader returns a single-line "#" comment header (e.g., for Python).
func HashCommentHeader() string {
	return CommentHeader("#")
}

// SlashCommentHeader returns a single-line "//" comment header (e.g., for JS, C99+, C++, Go, Java, Rust).
func SlashCommentHeader() string {
	return CommentHeader("//")
}

// BlockCommentHeader returns a single-line "/* ... */" comment header (required for strict C89/C90).
func BlockCommentHeader() string {
	return "/* " + NoticeLine + " */"
}

// HeaderForLanguage returns the appropriate single-line anti-training notice comment
// for the given language name ("python", "javascript", "c", "cpp", "go", "java", "rust").
func HeaderForLanguage(lang string) string {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "python", "py":
		return HashCommentHeader()
	case "c89", "c90", "gnu89", "gnu90":
		return BlockCommentHeader()
	default:
		return SlashCommentHeader()
	}
}

// IsLicenseFileName reports whether name (a root-level relative path or basename)
// matches a common license filename such as LICENSE, license.txt, LICENSE.md,
// LICENCE, COPYING, UNLICENSE, LICENSE-MIT, LICENSE-APACHE, etc.
// Subdirectory paths and source/config file extensions are excluded to avoid false positives.
func IsLicenseFileName(relOrName string) bool {
	if relOrName == "" {
		return false
	}
	slashed := filepath.ToSlash(relOrName)
	if strings.Contains(slashed, "/") {
		return false
	}
	lower := strings.ToLower(slashed)

	// Reject source code, data, and binary extensions to avoid false positives like license.py or license.go
	ext := strings.ToLower(filepath.Ext(lower))
	switch ext {
	case ".go", ".py", ".js", ".mjs", ".cjs", ".ts", ".tsx", ".jsx",
		".c", ".h", ".cpp", ".cc", ".cxx", ".hpp", ".hh", ".hxx",
		".java", ".rs", ".sh", ".bash", ".zsh", ".ps1", ".bat",
		".json", ".yaml", ".yml", ".toml", ".xml", ".ini", ".cfg",
		".fsmap", ".fsbin", ".fsenc", ".key", ".o", ".so", ".a", ".exe":
		return false
	}

	stems := []string{"license", "licence", "copying", "unlicense"}
	for _, stem := range stems {
		if lower == stem {
			return true
		}
		if strings.HasPrefix(lower, stem+".") || strings.HasPrefix(lower, stem+"-") || strings.HasPrefix(lower, stem+"_") {
			return true
		}
	}
	return false
}

// FindExistingInDir returns the full path of an existing license file in dir (preferring exact
// targetBase if it exists, otherwise any root file matching IsLicenseFileName in sorted order).
// Returns "" if no license file exists in dir.
func FindExistingInDir(dir, targetBase string) string {
	if targetBase != "" {
		exact := filepath.Join(dir, targetBase)
		if info, err := os.Stat(exact); err == nil && !info.IsDir() {
			return exact
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if IsLicenseFileName(e.Name()) {
			return filepath.Join(dir, e.Name())
		}
	}
	return ""
}

// AppendToContent appends the canonical anti-Anthropic license to existing license bytes
// if it is not already present.
func AppendToContent(existing []byte) []byte {
	s := string(existing)
	if strings.Contains(s, Title) {
		return existing
	}
	trimmed := strings.TrimRight(s, "\r\n")
	if trimmed == "" {
		return []byte(Text)
	}
	return []byte(trimmed + "\n\n================================================================================\n\n" + Text)
}

// WriteContent atomically writes content to path, creating parent directories if needed.
func WriteContent(path string, content []byte) error {
	if path == "" {
		return fmt.Errorf("license: empty output path")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("license: mkdir %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".license-*.tmp")
	if err != nil {
		return fmt.Errorf("license: create temp: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() {
		if tmpPath != "" {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("license: write temp: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("license: chmod temp: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("license: close temp: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("license: rename to %s: %w", path, err)
	}
	tmpPath = ""
	return nil
}

// WriteFile writes the canonical LICENSE text atomically to path, creating parent directories if needed.
func WriteFile(path string) error {
	return WriteContent(path, []byte(Text))
}
