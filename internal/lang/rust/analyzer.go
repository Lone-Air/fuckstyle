package rust

import (
	"path/filepath"
	"strings"

	"fuckstyle/internal/obf"
)

const (
	nsRustSyms = "syms"
	nsRustMods = "mods"
)

func makeWordSet(words ...string) map[string]bool {
	m := make(map[string]bool, len(words))
	for _, w := range words {
		m[w] = true
	}
	return m
}

var rustExtraReserved = makeWordSet(
	// Standard macros & formatting
	"println", "print", "eprintln", "eprint", "format", "format_args",
	"write", "writeln", "vec", "panic", "assert", "assert_eq", "assert_ne",
	"debug_assert", "debug_assert_eq", "debug_assert_ne",
	"dbg", "todo", "unimplemented", "unreachable", "matches",
	"include_str", "include_bytes", "env", "option_env", "concat", "stringify", "cfg",
	// Common std modules, types, traits, and methods (never rename!)
	"env", "args", "process", "exit", "io", "fmt", "fs", "path", "collections",
	"HashMap", "BTreeMap", "HashSet", "BTreeSet", "VecDeque", "Rc", "Arc", "Cell", "RefCell",
	"Mutex", "RwLock", "Path", "PathBuf", "File", "Formatter",
	"new", "with_capacity", "default", "from", "into", "try_from", "try_into",
	"clone", "copy", "eq", "ne", "cmp", "partial_cmp", "hash", "drop",
	"next", "iter", "iter_mut", "into_iter", "collect", "map", "filter", "fold", "sum", "count",
	"enumerate", "zip", "take", "skip", "rev", "any", "all", "find", "position", "max", "min",
	"len", "is_empty", "push", "pop", "insert", "remove", "get", "get_mut", "contains", "clear",
	"push_str", "as_str", "as_bytes", "chars", "bytes", "lines", "split", "trim", "trim_end",
	"starts_with", "ends_with", "replace", "to_string", "to_owned", "to_lowercase", "to_uppercase",
	"parse", "unwrap", "unwrap_or", "unwrap_or_else", "unwrap_or_default", "expect",
	"is_some", "is_none", "is_ok", "is_err", "ok", "err", "as_ref", "as_mut", "and_then", "map_err",
	"sort", "sort_by", "dedup", "reverse", "extend", "join", "abs", "pow", "min", "max", "clamp",
	"deref", "deref_mut", "index", "index_mut", "add", "sub", "mul", "div", "rem", "neg",
	"read_to_string", "write_all", "flush", "stdout", "stderr", "stdin",
	"Ordering", "Less", "Equal", "Greater",
)

var rustStdTraits = makeWordSet(
	"Display", "Debug", "Default", "Clone", "Copy", "Drop",
	"PartialEq", "Eq", "PartialOrd", "Ord", "Hash",
	"From", "Into", "TryFrom", "TryInto", "AsRef", "AsMut",
	"Deref", "DerefMut", "Index", "IndexMut", "Iterator", "IntoIterator",
	"Add", "Sub", "Mul", "Div", "Rem", "Neg", "Error", "Read", "Write", "Send", "Sync",
)

func isRustReserved(name string) bool {
	if name == "" || strings.HasPrefix(name, "r#") {
		return true
	}
	return obf.IsReservedWord(obf.LangRust, name) || rustExtraReserved[name]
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
			case "{", ";":
				return openIdx + 1
			}
		}
	}
	return len(toks)
}

// collectRustExports scans a .rs file to record:
// - file-backed module names (`mod foo;` and file stems) to preserve on-disk module resolution
// - project-wide functions, structs, enums, enum variants, traits, type aliases, consts, statics,
//   struct fields, and impl methods so multi-file Cargo/rustc projects and dynamic `add` stay synced.
func collectRustExports(toks []token, relPath string, ctx *obf.SymbolContext) {
	ctx.EnsureInitialized()
	syms := ctx.EnsureModuleExports(obf.LangRust, nsRustSyms)
	mods := ctx.EnsureModuleExports(obf.LangRust, nsRustMods)

	// Record directory/file module names derived from relPath (e.g. src/billing/calc.rs -> "billing", "calc")
	clean := obf.NormalizeRelPath(relPath)
	parts := strings.Split(clean, "/")
	for idx, seg := range parts {
		if idx == 0 && seg == "src" {
			continue
		}
		stem := strings.TrimSuffix(seg, filepath.Ext(seg))
		if stem != "" && stem != "mod" && stem != "lib" && stem != "main" {
			mods[stem] = stem
		}
	}

	collectRustItems(toks, 0, len(toks), false, ctx, syms, mods)
}

func collectRustItems(
	toks []token,
	start, end int,
	inStdTraitImpl bool,
	ctx *obf.SymbolContext,
	syms, mods map[string]string,
) {
	i := start
	for i < end {
		t := toks[i]

		// Skip attributes `#[...]` and `#![...]`
		if t.kind == tokPunct && t.raw == "#" {
			j := i + 1
			if j < end && toks[j].kind == tokPunct && toks[j].raw == "!" {
				j++
			}
			if j < end && toks[j].kind == tokPunct && toks[j].raw == "[" {
				i = skipBalanced(toks, j, "[", "]")
				continue
			}
			i++
			continue
		}

		// `mod name;` or `mod name { ... }`
		if t.kind == tokIdent && t.raw == "mod" && i+1 < end && toks[i+1].kind == tokIdent {
			modName := toks[i+1].raw
			mods[modName] = modName
			j := i + 2
			if j < end && toks[j].kind == tokPunct && toks[j].raw == "{" {
				bodyEnd := skipBalanced(toks, j, "{", "}")
				collectRustItems(toks, j+1, bodyEnd-1, false, ctx, syms, mods)
				i = bodyEnd
				continue
			}
			i = j
			continue
		}

		// `fn name`
		if t.kind == tokIdent && t.raw == "fn" && i+1 < end && toks[i+1].kind == tokIdent {
			fnName := toks[i+1].raw
			if !inStdTraitImpl && !isRustReserved(fnName) && mods[fnName] == "" {
				obf.EnsureIdent(ctx, syms, "rust:sym", fnName, false)
			}
			// Skip to body `{ ... }` or `;`
			j := i + 2
			for j < end && !(toks[j].kind == tokPunct && (toks[j].raw == "{" || toks[j].raw == ";")) {
				if toks[j].kind == tokPunct && toks[j].raw == "(" {
					j = skipBalanced(toks, j, "(", ")")
					continue
				}
				j++
			}
			if j < end && toks[j].kind == tokPunct && toks[j].raw == "{" {
				i = skipBalanced(toks, j, "{", "}")
				continue
			}
			i = j + 1
			continue
		}

		// `struct Name`
		if t.kind == tokIdent && t.raw == "struct" && i+1 < end && toks[i+1].kind == tokIdent {
			sName := toks[i+1].raw
			if !isRustReserved(sName) && mods[sName] == "" {
				obf.EnsureIdent(ctx, syms, "rust:type", sName, true)
			}
			j := i + 2
			for j < end && !(toks[j].kind == tokPunct && (toks[j].raw == "{" || toks[j].raw == ";" || toks[j].raw == "(")) {
				if toks[j].kind == tokPunct && toks[j].raw == "<" {
					j = skipAngleBalanced(toks, j)
					continue
				}
				j++
			}
			if j < end && toks[j].kind == tokPunct && toks[j].raw == "{" {
				bodyEnd := skipBalanced(toks, j, "{", "}")
				collectRustStructFields(toks[j+1:bodyEnd-1], ctx, syms, mods)
				i = bodyEnd
				continue
			}
			i = j + 1
			continue
		}

		// `enum Name { Variant1, Variant2 { f: T }, ... }`
		if t.kind == tokIdent && t.raw == "enum" && i+1 < end && toks[i+1].kind == tokIdent {
			eName := toks[i+1].raw
			if !isRustReserved(eName) && mods[eName] == "" {
				obf.EnsureIdent(ctx, syms, "rust:type", eName, true)
			}
			j := i + 2
			for j < end && !(toks[j].kind == tokPunct && toks[j].raw == "{") {
				if toks[j].kind == tokPunct && toks[j].raw == "<" {
					j = skipAngleBalanced(toks, j)
					continue
				}
				j++
			}
			if j < end && toks[j].kind == tokPunct && toks[j].raw == "{" {
				bodyEnd := skipBalanced(toks, j, "{", "}")
				collectRustEnumVariants(toks[j+1:bodyEnd-1], ctx, syms, mods)
				i = bodyEnd
				continue
			}
			i = j
			continue
		}

		// `trait Name { ... }`
		if t.kind == tokIdent && t.raw == "trait" && i+1 < end && toks[i+1].kind == tokIdent {
			trName := toks[i+1].raw
			if !isRustReserved(trName) && mods[trName] == "" {
				obf.EnsureIdent(ctx, syms, "rust:type", trName, true)
			}
			j := i + 2
			for j < end && !(toks[j].kind == tokPunct && toks[j].raw == "{") {
				j++
			}
			if j < end && toks[j].kind == tokPunct && toks[j].raw == "{" {
				bodyEnd := skipBalanced(toks, j, "{", "}")
				collectRustItems(toks, j+1, bodyEnd-1, false, ctx, syms, mods)
				i = bodyEnd
				continue
			}
			i = j
			continue
		}

		// `impl ... { ... }`
		if t.kind == tokIdent && t.raw == "impl" {
			j := i + 1
			isStdImpl := false
			// Detect `impl [generics] [path::]StdTrait for Target`
			for k := j; k < end && !(toks[k].kind == tokPunct && toks[k].raw == "{"); k++ {
				if toks[k].kind == tokIdent && toks[k].raw == "for" {
					// Check identifier before `for` (skipping `<...>`)
					p := k - 1
					if p >= j && toks[p].kind == tokPunct && toks[p].raw == ">" {
						depth := 0
						for p >= j {
							if toks[p].kind == tokPunct && toks[p].raw == ">" {
								depth++
							} else if toks[p].kind == tokPunct && toks[p].raw == "<" {
								depth--
								if depth == 0 {
									p--
									break
								}
							}
							p--
						}
					}
					if p >= j && toks[p].kind == tokIdent && rustStdTraits[toks[p].raw] {
						isStdImpl = true
					}
					break
				}
			}
			for j < end && !(toks[j].kind == tokPunct && toks[j].raw == "{") {
				j++
			}
			if j < end && toks[j].kind == tokPunct && toks[j].raw == "{" {
				bodyEnd := skipBalanced(toks, j, "{", "}")
				collectRustItems(toks, j+1, bodyEnd-1, isStdImpl, ctx, syms, mods)
				i = bodyEnd
				continue
			}
			i = j
			continue
		}

		// `const NAME: T = ...;` / `static [mut] NAME: T = ...;` / `type Alias = ...;`
		if t.kind == tokIdent && (t.raw == "const" || t.raw == "static" || t.raw == "type") {
			j := i + 1
			if t.raw == "const" && j < end && toks[j].kind == tokIdent && toks[j].raw == "fn" {
				// `const fn` -> let the `fn` branch handle it!
				i++
				continue
			}
			if t.raw == "static" && j < end && toks[j].kind == tokIdent && toks[j].raw == "mut" {
				j++
			}
			if j < end && toks[j].kind == tokIdent {
				name := toks[j].raw
				if !isRustReserved(name) && mods[name] == "" {
					obf.EnsureIdent(ctx, syms, "rust:sym", name, t.raw == "type" || t.raw == "const" || t.raw == "static")
				}
			}
			for j < end && !(toks[j].kind == tokPunct && toks[j].raw == ";") {
				j++
			}
			i = j + 1
			continue
		}

		i++
	}
}

func collectRustStructFields(body []token, ctx *obf.SymbolContext, syms, mods map[string]string) {
	i := 0
	for i < len(body) {
		// Skip attributes `#[...]`
		if body[i].kind == tokPunct && body[i].raw == "#" && i+1 < len(body) && body[i+1].kind == tokPunct && body[i+1].raw == "[" {
			i = skipBalanced(body, i+1, "[", "]")
			continue
		}
		// Skip `pub` / `pub(crate)`
		if body[i].kind == tokIdent && body[i].raw == "pub" {
			i++
			if i < len(body) && body[i].kind == tokPunct && body[i].raw == "(" {
				i = skipBalanced(body, i, "(", ")")
			}
			continue
		}
		// `field_name: Type,`
		if body[i].kind == tokIdent && i+1 < len(body) && body[i+1].kind == tokPunct && body[i+1].raw == ":" {
			fName := body[i].raw
			if !isRustReserved(fName) && mods[fName] == "" {
				obf.EnsureIdent(ctx, syms, "rust:field", fName, false)
			}
			// Skip to ',' at depth 0
			i += 2
			paren, brace, bracket, angle := 0, 0, 0, 0
			for i < len(body) {
				if body[i].kind == tokPunct {
					switch body[i].raw {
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
						angle++
					case ">":
						if angle > 0 {
							angle--
						}
					case ",":
						if paren == 0 && brace == 0 && bracket == 0 && angle == 0 {
							i++
							goto nextField
						}
					}
				}
				i++
			}
		nextField:
			continue
		}
		i++
	}
}

func collectRustEnumVariants(body []token, ctx *obf.SymbolContext, syms, mods map[string]string) {
	i := 0
	for i < len(body) {
		if body[i].kind == tokPunct && body[i].raw == "#" && i+1 < len(body) && body[i+1].kind == tokPunct && body[i+1].raw == "[" {
			i = skipBalanced(body, i+1, "[", "]")
			continue
		}
		if body[i].kind == tokIdent {
			vName := body[i].raw
			if !isRustReserved(vName) && mods[vName] == "" {
				obf.EnsureIdent(ctx, syms, "rust:type", vName, true)
			}
			i++
			if i < len(body) && body[i].kind == tokPunct && body[i].raw == "(" {
				i = skipBalanced(body, i, "(", ")")
			} else if i < len(body) && body[i].kind == tokPunct && body[i].raw == "{" {
				endB := skipBalanced(body, i, "{", "}")
				collectRustStructFields(body[i+1:endB-1], ctx, syms, mods)
				i = endB
			}
			// Skip discriminant `= expr` until ','
			paren, brace := 0, 0
			for i < len(body) {
				if body[i].kind == tokPunct {
					switch body[i].raw {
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
					case ",":
						if paren == 0 && brace == 0 {
							i++
							goto nextVar
						}
					}
				}
				i++
			}
		nextVar:
			continue
		}
		i++
	}
}
