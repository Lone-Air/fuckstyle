package obf

import (
	"encoding/base64"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// DeobfFileOptions configures single-file deobfuscation using a standalone mapping file.
type DeobfFileOptions struct {
	InputPath  string // Obfuscated source file path
	OutputPath string // Restored destination path (supports -in == -out safely)
	MapPath    string // Optional mapping path (defaults to <in>.fsmap)
	KeyPath    string // Optional key file path (defaults to ~/.fscfg/master.key when encrypted)
	SkipVerify bool   // If true, skip verifying input file SHA-256 against recorded OutputHash
}

// DeobfProjectOptions configures full project deobfuscation using a project manifest/mapping file.
type DeobfProjectOptions struct {
	ProjectDir string // Obfuscated project directory
	OutputDir  string // Restored output project directory
	MapPath    string // Optional custom mapping path (auto-discovers .fuckstyle/manifest.{json,fsbin})
	KeyPath    string // Optional key file path (defaults to ~/.fscfg/master.key when encrypted)
	SkipVerify bool   // If true, skip verifying obfuscated file SHA-256 hashes
}

// DeobfResult summarizes a completed deobfuscation operation.
type DeobfResult struct {
	RestoredFiles int
	CopiedAssets  int
	MapPath       string
	MapFormat     MapFormat
	WasEncrypted  bool
}

// DeobfuscateFile restores an obfuscated single source file back to its original source
// using its mapping file (JSON or binary, plaintext or AES-256-GCM encrypted).
func (e *Engine) DeobfuscateFile(opts DeobfFileOptions) (*DeobfResult, error) {
	if opts.InputPath == "" {
		return nil, fmt.Errorf("input path is required")
	}
	if opts.OutputPath == "" {
		return nil, fmt.Errorf("output path is required")
	}

	inInfo, err := os.Stat(opts.InputPath)
	if err != nil {
		return nil, fmt.Errorf("stat input %s: %w", opts.InputPath, err)
	}
	if inInfo.IsDir() {
		return nil, fmt.Errorf("input path %s is a directory (use -project or project mode)", opts.InputPath)
	}

	mapPath, err := ResolveFileMapPath(opts.InputPath, opts.MapPath)
	if err != nil {
		return nil, err
	}

	manifest, mapFmt, wasEnc, err := LoadManifestFile(mapPath, opts.KeyPath)
	if err != nil {
		return nil, err
	}
	if len(manifest.Files) == 0 {
		return nil, fmt.Errorf("mapping file %s contains no file records", mapPath)
	}

	// Pick matching FileRecord (exact basename match, or single record in file-mode map)
	baseRel := NormalizeRelPath(filepath.Base(opts.InputPath))
	rec, ok := manifest.Files[baseRel]
	if !ok {
		if len(manifest.Files) == 1 {
			for _, only := range manifest.Files {
				rec = only
				ok = true
			}
		} else {
			// Match by OutputHash of input file if basename changed
			obfBytes, readErr := os.ReadFile(opts.InputPath)
			if readErr == nil {
				inHash := SHA256Hex(obfBytes)
				for _, cand := range manifest.Files {
					if cand.OutputHash == inHash {
						rec = cand
						ok = true
						break
					}
				}
			}
		}
	}
	if !ok {
		return nil, fmt.Errorf("mapping file %s has no matching record for %s", mapPath, opts.InputPath)
	}
	if len(rec.OriginalZlib) == 0 {
		return nil, fmt.Errorf("mapping file %s does not contain recovery data for %s", mapPath, rec.RelPath)
	}

	if !opts.SkipVerify && rec.OutputHash != "" {
		obfBytes, err := os.ReadFile(opts.InputPath)
		if err != nil {
			return nil, fmt.Errorf("read obfuscated file %s: %w", opts.InputPath, err)
		}
		if gotHash := SHA256Hex(obfBytes); gotHash != rec.OutputHash {
			return nil, fmt.Errorf("obfuscated file %s hash mismatch (got %s, map expects %s; pass -no-verify to force)",
				opts.InputPath, gotHash[:12], rec.OutputHash[:12])
		}
	}

	restored, err := DecompressSource(rec.OriginalZlib)
	if err != nil {
		return nil, fmt.Errorf("decompress recovery data for %s: %w", rec.RelPath, err)
	}
	if rec.SourceHash != "" {
		if gotSrc := SHA256Hex(restored); gotSrc != rec.SourceHash {
			return nil, fmt.Errorf("restored source integrity mismatch for %s (corrupted recovery data)", rec.RelPath)
		}
	}

	if err := writeFileAtomic(opts.OutputPath, restored, inInfo.Mode().Perm()); err != nil {
		return nil, fmt.Errorf("write restored file %s: %w", opts.OutputPath, err)
	}

	return &DeobfResult{
		RestoredFiles: 1,
		MapPath:       mapPath,
		MapFormat:     mapFmt,
		WasEncrypted:  wasEnc,
	}, nil
}

// DeobfuscateProject restores an entire obfuscated project (including files added via `add`)
// back to its original unobfuscated state atomically.
func (e *Engine) DeobfuscateProject(opts DeobfProjectOptions) (*DeobfResult, error) {
	if opts.ProjectDir == "" || opts.OutputDir == "" {
		return nil, fmt.Errorf("project and output directories are required")
	}

	absProj, absOut, _, evalOut, err := validateProjectDirs(opts.ProjectDir, opts.OutputDir)
	if err != nil {
		return nil, err
	}

	mapPath, err := ResolveProjectMapPath(absProj, opts.MapPath)
	if err != nil {
		return nil, err
	}
	absMapPath, _ := filepath.Abs(mapPath)

	manifest, mapFmt, wasEnc, err := LoadManifestFile(mapPath, opts.KeyPath)
	if err != nil {
		return nil, err
	}
	if len(manifest.Files) == 0 {
		return nil, fmt.Errorf("mapping file %s contains no file records", mapPath)
	}

	// Stage all restored code files in memory before writing anything to OutputDir
	type stagedFile struct {
		rel  string
		data []byte
		mode fs.FileMode
	}

	fileKeys := make([]string, 0, len(manifest.Files))
	for k := range manifest.Files {
		fileKeys = append(fileKeys, k)
	}
	slices.Sort(fileKeys)

	restoredCode := make([]stagedFile, 0, len(fileKeys))
	codeSet := make(map[string]bool, len(fileKeys))

	for _, rel := range fileKeys {
		rec := manifest.Files[rel]
		if err := validateTargetRelPath(rel); err != nil {
			return nil, fmt.Errorf("unsafe path in manifest %q: %w", rel, err)
		}
		if len(rec.OriginalZlib) == 0 {
			return nil, fmt.Errorf("mapping file %s lacks recovery data for %s", mapPath, rel)
		}

		obfPath := filepath.Join(absProj, filepath.FromSlash(rel))
		mode := fs.FileMode(0o644)
		if info, statErr := os.Stat(obfPath); statErr == nil {
			mode = info.Mode().Perm()
			if !opts.SkipVerify && rec.OutputHash != "" {
				obfBytes, readErr := os.ReadFile(obfPath)
				if readErr != nil {
					return nil, fmt.Errorf("read obfuscated file %s: %w", obfPath, readErr)
				}
				if got := SHA256Hex(obfBytes); got != rec.OutputHash {
					return nil, fmt.Errorf("obfuscated file %s hash mismatch (got %s, map expects %s; pass -no-verify to force)",
						rel, got[:12], rec.OutputHash[:12])
				}
			}
		} else if !opts.SkipVerify {
			return nil, fmt.Errorf("expected obfuscated file %s missing in project (pass -no-verify to restore from map anyway)", rel)
		}

		origBytes, err := DecompressSource(rec.OriginalZlib)
		if err != nil {
			return nil, fmt.Errorf("decompress recovery data for %s: %w", rel, err)
		}
		if rec.SourceHash != "" {
			if gotSrc := SHA256Hex(origBytes); gotSrc != rec.SourceHash {
				return nil, fmt.Errorf("restored source integrity mismatch for %s", rel)
			}
		}
		restoredCode = append(restoredCode, stagedFile{rel: rel, data: origBytes, mode: mode})
		codeSet[rel] = true
	}

	// Collect non-code assets from ProjectDir (excluding .fuckstyle/, map file, and generated LICENSE)
	var copiedAssets []stagedFile
	origHadLicense := manifest.Metadata["orig_had_license"] == "true"
	origLicRel := manifest.Metadata["orig_license_rel"]
	if origLicRel == "" {
		origLicRel = "LICENSE"
	}
	origLicB64 := manifest.Metadata["orig_license_zlib_b64"]

	err = filepath.WalkDir(absProj, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if p == absProj {
			return nil
		}
		if p == absOut {
			return filepath.SkipDir
		}
		if evalP, evalErr := filepath.EvalSymlinks(p); evalErr == nil && evalOut != "" && evalP == evalOut {
			return filepath.SkipDir
		}
		relNative, err := filepath.Rel(absProj, p)
		if err != nil {
			return err
		}
		rel := NormalizeRelPath(relNative)
		if rel == ManifestDir || strings.HasPrefix(rel, ManifestDir+"/") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if absP, _ := filepath.Abs(p); absP == absMapPath {
			return nil
		}
		if codeSet[rel] {
			return nil
		}
		if rel == "LICENSE" && manifest.LicenseEnforced && (!origHadLicense || origLicRel != "LICENSE") {
			// Skip auto-generated anti-Anthropic LICENSE that did not exist in original project
			return nil
		}
		info, err := os.Stat(p)
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		copiedAssets = append(copiedAssets, stagedFile{rel: rel, data: raw, mode: info.Mode().Perm()})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk obfuscated project %s: %w", absProj, err)
	}

	// If original project had its own license file (LICENSE, license.txt, etc.) overwritten or appended, restore it bit-for-bit!
	if origHadLicense && origLicB64 != "" {
		zBytes, decErr := base64.StdEncoding.DecodeString(origLicB64)
		if decErr == nil {
			if origLic, uErr := DecompressSource(zBytes); uErr == nil {
				replaced := false
				for idx := range copiedAssets {
					if copiedAssets[idx].rel == origLicRel {
						copiedAssets[idx].data = origLic
						replaced = true
						break
					}
				}
				if !replaced {
					copiedAssets = append(copiedAssets, stagedFile{rel: origLicRel, data: origLic, mode: 0o644})
				}
			}
		}
	}

	// Commit phase
	if err := os.MkdirAll(absOut, 0o755); err != nil {
		return nil, fmt.Errorf("create output dir %s: %w", absOut, err)
	}
	for _, af := range copiedAssets {
		dst := filepath.Join(absOut, filepath.FromSlash(af.rel))
		if err := writeFileAtomic(dst, af.data, af.mode); err != nil {
			return nil, fmt.Errorf("restore asset %s: %w", af.rel, err)
		}
	}
	for _, cf := range restoredCode {
		dst := filepath.Join(absOut, filepath.FromSlash(cf.rel))
		if err := writeFileAtomic(dst, cf.data, cf.mode); err != nil {
			return nil, fmt.Errorf("restore source %s: %w", cf.rel, err)
		}
	}

	return &DeobfResult{
		RestoredFiles: len(restoredCode),
		CopiedAssets:  len(copiedAssets),
		MapPath:       mapPath,
		MapFormat:     mapFmt,
		WasEncrypted:  wasEnc,
	}, nil
}
