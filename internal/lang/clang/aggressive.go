package clang

import (
	"crypto/sha256"
	"encoding/binary"
	"slices"
	"strings"

	"fuckstyle/internal/obf"
)

func isC89Std(std string) bool {
	switch strings.ToLower(strings.TrimSpace(std)) {
	case "c89", "c90", "gnu89", "gnu90":
		return true
	default:
		return false
	}
}

func isC23Std(std string) bool {
	switch strings.ToLower(strings.TrimSpace(std)) {
	case "c23", "gnu23":
		return true
	default:
		return false
	}
}

var cMacroableKeywordsBase = makeWordSet(
	"if", "else", "for", "while", "do", "switch", "case", "default",
	"return", "break", "continue", "goto", "sizeof",
	"void", "char", "short", "int", "long", "float", "double", "signed", "unsigned",
	"struct", "union", "enum", "typedef", "static", "extern", "const", "volatile", "register",
)

var cMacroableKeywordsC99 = makeWordSet(
	"inline", "restrict", "_Bool",
)

var cMacroableKeywordsC11 = makeWordSet(
	"_Alignas", "_Alignof", "_Atomic", "_Generic", "_Noreturn", "_Static_assert", "_Thread_local",
)

var cMacroableKeywordsC23 = makeWordSet(
	"bool", "true", "false", "nullptr", "constexpr", "typeof", "typeof_unqual",
	"alignas", "alignof", "static_assert", "thread_local",
)

var cMacroableStdlib = makeWordSet(
	"main", "NULL", "EOF", "FILE", "stdin", "stdout", "stderr",
	"size_t", "ssize_t", "ptrdiff_t", "intptr_t", "uintptr_t",
	"int8_t", "int16_t", "int32_t", "int64_t",
	"uint8_t", "uint16_t", "uint32_t", "uint64_t",
	"printf", "fprintf", "sprintf", "snprintf", "puts", "putchar",
	"malloc", "calloc", "realloc", "free",
	"memcpy", "memmove", "memset", "memcmp",
	"strlen", "strcmp", "strncmp", "strcpy", "strncpy", "strcat",
	"exit", "abort", "atoi", "atol", "strtol", "strtoul", "strtod",
)

var cMacroablePuncts = makeWordSet(
	"{", "}", ";", "==", "!=", "<=", ">=", "&&", "||", "->",
	"+=", "-=", "*=", "/=", "%=", "<<", ">>", "++", "--",
)

func isMacroableCToken(tok token, std string) bool {
	if tok.kind == tokIdent {
		if cMacroableKeywordsBase[tok.raw] || cMacroableStdlib[tok.raw] {
			return true
		}
		if !isC89Std(std) && cMacroableKeywordsC99[tok.raw] {
			return true
		}
		if !isC89Std(std) && std != "c99" && std != "gnu99" && cMacroableKeywordsC11[tok.raw] {
			return true
		}
		if isC23Std(std) && cMacroableKeywordsC23[tok.raw] {
			return true
		}
		return false
	}
	if tok.kind == tokPunct {
		return cMacroablePuncts[tok.raw]
	}
	return false
}

// collectUserFuncMacros returns the set of obfuscated names of function-like macros
// defined in this file or present in ctx's header macro table.
func collectUserFuncMacros(emitted []token, ctx *obf.SymbolContext) map[string]bool {
	out := make(map[string]bool)
	for _, tok := range emitted {
		if tok.kind == tokDirective && tok.ppKind == "define" {
			// Parse "#define NAME(" in rewritten raw directive
			rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(tok.raw), "#"))
			rest = strings.TrimSpace(strings.TrimPrefix(rest, "define"))
			i := 0
			for i < len(rest) && isIdentCont(rest[i]) {
				i++
			}
			if i > 0 && i < len(rest) && rest[i] == '(' {
				out[rest[:i]] = true
			}
		}
	}
	// Also include all known obfuscated header macros conservatively
	for _, obfName := range getCMap(ctx, nsCMacros) {
		if obfName != "" {
			out[obfName] = true
		}
	}
	return out
}

// applyAggressiveCMacros injects shuffled two-layer #define aliases for C keywords and safe
// punctuators/operators, replacing their occurrences in the code body. For header files,
// matching #undef directives are emitted before the closing include guard (or EOF).
func applyAggressiveCMacros(
	emitted []token,
	isHdr bool,
	std string,
	relPath string,
	seed string,
	ctx *obf.SymbolContext,
	guards map[string]bool,
) []token {
	if len(emitted) == 0 {
		return emitted
	}

	insertIdx, undefIdx := findCMacroBounds(emitted, isHdr, guards)
	if insertIdx >= undefIdx {
		return emitted
	}

	userFuncMacros := collectUserFuncMacros(emitted, ctx)
	skipIdx := computeCMacroSkipIndices(emitted, insertIdx, undefIdx, userFuncMacros)

	// Collect all distinct macroable tokens present in emitted[insertIdx:undefIdx]
	usedSet := make(map[string]bool)
	for i := insertIdx; i < undefIdx; i++ {
		if skipIdx[i] {
			continue
		}
		if isMacroableCToken(emitted[i], std) {
			usedSet[emitted[i].raw] = true
		}
	}
	if len(usedSet) == 0 {
		return emitted
	}

	usedList := make([]string, 0, len(usedSet))
	for k := range usedSet {
		usedList = append(usedList, k)
	}
	slices.Sort(usedList)

	type macroPair struct {
		raw string
		m1  string
	}
	pairs := make([]macroPair, 0, len(usedList))
	aliasOf := make(map[string]string, len(usedList))
	for _, rawTok := range usedList {
		m1 := obf.NextIdent(ctx, "c:kw:"+relPath, rawTok, false)
		pairs = append(pairs, macroPair{raw: rawTok, m1: m1})
		aliasOf[rawTok] = m1
	}

	type defEntry struct {
		sortKey uint64
		dir     token
	}
	defs := make([]defEntry, 0, len(pairs))
	for _, p := range pairs {
		h1 := sha256.Sum256([]byte(seed + ":cdef:" + relPath + ":" + p.raw))
		defs = append(defs, defEntry{
			sortKey: binary.BigEndian.Uint64(h1[:8]),
			dir:     token{kind: tokDirective, raw: "#define " + p.m1 + " " + p.raw, ppKind: "define"},
		})
	}
	slices.SortFunc(defs, func(a, b defEntry) int {
		if a.sortKey < b.sortKey {
			return -1
		}
		if a.sortKey > b.sortKey {
			return 1
		}
		return strings.Compare(a.dir.raw, b.dir.raw)
	})

	out := make([]token, 0, len(emitted)+len(defs)*2)
	out = append(out, emitted[:insertIdx]...)
	for _, d := range defs {
		out = append(out, d.dir)
	}
	for i := insertIdx; i < undefIdx; i++ {
		tok := emitted[i]
		if !skipIdx[i] && isMacroableCToken(tok, std) {
			if alias, ok := aliasOf[tok.raw]; ok {
				out = append(out, token{kind: tokIdent, raw: alias})
				continue
			}
		}
		out = append(out, tok)
	}
	if isHdr {
		for _, p := range pairs {
			out = append(out, token{kind: tokDirective, raw: "#undef " + p.m1, ppKind: "undef"})
		}
	}
	out = append(out, emitted[undefIdx:]...)
	return out
}

func findCMacroBounds(emitted []token, isHdr bool, guards map[string]bool) (insertIdx, undefIdx int) {
	n := len(emitted)
	undefIdx = n

	// Detect classic header include guard: #ifndef GUARD / #define GUARD ... #endif
	if isHdr {
		guardStart := -1
		for i := 0; i+1 < n; i++ {
			if emitted[i].kind != tokDirective {
				break
			}
			if emitted[i].ppKind == "ifndef" && len(emitted[i].ppParts) >= 2 &&
				guards[emitted[i].ppParts[1].raw] &&
				emitted[i+1].kind == tokDirective && emitted[i+1].ppKind == "define" {
				guardStart = i + 2
				break
			}
			if emitted[i].ppKind != "pragma" {
				break
			}
		}
		if guardStart >= 0 {
			insertIdx = guardStart
			for insertIdx < n && emitted[insertIdx].kind == tokDirective &&
				(emitted[insertIdx].ppKind == "include" || emitted[insertIdx].ppKind == "include_next" || emitted[insertIdx].ppKind == "pragma") {
				insertIdx++
			}
			// Locate matching #endif at the end of the header
			for j := n - 1; j >= insertIdx; j-- {
				if emitted[j].kind == tokDirective && emitted[j].ppKind == "endif" {
					undefIdx = j
					break
				}
				if emitted[j].kind != tokDirective {
					break
				}
			}
			return insertIdx, undefIdx
		}
	}

	// Non-guarded file: insert after leading depth-0 #include/#pragma directives
	ifDepth := 0
	lastSafe := 0
	for i := 0; i < n; i++ {
		tok := emitted[i]
		if tok.kind != tokDirective {
			if ifDepth == 0 {
				break
			}
			continue
		}
		switch tok.ppKind {
		case "if", "ifdef", "ifndef":
			ifDepth++
		case "endif":
			if ifDepth > 0 {
				ifDepth--
			}
			if ifDepth == 0 {
				lastSafe = i + 1
			}
		case "include", "include_next", "pragma":
			if ifDepth == 0 {
				lastSafe = i + 1
			}
		}
	}
	return lastSafe, n
}

func computeCMacroSkipIndices(emitted []token, start, end int, userFuncMacros map[string]bool) map[int]bool {
	skip := make(map[int]bool)
	for i := start; i < end; i++ {
		tok := emitted[i]
		if tok.kind == tokDirective {
			skip[i] = true
			continue
		}
		if tok.kind == tokIdent && (tok.raw == "_Pragma" || tok.raw == "asm" || tok.raw == "__asm__" || tok.raw == "__asm") {
			skip[i] = true
			j := i + 1
			if j < end && emitted[j].kind == tokIdent && (emitted[j].raw == "volatile" || emitted[j].raw == "__volatile__" || emitted[j].raw == "goto") {
				skip[j] = true
				j++
			}
			if j < end && emitted[j].kind == tokPunct && emitted[j].raw == "(" {
				closeIdx := skipBalanced(emitted, j, "(", ")")
				for k := j; k < closeIdx && k < end; k++ {
					skip[k] = true
				}
				i = closeIdx - 1
			}
			continue
		}
		if tok.kind == tokIdent && userFuncMacros[tok.raw] {
			if i+1 < end && emitted[i+1].kind == tokPunct && emitted[i+1].raw == "(" {
				closeIdx := skipBalanced(emitted, i+1, "(", ")")
				for k := i; k < closeIdx && k < end; k++ {
					skip[k] = true
				}
				i = closeIdx - 1
			}
		}
	}
	return skip
}
