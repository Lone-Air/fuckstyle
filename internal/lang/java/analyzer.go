package java

import (
	"path/filepath"
	"strings"

	"fuckstyle/internal/obf"
)

const (
	nsJavaSyms         = "syms"
	nsJavaPublicTypes  = "public_types"
	nsJavaOverrideMeth = "override_methods"
)

func makeWordSet(words ...string) map[string]bool {
	m := make(map[string]bool, len(words))
	for _, w := range words {
		m[w] = true
	}
	return m
}

var javaKeywords = makeWordSet(
	"abstract", "assert", "boolean", "break", "byte", "case", "catch", "char",
	"class", "const", "continue", "default", "do", "double", "else", "enum",
	"extends", "false", "final", "finally", "float", "for", "goto", "if",
	"implements", "import", "instanceof", "int", "interface", "long", "native",
	"new", "null", "package", "private", "protected", "public", "record",
	"return", "sealed", "permits", "short", "static", "strictfp",
	"super", "switch", "synchronized", "this", "throw", "throws", "transient",
	"true", "try", "var", "void", "volatile", "while", "yield", "when",
)

var javaJdkPreserved = makeWordSet(
	// Entrypoint & Object/JDK standard classes, packages, and common methods
	"main", "java", "javax", "jdk", "sun", "org", "com", "net", "io",
	"Object", "String", "StringBuilder", "StringBuffer", "CharSequence", "System",
	"Integer", "Long", "Double", "Float", "Boolean", "Byte", "Short", "Character",
	"Math", "StrictMath", "Number", "Class", "Enum", "Record", "Void",
	"Iterable", "Iterator", "Comparable", "Comparator", "Runnable", "Callable",
	"AutoCloseable", "Closeable", "Cloneable", "Serializable",
	"Thread", "Process", "Runtime", "Throwable", "Exception", "RuntimeException", "Error",
	"IllegalArgumentException", "IllegalStateException", "NullPointerException",
	"IndexOutOfBoundsException", "UnsupportedOperationException", "IOException",
	"List", "ArrayList", "LinkedList", "Map", "HashMap", "LinkedHashMap", "TreeMap",
	"Set", "HashSet", "LinkedHashSet", "TreeSet", "Collection", "Collections",
	"Arrays", "Objects", "Optional", "Stream", "IntStream", "LongStream", "Collectors",
	"Function", "BiFunction", "Consumer", "Supplier", "Predicate", "UnaryOperator", "BinaryOperator",
	"Files", "Paths", "Path", "File", "InputStream", "OutputStream", "Reader", "Writer",
	"BufferedReader", "BufferedWriter", "PrintStream", "PrintWriter", "Scanner",
	"StandardCharsets", "Charset", "Pattern", "Matcher", "UUID", "Random",
	"BigInteger", "BigDecimal", "Locale", "Format",
	"Override", "Deprecated", "SuppressWarnings", "FunctionalInterface", "SafeVarargs",
	// Common JDK methods that may be overridden or invoked on JDK types
	"toString", "equals", "hashCode", "compareTo", "compare", "clone", "finalize",
	"getClass", "notify", "notifyAll", "wait", "run", "call", "close", "iterator",
	"hasNext", "next", "remove", "size", "isEmpty", "length", "clear", "contains",
	"containsKey", "containsValue", "get", "getOrDefault", "set", "put", "putIfAbsent",
	"add", "addAll", "removeAll", "keySet", "values", "entrySet", "getKey", "getValue",
	"of", "copyOf", "asList", "sort", "reverse", "min", "max", "abs", "pow", "sqrt",
	"floor", "ceil", "round", "valueOf", "parseInt", "parseLong", "parseDouble",
	"parseBoolean", "toHexString", "toBinaryString", "format", "formatted",
	"charAt", "substring", "indexOf", "lastIndexOf", "startsWith", "endsWith",
	"trim", "strip", "split", "join", "replace", "replaceAll", "toLowerCase", "toUpperCase",
	"toCharArray", "getBytes", "append", "insert", "delete", "print", "println", "printf",
	"exit", "currentTimeMillis", "nanoTime", "arraycopy", "getenv", "getProperty",
	"stream", "map", "mapToInt", "mapToLong", "flatMap", "filter", "reduce", "collect",
	"forEach", "toList", "toArray", "count", "sum", "findFirst", "anyMatch", "allMatch",
	"isPresent", "isEmpty", "orElse", "orElseThrow", "ifPresent", "empty", "ofNullable",
	"apply", "accept", "test", "name", "ordinal", "getMessage", "printStackTrace",
	"readString", "writeString", "readAllBytes", "readAllLines", "exists",
	"out", "err", "in", "UTF_8", "CASE_INSENSITIVE_ORDER", "MAX_VALUE", "MIN_VALUE",
)

var javaTypeKeywords = makeWordSet(
	"boolean", "byte", "short", "char", "int", "long", "float", "double", "void", "var",
)

var javaModifiers = makeWordSet(
	"public", "private", "protected", "static", "final", "abstract",
	"synchronized", "volatile", "transient", "native", "strictfp",
	"default", "sealed", "non-sealed",
)

func isJavaReserved(name string) bool {
	if name == "" {
		return true
	}
	return javaKeywords[name] || javaJdkPreserved[name] || obf.IsReservedWord(obf.LangJava, name)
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
	for i := openIdx; i < len(toks); i++ {
		if toks[i].kind == tokPunct {
			switch toks[i].raw {
			case "<":
				depth++
			case ">":
				depth--
				if depth <= 0 {
					return i + 1
				}
			case ">>":
				depth -= 2
				if depth <= 0 {
					return i + 1
				}
			case ">>>":
				depth -= 3
				if depth <= 0 {
					return i + 1
				}
			case ";", "{":
				return openIdx + 1
			}
		}
	}
	return len(toks)
}

// collectJavaExports inspects a .java file and records:
// - Public top-level type name (preserved to match <ClassName>.java filename, though Unicode-escaped in aggressive mode)
// - Non-public / inner classes, interfaces, enums, records
// - Project methods (excluding @Override and JDK/Object methods), fields, record components, enum constants
func collectJavaExports(toks []token, relPath string, ctx *obf.SymbolContext) {
	ctx.EnsureInitialized()
	syms := ctx.EnsureModuleExports(obf.LangJava, nsJavaSyms)
	pubTypes := ctx.EnsureModuleExports(obf.LangJava, nsJavaPublicTypes)
	overrideMeths := ctx.EnsureModuleExports(obf.LangJava, nsJavaOverrideMeth)

	// Record filename stem as a public/file-entry type so javac always matches Filename.java <-> class Filename
	baseName := strings.TrimSuffix(filepath.Base(relPath), filepath.Ext(relPath))
	if baseName != "" {
		pubTypes[baseName] = baseName
	}

	// Pass 1: find any @Override methods in this file so we never rename an overridden method
	for i := 0; i < len(toks); i++ {
		if toks[i].kind == tokPunct && toks[i].raw == "@" && i+1 < len(toks) && toks[i+1].kind == tokIdent && toks[i+1].raw == "Override" {
			// Scan forward to method name before `(`
			for j := i + 2; j < len(toks) && j < i+20; j++ {
				if toks[j].kind == tokPunct && toks[j].raw == "(" && j > 0 && toks[j-1].kind == tokIdent {
					overrideMeths[toks[j-1].raw] = toks[j-1].raw
					break
				}
				if toks[j].kind == tokPunct && (toks[j].raw == ";" || toks[j].raw == "{") {
					break
				}
			}
		}
	}

	collectJavaMembers(toks, 0, len(toks), 0, "", ctx, syms, pubTypes, overrideMeths)
}

func collectJavaMembers(
	toks []token,
	start, end int,
	nesting int,
	enclosingClass string,
	ctx *obf.SymbolContext,
	syms, pubTypes, overrideMeths map[string]string,
) {
	i := start
	for i < end {
		t := toks[i]
		if t.kind == tokPunct && t.raw == ";" {
			i++
			continue
		}
		// Skip package / import statements
		if t.kind == tokIdent && (t.raw == "package" || t.raw == "import") {
			for i < end && !(toks[i].kind == tokPunct && toks[i].raw == ";") {
				i++
			}
			i++
			continue
		}
		// Skip static/instance initializer blocks `{ ... }`
		if t.kind == tokPunct && t.raw == "{" {
			i = skipBalanced(toks, i, "{", "}")
			continue
		}

		// Collect annotations & modifiers preceding a declaration
		isPublic := false
		hasOverride := false
		for i < end {
			if toks[i].kind == tokPunct && toks[i].raw == "@" {
				i++
				if i < end && toks[i].kind == tokIdent {
					if toks[i].raw == "Override" {
						hasOverride = true
					}
					i++
					for i < end && toks[i].kind == tokPunct && toks[i].raw == "." {
						i += 2
					}
					if i < end && toks[i].kind == tokPunct && toks[i].raw == "(" {
						i = skipBalanced(toks, i, "(", ")")
					}
				}
				continue
			}
			if toks[i].kind == tokIdent && javaModifiers[toks[i].raw] {
				if toks[i].raw == "public" {
					isPublic = true
				}
				i++
				continue
			}
			break
		}
		if i >= end {
			break
		}
		// Skip generic method type parameters `<T extends Comparable<T>>`
		if toks[i].kind == tokPunct && toks[i].raw == "<" {
			i = skipAngleBalanced(toks, i)
			if i >= end {
				break
			}
		}

		// Type declaration: class / interface / enum / record
		if toks[i].kind == tokIdent && (toks[i].raw == "class" || toks[i].raw == "interface" || toks[i].raw == "enum" || toks[i].raw == "record") {
			kindKw := toks[i].raw
			i++
			typeName := ""
			if i < end && toks[i].kind == tokIdent {
				typeName = toks[i].raw
				i++
				if nesting == 0 && (isPublic || pubTypes[typeName] != "") {
					pubTypes[typeName] = typeName
				} else if !isJavaReserved(typeName) && pubTypes[typeName] == "" {
					obf.EnsureIdent(ctx, syms, "java:sym", typeName, true)
				}
			}
			// Record components: `record Point(int x, int y)`
			if kindKw == "record" {
				if i < end && toks[i].kind == tokPunct && toks[i].raw == "<" {
					i = skipAngleBalanced(toks, i)
				}
				if i < end && toks[i].kind == tokPunct && toks[i].raw == "(" {
					closeP := skipBalanced(toks, i, "(", ")")
					collectRecordComponents(toks[i+1:closeP-1], ctx, syms, pubTypes)
					i = closeP
				}
			}
			// Advance to '{'
			for i < end && !(toks[i].kind == tokPunct && toks[i].raw == "{") {
				i++
			}
			if i < end && toks[i].kind == tokPunct && toks[i].raw == "{" {
				bodyEnd := skipBalanced(toks, i, "{", "}")
				bodyStart := i + 1
				if kindKw == "enum" {
					bodyStart = collectJavaEnumConstants(toks, bodyStart, bodyEnd-1, ctx, syms, pubTypes)
				}
				collectJavaMembers(toks, bodyStart, bodyEnd-1, nesting+1, typeName, ctx, syms, pubTypes, overrideMeths)
				i = bodyEnd
				continue
			}
			continue
		}

		// Member inside a class/interface/enum/record: method, constructor, or field
		if nesting > 0 {
			// Scan until `;` or `{` at depth 0
			stmtStart := i
			parenIdx := -1
			paren := 0
			bracket := 0
			for i < end {
				tk := toks[i]
				if tk.kind == tokPunct {
					switch tk.raw {
					case "(":
						if paren == 0 && parenIdx < 0 {
							parenIdx = i
						}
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
					case "=":
						// Field initializer `int x = foo();` -> NOT a method!
						if paren == 0 && bracket == 0 && parenIdx < 0 {
							parenIdx = -2
						}
					case "{":
						if paren == 0 && bracket == 0 {
							bodyEnd := skipBalanced(toks, i, "{", "}")
							if parenIdx > stmtStart && toks[parenIdx-1].kind == tokIdent {
								mName := toks[parenIdx-1].raw
								if mName != enclosingClass && !hasOverride && overrideMeths[mName] == "" && !isJavaReserved(mName) && pubTypes[mName] == "" {
									obf.EnsureIdent(ctx, syms, "java:sym", mName, false)
								}
							}
							i = bodyEnd
							goto nextMember
						}
					case ";":
						if paren == 0 && bracket == 0 {
							if parenIdx > stmtStart && toks[parenIdx-1].kind == tokIdent {
								// Abstract / interface method
								mName := toks[parenIdx-1].raw
								if mName != enclosingClass && !hasOverride && overrideMeths[mName] == "" && !isJavaReserved(mName) && pubTypes[mName] == "" {
									obf.EnsureIdent(ctx, syms, "java:sym", mName, false)
								}
							} else {
								// Field declaration
								for _, fName := range extractJavaDeclNames(toks[stmtStart:i]) {
									if !isJavaReserved(fName) && pubTypes[fName] == "" {
										obf.EnsureIdent(ctx, syms, "java:sym", fName, false)
									}
								}
							}
							i++
							goto nextMember
						}
					}
				}
				i++
			}
		nextMember:
			continue
		}

		i++
	}
}

func collectRecordComponents(params []token, ctx *obf.SymbolContext, syms, pubTypes map[string]string) {
	extractJavaParamNames(params, func(name string) {
		if !isJavaReserved(name) && pubTypes[name] == "" {
			obf.EnsureIdent(ctx, syms, "java:sym", name, false)
		}
	})
}

func collectJavaEnumConstants(toks []token, start, end int, ctx *obf.SymbolContext, syms, pubTypes map[string]string) int {
	i := start
	atConst := true
	for i < end {
		t := toks[i]
		if t.kind == tokPunct && t.raw == ";" {
			return i + 1
		}
		if t.kind == tokPunct && t.raw == "(" {
			i = skipBalanced(toks, i, "(", ")")
			continue
		}
		if t.kind == tokPunct && t.raw == "{" {
			i = skipBalanced(toks, i, "{", "}")
			continue
		}
		if t.kind == tokPunct && t.raw == "," {
			atConst = true
			i++
			continue
		}
		if atConst && t.kind == tokIdent {
			if !isJavaReserved(t.raw) && pubTypes[t.raw] == "" {
				obf.EnsureIdent(ctx, syms, "java:sym", t.raw, true)
			}
			atConst = false
		}
		i++
	}
	return end
}

func extractJavaDeclNames(decl []token) []string {
	i := skipJavaType(decl, 0)
	if i >= len(decl) {
		return nil
	}
	var names []string
	for i < len(decl) {
		if decl[i].kind == tokIdent {
			names = append(names, decl[i].raw)
			i++
		}
		paren, brace, bracket := 0, 0, 0
		for i < len(decl) {
			t := decl[i]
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
				case ",":
					if paren == 0 && brace == 0 && bracket == 0 {
						i++
						goto nextVar
					}
				}
			}
			i++
		}
	nextVar:
	}
	return names
}

func skipJavaType(toks []token, start int) int {
	i := start
	n := len(toks)
	// Skip modifiers & annotations
	for i < n {
		if toks[i].kind == tokPunct && toks[i].raw == "@" {
			i++
			if i < n && toks[i].kind == tokIdent {
				i++
				if i < n && toks[i].kind == tokPunct && toks[i].raw == "(" {
					i = skipBalanced(toks, i, "(", ")")
				}
			}
			continue
		}
		if toks[i].kind == tokIdent && javaModifiers[toks[i].raw] {
			i++
			continue
		}
		break
	}
	if i >= n {
		return n
	}
	// Consume base type name (possibly dotted `pkg.Type` with generics `<...>` and arrays `[]`)
	if toks[i].kind == tokIdent {
		i++
		for i < n {
			if toks[i].kind == tokPunct && toks[i].raw == "." && i+1 < n && toks[i+1].kind == tokIdent {
				i += 2
				continue
			}
			if toks[i].kind == tokPunct && toks[i].raw == "<" {
				i = skipAngleBalanced(toks, i)
				continue
			}
			if toks[i].kind == tokPunct && toks[i].raw == "[" && i+1 < n && toks[i+1].kind == tokPunct && toks[i+1].raw == "]" {
				i += 2
				continue
			}
			if toks[i].kind == tokPunct && toks[i].raw == "..." {
				i++
				continue
			}
			break
		}
	}
	return i
}

func extractJavaParamNames(params []token, reg func(string)) {
	i := 0
	for i < len(params) {
		paren, angle, bracket := 0, 0, 0
		end := i
		for end < len(params) {
			t := params[end]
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
						angle++
					}
				case ">":
					if paren == 0 && angle > 0 {
						angle--
					}
				case ">>":
					if paren == 0 && angle > 0 {
						angle -= 2
						if angle < 0 {
							angle = 0
						}
					}
				case "[":
					bracket++
				case "]":
					if bracket > 0 {
						bracket--
					}
				case ",":
					if paren == 0 && angle == 0 && bracket == 0 {
						goto gotSeg
					}
				}
			}
			end++
		}
	gotSeg:
		seg := params[i:end]
		// Strip trailing `[]`
		for len(seg) >= 2 && seg[len(seg)-1].kind == tokPunct && seg[len(seg)-1].raw == "]" && seg[len(seg)-2].raw == "[" {
			seg = seg[:len(seg)-2]
		}
		if len(seg) >= 2 && seg[len(seg)-1].kind == tokIdent {
			reg(seg[len(seg)-1].raw)
		}
		i = end + 1
	}
}
