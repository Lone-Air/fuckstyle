package obf

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha3"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	// DefaultKeyDirName is the user config directory storing the default master key (~/.fscfg).
	DefaultKeyDirName = ".fscfg"
	// DefaultKeyFileName is the default master key filename inside ~/.fscfg.
	DefaultKeyFileName = "master.key"

	keyFileHeader = "-----BEGIN FUCKSTYLE MASTER KEY V1-----"
	keyFileFooter = "-----END FUCKSTYLE MASTER KEY V1-----"

	masterKeyBytes = 64 // 512-bit CSPRNG master key
	encSaltBytes   = 32 // 256-bit per-encryption salt for HKDF-SHA3-512
	encNonceBytes  = 12 // 96-bit AES-256-GCM nonce
	encHeaderLen   = 8 + 1 + 1 + encSaltBytes + encNonceBytes

	encAlgHKDFSHA3AES256GCM byte = 0x01
	encInnerFormatJSON      byte = 0x01
	encInnerFormatBin       byte = 0x02

	hkdfInfoAEAD = "fuckstyle-map-aead-hkdf-sha3-512-aes256gcm-v1"
)

var encMagic = [8]byte{'F', 'S', 'E', 'N', 'C', '0', '0', '1'}

// DefaultKeyPath returns ~/.fscfg/master.key.
func DefaultKeyPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", fmt.Errorf("resolve user home directory: %w", err)
	}
	return filepath.Join(home, DefaultKeyDirName, DefaultKeyFileName), nil
}

// KeyFingerprint returns a short SHA3-256 hex fingerprint of masterKey for user display.
func KeyFingerprint(masterKey []byte) string {
	sum := sha3.Sum256(masterKey)
	return hex.EncodeToString(sum[:8])
}

// GenerateKeyFile creates a 512-bit CSPRNG master key at path (defaulting to ~/.fscfg/master.key
// if path is empty), with 0700 directory permissions and 0600 file permissions.
// Refuses to overwrite an existing file unless force is true.
func GenerateKeyFile(path string, force bool) (resolvedPath string, fingerprint string, err error) {
	if strings.TrimSpace(path) == "" {
		path, err = DefaultKeyPath()
		if err != nil {
			return "", "", err
		}
	}
	if !force {
		if _, statErr := os.Stat(path); statErr == nil {
			return "", "", fmt.Errorf("key file already exists at %s (pass -force to overwrite)", path)
		}
	}

	rawKey := make([]byte, masterKeyBytes)
	if _, err := rand.Read(rawKey); err != nil {
		return "", "", fmt.Errorf("generate random master key: %w", err)
	}

	fp := KeyFingerprint(rawKey)
	encoded := base64.StdEncoding.EncodeToString(rawKey)

	var content strings.Builder
	content.WriteString(keyFileHeader + "\n")
	content.WriteString("Algorithm: HKDF-SHA3-512 + AES-256-GCM\n")
	content.WriteString("Key-Bits: 512\n")
	content.WriteString("Fingerprint: " + fp + "\n")
	content.WriteString("Key: " + encoded + "\n")
	content.WriteString(keyFileFooter + "\n")

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", fmt.Errorf("create key dir %s: %w", dir, err)
	}
	// Tighten permissions if directory is ~/.fscfg
	if filepath.Base(dir) == DefaultKeyDirName {
		_ = os.Chmod(dir, 0o700)
	}

	if err := writeFileAtomic(path, []byte(content.String()), 0o600); err != nil {
		return "", "", fmt.Errorf("write key file %s: %w", path, err)
	}
	return path, fp, nil
}

// LoadKeyFile loads a master key from path (defaulting to ~/.fscfg/master.key if empty).
// Supports both armored FUCKSTYLE-MASTER-KEY-V1 files and arbitrary user-supplied key files (>= 16 bytes).
func LoadKeyFile(path string) ([]byte, error) {
	if strings.TrimSpace(path) == "" {
		var err error
		path, err = DefaultKeyPath()
		if err != nil {
			return nil, err
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read key file %s: %w (run 'fuckstyle keygen' or pass -key <path>)", path, err)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("key file %s is empty", path)
	}

	// Parse armored key file format if present
	if bytes.Contains(trimmed, []byte(keyFileHeader)) {
		for _, line := range strings.Split(string(trimmed), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "Key:") {
				val := strings.TrimSpace(strings.TrimPrefix(line, "Key:"))
				decoded, decErr := base64.StdEncoding.DecodeString(val)
				if decErr != nil {
					return nil, fmt.Errorf("decode armored key in %s: %w", path, decErr)
				}
				if len(decoded) < 32 {
					return nil, fmt.Errorf("armored key in %s too short (%d bytes)", path, len(decoded))
				}
				return decoded, nil
			}
		}
		return nil, fmt.Errorf("malformed armored key file %s: missing Key field", path)
	}

	// User-supplied raw key file (at least 16 bytes; stretched via SHA3-512 to 64 bytes)
	if len(raw) < 16 {
		return nil, fmt.Errorf("manual key file %s is too short (%d bytes, minimum 16 bytes)", path, len(raw))
	}
	sum := sha3.Sum512(raw)
	out := make([]byte, len(sum))
	copy(out, sum[:])
	return out, nil
}

// IsEncryptedEnvelope reports whether data begins with the FSENC001 authenticated encryption magic.
func IsEncryptedEnvelope(data []byte) bool {
	return len(data) >= encHeaderLen && bytes.Equal(data[:8], encMagic[:])
}

// EncryptMapEnvelope encrypts plaintext mapping bytes (JSON or Binary) using:
//   - 256-bit CSPRNG per-file salt
//   - HKDF-SHA3-512 to derive a unique 256-bit AES-GCM subkey
//   - 96-bit CSPRNG nonce
//   - AES-256-GCM AEAD authenticating the full 54-byte header as AAD
func EncryptMapEnvelope(plaintext []byte, format MapFormat, masterKey []byte) ([]byte, error) {
	if len(masterKey) < 16 {
		return nil, fmt.Errorf("master key too short")
	}

	innerFmtByte := encInnerFormatJSON
	if format == MapFormatBin {
		innerFmtByte = encInnerFormatBin
	}

	salt := make([]byte, encSaltBytes)
	if _, err := rand.Read(salt); err != nil {
		return nil, fmt.Errorf("generate encryption salt: %w", err)
	}
	nonce := make([]byte, encNonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("generate encryption nonce: %w", err)
	}

	subkey, err := hkdf.Key(sha3.New512, masterKey, salt, hkdfInfoAEAD, 32)
	if err != nil {
		return nil, fmt.Errorf("hkdf-sha3-512 key derivation: %w", err)
	}

	block, err := aes.NewCipher(subkey)
	if err != nil {
		return nil, fmt.Errorf("aes-256 init: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("aes-256-gcm init: %w", err)
	}

	header := make([]byte, 0, encHeaderLen)
	header = append(header, encMagic[:]...)
	header = append(header, encAlgHKDFSHA3AES256GCM)
	header = append(header, innerFmtByte)
	header = append(header, salt...)
	header = append(header, nonce...)

	ciphertext := aead.Seal(nil, nonce, plaintext, header)

	out := make([]byte, 0, len(header)+len(ciphertext))
	out = append(out, header...)
	out = append(out, ciphertext...)
	return out, nil
}

// DecryptMapEnvelope authenticates and decrypts an FSENC001 envelope using masterKey.
func DecryptMapEnvelope(data []byte, masterKey []byte) (plaintext []byte, format MapFormat, err error) {
	if !IsEncryptedEnvelope(data) {
		return nil, "", fmt.Errorf("not an encrypted fuckstyle mapping file")
	}
	if len(masterKey) < 16 {
		return nil, "", fmt.Errorf("master key too short")
	}

	algID := data[8]
	if algID != encAlgHKDFSHA3AES256GCM {
		return nil, "", fmt.Errorf("unsupported encryption algorithm id 0x%02x", algID)
	}

	var fmtType MapFormat
	switch data[9] {
	case encInnerFormatJSON:
		fmtType = MapFormatJSON
	case encInnerFormatBin:
		fmtType = MapFormatBin
	default:
		return nil, "", fmt.Errorf("unsupported encrypted inner format id 0x%02x", data[9])
	}

	header := data[:encHeaderLen]
	salt := data[10 : 10+encSaltBytes]
	nonce := data[10+encSaltBytes : encHeaderLen]
	ciphertext := data[encHeaderLen:]

	subkey, err := hkdf.Key(sha3.New512, masterKey, salt, hkdfInfoAEAD, 32)
	if err != nil {
		return nil, "", fmt.Errorf("hkdf-sha3-512 key derivation: %w", err)
	}
	block, err := aes.NewCipher(subkey)
	if err != nil {
		return nil, "", fmt.Errorf("aes-256 init: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, "", fmt.Errorf("aes-256-gcm init: %w", err)
	}

	plain, err := aead.Open(nil, nonce, ciphertext, header)
	if err != nil {
		return nil, "", fmt.Errorf("decrypt mapping failed (wrong key or tampered data): %w", err)
	}
	return plain, fmtType, nil
}
