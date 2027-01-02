package javascript

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"fuckstyle/internal/license"
	"fuckstyle/internal/obf"
)

// Transformer implements obf.Transformer for JavaScript (CommonJS & ESM).
type Transformer struct{}

// New creates a new JavaScript obf.Transformer.
func New() obf.Transformer {
	return &Transformer{}
}

func (t *Transformer) Language() obf.Language {
	return obf.LangJavaScript
}

func (t *Transformer) Extensions() []string {
	return []string{".js", ".mjs", ".cjs"}
}

func (t *Transformer) CollectExports(src []byte, relPath string, ctx *obf.SymbolContext) error {
	if ctx == nil {
		return nil
	}
	lr, err := Lex(src)
	if err != nil {
		return fmt.Errorf("lex %s: %w", relPath, err)
	}
	collectJSExports(lr.Tokens, relPath, ctx)
	return nil
}

func (t *Transformer) Transform(src []byte, opts obf.TransformOptions, ctx *obf.SymbolContext) ([]byte, error) {
	if ctx == nil {
		ctx = obf.NewSymbolContext(opts.Seed)
	}
	ctx.EnsureInitialized()
	if opts.Seed != "" && ctx.Seed == "" {
		ctx.Seed = opts.Seed
	}

	lr, err := Lex(src)
	if err != nil {
		return nil, fmt.Errorf("lex %s: %w", opts.RelPath, err)
	}
	p := &stmtParser{toks: lr.Tokens}
	nodes := p.parseTopLevel()
	res := analyzeJSModule(nodes, opts.RelPath, ctx)

	em := &jsEmitter{
		opts:    opts,
		ctx:     ctx,
		res:     res,
		seed:    firstNonEmpty(opts.Seed, ctx.Seed, "fuckstyle-js"),
		relPath: obf.NormalizeRelPath(opts.RelPath),
	}
	out := em.emitProgram(lr.Shebang, nodes)
	return []byte(out), nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

type jsEmitter struct {
	opts     obf.TransformOptions
	ctx      *obf.SymbolContext
	res      *analysisResult
	seed     string
	relPath  string
	blockSeq int
	litSeq   int
	buf      strings.Builder
}

func (e *jsEmitter) emitProgram(shebang string, nodes []*JSNode) string {
	if shebang != "" {
		e.buf.WriteString(shebang)
		e.buf.WriteByte('\n')
	}
	if e.opts.IncludeLicense {
		e.buf.WriteString(license.HeaderForLanguage("javascript"))
		e.buf.WriteByte('\n')
	}
	e.emitNodeList(nodes, true)
	e.buf.WriteByte('\n')
	return e.buf.String()
}

func (e *jsEmitter) nextBlockSeed(tag string) uint64 {
	e.blockSeq++
	h := sha256.New()
	_, _ = h.Write([]byte(e.seed))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(e.relPath))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(tag))
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(e.blockSeq))
	_, _ = h.Write(b[:])
	sum := h.Sum(nil)
	return binary.BigEndian.Uint64(sum[:8])
}

func (e *jsEmitter) emitNodeList(nodes []*JSNode, isTopLevel bool) {
	injectedDead := false
	startIdx := 0
	// Keep leading directive prologue (`'use strict';`) first before any opaque CF!
	for startIdx < len(nodes) && nodes[startIdx] != nil && nodes[startIdx].StmtKind == JSStmtDirective {
		e.emitNode(nodes[startIdx])
		startIdx++
	}

	// Skip past top-level `import` declarations before inserting any opaque block
	// (keeps ESM static imports clean and at module top).
	if isTopLevel {
		for startIdx < len(nodes) && nodes[startIdx] != nil && nodes[startIdx].StmtKind == JSStmtImport {
			e.emitNode(nodes[startIdx])
			startIdx++
		}
	}

	for i := startIdx; i < len(nodes); i++ {
		n := nodes[i]
		if n == nil {
			continue
		}
		if e.opts.OpaqueControlFlow && !injectedDead && n.StmtKind != JSStmtImport && n.StmtKind != JSStmtExport {
			if n.StmtKind == JSStmtExpr && n.Label == "" {
				e.emitOpaqueWrappedNode(n)
				injectedDead = true
				continue
			}
			e.emitOpaqueDeadBlock()
			injectedDead = true
		}
		e.emitNode(n)
	}

	if e.opts.OpaqueControlFlow && !injectedDead {
		e.emitOpaqueDeadBlock()
	}
}

func (e *jsEmitter) emitOpaqueDeadBlock() {
	k1 := uint32(e.nextBlockSeed("dead_k1")&0x3fffffff) | 0x1001
	k2 := k1 ^ uint32((e.nextBlockSeed("dead_diff")%0x7fe)+1)
	decoy1 := obf.FreshDecoyIdent(e.ctx, "js:"+e.res.relPath, "decoy")
	decoy2 := obf.FreshDecoyIdent(e.ctx, "js:"+e.res.relPath, "decoy")
	if e.opts.Aggressive {
		decoy1 = encodeJSIdentUnicode(decoy1)
		decoy2 = encodeJSIdentUnicode(decoy2)
	}
	v1 := uint32(e.nextBlockSeed("dead_v1")&0x3fffffff) | 0x11
	v2 := uint32(e.nextBlockSeed("dead_v2")&0x3fffffff) | 0x22
	fmt.Fprintf(&e.buf, "if(((0x%x^0x%x)===0)){let %s=((0x%x^0x%x));const %s=%s^0x%x;}", k1, k2, decoy1, v1, v2, decoy2, decoy1, v1)
}

func (e *jsEmitter) emitOpaqueWrappedNode(n *JSNode) {
	k1 := uint32(e.nextBlockSeed("true_k1")&0x3fffffff) | 0x1001
	decoy := obf.FreshDecoyIdent(e.ctx, "js:"+e.res.relPath, "decoy")
	if e.opts.Aggressive {
		decoy = encodeJSIdentUnicode(decoy)
	}
	v1 := uint32(e.nextBlockSeed("true_v1")&0x3fffffff) | 0x33
	v2 := uint32(e.nextBlockSeed("true_v2")&0x3fffffff) | 0x77
	fmt.Fprintf(&e.buf, "if(((0x%x^0x%x)===0)){", k1, k1)
	e.emitNode(n)
	fmt.Fprintf(&e.buf, "}else{const %s=((0x%x^0x%x));}", decoy, v1, v2)
}

func (e *jsEmitter) emitNode(n *JSNode) {
	if n == nil {
		return
	}
	if n.Label != "" {
		lbl := n.Label
		if rep, ok := e.res.labelRewrite[n]; ok && rep != "" {
			lbl = rep
		}
		e.buf.WriteString(lbl)
		e.buf.WriteByte(':')
	}

	switch n.Kind {
	case NodeRawStmt:
		s := e.formatTokens(n.Tokens)
		e.buf.WriteString(s)
		if needsTrailingSemicolon(n) {
			e.buf.WriteByte(';')
		}

	case NodeBlock:
		e.buf.WriteByte('{')
		e.emitNodeList(n.Body, false)
		e.buf.WriteByte('}')

	case NodeIf:
		e.buf.WriteString("if")
		e.buf.WriteString(e.formatTokens(n.CondToks))
		e.buf.WriteByte('{')
		e.emitNodeList(n.Body, false)
		e.buf.WriteByte('}')
		if n.ElseNode != nil {
			e.buf.WriteString("else")
			if n.ElseNode.Kind == NodeIf {
				e.buf.WriteByte(' ')
				e.emitNode(n.ElseNode)
			} else {
				e.buf.WriteByte('{')
				e.emitNodeList(n.ElseNode.Body, false)
				e.buf.WriteByte('}')
			}
		}

	case NodeControl:
		if n.IsSwitch {
			e.buf.WriteString("switch")
			e.buf.WriteString(e.formatTokens(n.CondToks))
			e.buf.WriteByte('{')
			for _, sc := range n.SwitchCases {
				if sc.IsDefault {
					e.buf.WriteString("default:")
				} else {
					e.buf.WriteString("case")
					exprStr := e.formatTokens(sc.ExprToks)
					if exprStr != "" {
						if isJSWordRune(rune(exprStr[0])) || exprStr[0] == '\\' {
							e.buf.WriteByte(' ')
						}
						e.buf.WriteString(exprStr)
					}
					e.buf.WriteByte(':')
				}
				e.emitNodeList(sc.Body, false)
			}
			e.buf.WriteByte('}')
			return
		}
		// `do { ... } while (cond);`
		if len(n.Tokens) > 0 && n.Tokens[0].Lit == "do" {
			e.buf.WriteString("do{")
			e.emitNodeList(n.Body, false)
			e.buf.WriteByte('}')
			if len(n.PostToks) > 0 {
				e.buf.WriteString(e.formatTokens(n.PostToks))
			}
			e.buf.WriteByte(';')
			return
		}
		// `try` / `catch` / `finally` / `for` / `while` / `with`
		e.buf.WriteString(e.formatTokens(n.Tokens))
		if len(n.CondToks) > 0 {
			e.buf.WriteString(e.formatTokens(n.CondToks))
		}
		e.buf.WriteByte('{')
		e.emitNodeList(n.Body, false)
		e.buf.WriteByte('}')
		if n.ElseNode != nil {
			e.emitNode(n.ElseNode)
		}
	}
}

func needsTrailingSemicolon(n *JSNode) bool {
	if len(n.Tokens) == 0 {
		return false
	}
	last := n.Tokens[len(n.Tokens)-1]
	// Function/class declarations ending with '}' don't need ';', while `const x = {}` DOES!
	if n.StmtKind == JSStmtDecl {
		if n.Tokens[0].Kind == TokKeyword && (n.Tokens[0].Lit == "function" || n.Tokens[0].Lit == "class") {
			return false
		}
		if n.Tokens[0].Kind == TokIdent && n.Tokens[0].Lit == "async" && len(n.Tokens) > 1 && n.Tokens[1].Lit == "function" {
			return false
		}
		return true
	}
	if n.StmtKind == JSStmtExport {
		// `export function ... {}`, `export class ... {}`, `export default function ... {}`
		if last.Kind == TokDelim && last.Lit == "}" {
			for i := 0; i < len(n.Tokens) && i < 4; i++ {
				if n.Tokens[i].Kind == TokKeyword && (n.Tokens[i].Lit == "function" || n.Tokens[i].Lit == "class") {
					return false
				}
			}
		}
		return true
	}
	return true
}

func (e *jsEmitter) formatTokens(toks []Token) string {
	var sb strings.Builder
	var prevTok Token
	var prevLit string
	hasPrev := false

	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if t.Kind == TokDelim && t.Lit == "{" {
			if pb, ok := e.res.parsedBodies[t.Start]; ok {
				// Emit parsed function/method/arrow body with full ASI ';' and opaque CF.
				var bodyBuf strings.Builder
				savedBuf := e.buf
				e.buf = bodyBuf
				e.buf.WriteByte('{')
				e.emitNodeList(pb.Nodes, false)
				e.buf.WriteByte('}')
				rendered := e.buf.String()
				e.buf = savedBuf
				sb.WriteString(rendered)
				// Advance i to matching closing '}' token
				for i+1 < len(toks) && toks[i].Start < pb.EndOffset {
					i++
				}
				prevTok = toks[i]
				prevLit = "}"
				hasPrev = true
				continue
			}
		}
		if (t.Kind == TokOp || t.Kind == TokDelim) && t.Lit == "." && e.opts.Aggressive && e.opts.EncodeLiterals &&
			i+1 < len(toks) && toks[i+1].Kind == TokIdent && !strings.HasPrefix(toks[i+1].Lit, "#") {
			// Rewrite `obj.prop` -> `obj["\uXXXX..."]` (skip `new.target`, `import.meta`, and renamed project properties handled elsewhere? Actually `obj["obfProp"]` works identically for project properties too!)
			if !(hasPrev && (prevTok.Lit == "new" || prevTok.Lit == "import")) {
				nextTok := toks[i+1]
				propName := nextTok.Lit
				if rep, ok := e.res.propKeyRewrite[nextTok.Start]; ok && rep != "" {
					propName = rep
				} else if rep, ok := e.res.renameMap[nextTok.Start]; ok && rep != "" {
					propName = rep
				}
				rendered := "[" + encodeJSStringLiteral(propName) + "]"
				sb.WriteString(rendered)
				prevTok = Token{Kind: TokDelim, Lit: "]"}
				prevLit = "]"
				hasPrev = true
				i++ // consume nextTok
				continue
			}
		}
		rendered := e.renderToken(t)
		if hasPrev && needsJSSpace(prevTok, prevLit, t, rendered) {
			sb.WriteByte(' ')
		}
		sb.WriteString(rendered)
		prevTok = t
		prevLit = rendered
		hasPrev = true
	}
	return sb.String()
}

func (e *jsEmitter) renderToken(t Token) string {
	if exp, ok := e.res.importSpecRewrite[t.Start]; ok {
		return exp
	}
	if exp, ok := e.res.exportSpecRewrite[t.Start]; ok {
		return exp
	}
	if exp, ok := e.res.shorthandExpand[t.Start]; ok {
		return exp
	}
	if se, ok := e.res.shorthandEncode[t.Start]; ok {
		if e.opts.EncodeLiterals {
			return encodeJSStringLiteral(se.OrigKey) + ":" + se.ObfVal
		}
		return se.OrigKey + ":" + se.ObfVal
	}
	if e.res.encodeObjKey[t.Start] && e.opts.EncodeLiterals {
		return encodeJSStringLiteral(t.Lit)
	}
	if rep, ok := e.res.propKeyRewrite[t.Start]; ok {
		return rep
	}

	switch t.Kind {
	case TokIdent:
		name := t.Lit
		if rep, ok := e.res.renameMap[t.Start]; ok && rep != "" {
			name = rep
		}
		if e.opts.Aggressive && !jsContextualIdents[name] {
			return encodeJSIdentUnicode(name)
		}
		return name

	case TokNumber:
		if e.opts.EncodeLiterals && t.IsInt && !e.res.numericKeyToks[t.Start] {
			if expr, ok := e.encodeJSIntXOR(t.Lit, t.Start); ok {
				return expr
			}
		}
		return t.Lit

	case TokString:
		if e.res.directiveToks[t.Start] || !e.opts.EncodeLiterals {
			return t.Lit
		}
		return encodeJSStringUnicode(t.RawContent)

	case TokTemplate:
		return e.renderTemplate(t)

	default:
		return t.Lit
	}
}

func (e *jsEmitter) renderTemplate(t Token) string {
	var sb strings.Builder
	sb.WriteByte('`')
	for _, p := range t.TplParts {
		if !p.IsExpr {
			if t.IsTagged || !e.opts.EncodeLiterals {
				// Tagged template raw segments MUST remain completely untouched!
				sb.WriteString(p.RawText)
			} else {
				sb.WriteString(encodeJSTemplateTextUnicode(p.RawText))
			}
			continue
		}
		sb.WriteString("${")
		sb.WriteString(e.formatTokens(p.ExprTokens))
		sb.WriteByte('}')
	}
	sb.WriteByte('`')
	return sb.String()
}

func (e *jsEmitter) encodeJSIntXOR(lit string, tokStart int) (string, bool) {
	cleaned := strings.ReplaceAll(lit, "_", "")
	val, err := strconv.ParseUint(cleaned, 0, 64)
	if err != nil || val > 0x7FFFFFFF {
		// JS `^` is signed 32-bit! Only encode values in [0, 0x7FFFFFFF] with 31-bit masks.
		return "", false
	}
	e.litSeq++
	h := sha256.New()
	_, _ = h.Write([]byte(e.seed))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(e.relPath))
	var b [16]byte
	binary.BigEndian.PutUint64(b[0:8], uint64(tokStart))
	binary.BigEndian.PutUint64(b[8:16], uint64(e.litSeq))
	_, _ = h.Write(b[:])
	sum := h.Sum(nil)

	k1 := uint64(binary.BigEndian.Uint32(sum[:4])&0x3fffffff) | 0x101
	k2 := val ^ k1
	if e.opts.Aggressive {
		k3 := uint64(binary.BigEndian.Uint32(sum[4:8])&0x3fffffff) | 0x203
		return fmt.Sprintf("((((0x%x^0x%x)+(0x%x^0x%x))))", k1, k2, k3, k3), true
	}
	return fmt.Sprintf("((0x%x^0x%x))", k1, k2), true
}

var jsContextualIdents = map[string]bool{
	"as": true, "async": true, "await": true, "from": true, "get": true,
	"let": true, "meta": true, "of": true, "set": true, "static": true,
	"target": true, "yield": true, "accessor": true, "using": true,
}

func encodeJSIdentUnicode(ident string) string {
	if ident == "" || strings.HasPrefix(ident, "#") {
		return ident
	}
	var sb strings.Builder
	sb.Grow(len(ident) * 6)
	for _, r := range ident {
		if r <= 0x7f {
			fmt.Fprintf(&sb, `\u%04x`, r)
		} else {
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

func encodeJSStringLiteral(s string) string {
	var sb strings.Builder
	sb.WriteByte('"')
	for _, r := range s {
		writeJSUnicodeEscape(&sb, r)
	}
	sb.WriteByte('"')
	return sb.String()
}

func encodeJSStringUnicode(raw string) string {
	runes := decodeJSStringRunes(raw, false)
	var sb strings.Builder
	sb.WriteByte('"')
	for _, r := range runes {
		writeJSUnicodeEscape(&sb, r)
	}
	sb.WriteByte('"')
	return sb.String()
}

func encodeJSTemplateTextUnicode(raw string) string {
	runes := decodeJSStringRunes(raw, true)
	var sb strings.Builder
	for _, r := range runes {
		writeJSUnicodeEscape(&sb, r)
	}
	return sb.String()
}

func writeJSUnicodeEscape(sb *strings.Builder, r rune) {
	if r <= 0xFFFF {
		fmt.Fprintf(sb, `\u%04x`, r)
	} else {
		fmt.Fprintf(sb, `\u{%x}`, r)
	}
}

func decodeJSStringRunes(raw string, isTemplate bool) []rune {
	var out []rune
	i := 0
	for i < len(raw) {
		if isTemplate && raw[i] == '\r' {
			// JS template literals normalize CR and CRLF to LF.
			if i+1 < len(raw) && raw[i+1] == '\n' {
				i += 2
			} else {
				i++
			}
			out = append(out, '\n')
			continue
		}
		if raw[i] == '\\' && i+1 < len(raw) {
			switch raw[i+1] {
			case '\n':
				i += 2
				continue
			case '\r':
				if i+2 < len(raw) && raw[i+2] == '\n' {
					i += 3
				} else {
					i += 2
				}
				continue
			case 'n':
				out = append(out, '\n')
				i += 2
				continue
			case 'r':
				out = append(out, '\r')
				i += 2
				continue
			case 't':
				out = append(out, '\t')
				i += 2
				continue
			case 'b':
				out = append(out, '\b')
				i += 2
				continue
			case 'f':
				out = append(out, '\f')
				i += 2
				continue
			case 'v':
				out = append(out, '\v')
				i += 2
				continue
			case '\\':
				out = append(out, '\\')
				i += 2
				continue
			case '\'':
				out = append(out, '\'')
				i += 2
				continue
			case '"':
				out = append(out, '"')
				i += 2
				continue
			case '`':
				out = append(out, '`')
				i += 2
				continue
			case '$':
				out = append(out, '$')
				i += 2
				continue
			case '0':
				if i+2 >= len(raw) || raw[i+2] < '0' || raw[i+2] > '7' {
					out = append(out, 0)
					i += 2
					continue
				}
			case 'x':
				if i+3 < len(raw) {
					if v, err := strconv.ParseUint(raw[i+2:i+4], 16, 8); err == nil {
						out = append(out, rune(v))
						i += 4
						continue
					}
				}
			case 'u':
				if i+2 < len(raw) && raw[i+2] == '{' {
					if end := strings.IndexByte(raw[i+3:], '}'); end > 0 {
						if v, err := strconv.ParseUint(raw[i+3:i+3+end], 16, 32); err == nil {
							out = append(out, rune(v))
							i += 4 + end
							continue
						}
					}
				} else if i+5 < len(raw) {
					if v, err := strconv.ParseUint(raw[i+2:i+6], 16, 16); err == nil {
						out = append(out, rune(v))
						i += 6
						continue
					}
				}
			}
			// Other escaped char `\c` -> `c`
			r, w := utf8.DecodeRuneInString(raw[i+1:])
			out = append(out, r)
			i += 1 + w
			continue
		}
		r, w := utf8.DecodeRuneInString(raw[i:])
		out = append(out, r)
		i += w
	}
	return out
}

func needsJSSpace(prevTok Token, prevLit string, nextTok Token, nextLit string) bool {
	if prevLit == "" || nextLit == "" {
		return false
	}
	// Keyword expecting regex/operand before `/regex/`
	if prevTok.Kind == TokKeyword && nextTok.Kind == TokRegex {
		return true
	}
	// Unparenthesized integer followed by '.' (`1 .toString()`)
	if prevTok.Kind == TokNumber && prevLit[len(prevLit)-1] != ')' && nextLit == "." {
		return true
	}
	rPrev, _ := utf8.DecodeLastRuneInString(prevLit)
	rNext, _ := utf8.DecodeRuneInString(nextLit)
	if isJSWordRune(rPrev) && (isJSWordRune(rNext) || rNext == '\\') {
		return true
	}
	// Avoid merging operators (`- -`, `+ +`, `/ *`, `< =`, etc.)
	if (rPrev == '+' && rNext == '+') ||
		(rPrev == '-' && rNext == '-') ||
		(rPrev == '/' && (rNext == '/' || rNext == '*')) ||
		(rPrev == '<' && (rNext == '<' || rNext == '=')) ||
		(rPrev == '>' && (rNext == '>' || rNext == '=')) ||
		(rPrev == '=' && (rNext == '=' || rNext == '>')) ||
		(rPrev == '!' && rNext == '=') ||
		(rPrev == '&' && (rNext == '&' || rNext == '=')) ||
		(rPrev == '|' && (rNext == '|' || rNext == '=')) ||
		(rPrev == '?' && (rNext == '?' || rNext == '.')) {
		return true
	}
	return false
}

func isJSWordRune(r rune) bool {
	return r == '_' || r == '$' || unicode.IsLetter(r) || unicode.IsDigit(r)
}
