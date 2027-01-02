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
	ManifestDir        = ".fuckstyle"
	ManifestFile       = "manifest.json"
	ManifestEncJSON    = "manifest.json.fsenc"
	ManifestBinFile    = "manifest.fsbin"
	ManifestEncBinFile = "manifest.fsbin.fsenc"
	ManifestVersion    = 1
)

// ManifestPath returns the default plaintext JSON manifest path inside outDir.
func ManifestPath(outDir string) string {
	return filepath.Join(outDir, ManifestDir, ManifestFile)
}

// DefaultProjectMapPath returns the unambiguous default mapping path for a project
// given format (json/bin) and encryption state:
//   - json (plain):     <out>/.fuckstyle/manifest.json
//   - json (encrypted): <out>/.fuckstyle/manifest.json.fsenc
//   - bin  (plain):     <out>/.fuckstyle/manifest.fsbin
//   - bin  (encrypted): <out>/.fuckstyle/manifest.fsbin.fsenc
func DefaultProjectMapPath(outDir string, format MapFormat, encrypted bool) string {
	name := ManifestFile
	switch {
	case format == MapFormatBin && encrypted:
		name = ManifestEncBinFile
	case format == MapFormatBin:
		name = ManifestBinFile
	case encrypted:
		name = ManifestEncJSON
	default:
		name = ManifestFile
	}
	return filepath.Join(outDir, ManifestDir, name)
}

// DefaultFileMapPath returns the unambiguous default standalone mapping path for an obfuscated file:
//   - json (plain):     <out>.fsmap.json
//   - json (encrypted): <out>.fsmap.json.fsenc
//   - bin  (plain):     <out>.fsmap.fsbin
//   - bin  (encrypted): <out>.fsmap.fsbin.fsenc
func DefaultFileMapPath(obfFilePath string, format MapFormat, encrypted bool) string {
	switch {
	case format == MapFormatBin && encrypted:
		return obfFilePath + ".fsmap.fsbin.fsenc"
	case format == MapFormatBin:
		return obfFilePath + ".fsmap.fsbin"
	case encrypted:
		return obfFilePath + ".fsmap.json.fsenc"
	default:
		return obfFilePath + ".fsmap.json"
	}
}

// ResolveFileMapPath returns explicitPath if non-empty, otherwise auto-discovers
// the standalone mapping file alongside obfFilePath across all supported suffixes.
func ResolveFileMapPath(obfFilePath, explicitPath string) (string, error) {
	if explicitPath != "" {
		return explicitPath, nil
	}
	candidates := []string{
		obfFilePath + ".fsmap.json",
		obfFilePath + ".fsmap.fsbin",
		obfFilePath + ".fsmap.json.fsenc",
		obfFilePath + ".fsmap.fsbin.fsenc",
		obfFilePath + ".fsmap",
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c, nil
		}
	}
	return "", fmt.Errorf("mapping file not found for %s (pass -map <path>)", obfFilePath)
}

// ResolveProjectMapPath returns explicitPath if non-empty, otherwise auto-discovers
// any default manifest inside <projectDir>/.fuckstyle/.
func ResolveProjectMapPath(projectDir, explicitPath string) (string, error) {
	if explicitPath != "" {
		return explicitPath, nil
	}
	candidates := []string{
		filepath.Join(projectDir, ManifestDir, ManifestFile),
		filepath.Join(projectDir, ManifestDir, ManifestBinFile),
		filepath.Join(projectDir, ManifestDir, ManifestEncJSON),
		filepath.Join(projectDir, ManifestDir, ManifestEncBinFile),
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c, nil
		}
	}
	return "", fmt.Errorf("manifest not found in %s/.fuckstyle (pass -map <path> if stored elsewhere)", projectDir)
}

// MapWriteOptions controls serialization format and optional authenticated encryption when saving a map file.
type MapWriteOptions struct {
	Format  MapFormat
	Encrypt bool
	KeyPath string
}

// SaveManifestFile atomically serializes (and optionally encrypts) m to targetPath.
func SaveManifestFile(targetPath string, m *Manifest, opts MapWriteOptions) error {
	if m == nil {
		return fmt.Errorf("cannot save nil manifest")
	}
	format := opts.Format
	if format == "" || format == MapFormatAuto {
		format = MapFormatJSON
	}
	raw, err := EncodeManifest(m, format)
	if err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if opts.Encrypt || opts.KeyPath != "" {
		masterKey, err := LoadKeyFile(opts.KeyPath)
		if err != nil {
			return fmt.Errorf("load encryption key: %w", err)
		}
		raw, err = EncryptMapEnvelope(raw, format, masterKey)
		if err != nil {
			return fmt.Errorf("encrypt manifest: %w", err)
		}
		mode = 0o600
	}
	return writeFileAtomic(targetPath, raw, mode)
}

// LoadManifestFile reads, optionally decrypts, and auto-detects JSON or Binary format from targetPath.
func LoadManifestFile(targetPath, keyPath string) (m *Manifest, format MapFormat, encrypted bool, err error) {
	raw, err := os.ReadFile(targetPath)
	if err != nil {
		return nil, "", false, fmt.Errorf("read manifest %s: %w", targetPath, err)
	}
	if IsEncryptedEnvelope(raw) {
		encrypted = true
		masterKey, kErr := LoadKeyFile(keyPath)
		if kErr != nil {
			return nil, "", true, fmt.Errorf("manifest %s is encrypted: %w", targetPath, kErr)
		}
		plain, innerFmt, dErr := DecryptMapEnvelope(raw, masterKey)
		if dErr != nil {
			return nil, "", true, fmt.Errorf("manifest %s: %w", targetPath, dErr)
		}
		m, decodedFmt, err := DecodeManifest(plain)
		if err != nil {
			return nil, "", true, fmt.Errorf("manifest %s: %w", targetPath, err)
		}
		if innerFmt != "" {
			decodedFmt = innerFmt
		}
		return m, decodedFmt, true, nil
	}

	m, format, err = DecodeManifest(raw)
	if err != nil {
		return nil, "", false, fmt.Errorf("parse manifest %s: %w", targetPath, err)
	}
	return m, format, false, nil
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
