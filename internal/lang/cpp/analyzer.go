package cpp

import (
	"strings"

	"fuckstyle/internal/obf"
)

const (
	nsCppGuards = "guards"
	nsCppMacros = "macros"
	nsCppTypes  = "types"
	nsCppSyms   = "syms"
)

func makeWordSet(words ...string) map[string]bool {
	m := make(map[string]bool, len(words))
	for _, w := range words {
		m[w] = true
	}
	return m
}

var cppExtraReserved = makeWordSet(
	// Compiler/preprocessor builtins
	"__asm", "__asm__", "__attribute__", "__attribute", "__extension__",
	"__inline", "__inline__", "__restrict", "__restrict__", "__typeof", "__typeof__",
	"__FUNCTION__", "__PRETTY_FUNCTION__", "__func__", "__LINE__", "__FILE__",
	"__DATE__", "__TIME__", "__cplusplus", "__STDC__", "defined", "_Pragma", "offsetof",
	"va_list", "va_start", "va_end", "va_arg", "va_copy",
	// Common C++ stdlib member names & free functions (never rename!)
	"begin", "end", "cbegin", "cend", "rbegin", "rend",
	"size", "length", "empty", "capacity", "reserve", "resize", "clear", "shrink_to_fit",
	"push_back", "pop_back", "emplace_back", "push_front", "pop_front", "emplace_front",
	"push", "pop", "top", "front", "back", "at", "data", "c_str", "substr", "append",
	"insert", "emplace", "erase", "find", "rfind", "count", "contains", "starts_with", "ends_with",
	"first", "second", "get", "reset", "release", "swap", "value", "value_or", "has_value",
	"error", "has_error", "what", "str", "good", "eof", "fail", "bad", "open", "close", "is_open",
	"getline", "read", "write", "flush", "setf", "precision", "width", "fill",
	"fixed", "setprecision", "setw", "left", "right", "hex", "dec", "oct", "boolalpha",
	"npos", "value_type", "iterator", "const_iterator", "size_type", "difference_type",
	"type", "min", "max", "lowest", "digits", "infinity", "quiet_NaN",
	"make_pair", "make_tuple", "tie", "get", "apply", "visit", "holds_alternative",
	"back_inserter", "distance", "advance", "next", "prev",
	"all_of", "any_of", "none_of", "for_each", "count_if", "find_if",
	"remove", "remove_if", "unique", "lower_bound", "upper_bound", "binary_search",
	"stable_sort", "partial_sort", "nth_element", "iota", "reduce", "inner_product",
	"abs", "fabs", "sqrt", "pow", "sin", "cos", "tan", "floor", "ceil", "round", "log", "exp",
	"printf", "fprintf", "sprintf", "snprintf", "puts", "putchar", "getchar",
	"malloc", "calloc", "realloc", "free", "memcpy", "memmove", "memset", "memcmp",
	"strlen", "strcmp", "strncmp", "strcpy", "strncpy", "strcat", "exit", "abort",
	"atoi", "atol", "strtol", "strtoul", "strtod",
	"assert", "NULL", "EOF", "EXIT_SUCCESS", "EXIT_FAILURE",
	"size_t", "ssize_t", "ptrdiff_t", "intptr_t", "uintptr_t",
	"int8_t", "int16_t", "int32_t", "int64_t", "uint8_t", "uint16_t", "uint32_t", "uint64_t",
	"stdin", "stdout", "stderr", "FILE", "tm", "timespec",
	"ranges", "views", "chrono", "filesystem", "literals", "string_literals",
	"placeholders", "this_thread", "thread", "mutex", "lock_guard", "unique_lock", "atomic",
	"seconds", "milliseconds", "microseconds", "nanoseconds", "steady_clock", "system_clock",
	"path", "regex", "smatch", "regex_match", "regex_search", "regex_replace",
	"shared_from_this", "enable_shared_from_this",
	"nodiscard", "maybe_unused", "fallthrough", "deprecated", "noreturn", "likely", "unlikely",
	"override", "final",
)

var cppTypeKeywords = makeWordSet(
	"void", "bool", "char", "wchar_t", "char8_t", "char16_t", "char32_t",
	"short", "int", "long", "float", "double", "signed", "unsigned", "auto",
)

var cppDeclQualifiers = makeWordSet(
	"const", "volatile", "mutable", "static", "extern", "register", "thread_local",
	"inline", "virtual", "explicit", "friend", "constexpr", "consteval", "constinit",
	"typename", "typedef", "signed", "unsigned",
)

var cppStmtKeywords = makeWordSet(
	"if", "else", "for", "while", "do", "switch", "case", "default",
	"return", "break", "continue", "goto", "try", "catch", "throw",
	"new", "delete", "sizeof", "alignof", "typeid", "decltype", "noexcept",
	"co_await", "co_return", "co_yield", "requires", "static_assert",
)

func isCppReserved(name string) bool {
	if name == "" {
		return true
	}
	if obf.IsReservedWord(obf.LangCpp, name) || cppExtraReserved[name] {
		return true
	}
	if cppTypeKeywords[name] || cppDeclQualifiers[name] || cppStmtKeywords[name] {
		return true
	}
	return false
}

func isHeaderFile(relPath string) bool {
	low := strings.ToLower(relPath)
	return strings.HasSuffix(low, ".hpp") || strings.HasSuffix(low, ".hh") || strings.HasSuffix(low, ".hxx") || strings.HasSuffix(low, ".h")
}

func skipBalanced(toks []token, openIdx int, openP, closeP string) int {
	depth := 0
	for i := openIdx; i < len(toks); i++ {
		if toks[i].kind == tokPunct {
			if toks[i].raw == openP {
				depth++
			} else if toks[i].raw == closeP {
				depth--
				if depth == 0 {
					return i + 1
				}
			}
		}
	}
	return len(toks)
}

func skipAngleBalanced(toks []token, openIdx int) int {
	depth := 0
	paren := 0
	for i := openIdx; i < len(toks); i++ {
		t := toks[i]
		if t.kind == tokPunct {
			switch t.raw {
			case "(":
				paren++
			case ")":
				if paren > 0 {
					paren--
				}
			case "<":
				if paren == 0 {
					depth++
				}
			case ">":
				if paren == 0 {
					depth--
					if depth <= 0 {
						return i + 1
					}
				}
			case ">>":
				if paren == 0 {
					depth -= 2
					if depth <= 0 {
						return i + 1
					}
				}
			case ";", "{":
				if depth > 0 {
					return openIdx + 1
				}
			}
		}
	}
	return len(toks)
}

// collectCppExports scans a C++ source or header file and registers project-wide user symbols
// (namespaces, classes/structs/enums, typedefs/using aliases, functions/methods, member fields,
// enum constants, globals, and header macros) in ctx so multi-file builds and dynamic `add`
// resolve every cross-file reference identically.
func collectCppExports(toks []token, relPath string, ctx *obf.SymbolContext) {
	ctx.EnsureInitialized()
	guards := ctx.EnsureModuleExports(obf.LangCpp, nsCppGuards)
	macros := ctx.EnsureModuleExports(obf.LangCpp, nsCppMacros)
	types := ctx.EnsureModuleExports(obf.LangCpp, nsCppTypes)
	syms := ctx.EnsureModuleExports(obf.LangCpp, nsCppSyms)

	isHdr := isHeaderFile(relPath)

	// 1. Detect header include guard
	if isHdr {
		for i := 0; i+1 < len(toks); i++ {
			if toks[i].kind != tokDirective {
				break
			}
			if toks[i].ppKind == "ifndef" && len(toks[i].ppParts) >= 2 && toks[i].ppParts[1].kind == tokIdent {
				g := toks[i].ppParts[1].raw
				if toks[i+1].kind == tokDirective && toks[i+1].ppKind == "define" &&
					len(toks[i+1].ppParts) >= 2 && toks[i+1].ppParts[1].raw == g {
					guards[g] = g
					break
				}
			}
			if toks[i].ppKind != "pragma" {
				break
			}
		}
	}

	// 2. Collect header #define macros (excluding include guards & reserved names)
	if isHdr {
		for _, tok := range toks {
			if tok.kind == tokDirective && tok.ppKind == "define" && len(toks) > 0 &&
				len(tok.ppParts) >= 2 && tok.ppParts[1].kind == tokIdent {
				name := tok.ppParts[1].raw
				if guards[name] != "" || isCppReserved(name) {
					continue
				}
				obfName := obf.EnsureGlobalSymbol(ctx, obf.LangCpp, name, false)
				macros[name] = obfName
				syms[name] = obfName
			}
		}
	}

	// 3. Collect project symbols from declarations (namespace, class, struct, enum, using, typedef,
	//    functions, methods, member fields, globals).
	collectCppBlockDecls(toks, 0, len(toks), false, ctx, types, syms, macros)
}

func registerCppType(ctx *obf.SymbolContext, types, syms map[string]string, name string) {
	if isCppReserved(name) {
		return
	}
	obfName := obf.EnsureGlobalSymbol(ctx, obf.LangCpp, name, false)
	types[name] = obfName
	syms[name] = obfName
}

func registerCppSym(ctx *obf.SymbolContext, syms map[string]string, name string) {
	if isCppReserved(name) {
		return
	}
	obfName := obf.EnsureGlobalSymbol(ctx, obf.LangCpp, name, false)
	syms[name] = obfName
}

func collectCppBlockDecls(
	toks []token,
	start, end int,
	inClass bool,
	ctx *obf.SymbolContext,
	types, syms, macros map[string]string,
) {
	i := start
	for i < end {
		t := toks[i]
		if t.kind == tokDirective {
			i++
			continue
		}
		if t.kind == tokPunct && t.raw == ";" {
			i++
			continue
		}
		// Skip C++ attributes [[...]]
		if t.kind == tokPunct && t.raw == "[" && i+1 < end && toks[i+1].kind == tokPunct && toks[i+1].raw == "[" {
			i = skipBalanced(toks, i, "[", "]")
			continue
		}
		// Skip access specifiers `public:` / `private:` / `protected:`
		if t.kind == tokIdent && (t.raw == "public" || t.raw == "private" || t.raw == "protected") &&
			i+1 < end && toks[i+1].kind == tokPunct && toks[i+1].raw == ":" {
			i += 2
			continue
		}
		// Skip `extern "C" { ... }` (preserve C ABI linkage names!)
		if t.kind == tokIdent && t.raw == "extern" && i+1 < end && toks[i+1].kind == tokString {
			j := i + 2
			if j < end && toks[j].kind == tokPunct && toks[j].raw == "{" {
				i = skipBalanced(toks, j, "{", "}")
			} else {
				i = skipToSemiOrBrace(toks, j, end)
			}
			continue
		}
		// Skip `template <...>` prefix
		if t.kind == tokIdent && t.raw == "template" && i+1 < end && toks[i+1].kind == tokPunct && toks[i+1].raw == "<" {
			i = skipAngleBalanced(toks, i+1)
			continue
		}
		// `namespace Foo { ... }` or `namespace Foo::Bar { ... }`
		if t.kind == tokIdent && t.raw == "namespace" {
			j := i + 1
			for j < end && toks[j].kind == tokIdent {
				if !isCppReserved(toks[j].raw) {
					registerCppType(ctx, types, syms, toks[j].raw)
				}
				j++
				if j < end && toks[j].kind == tokPunct && toks[j].raw == "::" {
					j++
					continue
				}
				break
			}
			if j < end && toks[j].kind == tokPunct && toks[j].raw == "{" {
				bodyEnd := skipBalanced(toks, j, "{", "}")
				collectCppBlockDecls(toks, j+1, bodyEnd-1, false, ctx, types, syms, macros)
				i = bodyEnd
				continue
			}
			i = skipToSemiOrBrace(toks, j, end)
			continue
		}
		// `using Alias = Type;` (ignore `using namespace ...;` and `using std::...;`)
		if t.kind == tokIdent && t.raw == "using" {
			if i+2 < end && toks[i+1].kind == tokIdent && toks[i+2].kind == tokPunct && toks[i+2].raw == "=" {
				registerCppType(ctx, types, syms, toks[i+1].raw)
			}
			i = skipToSemiOrBrace(toks, i+1, end)
			continue
		}
		// `class Foo`, `struct Bar`, `union Baz`
		if t.kind == tokIdent && (t.raw == "class" || t.raw == "struct" || t.raw == "union") {
			j := i + 1
			// Skip [[...]] or alignment/export attributes before class name
			for j < end && toks[j].kind == tokPunct && toks[j].raw == "[" {
				j = skipBalanced(toks, j, "[", "]")
			}
			className := ""
			if j < end && toks[j].kind == tokIdent {
				// Look ahead: if followed by `{`, `:`, `;`, `final`, `<` it's a class/struct declaration/definition
				k := j + 1
				if k < end && ((toks[k].kind == tokPunct && (toks[k].raw == "{" || toks[k].raw == ":" || toks[k].raw == ";")) ||
					(toks[k].kind == tokIdent && toks[k].raw == "final")) {
					className = toks[j].raw
					registerCppType(ctx, types, syms, className)
					j = k
				}
			}
			if className != "" {
				// Scan to '{' or ';'
				for j < end && !(toks[j].kind == tokPunct && (toks[j].raw == "{" || toks[j].raw == ";")) {
					j++
				}
				if j < end && toks[j].kind == tokPunct && toks[j].raw == "{" {
					bodyEnd := skipBalanced(toks, j, "{", "}")
					collectCppBlockDecls(toks, j+1, bodyEnd-1, true, ctx, types, syms, macros)
					// Check for trailing variable declarators after `}` before `;`
					i = bodyEnd
					continue
				}
				if j < end {
					i = j + 1
					continue
				}
			}
		}
		// `enum [class|struct] Name [: Type] { A, B, ... }`
		if t.kind == tokIdent && t.raw == "enum" {
			j := i + 1
			if j < end && toks[j].kind == tokIdent && (toks[j].raw == "class" || toks[j].raw == "struct") {
				j++
			}
			if j < end && toks[j].kind == tokIdent {
				registerCppType(ctx, types, syms, toks[j].raw)
				j++
			}
			for j < end && !(toks[j].kind == tokPunct && (toks[j].raw == "{" || toks[j].raw == ";")) {
				j++
			}
			if j < end && toks[j].kind == tokPunct && toks[j].raw == "{" {
				bodyEnd := skipBalanced(toks, j, "{", "}")
				collectCppEnumItems(toks[j+1:bodyEnd-1], ctx, syms)
				i = bodyEnd
				continue
			}
			i = skipToSemiOrBrace(toks, j, end)
			continue
		}
		// `concept Name = ...;` (C++20)
		if t.kind == tokIdent && t.raw == "concept" && i+1 < end && toks[i+1].kind == tokIdent {
			registerCppType(ctx, types, syms, toks[i+1].raw)
			i = skipToSemiOrBrace(toks, i+2, end)
			continue
		}
		// `static_assert(...)`
		if t.kind == tokIdent && t.raw == "static_assert" {
			i = skipToSemiOrBrace(toks, i+1, end)
			continue
		}

		// General declaration: function/method, typedef, member variable, or global variable
		declEnd, hasBody, bodyOpen := scanCppDecl(toks, i, end)
		header := toks[i:declEnd]
		if hasBody && bodyOpen > i {
			header = toks[i:bodyOpen]
		}
		collectCppHeaderNames(header, hasBody, inClass, ctx, types, syms, macros)
		i = declEnd
	}
}

func collectCppEnumItems(body []token, ctx *obf.SymbolContext, syms map[string]string) {
	paren := 0
	atStart := true
	for _, t := range body {
		if t.kind == tokDirective {
			continue
		}
		if t.kind == tokPunct {
			switch t.raw {
			case "(":
				paren++
			case ")":
				if paren > 0 {
					paren--
				}
			case ",":
				if paren == 0 {
					atStart = true
				}
			case "=":
				atStart = false
			}
			continue
		}
		if atStart && paren == 0 && t.kind == tokIdent {
			registerCppSym(ctx, syms, t.raw)
			atStart = false
		}
	}
}

func skipToSemiOrBrace(toks []token, start, end int) int {
	paren, brace, bracket := 0, 0, 0
	for i := start; i < end; i++ {
		if toks[i].kind == tokPunct {
			switch toks[i].raw {
			case "(":
				paren++
			case ")":
				if paren > 0 {
					paren--
				}
			case "[":
				bracket++
			case "]":
				if bracket > 0 {
					bracket--
				}
			case "{":
				brace++
			case "}":
				if brace > 0 {
					brace--
					if brace == 0 && paren == 0 {
						return i + 1
					}
				}
			case ";":
				if paren == 0 && brace == 0 && bracket == 0 {
					return i + 1
				}
			}
		}
	}
	return end
}

func scanCppDecl(toks []token, start, end int) (declEnd int, hasBody bool, bodyOpen int) {
	paren, bracket, angle := 0, 0, 0
	sawParenClose := false
	for i := start; i < end; i++ {
		t := toks[i]
		if t.kind == tokDirective {
			continue
		}
		if t.kind == tokPunct {
			switch t.raw {
			case "(":
				paren++
			case ")":
				if paren > 0 {
					paren--
					if paren == 0 {
						sawParenClose = true
					}
				}
			case "[":
				bracket++
			case "]":
				if bracket > 0 {
					bracket--
				}
			case "<":
				if paren == 0 && bracket == 0 {
					angle++
				}
			case ">":
				if paren == 0 && bracket == 0 && angle > 0 {
					angle--
				}
			case ">>":
				if paren == 0 && bracket == 0 && angle > 0 {
					angle -= 2
					if angle < 0 {
						angle = 0
					}
				}
			case ";":
				if paren == 0 && bracket == 0 {
					return i + 1, false, -1
				}
			case "{":
				if paren == 0 && bracket == 0 {
					// If preceded by `=` or type init like `int x{1};` vs function body `foo(...) {`
					if sawParenClose && !prevIsEquals(toks, start, i) {
						closeIdx := skipBalanced(toks, i, "{", "}")
						return closeIdx, true, i
					}
					// Brace initializer `{ ... }` - skip it and continue to `;`
					i = skipBalanced(toks, i, "{", "}") - 1
				}
			}
		}
	}
	return end, false, -1
}

func prevIsEquals(toks []token, start, idx int) bool {
	for j := idx - 1; j >= start; j-- {
		if toks[j].kind == tokDirective {
			continue
		}
		return toks[j].kind == tokPunct && toks[j].raw == "="
	}
	return false
}

func collectCppHeaderNames(
	header []token,
	hasBody bool,
	inClass bool,
	ctx *obf.SymbolContext,
	types, syms, macros map[string]string,
) {
	if len(header) == 0 {
		return
	}
	// Check `typedef`
	isTypedef := false
	isStatic := false
	for _, t := range header {
		if t.kind == tokIdent && t.raw == "typedef" {
			isTypedef = true
		}
		if t.kind == tokIdent && t.raw == "static" {
			isStatic = true
		}
		if t.kind == tokPunct && (t.raw == "(" || t.raw == "=" || t.raw == ";") {
			break
		}
	}
	// File-scope `static` in a .cpp (not inside a class) is TU-local: do NOT add to global symbols!
	if isStatic && !inClass && !isTypedef {
		return
	}

	// If this is a function/method declaration or definition, find the identifier immediately before `(`
	// (handling `Foo::bar(...)`, skipping `operator...(...)` and constructor member-initializer lists `: x(1)`).
	parenIdx := findMainFuncParen(header)
	if parenIdx > 0 {
		// Check if it's an `operator` overload
		for k := parenIdx - 1; k >= 0; k-- {
			if header[k].kind == tokIdent && header[k].raw == "operator" {
				return
			}
			if header[k].kind == tokPunct && (header[k].raw == ";" || header[k].raw == "}") {
				break
			}
		}
		// Name token right before `(` (or before `<...>` template specialization before `(`)
		nameIdx := parenIdx - 1
		if nameIdx >= 0 && header[nameIdx].kind == tokPunct && header[nameIdx].raw == ">" {
			// Skip template args backward? Rare on declarations; skip if so.
			return
		}
		if nameIdx >= 0 && header[nameIdx].kind == tokIdent {
			// Destructor `~Name()` or constructor/method `Name()`
			name := header[nameIdx].raw
			if !isCppReserved(name) && macros[name] == "" {
				registerCppSym(ctx, syms, name)
			}
			return
		}
	}

	// Otherwise, variable / field / typedef declaration: find declarator name(s) before `=`, `{`, `[`, `,`, `;`
	// Skip leading qualifiers and type name (including `std::vector<int>`).
	names := extractCppVarDeclNames(header)
	for _, name := range names {
		if isCppReserved(name) || macros[name] != "" {
			continue
		}
		if isTypedef {
			registerCppType(ctx, types, syms, name)
		} else {
			registerCppSym(ctx, syms, name)
		}
	}
}

func findMainFuncParen(header []token) int {
	angle := 0
	bracket := 0
	for i := 0; i < len(header); i++ {
		t := header[i]
		if t.kind == tokPunct {
			switch t.raw {
			case "[":
				bracket++
			case "]":
				if bracket > 0 {
					bracket--
				}
			case "<":
				if bracket == 0 {
					angle++
				}
			case ">":
				if bracket == 0 && angle > 0 {
					angle--
				}
			case ">>":
				if bracket == 0 && angle > 0 {
					angle -= 2
					if angle < 0 {
						angle = 0
					}
				}
			case "=":
				// Variable initializer `int x = foo();` -> NOT a function declaration!
				if angle == 0 && bracket == 0 {
					return -1
				}
			case "(":
				if angle == 0 && bracket == 0 {
					// Make sure previous token is an identifier (not `typedef int (*fp)(...)` or `decltype(...)`)
					if i > 0 && header[i-1].kind == tokIdent {
						prev := header[i-1].raw
						if prev != "decltype" && prev != "alignas" && prev != "noexcept" && prev != "static_assert" && prev != "__attribute__" {
							return i
						}
					}
				}
			}
		}
	}
	return -1
}

// extractCppVarDeclNames extracts variable/field/typedef names from a simple C++ declaration header.
func extractCppVarDeclNames(header []token) []string {
	// Skip leading type specifiers (including qualified names `a::b<T>`), then collect identifier(s)
	// before `=`, `{`, `[`, `,`, `;`.
	i := skipCppTypePrefix(header, 0)
	if i >= len(header) {
		return nil
	}
	var names []string
	for i < len(header) {
		// Skip pointers/refs/qualifiers
		for i < len(header) {
			t := header[i]
			if t.kind == tokPunct && (t.raw == "*" || t.raw == "&" || t.raw == "&&") {
				i++
				continue
			}
			if t.kind == tokIdent && cppDeclQualifiers[t.raw] {
				i++
				continue
			}
			break
		}
		if i < len(header) && header[i].kind == tokIdent {
			// Skip qualified prefix `Cls::var` -> take final ident
			j := i
			for j+2 < len(header) && header[j+1].kind == tokPunct && header[j+1].raw == "::" && header[j+2].kind == tokIdent {
				j += 2
			}
			names = append(names, header[j].raw)
			i = j + 1
		}
		// Skip until `,` at depth 0
		paren, brace, bracket, angle := 0, 0, 0, 0
		for i < len(header) {
			t := header[i]
			if t.kind == tokPunct {
				switch t.raw {
				case "(":
					paren++
				case ")":
					if paren > 0 {
						paren--
					}
				case "{":
					brace++
				case "}":
					if brace > 0 {
						brace--
					}
				case "[":
					bracket++
				case "]":
					if bracket > 0 {
						bracket--
					}
				case "<":
					if paren == 0 && brace == 0 && bracket == 0 {
						angle++
					}
				case ">":
					if paren == 0 && brace == 0 && bracket == 0 && angle > 0 {
						angle--
					}
				case ",":
					if paren == 0 && brace == 0 && bracket == 0 && angle == 0 {
						i++
						goto nextDecl
					}
				case ";":
					if paren == 0 && brace == 0 && bracket == 0 {
						return names
					}
				}
			}
			i++
		}
	nextDecl:
	}
	return names
}

func skipCppTypePrefix(toks []token, start int) int {
	i := start
	n := len(toks)
	sawType := false
	for i < n {
		t := toks[i]
		if t.kind == tokDirective {
			i++
			continue
		}
		if t.kind == tokPunct && t.raw == "[" && i+1 < n && toks[i+1].kind == tokPunct && toks[i+1].raw == "[" {
			i = skipBalanced(toks, i, "[", "]")
			continue
		}
		if t.kind == tokPunct && t.raw == "::" && !sawType {
			i++
			continue
		}
		if t.kind != tokIdent {
			break
		}
		w := t.raw
		if cppDeclQualifiers[w] {
			i++
			continue
		}
		if w == "decltype" || w == "alignas" || w == "__attribute__" {
			i++
			if i < n && toks[i].kind == tokPunct && toks[i].raw == "(" {
				i = skipBalanced(toks, i, "(", ")")
			}
			if w == "decltype" {
				sawType = true
			}
			continue
		}
		if w == "struct" || w == "class" || w == "union" || w == "enum" {
			sawType = true
			i++
			if i < n && toks[i].kind == tokIdent {
				i++
			}
			if i < n && toks[i].kind == tokPunct && toks[i].raw == "{" {
				i = skipBalanced(toks, i, "{", "}")
			}
			continue
		}
		if cppTypeKeywords[w] {
			sawType = true
			i++
			continue
		}
		if !sawType {
			// Consume qualified type name `ns::Type<Args>`
			sawType = true
			i++
			for i < n {
				if toks[i].kind == tokPunct && toks[i].raw == "::" && i+1 < n && toks[i+1].kind == tokIdent {
					i += 2
					continue
				}
				if toks[i].kind == tokPunct && toks[i].raw == "<" {
					i = skipAngleBalanced(toks, i)
					continue
				}
				break
			}
			continue
		}
		break
	}
	return i
}
