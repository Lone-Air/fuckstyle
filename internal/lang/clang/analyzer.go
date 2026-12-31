package clang

import (
	"maps"
	"strings"

	"fuckstyle/internal/obf"
)

const (
	nsCGuards   = "guards"
	nsCTags     = "tags"
	nsCFields   = "fields"
	nsCTypedefs = "typedefs"
	nsCMacros   = "macros"
)

var cExtraReserved = makeWordSet(
	// C11 / GCC / extensions
	"asm", "__asm", "__asm__", "__attribute__", "__attribute", "__extension__",
	"__inline", "__inline__", "__restrict", "__restrict__", "__typeof", "__typeof__",
	"__builtin_va_list", "va_list", "va_start", "va_end", "va_arg", "va_copy",
	"offsetof", "_Pragma", "defined",
	"__FUNCTION__", "__PRETTY_FUNCTION__", "__func__", "__LINE__", "__FILE__",
	"__DATE__", "__TIME__", "__STDC__", "__STDC_VERSION__", "__STDC_HOSTED__",
	// Standard types & limits
	"int_least8_t", "int_least16_t", "int_least32_t", "int_least64_t",
	"uint_least8_t", "uint_least16_t", "uint_least32_t", "uint_least64_t",
	"int_fast8_t", "int_fast16_t", "int_fast32_t", "int_fast64_t",
	"uint_fast8_t", "uint_fast16_t", "uint_fast32_t", "uint_fast64_t",
	"intmax_t", "uintmax_t", "wchar_t", "wint_t", "off_t", "pid_t",
	"uid_t", "gid_t", "mode_t", "time_t", "clock_t", "sig_atomic_t",
	"div_t", "ldiv_t", "lldiv_t", "imaxdiv_t",
	"INT8_MIN", "INT8_MAX", "UINT8_MAX",
	"INT16_MIN", "INT16_MAX", "UINT16_MAX",
	"INT32_MIN", "INT32_MAX", "UINT32_MAX",
	"INT64_MIN", "INT64_MAX", "UINT64_MAX",
	"INT_MIN", "INT_MAX", "UINT_MAX",
	"LONG_MIN", "LONG_MAX", "ULONG_MAX",
	"LLONG_MIN", "LLONG_MAX", "ULLONG_MAX",
	"SIZE_MAX", "CHAR_BIT", "CHAR_MIN", "CHAR_MAX",
	// stdio / stdlib / string / ctype / math / time / errno / unistd
	"SEEK_SET", "SEEK_CUR", "SEEK_END", "BUFSIZ", "FILENAME_MAX", "FOPEN_MAX", "TMP_MAX",
	"fopen", "fclose", "freopen", "fflush", "fread", "fwrite",
	"fgetc", "getc", "getchar", "fgets", "fputc", "putc", "putchar", "fputs", "puts",
	"ungetc", "fseek", "ftell", "rewind", "fgetpos", "fsetpos", "feof", "ferror", "clearerr",
	"perror", "remove", "rename", "tmpfile", "tmpnam",
	"vprintf", "vfprintf", "vsprintf", "vsnprintf", "fscanf", "vfscanf", "vscanf", "vsscanf",
	"setbuf", "setvbuf",
	"strtoll", "strtoull", "strtof", "strtold", "atof", "atoll",
	"rand", "srand", "system", "getenv", "atexit", "quick_exit", "at_quick_exit", "_Exit",
	"abs", "labs", "llabs", "div", "ldiv", "lldiv", "aligned_alloc",
	"strncat", "strrchr", "strspn", "strcspn", "strpbrk", "strtok", "strerror", "strdup", "strndup",
	"isalpha", "isdigit", "isalnum", "isspace", "isupper", "islower", "isprint", "iscntrl",
	"isxdigit", "ispunct", "isgraph", "tolower", "toupper",
	"sin", "cos", "tan", "asin", "acos", "atan", "atan2", "sinh", "cosh", "tanh",
	"exp", "log", "log10", "log2", "pow", "sqrt", "cbrt", "hypot", "ceil", "floor",
	"round", "trunc", "fabs", "fmod", "remainder", "isnan", "isinf", "isfinite",
	"M_PI", "M_E", "HUGE_VAL", "NAN", "INFINITY",
	"time", "clock", "difftime", "mktime", "gmtime", "localtime", "strftime", "asctime", "ctime", "timespec_get",
	"assert", "NDEBUG", "EDOM", "ERANGE", "EILSEQ", "ENOENT", "EACCES", "EINVAL", "ENOMEM", "EIO", "EAGAIN",
	"signal", "raise", "SIGINT", "SIGTERM", "SIGKILL", "SIGSEGV", "SIG_DFL", "SIG_IGN", "SIG_ERR",
	"read", "write", "close", "open", "lseek", "stat", "fstat", "lstat", "access", "unlink",
	"STDIN_FILENO", "STDOUT_FILENO", "STDERR_FILENO",
	"O_RDONLY", "O_WRONLY", "O_RDWR", "O_CREAT", "O_TRUNC", "O_APPEND",
	"PRId32", "PRId64", "PRIu32", "PRIu64", "PRIx32", "PRIx64", "PRIX64",
)

var cStdlibTags = makeWordSet(
	"tm", "stat", "timespec", "timeval", "timezone", "lconv", "dirent",
	"sockaddr", "sockaddr_in", "sockaddr_in6", "sockaddr_storage", "addrinfo",
	"hostent", "pollfd", "rlimit", "sigaction", "iovec", "_IO_FILE",
)

var cStdlibTypeNames = makeWordSet(
	"void", "char", "short", "int", "long", "float", "double", "signed", "unsigned",
	"_Bool", "bool", "_Complex", "_Imaginary",
	"size_t", "ssize_t", "ptrdiff_t", "intptr_t", "uintptr_t",
	"int8_t", "int16_t", "int32_t", "int64_t",
	"uint8_t", "uint16_t", "uint32_t", "uint64_t",
	"int_least8_t", "int_least16_t", "int_least32_t", "int_least64_t",
	"uint_least8_t", "uint_least16_t", "uint_least32_t", "uint_least64_t",
	"int_fast8_t", "int_fast16_t", "int_fast32_t", "int_fast64_t",
	"uint_fast8_t", "uint_fast16_t", "uint_fast32_t", "uint_fast64_t",
	"intmax_t", "uintmax_t", "wchar_t", "wint_t", "off_t", "pid_t",
	"uid_t", "gid_t", "mode_t", "time_t", "clock_t", "sig_atomic_t",
	"FILE", "va_list", "div_t", "ldiv_t", "lldiv_t", "imaxdiv_t",
	"__builtin_va_list",
)

var cDeclQualifiers = makeWordSet(
	"const", "volatile", "restrict", "_Atomic",
	"static", "extern", "auto", "register", "typedef",
	"inline", "_Noreturn", "_Alignas",
	"__inline", "__inline__", "__restrict", "__restrict__",
)

var cStmtKeywords = makeWordSet(
	"if", "else", "for", "while", "do", "switch", "case", "default",
	"return", "break", "continue", "goto", "sizeof", "_Alignof", "alignof",
	"_Generic", "_Static_assert", "static_assert",
)

func makeWordSet(words ...string) map[string]bool {
	m := make(map[string]bool, len(words))
	for _, w := range words {
		m[w] = true
	}
	return m
}

func isCReserved(name string) bool {
	if name == "" {
		return true
	}
	if obf.IsReservedWord(obf.LangC, name) || cExtraReserved[name] {
		return true
	}
	if cStdlibTypeNames[name] || cDeclQualifiers[name] || cStmtKeywords[name] {
		return true
	}
	return false
}

func isHeaderFile(relPath string) bool {
	return strings.HasSuffix(strings.ToLower(relPath), ".h")
}

// collectCExports populates ctx with external-linkage symbols, tags, struct fields,
// typedefs, header macros, and include guards for a single .c or .h file.
func collectCExports(toks []token, relPath string, ctx *obf.SymbolContext) {
	ctx.EnsureInitialized()
	guards := ctx.EnsureModuleExports(obf.LangC, nsCGuards)
	tags := ctx.EnsureModuleExports(obf.LangC, nsCTags)
	fields := ctx.EnsureModuleExports(obf.LangC, nsCFields)
	typedefs := ctx.EnsureModuleExports(obf.LangC, nsCTypedefs)
	macros := ctx.EnsureModuleExports(obf.LangC, nsCMacros)

	isHdr := isHeaderFile(relPath)

	// 1. Detect header include guards (#ifndef GUARD followed immediately by #define GUARD)
	if isHdr {
		for i := 0; i+1 < len(toks); i++ {
			if toks[i].kind != tokDirective {
				break
			}
			if toks[i].ppKind == "ifndef" && len(toks[i].ppParts) >= 2 && toks[i].ppParts[1].kind == tokIdent {
				guardName := toks[i].ppParts[1].raw
				if toks[i+1].kind == tokDirective && toks[i+1].ppKind == "define" &&
					len(toks[i+1].ppParts) >= 2 && toks[i+1].ppParts[1].kind == tokIdent &&
					toks[i+1].ppParts[1].raw == guardName {
					guards[guardName] = guardName
					break
				}
			}
			// Skip leading #pragma once or comments (already stripped)
			if toks[i].ppKind != "pragma" {
				break
			}
		}
	}

	// 2. Record project macros from headers (and non-guard macros)
	if isHdr {
		for _, tok := range toks {
			if tok.kind == tokDirective && tok.ppKind == "define" && len(tok.ppParts) >= 2 && tok.ppParts[1].kind == tokIdent {
				name := tok.ppParts[1].raw
				if guards[name] != "" || isCReserved(name) {
					continue
				}
				// Preserve macros that contain token-pasting ## as name? Actually macro NAME itself can be renamed
				// unless used in token pasting; value macros & safe function-like macros work cleanly.
				obfMacro := obf.EnsureGlobalSymbol(ctx, obf.LangC, name, false)
				macros[name] = obfMacro
			}
		}
	}

	// 3. Parse top-level declarations (brace depth 0)
	localTypedefs := make(map[string]bool)
	for k := range typedefs {
		localTypedefs[k] = true
	}

	i := 0
	for i < len(toks) {
		if toks[i].kind == tokDirective {
			i++
			continue
		}
		if toks[i].kind == tokPunct && toks[i].raw == ";" {
			i++
			continue
		}
		end, isFuncDef := scanTopLevelDecl(toks, i)
		processTopLevelDecl(toks[i:end], isFuncDef, ctx, tags, fields, typedefs, macros, localTypedefs)
		i = end
	}
}

// scanTopLevelDecl scans one top-level declaration or function definition starting at start.
// Returns (endIndex, isFuncDef).
func scanTopLevelDecl(toks []token, start int) (int, bool) {
	n := len(toks)
	i := start
	braceDepth := 0
	parenDepth := 0
	sawTypeBody := false

	for i < n {
		t := toks[i]
		if t.kind == tokDirective {
			i++
			continue
		}
		if t.kind == tokPunct {
			switch t.raw {
			case "(":
				parenDepth++
			case ")":
				if parenDepth > 0 {
					parenDepth--
				}
			case "{":
				if braceDepth == 0 && parenDepth == 0 {
					// Is this a struct/union/enum body or an initializer `= {` or a function body?
					if prevIsTagHeader(toks, start, i) || prevIsEquals(toks, i) {
						sawTypeBody = true
					} else {
						// Function body! Consume through matching '}'
						i = skipBalanced(toks, i, "{", "}")
						return i, true
					}
				}
				braceDepth++
			case "}":
				if braceDepth > 0 {
					braceDepth--
				}
			case ";":
				if braceDepth == 0 && parenDepth == 0 {
					return i + 1, false
				}
			}
		}
		i++
	}
	_ = sawTypeBody
	return n, false
}

func prevIsEquals(toks []token, idx int) bool {
	for j := idx - 1; j >= 0; j-- {
		if toks[j].kind == tokDirective {
			continue
		}
		return toks[j].kind == tokPunct && toks[j].raw == "="
	}
	return false
}

func prevIsTagHeader(toks []token, start, braceIdx int) bool {
	// Walk backwards from braceIdx skipping directives; if we see struct/union/enum or `struct Tag` before any `)` / `;` / `=`, it's a tag body.
	for j := braceIdx - 1; j >= start; j-- {
		t := toks[j]
		if t.kind == tokDirective {
			continue
		}
		if t.kind == tokIdent && (t.raw == "struct" || t.raw == "union" || t.raw == "enum") {
			return true
		}
		if t.kind == tokIdent {
			// Could be the tag name `struct Foo {` (allow 1 ident before `{`)
			continue
		}
		if t.kind == tokPunct && (t.raw == ")" || t.raw == ";" || t.raw == "=" || t.raw == "}") {
			return false
		}
	}
	return false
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

func processTopLevelDecl(
	decl []token,
	isFuncDef bool,
	ctx *obf.SymbolContext,
	tags, fields, typedefs, macros map[string]string,
	localTypedefs map[string]bool,
) {
	if len(decl) == 0 {
		return
	}

	// Find declaration range before function body `{` (if isFuncDef) or before trailing `;`.
	headerEnd := len(decl)
	if isFuncDef {
		// Find the '{' that opens the function body (last balanced top-level '{ ... }')
		depth := 0
		for j := len(decl) - 1; j >= 0; j-- {
			if decl[j].kind == tokPunct {
				if decl[j].raw == "}" {
					depth++
				} else if decl[j].raw == "{" {
					depth--
					if depth == 0 {
						headerEnd = j
						break
					}
				}
			}
		}
	} else if decl[headerEnd-1].kind == tokPunct && decl[headerEnd-1].raw == ";" {
		headerEnd--
	}

	header := decl[:headerEnd]
	if len(header) == 0 {
		return
	}

	// Check for _Static_assert / static_assert
	if header[0].kind == tokIdent && (header[0].raw == "_Static_assert" || header[0].raw == "static_assert") {
		return
	}

	// Collect any struct/union/enum tags & fields & enum constants anywhere in header (and body if function)
	collectTagsFieldsEnums(header, true, ctx, tags, fields)
	if isFuncDef {
		// Inside a function body, structs/unions can still have tags/fields, though enum constants are local.
		collectTagsFieldsEnums(decl[headerEnd:], false, ctx, tags, fields)
	}

	// Inspect specifiers
	hasStatic, hasTypedef, declStart := parseDeclSpecifiers(header, localTypedefs)
	if declStart >= len(header) {
		return
	}

	// Extract declarator names
	names := extractDeclaratorNames(header[declStart:])
	for _, name := range names {
		if isCReserved(name) || macros[name] != "" {
			continue
		}
		if hasTypedef {
			obfName := obf.EnsureGlobalSymbol(ctx, obf.LangC, name, false)
			typedefs[name] = obfName
			localTypedefs[name] = true
			continue
		}
		if hasStatic {
			// File-local linkage: NEVER add to GlobalSymbols!
			continue
		}
		obf.EnsureGlobalSymbol(ctx, obf.LangC, name, false)
	}
}

// collectTagsFieldsEnums scans toks for struct/union/enum definitions and forward tags.
func collectTagsFieldsEnums(toks []token, enumGlobal bool, ctx *obf.SymbolContext, tags, fields map[string]string) {
	n := len(toks)
	for i := 0; i < n; i++ {
		t := toks[i]
		if t.kind != tokIdent || (t.raw != "struct" && t.raw != "union" && t.raw != "enum") {
			continue
		}
		kindKw := t.raw
		j := i + 1
		for j < n && toks[j].kind == tokDirective {
			j++
		}
		var tagName string
		if j < n && toks[j].kind == tokIdent {
			tagName = toks[j].raw
			j++
			for j < n && toks[j].kind == tokDirective {
				j++
			}
		}
		hasBody := j < n && toks[j].kind == tokPunct && toks[j].raw == "{"
		if tagName != "" && !cStdlibTags[tagName] && !isCReserved(tagName) {
			// Record tag if it is defined `{...}` or a standalone forward declaration `struct Foo;`
			if hasBody || (j < n && toks[j].kind == tokPunct && toks[j].raw == ";") {
				obf.EnsureIdent(ctx, tags, string(obf.LangC)+":"+nsCTags, tagName, false)
			}
		}
		if hasBody {
			bodyEnd := skipBalanced(toks, j, "{", "}")
			body := toks[j+1 : bodyEnd-1]
			if kindKw == "enum" {
				collectEnumConstants(body, enumGlobal, ctx)
			} else {
				collectStructFields(body, enumGlobal, ctx, tags, fields)
			}
			i = bodyEnd - 1
		}
	}
}

func collectEnumConstants(body []token, enumGlobal bool, ctx *obf.SymbolContext) {
	if !enumGlobal {
		return
	}
	parenDepth := 0
	atEntryStart := true
	for i := 0; i < len(body); i++ {
		t := body[i]
		if t.kind == tokDirective {
			continue
		}
		if t.kind == tokPunct {
			switch t.raw {
			case "(":
				parenDepth++
			case ")":
				if parenDepth > 0 {
					parenDepth--
				}
			case ",":
				if parenDepth == 0 {
					atEntryStart = true
				}
			case "=":
				atEntryStart = false
			}
			continue
		}
		if atEntryStart && parenDepth == 0 && t.kind == tokIdent {
			if !isCReserved(t.raw) {
				obf.EnsureGlobalSymbol(ctx, obf.LangC, t.raw, false)
			}
			atEntryStart = false
		}
	}
}

func collectStructFields(body []token, enumGlobal bool, ctx *obf.SymbolContext, tags, fields map[string]string) {
	// Split body by ';' at brace depth 0
	i := 0
	for i < len(body) {
		if body[i].kind == tokDirective || (body[i].kind == tokPunct && body[i].raw == ";") {
			i++
			continue
		}
		// Find ';' at brace/paren depth 0
		brace := 0
		paren := 0
		end := i
		for end < len(body) {
			if body[end].kind == tokPunct {
				switch body[end].raw {
				case "{":
					brace++
				case "}":
					if brace > 0 {
						brace--
					}
				case "(":
					paren++
				case ")":
					if paren > 0 {
						paren--
					}
				case ";":
					if brace == 0 && paren == 0 {
						goto foundSemi
					}
				}
			}
			end++
		}
	foundSemi:
		stmt := body[i:end]
		// Recursively collect nested struct/union/enum inside field
		collectTagsFieldsEnums(stmt, enumGlobal, ctx, tags, fields)
		// Parse field declarators
		_, _, declStart := parseDeclSpecifiers(stmt, nil)
		if declStart < len(stmt) {
			// Skip bitfields `: width` inside field declarators
			names := extractFieldDeclaratorNames(stmt[declStart:])
			for _, name := range names {
				if !isCReserved(name) {
					obf.EnsureIdent(ctx, fields, string(obf.LangC)+":"+nsCFields, name, false)
				}
			}
		}
		if end < len(body) {
			i = end + 1
		} else {
			break
		}
	}
}

func parseDeclSpecifiers(toks []token, knownTypedefs map[string]bool) (hasStatic, hasTypedef bool, declStart int) {
	i := 0
	n := len(toks)
	sawTypeSpec := false

	for i < n {
		t := toks[i]
		if t.kind == tokDirective {
			i++
			continue
		}
		if t.kind != tokIdent {
			break
		}
		w := t.raw
		if w == "static" {
			hasStatic = true
			i++
			continue
		}
		if w == "typedef" {
			hasTypedef = true
			i++
			continue
		}
		if cDeclQualifiers[w] {
			i++
			continue
		}
		if w == "__attribute__" || w == "__attribute" || w == "_Alignas" || w == "typeof" || w == "__typeof__" || w == "__typeof" {
			i++
			if i < n && toks[i].kind == tokPunct && toks[i].raw == "(" {
				i = skipBalanced(toks, i, "(", ")")
			}
			if w == "typeof" || w == "__typeof__" || w == "__typeof" {
				sawTypeSpec = true
			}
			continue
		}
		if w == "struct" || w == "union" || w == "enum" {
			sawTypeSpec = true
			i++
			for i < n && toks[i].kind == tokDirective {
				i++
			}
			if i < n && toks[i].kind == tokIdent {
				i++
				for i < n && toks[i].kind == tokDirective {
					i++
				}
			}
			if i < n && toks[i].kind == tokPunct && toks[i].raw == "{" {
				i = skipBalanced(toks, i, "{", "}")
			}
			continue
		}
		if cStdlibTypeNames[w] {
			sawTypeSpec = true
			i++
			continue
		}
		// If we haven't seen any type specifier yet, could this ident be a typedef name?
		if !sawTypeSpec {
			isTypedef := (knownTypedefs != nil && knownTypedefs[w]) || looksLikeTypedefUsage(toks, i)
			if isTypedef {
				sawTypeSpec = true
				i++
				continue
			}
		}
		break
	}
	return hasStatic, hasTypedef, i
}

// looksLikeTypedefUsage checks whether toks[idx] (an identifier) is followed by a declarator
// (another identifier, `*`, or `(*`) rather than expression syntax (`=`, `(`, `[`, `;`, etc.).
func looksLikeTypedefUsage(toks []token, idx int) bool {
	j := idx + 1
	for j < len(toks) && toks[j].kind == tokDirective {
		j++
	}
	if j >= len(toks) {
		return false
	}
	next := toks[j]
	if next.kind == tokIdent {
		// e.g., `MyType x` or `MyType const *p`
		return !cStmtKeywords[next.raw]
	}
	if next.kind == tokPunct {
		if next.raw == "*" {
			// Distinguish `a * b;` expression vs `MyType *p;` declaration:
			k := j + 1
			for k < len(toks) && ((toks[k].kind == tokPunct && toks[k].raw == "*") || (toks[k].kind == tokIdent && cDeclQualifiers[toks[k].raw])) {
				k++
			}
			// Unnamed pointer parameter `void f(MyType *)`
			if k == len(toks) {
				return true
			}
			if toks[k].kind == tokIdent {
				// End of parameter/declaration slice: `MyType *param`
				if k+1 == len(toks) {
					return true
				}
				if toks[k+1].kind == tokPunct {
					r := toks[k+1].raw
					if r == "=" || r == "," || r == "[" || r == "(" || r == ";" || r == ")" {
						return true
					}
				}
			}
			if toks[k].kind == tokPunct && toks[k].raw == "(" {
				if k+1 < len(toks) && toks[k+1].kind == tokPunct && toks[k+1].raw == "*" {
					return true
				}
			}
		}
		if next.raw == "(" {
			// `MyType (*fp)(int)` -> next+1 is `*`
			if j+1 < len(toks) && toks[j+1].kind == tokPunct && toks[j+1].raw == "*" {
				return true
			}
		}
	}
	return false
}

func extractDeclaratorNames(toks []token) []string {
	return extractDeclaratorsWithStop(toks, false)
}

func extractFieldDeclaratorNames(toks []token) []string {
	return extractDeclaratorsWithStop(toks, true)
}

func extractDeclaratorsWithStop(toks []token, allowBitfield bool) []string {
	var names []string
	i := 0
	n := len(toks)
	for i < n {
		// Skip whitespace-like directives / commas
		if toks[i].kind == tokDirective {
			i++
			continue
		}
		if toks[i].kind == tokPunct && toks[i].raw == "," {
			i++
			continue
		}
		if toks[i].kind == tokPunct && toks[i].raw == ";" {
			break
		}
		name, nextIdx := parseSingleDeclarator(toks, i)
		if name != "" {
			names = append(names, name)
		}
		i = nextIdx
		// Skip initializer `= ...` or bitfield `: width` until `,` or `;` at depth 0
		paren, brace, bracket := 0, 0, 0
		for i < n {
			t := toks[i]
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
				case ",", ";":
					if paren == 0 && brace == 0 && bracket == 0 {
						goto doneOne
					}
				}
			}
			_ = allowBitfield
			i++
		}
	doneOne:
		if i < n && toks[i].kind == tokPunct && toks[i].raw == ";" {
			break
		}
	}
	return names
}

func parseSingleDeclarator(toks []token, i int) (string, int) {
	n := len(toks)
	// Skip pointers and qualifiers
	for i < n {
		if toks[i].kind == tokDirective {
			i++
			continue
		}
		if toks[i].kind == tokPunct && toks[i].raw == "*" {
			i++
			continue
		}
		if toks[i].kind == tokIdent && cDeclQualifiers[toks[i].raw] {
			i++
			continue
		}
		if toks[i].kind == tokIdent && (toks[i].raw == "__attribute__" || toks[i].raw == "__attribute") {
			i++
			if i < n && toks[i].kind == tokPunct && toks[i].raw == "(" {
				i = skipBalanced(toks, i, "(", ")")
			}
			continue
		}
		break
	}
	if i >= n {
		return "", i
	}
	var name string
	if toks[i].kind == tokPunct && toks[i].raw == "(" {
		endParen := skipBalanced(toks, i, "(", ")")
		inner := toks[i+1 : endParen-1]
		name, _ = parseSingleDeclarator(inner, 0)
		i = endParen
	} else if toks[i].kind == tokIdent {
		name = toks[i].raw
		i++
	}
	// Skip trailing [...] and (...) suffixes
	for i < n {
		if toks[i].kind == tokDirective {
			i++
			continue
		}
		if toks[i].kind == tokPunct && toks[i].raw == "(" {
			i = skipBalanced(toks, i, "(", ")")
			continue
		}
		if toks[i].kind == tokPunct && toks[i].raw == "[" {
			i = skipBalanced(toks, i, "[", "]")
			continue
		}
		if toks[i].kind == tokIdent && (toks[i].raw == "__attribute__" || toks[i].raw == "__attribute") {
			i++
			if i < n && toks[i].kind == tokPunct && toks[i].raw == "(" {
				i = skipBalanced(toks, i, "(", ")")
			}
			continue
		}
		break
	}
	return name, i
}

// extractParamNames extracts parameter variable names from a function header `... name(params)`.
func extractParamNames(header []token, knownTypedefs map[string]bool) []string {
	// Find the parameter list `(...)` of the main declarator:
	// Walk through declarator to find the parameter '(' right after the function name (or its closing ')').
	// Note: for `int (*get_fn(int mode))(int x)`, the outer `mode` is the parameter of `get_fn`!
	_, _, declStart := parseDeclSpecifiers(header, knownTypedefs)
	if declStart >= len(header) {
		return nil
	}
	paramStart, paramEnd := findFunctionParamRange(header, declStart)
	if paramStart < 0 || paramEnd <= paramStart {
		return nil
	}
	paramsToks := header[paramStart:paramEnd]
	if len(paramsToks) == 1 && paramsToks[0].kind == tokIdent && paramsToks[0].raw == "void" {
		return nil
	}
	var params []string
	// Split by ',' at depth 0
	i := 0
	for i < len(paramsToks) {
		paren, brace, bracket := 0, 0, 0
		end := i
		for end < len(paramsToks) {
			if paramsToks[end].kind == tokPunct {
				switch paramsToks[end].raw {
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
				case ",":
					if paren == 0 && brace == 0 && bracket == 0 {
						goto gotParam
					}
				}
			}
			end++
		}
	gotParam:
		pDecl := paramsToks[i:end]
		_, _, ds := parseDeclSpecifiers(pDecl, knownTypedefs)
		if ds < len(pDecl) {
			pName, _ := parseSingleDeclarator(pDecl, ds)
			if pName != "" && !isCReserved(pName) {
				params = append(params, pName)
			}
		}
		if end < len(paramsToks) {
			i = end + 1
		} else {
			break
		}
	}
	return params
}

func findFunctionParamRange(toks []token, i int) (int, int) {
	n := len(toks)
	for i < n {
		if toks[i].kind == tokDirective {
			i++
			continue
		}
		if toks[i].kind == tokPunct && toks[i].raw == "*" {
			i++
			continue
		}
		if toks[i].kind == tokIdent && cDeclQualifiers[toks[i].raw] {
			i++
			continue
		}
		break
	}
	if i >= n {
		return -1, -1
	}
	if toks[i].kind == tokPunct && toks[i].raw == "(" {
		endParen := skipBalanced(toks, i, "(", ")")
		if s, e := findFunctionParamRange(toks[i+1:endParen-1], 0); s >= 0 {
			return i + 1 + s, i + 1 + e
		}
		i = endParen
	} else if toks[i].kind == tokIdent {
		i++
	}
	for i < n && toks[i].kind == tokDirective {
		i++
	}
	if i < n && toks[i].kind == tokPunct && toks[i].raw == "(" {
		endParen := skipBalanced(toks, i, "(", ")")
		return i + 1, endParen - 1
	}
	return -1, -1
}

// collectFuncLabels scans a function body for statement labels (`lbl:` and `goto lbl;`).
func collectFuncLabels(body []token) map[string]bool {
	labels := make(map[string]bool)
	for i := 0; i+1 < len(body); i++ {
		if body[i].kind == tokIdent && body[i].raw == "goto" && body[i+1].kind == tokIdent {
			labels[body[i+1].raw] = true
		}
	}
	return labels
}

// collectCGuardsCopy returns a copy of guards map.
func getCGuards(ctx *obf.SymbolContext) map[string]bool {
	out := make(map[string]bool)
	if m, ok := ctx.ModuleExports[obf.NamespaceKey(obf.LangC, nsCGuards)]; ok {
		for k := range m {
			out[k] = true
		}
	}
	return out
}

func getCTypedefs(ctx *obf.SymbolContext) map[string]bool {
	out := make(map[string]bool)
	if m, ok := ctx.ModuleExports[obf.NamespaceKey(obf.LangC, nsCTypedefs)]; ok {
		for k := range m {
			out[k] = true
		}
	}
	return out
}

func getCMap(ctx *obf.SymbolContext, sub string) map[string]string {
	out := make(map[string]string)
	if m, ok := ctx.ModuleExports[obf.NamespaceKey(obf.LangC, sub)]; ok {
		maps.Copy(out, m)
	}
	return out
}
