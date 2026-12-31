package obf

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"maps"
)

var (
	upperStartAlphabet = []byte{'O', 'I', 'L'}
	upperBodyAlphabet  = []byte{'0', '1', 'l', 'I', 'O', 'o'}
	lowerStartAlphabet = []byte{'l', 'o', 'i'}
	lowerBodyAlphabet  = []byte{'0', '1', 'l', 'o', 'i'}
)

// NextIdent deterministically generates a high-entropy confusable identifier
// using HMAC-SHA256(seed, namespace, origName, attempt), avoiding collisions with
// ctx.UsedNames, language keywords/builtins, and any optional reserved sets.
// The returned identifier is recorded in ctx.UsedNames.
func NextIdent(ctx *SymbolContext, namespace, origName string, exportUpper bool, reserved ...map[string]bool) string {
	if ctx == nil {
		ctx = NewSymbolContext("")
	}
	ctx.EnsureInitialized()

	seed := ctx.Seed
	if seed == "" {
		seed = "fuckstyle-default-seed"
	}

	for attempt := uint64(0); ; attempt++ {
		cand := formatIdent(hmacDigest(seed, namespace, origName, attempt), exportUpper)
		if isCandidateFree(ctx, cand, reserved...) {
			ctx.UsedNames[cand] = true
			return cand
		}
	}
}

// EnsureIdent returns the existing obfuscated identifier for origName in table if present,
// or generates, stores, and returns a new deterministic identifier via NextIdent.
func EnsureIdent(ctx *SymbolContext, table map[string]string, namespace, origName string, exportUpper bool, reserved ...map[string]bool) string {
	if ctx == nil {
		ctx = NewSymbolContext("")
	}
	ctx.EnsureInitialized()

	if table != nil {
		if existing, ok := table[origName]; ok && existing != "" {
			ctx.UsedNames[existing] = true
			return existing
		}
	}

	ident := NextIdent(ctx, namespace, origName, exportUpper, reserved...)
	if table != nil {
		table[origName] = ident
	}
	return ident
}

// EnsureModuleExport looks up or allocates an obfuscated name in ctx.ModuleExports["<lang>:<modOrPkg>"].
func EnsureModuleExport(ctx *SymbolContext, lang Language, modOrPkg, origName string, exportUpper bool, reserved ...map[string]bool) string {
	if ctx == nil {
		ctx = NewSymbolContext("")
	}
	tbl := ctx.EnsureModuleExports(lang, modOrPkg)
	ns := NamespaceKey(lang, modOrPkg)
	return EnsureIdent(ctx, tbl, ns+":export", origName, exportUpper, reserved...)
}

// EnsurePackageSymbol looks up or allocates an obfuscated name in ctx.PackageSymbols["<lang>:<modOrPkg>"].
func EnsurePackageSymbol(ctx *SymbolContext, lang Language, modOrPkg, origName string, exportUpper bool, reserved ...map[string]bool) string {
	if ctx == nil {
		ctx = NewSymbolContext("")
	}
	tbl := ctx.EnsurePackageSymbols(lang, modOrPkg)
	ns := NamespaceKey(lang, modOrPkg)
	return EnsureIdent(ctx, tbl, ns+":pkg", origName, exportUpper, reserved...)
}

// EnsureGlobalSymbol looks up or allocates an obfuscated name in ctx.GlobalSymbols["<lang>:<origName>"].
func EnsureGlobalSymbol(ctx *SymbolContext, lang Language, origName string, exportUpper bool, reserved ...map[string]bool) string {
	if ctx == nil {
		ctx = NewSymbolContext("")
	}
	ctx.EnsureInitialized()
	key := NamespaceKey(lang, origName)
	if existing, ok := ctx.GlobalSymbols[key]; ok && existing != "" {
		ctx.UsedNames[existing] = true
		return existing
	}
	ident := NextIdent(ctx, string(lang)+":global", origName, exportUpper, reserved...)
	ctx.GlobalSymbols[key] = ident
	return ident
}

// FreshDecoyIdent generates a brand-new unused identifier for opaque control-flow or dead blocks.
// Every call produces an identifier guaranteed not to exist in ctx.UsedNames, reserved, or keywords.
func FreshDecoyIdent(ctx *SymbolContext, namespace, hint string, reserved ...map[string]bool) string {
	return NextIdent(ctx, namespace+":decoy", hint, false, reserved...)
}

func hmacDigest(seed, namespace, origName string, attempt uint64) [32]byte {
	mac := hmac.New(sha256.New, []byte(seed))
	_, _ = mac.Write([]byte(namespace))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(origName))
	_, _ = mac.Write([]byte{0})
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], attempt)
	_, _ = mac.Write(buf[:])
	var sum [32]byte
	copy(sum[:], mac.Sum(nil))
	return sum
}

func formatIdent(sum [32]byte, exportUpper bool) string {
	hexTail := hex.EncodeToString(sum[8:12]) // 8 lowercase hex chars (32 bits)
	if exportUpper {
		var prefix [6]byte
		prefix[0] = upperStartAlphabet[int(sum[0])%len(upperStartAlphabet)]
		for i := 1; i < len(prefix); i++ {
			prefix[i] = upperBodyAlphabet[int(sum[i])%len(upperBodyAlphabet)]
		}
		return string(prefix[:]) + "_" + hexTail
	}

	// Start with "_" followed by a lowercase letter (never "__" or "_[A-Z]") so it is
	// valid in Python, JS, Go (unexported), and non-reserved in C11.
	var prefix [7]byte
	prefix[0] = '_'
	prefix[1] = lowerStartAlphabet[int(sum[0])%len(lowerStartAlphabet)]
	for i := 2; i < len(prefix); i++ {
		prefix[i] = lowerBodyAlphabet[int(sum[i])%len(lowerBodyAlphabet)]
	}
	return string(prefix[:]) + "_" + hexTail
}

func isCandidateFree(ctx *SymbolContext, cand string, reserved ...map[string]bool) bool {
	if cand == "" || ctx.UsedNames[cand] || allReservedWords[cand] {
		return false
	}
	for _, r := range reserved {
		if r != nil && r[cand] {
			return false
		}
	}
	return true
}

// IsReservedWord reports whether ident is a keyword or common builtin in lang.
func IsReservedWord(lang Language, ident string) bool {
	switch lang {
	case LangPython:
		return pythonReserved[ident]
	case LangJavaScript:
		return jsReserved[ident]
	case LangC:
		return cReserved[ident]
	case LangCpp:
		return cppReserved[ident]
	case LangGo:
		return goReserved[ident]
	case LangJava:
		return javaReserved[ident]
	case LangRust:
		return rustReserved[ident]
	default:
		return allReservedWords[ident]
	}
}

// ReservedWords returns a copy of the reserved keyword/builtin set for lang.
func ReservedWords(lang Language) map[string]bool {
	out := make(map[string]bool)
	switch lang {
	case LangPython:
		maps.Copy(out, pythonReserved)
	case LangJavaScript:
		maps.Copy(out, jsReserved)
	case LangC:
		maps.Copy(out, cReserved)
	case LangCpp:
		maps.Copy(out, cppReserved)
	case LangGo:
		maps.Copy(out, goReserved)
	case LangJava:
		maps.Copy(out, javaReserved)
	case LangRust:
		maps.Copy(out, rustReserved)
	default:
		maps.Copy(out, allReservedWords)
	}
	return out
}

func makeSet(words ...string) map[string]bool {
	m := make(map[string]bool, len(words))
	for _, w := range words {
		m[w] = true
	}
	return m
}

var pythonReserved = makeSet(
	// Keywords & soft keywords
	"False", "None", "True", "and", "as", "assert", "async", "await",
	"break", "class", "continue", "def", "del", "elif", "else", "except",
	"finally", "for", "from", "global", "if", "import", "in", "is",
	"lambda", "nonlocal", "not", "or", "pass", "raise", "return", "try",
	"while", "with", "yield", "match", "case", "type", "_",
	// Common builtins & dunders
	"abs", "all", "any", "ascii", "bin", "bool", "breakpoint", "bytearray",
	"bytes", "callable", "chr", "classmethod", "compile", "complex", "delattr",
	"dict", "dir", "divmod", "enumerate", "eval", "exec", "filter", "float",
	"format", "frozenset", "getattr", "globals", "hasattr", "hash", "help",
	"hex", "id", "input", "int", "isinstance", "issubclass", "iter", "len",
	"list", "locals", "map", "max", "memoryview", "min", "next", "object",
	"oct", "open", "ord", "pow", "print", "property", "range", "repr",
	"reversed", "round", "set", "setattr", "slice", "sorted", "staticmethod",
	"str", "sum", "super", "tuple", "vars", "zip",
	"Exception", "BaseException", "ValueError", "TypeError", "KeyError",
	"IndexError", "RuntimeError", "StopIteration", "AttributeError",
	"ImportError", "OSError", "FileNotFoundError", "NotImplementedError",
	"self", "cls",
	"__init__", "__name__", "__main__", "__file__", "__doc__", "__all__",
	"__str__", "__repr__", "__len__", "__iter__", "__next__", "__enter__",
	"__exit__", "__call__", "__getitem__", "__setitem__", "__eq__", "__hash__",
)

var jsReserved = makeSet(
	// Keywords & strict-mode reserved
	"abstract", "arguments", "async", "await", "boolean", "break", "byte",
	"case", "catch", "char", "class", "const", "continue", "debugger",
	"default", "delete", "do", "double", "else", "enum", "eval", "export",
	"extends", "false", "final", "finally", "float", "for", "from",
	"function", "goto", "if", "implements", "import", "in", "instanceof",
	"int", "interface", "let", "long", "native", "new", "null", "of",
	"package", "private", "protected", "public", "return", "short", "static",
	"super", "switch", "synchronized", "this", "throw", "throws", "transient",
	"true", "try", "typeof", "undefined", "var", "void", "volatile", "while",
	"with", "yield", "as", "get", "set",
	// Common globals
	"console", "process", "Buffer", "require", "module", "exports",
	"globalThis", "global", "window", "Math", "JSON", "Array", "Object",
	"String", "Number", "Boolean", "BigInt", "Symbol", "Promise", "Error",
	"TypeError", "RangeError", "SyntaxError", "Map", "Set", "WeakMap",
	"WeakSet", "RegExp", "Date", "URL", "URLSearchParams", "TextEncoder",
	"TextDecoder", "Uint8Array", "setTimeout", "setInterval", "clearTimeout",
	"clearInterval", "setImmediate", "NaN", "Infinity", "parseInt",
	"parseFloat", "isNaN", "isFinite", "encodeURIComponent", "decodeURIComponent",
)

var cReserved = makeSet(
	// C11/C23 keywords
	"alignas", "alignof", "auto", "bool", "break", "case", "char", "const",
	"constexpr", "continue", "default", "do", "double", "else", "enum",
	"extern", "false", "float", "for", "goto", "if", "inline", "int", "long",
	"nullptr", "register", "restrict", "return", "short", "signed", "sizeof",
	"static", "static_assert", "struct", "switch", "thread_local", "true",
	"typedef", "typeof", "typeof_unqual", "union", "unsigned", "void",
	"volatile", "while",
	"_Alignas", "_Alignof", "_Atomic", "_BitInt", "_Bool", "_Complex",
	"_Decimal128", "_Decimal32", "_Decimal64", "_Generic", "_Imaginary",
	"_Noreturn", "_Static_assert", "_Thread_local",
	// Entrypoint & common stdlib symbols
	"main", "NULL", "EOF", "errno", "size_t", "ssize_t", "ptrdiff_t",
	"intptr_t", "uintptr_t", "int8_t", "int16_t", "int32_t", "int64_t",
	"uint8_t", "uint16_t", "uint32_t", "uint64_t", "FILE", "stdin", "stdout",
	"stderr", "EXIT_SUCCESS", "EXIT_FAILURE", "printf", "fprintf", "sprintf",
	"snprintf", "scanf", "sscanf", "malloc", "calloc", "realloc", "free",
	"memcpy", "memmove", "memset", "memcmp", "strlen", "strcmp", "strncmp",
	"strcpy", "strncpy", "strcat", "strchr", "strstr", "exit", "abort",
	"atoi", "atol", "strtol", "strtoul", "strtod", "qsort", "bsearch",
)

var goReserved = makeSet(
	// Keywords
	"break", "case", "chan", "const", "continue", "default", "defer", "else",
	"fallthrough", "for", "func", "go", "goto", "if", "import", "interface",
	"map", "package", "range", "return", "select", "struct", "switch", "type",
	"var",
	// Predeclared types, constants, functions, special funcs
	"any", "bool", "byte", "comparable", "complex64", "complex128", "error",
	"float32", "float64", "int", "int8", "int16", "int32", "int64", "rune",
	"string", "uint", "uint8", "uint16", "uint32", "uint64", "uintptr",
	"true", "false", "iota", "nil", "_",
	"append", "cap", "clear", "close", "complex", "copy", "delete", "imag",
	"len", "make", "max", "min", "new", "panic", "print", "println", "real",
	"recover", "main", "init",
)

var cppReserved = func() map[string]bool {
	m := make(map[string]bool)
	maps.Copy(m, cReserved)
	for _, w := range []string{
		// C++98 through C++26 keywords & alternative operator tokens
		"and", "and_eq", "asm", "bitand", "bitor", "catch", "char8_t", "char16_t", "char32_t",
		"class", "compl", "concept", "const_cast", "consteval", "constinit",
		"co_await", "co_return", "co_yield", "decltype", "delete", "dynamic_cast",
		"explicit", "export", "final", "friend", "mutable", "namespace", "new",
		"noexcept", "not", "not_eq", "operator", "or", "or_eq", "override",
		"private", "protected", "public", "reinterpret_cast", "requires",
		"static_cast", "template", "this", "throw", "try", "typeid", "typename",
		"using", "virtual", "wchar_t", "xor", "xor_eq",
		// Common std namespace & standard library identifiers
		"std", "string", "string_view", "wstring", "vector", "array", "deque", "list",
		"map", "multimap", "unordered_map", "set", "multiset", "unordered_set",
		"pair", "tuple", "optional", "variant", "any", "span", "expected",
		"unique_ptr", "shared_ptr", "weak_ptr", "make_unique", "make_shared",
		"cout", "cerr", "clog", "cin", "endl", "flush", "ostream", "istream",
		"iostream", "stringstream", "ostringstream", "istringstream",
		"ifstream", "ofstream", "fstream", "ios", "ios_base",
		"exception", "runtime_error", "logic_error", "invalid_argument", "out_of_range",
		"function", "move", "forward", "swap", "min", "max", "clamp", "sort", "find",
		"accumulate", "transform", "copy", "fill", "reverse", "to_string", "stoi", "stol", "stoll", "stod",
		"numeric_limits", "format", "print", "println",
	} {
		m[w] = true
	}
	return m
}()

var javaReserved = makeSet(
	// Java keywords & contextual keywords
	"abstract", "assert", "boolean", "break", "byte", "case", "catch", "char",
	"class", "const", "continue", "default", "do", "double", "else", "enum",
	"extends", "false", "final", "finally", "float", "for", "goto", "if",
	"implements", "import", "instanceof", "int", "interface", "long", "native",
	"new", "null", "package", "private", "protected", "public", "record",
	"return", "sealed", "permits", "non-sealed", "short", "static", "strictfp",
	"super", "switch", "synchronized", "this", "throw", "throws", "transient",
	"true", "try", "var", "void", "volatile", "while", "yield", "when", "_",
	// Common java.lang & entrypoint identifiers
	"main", "Object", "String", "StringBuilder", "StringBuffer", "System",
	"Integer", "Long", "Double", "Float", "Boolean", "Byte", "Short", "Character",
	"Math", "Number", "Class", "Enum", "Record", "Iterable", "Comparable",
	"Runnable", "AutoCloseable", "Cloneable", "Thread", "Process",
	"Throwable", "Exception", "RuntimeException", "Error", "IllegalArgumentException",
	"IllegalStateException", "NullPointerException", "IndexOutOfBoundsException",
	"Override", "Deprecated", "SuppressWarnings", "FunctionalInterface",
	"toString", "equals", "hashCode", "compareTo", "clone", "finalize",
	"getClass", "notify", "notifyAll", "wait", "length", "out", "err", "in",
)

var rustReserved = makeSet(
	// Rust 2015/2018/2021/2024 keywords
	"as", "async", "await", "break", "const", "continue", "crate", "dyn",
	"else", "enum", "extern", "false", "fn", "for", "gen", "if", "impl", "in",
	"let", "loop", "match", "mod", "move", "mut", "pub", "ref", "return",
	"self", "Self", "static", "struct", "super", "trait", "true", "try",
	"type", "unsafe", "use", "where", "while",
	// Reserved future keywords
	"abstract", "become", "box", "do", "final", "macro", "override", "priv",
	"typeof", "unsized", "virtual", "yield",
	// Primitive types & prelude / entrypoint
	"bool", "char", "str", "i8", "i16", "i32", "i64", "i128", "isize",
	"u8", "u16", "u32", "u64", "u128", "usize", "f16", "f32", "f64", "f128",
	"Option", "Some", "None", "Result", "Ok", "Err", "Box", "Vec", "String",
	"ToString", "Clone", "Copy", "Debug", "Default", "Drop", "Eq", "PartialEq",
	"Ord", "PartialOrd", "Hash", "Send", "Sync", "Sized", "Unpin",
	"Fn", "FnMut", "FnOnce", "From", "Into", "TryFrom", "TryInto",
	"AsRef", "AsMut", "Iterator", "IntoIterator", "ExactSizeIterator",
	"Extend", "FromIterator", "Display", "Deref", "DerefMut",
	"std", "core", "alloc", "main", "macro_rules", "_",
)

var allReservedWords = func() map[string]bool {
	all := make(map[string]bool)
	maps.Copy(all, pythonReserved)
	maps.Copy(all, jsReserved)
	maps.Copy(all, cReserved)
	maps.Copy(all, cppReserved)
	maps.Copy(all, goReserved)
	maps.Copy(all, javaReserved)
	maps.Copy(all, rustReserved)
	return all
}()
