package javascript

import (
	"path"
	"strings"

	"fuckstyle/internal/obf"
)

// ResolveJSModule resolves a relative JS import/require specifier (e.g. "./utils", "../lib/math.mjs")
// against ctx.ProjectFiles, supporting extensionless and /index.{js,mjs,cjs} resolution.
func ResolveJSModule(fromRelPath, spec string, projectFiles map[string]obf.Language) (string, bool) {
	if projectFiles == nil {
		return "", false
	}
	if !strings.HasPrefix(spec, "./") && !strings.HasPrefix(spec, "../") && !strings.HasPrefix(spec, "/") {
		return "", false
	}
	var cand string
	if strings.HasPrefix(spec, "/") {
		cand = obf.NormalizeRelPath(strings.TrimPrefix(spec, "/"))
	} else {
		baseDir := path.Dir(obf.NormalizeRelPath(fromRelPath))
		if baseDir == "." {
			baseDir = ""
		}
		cand = obf.NormalizeRelPath(path.Join(baseDir, spec))
	}
	if cand == "" {
		return "", false
	}

	candidates := []string{
		cand,
		cand + ".js",
		cand + ".mjs",
		cand + ".cjs",
		cand + "/index.js",
		cand + "/index.mjs",
		cand + "/index.cjs",
	}
	for _, c := range candidates {
		if projectFiles[c] == obf.LangJavaScript {
			return c, true
		}
	}
	return "", false
}

// JSStmtKind classifies top-level or block statements for safe formatting and opaque CF insertion.
type JSStmtKind int

const (
	JSStmtDirective JSStmtKind = iota // 'use strict';
	JSStmtImport                      // import ... from '...';
	JSStmtExport                      // export ...;
	JSStmtDecl                        // const / let / var / function / class
	JSStmtControl                     // if / for / while / do / switch / try / with / block
	JSStmtExpr                        // expression, return, throw, break, continue, debugger
)

type JSStmt struct {
	Kind       JSStmtKind
	Tokens     []Token   // Raw token slice (used for simple statements; control statements have SubBlocks too)
	IsBlock    bool      // True if this is a compound/control statement with { ... } or header+body
	HeaderToks []Token   // Optional header before body (not used if emitted recursively via nodes)
	Children   []*JSNode // Structured emission nodes
}

type JSNodeKind int

const (
	NodeToken JSNodeKind = iota
	NodeBlock            // { stmts... }
	NodeIf
	NodeControl // for / while / with / switch / try / catch / finally / do
	NodeRawStmt // flat statement tokens (terminated by ';')
)

type SwitchCase struct {
	IsDefault bool
	ExprToks  []Token
	Body      []*JSNode
}

type JSNode struct {
	Kind        JSNodeKind
	StmtKind    JSStmtKind
	Tokens      []Token
	Body        []*JSNode
	CondToks    []Token // For if / while / for / switch / with
	ElseNode    *JSNode // For if-else / try-catch-finally
	PostToks    []Token // For do { ... } while (cond)
	HasBraces   bool
	Label       string
	IsSwitch    bool
	SwitchCases []SwitchCase
}

type ParsedBody struct {
	Nodes    []*JSNode
	EndOffset int // tok.Start of closing '}'
}

type ShorthandEntry struct {
	OrigKey string
	ObfVal  string
}

type analysisResult struct {
	relPath           string
	renameMap         map[int]string // tok.Start -> obfuscated identifier
	shorthandExpand   map[int]string // tok.Start -> "origKey: obfVal" (for tracked module / module.exports)
	shorthandEncode   map[int]ShorthandEntry
	encodeObjKey      map[int]bool   // tok.Start of non-computed identifier key to encode as "\u00NN" string key
	propKeyRewrite    map[int]string // tok.Start -> obfuscated export key (for module.exports / destructuring tracked module)
	exportSpecRewrite map[int]string // tok.Start -> replacement text for export specifier (e.g. "_O_loc as _O_exp")
	importSpecRewrite map[int]string // tok.Start -> replacement text for import specifier
	labelRewrite      map[*JSNode]string
	parsedBodies      map[int]ParsedBody // open '{' tok.Start -> parsed body nodes & closing '}' Start
	directiveToks     map[int]bool       // tok.Start of 'use strict' directives (must NOT be \u00NN escaped!)
	numericKeyToks    map[int]bool       // tok.Start of numeric property keys (must NOT be XOR-encoded!)
	starReexports     []string           // tracked modules re-exported via `export * from '...'`
}

const (
	starReexportMetaKey = "__js_star_reexports__"
	hasESMDefaultKey    = "__js_has_esm_default__"
)

func lookupModuleExport(ctx *obf.SymbolContext, modRelPath, sym string) (string, bool) {
	return lookupModuleExportVisited(ctx, modRelPath, sym, make(map[string]bool))
}

func lookupModuleExportVisited(ctx *obf.SymbolContext, modRelPath, sym string, visited map[string]bool) (string, bool) {
	if ctx == nil || modRelPath == "" || visited[modRelPath] {
		return "", false
	}
	visited[modRelPath] = true
	ns := obf.NamespaceKey(obf.LangJavaScript, modRelPath)
	if tbl, ok := ctx.ModuleExports[ns]; ok {
		if obfSym, ok := tbl[sym]; ok && obfSym != "" {
			return obfSym, true
		}
	}
	if pkgTbl, ok := ctx.PackageSymbols[ns]; ok {
		if stars, ok := pkgTbl[starReexportMetaKey]; ok && stars != "" {
			for _, target := range strings.Split(stars, "\x00") {
				if obfSym, ok := lookupModuleExportVisited(ctx, target, sym, visited); ok {
					return obfSym, true
				}
			}
		}
	}
	return "", false
}

// collectJSExports scans src for all CJS and ESM exports and populates ctx.ModuleExports & ctx.PackageSymbols.
func collectJSExports(toks []Token, relPath string, ctx *obf.SymbolContext) {
	ctx.EnsureInitialized()
	normPath := obf.NormalizeRelPath(relPath)

	// Walk top-level statements to discover exports.
	p := &stmtParser{toks: toks}
	nodes := p.parseTopLevel()

	for _, n := range nodes {
		collectExportsFromNode(n, normPath, ctx)
	}

	// Also scan for `module.exports = { ... }`, `module.exports.x = ...`, `exports.x = ...`
	// anywhere at top-level or inside CJS top-level conditionals/IIFE.
	scanCJSExports(toks, normPath, ctx)
}

func collectExportsFromNode(n *JSNode, relPath string, ctx *obf.SymbolContext) {
	if n == nil || n.StmtKind != JSStmtExport {
		return
	}
	toks := n.Tokens
	if len(toks) < 2 || toks[0].Kind != TokKeyword || toks[0].Lit != "export" {
		return
	}

	recordExport := func(name string) {
		if name == "" || name == "default" {
			return
		}
		obfName := obf.EnsureModuleExport(ctx, obf.LangJavaScript, relPath, name, false)
		pkgTbl := ctx.EnsurePackageSymbols(obf.LangJavaScript, relPath)
		if _, exists := pkgTbl[name]; !exists {
			pkgTbl[name] = obfName
		}
	}

	i := 1
	if i < len(toks) && toks[i].Kind == TokKeyword && toks[i].Lit == "default" {
		pkgTbl := ctx.EnsurePackageSymbols(obf.LangJavaScript, relPath)
		pkgTbl[hasESMDefaultKey] = "1"
		return
	}

	// `export * from '...'` or `export * as ns from '...'`
	if i < len(toks) && toks[i].Kind == TokOp && toks[i].Lit == "*" {
		if i+2 < len(toks) && toks[i+1].Kind == TokIdent && toks[i+1].Lit == "as" && toks[i+2].Kind == TokIdent {
			recordExport(toks[i+2].Lit)
			return
		}
		// `export * from './other'`
		if fromSpec := findFromStringSpec(toks); fromSpec != "" {
			if target, ok := ResolveJSModule(relPath, fromSpec, ctx.ProjectFiles); ok {
				pkgTbl := ctx.EnsurePackageSymbols(obf.LangJavaScript, relPath)
				existing := pkgTbl[starReexportMetaKey]
				if existing == "" {
					pkgTbl[starReexportMetaKey] = target
				} else if !strings.Contains("\x00"+existing+"\x00", "\x00"+target+"\x00") {
					pkgTbl[starReexportMetaKey] = existing + "\x00" + target
				}
			}
		}
		return
	}

	// `export { a, b as c } [from '...']`
	if i < len(toks) && toks[i].Kind == TokDelim && toks[i].Lit == "{" {
		end := findMatchingJSBracket(toks, i)
		if end > i {
			specs := parseNamedSpecifiers(toks[i+1 : end])
			for _, sp := range specs {
				expName := sp.alias
				if expName == "" {
					expName = sp.orig
				}
				recordExport(expName)
			}
		}
		return
	}

	// `export async function foo`, `export function* foo`, `export class Foo`, `export const/let/var ...`
	if toks[i].Kind == TokIdent && toks[i].Lit == "async" && i+1 < len(toks) && toks[i+1].Kind == TokKeyword && toks[i+1].Lit == "function" {
		i++
	}
	if i < len(toks) && toks[i].Kind == TokKeyword {
		switch toks[i].Lit {
		case "function":
			j := i + 1
			if j < len(toks) && toks[j].Kind == TokOp && toks[j].Lit == "*" {
				j++
			}
			if j < len(toks) && toks[j].Kind == TokIdent {
				recordExport(toks[j].Lit)
			}
		case "class":
			if i+1 < len(toks) && toks[i+1].Kind == TokIdent {
				recordExport(toks[i+1].Lit)
			}
		case "const", "let", "var":
			names := extractVarDeclBindings(toks[i+1:])
			for _, name := range names {
				recordExport(name)
			}
		}
	}
}

func scanCJSExports(toks []Token, relPath string, ctx *obf.SymbolContext) {
	recordExport := func(name string) {
		if name == "" || obf.IsReservedWord(obf.LangJavaScript, name) {
			return
		}
		obfName := obf.EnsureModuleExport(ctx, obf.LangJavaScript, relPath, name, false)
		pkgTbl := ctx.EnsurePackageSymbols(obf.LangJavaScript, relPath)
		if _, exists := pkgTbl[name]; !exists {
			pkgTbl[name] = obfName
		}
	}

	for i := 0; i < len(toks); i++ {
		// `module.exports = { ... }` or `module.exports.foo = ...`
		if toks[i].Kind == TokIdent && toks[i].Lit == "module" &&
			i+2 < len(toks) && toks[i+1].Kind == TokOp && toks[i+1].Lit == "." &&
			toks[i+2].Kind == TokIdent && toks[i+2].Lit == "exports" {
			if i+4 < len(toks) && toks[i+3].Kind == TokOp && toks[i+3].Lit == "=" &&
				toks[i+4].Kind == TokDelim && toks[i+4].Lit == "{" {
				end := findMatchingJSBracket(toks, i+4)
				if end > i+4 {
					for _, key := range extractObjectLiteralKeys(toks[i+5 : end]) {
						recordExport(key)
					}
				}
			} else if i+5 < len(toks) && toks[i+3].Kind == TokOp && toks[i+3].Lit == "." &&
				toks[i+4].Kind == TokIdent && toks[i+5].Kind == TokOp && toks[i+5].Lit == "=" {
				recordExport(toks[i+4].Lit)
			}
		}

		// `exports.foo = ...` (not preceded by `.`)
		if toks[i].Kind == TokIdent && toks[i].Lit == "exports" &&
			(i == 0 || !(toks[i-1].Kind == TokOp && (toks[i-1].Lit == "." || toks[i-1].Lit == "?."))) &&
			i+3 < len(toks) && toks[i+1].Kind == TokOp && toks[i+1].Lit == "." &&
			toks[i+2].Kind == TokIdent && toks[i+3].Kind == TokOp && toks[i+3].Lit == "=" {
			recordExport(toks[i+2].Lit)
		}
	}
}

type namedSpec struct {
	orig      string
	origTok   Token
	alias     string
	aliasTok  Token
	hasAlias  bool
}

func parseNamedSpecifiers(toks []Token) []namedSpec {
	var out []namedSpec
	i := 0
	for i < len(toks) {
		if toks[i].Kind == TokDelim && toks[i].Lit == "," {
			i++
			continue
		}
		if toks[i].Kind != TokIdent && toks[i].Kind != TokKeyword && toks[i].Kind != TokString {
			i++
			continue
		}
		sp := namedSpec{orig: toks[i].Lit, origTok: toks[i]}
		i++
		if i+1 < len(toks) && toks[i].Kind == TokIdent && toks[i].Lit == "as" {
			sp.hasAlias = true
			sp.alias = toks[i+1].Lit
			sp.aliasTok = toks[i+1]
			i += 2
		}
		out = append(out, sp)
	}
	return out
}

func extractObjectLiteralKeys(inner []Token) []string {
	var keys []string
	depth := 0
	expectKey := true
	for i := 0; i < len(inner); i++ {
		t := inner[i]
		if t.Kind == TokDelim {
			switch t.Lit {
			case "(", "[", "{":
				if depth == 0 && t.Lit == "[" {
					// Computed property key `[expr]` - skip.
					expectKey = false
				}
				depth++
			case ")", "]", "}":
				if depth > 0 {
					depth--
				}
			case ",":
				if depth == 0 {
					expectKey = true
				}
			case ":":
				if depth == 0 {
					expectKey = false
				}
			}
			continue
		}
		if depth != 0 || !expectKey {
			continue
		}
		if t.Kind == TokOp && t.Lit == "..." {
			expectKey = false
			continue
		}
		// `get foo()` / `set foo(v)` / `async foo()` / `*gen()`
		if (t.Kind == TokIdent && (t.Lit == "get" || t.Lit == "set" || t.Lit == "async")) &&
			i+1 < len(inner) && (inner[i+1].Kind == TokIdent || (inner[i+1].Kind == TokOp && inner[i+1].Lit == "*")) {
			continue
		}
		if t.Kind == TokOp && t.Lit == "*" {
			continue
		}
		if t.Kind == TokIdent {
			keys = append(keys, t.Lit)
			expectKey = false
		} else {
			expectKey = false
		}
	}
	return keys
}

func findFromStringSpec(toks []Token) string {
	for i := 0; i+1 < len(toks); i++ {
		if toks[i].Kind == TokIdent && toks[i].Lit == "from" && toks[i+1].Kind == TokString {
			return decodeJSStringContent(toks[i+1].RawContent)
		}
	}
	return ""
}

// stmtParser splits a flat token slice into structured JSNode statements for analysis and formatting.
type stmtParser struct {
	toks []Token
	pos  int
}

func (p *stmtParser) peek() Token {
	if p.pos >= len(p.toks) {
		return Token{Kind: TokEOF}
	}
	return p.toks[p.pos]
}

func (p *stmtParser) peekAt(off int) Token {
	if p.pos+off >= len(p.toks) {
		return Token{Kind: TokEOF}
	}
	return p.toks[p.pos+off]
}

func (p *stmtParser) advance() Token {
	t := p.peek()
	if p.pos < len(p.toks) {
		p.pos++
	}
	return t
}

func (p *stmtParser) parseTopLevel() []*JSNode {
	var out []*JSNode
	for p.peek().Kind != TokEOF {
		if p.peek().Kind == TokDelim && p.peek().Lit == ";" {
			p.advance()
			continue
		}
		n := p.parseStmt()
		if n != nil {
			out = append(out, n)
		}
	}
	return out
}

func (p *stmtParser) parseBlockBody() []*JSNode {
	if p.peek().Kind == TokDelim && p.peek().Lit == "{" {
		p.advance()
	}
	var out []*JSNode
	for p.peek().Kind != TokEOF {
		if p.peek().Kind == TokDelim && p.peek().Lit == "}" {
			p.advance()
			break
		}
		if p.peek().Kind == TokDelim && p.peek().Lit == ";" {
			p.advance()
			continue
		}
		n := p.parseStmt()
		if n != nil {
			out = append(out, n)
		}
	}
	return out
}

func (p *stmtParser) parseStmt() *JSNode {
	t := p.peek()
	if t.Kind == TokEOF {
		return nil
	}

	// Labeled statement: `ident : stmt`
	if t.Kind == TokIdent && p.peekAt(1).Kind == TokDelim && p.peekAt(1).Lit == ":" {
		lbl := p.advance().Lit
		p.advance() // ':'
		inner := p.parseStmt()
		if inner != nil {
			inner.Label = lbl
		}
		return inner
	}

	// Standalone block `{ ... }`
	if t.Kind == TokDelim && t.Lit == "{" {
		return &JSNode{
			Kind:      NodeBlock,
			StmtKind:  JSStmtControl,
			HasBraces: true,
			Body:      p.parseBlockBody(),
		}
	}

	// Directive prologue: `'use strict';` or `"use strict";`
	if t.Kind == TokString && (t.RawContent == "use strict") &&
		(p.peekAt(1).Kind == TokDelim && p.peekAt(1).Lit == ";" || p.peekAt(1).HadNewlineBefore || (p.peekAt(1).Kind == TokDelim && p.peekAt(1).Lit == "}") || p.peekAt(1).Kind == TokEOF) {
		tok := p.advance()
		if p.peek().Kind == TokDelim && p.peek().Lit == ";" {
			p.advance()
		}
		return &JSNode{
			Kind:     NodeRawStmt,
			StmtKind: JSStmtDirective,
			Tokens:   []Token{tok},
		}
	}

	if t.Kind == TokKeyword {
		switch t.Lit {
		case "import":
			// Only an import declaration if NOT `import(` or `import.`
			nxt := p.peekAt(1)
			if !(nxt.Kind == TokDelim && nxt.Lit == "(") && !(nxt.Kind == TokOp && nxt.Lit == ".") {
				toks := p.readSimpleStmtTokens(true)
				return &JSNode{Kind: NodeRawStmt, StmtKind: JSStmtImport, Tokens: toks}
			}
		case "export":
			return p.parseExportStmt()
		case "if":
			return p.parseIfStmt()
		case "for", "while", "with":
			return p.parseParenControlStmt()
		case "do":
			return p.parseDoWhileStmt()
		case "switch":
			return p.parseSwitchStmt()
		case "try":
			return p.parseTryStmt()
		case "function":
			return p.parseFunctionOrClassStmt()
		case "class":
			return p.parseFunctionOrClassStmt()
		case "const", "let", "var":
			toks := p.readSimpleStmtTokens(false)
			return &JSNode{Kind: NodeRawStmt, StmtKind: JSStmtDecl, Tokens: toks}
		}
	}

	// `async function ...`
	if t.Kind == TokIdent && t.Lit == "async" && !p.peekAt(1).HadNewlineBefore && p.peekAt(1).Kind == TokKeyword && p.peekAt(1).Lit == "function" {
		return p.parseFunctionOrClassStmt()
	}

	toks := p.readSimpleStmtTokens(false)
	return &JSNode{Kind: NodeRawStmt, StmtKind: JSStmtExpr, Tokens: toks}
}

func (p *stmtParser) parseExportStmt() *JSNode {
	// `export default function/class` or `export [async] function/class` or `export ... ;`
	start := p.pos
	p.advance() // 'export'
	if p.peek().Kind == TokKeyword && p.peek().Lit == "default" {
		p.advance()
	}
	if p.peek().Kind == TokIdent && p.peek().Lit == "async" && p.peekAt(1).Kind == TokKeyword && p.peekAt(1).Lit == "function" {
		p.advance()
	}
	if p.peek().Kind == TokKeyword && (p.peek().Lit == "function" || p.peek().Lit == "class") {
		// Read until matching '{ ... }' of function or class body!
		toks := p.readUntilAfterBracedBody(start)
		return &JSNode{Kind: NodeRawStmt, StmtKind: JSStmtExport, Tokens: toks}
	}
	p.pos = start
	toks := p.readSimpleStmtTokens(true)
	return &JSNode{Kind: NodeRawStmt, StmtKind: JSStmtExport, Tokens: toks}
}

func (p *stmtParser) parseFunctionOrClassStmt() *JSNode {
	start := p.pos
	toks := p.readUntilAfterBracedBody(start)
	return &JSNode{Kind: NodeRawStmt, StmtKind: JSStmtDecl, Tokens: toks}
}

func (p *stmtParser) readUntilAfterBracedBody(start int) []Token {
	parenDepth := 0
	for p.peek().Kind != TokEOF {
		t := p.peek()
		if t.Kind == TokDelim {
			switch t.Lit {
			case "(", "[":
				parenDepth++
			case ")", "]":
				if parenDepth > 0 {
					parenDepth--
				}
			case "{":
				if parenDepth == 0 {
					// Consume matching {...}
					braceDepth := 0
					for p.peek().Kind != TokEOF {
						bt := p.advance()
						if bt.Kind == TokDelim && bt.Lit == "{" {
							braceDepth++
						} else if bt.Kind == TokDelim && bt.Lit == "}" {
							braceDepth--
							if braceDepth == 0 {
								return p.toks[start:p.pos]
							}
						}
					}
					return p.toks[start:p.pos]
				}
			}
		}
		p.advance()
	}
	return p.toks[start:p.pos]
}

func (p *stmtParser) parseIfStmt() *JSNode {
	kw := p.advance() // 'if'
	cond := p.readParenGroup()
	var body []*JSNode
	hasBraces := false
	if p.peek().Kind == TokDelim && p.peek().Lit == "{" {
		hasBraces = true
		body = p.parseBlockBody()
	} else {
		if s := p.parseStmt(); s != nil {
			body = []*JSNode{s}
		}
	}
	var elseNode *JSNode
	if p.peek().Kind == TokKeyword && p.peek().Lit == "else" {
		p.advance() // 'else'
		if p.peek().Kind == TokKeyword && p.peek().Lit == "if" {
			elseNode = p.parseIfStmt()
		} else if p.peek().Kind == TokDelim && p.peek().Lit == "{" {
			elseNode = &JSNode{Kind: NodeBlock, StmtKind: JSStmtControl, HasBraces: true, Body: p.parseBlockBody()}
		} else {
			if s := p.parseStmt(); s != nil {
				elseNode = &JSNode{Kind: NodeBlock, StmtKind: JSStmtControl, HasBraces: false, Body: []*JSNode{s}}
			}
		}
	}
	return &JSNode{
		Kind:      NodeIf,
		StmtKind:  JSStmtControl,
		Tokens:    []Token{kw},
		CondToks:  cond,
		Body:      body,
		HasBraces: hasBraces,
		ElseNode:  elseNode,
	}
}

func (p *stmtParser) parseParenControlStmt() *JSNode {
	var prefix []Token
	kw := p.advance() // for / while / with
	prefix = append(prefix, kw)
	// `for await (...)`
	if kw.Lit == "for" && p.peek().Kind == TokKeyword && p.peek().Lit == "await" {
		prefix = append(prefix, p.advance())
	}
	cond := p.readParenGroup()
	var body []*JSNode
	hasBraces := false
	if p.peek().Kind == TokDelim && p.peek().Lit == "{" {
		hasBraces = true
		body = p.parseBlockBody()
	} else if p.peek().Kind == TokDelim && p.peek().Lit == ";" {
		p.advance()
		hasBraces = true
	} else {
		if s := p.parseStmt(); s != nil {
			body = []*JSNode{s}
		}
	}
	return &JSNode{
		Kind:      NodeControl,
		StmtKind:  JSStmtControl,
		Tokens:    prefix,
		CondToks:  cond,
		Body:      body,
		HasBraces: hasBraces,
	}
}

func (p *stmtParser) parseDoWhileStmt() *JSNode {
	kw := p.advance() // 'do'
	var body []*JSNode
	hasBraces := false
	if p.peek().Kind == TokDelim && p.peek().Lit == "{" {
		hasBraces = true
		body = p.parseBlockBody()
	} else {
		if s := p.parseStmt(); s != nil {
			body = []*JSNode{s}
		}
	}
	var post []Token
	if p.peek().Kind == TokKeyword && p.peek().Lit == "while" {
		post = append(post, p.advance())
		post = append(post, p.readParenGroup()...)
	}
	if p.peek().Kind == TokDelim && p.peek().Lit == ";" {
		p.advance()
	}
	return &JSNode{
		Kind:      NodeControl,
		StmtKind:  JSStmtControl,
		Tokens:    []Token{kw},
		Body:      body,
		HasBraces: hasBraces,
		PostToks:  post,
	}
}

func (p *stmtParser) parseSwitchStmt() *JSNode {
	kw := p.advance() // 'switch'
	cond := p.readParenGroup()
	var cases []SwitchCase
	if p.peek().Kind == TokDelim && p.peek().Lit == "{" {
		p.advance() // '{'
		for p.peek().Kind != TokEOF {
			if p.peek().Kind == TokDelim && p.peek().Lit == "}" {
				p.advance()
				break
			}
			if p.peek().Kind == TokKeyword && (p.peek().Lit == "case" || p.peek().Lit == "default") {
				isDef := p.peek().Lit == "default"
				p.advance()
				var exprToks []Token
				if !isDef {
					depth := 0
					for p.peek().Kind != TokEOF {
						t := p.advance()
						if t.Kind == TokDelim {
							switch t.Lit {
							case "(", "[", "{":
								depth++
							case ")", "]", "}":
								if depth > 0 {
									depth--
								}
							case ":":
								if depth == 0 {
									goto doneCaseHeader
								}
							}
						}
						exprToks = append(exprToks, t)
					}
				} else if p.peek().Kind == TokDelim && p.peek().Lit == ":" {
					p.advance()
				}
			doneCaseHeader:
				var body []*JSNode
				for p.peek().Kind != TokEOF {
					if p.peek().Kind == TokDelim && p.peek().Lit == "}" {
						break
					}
					if p.peek().Kind == TokKeyword && (p.peek().Lit == "case" || p.peek().Lit == "default") {
						break
					}
					if p.peek().Kind == TokDelim && p.peek().Lit == ";" {
						p.advance()
						continue
					}
					if s := p.parseStmt(); s != nil {
						body = append(body, s)
					}
				}
				cases = append(cases, SwitchCase{
					IsDefault: isDef,
					ExprToks:  exprToks,
					Body:      body,
				})
				continue
			}
			p.advance()
		}
	}
	return &JSNode{
		Kind:        NodeControl,
		StmtKind:    JSStmtControl,
		Tokens:      []Token{kw},
		CondToks:    cond,
		SwitchCases: cases,
		IsSwitch:    true,
		HasBraces:   true,
	}
}

func (p *stmtParser) parseTryStmt() *JSNode {
	// Parse `try { ... } [catch [(e)] { ... }] [finally { ... }]`
	// Pack as NodeControl sequence using ElseNode chain for catch/finally!
	tryKw := p.advance()
	tryBody := p.parseBlockBody()
	root := &JSNode{
		Kind:      NodeControl,
		StmtKind:  JSStmtControl,
		Tokens:    []Token{tryKw},
		Body:      tryBody,
		HasBraces: true,
	}
	cur := root
	if p.peek().Kind == TokKeyword && p.peek().Lit == "catch" {
		catchKw := p.advance()
		var catchCond []Token
		if p.peek().Kind == TokDelim && p.peek().Lit == "(" {
			catchCond = p.readParenGroup()
		}
		catchBody := p.parseBlockBody()
		cNode := &JSNode{
			Kind:      NodeControl,
			StmtKind:  JSStmtControl,
			Tokens:    []Token{catchKw},
			CondToks:  catchCond,
			Body:      catchBody,
			HasBraces: true,
		}
		cur.ElseNode = cNode
		cur = cNode
	}
	if p.peek().Kind == TokKeyword && p.peek().Lit == "finally" {
		finKw := p.advance()
		finBody := p.parseBlockBody()
		cur.ElseNode = &JSNode{
			Kind:      NodeControl,
			StmtKind:  JSStmtControl,
			Tokens:    []Token{finKw},
			Body:      finBody,
			HasBraces: true,
		}
	}
	return root
}

func (p *stmtParser) readParenGroup() []Token {
	if p.peek().Kind != TokDelim || p.peek().Lit != "(" {
		return nil
	}
	depth := 0
	var out []Token
	for p.peek().Kind != TokEOF {
		t := p.advance()
		out = append(out, t)
		if t.Kind == TokDelim && t.Lit == "(" {
			depth++
		} else if t.Kind == TokDelim && t.Lit == ")" {
			depth--
			if depth == 0 {
				break
			}
		}
	}
	return out
}

func (p *stmtParser) readSimpleStmtTokens(isImportExport bool) []Token {
	var out []Token
	depth := 0
	for p.peek().Kind != TokEOF {
		t := p.peek()
		if depth == 0 {
			if t.Kind == TokDelim && t.Lit == ";" {
				p.advance()
				break
			}
			if t.Kind == TokDelim && t.Lit == "}" {
				break
			}
			if len(out) > 0 && t.HadNewlineBefore {
				prev := out[len(out)-1]
				if isImportExport {
					if prev.Kind == TokString || (prev.Kind == TokDelim && prev.Lit == "}") {
						break
					}
				} else if shouldInsertASI(prev, t) {
					break
				}
			}
		}
		tok := p.advance()
		out = append(out, tok)
		if tok.Kind == TokDelim {
			switch tok.Lit {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				if depth > 0 {
					depth--
				}
			}
		}
	}
	return out
}

func shouldInsertASI(prev, next Token) bool {
	// Restricted productions: return, throw, break, continue, debugger
	if prev.Kind == TokKeyword {
		switch prev.Lit {
		case "return", "throw", "break", "continue", "debugger":
			return true
		}
	}
	// Restricted postfix ++ / --
	if next.Kind == TokOp && (next.Lit == "++" || next.Lit == "--") {
		return true
	}
	// Can `prev` end a statement?
	canEnd := false
	switch prev.Kind {
	case TokIdent, TokNumber, TokString, TokRegex, TokTemplate, TokPrivateIdent:
		canEnd = true
	case TokKeyword:
		switch prev.Lit {
		case "this", "super", "true", "false", "null":
			canEnd = true
		}
	case TokOp:
		canEnd = prev.Lit == "++" || prev.Lit == "--"
	case TokDelim:
		canEnd = prev.Lit == ")" || prev.Lit == "]" || prev.Lit == "}"
	}
	if !canEnd {
		return false
	}

	// If `next` can continue an expression across a newline, do NOT break.
	if next.Kind == TokDelim {
		switch next.Lit {
		case "(", "[", ",", ":", ";", ")":
			return false
		}
	}
	if next.Kind == TokOp {
		switch next.Lit {
		case ".", "?.", "?", "=>", "+", "-", "*", "/", "%", "**",
			"==", "!=", "===", "!==", "<", ">", "<=", ">=",
			"&&", "||", "??", "&", "|", "^", "<<", ">>", ">>>",
			"=", "+=", "-=", "*=", "/=", "%=", "**=", "&&=", "||=", "??=", "&=", "|=", "^=", "<<=", ">>=", ">>>=":
			return false
		}
	}
	if next.Kind == TokTemplate {
		return false
	}
	if next.Kind == TokKeyword {
		switch next.Lit {
		case "in", "instanceof", "else", "catch", "finally", "while":
			return false
		}
	}
	return true
}

func findMatchingJSBracket(toks []Token, openIdx int) int {
	depth := 0
	for i := openIdx; i < len(toks); i++ {
		if toks[i].Kind == TokDelim {
			switch toks[i].Lit {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				depth--
				if depth == 0 {
					return i
				}
			}
		}
	}
	return -1
}

func extractVarDeclBindings(toks []Token) []string {
	var names []string
	// Split top-level declarators by ','
	depth := 0
	start := 0
	for i := 0; i <= len(toks); i++ {
		if i == len(toks) || (depth == 0 && toks[i].Kind == TokDelim && toks[i].Lit == ",") {
			if i > start {
				names = append(names, extractOneDeclaratorBindings(toks[start:i])...)
			}
			start = i + 1
			continue
		}
		if toks[i].Kind == TokDelim {
			switch toks[i].Lit {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				if depth > 0 {
					depth--
				}
			}
		}
	}
	return names
}

func extractOneDeclaratorBindings(decl []Token) []string {
	// Everything before top-level '=' (if present) is the binding pattern!
	eqIdx := len(decl)
	depth := 0
	for i, t := range decl {
		if t.Kind == TokDelim {
			switch t.Lit {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				if depth > 0 {
					depth--
				}
			}
		} else if depth == 0 && t.Kind == TokOp && t.Lit == "=" {
			eqIdx = i
			break
		}
	}
	return extractPatternBindings(decl[:eqIdx])
}

func extractPatternBindings(pat []Token) []string {
	var names []string
	if len(pat) == 0 {
		return nil
	}
	i := 0
	if pat[0].Kind == TokOp && pat[0].Lit == "..." {
		i = 1
	}
	if i >= len(pat) {
		return nil
	}
	if pat[i].Kind == TokIdent {
		return []string{pat[i].Lit}
	}
	if pat[i].Kind == TokDelim && pat[i].Lit == "[" {
		end := findMatchingJSBracket(pat, i)
		if end > i {
			for _, elem := range splitJSTopCommas(pat[i+1 : end]) {
				subPat := stripDefaultVal(elem)
				names = append(names, extractPatternBindings(subPat)...)
			}
		}
		return names
	}
	if pat[i].Kind == TokDelim && pat[i].Lit == "{" {
		end := findMatchingJSBracket(pat, i)
		if end > i {
			for _, prop := range splitJSTopCommas(pat[i+1 : end]) {
				if len(prop) == 0 {
					continue
				}
				if prop[0].Kind == TokOp && prop[0].Lit == "..." {
					names = append(names, extractPatternBindings(prop[1:])...)
					continue
				}
				// Look for top-level ':' (`key: bindingPat = def`)
				colon := findJSTopDelim(prop, ":")
				if colon >= 0 {
					subPat := stripDefaultVal(prop[colon+1:])
					names = append(names, extractPatternBindings(subPat)...)
				} else {
					subPat := stripDefaultVal(prop)
					names = append(names, extractPatternBindings(subPat)...)
				}
			}
		}
		return names
	}
	return nil
}

func splitJSTopCommas(toks []Token) [][]Token {
	var out [][]Token
	depth := 0
	start := 0
	for i, t := range toks {
		if t.Kind == TokDelim {
			switch t.Lit {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				if depth > 0 {
					depth--
				}
			case ",":
				if depth == 0 {
					out = append(out, toks[start:i])
					start = i + 1
				}
			}
		}
	}
	if start < len(toks) {
		out = append(out, toks[start:])
	}
	return out
}

func findJSTopDelim(toks []Token, lit string) int {
	depth := 0
	for i, t := range toks {
		if t.Kind == TokDelim {
			switch t.Lit {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				if depth > 0 {
					depth--
				}
			}
			if depth == 0 && t.Lit == lit {
				return i
			}
		}
	}
	return -1
}

func stripDefaultVal(toks []Token) []Token {
	depth := 0
	for i, t := range toks {
		if t.Kind == TokDelim {
			switch t.Lit {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				if depth > 0 {
					depth--
				}
			}
		} else if depth == 0 && t.Kind == TokOp && t.Lit == "=" {
			return toks[:i]
		}
	}
	return toks
}

func decodeJSStringContent(raw string) string {
	var sb strings.Builder
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\\' && i+1 < len(raw) {
			i++
			switch raw[i] {
			case 'n':
				sb.WriteByte('\n')
			case 'r':
				sb.WriteByte('\r')
			case 't':
				sb.WriteByte('\t')
			case '\\':
				sb.WriteByte('\\')
			case '\'':
				sb.WriteByte('\'')
			case '"':
				sb.WriteByte('"')
			default:
				sb.WriteByte(raw[i])
			}
			continue
		}
		sb.WriteByte(raw[i])
	}
	return sb.String()
}
