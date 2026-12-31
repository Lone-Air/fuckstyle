package rust

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"

	"fuckstyle/internal/license"
	"fuckstyle/internal/obf"
)

type transformer struct{}

// New returns the Rust Transformer implementation supporting Editions 2015–2024 with macro_rules! obfuscation.
func New() obf.Transformer {
	return &transformer{}
}

func (t *transformer) Language() obf.Language {
	return obf.LangRust
}

func (t *transformer) Extensions() []string {
	return []string{".rs"}
}

func (t *transformer) CollectExports(src []byte, relPath string, ctx *obf.SymbolContext) error {
	if ctx == nil {
		return fmt.Errorf("rust: nil SymbolContext")
	}
	toks := lexRust(src)
	collectRustExports(toks, relPath, ctx)
	return nil
}

var rustFormatMacros = makeWordSet(
	"println", "print", "eprintln", "eprint", "format", "format_args", "panic",
)

var rustWriteMacros = makeWordSet(
	"write", "writeln",
)

func (t *transformer) Transform(src []byte, opts obf.TransformOptions, ctx *obf.SymbolContext) ([]byte, error) {
	if ctx == nil {
		ctx = obf.NewSymbolContext(opts.Seed)
	}
	ctx.EnsureInitialized()
	if opts.Seed != "" && ctx.Seed == "" {
		ctx.Seed = opts.Seed
	}
	if _, err := obf.NormalizeStandard(obf.LangRust, opts.Standard); err != nil {
		return nil, err
	}

	toks := lexRust(src)
	relPath := obf.NormalizeRelPath(opts.RelPath)

	globalSyms := ctx.EnsureModuleExports(obf.LangRust, nsRustSyms)
	mods := ctx.EnsureModuleExports(obf.LangRust, nsRustMods)

	// Pre-scan file-local variables, fn params, for-loop vars, match bindings, closure params, lifetimes
	fileLocals, fileLifetimes := preScanRustFileLocals(toks, relPath, globalSyms, mods, ctx)

	// Allocate aggressive macro_rules! helper names for this file
	var mXor, mRet, mOpq string
	if opts.Aggressive {
		mXor = obf.NextIdent(ctx, "rust:mac:"+relPath, "xor", false)
		mRet = obf.NextIdent(ctx, "rust:mac:"+relPath, "ret", false)
		mOpq = obf.NextIdent(ctx, "rust:mac:"+relPath, "opq", false)
	}

	resolveIdent := func(name string) string {
		if isRustReserved(name) || mods[name] != "" {
			return name
		}
		if v, ok := globalSyms[name]; ok {
			return v
		}
		if v, ok := fileLocals[name]; ok {
			return v
		}
		return name
	}

	// Find indices of format string literals inside println!/format!/write! etc.
	fmtStrIndices := findFormatStringIndices(toks)
	// Find indices of integer literals that are unsafe to XOR-wrap (match patterns, array lengths, tuple indices, consts/discriminants in enums)
	unsafeIntIndices := findUnsafeRustIntIndices(toks)
	// Find indices of macro_rules! blocks or attributes to skip
	skipAttrOrMacro := findAttrAndMacroSkip(toks)

	// Separate leading inner attributes (`#![...]`) so our `#![allow(warnings)]` and `macro_rules!` go in valid order!
	innerAttrEnd := 0
	for innerAttrEnd < len(toks) {
		if toks[innerAttrEnd].kind == tokPunct && toks[innerAttrEnd].raw == "#" &&
			innerAttrEnd+2 < len(toks) && toks[innerAttrEnd+1].kind == tokPunct && toks[innerAttrEnd+1].raw == "!" &&
			toks[innerAttrEnd+2].kind == tokPunct && toks[innerAttrEnd+2].raw == "[" {
			innerAttrEnd = skipBalanced(toks, innerAttrEnd+2, "[", "]")
			continue
		}
		break
	}

	var emitted []token
	// Emit existing inner attributes first, then `#![allow(warnings)]`
	emitted = append(emitted, toks[:innerAttrEnd]...)
	emitted = append(emitted, lexRust([]byte("#![allow(warnings)]"))...)

	// Emit aggressive macro_rules! definitions right after inner attributes!
	if opts.Aggressive {
		macSrc := fmt.Sprintf(
			"macro_rules! %s{($a:expr,$b:expr)=>((($a)^($b)));}"+
				"macro_rules! %s{($e:expr)=>({return $e});()=>({return});}"+
				"macro_rules! %s{($a:expr,$b:expr,$c:expr,$d:expr)=>{if(($a)^($b))==0{let _k:u64=(($c)^($d));let _=_k;}};}",
			mXor, mRet, mOpq,
		)
		emitted = append(emitted, lexRust([]byte(macSrc))...)
	}

	n := len(toks)
	afterStdRoot := false
	afterExtern := false

	for i := innerAttrEnd; i < n; i++ {
		tok := toks[i]

		// Keep attributes & existing macro_rules! untouched
		if skipAttrOrMacro[i] {
			emitted = append(emitted, tok)
			afterStdRoot = false
			afterExtern = false
			continue
		}

		// Preserve `extern "C"` ABI string
		if afterExtern && tok.kind == tokString {
			emitted = append(emitted, tok)
			afterExtern = false
			continue
		}
		afterExtern = false

		// Aggressive `return expr;` -> `mRet!(expr);` rewrite (only when followed by expr + `;` or bare `;`)
		if opts.Aggressive && tok.kind == tokIdent && tok.raw == "return" {
			semi := findReturnSemi(toks, i+1)
			if semi == i+1 {
				emitted = append(emitted,
					token{kind: tokIdent, raw: mRet},
					token{kind: tokPunct, raw: "!"},
					token{kind: tokPunct, raw: "("},
					token{kind: tokPunct, raw: ")"},
					toks[semi],
				)
				i = semi
				continue
			} else if semi > i+1 {
				emitted = append(emitted,
					token{kind: tokIdent, raw: mRet},
					token{kind: tokPunct, raw: "!"},
					token{kind: tokPunct, raw: "("},
				)
				// Emit expression tokens recursively via simple slice transform
				for k := i + 1; k < semi; k++ {
					emitted = append(emitted, transformSingleRustTok(toks, k, opts, ctx, globalSyms, fileLocals, fileLifetimes, mods, fmtStrIndices, unsafeIntIndices, mXor, resolveIdent)...)
				}
				emitted = append(emitted,
					token{kind: tokPunct, raw: ")"},
					toks[semi],
				)
				i = semi
				continue
			}
		}

		// Opaque dead code injection at function/control `{`
		if tok.kind == tokPunct && tok.raw == "{" {
			emitted = append(emitted, tok)
			if opts.OpaqueControlFlow && isRustOpaqueSafeBrace(toks, i) {
				emitted = append(emitted, makeRustOpaqueTokens(ctx, relPath, opts.Seed, i, opts.Aggressive, mOpq)...)
			}
			afterStdRoot = false
			continue
		}

		// Track `std::` / `core::` / `alloc::` path chains so stdlib symbols are never renamed
		if tok.kind == tokIdent && (tok.raw == "std" || tok.raw == "core" || tok.raw == "alloc") &&
			i+1 < n && toks[i+1].kind == tokPunct && toks[i+1].raw == "::" {
			afterStdRoot = true
			emitted = append(emitted, tok)
			continue
		}
		if afterStdRoot {
			if tok.kind == tokPunct && tok.raw == "::" {
				emitted = append(emitted, tok)
				continue
			}
			if tok.kind == tokIdent {
				emitted = append(emitted, tok)
				if !(i+1 < n && toks[i+1].kind == tokPunct && toks[i+1].raw == "::") {
					afterStdRoot = false
				}
				continue
			}
			if tok.kind == tokPunct && tok.raw == "{" {
				// `use std::io::{self, Write};` -> keep entire `{...}` untouched!
				endB := skipBalanced(toks, i, "{", "}")
				emitted = append(emitted, toks[i:endB]...)
				i = endB - 1
				afterStdRoot = false
				continue
			}
			afterStdRoot = false
		}

		if tok.kind == tokIdent && tok.raw == "extern" {
			afterExtern = true
			emitted = append(emitted, tok)
			continue
		}

		emitted = append(emitted, transformSingleRustTok(toks, i, opts, ctx, globalSyms, fileLocals, fileLifetimes, mods, fmtStrIndices, unsafeIntIndices, mXor, resolveIdent)...)
	}

	out := emitRustTokens(emitted, opts.IncludeLicense)
	return []byte(out), nil
}

func transformSingleRustTok(
	toks []token,
	i int,
	opts obf.TransformOptions,
	ctx *obf.SymbolContext,
	globalSyms, fileLocals, fileLifetimes, mods map[string]string,
	fmtStrIndices, unsafeIntIndices map[int]bool,
	mXor string,
	resolveIdent func(string) string,
) []token {
	tok := toks[i]
	n := len(toks)

	switch tok.kind {
	case tokString:
		if opts.EncodeLiterals {
			if fmtStrIndices[i] {
				return []token{{kind: tokString, raw: encodeRustFormatString(tok.raw, resolveIdent)}}
			}
			return []token{{kind: tokString, raw: encodeRustStringLiteral(tok.raw)}}
		}
		return []token{tok}

	case tokRawString:
		if opts.EncodeLiterals && !fmtStrIndices[i] {
			if enc, ok := encodeRustRawString(tok.raw); ok {
				return []token{{kind: tokString, raw: enc}}
			}
		}
		return []token{tok}

	case tokInt:
		if opts.EncodeLiterals && !unsafeIntIndices[i] {
			encoded := encodeRustIntLiteral(tok.raw, opts.Seed, i, opts.Aggressive, mXor)
			if encoded != tok.raw {
				return lexRust([]byte(encoded))
			}
		}
		return []token{tok}

	case tokLifetime:
		if obfLt, ok := fileLifetimes[tok.raw]; ok {
			return []token{{kind: tokLifetime, raw: obfLt}}
		}
		return []token{tok}

	case tokIdent:
		// Macro invocation `name!` -> keep builtin/unknown macros intact
		if i+1 < n && toks[i+1].kind == tokPunct && toks[i+1].raw == "!" {
			return []token{tok}
		}
		// Member access `.field` or `.method(...)`: only rename if in globalSyms (never stdlib methods!)
		if i > 0 && toks[i-1].kind == tokPunct && toks[i-1].raw == "." {
			if v, ok := globalSyms[tok.raw]; ok && !isRustReserved(tok.raw) && mods[tok.raw] == "" {
				return []token{{kind: tokIdent, raw: v}}
			}
			return []token{tok}
		}
		// Path segment after `::`: rename if in globalSyms (and not a file module name)
		if i > 0 && toks[i-1].kind == tokPunct && toks[i-1].raw == "::" {
			if v, ok := globalSyms[tok.raw]; ok && !isRustReserved(tok.raw) && mods[tok.raw] == "" {
				return []token{{kind: tokIdent, raw: v}}
			}
			return []token{tok}
		}
		return []token{{kind: tokIdent, raw: resolveIdent(tok.raw)}}

	default:
		return []token{tok}
	}
}

func preScanRustFileLocals(
	toks []token,
	relPath string,
	globalSyms, mods map[string]string,
	ctx *obf.SymbolContext,
) (locals map[string]string, lifetimes map[string]string) {
	locals = make(map[string]string)
	lifetimes = make(map[string]string)

	regLocal := func(name string) {
		if isRustReserved(name) || mods[name] != "" {
			return
		}
		if _, exists := globalSyms[name]; exists {
			return
		}
		if _, exists := locals[name]; !exists {
			locals[name] = obf.NextIdent(ctx, "rust:local:"+relPath, name, false)
		}
	}

	n := len(toks)
	for i := 0; i < n; i++ {
		t := toks[i]
		// Lifetimes `'a` -> `'_l01...` (never `'static` or `'_`)
		if t.kind == tokLifetime && t.raw != "'static" && t.raw != "'_" {
			if _, ok := lifetimes[t.raw]; !ok {
				lifetimes[t.raw] = "'" + obf.NextIdent(ctx, "rust:lt:"+relPath, t.raw, false)
			}
			continue
		}
		// `let [mut] pat [: Type] = ...`
		if t.kind == tokIdent && t.raw == "let" {
			j := i + 1
			// Scan pattern until `:` or `=` or `;`
			extractRustPatternIdents(toks, j, regLocal)
			continue
		}
		// `for pat in ...`
		if t.kind == tokIdent && t.raw == "for" {
			// Distinguish `for x in iter` from `impl Trait for Type`
			if i > 0 && toks[i-1].kind == tokIdent && (toks[i-1].raw == "impl" || rustStdTraits[toks[i-1].raw]) {
				continue
			}
			// Check if `in` appears before `{` or `;`
			hasIn := false
			for k := i + 1; k < n && k < i+12; k++ {
				if toks[k].kind == tokIdent && toks[k].raw == "in" {
					hasIn = true
					break
				}
				if toks[k].kind == tokPunct && (toks[k].raw == "{" || toks[k].raw == ";") {
					break
				}
			}
			if hasIn {
				extractRustPatternIdents(toks, i+1, regLocal)
			}
			continue
		}
		// `fn name[<...>](param1: T, mut param2: U)`
		if t.kind == tokIdent && t.raw == "fn" && i+1 < n && toks[i+1].kind == tokIdent {
			j := i + 2
			if j < n && toks[j].kind == tokPunct && toks[j].raw == "<" {
				endAng := skipAngleBalanced(toks, j)
				// Register generic type parameters `<T, U>`
				for k := j + 1; k < endAng-1; k++ {
					if toks[k].kind == tokIdent && (k == j+1 || (toks[k-1].kind == tokPunct && toks[k-1].raw == ",")) {
						regLocal(toks[k].raw)
					}
				}
				j = endAng
			}
			if j < n && toks[j].kind == tokPunct && toks[j].raw == "(" {
				closeP := skipBalanced(toks, j, "(", ")")
				extractRustFnParams(toks[j+1:closeP-1], regLocal)
			}
			continue
		}
		// Closures `|a, mut b: i32| ...`
		if t.kind == tokPunct && t.raw == "|" {
			// Check if this looks like a closure parameter list rather than bitwise OR
			if i == 0 || (toks[i-1].kind == tokPunct && (toks[i-1].raw == "(" || toks[i-1].raw == "," || toks[i-1].raw == "=" || toks[i-1].raw == "{" || toks[i-1].raw == "=>")) ||
				(toks[i-1].kind == tokIdent && (toks[i-1].raw == "move" || toks[i-1].raw == "return")) {
				// Find closing `|`
				for k := i + 1; k < n && k < i+30; k++ {
					if toks[k].kind == tokPunct && toks[k].raw == "|" {
						extractRustClosureParams(toks[i+1:k], regLocal)
						break
					}
					if toks[k].kind == tokPunct && (toks[k].raw == ";" || toks[k].raw == "{") {
						break
					}
				}
			}
		}
	}
	return locals, lifetimes
}

func extractRustPatternIdents(toks []token, start int, reg func(string)) {
	paren, brace := 0, 0
	for i := start; i < len(toks); i++ {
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
			case "=", ";", ":":
				if paren == 0 && brace == 0 {
					return
				}
			}
			continue
		}
		if t.kind == tokIdent {
			if t.raw == "in" && paren == 0 && brace == 0 {
				return
			}
			if t.raw == "mut" || t.raw == "ref" || t.raw == "_" {
				continue
			}
			// Skip enum/struct path prefixes `Some(x)` or `Foo::Bar(x)`
			if i+1 < len(toks) && toks[i+1].kind == tokPunct && (toks[i+1].raw == "::" || toks[i+1].raw == "(" || toks[i+1].raw == "{") {
				continue
			}
			if i > 0 && toks[i-1].kind == tokPunct && toks[i-1].raw == "::" {
				continue
			}
			reg(t.raw)
		}
	}
}

func extractRustFnParams(params []token, reg func(string)) {
	i := 0
	for i < len(params) {
		paren, bracket, angle := 0, 0, 0
		end := i
		for end < len(params) {
			if params[end].kind == tokPunct {
				switch params[end].raw {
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
				case "<":
					angle++
				case ">":
					if angle > 0 {
						angle--
					}
				case ",":
					if paren == 0 && bracket == 0 && angle == 0 {
						goto gotP
					}
				}
			}
			end++
		}
	gotP:
		seg := params[i:end]
		// Find `:` at depth 0: left side is parameter pattern (`[mut] name`)
		for k, st := range seg {
			if st.kind == tokPunct && st.raw == ":" {
				extractRustPatternIdents(seg[:k], 0, reg)
				break
			}
		}
		i = end + 1
	}
}

func extractRustClosureParams(params []token, reg func(string)) {
	i := 0
	for i < len(params) {
		angle := 0
		end := i
		for end < len(params) {
			if params[end].kind == tokPunct {
				switch params[end].raw {
				case "<":
					angle++
				case ">":
					if angle > 0 {
						angle--
					}
				case ",":
					if angle == 0 {
						goto gotCP
					}
				}
			}
			end++
		}
	gotCP:
		seg := params[i:end]
		cut := len(seg)
		for k, st := range seg {
			if st.kind == tokPunct && st.raw == ":" {
				cut = k
				break
			}
		}
		extractRustPatternIdents(seg[:cut], 0, reg)
		i = end + 1
	}
}

func findFormatStringIndices(toks []token) map[int]bool {
	out := make(map[int]bool)
	n := len(toks)
	for i := 0; i+3 < n; i++ {
		if toks[i].kind == tokIdent && toks[i+1].kind == tokPunct && toks[i+1].raw == "!" &&
			toks[i+2].kind == tokPunct && (toks[i+2].raw == "(" || toks[i+2].raw == "[" || toks[i+2].raw == "{") {
			name := toks[i].raw
			if rustFormatMacros[name] {
				if toks[i+3].kind == tokString || toks[i+3].kind == tokRawString {
					out[i+3] = true
				}
			} else if rustWriteMacros[name] {
				// First argument is writer, second argument (after `,`) is format string
				closeDelim := ")"
				if toks[i+2].raw == "[" {
					closeDelim = "]"
				} else if toks[i+2].raw == "{" {
					closeDelim = "}"
				}
				end := skipBalanced(toks, i+2, toks[i+2].raw, closeDelim)
				depth := 0
				for k := i + 3; k < end-1; k++ {
					if toks[k].kind == tokPunct {
						if toks[k].raw == "(" || toks[k].raw == "[" || toks[k].raw == "{" {
							depth++
						} else if toks[k].raw == ")" || toks[k].raw == "]" || toks[k].raw == "}" {
							if depth > 0 {
								depth--
							}
						} else if toks[k].raw == "," && depth == 0 {
							if k+1 < end-1 && (toks[k+1].kind == tokString || toks[k+1].kind == tokRawString) {
								out[k+1] = true
							}
							break
						}
					}
				}
			}
		}
	}
	return out
}

func findAttrAndMacroSkip(toks []token) map[int]bool {
	skip := make(map[int]bool)
	n := len(toks)
	for i := 0; i < n; i++ {
		// Attributes #[...] and #![...]
		if toks[i].kind == tokPunct && toks[i].raw == "#" {
			j := i + 1
			if j < n && toks[j].kind == tokPunct && toks[j].raw == "!" {
				j++
			}
			if j < n && toks[j].kind == tokPunct && toks[j].raw == "[" {
				end := skipBalanced(toks, j, "[", "]")
				for k := i; k < end; k++ {
					skip[k] = true
				}
				i = end - 1
				continue
			}
		}
		// User-defined macro_rules! blocks
		if toks[i].kind == tokIdent && toks[i].raw == "macro_rules" && i+1 < n && toks[i+1].kind == tokPunct && toks[i+1].raw == "!" {
			j := i + 2
			if j < n && toks[j].kind == tokIdent {
				j++
			}
			if j < n && toks[j].kind == tokPunct && (toks[j].raw == "{" || toks[j].raw == "(" || toks[j].raw == "[") {
				closeD := "}"
				if toks[j].raw == "(" {
					closeD = ")"
				} else if toks[j].raw == "[" {
					closeD = "]"
				}
				end := skipBalanced(toks, j, toks[j].raw, closeD)
				for k := i; k < end; k++ {
					skip[k] = true
				}
				i = end - 1
				continue
			}
		}
	}
	return skip
}

func findUnsafeRustIntIndices(toks []token) map[int]bool {
	unsafe := make(map[int]bool)
	n := len(toks)
	for i := 0; i < n; i++ {
		if toks[i].kind != tokInt {
			continue
		}
		// Tuple index `.0`, `.1`
		if i > 0 && toks[i-1].kind == tokPunct && toks[i-1].raw == "." {
			unsafe[i] = true
			continue
		}
		// Array repeat/length `[T; N]` (preceded by `;`)
		if i > 0 && toks[i-1].kind == tokPunct && toks[i-1].raw == ";" {
			unsafe[i] = true
			continue
		}
		// Range or match arm patterns: followed by `=>`, `|`, `..`, `..=` or preceded by `..`, `..=`, `|`
		if i+1 < n && toks[i+1].kind == tokPunct && (toks[i+1].raw == "=>" || toks[i+1].raw == "|" || toks[i+1].raw == ".." || toks[i+1].raw == "..=") {
			unsafe[i] = true
			continue
		}
		if i > 0 && toks[i-1].kind == tokPunct && (toks[i-1].raw == ".." || toks[i-1].raw == "..=" || toks[i-1].raw == "|") {
			unsafe[i] = true
			continue
		}
		// Enum discriminant or const generic `<N>`
		if i+1 < n && toks[i+1].kind == tokPunct && toks[i+1].raw == ">" {
			unsafe[i] = true
			continue
		}
	}
	// Also mark all integers inside `match` arm patterns (between `{` or `,` and `=>`) and `enum` bodies
	for i := 0; i < n; i++ {
		if toks[i].kind == tokIdent && toks[i].raw == "enum" {
			j := i + 1
			for j < n && !(toks[j].kind == tokPunct && toks[j].raw == "{") {
				j++
			}
			if j < n {
				end := skipBalanced(toks, j, "{", "}")
				for k := j; k < end; k++ {
					if toks[k].kind == tokInt {
						unsafe[k] = true
					}
				}
			}
		}
		if toks[i].kind == tokPunct && toks[i].raw == "=>" {
			// Walk back over simple pattern tokens
			for k := i - 1; k >= 0 && k >= i-6; k-- {
				if toks[k].kind == tokInt {
					unsafe[k] = true
				}
				if toks[k].kind == tokPunct && (toks[k].raw == "," || toks[k].raw == "{" || toks[k].raw == ";") {
					break
				}
			}
		}
	}
	return unsafe
}

func findReturnSemi(toks []token, start int) int {
	paren, brace, bracket := 0, 0, 0
	for i := start; i < len(toks); i++ {
		if toks[i].kind == tokPunct {
			switch toks[i].raw {
			case "(":
				paren++
			case ")":
				if paren > 0 {
					paren--
				} else {
					return -1
				}
			case "{":
				brace++
			case "}":
				if brace > 0 {
					brace--
				} else {
					return -1
				}
			case "[":
				bracket++
			case "]":
				if bracket > 0 {
					bracket--
				} else {
					return -1
				}
			case ";":
				if paren == 0 && brace == 0 && bracket == 0 {
					return i
				}
			}
		}
	}
	return -1
}

func isRustOpaqueSafeBrace(toks []token, braceIdx int) bool {
	if braceIdx == 0 || braceIdx+1 >= len(toks) {
		return false
	}
	// Never inject into empty `{}` or blocks starting with inner attributes `#![...]`
	if toks[braceIdx+1].kind == tokPunct && (toks[braceIdx+1].raw == "}" || toks[braceIdx+1].raw == "#") {
		return false
	}
	// Only inject at `fn ... {` bodies! Walk backward to find `fn` at same header level.
	paren, angle := 0, 0
	for j := braceIdx - 1; j >= 0; j-- {
		t := toks[j]
		if t.kind == tokPunct {
			switch t.raw {
			case ")":
				paren++
			case "(":
				if paren > 0 {
					paren--
				}
			case ">":
				angle++
			case "<":
				if angle > 0 {
					angle--
				}
			case ";", "{", "}":
				if paren == 0 {
					return false
				}
			}
		}
		if paren == 0 && t.kind == tokIdent {
			switch t.raw {
			case "fn":
				// Make sure it's not a `const fn` (cannot have runtime/let opaque blocks in older editions? Actually `if` works in const fn in 1.46+, wait: skip `const fn` just to be 100% safe!)
				if j > 0 && toks[j-1].kind == tokIdent && toks[j-1].raw == "const" {
					return false
				}
				return true
			case "struct", "enum", "trait", "impl", "mod", "match", "use", "macro_rules":
				return false
			}
		}
	}
	return false
}

func makeRustOpaqueTokens(ctx *obf.SymbolContext, relPath, seed string, salt int, aggressive bool, mOpq string) []token {
	h := sha256.Sum256([]byte(fmt.Sprintf("%s:rsopq:%s:%d", seed, relPath, salt)))
	k1 := (binary.BigEndian.Uint32(h[0:4]) & 0x7fffffff) | 0x01010101
	k2 := k1 ^ 0x0000001b
	k3 := (binary.BigEndian.Uint32(h[4:8]) & 0x7fffffff) | 0x02020202
	k4 := k3 ^ 0x0000002f
	if aggressive && mOpq != "" {
		code := fmt.Sprintf("%s!(0x%xi32,0x%xi32,0x%xu64,0x%xu64);", mOpq, k1, k2, k3, k4)
		return lexRust([]byte(code))
	}
	decoy := obf.FreshDecoyIdent(ctx, "rust:decoy:"+relPath, fmt.Sprintf("d%d", salt))
	code := fmt.Sprintf("if(0x%xi32^0x%xi32)==0{let %s:u64=0x%xu64^0x%xu64;let _=%s;}", k1, k2, decoy, k3, k4, decoy)
	return lexRust([]byte(code))
}

func encodeRustFormatString(raw string, resolveIdent func(string) string) string {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return raw
	}
	inner := raw[1 : len(raw)-1]
	var b strings.Builder
	b.WriteByte('"')
	i := 0
	n := len(inner)
	for i < n {
		// Escaped braces `{{` or `}}`
		if i+1 < n && ((inner[i] == '{' && inner[i+1] == '{') || (inner[i] == '}' && inner[i+1] == '}')) {
			b.WriteString(inner[i : i+2])
			i += 2
			continue
		}
		// Format placeholder `{...}`
		if inner[i] == '{' {
			end := strings.IndexByte(inner[i+1:], '}')
			if end >= 0 {
				placeholder := inner[i+1 : i+1+end]
				b.WriteByte('{')
				b.WriteString(rewriteRustFmtPlaceholder(placeholder, resolveIdent))
				b.WriteByte('}')
				i = i + 1 + end + 1
				continue
			}
		}
		// Escape sequence inside literal text
		if inner[i] == '\\' && i+1 < n {
			ch, nextI, ok := decodeOneRustEscape(inner, i)
			if ok {
				writeRustEscapedRune(&b, ch)
				i = nextI
				continue
			}
			b.WriteString(inner[i : i+2])
			i += 2
			continue
		}
		// Regular UTF-8 char outside placeholder
		for _, r := range inner[i:] {
			writeRustEscapedRune(&b, r)
			i += len(string(r))
			break
		}
	}
	b.WriteByte('"')
	return b.String()
}

func rewriteRustFmtPlaceholder(ph string, resolveIdent func(string) string) string {
	if ph == "" {
		return ""
	}
	argPart := ph
	specPart := ""
	if colon := strings.IndexByte(ph, ':'); colon >= 0 {
		argPart = ph[:colon]
		specPart = ph[colon:]
	}
	if argPart == "" || (argPart[0] >= '0' && argPart[0] <= '9') {
		return ph
	}
	// Named format argument: rename identifier!
	return resolveIdent(argPart) + specPart
}

func encodeRustStringLiteral(raw string) string {
	prefix := ""
	qIdx := strings.IndexByte(raw, '"')
	if qIdx < 0 || !strings.HasSuffix(raw, `"`) {
		return raw
	}
	prefix = raw[:qIdx]
	inner := raw[qIdx+1 : len(raw)-1]
	isByte := prefix == "b" || prefix == "c"

	var b strings.Builder
	b.WriteString(prefix)
	b.WriteByte('"')
	i := 0
	n := len(inner)
	for i < n {
		if inner[i] == '\\' && i+1 < n {
			if inner[i+1] == '\n' {
				// Line continuation in Rust string: skip `\`, `\n`, and leading whitespace
				i += 2
				for i < n && (inner[i] == ' ' || inner[i] == '\t' || inner[i] == '\r') {
					i++
				}
				continue
			}
			ch, nextI, ok := decodeOneRustEscape(inner, i)
			if !ok {
				return raw
			}
			if isByte {
				if ch > 0xff {
					return raw
				}
				fmt.Fprintf(&b, "\\x%02x", ch)
			} else {
				writeRustEscapedRune(&b, ch)
			}
			i = nextI
			continue
		}
		if isByte {
			fmt.Fprintf(&b, "\\x%02x", inner[i])
			i++
			continue
		}
		for _, r := range inner[i:] {
			writeRustEscapedRune(&b, r)
			i += len(string(r))
			break
		}
	}
	b.WriteByte('"')
	return b.String()
}

func encodeRustRawString(raw string) (string, bool) {
	// Parse [b|c]r#*"..."#*
	i := 0
	prefix := ""
	if len(raw) > 0 && (raw[0] == 'b' || raw[0] == 'c') {
		prefix = raw[:1]
		i = 1
	}
	if i >= len(raw) || raw[i] != 'r' {
		return "", false
	}
	i++
	hashes := 0
	for i < len(raw) && raw[i] == '#' {
		hashes++
		i++
	}
	if i >= len(raw) || raw[i] != '"' {
		return "", false
	}
	endMarker := `"` + strings.Repeat("#", hashes)
	if !strings.HasSuffix(raw, endMarker) {
		return "", false
	}
	content := raw[i+1 : len(raw)-len(endMarker)]
	isByte := prefix == "b" || prefix == "c"
	var b strings.Builder
	b.WriteString(prefix)
	b.WriteByte('"')
	if isByte {
		for k := 0; k < len(content); k++ {
			fmt.Fprintf(&b, "\\x%02x", content[k])
		}
	} else {
		for _, r := range content {
			writeRustEscapedRune(&b, r)
		}
	}
	b.WriteByte('"')
	return b.String(), true
}

func writeRustEscapedRune(b *strings.Builder, r rune) {
	if r >= 0 && r <= 0x7f {
		fmt.Fprintf(b, "\\x%02x", r)
	} else {
		fmt.Fprintf(b, "\\u{%x}", r)
	}
}

func decodeOneRustEscape(s string, i int) (rune, int, bool) {
	if i+1 >= len(s) {
		return 0, i, false
	}
	switch s[i+1] {
	case 'n':
		return '\n', i + 2, true
	case 'r':
		return '\r', i + 2, true
	case 't':
		return '\t', i + 2, true
	case '\\':
		return '\\', i + 2, true
	case '0':
		return 0, i + 2, true
	case '\'':
		return '\'', i + 2, true
	case '"':
		return '"', i + 2, true
	case 'x':
		if i+4 <= len(s) {
			v, err := strconv.ParseUint(s[i+2:i+4], 16, 32)
			if err == nil {
				return rune(v), i + 4, true
			}
		}
		return 0, i, false
	case 'u':
		if i+3 < len(s) && s[i+2] == '{' {
			closeB := strings.IndexByte(s[i+3:], '}')
			if closeB > 0 {
				hexStr := strings.ReplaceAll(s[i+3:i+3+closeB], "_", "")
				v, err := strconv.ParseUint(hexStr, 16, 32)
				if err == nil {
					return rune(v), i + 3 + closeB + 1, true
				}
			}
		}
		return 0, i, false
	default:
		return 0, i, false
	}
}

var rustIntSuffixes = map[string]uint64{
	"i8":    0x7f,
	"u8":    0xff,
	"i16":   0x7fff,
	"u16":   0xffff,
	"i32":   0x7fffffff,
	"u32":   0xffffffff,
	"isize": 0x7fffffff,
	"usize": 0xffffffff,
	"i64":   0x7fffffffffffffff,
	"u64":   0xffffffffffffffff,
}

func encodeRustIntLiteral(raw, seed string, salt int, aggressive bool, mXor string) string {
	clean := strings.ReplaceAll(raw, "_", "")
	numPart, suf := splitRustIntSuffix(clean)
	if numPart == "" {
		return raw
	}
	val, err := parseRustUint64(numPart)
	if err != nil {
		return raw
	}
	h := sha256.Sum256([]byte(fmt.Sprintf("%s:rsint:%d:%s", seed, salt, raw)))
	r64 := binary.BigEndian.Uint64(h[:8])

	var maxMask uint64
	if suf != "" {
		m, ok := rustIntSuffixes[suf]
		if !ok || val > m {
			return raw
		}
		maxMask = m
	} else {
		// Unsuffixed integer: pick mask that fits in the smallest Rust signed integer type containing val
		// so type inference (`i8`, `u8`, `i16`, `i32`, `usize`, etc.) NEVER overflows!
		switch {
		case val <= 0x7f:
			maxMask = 0x7f
		case val <= 0x7fff:
			maxMask = 0x7fff
		case val <= 0x7fffffff:
			maxMask = 0x7fffffff
		default:
			return raw
		}
	}

	k1 := (r64 & maxMask)
	if k1 == 0 {
		k1 = 0x25 & maxMask
		if k1 == 0 {
			k1 = 1
		}
	}
	k2 := val ^ k1
	if aggressive && mXor != "" {
		return fmt.Sprintf("%s!(0x%x%s,0x%x%s)", mXor, k1, suf, k2, suf)
	}
	return fmt.Sprintf("((0x%x%s^0x%x%s))", k1, suf, k2, suf)
}

func splitRustIntSuffix(s string) (num, suf string) {
	for _, cand := range []string{"isize", "usize", "i128", "u128", "i64", "u64", "i32", "u32", "i16", "u16", "i8", "u8"} {
		if strings.HasSuffix(s, cand) {
			return strings.TrimSuffix(s, cand), cand
		}
	}
	return s, ""
}

func parseRustUint64(s string) (uint64, error) {
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		return strconv.ParseUint(s[2:], 16, 64)
	}
	if strings.HasPrefix(s, "0b") || strings.HasPrefix(s, "0B") {
		return strconv.ParseUint(s[2:], 2, 64)
	}
	if strings.HasPrefix(s, "0o") || strings.HasPrefix(s, "0O") {
		return strconv.ParseUint(s[2:], 8, 64)
	}
	return strconv.ParseUint(s, 10, 64)
}

func emitRustTokens(toks []token, includeLicense bool) string {
	var b strings.Builder
	if includeLicense {
		b.WriteString(license.HeaderForLanguage("rust"))
		b.WriteByte('\n')
	}
	var prev token
	hasPrev := false
	for _, tok := range toks {
		if hasPrev && needsRustSpace(prev, tok) {
			b.WriteByte(' ')
		}
		b.WriteString(tok.raw)
		prev = tok
		hasPrev = true
	}
	b.WriteByte('\n')
	return b.String()
}

func needsRustSpace(prev, cur token) bool {
	if isRustWordToken(prev) && isRustWordToken(cur) {
		return true
	}
	if prev.kind == tokLifetime && (isRustWordToken(cur) || cur.kind == tokLifetime) {
		return true
	}
	if prev.kind == tokIdent && (cur.kind == tokString || cur.kind == tokRawString || cur.kind == tokChar) {
		return true
	}
	if prev.kind == tokPunct && cur.kind == tokPunct {
		if strings.HasSuffix(prev.raw, ":") && strings.HasPrefix(cur.raw, ":") {
			return true
		}
		if strings.HasSuffix(prev.raw, "-") && strings.HasPrefix(cur.raw, ">") {
			return true
		}
		if strings.HasSuffix(prev.raw, "=") && (strings.HasPrefix(cur.raw, ">") || strings.HasPrefix(cur.raw, "=")) {
			return true
		}
		if strings.HasSuffix(prev.raw, ".") && strings.HasPrefix(cur.raw, ".") {
			return true
		}
		if strings.HasSuffix(prev.raw, "<") && (strings.HasPrefix(cur.raw, "<") || strings.HasPrefix(cur.raw, "=")) {
			return true
		}
		if strings.HasSuffix(prev.raw, ">") && (strings.HasPrefix(cur.raw, ">") || strings.HasPrefix(cur.raw, "=")) {
			return true
		}
		if strings.HasSuffix(prev.raw, "&") && strings.HasPrefix(cur.raw, "&") {
			return true
		}
		if strings.HasSuffix(prev.raw, "|") && strings.HasPrefix(cur.raw, "|") {
			return true
		}
		if strings.HasSuffix(prev.raw, "/") && (strings.HasPrefix(cur.raw, "*") || strings.HasPrefix(cur.raw, "/")) {
			return true
		}
		if strings.HasPrefix(cur.raw, "=") && (strings.HasSuffix(prev.raw, "!") || strings.HasSuffix(prev.raw, "+") ||
			strings.HasSuffix(prev.raw, "-") || strings.HasSuffix(prev.raw, "*") || strings.HasSuffix(prev.raw, "/") ||
			strings.HasSuffix(prev.raw, "%") || strings.HasSuffix(prev.raw, "&") || strings.HasSuffix(prev.raw, "|") ||
			strings.HasSuffix(prev.raw, "^")) {
			return true
		}
	}
	return false
}

func isRustWordToken(t token) bool {
	return t.kind == tokIdent || t.kind == tokInt || t.kind == tokFloat
}
