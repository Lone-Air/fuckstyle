package obf

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestKeygenAndAEADEncryptionBothFormats(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	// 1. Default keygen writes to ~/.fscfg/master.key with 0600 permissions
	defPath, fp1, err := GenerateKeyFile("", false)
	if err != nil {
		t.Fatalf("GenerateKeyFile default: %v", err)
	}
	wantDef := filepath.Join(tmpHome, ".fscfg", "master.key")
	if defPath != wantDef {
		t.Fatalf("default key path = %q, want %q", defPath, wantDef)
	}
	if len(fp1) != 16 {
		t.Fatalf("unexpected fingerprint %q", fp1)
	}
	info, err := os.Stat(defPath)
	if err != nil {
		t.Fatalf("stat default key: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("key file perms = %o, want 0600", info.Mode().Perm())
	}

	// Refuse overwrite without force
	if _, _, err := GenerateKeyFile("", false); err == nil {
		t.Fatalf("expected error overwriting existing key without force")
	}
	// Overwrite with force succeeds and generates a new key
	_, fp2, err := GenerateKeyFile("", true)
	if err != nil {
		t.Fatalf("GenerateKeyFile force: %v", err)
	}
	if fp2 == fp1 {
		t.Fatalf("expected distinct fingerprint after forced regeneration")
	}

	// 2. Test custom manual key file too
	manualKeyPath := filepath.Join(t.TempDir(), "custom.secret")
	if err := os.WriteFile(manualKeyPath, []byte("my-manual-super-secret-passphrase-material-2027"), 0o600); err != nil {
		t.Fatal(err)
	}
	wrongKeyPath := filepath.Join(t.TempDir(), "wrong.secret")
	if err := os.WriteFile(wrongKeyPath, []byte("completely-different-secret-key-material-9999"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Build a populated Manifest with recovery payload
	m := NewManifest("crypto-seed", true)
	m.Mode = "project"
	m.ProjectFiles["app/main.py"] = LangPython
	m.Metadata["std:c"] = "c23"
	m.ModuleExports["python:app.main"] = map[string]string{"run": "_l01o_11223344"}
	m.PackageSymbols["python:app.main"] = map[string]string{"_priv": "_o10i_55667788"}
	m.GlobalSymbols["c:entry"] = "_i10l_99aabbcc"
	m.UsedNames = []string{"_i10l_99aabbcc", "_l01o_11223344", "_o10i_55667788"}
	origSrc := []byte("def run():\n    return 'hello secret world'\n")
	origZ, err := CompressSource(origSrc)
	if err != nil {
		t.Fatal(err)
	}
	m.Files["app/main.py"] = FileRecord{
		RelPath:      "app/main.py",
		Language:     LangPython,
		SourceHash:   SHA256Hex(origSrc),
		OutputHash:   SHA256Hex([]byte("obf")),
		AddedAt:      "2027-01-03T00:00:00Z",
		OriginalZlib: origZ,
	}

	for _, tc := range []struct {
		name    string
		fmt     MapFormat
		encrypt bool
		keyPath string
	}{
		{"plain_json", MapFormatJSON, false, ""},
		{"plain_bin", MapFormatBin, false, ""},
		{"enc_json_default_key", MapFormatJSON, true, ""},
		{"enc_bin_default_key", MapFormatBin, true, ""},
		{"enc_json_manual_key", MapFormatJSON, true, manualKeyPath},
		{"enc_bin_manual_key", MapFormatBin, true, manualKeyPath},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mapFile := filepath.Join(t.TempDir(), "test.map")
			if err := SaveManifestFile(mapFile, m, MapWriteOptions{
				Format:  tc.fmt,
				Encrypt: tc.encrypt,
				KeyPath: tc.keyPath,
			}); err != nil {
				t.Fatalf("SaveManifestFile: %v", err)
			}

			raw, err := os.ReadFile(mapFile)
			if err != nil {
				t.Fatal(err)
			}
			if tc.encrypt {
				if !IsEncryptedEnvelope(raw) {
					t.Fatalf("expected encrypted envelope magic FSENC001")
				}
				if bytes.Contains(raw, []byte("app/main.py")) || bytes.Contains(raw, []byte("crypto-seed")) {
					t.Fatalf("plaintext metadata leaked inside encrypted map!")
				}
				// Wrong key MUST fail authentication
				if _, _, _, err := LoadManifestFile(mapFile, wrongKeyPath); err == nil {
					t.Fatalf("expected decryption error with wrong key")
				}
				// 1-bit ciphertext tamper MUST fail GCM authentication
				tamperedCT := append([]byte(nil), raw...)
				tamperedCT[len(tamperedCT)-1] ^= 0x01
				tamperedPath := filepath.Join(t.TempDir(), "tampered_ct.map")
				_ = os.WriteFile(tamperedPath, tamperedCT, 0o600)
				if _, _, _, err := LoadManifestFile(tamperedPath, tc.keyPath); err == nil {
					t.Fatalf("expected AEAD failure on tampered ciphertext")
				}
				// 1-bit header (AAD) tamper MUST fail GCM authentication
				tamperedHdr := append([]byte(nil), raw...)
				tamperedHdr[9] ^= 0x03 // flip inner format byte in header AAD
				tamperedHdrPath := filepath.Join(t.TempDir(), "tampered_hdr.map")
				_ = os.WriteFile(tamperedHdrPath, tamperedHdr, 0o600)
				if _, _, _, err := LoadManifestFile(tamperedHdrPath, tc.keyPath); err == nil {
					t.Fatalf("expected AEAD failure on tampered header AAD")
				}
			} else if tc.fmt == MapFormatBin {
				if !IsBinaryMap(raw) {
					t.Fatalf("expected FSMAPBIN magic header")
				}
				// Tamper binary payload -> SHA-256 integrity check MUST fail
				tamperedBin := append([]byte(nil), raw...)
				tamperedBin[len(tamperedBin)-1] ^= 0x01
				tamperedPath := filepath.Join(t.TempDir(), "tampered_bin.map")
				_ = os.WriteFile(tamperedPath, tamperedBin, 0o644)
				if _, _, _, err := LoadManifestFile(tamperedPath, ""); err == nil {
					t.Fatalf("expected SHA-256 failure on tampered binary map")
				}
			}

			loaded, gotFmt, wasEnc, err := LoadManifestFile(mapFile, tc.keyPath)
			if err != nil {
				t.Fatalf("LoadManifestFile: %v", err)
			}
			if gotFmt != tc.fmt || wasEnc != tc.encrypt {
				t.Fatalf("metadata mismatch: gotFmt=%q want=%q, wasEnc=%v want=%v", gotFmt, tc.fmt, wasEnc, tc.encrypt)
			}
			if loaded.ProjectSeed != m.ProjectSeed || loaded.Mode != "project" || loaded.Metadata["std:c"] != "c23" {
				t.Fatalf("loaded manifest fields mismatch: %+v", loaded)
			}
			gotOrig, err := DecompressSource(loaded.Files["app/main.py"].OriginalZlib)
			if err != nil || !bytes.Equal(gotOrig, origSrc) {
				t.Fatalf("recovery payload mismatch: err=%v got=%q", err, string(gotOrig))
			}
		})
	}
}

func TestFileAndProjectDeobfuscationWithCustomMapsAndEncryption(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	if _, _, err := GenerateKeyFile("", false); err != nil {
		t.Fatal(err)
	}

	eng := NewEngine()
	eng.Register(&mockTransformer{
		lang: LangPython,
		exts: []string{".py"},
		onTransform: func(src []byte, opts TransformOptions, ctx *SymbolContext) ([]byte, error) {
			return []byte("# OBFUSCATED:" + opts.RelPath + "\nprint('obf')\n"), nil
		},
	})

	// 1. Single file: default .fsmap + encrypted binary custom map + in-place deobf
	tmp := t.TempDir()
	origFile := filepath.Join(tmp, "hello.py")
	origBody := []byte("# original comment\ndef greet():\n    return 'exact original content!'\n")
	if err := os.WriteFile(origFile, origBody, 0o644); err != nil {
		t.Fatal(err)
	}

	obfFile := filepath.Join(tmp, "hello.obf.py")
	customMap := filepath.Join(tmp, "vault", "hello.secret.fsbin")
	fOpts := DefaultFileOptions(origFile, obfFile)
	fOpts.MapPath = customMap
	fOpts.MapFormat = MapFormatBin
	fOpts.EncryptMap = true
	if err := eng.TransformFile(fOpts); err != nil {
		t.Fatalf("TransformFile encrypted bin: %v", err)
	}
	if _, err := os.Stat(customMap); err != nil {
		t.Fatalf("custom map not created at %s: %v", customMap, err)
	}

	// Restore to a new file
	restoredFile := filepath.Join(tmp, "restored.py")
	res, err := eng.DeobfuscateFile(DeobfFileOptions{
		InputPath:  obfFile,
		OutputPath: restoredFile,
		MapPath:    customMap,
	})
	if err != nil {
		t.Fatalf("DeobfuscateFile: %v", err)
	}
	if !res.WasEncrypted || res.MapFormat != MapFormatBin || res.RestoredFiles != 1 {
		t.Fatalf("unexpected DeobfResult: %+v", res)
	}
	gotBody, err := os.ReadFile(restoredFile)
	if err != nil || !bytes.Equal(gotBody, origBody) {
		t.Fatalf("restored file differs from original:\ngot:  %q\nwant: %q", string(gotBody), string(origBody))
	}

	// 2. Project + dynamic add + encrypted binary map at custom location -> full deobfuscation
	srcDir := filepath.Join(tmp, "proj_src")
	obfDir := filepath.Join(tmp, "proj_obf")
	restoredDir := filepath.Join(tmp, "proj_restored")
	projMap := filepath.Join(tmp, "vault", "proj.enc.fsbin")

	_ = os.MkdirAll(filepath.Join(srcDir, "pkg"), 0o755)
	_ = os.WriteFile(filepath.Join(srcDir, "pkg", "a.py"), []byte("A = 1\n"), 0o644)
	_ = os.WriteFile(filepath.Join(srcDir, "data.json"), []byte(`{"k":1}`), 0o644)

	pOpts := DefaultProjectOptions(srcDir, obfDir)
	pOpts.Seed = "deobf-proj"
	pOpts.MapPath = projMap
	pOpts.MapFormat = MapFormatBin
	pOpts.EncryptMap = true
	if _, err := eng.TransformProject(pOpts); err != nil {
		t.Fatalf("TransformProject: %v", err)
	}

	// Dynamically add a new file using the custom encrypted map
	extraFile := filepath.Join(tmp, "b.py")
	extraBody := []byte("B = 2\n# added later\n")
	_ = os.WriteFile(extraFile, extraBody, 0o644)
	aOpts := DefaultAddOptions(obfDir, extraFile)
	aOpts.RelPath = "pkg/b.py"
	aOpts.MapPath = projMap
	if _, err := eng.AddToProject(aOpts); err != nil {
		t.Fatalf("AddToProject with custom encrypted map: %v", err)
	}

	// Deobfuscate the entire project
	pRes, err := eng.DeobfuscateProject(DeobfProjectOptions{
		ProjectDir: obfDir,
		OutputDir:  restoredDir,
		MapPath:    projMap,
	})
	if err != nil {
		t.Fatalf("DeobfuscateProject: %v", err)
	}
	if pRes.RestoredFiles != 2 || pRes.CopiedAssets != 1 || !pRes.WasEncrypted || pRes.MapFormat != MapFormatBin {
		t.Fatalf("unexpected project DeobfResult: %+v", pRes)
	}
	gotA, _ := os.ReadFile(filepath.Join(restoredDir, "pkg", "a.py"))
	gotB, _ := os.ReadFile(filepath.Join(restoredDir, "pkg", "b.py"))
	gotAsset, _ := os.ReadFile(filepath.Join(restoredDir, "data.json"))
	if string(gotA) != "A = 1\n" || !bytes.Equal(gotB, extraBody) || string(gotAsset) != `{"k":1}` {
		t.Fatalf("restored project contents mismatch: a=%q b=%q asset=%q", string(gotA), string(gotB), string(gotAsset))
	}
	// Generated LICENSE should NOT appear in restored project because original had none
	if _, err := os.Stat(filepath.Join(restoredDir, "LICENSE")); !os.IsNotExist(err) {
		t.Fatalf("auto-generated LICENSE leaked into restored project")
	}
}
