package cpp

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

// New returns the C++ Transformer implementation supporting C++98 through C++26.
func New() obf.Transformer {
	return &transformer{}
}

func (t *transformer) Language() obf.Language {
	return obf.LangCpp
}

func (t *transformer) Extensions() []string {
	return []string{".cpp", ".cc", ".cxx", ".hpp", ".hh", ".hxx"}
}

func (t *transformer) CollectExports(src []byte, relPath string, ctx *obf.SymbolContext) error {
	if ctx == nil {
		return fmt.Errorf("cpp: nil SymbolContext")
	}
	toks := lexCpp(src)
	collectCppExports(toks, relPath, ctx)
	return nil
}

func (t *transformer) Transform(src []byte, opts obf.TransformOptions, ctx *obf.SymbolContext) ([]byte, error) {
	if ctx == nil {
		ctx = obf.NewSymbolContext(opts.Seed)
	}
	ctx.EnsureInitialized()
	if opts.Seed != "" && ctx.Seed == "" {
		ctx.Seed = opts.Seed
	}

	stdNorm, err := obf.NormalizeStandard(obf.LangCpp, opts.Standard)
	if err != nil {
		return nil, err
	}
	cpp98Mode := isCpp98Std(stdNorm)

	toks := lexCpp(src)
	relPath := obf.NormalizeRelPath(opts.RelPath)
	isHdr := isHeaderFile(relPath)

	guards := make(map[string]bool)
	for k := range ctx.EnsureModuleExports(obf.LangCpp, nsCppGuards) {
		guards[k] = true
	}
	globalSyms := ctx.EnsureModuleExports(obf.LangCpp, nsCppSyms)
	globalMacros := ctx.EnsureModuleExports(obf.LangCpp, nsCppMacros)

	// Pre-scan file-local macros, static symbols, local variables, parameters, and template params
	fileLocalSyms := preScanCppFileLocals(toks, relPath, isHdr, guards, globalSyms, ctx)

	var emitted []token
	i := 0
	n := len(toks)
	inExternC := 0
	inAttr := false
	inSpecialCall := 0
	specialParens := 0
	braceDepth := 0

	// Track `std::` qualified chain so `std::vector`, `std::chrono::seconds` are never renamed.
	afterStdScope := false
	// Track `operator` keyword so operator overloads stay intact.
	afterOperator := false
	// Track `extern "C"` string so `"C"` is never octal-encoded.
	afterExtern := false

	resolveIdent := func(name string) string {
		if isCppReserved(name) || guards[name] {
			return name
		}
		if v, ok := globalSyms[name]; ok {
			return v
		}
		if v, ok := fileLocalSyms[name]; ok {
			return v
		}
		if v, ok := ctx.GlobalSymbols[obf.NamespaceKey(obf.LangCpp, name)]; ok {
			return v
		}
		return name
	}

	for i < n {
		tok := toks[i]

		// 1. Preprocessor directives
		if tok.kind == tokDirective {
			emitted = append(emitted, rewriteCppDirective(tok, opts, guards, globalSyms, fileLocalSyms, globalMacros, ctx))
			afterStdScope = false
			afterOperator = false
			afterExtern = false
			i++
			continue
		}

		// 2. Inside _Pragma(...) / asm(...)
		if inSpecialCall > 0 {
			if tok.kind == tokPunct {
				if tok.raw == "(" {
					specialParens++
				} else if tok.raw == ")" {
					specialParens--
					if specialParens <= 0 {
						inSpecialCall = 0
						specialParens = 0
					}
				}
			}
			emitted = append(emitted, tok)
			i++
			continue
		}

		// 3. Inside [[...]] C++ attribute
		if inAttr {
			emitted = append(emitted, tok)
			if tok.kind == tokPunct && tok.raw == "]" && i+1 < n && toks[i+1].kind == tokPunct && toks[i+1].raw == "]" {
				emitted = append(emitted, toks[i+1])
				inAttr = false
				i += 2
				continue
			}
			i++
			continue
		}
		if tok.kind == tokPunct && tok.raw == "[" && i+1 < n && toks[i+1].kind == tokPunct && toks[i+1].raw == "[" {
			inAttr = true
			emitted = append(emitted, tok, toks[i+1])
			i += 2
			continue
		}

		// 4. Inside extern "C" { ... }
		if inExternC > 0 {
			if tok.kind == tokPunct {
				if tok.raw == "{" {
					inExternC++
				} else if tok.raw == "}" {
					inExternC--
				}
			}
			emitted = append(emitted, tok)
			i++
			continue
		}

		// 5. Special calls _Pragma / asm
		if tok.kind == tokIdent && (tok.raw == "_Pragma" || tok.raw == "asm" || tok.raw == "__asm__" || tok.raw == "__asm") {
			emitted = append(emitted, tok)
			j := i + 1
			if j < n && toks[j].kind == tokIdent && (toks[j].raw == "volatile" || toks[j].raw == "__volatile__") {
				emitted = append(emitted, toks[j])
				j++
			}
			if j < n && toks[j].kind == tokPunct && toks[j].raw == "(" {
				inSpecialCall = 1
				specialParens = 0
			}
			i = j
			continue
		}

		// 6. `extern "C"` linkage specifier
		if afterExtern && tok.kind == tokString {
			emitted = append(emitted, tok)
			afterExtern = false
			if i+1 < n && toks[i+1].kind == tokPunct && toks[i+1].raw == "{" {
				emitted = append(emitted, toks[i+1])
				inExternC = 1
				i += 2
				continue
			}
			i++
			continue
		}
		afterExtern = false

		// 7. Punctuators
		if tok.kind == tokPunct {
			if tok.raw == "::" {
				emitted = append(emitted, tok)
				i++
				continue
			}
			if tok.raw == "{" {
				braceDepth++
				emitted = append(emitted, tok)
				// Inject opaque dead block inside function/method bodies
				if opts.OpaqueControlFlow && isCppFuncBodyBrace(toks, i) {
					emitted = append(emitted, makeCppOpaqueTokens(ctx, relPath, opts.Seed, i)...)
				}
				afterStdScope = false
				afterOperator = false
				i++
				continue
			}
			if tok.raw == "}" {
				if braceDepth > 0 {
					braceDepth--
				}
				emitted = append(emitted, tok)
				afterStdScope = false
				afterOperator = false
				i++
				continue
			}
			emitted = append(emitted, tok)
			afterStdScope = false
			if tok.raw != "(" && tok.raw != "[" {
				afterOperator = false
			}
			i++
			continue
		}

		// 8. String literals & raw string literals
		if tok.kind == tokString {
			if opts.EncodeLiterals && !hasUserLiteralSuffix(tok.raw, '"') {
				emitted = append(emitted, token{kind: tokString, raw: encodeCppStringLiteral(tok.raw)})
			} else {
				emitted = append(emitted, tok)
			}
			afterStdScope = false
			afterOperator = false
			i++
			continue
		}
		if tok.kind == tokRawString {
			if opts.EncodeLiterals && !hasUserLiteralSuffix(tok.raw, '"') {
				if enc, ok := encodeCppRawString(tok.raw); ok {
					emitted = append(emitted, token{kind: tokString, raw: enc})
					afterStdScope = false
					afterOperator = false
					i++
					continue
				}
			}
			emitted = append(emitted, tok)
			afterStdScope = false
			afterOperator = false
			i++
			continue
		}

		// 9. Integer literals
		if tok.kind == tokInt {
			if opts.EncodeLiterals && !isBitfieldWidth(toks, i) && !isTemplateIntArg(toks, i) {
				emitted = append(emitted, token{kind: tokInt, raw: encodeCppIntLiteral(tok.raw, opts.Seed, i, cpp98Mode)})
			} else {
				emitted = append(emitted, tok)
			}
			afterStdScope = false
			afterOperator = false
			i++
			continue
		}

		// 10. Char / Float
		if tok.kind == tokChar || tok.kind == tokFloat {
			emitted = append(emitted, tok)
			afterStdScope = false
			afterOperator = false
			i++
			continue
		}

		// 11. Identifiers
		if tok.kind == tokIdent {
			if tok.raw == "extern" {
				afterExtern = true
				emitted = append(emitted, tok)
				afterStdScope = false
				afterOperator = false
				i++
				continue
			}
			if tok.raw == "operator" {
				afterOperator = true
				emitted = append(emitted, tok)
				afterStdScope = false
				i++
				continue
			}
			if tok.raw == "std" && i+1 < n && toks[i+1].kind == tokPunct && toks[i+1].raw == "::" {
				afterStdScope = true
				emitted = append(emitted, tok)
				afterOperator = false
				i++
				continue
			}
			if afterStdScope {
				// Keep `std::foo::bar` untouched
				emitted = append(emitted, tok)
				if !(i+1 < n && toks[i+1].kind == tokPunct && toks[i+1].raw == "::") {
					afterStdScope = false
				}
				afterOperator = false
				i++
				continue
			}
			if afterOperator {
				emitted = append(emitted, tok)
				afterOperator = false
				i++
				continue
			}
			// Member access `.x` or `->x`: only rename if `x` is a known project symbol (never stdlib members!)
			if i > 0 && toks[i-1].kind == tokPunct && (toks[i-1].raw == "." || toks[i-1].raw == "->") {
				if v, ok := globalSyms[tok.raw]; ok && !isCppReserved(tok.raw) {
					emitted = append(emitted, token{kind: tokIdent, raw: v})
				} else {
					emitted = append(emitted, tok)
				}
				i++
				continue
			}
			// Ordinary identifier
			emitted = append(emitted, token{kind: tokIdent, raw: resolveIdent(tok.raw)})
			i++
			continue
		}

		emitted = append(emitted, tok)
		i++
	}

	if opts.Aggressive {
		emitted = applyAggressiveCppMacros(emitted, isHdr, stdNorm, relPath, opts.Seed, ctx, guards)
	}
	out := emitCppTokens(emitted, opts.IncludeLicense)
	return []byte(out), nil
}

// preScanCppFileLocals identifies file-local symbols in a single C++ translation unit
// (local variables, function parameters, template parameters, static helpers, file-local macros,
// goto labels, catch variables, range-for variables) that are not already in globalSyms.
func preScanCppFileLocals(
	toks []token,
	relPath string,
	isHdr bool,
	guards map[string]bool,
	globalSyms map[string]string,
	ctx *obf.SymbolContext,
) map[string]string {
	locals := make(map[string]string)

	regLocal := func(name string) {
		if isCppReserved(name) || guards[name] {
			return
		}
		if _, exists := globalSyms[name]; exists {
			return
		}
		if _, exists := locals[name]; !exists {
			locals[name] = obf.NextIdent(ctx, "cpp:local:"+relPath, name, false)
		}
	}

	// File-local macros in .cpp
	if !isHdr {
		for _, tok := range toks {
			if tok.kind == tokDirective && tok.ppKind == "define" && len(tok.ppParts) >= 2 && tok.ppParts[1].kind == tokIdent {
				regLocal(tok.ppParts[1].raw)
			}
		}
	}

	n := len(toks)
	// Scan tokens for:
	// - template <typename T, class U, int N>
	// - static free functions/globals
	// - function parameters, catch parameters, range-for vars, local variable declarations, labels
	for i := 0; i < n; i++ {
		t := toks[i]
		if t.kind == tokDirective {
			continue
		}
		// Template parameters: `template <typename T, class U = int>`
		if t.kind == tokIdent && t.raw == "template" && i+1 < n && toks[i+1].kind == tokPunct && toks[i+1].raw == "<" {
			end := skipAngleBalanced(toks, i+1)
			for k := i + 2; k < end-1; k++ {
				if toks[k].kind == tokIdent && (toks[k].raw == "typename" || toks[k].raw == "class") {
					j := k + 1
					if j < end-1 && toks[j].kind == tokPunct && toks[j].raw == "..." {
						j++
					}
					if j < end-1 && toks[j].kind == tokIdent {
						regLocal(toks[j].raw)
					}
				}
			}
			continue
		}
		// `goto lbl`
		if t.kind == tokIdent && t.raw == "goto" && i+1 < n && toks[i+1].kind == tokIdent {
			regLocal(toks[i+1].raw)
			continue
		}
		// `catch (const std::exception& e)`
		if t.kind == tokIdent && t.raw == "catch" && i+1 < n && toks[i+1].kind == tokPunct && toks[i+1].raw == "(" {
			closeP := skipBalanced(toks, i+1, "(", ")")
			if closeP-2 > i+1 && toks[closeP-2].kind == tokIdent {
				regLocal(toks[closeP-2].raw)
			}
			continue
		}
		// Static free function or variable: `static RetType name(...)`
		if t.kind == tokIdent && t.raw == "static" {
			// Scan ahead to find declarator name before `(` or `=` or `;`
			end := skipToSemiOrBrace(toks, i, n)
			header := toks[i:end]
			if pIdx := findMainFuncParen(header); pIdx > 0 && header[pIdx-1].kind == tokIdent {
				regLocal(header[pIdx-1].raw)
			} else {
				for _, nm := range extractCppVarDeclNames(header) {
					regLocal(nm)
				}
			}
			continue
		}
		// Function parameter lists `(Type p1, const Type& p2 = 0)` right before `{` or `const {` or `: member(...) {` or `-> Ret {` or `noexcept {`
		if t.kind == tokPunct && t.raw == "(" && isFuncParamList(toks, i) {
			closeP := skipBalanced(toks, i, "(", ")")
			extractCppParamIdents(toks[i+1:closeP-1], regLocal)
			continue
		}
		// `for (Type x : container)` or `for (int i = 0; ...)`
		if t.kind == tokIdent && t.raw == "for" && i+1 < n && toks[i+1].kind == tokPunct && toks[i+1].raw == "(" {
			closeP := skipBalanced(toks, i+1, "(", ")")
			inner := toks[i+2 : closeP-1]
			// Find first `;` or `:` at depth 0
			cut := len(inner)
			for k, it := range inner {
				if it.kind == tokPunct && (it.raw == ";" || it.raw == ":") {
					cut = k
					break
				}
			}
			for _, nm := range extractCppVarDeclNames(inner[:cut]) {
				regLocal(nm)
			}
			continue
		}
		// Structured bindings `auto [a, b] = ...;` (C++17)
		if t.kind == tokIdent && t.raw == "auto" {
			j := i + 1
			for j < n && toks[j].kind == tokPunct && (toks[j].raw == "&" || toks[j].raw == "&&" || toks[j].raw == "*") {
				j++
			}
			if j < n && toks[j].kind == tokPunct && toks[j].raw == "[" {
				closeB := skipBalanced(toks, j, "[", "]")
				for k := j + 1; k < closeB-1; k++ {
					if toks[k].kind == tokIdent {
						regLocal(toks[k].raw)
					}
				}
			}
		}
		// Local variable declarations after `{`, `;`, or `}` inside function bodies
		if t.kind == tokPunct && (t.raw == "{" || t.raw == ";" || t.raw == "}") && i+1 < n {
			nextIdx := i + 1
			if looksLikeLocalCppVarDecl(toks, nextIdx, globalSyms) {
				stmtEnd := findCppStmtEnd(toks, nextIdx)
				for _, nm := range extractCppVarDeclNames(toks[nextIdx:stmtEnd]) {
					regLocal(nm)
				}
			}
		}
	}
	return locals
}

func isFuncParamList(toks []token, openParen int) bool {
	if openParen == 0 {
		return false
	}
	// Preceded by identifier (function/method name) or `]` (lambda `[...](...)`) or `operator...`
	prev := toks[openParen-1]
	isLambda := prev.kind == tokPunct && prev.raw == "]"
	isName := prev.kind == tokIdent && !cppStmtKeywords[prev.raw] && prev.raw != "catch" && prev.raw != "for" && prev.raw != "if" && prev.raw != "while" && prev.raw != "switch"
	if !isLambda && !isName {
		return false
	}
	closeP := skipBalanced(toks, openParen, "(", ")")
	if closeP >= len(toks) {
		return false
	}
	// Look ahead past `const`, `noexcept`, `override`, `final`, `-> RetType`, `: init(...)` for `{`
	j := closeP
	for j < len(toks) {
		t := toks[j]
		if t.kind == tokPunct && t.raw == "{" {
			return true
		}
		if t.kind == tokPunct && (t.raw == ";" || t.raw == "," || t.raw == ")" || t.raw == "=") {
			return false
		}
		if t.kind == tokPunct && t.raw == ":" {
			// Constructor initializer list before `{`
			for j < len(toks) && !(toks[j].kind == tokPunct && (toks[j].raw == "{" || toks[j].raw == ";")) {
				if toks[j].kind == tokPunct && toks[j].raw == "(" {
					j = skipBalanced(toks, j, "(", ")")
					continue
				}
				j++
			}
			return j < len(toks) && toks[j].kind == tokPunct && toks[j].raw == "{"
		}
		if t.kind == tokPunct && t.raw == "->" {
			j++
			continue
		}
		if t.kind == tokIdent && (t.raw == "const" || t.raw == "volatile" || t.raw == "noexcept" || t.raw == "override" || t.raw == "final" || t.raw == "mutable") {
			j++
			continue
		}
		if isLambda && t.kind == tokPunct && t.raw == "(" {
			j = skipBalanced(toks, j, "(", ")")
			continue
		}
		// Return type tokens after `->`
		if t.kind == tokIdent || (t.kind == tokPunct && (t.raw == "::" || t.raw == "*" || t.raw == "&" || t.raw == "&&" || t.raw == "<" || t.raw == ">")) {
			j++
			continue
		}
		return false
	}
	return false
}

func extractCppParamIdents(params []token, reg func(string)) {
	// Split by ',' at depth 0
	i := 0
	for i < len(params) {
		paren, brace, bracket, angle := 0, 0, 0, 0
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
						goto gotParam
					}
				}
			}
			end++
		}
	gotParam:
		seg := params[i:end]
		// Trim default argument `= ...`
		for k, st := range seg {
			if st.kind == tokPunct && st.raw == "=" {
				seg = seg[:k]
				break
			}
		}
		// Trim array suffix `[...]`
		for len(seg) > 0 && seg[len(seg)-1].kind == tokPunct && seg[len(seg)-1].raw == "]" {
			depth := 0
			for k := len(seg) - 1; k >= 0; k-- {
				if seg[k].kind == tokPunct {
					if seg[k].raw == "]" {
						depth++
					} else if seg[k].raw == "[" {
						depth--
						if depth == 0 {
							seg = seg[:k]
							break
						}
					}
				}
			}
		}
		// Last identifier in a multi-token parameter (e.g. `const std::string& name`) is the parameter name
		if len(seg) >= 2 && seg[len(seg)-1].kind == tokIdent {
			name := seg[len(seg)-1].raw
			prev := seg[len(seg)-2]
			if !(prev.kind == tokPunct && prev.raw == "::") {
				reg(name)
			}
		}
		i = end + 1
	}
}

func looksLikeLocalCppVarDecl(toks []token, idx int, globalSyms map[string]string) bool {
	if idx >= len(toks) || toks[idx].kind != tokIdent {
		return false
	}
	w := toks[idx].raw
	if cppStmtKeywords[w] || w == "namespace" || w == "class" || w == "struct" || w == "enum" || w == "using" || w == "template" || w == "public" || w == "private" || w == "protected" {
		return false
	}
	if cppTypeKeywords[w] || cppDeclQualifiers[w] {
		return true
	}
	// Known std::Type or user Type followed by pointer/ref/ident
	if w == "std" && idx+2 < len(toks) && toks[idx+1].kind == tokPunct && toks[idx+1].raw == "::" {
		afterType := skipCppTypePrefix(toks, idx)
		for afterType < len(toks) && toks[afterType].kind == tokPunct && (toks[afterType].raw == "*" || toks[afterType].raw == "&" || toks[afterType].raw == "&&") {
			afterType++
		}
		return afterType < len(toks) && toks[afterType].kind == tokIdent && !cppStmtKeywords[toks[afterType].raw]
	}
	if _, isUserType := globalSyms[w]; isUserType {
		afterType := skipCppTypePrefix(toks, idx)
		for afterType < len(toks) && toks[afterType].kind == tokPunct && (toks[afterType].raw == "*" || toks[afterType].raw == "&" || toks[afterType].raw == "&&") {
			afterType++
		}
		return afterType < len(toks) && toks[afterType].kind == tokIdent && !cppStmtKeywords[toks[afterType].raw]
	}
	return false
}

func findCppStmtEnd(toks []token, start int) int {
	paren, brace, bracket := 0, 0, 0
	for i := start; i < len(toks); i++ {
		if toks[i].kind == tokPunct {
			switch toks[i].raw {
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
				} else {
					return i
				}
			case "[":
				bracket++
			case "]":
				if bracket > 0 {
					bracket--
				}
			case ";":
				if paren == 0 && brace == 0 && bracket == 0 {
					return i
				}
			}
		}
	}
	return len(toks)
}

func isCppFuncBodyBrace(toks []token, braceIdx int) bool {
	if braceIdx == 0 {
		return false
	}
	// Walk backward skipping const/noexcept/override/final/mutable and constructor initializer list `: m(v), ...`
	j := braceIdx - 1
	for j >= 0 && toks[j].kind == tokDirective {
		j--
	}
	if j < 0 {
		return false
	}
	// Skip simple trailing qualifiers `const`, `noexcept`, `override`, `final`, `mutable`
	for j >= 0 && toks[j].kind == tokIdent &&
		(toks[j].raw == "const" || toks[j].raw == "volatile" || toks[j].raw == "noexcept" || toks[j].raw == "override" || toks[j].raw == "final" || toks[j].raw == "mutable") {
		j--
	}
	if j >= 0 && toks[j].kind == tokPunct && toks[j].raw == ")" {
		// Find matching '('
		depth := 0
		for j >= 0 {
			if toks[j].kind == tokPunct {
				if toks[j].raw == ")" {
					depth++
				} else if toks[j].raw == "(" {
					depth--
					if depth == 0 {
						k := j - 1
						if k >= 0 && toks[k].kind == tokIdent {
							w := toks[k].raw
							if w == "if" || w == "for" || w == "while" || w == "catch" {
								return true
							}
							if w == "switch" {
								return false
							}
							// Function/method definition (not `else if`, not `switch`)
							// Make sure it's not a constructor initializer `: member(x) {`
							if k > 0 && toks[k-1].kind == tokPunct && (toks[k-1].raw == ":" || toks[k-1].raw == ",") {
								return true // Still a constructor body!
							}
							return true
						}
						// Lambda `[...](...) {`
						if k >= 0 && toks[k].kind == tokPunct && toks[k].raw == "]" {
							return true
						}
						return false
					}
				}
			}
			j--
		}
	}
	return false
}

func isBitfieldWidth(toks []token, idx int) bool {
	return idx > 0 && toks[idx-1].kind == tokPunct && toks[idx-1].raw == ":"
}

func isTemplateIntArg(toks []token, idx int) bool {
	// Conservative: avoid XOR-wrapping inside `std::array<int, 5>` if immediately preceded by `<` or `,` and followed by `>`
	if idx > 0 && idx+1 < len(toks) && toks[idx+1].kind == tokPunct && (toks[idx+1].raw == ">" || toks[idx+1].raw == ">>") {
		return true
	}
	return false
}

func hasUserLiteralSuffix(raw string, quote byte) bool {
	lastQ := strings.LastIndexByte(raw, quote)
	return lastQ >= 0 && lastQ+1 < len(raw)
}

func encodeCppRawString(raw string) (string, bool) {
	qIdx := strings.IndexByte(raw, '"')
	if qIdx < 1 || raw[qIdx-1] != 'R' {
		return "", false
	}
	prefix := raw[:qIdx-1]
	openP := strings.IndexByte(raw[qIdx+1:], '(')
	if openP < 0 {
		return "", false
	}
	delim := raw[qIdx+1 : qIdx+1+openP]
	contentStart := qIdx + 1 + openP + 1
	endMarker := ")" + delim + "\""
	if !strings.HasSuffix(raw, endMarker) {
		return "", false
	}
	content := raw[contentStart : len(raw)-len(endMarker)]
	isWide := prefix == "L" || prefix == "u" || prefix == "U"
	if isWide {
		for i := 0; i < len(content); i++ {
			if content[i] >= 0x80 {
				return "", false
			}
		}
	}
	var b strings.Builder
	b.Grow(len(prefix) + 2 + len(content)*4)
	b.WriteString(prefix)
	b.WriteByte('"')
	for i := 0; i < len(content); i++ {
		fmt.Fprintf(&b, "\\%03o", content[i])
	}
	b.WriteByte('"')
	return b.String(), true
}

func encodeCppStringLiteral(raw string) string {
	quoteIdx := strings.IndexByte(raw, '"')
	if quoteIdx < 0 || quoteIdx >= len(raw)-1 {
		return raw
	}
	prefix := raw[:quoteIdx]
	isWide := prefix == "L" || prefix == "u" || prefix == "U"
	inner := raw[quoteIdx+1:]
	if !strings.HasSuffix(inner, "\"") {
		return raw
	}
	inner = inner[:len(inner)-1]

	decoded, ok := decodeCppStringBytes(inner)
	if !ok {
		return raw
	}
	if isWide {
		for _, ch := range decoded {
			if ch >= 0x80 {
				return raw
			}
		}
	}
	var b strings.Builder
	b.Grow(len(prefix) + 2 + len(decoded)*4)
	b.WriteString(prefix)
	b.WriteByte('"')
	for _, ch := range decoded {
		fmt.Fprintf(&b, "\\%03o", ch)
	}
	b.WriteByte('"')
	return b.String()
}

func decodeCppStringBytes(inner string) ([]byte, bool) {
	var out []byte
	i := 0
	n := len(inner)
	for i < n {
		c := inner[i]
		if c != '\\' {
			out = append(out, c)
			i++
			continue
		}
		if i+1 >= n {
			return nil, false
		}
		esc := inner[i+1]
		switch esc {
		case '\n':
			i += 2
		case '\r':
			if i+2 < n && inner[i+2] == '\n' {
				i += 3
			} else {
				i += 2
			}
		case '\\':
			out = append(out, '\\')
			i += 2
		case '"':
			out = append(out, '"')
			i += 2
		case '\'':
			out = append(out, '\'')
			i += 2
		case '?':
			out = append(out, '?')
			i += 2
		case 'a':
			out = append(out, '\a')
			i += 2
		case 'b':
			out = append(out, '\b')
			i += 2
		case 'f':
			out = append(out, '\f')
			i += 2
		case 'n':
			out = append(out, '\n')
			i += 2
		case 'r':
			out = append(out, '\r')
			i += 2
		case 't':
			out = append(out, '\t')
			i += 2
		case 'v':
			out = append(out, '\v')
			i += 2
		case 'x':
			j := i + 2
			var val uint64
			digits := 0
			for j < n && isHexDigit(inner[j]) {
				val = val*16 + hexVal(inner[j])
				j++
				digits++
				if val > 0xff {
					return nil, false
				}
			}
			if digits == 0 {
				return nil, false
			}
			out = append(out, byte(val))
			i = j
		case 'u', 'U':
			return nil, false
		default:
			if esc >= '0' && esc <= '7' {
				j := i + 1
				var val uint64
				count := 0
				for j < n && count < 3 && inner[j] >= '0' && inner[j] <= '7' {
					val = val*8 + uint64(inner[j]-'0')
					j++
					count++
				}
				if val > 0xff {
					return nil, false
				}
				out = append(out, byte(val))
				i = j
			} else {
				return nil, false
			}
		}
	}
	return out, true
}

func isHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func hexVal(c byte) uint64 {
	switch {
	case c >= '0' && c <= '9':
		return uint64(c - '0')
	case c >= 'a' && c <= 'f':
		return uint64(c-'a') + 10
	default:
		return uint64(c-'A') + 10
	}
}

func encodeCppIntLiteral(raw, seed string, salt int, cpp98Mode bool) string {
	clean := strings.ReplaceAll(raw, "'", "")
	numPart, suffix := splitCppIntSuffix(clean)
	if numPart == "" {
		return raw
	}
	normSuf := normalizeCppSuffix(suffix)
	if suffix != "" && normSuf == "" {
		// User-defined literal suffix like 10ms -> keep untouched!
		return raw
	}
	if cpp98Mode && (normSuf == "LL" || normSuf == "ULL") {
		return raw
	}
	val, err := parseCppUint64(numPart)
	if err != nil {
		return raw
	}

	h := sha256.Sum256([]byte(fmt.Sprintf("%s:cppint:%d:%s", seed, salt, raw)))
	r64 := binary.BigEndian.Uint64(h[:8])

	var k1, k2 uint64
	switch normSuf {
	case "":
		if val > 0x7fffffff {
			return raw
		}
		k1 = (r64 & 0x7fffffff) | 0x01020304
		k2 = val ^ k1
	case "U":
		if val <= 0xffffffff {
			k1 = (r64 & 0xffffffff) | 0x10203040
			k2 = val ^ k1
		} else {
			return raw
		}
	case "L", "LL":
		if val <= 0x7fffffff {
			k1 = (r64 & 0x7fffffff) | 0x01020304
			k2 = val ^ k1
		} else if val <= 0x7fffffffffffffff {
			k1 = (r64 & 0x7fffffffffffffff) | 0x0102030405060708
			k2 = val ^ k1
		} else {
			return raw
		}
	case "UL", "ULL":
		if val <= 0xffffffff {
			k1 = (r64 & 0xffffffff) | 0x10203040
			k2 = val ^ k1
		} else {
			k1 = r64 | 0x1020304050607080
			k2 = val ^ k1
		}
	default:
		return raw
	}
	return fmt.Sprintf("((0x%x%s^0x%x%s))", k1, normSuf, k2, normSuf)
}

func splitCppIntSuffix(s string) (num, suf string) {
	i := len(s)
	for i > 0 {
		c := s[i-1]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' {
			if (c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') && (strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X")) {
				break
			}
			i--
			continue
		}
		break
	}
	return s[:i], s[i:]
}

func normalizeCppSuffix(suf string) string {
	switch strings.ToUpper(suf) {
	case "":
		return ""
	case "U":
		return "U"
	case "L":
		return "L"
	case "LL":
		return "LL"
	case "UL", "LU":
		return "UL"
	case "ULL", "LLU":
		return "ULL"
	default:
		return ""
	}
}

func parseCppUint64(s string) (uint64, error) {
	if strings.HasPrefix(s, "0b") || strings.HasPrefix(s, "0B") {
		return strconv.ParseUint(s[2:], 2, 64)
	}
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		return strconv.ParseUint(s[2:], 16, 64)
	}
	if len(s) > 1 && s[0] == '0' {
		return strconv.ParseUint(s[1:], 8, 64)
	}
	return strconv.ParseUint(s, 10, 64)
}

func makeCppOpaqueTokens(ctx *obf.SymbolContext, relPath, seed string, salt int) []token {
	h := sha256.Sum256([]byte(fmt.Sprintf("%s:cppopq:%s:%d", seed, relPath, salt)))
	k1 := (binary.BigEndian.Uint32(h[0:4]) & 0x7fffffff) | 0x01010101
	k2 := k1 ^ 0x00000019
	k3 := (binary.BigEndian.Uint32(h[4:8]) & 0x7fffffff) | 0x02020202
	k4 := k3 ^ 0x0000002b
	decoy := obf.FreshDecoyIdent(ctx, "cpp:decoy:"+relPath, fmt.Sprintf("d%d", salt))
	code := fmt.Sprintf("if(((0x%x^0x%x)==0)){volatile unsigned long %s=((0x%x^0x%x));(void)%s;}", k1, k2, decoy, k3, k4, decoy)
	return lexCpp([]byte(code))
}

func rewriteCppDirective(
	tok token,
	opts obf.TransformOptions,
	guards map[string]bool,
	globalSyms, fileLocalSyms, globalMacros map[string]string,
	ctx *obf.SymbolContext,
) token {
	ppKind := tok.ppKind
	parts := tok.ppParts
	switch ppKind {
	case "", "include", "include_next", "error", "warning", "line", "pragma":
		return tok
	}
	if len(parts) < 2 {
		return tok
	}

	resolveM := func(name string) string {
		if isCppReserved(name) || guards[name] {
			return name
		}
		if v, ok := globalMacros[name]; ok {
			return v
		}
		if v, ok := fileLocalSyms[name]; ok {
			return v
		}
		if v, ok := globalSyms[name]; ok {
			return v
		}
		if v, ok := ctx.GlobalSymbols[obf.NamespaceKey(obf.LangCpp, name)]; ok {
			return v
		}
		return name
	}

	switch ppKind {
	case "ifdef", "ifndef", "undef":
		if parts[1].kind == tokIdent {
			newName := resolveM(parts[1].raw)
			if newName == parts[1].raw {
				return tok
			}
			return token{kind: tokDirective, raw: "#" + ppKind + " " + newName, ppKind: ppKind}
		}
		return tok
	case "if", "elif":
		var b strings.Builder
		b.WriteByte('#')
		b.WriteString(ppKind)
		for idx := 1; idx < len(parts); idx++ {
			b.WriteByte(' ')
			p := parts[idx]
			if p.kind == tokIdent && p.raw != "defined" {
				b.WriteString(resolveM(p.raw))
			} else {
				b.WriteString(p.raw)
			}
		}
		return token{kind: tokDirective, raw: b.String(), ppKind: ppKind}
	case "define":
		if parts[1].kind != tokIdent || guards[parts[1].raw] {
			return tok
		}
		macroName := parts[1].raw
		obfMacro := resolveM(macroName)
		isFuncLike := false
		macroParams := make(map[string]bool)
		bodyStart := 2
		if len(parts) > 2 && parts[2].kind == tokPunct && parts[2].raw == "(" {
			idx := strings.Index(tok.raw, macroName)
			if idx >= 0 && idx+len(macroName) < len(tok.raw) && tok.raw[idx+len(macroName)] == '(' {
				isFuncLike = true
				closeP := skipBalanced(parts, 2, "(", ")")
				for k := 3; k < closeP-1; k++ {
					if parts[k].kind == tokIdent {
						macroParams[parts[k].raw] = true
					}
				}
				bodyStart = closeP
			}
		}
		hasPaste := false
		for k := bodyStart; k < len(parts); k++ {
			if parts[k].kind == tokPunct && parts[k].raw == "##" {
				hasPaste = true
				break
			}
		}
		var b strings.Builder
		b.WriteString("#define ")
		b.WriteString(obfMacro)
		if isFuncLike {
			for k := 2; k < bodyStart; k++ {
				if k > 2 && needsSpace(parts[k-1], parts[k]) {
					b.WriteByte(' ')
				}
				b.WriteString(parts[k].raw)
			}
		}
		for k := bodyStart; k < len(parts); k++ {
			p := parts[k]
			if k == bodyStart || needsSpace(parts[k-1], p) {
				b.WriteByte(' ')
			}
			adj := (k > bodyStart && parts[k-1].kind == tokPunct && (parts[k-1].raw == "#" || parts[k-1].raw == "##")) ||
				(k+1 < len(parts) && parts[k+1].kind == tokPunct && parts[k+1].raw == "##")
			if adj || hasPaste {
				b.WriteString(p.raw)
				continue
			}
			if p.kind == tokString && opts.EncodeLiterals {
				b.WriteString(encodeCppStringLiteral(p.raw))
				continue
			}
			if p.kind == tokIdent && !macroParams[p.raw] {
				b.WriteString(resolveM(p.raw))
				continue
			}
			b.WriteString(p.raw)
		}
		return token{kind: tokDirective, raw: b.String(), ppKind: ppKind}
	}
	return tok
}

func emitCppTokens(toks []token, includeLicense bool) string {
	var b strings.Builder
	if includeLicense {
		b.WriteString(license.HeaderForLanguage("cpp"))
		b.WriteByte('\n')
	}
	atLineStart := true
	var prev token
	hasPrev := false

	for _, tok := range toks {
		if tok.kind == tokDirective {
			if !atLineStart {
				b.WriteByte('\n')
			}
			b.WriteString(tok.raw)
			b.WriteByte('\n')
			atLineStart = true
			hasPrev = false
			continue
		}
		if hasPrev && needsSpace(prev, tok) {
			b.WriteByte(' ')
		}
		b.WriteString(tok.raw)
		atLineStart = false
		prev = tok
		hasPrev = true
	}
	if !atLineStart {
		b.WriteByte('\n')
	}
	return b.String()
}

func needsSpace(prev, cur token) bool {
	if isWordToken(prev) && isWordToken(cur) {
		return true
	}
	if prev.kind == tokIdent && (cur.kind == tokString || cur.kind == tokRawString || cur.kind == tokChar) {
		return true
	}
	// In C++11+, `"str"ident` or `'c'ident` is parsed as a user-defined literal! Always separate.
	if (prev.kind == tokString || prev.kind == tokRawString || prev.kind == tokChar) && isWordToken(cur) {
		return true
	}
	if (prev.kind == tokInt || prev.kind == tokFloat) && cur.kind == tokPunct && cur.raw == "." {
		return true
	}
	if prev.kind == tokPunct && prev.raw == "." && (cur.kind == tokInt || cur.kind == tokFloat || cur.raw == "." || cur.raw == "...") {
		return true
	}
	if prev.kind == tokPunct && cur.kind == tokPunct {
		// Prevent `> >` from merging into `>>` (essential for C++98 nested templates!)
		if strings.HasSuffix(prev.raw, ">") && (strings.HasPrefix(cur.raw, ">") || strings.HasPrefix(cur.raw, "=")) {
			return true
		}
		if strings.HasSuffix(prev.raw, "<") && (strings.HasPrefix(cur.raw, "<") || strings.HasPrefix(cur.raw, "=") || strings.HasPrefix(cur.raw, ":")) {
			return true
		}
		if strings.HasSuffix(prev.raw, ":") && strings.HasPrefix(cur.raw, ":") {
			return true
		}
		if strings.HasSuffix(prev.raw, "+") && strings.HasPrefix(cur.raw, "+") {
			return true
		}
		if strings.HasSuffix(prev.raw, "-") && (strings.HasPrefix(cur.raw, "-") || strings.HasPrefix(cur.raw, ">")) {
			return true
		}
		if strings.HasSuffix(prev.raw, "/") && (strings.HasPrefix(cur.raw, "*") || strings.HasPrefix(cur.raw, "/")) {
			return true
		}
		if strings.HasSuffix(prev.raw, "*") && strings.HasPrefix(cur.raw, "/") {
			return true
		}
		if strings.HasSuffix(prev.raw, "&") && strings.HasPrefix(cur.raw, "&") {
			return true
		}
		if strings.HasSuffix(prev.raw, "|") && strings.HasPrefix(cur.raw, "|") {
			return true
		}
		if strings.HasPrefix(cur.raw, "=") && (strings.HasSuffix(prev.raw, "=") || strings.HasSuffix(prev.raw, "!") ||
			strings.HasSuffix(prev.raw, "+") || strings.HasSuffix(prev.raw, "-") ||
			strings.HasSuffix(prev.raw, "*") || strings.HasSuffix(prev.raw, "/") ||
			strings.HasSuffix(prev.raw, "%") || strings.HasSuffix(prev.raw, "&") ||
			strings.HasSuffix(prev.raw, "^") || strings.HasSuffix(prev.raw, "|")) {
			return true
		}
	}
	return false
}

func isWordToken(t token) bool {
	return t.kind == tokIdent || t.kind == tokInt || t.kind == tokFloat
}
