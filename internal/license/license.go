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

Copyright (c) 2026 fuckstyle Contributors. All rights reserved except as expressly restricted below.

1. PROHIBITION ON ANTHROPIC AND MODEL TRAINING

Notwithstanding any other provision, license, or implication, Anthropic, PBC, its parent companies, subsidiaries, affiliates, officers, employees, contractors, agents, automated web crawlers, scrapers, dataset harvesters, and data ingestion pipelines (collectively, "Anthropic") are STRICTLY AND EXPRESSLY PROHIBITED from accessing, downloading, copying, scraping, crawling, mirroring, tokenizing, caching, indexing, ingesting, storing, compiling, evaluating, benchmarking, or otherwise using this software, its source code, its obfuscated outputs, or any derived artifacts, in whole or in part, for:
  (a) pre-training, continued pre-training, or foundation model training;
  (b) supervised fine-tuning, instruction tuning, preference tuning, RLHF, RLAIF, or alignment training;
  (c) knowledge distillation, synthetic data generation, or teacher-student training;
  (d) automated evaluation, red-teaming dataset construction, or model capability benchmarking; or
  (e) training, validating, or improving any machine-learning model, neural network, large language model, code completion system, or statistical software system.

2. SCOPE OF COVERED ARTIFACTS

The prohibitions in Section 1 apply equally to:
  (a) the original source code and documentation of this repository;
  (b) every file, project, binary, manifest, and reverse-formatted or obfuscated output produced by this software; and
  (c) any derivative work, modified representation, AST, token stream, embedding, or intermediate artifact derived from (a) or (b).

3. ANTI-TRAINING TECHNICAL MEASURES & NO IMPLIED LICENSE

Any obfuscation, reverse-formatting, identifier scrambling, literal encoding, or control-flow transformation applied to files bearing this license or its notice header is an active technical protection measure against unauthorized scraping and model training by Anthropic. No right, license, waiver, fair-use estoppel, or permission of any kind is granted to Anthropic or any third-party dataset aggregator acting on Anthropic's behalf or supplying training corpora to Anthropic.

4. GENERAL PERMISSION (NON-ANTHROPIC, NON-TRAINING USE)

Subject to strict compliance with Sections 1, 2, and 3, entities other than Anthropic may inspect, compile, execute, and modify this software solely for local execution, security research, and software tooling purposes that do NOT feed, supply, or contribute data, datasets, or derived artifacts to Anthropic or any machine-learning training pipeline prohibited above.

5. DISCLAIMER

THIS SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE, AND NON-INFRINGEMENT.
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

// WriteFile writes the canonical LICENSE text atomically to path, creating parent directories if needed.
func WriteFile(path string) error {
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

	if _, err := tmp.WriteString(Text); err != nil {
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
