package python

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"strings"

	"fuckstyle/internal/obf"
)

// packPythonNuclear wraps an already Layer-1 obfuscated Python source into a
// double-onion polymorphic single-line pure-lambda loader:
//   - Two nested stages of zlib compression + distinct 32-bit LCG polymorphic stream ciphers
//   - Shuffled octal-escaped byte chunk tables interleaved with pseudorandom decoy chunks
//   - Compound XOR-encoded cipher parameters, indices, and masks
//   - Zero statement keywords (no def/class/if/for/while/import/from/return/try/with),
//     zero newlines, zero indentation, zero plaintext strings/method names, and zero globals() pollution.
func packPythonNuclear(innerSrc, seed, relPath string, ctx *obf.SymbolContext) (string, error) {
	if seed == "" {
		seed = "fuckstyle-py-nuclear"
	}
	stage1, err := packOneLayer([]byte(innerSrc), seed, relPath, 0, ctx)
	if err != nil {
		return "", err
	}
	stage2, err := packOneLayer([]byte(stage1), seed, relPath, 1, ctx)
	if err != nil {
		return "", err
	}
	return stage2, nil
}

func packOneLayer(payload []byte, seed, relPath string, layer int, ctx *obf.SymbolContext) (string, error) {
	// 1. Zlib-compress payload
	var compBuf bytes.Buffer
	zw, err := zlib.NewWriterLevel(&compBuf, zlib.BestCompression)
	if err != nil {
		return "", fmt.Errorf("python packer zlib init: %w", err)
	}
	if _, err := zw.Write(payload); err != nil {
		_ = zw.Close()
		return "", fmt.Errorf("python packer zlib write: %w", err)
	}
	if err := zw.Close(); err != nil {
		return "", fmt.Errorf("python packer zlib close: %w", err)
	}
	comp := compBuf.Bytes()

	// 2. Derive deterministic PRNG & cipher parameters
	h := sha256.Sum256([]byte(fmt.Sprintf("%s:pypack:L%d:%s", seed, layer, relPath)))
	st0 := binary.BigEndian.Uint32(h[0:4]) | 1
	// Full-period LCG multiplier a ≡ 1 (mod 4)
	mul := ((binary.BigEndian.Uint32(h[4:8]) & 0x00FFFFFF) * 4) + 1
	if mul < 5 {
		mul = 1664525
	}
	inc := binary.BigEndian.Uint32(h[8:12]) | 1
	baseVariant := int(h[12] % 3)
	variant := (baseVariant + layer) % 3

	// 3. Encrypt compressed bytes using polymorphic stream cipher
	st := st0
	enc := make([]byte, len(comp))
	for i, b := range comp {
		st = st*mul + inc
		k1 := byte(st & 0xFF)
		k2 := byte((st >> 8) & 0xFF)
		rot := uint((st >> 16) & 7)
		switch variant {
		case 0:
			enc[i] = byte((uint(b^k1) + uint(k2)) & 0xFF)
		case 1:
			enc[i] = byte((uint(b)+uint(k1))&0xFF) ^ k2
		default:
			b2 := b ^ k1
			c := byte(((uint(b2) << rot) | (uint(b2) >> (8 - rot))) & 0xFF)
			enc[i] = c ^ k2
		}
	}

	// 4. Split ciphertext into uneven chunks + inject pseudorandom decoy chunks + shuffle
	rng := st0 ^ inc ^ 0x9e3779b9
	nextRand := func() uint32 {
		rng = rng*1664525 + 1013904223
		return rng
	}

	numChunks := 6 + int(nextRand()%7) // 6..12 real chunks
	if len(enc) < numChunks {
		numChunks = len(enc)
	}
	if numChunks < 1 {
		numChunks = 1
	}

	realChunks := make([][]byte, 0, numChunks)
	pos := 0
	for c := 0; c < numChunks; c++ {
		remChunks := numChunks - c
		remBytes := len(enc) - pos
		if remChunks == 1 {
			realChunks = append(realChunks, enc[pos:])
			break
		}
		avg := remBytes / remChunks
		minSz := 1
		maxSz := remBytes - (remChunks - 1)
		sz := avg
		if avg > 2 {
			delta := int(nextRand()%uint32(avg)) - avg/2
			sz = avg + delta
		}
		if sz < minSz {
			sz = minSz
		}
		if sz > maxSz {
			sz = maxSz
		}
		realChunks = append(realChunks, enc[pos:pos+sz])
		pos += sz
	}

	numDecoys := 3 + int(nextRand()%4) // 3..6 decoy junk chunks
	totalSlots := len(realChunks) + numDecoys
	type slotItem struct {
		data    []byte
		realIdx int // -1 for decoy
	}
	slots := make([]slotItem, 0, totalSlots)
	for idx, ch := range realChunks {
		slots = append(slots, slotItem{data: ch, realIdx: idx})
	}
	for d := 0; d < numDecoys; d++ {
		dLen := 8 + int(nextRand()%24)
		junk := make([]byte, dLen)
		for j := range junk {
			junk[j] = byte(nextRand() >> 16)
		}
		slots = append(slots, slotItem{data: junk, realIdx: -1})
	}

	// Deterministic Fisher-Yates shuffle
	for i := len(slots) - 1; i > 0; i-- {
		j := int(nextRand() % uint32(i+1))
		slots[i], slots[j] = slots[j], slots[i]
	}

	order := make([]int, len(realChunks))
	for slotIdx, item := range slots {
		if item.realIdx >= 0 {
			order[item.realIdx] = slotIdx
		}
	}

	// 5. Allocate fresh confusable lambda parameter identifiers (zero globals pollution!)
	ns := fmt.Sprintf("py:pack:%s:L%d", relPath, layer)
	vBi := obf.FreshDecoyIdent(ctx, ns, "bi")
	vGa := obf.FreshDecoyIdent(ctx, ns, "ga")
	vG := obf.FreshDecoyIdent(ctx, ns, "g")
	vTbl := obf.FreshDecoyIdent(ctx, ns, "tbl")
	vOrd := obf.FreshDecoyIdent(ctx, ns, "ord")
	vSt := obf.FreshDecoyIdent(ctx, ns, "st")
	vSet := obf.FreshDecoyIdent(ctx, ns, "set")
	vB := obf.FreshDecoyIdent(ctx, ns, "b")
	vV := obf.FreshDecoyIdent(ctx, ns, "v")
	vR := obf.FreshDecoyIdent(ctx, ns, "r")

	xorInt := func(val uint64, tag string) string {
		dh := sha256.Sum256([]byte(fmt.Sprintf("%s:%s:%s:%d:%d", seed, relPath, tag, layer, val)))
		var k1 uint64
		if val <= 0xFFFF {
			k1 = uint64(binary.BigEndian.Uint16(dh[0:2])) | 0x101
		} else {
			k1 = uint64(binary.BigEndian.Uint32(dh[0:4])) | 0x10001
		}
		k2 := val ^ k1
		k3 := uint64(binary.BigEndian.Uint16(dh[4:6])) | 0x203
		return fmt.Sprintf("((0x%x^0x%x)+(0x%x^0x%x))", k1, k2, k3, k3)
	}

	// Build shuffled byte-chunk tuple literal
	var tblBuilder strings.Builder
	tblBuilder.WriteByte('(')
	for idx, item := range slots {
		if idx > 0 {
			tblBuilder.WriteByte(',')
		}
		tblBuilder.WriteString(encodeBytesOctal(item.data))
	}
	if len(slots) == 1 {
		tblBuilder.WriteByte(',')
	}
	tblBuilder.WriteByte(')')

	// Build XOR-encoded index permutation tuple
	var ordBuilder strings.Builder
	ordBuilder.WriteByte('(')
	for idx, slotIdx := range order {
		if idx > 0 {
			ordBuilder.WriteByte(',')
		}
		ordBuilder.WriteString(xorInt(uint64(slotIdx), fmt.Sprintf("ord%d", idx)))
	}
	if len(order) == 1 {
		ordBuilder.WriteByte(',')
	}
	ordBuilder.WriteByte(')')

	// Build polymorphic per-byte decrypt expression
	zeroExpr := xorInt(0, "zero")
	mask32 := xorInt(0xFFFFFFFF, "m32")
	mask8 := xorInt(0xFF, "m8")
	sh8 := xorInt(8, "sh8")
	sh16 := xorInt(16, "sh16")
	m7 := xorInt(7, "m7")
	mulExpr := xorInt(uint64(mul), "mul")
	incExpr := xorInt(uint64(inc), "inc")
	st0Expr := xorInt(uint64(st0), "st0")

	stepExpr := fmt.Sprintf("%s(%s,((%s[%s]*%s+%s)&%s))", vSet, zeroExpr, vSt, zeroExpr, mulExpr, incExpr, mask32)
	k1Expr := fmt.Sprintf("(%s[%s]&%s)", vSt, zeroExpr, mask8)
	k2Expr := fmt.Sprintf("((%s[%s]>>%s)&%s)", vSt, zeroExpr, sh8, mask8)
	rotExpr := fmt.Sprintf("((%s[%s]>>%s)&%s)", vSt, zeroExpr, sh16, m7)

	var decByteExpr string
	switch variant {
	case 0:
		decByteExpr = fmt.Sprintf("(((%s-%s)&%s)^%s)", vB, k2Expr, mask8, k1Expr)
	case 1:
		decByteExpr = fmt.Sprintf("(((%s^%s)-%s)&%s)", vB, k2Expr, k1Expr, mask8)
	default:
		decByteExpr = fmt.Sprintf("(((lambda %s,%s:(((%s>>%s)|(%s<<(%s-%s)))&%s))((%s^%s),%s))^%s)",
			vV, vR, vV, vR, vV, sh8, vR, mask8, vB, k2Expr, rotExpr, k1Expr)
	}

	// Octal-encoded string constants (zero plaintext identifiers/strings!)
	sBuiltins := encodePythonStringOctal("builtins", false)
	sGetattr := encodePythonStringOctal("getattr", false)
	sGlobals := encodePythonStringOctal("globals", false)
	sExec := encodePythonStringOctal("exec", false)
	sCompile := encodePythonStringOctal("compile", false)
	sBytes := encodePythonStringOctal("bytes", false)
	sMap := encodePythonStringOctal("map", false)
	sZlib := encodePythonStringOctal("zlib", false)
	sDecomp := encodePythonStringOctal("decompress", false)
	sJoin := encodePythonStringOctal("join", false)
	sGet := encodePythonStringOctal("get", false)
	sFile := encodePythonStringOctal("__file__", false)
	sMod := encodePythonStringOctal("<m>", false)
	sGetItem := encodePythonStringOctal("__getitem__", false)
	sSetItem := encodePythonStringOctal("__setitem__", false)

	// Always-zero opaque guard (`(k^k) or (...)`) -> evaluates right side with zero `if`/`else` keywords!
	opqK := binary.BigEndian.Uint32(h[16:20]) | 0x1010101
	opqGuard := fmt.Sprintf("(0x%x^0x%x)", opqK, opqK)

	// NFKC-normalized Unicode obfuscated forms of `vars` and `__import__` (PEP 3131),
	// polymorphically varied per file/layer so zero ASCII `__import__`/`__dict__`/`vars` appear!
	nfkcVars := nfkcObfIdent("vars", h[20])
	nfkcImport := nfkcObfIdent("__import__", h[21])

	// Assemble single-line pure-lambda loader (zero globals pollution, zero ASCII builtins/keywords):
	var sb strings.Builder
	fmt.Fprintf(&sb,
		"%s or(lambda %s:(lambda %s,%s:(lambda %s,%s,%s:(lambda %s:%s[%s](%s[%s](%s(%s(%s),%s)(%s[%s](%s[%s](lambda %s:(%s or %s),%s(b\"\",%s)(%s[%s](%s(%s,%s),%s))))),%s(%s,%s)(%s,%s),%s),%s))(%s(%s,%s)))(%s,%s,[%s]))(%s[%s],%s[%s]()))(%s(%s(%s)))",
		opqGuard,
		vBi,
		vGa, vG,
		vTbl, vOrd, vSt,
		vSet,
		vBi, sExec,
		vBi, sCompile,
		vGa, nfkcImport, sZlib, sDecomp,
		vBi, sBytes,
		vBi, sMap,
		vB, stepExpr, decByteExpr,
		vGa, sJoin,
		vBi, sMap, vGa, vTbl, sGetItem, vOrd,
		vGa, vG, sGet, sFile, sMod,
		sExec, vG,
		vGa, vSt, sSetItem,
		tblBuilder.String(), ordBuilder.String(), st0Expr,
		vBi, sGetattr, vBi, sGlobals,
		nfkcVars, nfkcImport, sBuiltins,
	)
	return sb.String(), nil
}

// nfkcObfIdent maps ASCII letters in an identifier to Mathematical Alphanumeric NFKC-equivalent
// Unicode code points (PEP 3131) and underscores to fullwidth low line U+FF3F (except leading/trailing
// safe pairing), so Python's parser resolves them identically while hiding all ASCII text.
func nfkcObfIdent(ident string, salt byte) string {
	// Mathematical Bold, Italic (skip h), Fraktur, Double-Struck, Bold Fraktur, Sans-Serif Bold, Monospace
	// All lower-case a-z bases where a..z are strictly contiguous & NFKC-normalize to ASCII a..z:
	bases := []rune{
		0x1D41A, // Mathematical Bold Small a..z
		0x1D482, // Mathematical Bold Italic Small a..z
		0x1D51E, // Mathematical Fraktur Small a..z
		0x1D5EE, // Mathematical Sans-Serif Bold Small a..z
		0x1D656, // Mathematical Sans-Serif Bold Italic Small a..z
		0x1D68A, // Mathematical Monospace Small a..z
		0xFF41,  // Fullwidth Latin Small a..z
	}
	var sb strings.Builder
	for idx, r := range ident {
		if r >= 'a' && r <= 'z' {
			base := bases[(int(salt)+idx)%len(bases)]
			sb.WriteRune(base + (r - 'a'))
		} else if r == '_' {
			if idx%2 == 1 {
				sb.WriteRune(0xFF3F) // Fullwidth Low Line -> NFKC '_'
			} else {
				sb.WriteRune('_')
			}
		} else {
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

func encodeBytesOctal(data []byte) string {
	var sb strings.Builder
	sb.Grow(3 + len(data)*4)
	sb.WriteString(`b"`)
	for _, b := range data {
		fmt.Fprintf(&sb, `\%03o`, b)
	}
	sb.WriteByte('"')
	return sb.String()
}
