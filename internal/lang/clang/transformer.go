package clang

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"fuckstyle/internal/license"
	"fuckstyle/internal/obf"
)

type transformer struct{}

// New returns the C11 Transformer implementation.
func New() obf.Transformer {
	return &transformer{}
}

func (t *transformer) Language() obf.Language {
	return obf.LangC
}

func (t *transformer) Extensions() []string {
	return []string{".c", ".h"}
}

func (t *transformer) CollectExports(src []byte, relPath string, ctx *obf.SymbolContext) error {
	if ctx == nil {
		return fmt.Errorf("clang: nil SymbolContext")
	}
	toks := lexC(src)
	collectCExports(toks, relPath, ctx)
	return nil
}

type cScope struct {
	vars       map[string]string
	tags       map[string]string
	typedefs   map[string]bool
	stdlibVars map[string]bool
}

func newCScope() cScope {
	return cScope{
		vars:       make(map[string]string),
		tags:       make(map[string]string),
		typedefs:   make(map[string]bool),
		stdlibVars: make(map[string]bool),
	}
}

type braceKind int

const (
	braceTop braceKind = iota
	braceFunc
	braceBlock
	braceSwitch
	braceStruct
	braceEnum
	braceInit
)

type braceFrame struct {
	kind       braceKind
	stdlibInit bool
}

func (t *transformer) Transform(src []byte, opts obf.TransformOptions, ctx *obf.SymbolContext) ([]byte, error) {
	if ctx == nil {
		ctx = obf.NewSymbolContext(opts.Seed)
	}
	ctx.EnsureInitialized()
	if opts.Seed != "" && ctx.Seed == "" {
		ctx.Seed = opts.Seed
	}

	toks := lexC(src)
	relPath := obf.NormalizeRelPath(opts.RelPath)
	isHdr := isHeaderFile(relPath)
	stdNorm, err := obf.NormalizeStandard(obf.LangC, opts.Standard)
	if err != nil {
		return nil, err
	}
	c89Mode := isC89Std(stdNorm)

	guards := getCGuards(ctx)
	globalTags := getCMap(ctx, nsCTags)
	globalFields := getCMap(ctx, nsCFields)
	globalTypedefs := getCTypedefs(ctx)
	globalMacros := getCMap(ctx, nsCMacros)

	// Pre-scan file-local static declarations, .c file macros, and file typedefs.
	fileStatics := make(map[string]string)
	fileMacros := make(map[string]string)
	allTypedefs := make(map[string]bool)
	for td := range globalTypedefs {
		allTypedefs[td] = true
	}
	preScanFileLocals(toks, relPath, isHdr, guards, ctx, fileStatics, fileMacros, allTypedefs)

	// Pre-collect function definitions' parameter/label info by token index of '{'.
	funcHeaderMap := collectFuncHeaders(toks, allTypedefs)

	var emitted []token
	scopes := []cScope{newCScope()}
	for td := range allTypedefs {
		scopes[0].typedefs[td] = true
	}

	braceStack := []braceFrame{{kind: braceTop}}
	var funcLabels map[string]string

	// Context flags for special calls & struct member / bitfield positions
	skipSpecialCallDepth := 0 // >0 when inside _Pragma(...) or asm(...)
	specialCallParenDepth := 0
	ternaryDepth := 0
	inBitfield := false

	// Statement-start tracking for declarations and labels
	stmtStart := true
	i := 0
	n := len(toks)

	// Track whether current declaration has stdlib struct type
	pendingStdlibDecl := false
	fieldDeclIdents := make(map[int]bool)

	emitTok := func(tok token) {
		emitted = append(emitted, tok)
	}

	for i < n {
		tok := toks[i]

		// 1. Preprocessor directives
		if tok.kind == tokDirective {
			rewritten := rewriteDirective(tok, opts, ctx, guards, fileMacros, fileStatics, globalTags, globalFields)
			emitTok(rewritten)
			i++
			continue
		}

		curFrame := braceStack[len(braceStack)-1]

		// Track _Pragma(...) / asm(...) / __asm__(...)
		if skipSpecialCallDepth > 0 {
			if tok.kind == tokPunct {
				if tok.raw == "(" {
					specialCallParenDepth++
				} else if tok.raw == ")" {
					specialCallParenDepth--
					if specialCallParenDepth <= 0 {
						skipSpecialCallDepth = 0
						specialCallParenDepth = 0
					}
				}
			}
			emitTok(tok)
			i++
			continue
		}
		if tok.kind == tokIdent && (tok.raw == "_Pragma" || tok.raw == "asm" || tok.raw == "__asm__" || tok.raw == "__asm") {
			emitTok(tok)
			// Check if followed by '(' (or 'volatile (' for asm volatile)
			j := i + 1
			if j < n && toks[j].kind == tokIdent && (toks[j].raw == "volatile" || toks[j].raw == "__volatile__" || toks[j].raw == "goto") {
				emitTok(toks[j])
				j++
			}
			if j < n && toks[j].kind == tokPunct && toks[j].raw == "(" {
				skipSpecialCallDepth = 1
				specialCallParenDepth = 0
			}
			i = j
			continue
		}

		// Inside struct/union body: mark field declarator identifier indices
		if stmtStart && curFrame.kind == braceStruct && !(tok.kind == tokPunct && tok.raw == "}") {
			declEnd := findStructFieldEnd(toks, i)
			if declEnd > i {
				stmt := toks[i:declEnd]
				_, _, declSpecEnd := parseDeclSpecifiers(stmt, mergedTypedefs(scopes))
				markFieldDeclaratorIndices(toks, i+declSpecEnd, declEnd, fieldDeclIdents)
			}
		}

		// Handle statement start: check if this begins a declaration (local or top-level)
		if stmtStart && (curFrame.kind == braceTop || curFrame.kind == braceFunc || curFrame.kind == braceBlock) {
			if curFrame.kind == braceTop {
				// Top-level declaration or function definition
				if fh, ok := funcHeaderMap[findNextBodyBrace(toks, i)]; ok && isFuncDefAt(toks, i, fh.braceIdx) {
					// Emit function header tokens up to '{', registering func params for the body
					funcScope := newCScope()
					funcLabels = make(map[string]string)
					// Pre-collect goto labels in function body
					bodyEnd := skipBalanced(toks, fh.braceIdx, "{", "}")
					lblMap := collectFuncLabels(toks[fh.braceIdx+1 : bodyEnd-1])
					lblKeys := make([]string, 0, len(lblMap))
					for lbl := range lblMap {
						lblKeys = append(lblKeys, lbl)
					}
					slices.Sort(lblKeys)
					for _, lbl := range lblKeys {
						funcLabels[lbl] = obf.NextIdent(ctx, "c:lbl:"+relPath, lbl, false)
					}

					// Rewrite function header tokens
					headerToks := toks[i:fh.braceIdx]
					paramSet := make(map[string]bool)
					for _, p := range fh.params {
						paramSet[p] = true
						funcScope.vars[p] = obf.NextIdent(ctx, "c:param:"+relPath, p, false)
					}
					rewrittenHeader := rewriteHeaderTokens(headerToks, scopes, fileStatics, fileMacros, globalTags, globalFields, ctx, funcScope.vars, paramSet)
					for _, rt := range rewrittenHeader {
						emitTok(rt)
					}
					// Emit '{'
					emitTok(toks[fh.braceIdx])
					scopes = append(scopes, funcScope)
					braceStack = append(braceStack, braceFrame{kind: braceFunc})
					if opts.OpaqueControlFlow && !c89Mode {
						emitted = append(emitted, makeCOpaqueTokens(ctx, relPath, opts.Seed, i)...)
					}
					stmtStart = true
					i = fh.braceIdx + 1
					continue
				}
			}

			// Check for local declaration inside function/block
			if (curFrame.kind == braceFunc || curFrame.kind == braceBlock) && isLocalDeclStart(toks, i, scopes) {
				declEnd := findStmtEnd(toks, i)
				declToks := toks[i:declEnd]
				// Collect any local struct/union/enum tags or enum constants?
				_, hasTypedef, declSpecEnd := parseDeclSpecifiers(declToks, mergedTypedefs(scopes))
				isStdlib := hasStdlibStructSpec(declToks[:declSpecEnd])
				// Register typedefs / vars / local enum constants into current scope
				collectLocalEnumConstants(declToks[:declSpecEnd], scopes[len(scopes)-1].vars, relPath, ctx)
				names := extractDeclaratorNames(declToks[declSpecEnd:])
				for _, name := range names {
					if isCReserved(name) || fileMacros[name] != "" || globalMacros[name] != "" {
						continue
					}
					if hasTypedef {
						scopes[len(scopes)-1].typedefs[name] = true
					}
					if isStdlib {
						scopes[len(scopes)-1].stdlibVars[name] = true
					}
					// Note: a local variable shadows outer variables
					scopes[len(scopes)-1].vars[name] = obf.NextIdent(ctx, "c:local:"+relPath, name, false)
				}
				// Now emit declaration tokens cleanly with current scope
				pendingStdlibDecl = isStdlib
				// Fall through to emit token-by-token? Wait: if `int x = x_outer + 1;`, registering `x` before emitting
				// only affects `x` itself (and `sizeof(x)`), which is standard C11.
			}
		}

		// Check `for (int i = 0; ...)` loop-header declaration
		if tok.kind == tokIdent && tok.raw == "for" && i+1 < n && toks[i+1].kind == tokPunct && toks[i+1].raw == "(" {
			emitTok(tok)
			emitTok(toks[i+1])
			forScope := newCScope()
			// Check if after '(' is a declaration
			if isLocalDeclStart(toks, i+2, scopes) {
				semiIdx := findForInitEnd(toks, i+2)
				declToks := toks[i+2 : semiIdx]
				_, _, declSpecEnd := parseDeclSpecifiers(declToks, mergedTypedefs(scopes))
				names := extractDeclaratorNames(declToks[declSpecEnd:])
				for _, name := range names {
					if !isCReserved(name) {
						forScope.vars[name] = obf.NextIdent(ctx, "c:local:"+relPath, name, false)
					}
				}
			}
			// Push for-loop scope? Note: we only need it for the `for (...) { ... }` body!
			// Let's handle `for` scope by finding the `for (...)` closing ')' and body:
			// Actually, even simpler: register in current scope OR push scope and pop after `for` statement.
			// Registering in current block scope is safe unless a second `for (int i = ...)` in the SAME block reuses `i`!
			// If two `for (int i = 0; ...)` loops are in the same function, each MUST get its own scope OR distinct var name!
			// Let's push forScope onto scopes and record its paren/stmt depth? Even simpler: handle the `for (...)` header right here!
			forClose := skipBalanced(toks, i+1, "(", ")")
			scopes = append(scopes, forScope)
			headerToks := toks[i+2 : forClose]
			for _, ht := range rewriteExprSlice(headerToks, scopes, fileStatics, fileMacros, globalTags, globalFields, ctx, opts, funcLabels) {
				emitTok(ht)
			}
			// Now check if `for (...)` body is `{ ... }` or single statement
			if forClose < n && toks[forClose].kind == tokPunct && toks[forClose].raw == "{" {
				emitTok(toks[forClose])
				braceStack = append(braceStack, braceFrame{kind: braceBlock})
				if opts.OpaqueControlFlow && !c89Mode {
					emitted = append(emitted, makeCOpaqueTokens(ctx, relPath, opts.Seed, forClose)...)
				}
				stmtStart = true
				i = forClose + 1
				continue
			}
			// Single-statement `for` body: emit up to `;` then pop scope
			stmtEnd := findSingleStmtEnd(toks, forClose)
			for _, st := range rewriteExprSlice(toks[forClose:stmtEnd], scopes, fileStatics, fileMacros, globalTags, globalFields, ctx, opts, funcLabels) {
				emitTok(st)
			}
			scopes = scopes[:len(scopes)-1]
			stmtStart = true
			i = stmtEnd
			continue
		}

		// Punctuator handling
		if tok.kind == tokPunct {
			switch tok.raw {
			case "{":
				// Determine kind of '{'
				bk := braceBlock
				stdlibInit := false
				if curFrame.kind == braceInit {
					bk = braceInit
					stdlibInit = curFrame.stdlibInit
				} else if prevIsEnumHeader(toks, i) {
					bk = braceEnum
				} else if prevIsStructOrUnionHeader(toks, i) {
					bk = braceStruct
				} else if isSwitchBlock(toks, i) {
					bk = braceSwitch
				} else if !isStmtBlockOpen(toks, i, curFrame.kind) {
					bk = braceInit
					stdlibInit = pendingStdlibDecl || isCompoundLiteralStdlibStruct(toks, i)
				}
				emitTok(tok)
				braceStack = append(braceStack, braceFrame{kind: bk, stdlibInit: stdlibInit})
				if bk == braceBlock || bk == braceFunc {
					scopes = append(scopes, newCScope())
					if opts.OpaqueControlFlow && !c89Mode {
						emitted = append(emitted, makeCOpaqueTokens(ctx, relPath, opts.Seed, i)...)
					}
				}
				stmtStart = true
				i++
				continue

			case "}":
				emitTok(tok)
				if len(braceStack) > 1 {
					popped := braceStack[len(braceStack)-1]
					braceStack = braceStack[:len(braceStack)-1]
					if (popped.kind == braceBlock || popped.kind == braceFunc) && len(scopes) > 1 {
						scopes = scopes[:len(scopes)-1]
					}
					if popped.kind == braceFunc {
						funcLabels = nil
					}
				}
				inBitfield = false
				stmtStart = true
				i++
				continue

			case ";":
				emitTok(tok)
				inBitfield = false
				pendingStdlibDecl = false
				stmtStart = true
				i++
				continue

			case ",":
				emitTok(tok)
				inBitfield = false
				stmtStart = false
				i++
				continue

			case "?":
				ternaryDepth++
				emitTok(tok)
				stmtStart = false
				i++
				continue

			case ":":
				if ternaryDepth > 0 {
					ternaryDepth--
				} else if curFrame.kind == braceStruct {
					inBitfield = true
				}
				emitTok(tok)
				// After `case X:` or `label:`, the next token starts a statement
				if ternaryDepth == 0 && curFrame.kind != braceStruct {
					stmtStart = true
				} else {
					stmtStart = false
				}
				i++
				continue
			}
			emitTok(tok)
			stmtStart = false
			i++
			continue
		}

		// String literal
		if tok.kind == tokString {
			if opts.EncodeLiterals {
				emitTok(token{kind: tokString, raw: encodeCStringLiteral(tok.raw)})
			} else {
				emitTok(tok)
			}
			stmtStart = false
			i++
			continue
		}

		// Integer literal
		if tok.kind == tokInt {
			if opts.EncodeLiterals && !inBitfield {
				emitTok(token{kind: tokInt, raw: encodeCIntLiteral(tok.raw, opts.Seed, i, c89Mode)})
			} else {
				emitTok(tok)
			}
			stmtStart = false
			i++
			continue
		}

		// Char / Float literal
		if tok.kind == tokChar || tok.kind == tokFloat {
			emitTok(tok)
			stmtStart = false
			i++
			continue
		}

		// Identifier resolution
		if tok.kind == tokIdent {
			// C89/C90-safe opaque dead block injection before `return` at statement boundaries
			if c89Mode && opts.OpaqueControlFlow && stmtStart && tok.raw == "return" &&
				(curFrame.kind == braceFunc || curFrame.kind == braceBlock || curFrame.kind == braceSwitch) {
				emitted = append(emitted, makeCOpaqueTokens(ctx, relPath, opts.Seed, i)...)
			}
			// 0. Check offsetof(Type, member) / __builtin_offsetof(Type, member)
			if (tok.raw == "offsetof" || tok.raw == "__builtin_offsetof") && i+1 < n && toks[i+1].kind == tokPunct && toks[i+1].raw == "(" {
				callEnd := skipBalanced(toks, i+1, "(", ")")
				for _, rt := range rewriteOffsetof(toks[i:callEnd], scopes, fileStatics, fileMacros, globalTags, globalFields, ctx, opts, funcLabels) {
					emitTok(rt)
				}
				stmtStart = false
				i = callEnd
				continue
			}

			// 1. Check `struct Tag` / `union Tag` / `enum Tag`
			if i > 0 && toks[i-1].kind == tokIdent && (toks[i-1].raw == "struct" || toks[i-1].raw == "union" || toks[i-1].raw == "enum") {
				if obfTag, ok := resolveTag(tok.raw, scopes, globalTags); ok {
					emitTok(token{kind: tokIdent, raw: obfTag})
				} else {
					emitTok(tok)
				}
				stmtStart = false
				i++
				continue
			}

			// 2. Check member access `.field`, `->field`, or designated initializer `.field =`
			if i > 0 && toks[i-1].kind == tokPunct && (toks[i-1].raw == "." || toks[i-1].raw == "->") {
				if !curFrame.stdlibInit && !isReceiverStdlibVar(toks, i-1, scopes) {
					if obfField, ok := globalFields[tok.raw]; ok {
						emitTok(token{kind: tokIdent, raw: obfField})
						stmtStart = false
						i++
						continue
					}
				}
				emitTok(tok)
				stmtStart = false
				i++
				continue
			}

			// 3. Check `goto label` or `label:`
			if i > 0 && toks[i-1].kind == tokIdent && toks[i-1].raw == "goto" && funcLabels != nil {
				if obfLbl, ok := funcLabels[tok.raw]; ok {
					emitTok(token{kind: tokIdent, raw: obfLbl})
					stmtStart = false
					i++
					continue
				}
			}
			if stmtStart && i+1 < n && toks[i+1].kind == tokPunct && toks[i+1].raw == ":" &&
				tok.raw != "case" && tok.raw != "default" && funcLabels != nil {
				if obfLbl, ok := funcLabels[tok.raw]; ok {
					emitTok(token{kind: tokIdent, raw: obfLbl})
					stmtStart = false
					i++
					continue
				}
			}

			// 4. Struct/union field declarator inside struct/union body
			if fieldDeclIdents[i] {
				if obfField, ok := globalFields[tok.raw]; ok {
					emitTok(token{kind: tokIdent, raw: obfField})
					stmtStart = false
					i++
					continue
				}
			}

			// 5. Ordinary identifier resolution
			obfName := resolveCIdent(tok.raw, scopes, fileStatics, fileMacros, ctx)
			emitTok(token{kind: tokIdent, raw: obfName})
			stmtStart = false
			i++
			continue
		}

		emitTok(tok)
		stmtStart = false
		i++
	}

	if opts.Aggressive {
		emitted = applyAggressiveCMacros(emitted, isHdr, stdNorm, relPath, opts.Seed, ctx, guards)
	}
	out := emitCTokens(emitted, opts.IncludeLicense, stdNorm)
	return []byte(out), nil
}

func preScanFileLocals(
	toks []token,
	relPath string,
	isHdr bool,
	guards map[string]bool,
	ctx *obf.SymbolContext,
	fileStatics map[string]string,
	fileMacros map[string]string,
	allTypedefs map[string]bool,
) {
	// File-local macros in .c files
	if !isHdr {
		for _, tok := range toks {
			if tok.kind == tokDirective && tok.ppKind == "define" && len(tok.ppParts) >= 2 && tok.ppParts[1].kind == tokIdent {
				name := tok.ppParts[1].raw
				if guards[name] || isCReserved(name) {
					continue
				}
				if _, exists := ctx.GlobalSymbols[obf.NamespaceKey(obf.LangC, name)]; exists {
					continue
				}
				if _, exists := fileMacros[name]; !exists {
					fileMacros[name] = obf.NextIdent(ctx, "c:macro:"+relPath, name, false)
				}
			}
		}
	}

	// File-local static functions/variables and file-scope typedefs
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
		decl := toks[i:end]
		headerEnd := len(decl)
		if isFuncDef {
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
		} else if len(decl) > 0 && decl[len(decl)-1].kind == tokPunct && decl[len(decl)-1].raw == ";" {
			headerEnd--
		}
		header := decl[:headerEnd]
		hasStatic, hasTypedef, declStart := parseDeclSpecifiers(header, allTypedefs)
		if hasTypedef && declStart < len(header) {
			for _, name := range extractDeclaratorNames(header[declStart:]) {
				if !isCReserved(name) {
					allTypedefs[name] = true
				}
			}
		}
		if hasStatic && !hasTypedef && declStart < len(header) {
			for _, name := range extractDeclaratorNames(header[declStart:]) {
				if !isCReserved(name) && fileMacros[name] == "" {
					if _, exists := fileStatics[name]; !exists {
						fileStatics[name] = obf.NextIdent(ctx, "c:static:"+relPath, name, false)
					}
				}
			}
		}
		i = end
	}
}

type funcHeaderInfo struct {
	braceIdx int
	params   []string
}

func collectFuncHeaders(toks []token, knownTypedefs map[string]bool) map[int]funcHeaderInfo {
	m := make(map[int]funcHeaderInfo)
	i := 0
	for i < len(toks) {
		if toks[i].kind == tokDirective || (toks[i].kind == tokPunct && toks[i].raw == ";") {
			i++
			continue
		}
		end, isFuncDef := scanTopLevelDecl(toks, i)
		if isFuncDef {
			depth := 0
			braceIdx := -1
			for j := end - 1; j >= i; j-- {
				if toks[j].kind == tokPunct {
					if toks[j].raw == "}" {
						depth++
					} else if toks[j].raw == "{" {
						depth--
						if depth == 0 {
							braceIdx = j
							break
						}
					}
				}
			}
			if braceIdx > i {
				params := extractParamNames(toks[i:braceIdx], knownTypedefs)
				m[braceIdx] = funcHeaderInfo{braceIdx: braceIdx, params: params}
			}
		}
		i = end
	}
	return m
}

func findNextBodyBrace(toks []token, start int) int {
	end, isFuncDef := scanTopLevelDecl(toks, start)
	if !isFuncDef {
		return -1
	}
	depth := 0
	for j := end - 1; j >= start; j-- {
		if toks[j].kind == tokPunct {
			if toks[j].raw == "}" {
				depth++
			} else if toks[j].raw == "{" {
				depth--
				if depth == 0 {
					return j
				}
			}
		}
	}
	return -1
}

func isFuncDefAt(toks []token, start, braceIdx int) bool {
	return braceIdx > start
}

func rewriteHeaderTokens(
	header []token,
	scopes []cScope,
	fileStatics, fileMacros, globalTags, globalFields map[string]string,
	ctx *obf.SymbolContext,
	funcVars map[string]string,
	paramSet map[string]bool,
) []token {
	knownTypedefs := mergedTypedefs(scopes)
	_, _, declStart := parseDeclSpecifiers(header, knownTypedefs)
	pStart, pEnd := -1, -1
	if declStart < len(header) {
		pStart, pEnd = findFunctionParamRange(header, declStart)
	}
	out := make([]token, len(header))
	for i, tok := range header {
		if tok.kind != tokIdent {
			out[i] = tok
			continue
		}
		if i > 0 && header[i-1].kind == tokIdent && (header[i-1].raw == "struct" || header[i-1].raw == "union" || header[i-1].raw == "enum") {
			if obfTag, ok := resolveTag(tok.raw, scopes, globalTags); ok {
				out[i] = token{kind: tokIdent, raw: obfTag}
				continue
			}
		}
		if paramSet[tok.raw] && pStart >= 0 && i >= pStart && i < pEnd {
			out[i] = token{kind: tokIdent, raw: funcVars[tok.raw]}
			continue
		}
		obfName := resolveCIdent(tok.raw, scopes, fileStatics, fileMacros, ctx)
		out[i] = token{kind: tokIdent, raw: obfName}
	}
	return out
}

func rewriteExprSlice(
	slice []token,
	scopes []cScope,
	fileStatics, fileMacros, globalTags, globalFields map[string]string,
	ctx *obf.SymbolContext,
	opts obf.TransformOptions,
	funcLabels map[string]string,
) []token {
	out := make([]token, 0, len(slice))
	for i := 0; i < len(slice); i++ {
		tok := slice[i]
		switch tok.kind {
		case tokString:
			if opts.EncodeLiterals {
				out = append(out, token{kind: tokString, raw: encodeCStringLiteral(tok.raw)})
			} else {
				out = append(out, tok)
			}
		case tokInt:
			if opts.EncodeLiterals {
				out = append(out, token{kind: tokInt, raw: encodeCIntLiteral(tok.raw, opts.Seed, i+700, isC89Std(opts.Standard))})
			} else {
				out = append(out, tok)
			}
		case tokIdent:
			if (tok.raw == "offsetof" || tok.raw == "__builtin_offsetof") && i+1 < len(slice) && slice[i+1].kind == tokPunct && slice[i+1].raw == "(" {
				callEnd := skipBalanced(slice, i+1, "(", ")")
				out = append(out, rewriteOffsetof(slice[i:callEnd], scopes, fileStatics, fileMacros, globalTags, globalFields, ctx, opts, funcLabels)...)
				i = callEnd - 1
				continue
			}
			if i > 0 && slice[i-1].kind == tokIdent && (slice[i-1].raw == "struct" || slice[i-1].raw == "union" || slice[i-1].raw == "enum") {
				if obfTag, ok := resolveTag(tok.raw, scopes, globalTags); ok {
					out = append(out, token{kind: tokIdent, raw: obfTag})
					continue
				}
			}
			if i > 0 && slice[i-1].kind == tokPunct && (slice[i-1].raw == "." || slice[i-1].raw == "->") {
				if !isReceiverStdlibVar(slice, i-1, scopes) {
					if obfField, ok := globalFields[tok.raw]; ok {
						out = append(out, token{kind: tokIdent, raw: obfField})
						continue
					}
				}
				out = append(out, tok)
				continue
			}
			if i > 0 && slice[i-1].kind == tokIdent && slice[i-1].raw == "goto" && funcLabels != nil {
				if obfLbl, ok := funcLabels[tok.raw]; ok {
					out = append(out, token{kind: tokIdent, raw: obfLbl})
					continue
				}
			}
			out = append(out, token{kind: tokIdent, raw: resolveCIdent(tok.raw, scopes, fileStatics, fileMacros, ctx)})
		default:
			out = append(out, tok)
		}
	}
	return out
}

func rewriteOffsetof(
	callToks []token,
	scopes []cScope,
	fileStatics, fileMacros, globalTags, globalFields map[string]string,
	ctx *obf.SymbolContext,
	opts obf.TransformOptions,
	funcLabels map[string]string,
) []token {
	if len(callToks) < 4 {
		return callToks
	}
	// Find top-level comma separating (Type, member)
	commaIdx := -1
	paren, brace, bracket := 0, 0, 0
	for k := 2; k < len(callToks)-1; k++ {
		t := callToks[k]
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
					commaIdx = k
					goto foundComma
				}
			}
		}
	}
foundComma:
	if commaIdx < 0 {
		return callToks
	}

	out := make([]token, 0, len(callToks))
	out = append(out, callToks[0], callToks[1]) // offsetof (

	typeSlice := callToks[2:commaIdx]
	isStdlibType := hasStdlibStructSpec(typeSlice)
	out = append(out, rewriteExprSlice(typeSlice, scopes, fileStatics, fileMacros, globalTags, globalFields, ctx, opts, funcLabels)...)
	out = append(out, callToks[commaIdx]) // ,

	memberSlice := callToks[commaIdx+1 : len(callToks)-1]
	bracketDepth := 0
	expectField := true
	for k, t := range memberSlice {
		if t.kind == tokPunct {
			if t.raw == "[" {
				bracketDepth++
				expectField = false
			} else if t.raw == "]" && bracketDepth > 0 {
				bracketDepth--
			} else if t.raw == "." && bracketDepth == 0 {
				expectField = true
			}
			out = append(out, t)
			continue
		}
		if t.kind == tokIdent && bracketDepth == 0 && expectField {
			if !isStdlibType {
				if obfField, ok := globalFields[t.raw]; ok {
					out = append(out, token{kind: tokIdent, raw: obfField})
					expectField = false
					continue
				}
			}
			out = append(out, t)
			expectField = false
			continue
		}
		if t.kind == tokIdent {
			out = append(out, token{kind: tokIdent, raw: resolveCIdent(t.raw, scopes, fileStatics, fileMacros, ctx)})
			continue
		}
		if t.kind == tokInt && opts.EncodeLiterals {
			out = append(out, token{kind: tokInt, raw: encodeCIntLiteral(t.raw, opts.Seed, k+900, isC89Std(opts.Standard))})
			continue
		}
		out = append(out, t)
	}
	out = append(out, callToks[len(callToks)-1]) // )
	return out
}

func isStmtBlockOpen(toks []token, braceIdx int, parentKind braceKind) bool {
	if parentKind != braceFunc && parentKind != braceBlock && parentKind != braceSwitch {
		return false
	}
	j := braceIdx - 1
	for j >= 0 && toks[j].kind == tokDirective {
		j--
	}
	if j < 0 {
		return false
	}
	prev := toks[j]
	if prev.kind == tokIdent && (prev.raw == "else" || prev.raw == "do") {
		return true
	}
	if prev.kind == tokPunct {
		switch prev.raw {
		case ";", "{", "}", ":":
			return true
		case ")":
			// Walk backwards to matching '('
			depth := 0
			for j >= 0 {
				if toks[j].kind == tokPunct {
					if toks[j].raw == ")" {
						depth++
					} else if toks[j].raw == "(" {
						depth--
						if depth == 0 {
							k := j - 1
							for k >= 0 && toks[k].kind == tokDirective {
								k--
							}
							if k >= 0 && toks[k].kind == tokIdent {
								w := toks[k].raw
								return w == "if" || w == "for" || w == "while"
							}
							return false
						}
					}
				}
				j--
			}
			return false
		}
	}
	return false
}

func isCompoundLiteralStdlibStruct(toks []token, braceIdx int) bool {
	j := braceIdx - 1
	for j >= 0 && toks[j].kind == tokDirective {
		j--
	}
	if j < 0 || toks[j].kind != tokPunct || toks[j].raw != ")" {
		return false
	}
	end := j
	depth := 0
	for j >= 0 {
		if toks[j].kind == tokPunct {
			if toks[j].raw == ")" {
				depth++
			} else if toks[j].raw == "(" {
				depth--
				if depth == 0 {
					return hasStdlibStructSpec(toks[j+1 : end])
				}
			}
		}
		j--
	}
	return false
}

func rewriteDirective(
	tok token,
	opts obf.TransformOptions,
	ctx *obf.SymbolContext,
	guards map[string]bool,
	fileMacros, fileStatics, globalTags, globalFields map[string]string,
) token {
	ppKind := tok.ppKind
	parts := tok.ppParts
	// Never touch #include, #include_next, #error, #warning, #line, #pragma, or empty directives
	switch ppKind {
	case "", "include", "include_next", "error", "warning", "line", "pragma":
		return tok
	}

	if len(parts) < 2 {
		return tok
	}

	resolveMacroOrGlobal := func(name string) string {
		if isCReserved(name) || guards[name] {
			return name
		}
		if v, ok := fileMacros[name]; ok {
			return v
		}
		if v, ok := fileStatics[name]; ok {
			return v
		}
		if v, ok := ctx.GlobalSymbols[obf.NamespaceKey(obf.LangC, name)]; ok {
			return v
		}
		return name
	}

	switch ppKind {
	case "ifdef", "ifndef", "undef":
		// Keep directive if name is a guard; else rename if known project macro
		target := parts[1]
		if target.kind == tokIdent {
			newName := resolveMacroOrGlobal(target.raw)
			if newName == target.raw {
				return tok
			}
			return token{kind: tokDirective, raw: "#" + ppKind + " " + newName, ppKind: ppKind}
		}
		return tok

	case "if", "elif":
		// Rename known project macros/symbols in condition (do not alter literals or `defined`)
		var b strings.Builder
		b.WriteByte('#')
		b.WriteString(ppKind)
		for idx := 1; idx < len(parts); idx++ {
			b.WriteByte(' ')
			p := parts[idx]
			if p.kind == tokIdent && p.raw != "defined" {
				b.WriteString(resolveMacroOrGlobal(p.raw))
			} else {
				b.WriteString(p.raw)
			}
		}
		return token{kind: tokDirective, raw: b.String(), ppKind: ppKind}

	case "define":
		macroTok := parts[1]
		if macroTok.kind != tokIdent {
			return tok
		}
		macroName := macroTok.raw
		if guards[macroName] {
			return tok
		}
		obfMacro := resolveMacroOrGlobal(macroName)

		// Detect function-like macro `#define NAME(p1, p2) body`
		// Note: in C preprocessor, `#define F(x)` has NO space between F and `(` in raw source!
		isFuncLike := false
		macroParams := make(map[string]bool)
		bodyStart := 2
		if len(parts) > 2 && parts[2].kind == tokPunct && parts[2].raw == "(" && isFunctionLikeMacroRaw(tok.raw, macroName) {
			isFuncLike = true
			closeParen := skipBalanced(parts, 2, "(", ")")
			for k := 3; k < closeParen-1; k++ {
				if parts[k].kind == tokIdent {
					macroParams[parts[k].raw] = true
				}
			}
			bodyStart = closeParen
		}

		// Check if body uses ## token pasting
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
			closeParen := bodyStart
			for k := 2; k < closeParen; k++ {
				if k > 2 && needsSpace(parts[k-1], parts[k]) {
					b.WriteByte(' ')
				}
				b.WriteString(parts[k].raw)
			}
		}
		for k := bodyStart; k < len(parts); k++ {
			p := parts[k]
			// Preserve space before body
			if k == bodyStart || needsSpace(parts[k-1], p) {
				b.WriteByte(' ')
			}
			// Adjacent to '#' stringification or '##' token pasting: keep untouched!
			adjPasteOrStr := (k > bodyStart && parts[k-1].kind == tokPunct && (parts[k-1].raw == "#" || parts[k-1].raw == "##")) ||
				(k+1 < len(parts) && parts[k+1].kind == tokPunct && parts[k+1].raw == "##")
			if adjPasteOrStr || hasPaste {
				b.WriteString(p.raw)
				continue
			}
			if p.kind == tokString && opts.EncodeLiterals && !containsSpecialMacroCall(parts[bodyStart:]) {
				b.WriteString(encodeCStringLiteral(p.raw))
				continue
			}
			if p.kind == tokIdent {
				if macroParams[p.raw] {
					b.WriteString(p.raw)
					continue
				}
				if k > bodyStart && parts[k-1].kind == tokIdent && (parts[k-1].raw == "struct" || parts[k-1].raw == "union" || parts[k-1].raw == "enum") {
					if obfTag, ok := globalTags[p.raw]; ok {
						b.WriteString(obfTag)
						continue
					}
				}
				if k > bodyStart && parts[k-1].kind == tokPunct && (parts[k-1].raw == "." || parts[k-1].raw == "->") {
					if obfField, ok := globalFields[p.raw]; ok {
						b.WriteString(obfField)
						continue
					}
				}
				b.WriteString(resolveMacroOrGlobal(p.raw))
				continue
			}
			b.WriteString(p.raw)
		}
		return token{kind: tokDirective, raw: b.String(), ppKind: ppKind}
	}

	return tok
}

func containsSpecialMacroCall(parts []token) bool {
	for _, p := range parts {
		if p.kind == tokIdent && (p.raw == "_Pragma" || p.raw == "asm" || p.raw == "__asm__" || p.raw == "__asm") {
			return true
		}
	}
	return false
}

func isFunctionLikeMacroRaw(rawDir, macroName string) bool {
	idx := strings.Index(rawDir, macroName)
	if idx < 0 {
		return false
	}
	after := idx + len(macroName)
	return after < len(rawDir) && rawDir[after] == '('
}

func resolveTag(name string, scopes []cScope, globalTags map[string]string) (string, bool) {
	if cStdlibTags[name] || isCReserved(name) {
		return "", false
	}
	for idx := len(scopes) - 1; idx >= 0; idx-- {
		if v, ok := scopes[idx].tags[name]; ok {
			return v, true
		}
	}
	if v, ok := globalTags[name]; ok {
		return v, true
	}
	return "", false
}

func resolveCIdent(name string, scopes []cScope, fileStatics, fileMacros map[string]string, ctx *obf.SymbolContext) string {
	if isCReserved(name) {
		return name
	}
	for idx := len(scopes) - 1; idx >= 0; idx-- {
		if v, ok := scopes[idx].vars[name]; ok {
			return v
		}
	}
	if v, ok := fileStatics[name]; ok {
		return v
	}
	if v, ok := fileMacros[name]; ok {
		return v
	}
	if v, ok := ctx.GlobalSymbols[obf.NamespaceKey(obf.LangC, name)]; ok {
		return v
	}
	return name
}

func isReceiverStdlibVar(toks []token, dotIdx int, scopes []cScope) bool {
	if dotIdx <= 0 {
		return false
	}
	prev := toks[dotIdx-1]
	if prev.kind != tokIdent {
		return false
	}
	for idx := len(scopes) - 1; idx >= 0; idx-- {
		if scopes[idx].stdlibVars[prev.raw] {
			return true
		}
		if _, isProjVar := scopes[idx].vars[prev.raw]; isProjVar {
			return false
		}
	}
	return false
}

func mergedTypedefs(scopes []cScope) map[string]bool {
	m := make(map[string]bool)
	for _, sc := range scopes {
		for k, v := range sc.typedefs {
			if v {
				m[k] = true
			}
		}
	}
	return m
}

func findStructFieldEnd(toks []token, start int) int {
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
				if brace == 0 && paren == 0 && bracket == 0 {
					return i
				}
				if brace > 0 {
					brace--
				}
			case "[":
				bracket++
			case "]":
				if bracket > 0 {
					bracket--
				}
			case ";":
				if paren == 0 && brace == 0 && bracket == 0 {
					return i + 1
				}
			}
		}
	}
	return len(toks)
}

func markFieldDeclaratorIndices(toks []token, start, end int, out map[int]bool) {
	i := start
	for i < end {
		if toks[i].kind == tokDirective || (toks[i].kind == tokPunct && toks[i].raw == ",") {
			i++
			continue
		}
		if toks[i].kind == tokPunct && toks[i].raw == ";" {
			break
		}
		identIdx, nextIdx := findSingleDeclaratorIdentIdx(toks, i, end)
		if identIdx >= 0 {
			out[identIdx] = true
		}
		i = nextIdx
		paren, brace, bracket := 0, 0, 0
		for i < end {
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
					}
				case "[":
					bracket++
				case "]":
					if bracket > 0 {
						bracket--
					}
				case ",", ";":
					if paren == 0 && brace == 0 && bracket == 0 {
						goto nextField
					}
				}
			}
			i++
		}
	nextField:
		if i < end && toks[i].kind == tokPunct && toks[i].raw == ";" {
			break
		}
	}
}

func findSingleDeclaratorIdentIdx(toks []token, i, end int) (int, int) {
	for i < end {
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
	if i >= end {
		return -1, i
	}
	identIdx := -1
	if toks[i].kind == tokPunct && toks[i].raw == "(" {
		endParen := skipBalanced(toks[:end], i, "(", ")")
		identIdx, _ = findSingleDeclaratorIdentIdx(toks, i+1, endParen-1)
		i = endParen
	} else if toks[i].kind == tokIdent {
		identIdx = i
		i++
	}
	for i < end {
		if toks[i].kind == tokPunct && toks[i].raw == "(" {
			i = skipBalanced(toks[:end], i, "(", ")")
			continue
		}
		if toks[i].kind == tokPunct && toks[i].raw == "[" {
			i = skipBalanced(toks[:end], i, "[", "]")
			continue
		}
		break
	}
	return identIdx, i
}

func isLocalDeclStart(toks []token, idx int, scopes []cScope) bool {
	if idx >= len(toks) {
		return false
	}
	t := toks[idx]
	if t.kind != tokIdent {
		return false
	}
	w := t.raw
	if cStmtKeywords[w] {
		return false
	}
	if w == "struct" || w == "union" || w == "enum" || cStdlibTypeNames[w] || cDeclQualifiers[w] {
		return true
	}
	// Check known typedefs in scope
	for s := len(scopes) - 1; s >= 0; s-- {
		if scopes[s].typedefs[w] {
			return true
		}
		// If shadowed by a local variable in an inner scope, it's NOT a typedef here!
		if _, shadowed := scopes[s].vars[w]; shadowed {
			return false
		}
	}
	return false
}

func hasStdlibStructSpec(spec []token) bool {
	for i := 0; i < len(spec); i++ {
		t := spec[i]
		if t.kind == tokIdent && (t.raw == "struct" || t.raw == "union") {
			if i+1 < len(spec) && spec[i+1].kind == tokIdent && cStdlibTags[spec[i+1].raw] {
				return true
			}
		}
		if t.kind == tokIdent && (t.raw == "div_t" || t.raw == "ldiv_t" || t.raw == "lldiv_t" || t.raw == "imaxdiv_t" || t.raw == "FILE") {
			return true
		}
	}
	return false
}

func findStmtEnd(toks []token, start int) int {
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
				}
			case "[":
				bracket++
			case "]":
				if bracket > 0 {
					bracket--
				}
			case ";":
				if paren == 0 && brace == 0 && bracket == 0 {
					return i + 1
				}
			}
		}
	}
	return len(toks)
}

func findForInitEnd(toks []token, start int) int {
	paren := 0
	for i := start; i < len(toks); i++ {
		if toks[i].kind == tokPunct {
			if toks[i].raw == "(" {
				paren++
			} else if toks[i].raw == ")" {
				if paren == 0 {
					return i
				}
				paren--
			} else if toks[i].raw == ";" && paren == 0 {
				return i
			}
		}
	}
	return len(toks)
}

func findSingleStmtEnd(toks []token, start int) int {
	if start >= len(toks) {
		return start
	}
	if toks[start].kind == tokPunct && toks[start].raw == "{" {
		return skipBalanced(toks, start, "{", "}")
	}
	if toks[start].kind == tokIdent && toks[start].raw == "if" {
		j := start + 1
		if j < len(toks) && toks[j].kind == tokPunct && toks[j].raw == "(" {
			j = skipBalanced(toks, j, "(", ")")
			j = findSingleStmtEnd(toks, j)
			if j < len(toks) && toks[j].kind == tokIdent && toks[j].raw == "else" {
				j = findSingleStmtEnd(toks, j+1)
			}
			return j
		}
	}
	return findStmtEnd(toks, start)
}

func collectLocalEnumConstants(spec []token, vars map[string]string, relPath string, ctx *obf.SymbolContext) {
	for i := 0; i < len(spec); i++ {
		if spec[i].kind != tokIdent || spec[i].raw != "enum" {
			continue
		}
		j := i + 1
		if j < len(spec) && spec[j].kind == tokIdent {
			j++
		}
		if j >= len(spec) || spec[j].kind != tokPunct || spec[j].raw != "{" {
			continue
		}
		end := skipBalanced(spec, j, "{", "}")
		body := spec[j+1 : end-1]
		parenDepth := 0
		atStart := true
		for _, bt := range body {
			if bt.kind == tokPunct {
				switch bt.raw {
				case "(":
					parenDepth++
				case ")":
					if parenDepth > 0 {
						parenDepth--
					}
				case ",":
					if parenDepth == 0 {
						atStart = true
					}
				case "=":
					atStart = false
				}
				continue
			}
			if atStart && parenDepth == 0 && bt.kind == tokIdent {
				if !isCReserved(bt.raw) {
					if _, exists := vars[bt.raw]; !exists {
						vars[bt.raw] = obf.NextIdent(ctx, "c:local:"+relPath, bt.raw, false)
					}
				}
				atStart = false
			}
		}
		i = end - 1
	}
}

func prevIsEnumHeader(toks []token, braceIdx int) bool {
	for j := braceIdx - 1; j >= 0; j-- {
		if toks[j].kind == tokDirective {
			continue
		}
		if toks[j].kind == tokIdent && toks[j].raw == "enum" {
			return true
		}
		if toks[j].kind == tokIdent && j > 0 && toks[j-1].kind == tokIdent && toks[j-1].raw == "enum" {
			return true
		}
		break
	}
	return false
}

func prevIsStructOrUnionHeader(toks []token, braceIdx int) bool {
	for j := braceIdx - 1; j >= 0; j-- {
		if toks[j].kind == tokDirective {
			continue
		}
		if toks[j].kind == tokIdent && (toks[j].raw == "struct" || toks[j].raw == "union") {
			return true
		}
		if toks[j].kind == tokIdent && j > 0 && toks[j-1].kind == tokIdent && (toks[j-1].raw == "struct" || toks[j-1].raw == "union") {
			return true
		}
		break
	}
	return false
}

func isSwitchBlock(toks []token, braceIdx int) bool {
	// Walk backwards over `(...)`: if preceded by `switch`, it's a switch body!
	j := braceIdx - 1
	for j >= 0 && toks[j].kind == tokDirective {
		j--
	}
	if j < 0 || toks[j].kind != tokPunct || toks[j].raw != ")" {
		return false
	}
	depth := 0
	for j >= 0 {
		if toks[j].kind == tokPunct {
			if toks[j].raw == ")" {
				depth++
			} else if toks[j].raw == "(" {
				depth--
				if depth == 0 {
					j--
					for j >= 0 && toks[j].kind == tokDirective {
						j--
					}
					return j >= 0 && toks[j].kind == tokIdent && toks[j].raw == "switch"
				}
			}
		}
		j--
	}
	return false
}

// encodeCStringLiteral encodes a regular C string literal into 3-digit octal escapes \OOO.
func encodeCStringLiteral(raw string) string {
	prefix := ""
	quoteIdx := strings.IndexByte(raw, '"')
	if quoteIdx < 0 || quoteIdx >= len(raw)-1 {
		return raw
	}
	prefix = raw[:quoteIdx]
	// For wide/UTF-16/UTF-32 literals (L, u, U), only encode if strictly ASCII inside to preserve code unit widths.
	isWide := prefix == "L" || prefix == "u" || prefix == "U"
	inner := raw[quoteIdx+1:]
	if strings.HasSuffix(inner, "\"") {
		inner = inner[:len(inner)-1]
	} else {
		return raw
	}

	decoded, ok := decodeCStringBytes(inner)
	if !ok {
		return raw
	}
	if isWide {
		for _, b := range decoded {
			if b >= 0x80 {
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

func decodeCStringBytes(inner string) ([]byte, bool) {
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
			// Leave universal character names untouched by returning false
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

// encodeCIntLiteral encodes safe non-negative C integer literals as ((0xK1<suf>^0xK2<suf>))
// preserving integer type width and signedness.
func encodeCIntLiteral(raw, seed string, salt int, c89Mode bool) string {
	clean := strings.ReplaceAll(raw, "'", "")
	numPart, suffix := splitCIntSuffix(clean)
	if numPart == "" {
		return raw
	}
	val, err := parseCUint64(numPart)
	if err != nil {
		return raw
	}

	normSuf := normalizeCSuffix(suffix)
	if suffix != "" && normSuf == "" {
		// Unrecognized suffix
		return raw
	}
	if c89Mode && (normSuf == "LL" || normSuf == "ULL") {
		return raw
	}

	h := sha256.Sum256([]byte(fmt.Sprintf("%s:cint:%d:%s", seed, salt, raw)))
	r64 := binary.BigEndian.Uint64(h[:8])

	var k1, k2 uint64
	switch normSuf {
	case "":
		// Unsuffixed C11 literal: only encode if fits in signed 32-bit int (0..0x7fffffff)
		// and keep both XOR operands <= 0x7fffffff so expression type remains `int`.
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

func splitCIntSuffix(s string) (num, suf string) {
	i := len(s)
	for i > 0 {
		c := s[i-1]
		if c == 'u' || c == 'U' || c == 'l' || c == 'L' {
			i--
			continue
		}
		break
	}
	return s[:i], s[i:]
}

func normalizeCSuffix(suf string) string {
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

func parseCUint64(s string) (uint64, error) {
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

func makeCOpaqueTokens(ctx *obf.SymbolContext, relPath, seed string, salt int) []token {
	h := sha256.Sum256([]byte(fmt.Sprintf("%s:copq:%s:%d", seed, relPath, salt)))
	k1 := (binary.BigEndian.Uint32(h[0:4]) & 0x7fffffff) | 0x01010101
	k2 := k1 ^ 0x00000015 // non-zero so (k1 ^ k2) != 0
	k3 := (binary.BigEndian.Uint32(h[4:8]) & 0x7fffffff) | 0x02020202
	k4 := k3 ^ 0x0000002a
	decoy := obf.FreshDecoyIdent(ctx, "c:decoy:"+relPath, fmt.Sprintf("d%d", salt))
	code := fmt.Sprintf("if(((0x%x^0x%x)==0)){volatile unsigned long %s=((0x%x^0x%x));(void)%s;}", k1, k2, decoy, k3, k4, decoy)
	return lexC([]byte(code))
}

func emitCTokens(toks []token, includeLicense bool, std string) string {
	var b strings.Builder
	if includeLicense {
		if isC89Std(std) {
			b.WriteString(license.BlockCommentHeader())
		} else {
			b.WriteString(license.HeaderForLanguage("c"))
		}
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
	if prev.kind == tokIdent && (cur.kind == tokString || cur.kind == tokChar) {
		// Prevent `u8 "x"` from merging into `u8"x"`
		return true
	}
	if (prev.kind == tokInt || prev.kind == tokFloat) && cur.kind == tokPunct && cur.raw == "." {
		return true
	}
	if prev.kind == tokPunct && prev.raw == "." && (cur.kind == tokInt || cur.kind == tokFloat || cur.kind == tokPunct) {
		if cur.raw == "." || cur.raw == "..." {
			return true
		}
	}
	if prev.kind == tokPunct && cur.kind == tokPunct {
		pair := prev.raw + cur.raw
		switch pair {
		case "++", "--", "->", "<<", ">>", "<=", ">=", "==", "!=",
			"&&", "||", "+=", "-=", "*=", "/=", "%=", "&=", "^=", "|=",
			"##", "/*", "//", "*/", "...", "<<=", ">>=":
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
