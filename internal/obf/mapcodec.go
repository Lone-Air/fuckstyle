package obf

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
)

// MapFormat identifies the serialization format of a fuckstyle mapping file.
type MapFormat string

const (
	MapFormatAuto MapFormat = "auto"
	MapFormatJSON MapFormat = "json"
	MapFormatBin  MapFormat = "bin"

	binMapVersion uint16 = 1
	binFlagZlib   byte   = 0x01
	binHeaderLen         = 8 + 2 + 1 + 4 + 32 // magic + ver + flags + len + sha256
)

var binMapMagic = [8]byte{'F', 'S', 'M', 'A', 'P', 'B', 'I', 'N'}

// ParseMapFormat validates and normalizes a CLI -map-format value.
func ParseMapFormat(raw string) (MapFormat, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "auto":
		return MapFormatAuto, nil
	case "json":
		return MapFormatJSON, nil
	case "bin", "binary", "fsbin":
		return MapFormatBin, nil
	default:
		return "", fmt.Errorf("unsupported map format %q (supported: json, bin)", raw)
	}
}

// IsBinaryMap reports whether data starts with the FSMAPBIN binary format magic.
func IsBinaryMap(data []byte) bool {
	return len(data) >= binHeaderLen && bytes.Equal(data[:8], binMapMagic[:])
}

// CompressSource zlib-compresses original source bytes for lossless deobfuscation recovery.
func CompressSource(raw []byte) ([]byte, error) {
	var buf bytes.Buffer
	zw, err := zlib.NewWriterLevel(&buf, zlib.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := zw.Write(raw); err != nil {
		_ = zw.Close()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// DecompressSource restores original source bytes from a zlib-compressed payload.
func DecompressSource(comp []byte) ([]byte, error) {
	zr, err := zlib.NewReader(bytes.NewReader(comp))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	return io.ReadAll(zr)
}

// EncodeManifest encodes m into either JSON or the compact deterministic FSMAPBIN binary format.
func EncodeManifest(m *Manifest, format MapFormat) ([]byte, error) {
	if m == nil {
		return nil, fmt.Errorf("cannot encode nil manifest")
	}
	m.Version = ManifestVersion
	m.ensureInitialized()
	m.UsedNames = dedupSorted(m.UsedNames)

	if format == "" || format == MapFormatAuto {
		format = MapFormatJSON
	}

	switch format {
	case MapFormatJSON:
		data, err := json.MarshalIndent(m, "", "  ")
		if err != nil {
			return nil, fmt.Errorf("marshal json manifest: %w", err)
		}
		return append(data, '\n'), nil
	case MapFormatBin:
		return encodeManifestBinary(m)
	default:
		return nil, fmt.Errorf("unsupported map format %q", format)
	}
}

// DecodeManifest auto-detects and decodes a plaintext JSON or FSMAPBIN binary manifest.
func DecodeManifest(data []byte) (*Manifest, MapFormat, error) {
	if IsBinaryMap(data) {
		m, err := decodeManifestBinary(data)
		return m, MapFormatBin, err
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, "", fmt.Errorf("parse json manifest: %w", err)
	}
	if m.Version != ManifestVersion {
		return nil, "", fmt.Errorf("unsupported manifest version %d (want %d)", m.Version, ManifestVersion)
	}
	m.ensureInitialized()
	return &m, MapFormatJSON, nil
}

func encodeManifestBinary(m *Manifest) ([]byte, error) {
	var body bytes.Buffer
	writeU32(&body, uint32(m.Version))
	writeStr(&body, m.Mode)
	writeStr(&body, m.ProjectSeed)
	if m.LicenseEnforced {
		body.WriteByte(1)
	} else {
		body.WriteByte(0)
	}

	// ProjectFiles
	writeU32(&body, uint32(len(m.ProjectFiles)))
	for _, k := range sortedLangKeys(m.ProjectFiles) {
		writeStr(&body, k)
		writeStr(&body, string(m.ProjectFiles[k]))
	}

	// Metadata
	writeStringMap(&body, m.Metadata)

	// ModuleExports
	writeNestedStringMap(&body, m.ModuleExports)

	// PackageSymbols
	writeNestedStringMap(&body, m.PackageSymbols)

	// GlobalSymbols
	writeStringMap(&body, m.GlobalSymbols)

	// UsedNames
	writeU32(&body, uint32(len(m.UsedNames)))
	for _, u := range m.UsedNames {
		writeStr(&body, u)
	}

	// Files
	fileKeys := make([]string, 0, len(m.Files))
	for k := range m.Files {
		fileKeys = append(fileKeys, k)
	}
	slices.Sort(fileKeys)
	writeU32(&body, uint32(len(fileKeys)))
	for _, k := range fileKeys {
		rec := m.Files[k]
		writeStr(&body, k)
		writeStr(&body, rec.RelPath)
		writeStr(&body, string(rec.Language))
		writeStr(&body, rec.SourceHash)
		writeStr(&body, rec.OutputHash)
		writeStr(&body, rec.AddedAt)
		writeBytes(&body, rec.OriginalZlib)
	}

	comp, err := CompressSource(body.Bytes())
	if err != nil {
		return nil, fmt.Errorf("compress binary manifest: %w", err)
	}
	sum := sha256.Sum256(comp)

	var out bytes.Buffer
	out.Grow(binHeaderLen + len(comp))
	out.Write(binMapMagic[:])
	_ = binary.Write(&out, binary.BigEndian, binMapVersion)
	out.WriteByte(binFlagZlib)
	_ = binary.Write(&out, binary.BigEndian, uint32(len(comp)))
	out.Write(sum[:])
	out.Write(comp)
	return out.Bytes(), nil
}

func decodeManifestBinary(data []byte) (*Manifest, error) {
	if !IsBinaryMap(data) {
		return nil, fmt.Errorf("invalid binary manifest header")
	}
	ver := binary.BigEndian.Uint16(data[8:10])
	if ver != binMapVersion {
		return nil, fmt.Errorf("unsupported binary manifest version %d (want %d)", ver, binMapVersion)
	}
	flags := data[10]
	payloadLen := binary.BigEndian.Uint32(data[11:15])
	expectedSum := data[15:47]
	payload := data[binHeaderLen:]
	if uint32(len(payload)) != payloadLen {
		return nil, fmt.Errorf("truncated binary manifest: got %d bytes, header says %d", len(payload), payloadLen)
	}
	actualSum := sha256.Sum256(payload)
	if !bytes.Equal(actualSum[:], expectedSum) {
		return nil, fmt.Errorf("binary manifest integrity check failed (SHA-256 mismatch)")
	}

	rawBody := payload
	if flags&binFlagZlib != 0 {
		var err error
		rawBody, err = DecompressSource(payload)
		if err != nil {
			return nil, fmt.Errorf("decompress binary manifest: %w", err)
		}
	}

	r := &binReader{data: rawBody}
	manifestVer, err := r.readU32()
	if err != nil {
		return nil, err
	}
	if int(manifestVer) != ManifestVersion {
		return nil, fmt.Errorf("unsupported manifest version %d (want %d)", manifestVer, ManifestVersion)
	}
	mode, err := r.readStr()
	if err != nil {
		return nil, err
	}
	seed, err := r.readStr()
	if err != nil {
		return nil, err
	}
	licByte, err := r.readByte()
	if err != nil {
		return nil, err
	}

	m := NewManifest(seed, licByte != 0)
	m.Mode = mode

	// ProjectFiles
	pfCount, err := r.readU32()
	if err != nil {
		return nil, err
	}
	for i := uint32(0); i < pfCount; i++ {
		k, err := r.readStr()
		if err != nil {
			return nil, err
		}
		v, err := r.readStr()
		if err != nil {
			return nil, err
		}
		m.ProjectFiles[k] = Language(v)
	}

	if m.Metadata, err = r.readStringMap(); err != nil {
		return nil, err
	}
	if m.ModuleExports, err = r.readNestedStringMap(); err != nil {
		return nil, err
	}
	if m.PackageSymbols, err = r.readNestedStringMap(); err != nil {
		return nil, err
	}
	if m.GlobalSymbols, err = r.readStringMap(); err != nil {
		return nil, err
	}

	uCount, err := r.readU32()
	if err != nil {
		return nil, err
	}
	m.UsedNames = make([]string, 0, uCount)
	for i := uint32(0); i < uCount; i++ {
		u, err := r.readStr()
		if err != nil {
			return nil, err
		}
		m.UsedNames = append(m.UsedNames, u)
	}

	fCount, err := r.readU32()
	if err != nil {
		return nil, err
	}
	for i := uint32(0); i < fCount; i++ {
		k, err := r.readStr()
		if err != nil {
			return nil, err
		}
		rel, err := r.readStr()
		if err != nil {
			return nil, err
		}
		lang, err := r.readStr()
		if err != nil {
			return nil, err
		}
		srcHash, err := r.readStr()
		if err != nil {
			return nil, err
		}
		outHash, err := r.readStr()
		if err != nil {
			return nil, err
		}
		addedAt, err := r.readStr()
		if err != nil {
			return nil, err
		}
		origZ, err := r.readBytes()
		if err != nil {
			return nil, err
		}
		m.Files[k] = FileRecord{
			RelPath:      rel,
			Language:     Language(lang),
			SourceHash:   srcHash,
			OutputHash:   outHash,
			AddedAt:      addedAt,
			OriginalZlib: origZ,
		}
	}

	m.ensureInitialized()
	return m, nil
}

func writeU32(b *bytes.Buffer, v uint32) {
	var tmp [4]byte
	binary.BigEndian.PutUint32(tmp[:], v)
	b.Write(tmp[:])
}

func writeStr(b *bytes.Buffer, s string) {
	writeU32(b, uint32(len(s)))
	b.WriteString(s)
}

func writeBytes(b *bytes.Buffer, data []byte) {
	writeU32(b, uint32(len(data)))
	b.Write(data)
}

func sortedMapKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func sortedLangKeys(m map[string]Language) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func writeStringMap(b *bytes.Buffer, m map[string]string) {
	keys := sortedMapKeys(m)
	writeU32(b, uint32(len(keys)))
	for _, k := range keys {
		writeStr(b, k)
		writeStr(b, m[k])
	}
}

func writeNestedStringMap(b *bytes.Buffer, m map[string]map[string]string) {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	writeU32(b, uint32(len(keys)))
	for _, k := range keys {
		writeStr(b, k)
		writeStringMap(b, m[k])
	}
}

type binReader struct {
	data []byte
	pos  int
}

func (r *binReader) readByte() (byte, error) {
	if r.pos >= len(r.data) {
		return 0, fmt.Errorf("binary manifest unexpected EOF")
	}
	b := r.data[r.pos]
	r.pos++
	return b, nil
}

func (r *binReader) readU32() (uint32, error) {
	if r.pos+4 > len(r.data) {
		return 0, fmt.Errorf("binary manifest unexpected EOF reading uint32")
	}
	v := binary.BigEndian.Uint32(r.data[r.pos : r.pos+4])
	r.pos += 4
	return v, nil
}

func (r *binReader) readBytes() ([]byte, error) {
	n, err := r.readU32()
	if err != nil {
		return nil, err
	}
	if uint64(r.pos)+uint64(n) > uint64(len(r.data)) {
		return nil, fmt.Errorf("binary manifest unexpected EOF reading %d bytes", n)
	}
	if n == 0 {
		return nil, nil
	}
	out := make([]byte, n)
	copy(out, r.data[r.pos:r.pos+int(n)])
	r.pos += int(n)
	return out, nil
}

func (r *binReader) readStr() (string, error) {
	b, err := r.readBytes()
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func (r *binReader) readStringMap() (map[string]string, error) {
	cnt, err := r.readU32()
	if err != nil {
		return nil, err
	}
	m := make(map[string]string, cnt)
	for i := uint32(0); i < cnt; i++ {
		k, err := r.readStr()
		if err != nil {
			return nil, err
		}
		v, err := r.readStr()
		if err != nil {
			return nil, err
		}
		m[k] = v
	}
	return m, nil
}

func (r *binReader) readNestedStringMap() (map[string]map[string]string, error) {
	cnt, err := r.readU32()
	if err != nil {
		return nil, err
	}
	m := make(map[string]map[string]string, cnt)
	for i := uint32(0); i < cnt; i++ {
		k, err := r.readStr()
		if err != nil {
			return nil, err
		}
		inner, err := r.readStringMap()
		if err != nil {
			return nil, err
		}
		m[k] = inner
	}
	return m, nil
}
