package obf

import (
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"strings"
)

// Language identifies a supported target programming language.
type Language string

const (
	LangPython     Language = "python"
	LangJavaScript Language = "javascript"
	LangC          Language = "c"
	LangCpp        Language = "cpp"
	LangGo         Language = "go"
	LangJava       Language = "java"
	LangRust       Language = "rust"
)

// AllLanguages returns all canonical supported languages in deterministic order.
func AllLanguages() []Language {
	return []Language{LangPython, LangJavaScript, LangC, LangCpp, LangGo, LangJava, LangRust}
}

// ParseLanguage parses a CLI or config language string into a canonical Language.
func ParseLanguage(s string) (Language, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "python", "py":
		return LangPython, nil
	case "javascript", "js", "mjs", "cjs":
		return LangJavaScript, nil
	case "c", "clang":
		return LangC, nil
	case "cpp", "c++", "cxx", "cc":
		return LangCpp, nil
	case "go", "golang":
		return LangGo, nil
	case "java":
		return LangJava, nil
	case "rust", "rs":
		return LangRust, nil
	default:
		return "", fmt.Errorf("unsupported language %q", s)
	}
}

// DefaultStandard returns the default language standard for lang (or "" if N/A).
func DefaultStandard(lang Language) string {
	switch lang {
	case LangC:
		return "c11"
	case LangCpp:
		return "c++17"
	case LangJava:
		return "21"
	case LangRust:
		return "2021"
	default:
		return ""
	}
}

// NormalizeStandard validates and normalizes a standard string for lang.
// Empty string resolves to DefaultStandard(lang).
func NormalizeStandard(lang Language, raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" || s == "default" || s == "auto" {
		return DefaultStandard(lang), nil
	}
	switch lang {
	case LangC:
		switch s {
		case "c89", "iso9899:1990", "ansi":
			return "c89", nil
		case "c90":
			return "c90", nil
		case "gnu89":
			return "gnu89", nil
		case "gnu90":
			return "gnu90", nil
		case "c99", "iso9899:1999":
			return "c99", nil
		case "gnu99":
			return "gnu99", nil
		case "c11", "iso9899:2011":
			return "c11", nil
		case "gnu11":
			return "gnu11", nil
		case "c17", "c18", "iso9899:2017", "iso9899:2018":
			return "c17", nil
		case "gnu17", "gnu18":
			return "gnu17", nil
		case "c23", "c2x", "iso9899:2024":
			return "c23", nil
		case "gnu23", "gnu2x":
			return "gnu23", nil
		default:
			return "", fmt.Errorf("unsupported C standard %q (supported: c89, c90, c99, c11, c17, c23, gnu89..gnu23)", raw)
		}
	case LangCpp:
		s = strings.ReplaceAll(s, "cpp", "c++")
		switch s {
		case "c++98":
			return "c++98", nil
		case "c++03":
			return "c++03", nil
		case "gnu++98":
			return "gnu++98", nil
		case "gnu++03":
			return "gnu++03", nil
		case "c++11", "c++0x":
			return "c++11", nil
		case "gnu++11", "gnu++0x":
			return "gnu++11", nil
		case "c++14", "c++1y":
			return "c++14", nil
		case "gnu++14", "gnu++1y":
			return "gnu++14", nil
		case "c++17", "c++1z":
			return "c++17", nil
		case "gnu++17", "gnu++1z":
			return "gnu++17", nil
		case "c++20", "c++2a":
			return "c++20", nil
		case "gnu++20", "gnu++2a":
			return "gnu++20", nil
		case "c++23", "c++2b":
			return "c++23", nil
		case "gnu++23", "gnu++2b":
			return "gnu++23", nil
		case "c++26", "c++2c":
			return "c++26", nil
		case "gnu++26", "gnu++2c":
			return "gnu++26", nil
		default:
			return "", fmt.Errorf("unsupported C++ standard %q (supported: c++98, c++03, c++11, c++14, c++17, c++20, c++23, c++26, gnu++*)", raw)
		}
	case LangRust:
		s = strings.TrimPrefix(s, "rust")
		s = strings.TrimPrefix(s, "edition")
		switch s {
		case "2015", "2018", "2021", "2024":
			return s, nil
		default:
			return "", fmt.Errorf("unsupported Rust edition %q (supported: 2015, 2018, 2021, 2024)", raw)
		}
	case LangJava:
		s = strings.TrimPrefix(s, "java")
		s = strings.TrimPrefix(s, "jdk")
		switch s {
		case "8", "11", "17", "21", "25":
			return s, nil
		default:
			return "", fmt.Errorf("unsupported Java release %q (supported: 8, 11, 17, 21, 25)", raw)
		}
	default:
		return s, nil
	}
}

// InferStandardLanguage infers which Language a standard token (like "c99", "c++20", "rust2024", "java17") belongs to.
func InferStandardLanguage(token string) (Language, string, error) {
	s := strings.ToLower(strings.TrimSpace(token))
	if s == "" {
		return "", "", fmt.Errorf("empty standard specification")
	}
	if strings.HasPrefix(s, "c++") || strings.HasPrefix(s, "cpp") || strings.HasPrefix(s, "gnu++") {
		norm, err := NormalizeStandard(LangCpp, s)
		return LangCpp, norm, err
	}
	if strings.HasPrefix(s, "c8") || strings.HasPrefix(s, "c9") || strings.HasPrefix(s, "c1") || strings.HasPrefix(s, "c2") ||
		strings.HasPrefix(s, "gnu8") || strings.HasPrefix(s, "gnu9") || strings.HasPrefix(s, "gnu1") || strings.HasPrefix(s, "gnu2") ||
		strings.HasPrefix(s, "iso9899:") || s == "ansi" {
		norm, err := NormalizeStandard(LangC, s)
		return LangC, norm, err
	}
	if strings.HasPrefix(s, "rust") || strings.HasPrefix(s, "edition") || s == "2015" || s == "2018" || s == "2021" || s == "2024" {
		norm, err := NormalizeStandard(LangRust, s)
		return LangRust, norm, err
	}
	if strings.HasPrefix(s, "java") || strings.HasPrefix(s, "jdk") || s == "8" || s == "11" || s == "17" || s == "21" || s == "25" {
		norm, err := NormalizeStandard(LangJava, s)
		return LangJava, norm, err
	}
	return "", "", fmt.Errorf("unrecognized language standard %q", token)
}

// ParseStandardsSpec parses a comma-separated -std specification (e.g. "c99,c++20,rust2024")
// into a map of Language -> normalized standard.
func ParseStandardsSpec(spec string) (map[Language]string, error) {
	res := make(map[Language]string)
	if strings.TrimSpace(spec) == "" {
		return res, nil
	}
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		lang, norm, err := InferStandardLanguage(part)
		if err != nil {
			return nil, err
		}
		res[lang] = norm
	}
	return res, nil
}

// TransformOptions configures per-file transformation behavior.
type TransformOptions struct {
	Lang              Language
	RelPath           string // Relative path within project (or basename in single-file mode)
	Seed              string // Deterministic seed
	Standard          string // Optional language standard/edition (e.g. c89, c99, c11, c23, c++98, c++20, 2021, 21)
	IncludeLicense    bool   // Embed compact anti-Anthropic license comment header (default true)
	OpaqueControlFlow bool   // Enable opaque predicates / dead constructs (default true)
	EncodeLiterals    bool   // Enable string/int literal obfuscation (default true)
	Aggressive        bool   // Enable aggressive keyword/macro/unicode/builtin obfuscation (default true)
}

// DefaultTransformOptions returns TransformOptions with all protections enabled.
func DefaultTransformOptions(lang Language, relPath, seed string) TransformOptions {
	return TransformOptions{
		Lang:              lang,
		RelPath:           NormalizeRelPath(relPath),
		Seed:              seed,
		Standard:          DefaultStandard(lang),
		IncludeLicense:    true,
		OpaqueControlFlow: true,
		EncodeLiterals:    true,
		Aggressive:        true,
	}
}

// SymbolContext provides persistent cross-file symbol resolution and collision tracking.
// All keys in ModuleExports, PackageSymbols, and GlobalSymbols MUST be language-namespaced
// (e.g., "go:example.com/app/calc", "python:pkg/mod", "js:lib/helper.js", "c:global")
// to prevent cross-language collisions in polyglot projects.
type SymbolContext struct {
	Seed              string
	ProjectFiles      map[string]Language          // Normalized relPath -> Language for all project files
	Metadata          map[string]string            // Project metadata (e.g. "go_module": "example.com/app")
	ModuleExports     map[string]map[string]string // "<lang>:<module_or_pkg>" -> origSymbol -> obfSymbol
	PackageSymbols    map[string]map[string]string // "<lang>:<pkg_or_mod>" -> ALL package/module symbols -> obfSymbol
	GlobalSymbols     map[string]string            // "<lang>:<symbol>" -> obfSymbol (e.g. C external-linkage symbols; never C static)
	UsedNames         map[string]bool              // Every obfuscated identifier emitted in project
	ProjectRawSources map[string][]byte            // Transient (not persisted): raw sources available during current project/add pass
}

// NewSymbolContext allocates a fully initialized SymbolContext for the given seed.
func NewSymbolContext(seed string) *SymbolContext {
	return &SymbolContext{
		Seed:              seed,
		ProjectFiles:      make(map[string]Language),
		Metadata:          make(map[string]string),
		ModuleExports:     make(map[string]map[string]string),
		PackageSymbols:    make(map[string]map[string]string),
		GlobalSymbols:     make(map[string]string),
		UsedNames:         make(map[string]bool),
		ProjectRawSources: make(map[string][]byte),
	}
}

// EnsureInitialized guarantees all maps inside SymbolContext are non-nil.
func (c *SymbolContext) EnsureInitialized() {
	if c.ProjectFiles == nil {
		c.ProjectFiles = make(map[string]Language)
	}
	if c.Metadata == nil {
		c.Metadata = make(map[string]string)
	}
	if c.ModuleExports == nil {
		c.ModuleExports = make(map[string]map[string]string)
	}
	if c.PackageSymbols == nil {
		c.PackageSymbols = make(map[string]map[string]string)
	}
	if c.GlobalSymbols == nil {
		c.GlobalSymbols = make(map[string]string)
	}
	if c.UsedNames == nil {
		c.UsedNames = make(map[string]bool)
	}
	if c.ProjectRawSources == nil {
		c.ProjectRawSources = make(map[string][]byte)
	}
}

// Clone creates an independent deep copy of SymbolContext.
func (c *SymbolContext) Clone() *SymbolContext {
	if c == nil {
		return NewSymbolContext("")
	}
	out := NewSymbolContext(c.Seed)
	maps.Copy(out.ProjectFiles, c.ProjectFiles)
	maps.Copy(out.Metadata, c.Metadata)
	for ns, tbl := range c.ModuleExports {
		cp := make(map[string]string, len(tbl))
		maps.Copy(cp, tbl)
		out.ModuleExports[ns] = cp
	}
	for ns, tbl := range c.PackageSymbols {
		cp := make(map[string]string, len(tbl))
		maps.Copy(cp, tbl)
		out.PackageSymbols[ns] = cp
	}
	maps.Copy(out.GlobalSymbols, c.GlobalSymbols)
	maps.Copy(out.UsedNames, c.UsedNames)
	for k, v := range c.ProjectRawSources {
		if v != nil {
			cp := make([]byte, len(v))
			copy(cp, v)
			out.ProjectRawSources[k] = cp
		}
	}
	return out
}

// EnsureModuleExports returns (creating if absent) the symbol map for NamespaceKey(lang, modOrPkg).
func (c *SymbolContext) EnsureModuleExports(lang Language, modOrPkg string) map[string]string {
	c.EnsureInitialized()
	ns := NamespaceKey(lang, modOrPkg)
	m, ok := c.ModuleExports[ns]
	if !ok || m == nil {
		m = make(map[string]string)
		c.ModuleExports[ns] = m
	}
	return m
}

// EnsurePackageSymbols returns (creating if absent) the symbol map for NamespaceKey(lang, modOrPkg).
func (c *SymbolContext) EnsurePackageSymbols(lang Language, modOrPkg string) map[string]string {
	c.EnsureInitialized()
	ns := NamespaceKey(lang, modOrPkg)
	m, ok := c.PackageSymbols[ns]
	if !ok || m == nil {
		m = make(map[string]string)
		c.PackageSymbols[ns] = m
	}
	return m
}

// NamespaceKey constructs a canonical "<lang>:<key>" namespace identifier.
func NamespaceKey(lang Language, key string) string {
	prefix := string(lang) + ":"
	if strings.HasPrefix(key, prefix) {
		return key
	}
	return prefix + key
}

// ParseNamespaceKey splits a "<lang>:<key>" namespace string.
func ParseNamespaceKey(ns string) (Language, string, bool) {
	langPart, rest, ok := strings.Cut(ns, ":")
	if !ok || langPart == "" {
		return "", "", false
	}
	return Language(langPart), rest, true
}

// NormalizeRelPath converts a relative path to clean forward-slash form.
func NormalizeRelPath(p string) string {
	if p == "" {
		return ""
	}
	slashed := filepath.ToSlash(p)
	cleaned := path.Clean(slashed)
	cleaned = strings.TrimPrefix(cleaned, "./")
	if cleaned == "." {
		return ""
	}
	return cleaned
}

// Transformer is implemented by each language-specific reverse formatter and obfuscator.
type Transformer interface {
	Language() Language
	Extensions() []string
	// CollectExports inspects src at relPath and populates ctx.ModuleExports, ctx.PackageSymbols,
	// and ctx.GlobalSymbols (preserving existing entries during `add`).
	CollectExports(src []byte, relPath string, ctx *SymbolContext) error
	// Transform obfuscates src using populated ctx and returns valid, reverse-formatted code.
	Transform(src []byte, opts TransformOptions, ctx *SymbolContext) ([]byte, error)
}

// LicensePolicy determines how fuckstyle handles an existing LICENSE file.
type LicensePolicy string

const (
	LicensePolicyAsk       LicensePolicy = "ask"
	LicensePolicyOverwrite LicensePolicy = "overwrite"
	LicensePolicyKeep      LicensePolicy = "keep"
	LicensePolicyAppend    LicensePolicy = "append"
)

// ParseLicensePolicy validates a CLI -license-policy value.
func ParseLicensePolicy(raw string) (LicensePolicy, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "ask", "prompt":
		return LicensePolicyAsk, nil
	case "overwrite", "replace", "yes", "y":
		return LicensePolicyOverwrite, nil
	case "keep", "skip", "no", "n":
		return LicensePolicyKeep, nil
	case "append", "merge", "a":
		return LicensePolicyAppend, nil
	default:
		return "", fmt.Errorf("invalid license policy %q (supported: ask, overwrite, keep, append)", raw)
	}
}

// LicensePromptFunc is invoked when LicensePolicyAsk encounters an existing LICENSE file.
type LicensePromptFunc func(existingPath string) (LicensePolicy, error)

// Manifest persists project or single-file metadata, symbol tables, and lossless recovery snapshots.
type Manifest struct {
	Version         int                          `json:"version"`          // 1
	Mode            string                       `json:"mode,omitempty"`   // "project" or "file"
	ProjectSeed     string                       `json:"project_seed"`
	LicenseEnforced bool                         `json:"license_enforced"` // true unless -no-license-file
	ProjectFiles    map[string]Language          `json:"project_files"`
	Metadata        map[string]string            `json:"metadata"`
	ModuleExports   map[string]map[string]string `json:"module_exports"`
	PackageSymbols  map[string]map[string]string `json:"package_symbols"`
	GlobalSymbols   map[string]string            `json:"global_symbols"`
	UsedNames       []string                     `json:"used_names"`
	Files           map[string]FileRecord        `json:"files"` // key: normalized relative path
}

// FileRecord tracks a single processed file within a mapping/manifest file.
type FileRecord struct {
	RelPath      string   `json:"rel_path"`
	Language     Language `json:"language"`
	SourceHash   string   `json:"source_hash"`             // SHA-256 of original source
	OutputHash   string   `json:"output_hash"`             // SHA-256 of obfuscated output
	AddedAt      string   `json:"added_at"`                // RFC3339 timestamp
	OriginalZlib []byte   `json:"original_zlib,omitempty"` // zlib-compressed original source for lossless deobfuscation
}
