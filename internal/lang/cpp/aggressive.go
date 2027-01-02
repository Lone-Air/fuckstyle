package cpp

import (
	"crypto/sha256"
	"encoding/binary"
	"slices"
	"strings"

	"fuckstyle/internal/obf"
)

func isCpp98Std(std string) bool {
	switch strings.ToLower(strings.TrimSpace(std)) {
	case "c++98", "c++03", "gnu++98", "gnu++03":
		return true
	default:
		return false
	}
}

func isCpp20Plus(std string) bool {
	switch strings.ToLower(strings.TrimSpace(std)) {
	case "c++20", "gnu++20", "c++23", "gnu++23", "c++26", "gnu++26":
		return true
	default:
		return false
	}
}

var cppMacroableKeywords98 = makeWordSet(
	"class", "struct", "union", "enum", "namespace", "template", "typename",
	"public", "private", "protected", "virtual", "explicit", "friend", "mutable",
	"inline", "static", "extern", "const", "volatile", "typedef", "using",
	"if", "else", "for", "while", "do", "switch", "case", "default",
	"return", "break", "continue", "goto", "sizeof",
	"try", "catch", "throw", "new", "delete", "this",
	"void", "bool", "char", "short", "int", "long", "float", "double", "signed", "unsigned",
	"true", "false",
	"static_cast", "dynamic_cast", "const_cast", "reinterpret_cast", "typeid",
)

var cppMacroableKeywords11 = makeWordSet(
	"auto", "constexpr", "nullptr", "noexcept", "decltype",
	"thread_local", "alignas", "alignof", "static_assert",
	"char16_t", "char32_t",
)

var cppMacroableKeywords20 = makeWordSet(
	"consteval", "constinit", "concept", "requires", "char8_t",
	"co_await", "co_return", "co_yield",
)

var cppMacroableStdlib = makeWordSet(
	"main", "std", "cout", "cerr", "cin", "endl",
	"string", "string_view", "vector", "map", "unordered_map", "set", "unordered_set",
	"pair", "tuple", "optional", "unique_ptr", "shared_ptr", "make_unique", "make_shared",
	"move", "forward", "make_pair", "to_string", "push_back", "emplace_back",
	"size_t", "uint8_t", "uint16_t", "uint32_t", "uint64_t",
	"int8_t", "int16_t", "int32_t", "int64_t", "NULL",
)

// Safe C++ punctuators/operators to macro-alias (never <, >, <<, >>, ::, (, ) to keep templates & macros 100% safe)
var cppMacroablePuncts = makeWordSet(
	"{", "}", ";", "==", "!=", "<=", ">=", "&&", "||", "->",
	"+=", "-=", "*=", "/=", "%=", "++", "--",
)

func isMacroableCppToken(tok token, std string) bool {
	if tok.kind == tokIdent {
		if cppMacroableKeywords98[tok.raw] || cppMacroableStdlib[tok.raw] {
			return true
		}
		if !isCpp98Std(std) && cppMacroableKeywords11[tok.raw] {
			return true
		}
		if isCpp20Plus(std) && cppMacroableKeywords20[tok.raw] {
			return true
		}
		return false
	}
	if tok.kind == tokPunct {
		return cppMacroablePuncts[tok.raw]
	}
	return false
}

func collectUserFuncMacros(emitted []token, ctx *obf.SymbolContext) map[string]bool {
	out := make(map[string]bool)
	for _, tok := range emitted {
		if tok.kind == tokDirective && tok.ppKind == "define" {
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
	for _, obfName := range ctx.EnsureModuleExports(obf.LangCpp, nsCppMacros) {
		if obfName != "" {
			out[obfName] = true
		}
	}
	return out
}

// applyAggressiveCppMacros injects shuffled two-layer #define aliases for C++ keywords and
// safe punctuators/operators, with hygienic #undef at the end of header files.
func applyAggressiveCppMacros(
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

	insertIdx, undefIdx := findCppMacroBounds(emitted, isHdr, guards)
	if insertIdx >= undefIdx {
		return emitted
	}

	userFuncMacros := collectUserFuncMacros(emitted, ctx)
	skipIdx := computeCppMacroSkipIndices(emitted, insertIdx, undefIdx, userFuncMacros)

	usedSet := make(map[string]bool)
	for i := insertIdx; i < undefIdx; i++ {
		if skipIdx[i] {
			continue
		}
		if isMacroableCppToken(emitted[i], std) {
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
		m1 := obf.NextIdent(ctx, "cpp:kw:"+relPath, rawTok, false)
		pairs = append(pairs, macroPair{raw: rawTok, m1: m1})
		aliasOf[rawTok] = m1
	}

	type defEntry struct {
		sortKey uint64
		dir     token
	}
	defs := make([]defEntry, 0, len(pairs))
	for _, p := range pairs {
		h1 := sha256.Sum256([]byte(seed + ":cppdef:" + relPath + ":" + p.raw))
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
		if !skipIdx[i] && isMacroableCppToken(tok, std) {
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

func findCppMacroBounds(emitted []token, isHdr bool, guards map[string]bool) (insertIdx, undefIdx int) {
	n := len(emitted)
	undefIdx = n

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

func computeCppMacroSkipIndices(emitted []token, start, end int, userFuncMacros map[string]bool) map[int]bool {
	skip := make(map[int]bool)
	for i := start; i < end; i++ {
		tok := emitted[i]
		if tok.kind == tokDirective {
			skip[i] = true
			continue
		}
		// Skip [[...]] attributes
		if tok.kind == tokPunct && tok.raw == "[" && i+1 < end && emitted[i+1].kind == tokPunct && emitted[i+1].raw == "[" {
			closeIdx := skipBalanced(emitted, i, "[", "]")
			for k := i; k < closeIdx && k < end; k++ {
				skip[k] = true
			}
			i = closeIdx - 1
			continue
		}
		// Skip `operator...` tokens so `operator==`, `operator->`, `operator new` stay untouched
		if tok.kind == tokIdent && tok.raw == "operator" {
			skip[i] = true
			if i+1 < end {
				skip[i+1] = true
				if emitted[i+1].kind == tokPunct && (emitted[i+1].raw == "(" || emitted[i+1].raw == "[") && i+2 < end {
					skip[i+2] = true
				}
			}
			continue
		}
		// Skip `extern "C"`
		if tok.kind == tokIdent && tok.raw == "extern" && i+1 < end && emitted[i+1].kind == tokString {
			skip[i] = true
			skip[i+1] = true
			continue
		}
		// Skip _Pragma(...) and asm(...)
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
		// Skip user function-like macro invocations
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
