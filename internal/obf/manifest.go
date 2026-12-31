package obf

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
)

const (
	ManifestDir     = ".fuckstyle"
	ManifestFile    = "manifest.json"
	ManifestVersion = 1
)

// ManifestPath returns the path to .fuckstyle/manifest.json inside outDir.
func ManifestPath(outDir string) string {
	return filepath.Join(outDir, ManifestDir, ManifestFile)
}

// NewManifest creates an initialized Manifest with Version = 1.
func NewManifest(seed string, licenseEnforced bool) *Manifest {
	return &Manifest{
		Version:         ManifestVersion,
		ProjectSeed:     seed,
		LicenseEnforced: licenseEnforced,
		ProjectFiles:    make(map[string]Language),
		Metadata:        make(map[string]string),
		ModuleExports:   make(map[string]map[string]string),
		PackageSymbols:  make(map[string]map[string]string),
		GlobalSymbols:   make(map[string]string),
		UsedNames:       []string{},
		Files:           make(map[string]FileRecord),
	}
}

func (m *Manifest) ensureInitialized() {
	if m.ProjectFiles == nil {
		m.ProjectFiles = make(map[string]Language)
	}
	if m.Metadata == nil {
		m.Metadata = make(map[string]string)
	}
	if m.ModuleExports == nil {
		m.ModuleExports = make(map[string]map[string]string)
	}
	if m.PackageSymbols == nil {
		m.PackageSymbols = make(map[string]map[string]string)
	}
	if m.GlobalSymbols == nil {
		m.GlobalSymbols = make(map[string]string)
	}
	if m.UsedNames == nil {
		m.UsedNames = []string{}
	}
	if m.Files == nil {
		m.Files = make(map[string]FileRecord)
	}
}

// LoadManifest reads and validates <outDir>/.fuckstyle/manifest.json.
func LoadManifest(outDir string) (*Manifest, error) {
	path := ManifestPath(outDir)
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read manifest %s: %w", path, err)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("parse manifest %s: %w", path, err)
	}
	if m.Version != ManifestVersion {
		return nil, fmt.Errorf("unsupported manifest version %d in %s (want %d)", m.Version, path, ManifestVersion)
	}
	m.ensureInitialized()
	return &m, nil
}

// SaveManifest atomically writes m to <outDir>/.fuckstyle/manifest.json using CreateTemp + Rename.
func SaveManifest(outDir string, m *Manifest) error {
	if m == nil {
		return fmt.Errorf("cannot save nil manifest")
	}
	m.Version = ManifestVersion
	m.ensureInitialized()
	m.UsedNames = dedupSorted(m.UsedNames)

	dir := filepath.Join(outDir, ManifestDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create manifest dir %s: %w", dir, err)
	}

	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal manifest: %w", err)
	}
	data = append(data, '\n')

	target := ManifestPath(outDir)
	tmp, err := os.CreateTemp(dir, "manifest-*.json.tmp")
	if err != nil {
		return fmt.Errorf("create temp manifest: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() {
		if tmpPath != "" {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp manifest: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp manifest: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp manifest: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp manifest: %w", err)
	}
	if err := os.Rename(tmpPath, target); err != nil {
		return fmt.Errorf("rename temp manifest to %s: %w", target, err)
	}
	tmpPath = ""
	return nil
}

// ToSymbolContext reconstructs a SymbolContext from the persisted Manifest.
func (m *Manifest) ToSymbolContext() *SymbolContext {
	return ManifestToContext(m)
}

// ManifestToContext reconstructs a SymbolContext from a Manifest, converting UsedNames slice -> map.
func ManifestToContext(m *Manifest) *SymbolContext {
	if m == nil {
		return NewSymbolContext("")
	}
	m.ensureInitialized()
	ctx := NewSymbolContext(m.ProjectSeed)
	maps.Copy(ctx.ProjectFiles, m.ProjectFiles)
	maps.Copy(ctx.Metadata, m.Metadata)
	for ns, tbl := range m.ModuleExports {
		cp := make(map[string]string, len(tbl))
		maps.Copy(cp, tbl)
		ctx.ModuleExports[ns] = cp
	}
	for ns, tbl := range m.PackageSymbols {
		cp := make(map[string]string, len(tbl))
		maps.Copy(cp, tbl)
		ctx.PackageSymbols[ns] = cp
	}
	maps.Copy(ctx.GlobalSymbols, m.GlobalSymbols)
	for _, name := range m.UsedNames {
		if name != "" {
			ctx.UsedNames[name] = true
		}
	}
	return ctx
}

// UpdateManifestFromContext copies SymbolContext symbol tables and UsedNames back into m.
func UpdateManifestFromContext(m *Manifest, ctx *SymbolContext) {
	if m == nil || ctx == nil {
		return
	}
	m.ensureInitialized()
	ctx.EnsureInitialized()

	m.ProjectSeed = ctx.Seed
	m.ProjectFiles = make(map[string]Language, len(ctx.ProjectFiles))
	maps.Copy(m.ProjectFiles, ctx.ProjectFiles)

	m.Metadata = make(map[string]string, len(ctx.Metadata))
	maps.Copy(m.Metadata, ctx.Metadata)

	m.ModuleExports = make(map[string]map[string]string, len(ctx.ModuleExports))
	for ns, tbl := range ctx.ModuleExports {
		cp := make(map[string]string, len(tbl))
		maps.Copy(cp, tbl)
		m.ModuleExports[ns] = cp
	}

	m.PackageSymbols = make(map[string]map[string]string, len(ctx.PackageSymbols))
	for ns, tbl := range ctx.PackageSymbols {
		cp := make(map[string]string, len(tbl))
		maps.Copy(cp, tbl)
		m.PackageSymbols[ns] = cp
	}

	m.GlobalSymbols = make(map[string]string, len(ctx.GlobalSymbols))
	maps.Copy(m.GlobalSymbols, ctx.GlobalSymbols)

	used := make([]string, 0, len(ctx.UsedNames))
	for name, ok := range ctx.UsedNames {
		if ok && name != "" {
			used = append(used, name)
		}
	}
	slices.Sort(used)
	m.UsedNames = used
}

// SHA256Hex computes the lowercase hex SHA-256 digest of data.
func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func dedupSorted(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	set := make(map[string]struct{}, len(in))
	for _, s := range in {
		if s != "" {
			set[s] = struct{}{}
		}
	}
	out := make([]string, 0, len(set))
	for s := range set {
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}
