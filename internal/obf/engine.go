package obf

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"fuckstyle/internal/license"
)

// DefaultProjectExcludes lists directory/file names skipped by default during project walks.
var DefaultProjectExcludes = []string{
	".git",
	".fuckstyle",
	"node_modules",
	"__pycache__",
	".venv",
	"target",
}

// Engine orchestrates single-file, multi-file project, and dynamic add obfuscation
// via registered language Transformers.
type Engine struct {
	mu           sync.RWMutex
	transformers map[Language]Transformer
	extMap       map[string]Language
}

// NewEngine creates an empty Engine ready for Transformer registration.
func NewEngine() *Engine {
	return &Engine{
		transformers: make(map[Language]Transformer),
		extMap:       make(map[string]Language),
	}
}

// Register registers a language Transformer and its file extensions.
func (e *Engine) Register(t Transformer) {
	if t == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	lang := t.Language()
	e.transformers[lang] = t
	for _, ext := range t.Extensions() {
		norm := normalizeExt(ext)
		if norm != "" {
			e.extMap[norm] = lang
		}
	}
}

// Transformer returns the registered Transformer for lang, if present.
func (e *Engine) Transformer(lang Language) (Transformer, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	t, ok := e.transformers[lang]
	return t, ok
}

// DetectLanguage infers Language from a file path's extension.
func (e *Engine) DetectLanguage(filePath string) (Language, bool) {
	ext := normalizeExt(filepath.Ext(filePath))
	if ext == "" {
		return "", false
	}
	e.mu.RLock()
	lang, ok := e.extMap[ext]
	e.mu.RUnlock()
	if ok {
		return lang, true
	}
	switch ext {
	case ".py":
		return LangPython, true
	case ".js", ".mjs", ".cjs":
		return LangJavaScript, true
	case ".c", ".h":
		return LangC, true
	case ".cpp", ".cc", ".cxx", ".hpp", ".hh", ".hxx":
		return LangCpp, true
	case ".go":
		return LangGo, true
	case ".java":
		return LangJava, true
	case ".rs":
		return LangRust, true
	default:
		return "", false
	}
}

func normalizeExt(ext string) string {
	ext = strings.ToLower(strings.TrimSpace(ext))
	if ext == "" {
		return ""
	}
	if !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	return ext
}

// GenerateSeed generates a cryptographically random 128-bit hex seed.
func GenerateSeed() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate random seed: %w", err)
	}
	return hex.EncodeToString(buf[:]), nil
}

// FileOptions configures single-file transformation.
type FileOptions struct {
	InputPath         string
	OutputPath        string
	Lang              Language          // "" or "auto" auto-detects from InputPath
	Standard          string            // Optional language standard/edition (e.g. c89, c11, c++20, 2021)
	Seed              string            // "" generates a random 128-bit seed
	IncludeLicense    bool
	OpaqueControlFlow bool
	EncodeLiterals    bool
	Aggressive        bool
	EmitLicensePath   string            // Optional path to also write canonical LICENSE
	LicensePolicy     LicensePolicy     // How to handle existing LICENSE at EmitLicensePath (default: ask)
	LicensePrompt     LicensePromptFunc // Interactive prompt callback when LicensePolicy == ask
	MapPath           string            // Optional standalone mapping output path (default: <out>.fsmap.<fmt>[.fsenc])
	MapFormat         MapFormat         // Mapping format: "json" (default) or "bin"
	NoMap             bool              // If true, do not write a standalone mapping file
	EncryptMap        bool              // Encrypt mapping file using HKDF-SHA3-512 + AES-256-GCM
	KeyPath           string            // Optional key file path (default: ~/.fscfg/master.key; implies EncryptMap)
}

// DefaultFileOptions returns FileOptions with license headers, control-flow, literal encoding,
// aggressive mode, and standalone mapping output enabled.
func DefaultFileOptions(inPath, outPath string) FileOptions {
	return FileOptions{
		InputPath:         inPath,
		OutputPath:        outPath,
		Lang:              "auto",
		IncludeLicense:    true,
		OpaqueControlFlow: true,
		EncodeLiterals:    true,
		Aggressive:        true,
		LicensePolicy:     LicensePolicyAsk,
		MapFormat:         MapFormatJSON,
	}
}

// TransformFile obfuscates a single source file and writes the output atomically.
// It reads the full input before touching OutputPath, making -in == -out safe.
func (e *Engine) TransformFile(opts FileOptions) error {
	if opts.InputPath == "" {
		return fmt.Errorf("input path is required")
	}
	if opts.OutputPath == "" {
		return fmt.Errorf("output path is required")
	}

	lang, err := e.resolveLanguage(opts.InputPath, opts.Lang)
	if err != nil {
		return err
	}
	t, ok := e.Transformer(lang)
	if !ok {
		return fmt.Errorf("no transformer registered for language %q", lang)
	}

	info, err := os.Stat(opts.InputPath)
	if err != nil {
		return fmt.Errorf("stat input %s: %w", opts.InputPath, err)
	}
	if info.IsDir() {
		return fmt.Errorf("input path %s is a directory (use project mode)", opts.InputPath)
	}

	src, err := os.ReadFile(opts.InputPath)
	if err != nil {
		return fmt.Errorf("read input %s: %w", opts.InputPath, err)
	}

	seed := opts.Seed
	if seed == "" {
		seed, err = GenerateSeed()
		if err != nil {
			return err
		}
	}

	stdNorm, err := NormalizeStandard(lang, opts.Standard)
	if err != nil {
		return err
	}

	relPath := NormalizeRelPath(filepath.Base(opts.InputPath))
	ctx := NewSymbolContext(seed)
	ctx.ProjectFiles[relPath] = lang
	ctx.ProjectRawSources[relPath] = src
	if stdNorm != "" {
		ctx.Metadata["std:"+string(lang)] = stdNorm
	}

	if err := t.CollectExports(src, relPath, ctx); err != nil {
		return fmt.Errorf("collect exports for %s: %w", opts.InputPath, err)
	}

	txOpts := TransformOptions{
		Lang:              lang,
		RelPath:           relPath,
		Seed:              seed,
		Standard:          stdNorm,
		IncludeLicense:    opts.IncludeLicense,
		OpaqueControlFlow: opts.OpaqueControlFlow,
		EncodeLiterals:    opts.EncodeLiterals,
		Aggressive:        opts.Aggressive,
	}
	out, err := t.Transform(src, txOpts, ctx)
	if err != nil {
		return fmt.Errorf("transform %s: %w", opts.InputPath, err)
	}

	// Prepare mapping file before committing anything to disk (ensures missing key fails atomically)
	var mapPath string
	var mapManifest *Manifest
	var mapWriteOpts MapWriteOptions
	if !opts.NoMap {
		mapFmt, fErr := ParseMapFormat(string(opts.MapFormat))
		if fErr != nil {
			return fErr
		}
		if mapFmt == "" || mapFmt == MapFormatAuto {
			mapFmt = MapFormatJSON
		}
		wantEncrypt := opts.EncryptMap || opts.KeyPath != ""
		mapPath = opts.MapPath
		if mapPath == "" {
			mapPath = DefaultFileMapPath(opts.OutputPath, mapFmt, wantEncrypt)
		}
		if wantEncrypt {
			if _, kErr := LoadKeyFile(opts.KeyPath); kErr != nil {
				return fmt.Errorf("validate encryption key: %w", kErr)
			}
		}
		origZ, zErr := CompressSource(src)
		if zErr != nil {
			return fmt.Errorf("compress source for mapping: %w", zErr)
		}
		mapManifest = NewManifest(seed, opts.IncludeLicense)
		mapManifest.Mode = "file"
		outRel := NormalizeRelPath(filepath.Base(opts.OutputPath))
		mapManifest.Files[outRel] = FileRecord{
			RelPath:      outRel,
			Language:     lang,
			SourceHash:   SHA256Hex(src),
			OutputHash:   SHA256Hex(out),
			AddedAt:      time.Now().UTC().Format(time.RFC3339),
			OriginalZlib: origZ,
		}
		UpdateManifestFromContext(mapManifest, ctx)
		mapWriteOpts = MapWriteOptions{
			Format:  mapFmt,
			Encrypt: wantEncrypt,
			KeyPath: opts.KeyPath,
		}
	}

	// Resolve EmitLicensePath conflict BEFORE writing output file (checks exact path AND sibling license.* names)
	var emitLicBytes []byte
	var emitLicTarget string
	var writeEmitLic bool
	if opts.EmitLicensePath != "" {
		existingPath := license.FindExistingInDir(filepath.Dir(opts.EmitLicensePath), filepath.Base(opts.EmitLicensePath))
		if existingPath != "" {
			existingLic, readErr := os.ReadFile(existingPath)
			if readErr != nil {
				return fmt.Errorf("read existing license %s: %w", existingPath, readErr)
			}
			action, pErr := ResolveLicenseConflict(existingPath, opts.LicensePolicy, opts.LicensePrompt)
			if pErr != nil {
				return pErr
			}
			switch action {
			case LicensePolicyOverwrite:
				emitLicTarget = existingPath
				emitLicBytes = []byte(license.Text)
				writeEmitLic = true
			case LicensePolicyAppend:
				emitLicTarget = existingPath
				emitLicBytes = license.AppendToContent(existingLic)
				writeEmitLic = true
			case LicensePolicyKeep:
				writeEmitLic = false
			}
		} else {
			emitLicTarget = opts.EmitLicensePath
			emitLicBytes = []byte(license.Text)
			writeEmitLic = true
		}
	}

	if err := writeFileAtomic(opts.OutputPath, out, info.Mode().Perm()); err != nil {
		return fmt.Errorf("write output %s: %w", opts.OutputPath, err)
	}

	if !opts.NoMap && mapManifest != nil {
		if err := SaveManifestFile(mapPath, mapManifest, mapWriteOpts); err != nil {
			return fmt.Errorf("write mapping file %s: %w", mapPath, err)
		}
	}

	if writeEmitLic {
		if err := license.WriteContent(emitLicTarget, emitLicBytes); err != nil {
			return fmt.Errorf("emit license %s: %w", emitLicTarget, err)
		}
	}
	return nil
}

// ProjectOptions configures multi-file project transformation.
type ProjectOptions struct {
	InputDir          string
	OutputDir         string
	Seed              string
	Standard          string // Optional comma-separated language standards (e.g. "c99,c++20,rust2024")
	Excludes          []string
	IncludeLicense    bool
	WriteLicenseFile  bool
	LicensePolicy     LicensePolicy     // How to handle existing LICENSE in InputDir (default: ask)
	LicensePrompt     LicensePromptFunc // Interactive prompt callback when LicensePolicy == ask
	OpaqueControlFlow bool
	EncodeLiterals    bool
	Aggressive        bool
	MapPath           string    // Optional custom mapping output path (default: <out>/.fuckstyle/manifest.<fmt>[.fsenc])
	MapFormat         MapFormat // Mapping format: "json" (default) or "bin"
	EncryptMap        bool      // Encrypt mapping file using HKDF-SHA3-512 + AES-256-GCM
	KeyPath           string    // Optional key file path (default: ~/.fscfg/master.key; implies EncryptMap)
}

// DefaultProjectOptions returns ProjectOptions with all obfuscation and license protections enabled.
func DefaultProjectOptions(inDir, outDir string) ProjectOptions {
	return ProjectOptions{
		InputDir:          inDir,
		OutputDir:         outDir,
		IncludeLicense:    true,
		WriteLicenseFile:  true,
		LicensePolicy:     LicensePolicyAsk,
		OpaqueControlFlow: true,
		EncodeLiterals:    true,
		Aggressive:        true,
		MapFormat:         MapFormatJSON,
	}
}

type discoveredFile struct {
	relPath string
	absPath string
	mode    fs.FileMode
	lang    Language
	raw     []byte
}

// TransformProject obfuscates an entire directory tree atomically (staging all transforms in memory
// before writing any outputs, assets, LICENSE, or .fuckstyle/manifest.json).
func (e *Engine) TransformProject(opts ProjectOptions) (*Manifest, error) {
	if opts.InputDir == "" || opts.OutputDir == "" {
		return nil, fmt.Errorf("input and output directories are required")
	}

	absIn, absOut, evalIn, evalOut, err := validateProjectDirs(opts.InputDir, opts.OutputDir)
	if err != nil {
		return nil, err
	}

	seed := opts.Seed
	if seed == "" {
		seed, err = GenerateSeed()
		if err != nil {
			return nil, err
		}
	}

	codeFiles, assetFiles, err := e.walkProjectDir(absIn, absOut, evalIn, evalOut, "", opts.Excludes)
	if err != nil {
		return nil, err
	}

	stdMap, err := ParseStandardsSpec(opts.Standard)
	if err != nil {
		return nil, err
	}

	mapFmt, err := ParseMapFormat(string(opts.MapFormat))
	if err != nil {
		return nil, err
	}
	if mapFmt == "" || mapFmt == MapFormatAuto {
		mapFmt = MapFormatJSON
	}
	wantEncrypt := opts.EncryptMap || opts.KeyPath != ""
	if wantEncrypt {
		if _, kErr := LoadKeyFile(opts.KeyPath); kErr != nil {
			return nil, fmt.Errorf("validate encryption key: %w", kErr)
		}
	}

	// Detect existing root-level LICENSE file(s) in InputDir (LICENSE, license.txt, LICENSE.md, COPYING, etc.)
	var origLicenses []discoveredFile
	for _, af := range assetFiles {
		if license.IsLicenseFileName(af.relPath) {
			origLicenses = append(origLicenses, af)
		}
	}
	var primaryOrigLic *discoveredFile
	for idx := range origLicenses {
		if primaryOrigLic == nil || origLicenses[idx].relPath == "LICENSE" {
			primaryOrigLic = &origLicenses[idx]
		}
	}
	origLicSet := make(map[string]bool, len(origLicenses))
	for _, lf := range origLicenses {
		origLicSet[lf.relPath] = true
	}

	resolvedLicenseAction := LicensePolicyOverwrite
	licenseEnforced := opts.WriteLicenseFile
	if opts.WriteLicenseFile && primaryOrigLic != nil {
		action, pErr := ResolveLicenseConflict(primaryOrigLic.absPath, opts.LicensePolicy, opts.LicensePrompt)
		if pErr != nil {
			return nil, pErr
		}
		resolvedLicenseAction = action
		if action == LicensePolicyKeep {
			licenseEnforced = false
		}
	}

	ctx := NewSymbolContext(seed)
	ctx.Metadata["license_action"] = string(resolvedLicenseAction)
	for lang, std := range stdMap {
		ctx.Metadata["std:"+string(lang)] = std
	}
	if opts.Aggressive {
		ctx.Metadata["aggressive"] = "true"
	} else {
		ctx.Metadata["aggressive"] = "false"
	}
	for _, cf := range codeFiles {
		ctx.ProjectFiles[cf.relPath] = cf.lang
		ctx.ProjectRawSources[cf.relPath] = cf.raw
	}
	for _, af := range assetFiles {
		if af.relPath == "go.mod" {
			if mod := ParseGoModule(af.raw); mod != "" {
				ctx.Metadata["go_module"] = mod
			}
		}
	}
	if primaryOrigLic != nil {
		ctx.Metadata["orig_had_license"] = "true"
		ctx.Metadata["orig_license_rel"] = primaryOrigLic.relPath
		if zLic, zErr := CompressSource(primaryOrigLic.raw); zErr == nil {
			ctx.Metadata["orig_license_zlib_b64"] = base64.StdEncoding.EncodeToString(zLic)
		}
	}

	// Pass 1: CollectExports in deterministic sorted order.
	for _, cf := range codeFiles {
		t, ok := e.Transformer(cf.lang)
		if !ok {
			return nil, fmt.Errorf("no transformer registered for %q (file %s)", cf.lang, cf.relPath)
		}
		if err := t.CollectExports(cf.raw, cf.relPath, ctx); err != nil {
			return nil, fmt.Errorf("collect exports %s: %w", cf.relPath, err)
		}
	}

	// Pass 2: Transform every source file completely in memory before touching OutputDir.
	stagedOutputs := make(map[string][]byte, len(codeFiles))
	for _, cf := range codeFiles {
		t, _ := e.Transformer(cf.lang)
		stdForLang := ctx.Metadata["std:"+string(cf.lang)]
		if stdForLang == "" {
			stdForLang = DefaultStandard(cf.lang)
		}
		txOpts := TransformOptions{
			Lang:              cf.lang,
			RelPath:           cf.relPath,
			Seed:              seed,
			Standard:          stdForLang,
			IncludeLicense:    opts.IncludeLicense,
			OpaqueControlFlow: opts.OpaqueControlFlow,
			EncodeLiterals:    opts.EncodeLiterals,
			Aggressive:        opts.Aggressive,
		}
		out, err := t.Transform(cf.raw, txOpts, ctx)
		if err != nil {
			return nil, fmt.Errorf("transform %s: %w", cf.relPath, err)
		}
		stagedOutputs[cf.relPath] = out
	}

	// Commit phase: write assets, staged outputs, LICENSE, and manifest.
	if err := os.MkdirAll(absOut, 0o755); err != nil {
		return nil, fmt.Errorf("create output dir %s: %w", absOut, err)
	}

	for _, af := range assetFiles {
		if opts.WriteLicenseFile && origLicSet[af.relPath] {
			if resolvedLicenseAction == LicensePolicyOverwrite {
				// Overwrite replaces existing license file(s) with canonical LICENSE
				continue
			}
			if resolvedLicenseAction == LicensePolicyAppend && primaryOrigLic != nil && af.relPath == primaryOrigLic.relPath {
				// Will be written with appended anti-Anthropic terms below
				continue
			}
		}
		dst := filepath.Join(absOut, filepath.FromSlash(af.relPath))
		if err := writeFileAtomic(dst, af.raw, af.mode); err != nil {
			return nil, fmt.Errorf("copy asset %s: %w", af.relPath, err)
		}
	}

	now := time.Now().UTC().Format(time.RFC3339)
	manifest := NewManifest(seed, licenseEnforced)
	manifest.Mode = "project"
	for _, cf := range codeFiles {
		out := stagedOutputs[cf.relPath]
		origZ, zErr := CompressSource(cf.raw)
		if zErr != nil {
			return nil, fmt.Errorf("compress source %s for mapping: %w", cf.relPath, zErr)
		}
		dst := filepath.Join(absOut, filepath.FromSlash(cf.relPath))
		if err := writeFileAtomic(dst, out, cf.mode); err != nil {
			return nil, fmt.Errorf("write obfuscated file %s: %w", cf.relPath, err)
		}
		manifest.Files[cf.relPath] = FileRecord{
			RelPath:      cf.relPath,
			Language:     cf.lang,
			SourceHash:   SHA256Hex(cf.raw),
			OutputHash:   SHA256Hex(out),
			AddedAt:      now,
			OriginalZlib: origZ,
		}
	}

	if opts.WriteLicenseFile {
		switch resolvedLicenseAction {
		case LicensePolicyOverwrite:
			licDst := filepath.Join(absOut, "LICENSE")
			if err := license.WriteFile(licDst); err != nil {
				return nil, fmt.Errorf("write project LICENSE: %w", err)
			}
		case LicensePolicyAppend:
			if primaryOrigLic != nil {
				licDst := filepath.Join(absOut, filepath.FromSlash(primaryOrigLic.relPath))
				if err := license.WriteContent(licDst, license.AppendToContent(primaryOrigLic.raw)); err != nil {
					return nil, fmt.Errorf("append project %s: %w", primaryOrigLic.relPath, err)
				}
			}
		case LicensePolicyKeep:
			// Original license file(s) already copied verbatim above
		}
	}

	UpdateManifestFromContext(manifest, ctx)
	mapTarget := opts.MapPath
	if mapTarget == "" {
		mapTarget = DefaultProjectMapPath(absOut, mapFmt, wantEncrypt)
	}
	if err := SaveManifestFile(mapTarget, manifest, MapWriteOptions{
		Format:  mapFmt,
		Encrypt: wantEncrypt,
		KeyPath: opts.KeyPath,
	}); err != nil {
		return nil, err
	}
	return manifest, nil
}

// AddOptions configures dynamic file/directory addition to an already-obfuscated project.
type AddOptions struct {
	ProjectDir        string
	InputPath         string
	RelPath           string   // Optional relative path (for file) or directory prefix (for dir)
	Lang              Language // "" or "auto" auto-detects per file
	Standard          string   // Optional standard override; inherits project manifest standard if empty
	Excludes          []string
	IncludeLicense    bool
	OpaqueControlFlow bool
	EncodeLiterals    bool
	Aggressive        bool
	MapPath           string    // Optional custom mapping file path (auto-discovers .fuckstyle/manifest.{json,fsbin})
	MapFormat         MapFormat // Optional format override ("auto" preserves existing manifest format)
	EncryptMap        bool      // Encrypt mapping file (auto-preserved if existing manifest was encrypted)
	KeyPath           string    // Optional key file path (default: ~/.fscfg/master.key)
}

// DefaultAddOptions returns AddOptions with license headers, control-flow, literal encoding, and aggressive mode enabled.
func DefaultAddOptions(projectDir, inputPath string) AddOptions {
	return AddOptions{
		ProjectDir:        projectDir,
		InputPath:         inputPath,
		Lang:              "auto",
		IncludeLicense:    true,
		OpaqueControlFlow: true,
		EncodeLiterals:    true,
		Aggressive:        true,
		MapFormat:         MapFormatAuto,
	}
}

// AddToProject dynamically adds or updates files in an existing obfuscated project,
// preserving existing symbol mappings and staging all transforms in memory before committing.
func (e *Engine) AddToProject(opts AddOptions) (*Manifest, error) {
	if opts.ProjectDir == "" {
		return nil, fmt.Errorf("project directory is required")
	}
	if opts.InputPath == "" {
		return nil, fmt.Errorf("input path is required")
	}

	absProj, err := filepath.Abs(opts.ProjectDir)
	if err != nil {
		return nil, fmt.Errorf("resolve project dir: %w", err)
	}
	mapPath, err := ResolveProjectMapPath(absProj, opts.MapPath)
	if err != nil {
		return nil, err
	}
	manifest, existingFmt, wasEncrypted, err := LoadManifestFile(mapPath, opts.KeyPath)
	if err != nil {
		return nil, err
	}

	saveFmt, err := ParseMapFormat(string(opts.MapFormat))
	if err != nil {
		return nil, err
	}
	if saveFmt == "" || saveFmt == MapFormatAuto {
		saveFmt = existingFmt
		if saveFmt == "" {
			saveFmt = MapFormatJSON
		}
	}
	wantEncrypt := wasEncrypted || opts.EncryptMap || opts.KeyPath != ""

	relPrefix, err := validateRelParam(opts.RelPath)
	if err != nil {
		return nil, err
	}

	inInfo, err := os.Stat(opts.InputPath)
	if err != nil {
		return nil, fmt.Errorf("stat input %s: %w", opts.InputPath, err)
	}

	var newCodeFiles []discoveredFile
	var newAssetFiles []discoveredFile

	if !inInfo.IsDir() {
		targetRel := relPrefix
		if targetRel == "" {
			targetRel = NormalizeRelPath(filepath.Base(opts.InputPath))
		}
		if err := validateTargetRelPath(targetRel); err != nil {
			return nil, err
		}
		raw, err := os.ReadFile(opts.InputPath)
		if err != nil {
			return nil, fmt.Errorf("read input %s: %w", opts.InputPath, err)
		}

		lang, isCode, err := e.resolveAddFileLanguage(opts.InputPath, opts.Lang)
		if err != nil {
			return nil, err
		}
		df := discoveredFile{
			relPath: targetRel,
			absPath: opts.InputPath,
			mode:    inInfo.Mode().Perm(),
			lang:    lang,
			raw:     raw,
		}
		if isCode {
			newCodeFiles = append(newCodeFiles, df)
		} else {
			newAssetFiles = append(newAssetFiles, df)
		}
	} else {
		absIn, err := filepath.Abs(opts.InputPath)
		if err != nil {
			return nil, fmt.Errorf("resolve input dir: %w", err)
		}
		evalIn, err := filepath.EvalSymlinks(absIn)
		if err != nil {
			return nil, fmt.Errorf("eval symlinks %s: %w", absIn, err)
		}
		code, assets, err := e.walkProjectDir(absIn, "", evalIn, "", relPrefix, opts.Excludes)
		if err != nil {
			return nil, err
		}
		for _, cf := range code {
			if err := validateTargetRelPath(cf.relPath); err != nil {
				return nil, err
			}
		}
		for _, af := range assets {
			if err := validateTargetRelPath(af.relPath); err != nil {
				return nil, err
			}
		}
		newCodeFiles = code
		newAssetFiles = assets
	}

	stdMap, err := ParseStandardsSpec(opts.Standard)
	if err != nil {
		return nil, err
	}

	ctx := manifest.ToSymbolContext()
	for lang, std := range stdMap {
		ctx.Metadata["std:"+string(lang)] = std
	}
	aggressive := opts.Aggressive
	if ctx.Metadata["aggressive"] == "false" {
		aggressive = false
	}
	for _, cf := range newCodeFiles {
		ctx.ProjectFiles[cf.relPath] = cf.lang
		ctx.ProjectRawSources[cf.relPath] = cf.raw
	}
	for _, af := range newAssetFiles {
		if af.relPath == "go.mod" {
			if mod := ParseGoModule(af.raw); mod != "" {
				ctx.Metadata["go_module"] = mod
			}
		}
	}

	// Pass 1: CollectExports on newly added/updated files, preserving existing mappings.
	for _, cf := range newCodeFiles {
		t, ok := e.Transformer(cf.lang)
		if !ok {
			return nil, fmt.Errorf("no transformer registered for %q (file %s)", cf.lang, cf.relPath)
		}
		if err := t.CollectExports(cf.raw, cf.relPath, ctx); err != nil {
			return nil, fmt.Errorf("collect exports %s: %w", cf.relPath, err)
		}
	}

	// Pass 2: Transform newly added/updated files completely in memory.
	stagedOutputs := make(map[string][]byte, len(newCodeFiles))
	for _, cf := range newCodeFiles {
		t, _ := e.Transformer(cf.lang)
		stdForLang := ctx.Metadata["std:"+string(cf.lang)]
		if stdForLang == "" {
			stdForLang = DefaultStandard(cf.lang)
		}
		txOpts := TransformOptions{
			Lang:              cf.lang,
			RelPath:           cf.relPath,
			Seed:              ctx.Seed,
			Standard:          stdForLang,
			IncludeLicense:    opts.IncludeLicense,
			OpaqueControlFlow: opts.OpaqueControlFlow,
			EncodeLiterals:    opts.EncodeLiterals,
			Aggressive:        aggressive,
		}
		out, err := t.Transform(cf.raw, txOpts, ctx)
		if err != nil {
			return nil, fmt.Errorf("transform %s: %w", cf.relPath, err)
		}
		stagedOutputs[cf.relPath] = out
	}

	// Commit phase: write assets, staged outputs, ensure LICENSE, and atomically update manifest.
	for _, af := range newAssetFiles {
		dst := filepath.Join(absProj, filepath.FromSlash(af.relPath))
		if err := writeFileAtomic(dst, af.raw, af.mode); err != nil {
			return nil, fmt.Errorf("write asset %s: %w", af.relPath, err)
		}
	}

	now := time.Now().UTC().Format(time.RFC3339)
	for _, cf := range newCodeFiles {
		out := stagedOutputs[cf.relPath]
		origZ, zErr := CompressSource(cf.raw)
		if zErr != nil {
			return nil, fmt.Errorf("compress source %s for mapping: %w", cf.relPath, zErr)
		}
		dst := filepath.Join(absProj, filepath.FromSlash(cf.relPath))
		if err := writeFileAtomic(dst, out, cf.mode); err != nil {
			return nil, fmt.Errorf("write obfuscated file %s: %w", cf.relPath, err)
		}
		manifest.Files[cf.relPath] = FileRecord{
			RelPath:      cf.relPath,
			Language:     cf.lang,
			SourceHash:   SHA256Hex(cf.raw),
			OutputHash:   SHA256Hex(out),
			AddedAt:      now,
			OriginalZlib: origZ,
		}
	}

	if manifest.LicenseEnforced && ctx.Metadata["license_action"] != string(LicensePolicyKeep) && ctx.Metadata["license_action"] != string(LicensePolicyAppend) {
		if err := license.WriteFile(filepath.Join(absProj, "LICENSE")); err != nil {
			return nil, fmt.Errorf("ensure project LICENSE: %w", err)
		}
	}

	UpdateManifestFromContext(manifest, ctx)
	saveMapPath := mapPath
	if opts.MapPath == "" {
		// Use canonical suffix matching the resulting format + encryption state
		saveMapPath = DefaultProjectMapPath(absProj, saveFmt, wantEncrypt)
	}
	if err := SaveManifestFile(saveMapPath, manifest, MapWriteOptions{
		Format:  saveFmt,
		Encrypt: wantEncrypt,
		KeyPath: opts.KeyPath,
	}); err != nil {
		return nil, err
	}
	if saveMapPath != mapPath {
		_ = os.Remove(mapPath)
	}
	return manifest, nil
}

// ResolveLicenseConflict resolves what to do when a LICENSE file already exists.
func ResolveLicenseConflict(existingPath string, policy LicensePolicy, prompt LicensePromptFunc) (LicensePolicy, error) {
	if policy == "" {
		policy = LicensePolicyAsk
	}
	switch policy {
	case LicensePolicyOverwrite, LicensePolicyKeep, LicensePolicyAppend:
		return policy, nil
	case LicensePolicyAsk:
		if prompt == nil {
			return "", fmt.Errorf("existing LICENSE detected at %s; specify -license-policy overwrite|keep|append (or -no-license-file)", existingPath)
		}
		choice, err := prompt(existingPath)
		if err != nil {
			return "", err
		}
		if choice != LicensePolicyOverwrite && choice != LicensePolicyKeep && choice != LicensePolicyAppend {
			return "", fmt.Errorf("invalid license conflict resolution %q", choice)
		}
		return choice, nil
	default:
		return "", fmt.Errorf("unsupported license policy %q", policy)
	}
}

func (e *Engine) resolveLanguage(filePath string, explicit Language) (Language, error) {
	s := strings.TrimSpace(string(explicit))
	if s == "" || strings.EqualFold(s, "auto") {
		lang, ok := e.DetectLanguage(filePath)
		if !ok {
			return "", fmt.Errorf("cannot detect language for %s (supported: .py, .js, .mjs, .cjs, .c, .h, .cpp, .cc, .cxx, .hpp, .hh, .hxx, .go, .java, .rs)", filePath)
		}
		return lang, nil
	}
	return ParseLanguage(s)
}

func (e *Engine) resolveAddFileLanguage(filePath string, explicit Language) (Language, bool, error) {
	s := strings.TrimSpace(string(explicit))
	if s != "" && !strings.EqualFold(s, "auto") {
		lang, err := ParseLanguage(s)
		if err != nil {
			return "", false, err
		}
		if _, ok := e.Transformer(lang); !ok {
			return "", false, fmt.Errorf("no transformer registered for language %q", lang)
		}
		return lang, true, nil
	}
	lang, ok := e.DetectLanguage(filePath)
	if !ok {
		return "", false, nil
	}
	if _, hasT := e.Transformer(lang); !hasT {
		return "", false, nil
	}
	return lang, true, nil
}

func validateProjectDirs(inDir, outDir string) (absIn, absOut, evalIn, evalOut string, err error) {
	absIn, err = filepath.Abs(inDir)
	if err != nil {
		return "", "", "", "", fmt.Errorf("resolve input dir: %w", err)
	}
	absOut, err = filepath.Abs(outDir)
	if err != nil {
		return "", "", "", "", fmt.Errorf("resolve output dir: %w", err)
	}

	inInfo, err := os.Stat(absIn)
	if err != nil {
		return "", "", "", "", fmt.Errorf("stat input dir %s: %w", absIn, err)
	}
	if !inInfo.IsDir() {
		return "", "", "", "", fmt.Errorf("input path %s is not a directory", absIn)
	}

	evalIn, err = filepath.EvalSymlinks(absIn)
	if err != nil {
		return "", "", "", "", fmt.Errorf("eval symlinks %s: %w", absIn, err)
	}
	evalOut, err = evalSymlinksExisting(absOut)
	if err != nil {
		return "", "", "", "", fmt.Errorf("eval symlinks %s: %w", absOut, err)
	}

	if absIn == absOut || evalIn == evalOut {
		return "", "", "", "", fmt.Errorf("input and output directories must not be the same (%s)", outDir)
	}
	if isSubpath(absOut, absIn) || isSubpath(evalOut, evalIn) {
		return "", "", "", "", fmt.Errorf("output directory %s cannot contain input directory %s", outDir, inDir)
	}
	return absIn, absOut, evalIn, evalOut, nil
}

func evalSymlinksExisting(p string) (string, error) {
	clean := filepath.Clean(p)
	var tail []string
	cur := clean
	for {
		if _, err := os.Lstat(cur); err == nil {
			resolved, err := filepath.EvalSymlinks(cur)
			if err != nil {
				return "", err
			}
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return resolved, nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean, nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func isSubpath(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	if rel == "." || rel == ".." {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func validateRelParam(rel string) (string, error) {
	if rel == "" {
		return "", nil
	}
	if filepath.IsAbs(rel) || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "\\") {
		return "", fmt.Errorf("invalid -rel %q: must be a relative path", rel)
	}
	if hasTraversalSegment(rel) {
		return "", fmt.Errorf("invalid -rel %q: path traversal '..' is not allowed", rel)
	}
	norm := NormalizeRelPath(rel)
	if norm == "" {
		return "", nil
	}
	if norm == ManifestDir || strings.HasPrefix(norm, ManifestDir+"/") || norm == "LICENSE" {
		return "", fmt.Errorf("invalid -rel %q: cannot overwrite protected path", rel)
	}
	return norm, nil
}

func validateTargetRelPath(rel string) error {
	if rel == "" || rel == "." || rel == ".." || hasTraversalSegment(rel) {
		return fmt.Errorf("invalid target relative path %q", rel)
	}
	if filepath.IsAbs(rel) || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "\\") {
		return fmt.Errorf("invalid target relative path %q: must be relative", rel)
	}
	norm := NormalizeRelPath(rel)
	if norm == "" || norm == ManifestDir || strings.HasPrefix(norm, ManifestDir+"/") || norm == "LICENSE" {
		return fmt.Errorf("invalid target relative path %q: protected path", rel)
	}
	return nil
}

func hasTraversalSegment(p string) bool {
	slashed := strings.ReplaceAll(p, "\\", "/")
	for _, seg := range strings.Split(slashed, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func (e *Engine) walkProjectDir(absRoot, skipAbsOut, evalRoot, skipEvalOut, relPrefix string, extraExcludes []string) (codeFiles []discoveredFile, assetFiles []discoveredFile, err error) {
	err = filepath.WalkDir(absRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if p == absRoot {
			return nil
		}

		// Skip nested output directory if inside input directory.
		if skipAbsOut != "" {
			if p == skipAbsOut {
				return filepath.SkipDir
			}
			if evalP, evalErr := filepath.EvalSymlinks(p); evalErr == nil && skipEvalOut != "" && evalP == skipEvalOut {
				return filepath.SkipDir
			}
		}
		_ = evalRoot

		relNative, err := filepath.Rel(absRoot, p)
		if err != nil {
			return err
		}
		rel := NormalizeRelPath(relNative)
		if relPrefix != "" {
			rel = NormalizeRelPath(path.Join(relPrefix, rel))
		}

		if shouldExclude(d.Name(), rel, extraExcludes) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		if d.IsDir() {
			return nil
		}
		// Skip directory symlinks or non-regular files (follow file symlinks cleanly via os.Stat).
		info, err := os.Stat(p)
		if err != nil {
			return fmt.Errorf("stat %s: %w", p, err)
		}
		if info.IsDir() {
			return nil
		}

		raw, err := os.ReadFile(p)
		if err != nil {
			return fmt.Errorf("read %s: %w", p, err)
		}

		lang, ok := e.DetectLanguage(rel)
		var hasTransformer bool
		if ok {
			_, hasTransformer = e.Transformer(lang)
		}

		df := discoveredFile{
			relPath: rel,
			absPath: p,
			mode:    info.Mode().Perm(),
			lang:    lang,
			raw:     raw,
		}
		if ok && hasTransformer {
			codeFiles = append(codeFiles, df)
		} else {
			assetFiles = append(assetFiles, df)
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}

	slices.SortFunc(codeFiles, func(a, b discoveredFile) int {
		return strings.Compare(a.relPath, b.relPath)
	})
	slices.SortFunc(assetFiles, func(a, b discoveredFile) int {
		return strings.Compare(a.relPath, b.relPath)
	})
	return codeFiles, assetFiles, nil
}

func shouldExclude(name, relPath string, extraExcludes []string) bool {
	for _, ex := range DefaultProjectExcludes {
		if name == ex {
			return true
		}
	}
	for _, pat := range extraExcludes {
		pat = strings.TrimSpace(pat)
		if pat == "" {
			continue
		}
		if name == pat || relPath == pat {
			return true
		}
		if matched, _ := filepath.Match(pat, name); matched {
			return true
		}
		if matched, _ := path.Match(pat, relPath); matched {
			return true
		}
	}
	return false
}

// ParseGoModule extracts the module path from a go.mod file's contents.
func ParseGoModule(src []byte) string {
	scanner := bufio.NewScanner(bytes.NewReader(src))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		if strings.HasPrefix(line, "module") {
			rest := strings.TrimSpace(strings.TrimPrefix(line, "module"))
			if len(line) > len("module") && (line[len("module")] == ' ' || line[len("module")] == '\t') {
				if rest == "" {
					continue
				}
				if strings.HasPrefix(rest, "\"") || strings.HasPrefix(rest, "`") {
					if unq, err := strconv.Unquote(rest); err == nil {
						return strings.TrimSpace(unq)
					}
				}
				fields := strings.Fields(rest)
				if len(fields) > 0 {
					return fields[0]
				}
			}
		}
	}
	return ""
}

func writeFileAtomic(dstPath string, data []byte, mode os.FileMode) error {
	if mode == 0 {
		mode = 0o644
	}
	dir := filepath.Dir(dstPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".fuckstyle-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() {
		if tmpPath != "" {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		return err
	}
	tmpPath = ""
	return nil
}
