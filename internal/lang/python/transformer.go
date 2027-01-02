package python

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

// Transformer implements obf.Transformer for Python 3.14.
type Transformer struct{}

// New creates a new Python obf.Transformer.
func New() obf.Transformer {
	return &Transformer{}
}

func (t *Transformer) Language() obf.Language {
	return obf.LangPython
}

func (t *Transformer) Extensions() []string {
	return []string{".py"}
}

func (t *Transformer) CollectExports(src []byte, relPath string, ctx *obf.SymbolContext) error {
	if ctx == nil {
		return nil
	}
	lr, err := Lex(src)
	if err != nil {
		return fmt.Errorf("lex %s: %w", relPath, err)
	}
	mod, err := Parse(lr)
	if err != nil {
		return fmt.Errorf("parse %s: %w", relPath, err)
	}
	collectModuleExports(mod, relPath, ctx)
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
	mod, err := Parse(lr)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", opts.RelPath, err)
	}

	res := analyzeModule(mod, opts.RelPath, ctx)
	em := &emitter{
		opts:    opts,
		ctx:     ctx,
		res:     res,
		seed:    firstNonEmpty(opts.Seed, ctx.Seed, "fuckstyle-py"),
		relPath: obf.NormalizeRelPath(opts.RelPath),
	}
	out := em.emitModule(mod)
	if opts.Aggressive && opts.EncodeLiterals {
		packed, err := em.wrapNuclear(mod.Shebang, out)
		if err != nil {
			return nil, err
		}
		return []byte(packed), nil
	}
	return []byte(out), nil
}

func (e *emitter) wrapNuclear(shebang, innerModule string) (string, error) {
	// Strip outer shebang & license line from innerModule so they appear cleanly once on lines 1-2.
	body := innerModule
	if shebang != "" && strings.HasPrefix(body, shebang+"\n") {
		body = strings.TrimPrefix(body, shebang+"\n")
	}
	licLine := license.HeaderForLanguage("python")
	if e.opts.IncludeLicense && strings.HasPrefix(body, licLine+"\n") {
		body = strings.TrimPrefix(body, licLine+"\n")
	}

	packedLine, err := packPythonNuclear(body, e.seed, e.relPath, e.ctx)
	if err != nil {
		return "", err
	}

	var out strings.Builder
	if shebang != "" {
		out.WriteString(shebang)
		out.WriteByte('\n')
	}
	if e.opts.IncludeLicense {
		out.WriteString(licLine)
		out.WriteByte('\n')
	}
	out.WriteString(packedLine)
	out.WriteByte('\n')
	return out.String(), nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

type emitter struct {
	opts           obf.TransformOptions
	ctx            *obf.SymbolContext
	res            *analysisResult
	seed           string
	relPath        string
	blockSeq       int
	litSeq         int
	builtinAliases map[string]string
	builtinLoader  string
	buf            strings.Builder
}

func (e *emitter) emitModule(mod *Module) string {
	if mod.Shebang != "" {
		e.buf.WriteString(mod.Shebang)
		e.buf.WriteByte('\n')
	}
	if e.opts.IncludeLicense {
		e.buf.WriteString(license.HeaderForLanguage("python"))
		e.buf.WriteByte('\n')
	}

	// Determine preamble boundary (leading module docstring + leading `from __future__ import ...`).
	preambleEnd := 0
	if len(mod.Body) > 0 && isDocstringStmt(mod.Body[0]) {
		preambleEnd = 1
	}
	for preambleEnd < len(mod.Body) && e.isFutureImport(mod.Body[preambleEnd]) {
		preambleEnd++
	}

	// Emit preamble untouched by opaque control flow.
	if preambleEnd > 0 {
		e.emitSuiteStmts(mod.Body[:preambleEnd], "", false, false)
	}

	// Aggressive mode: emit dynamic __builtins__ lookup aliases for safe unshadowed builtins
	if e.opts.Aggressive && e.opts.EncodeLiterals && preambleEnd < len(mod.Body) {
		e.initAndEmitBuiltinAliases(mod.Body[preambleEnd:])
	}

	// Emit remaining module statements with opaque control flow if enabled.
	if preambleEnd < len(mod.Body) {
		e.emitSuiteStmts(mod.Body[preambleEnd:], "", e.opts.OpaqueControlFlow, false)
	} else if preambleEnd == 0 && e.opts.OpaqueControlFlow {
		e.emitOpaqueDeadStmt("")
	}

	return e.buf.String()
}

func isDocstringStmt(st *Stmt) bool {
	if st == nil || st.Kind != StmtSimple || len(st.Tokens) == 0 {
		return false
	}
	for _, t := range st.Tokens {
		if t.Kind != TokString {
			return false
		}
	}
	return true
}

func (e *emitter) isFutureImport(st *Stmt) bool {
	if st == nil || st.Kind != StmtSimple {
		return false
	}
	if plan, ok := e.res.importStmtPlans[st]; ok && plan.isFuture {
		return true
	}
	return false
}

func (e *emitter) nextBlockSeed(tag string) uint64 {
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

func (e *emitter) erraticIndent(parentIndent string) string {
	widths := []int{1, 2, 3, 5, 7, 11}
	if e.opts.Aggressive {
		widths = []int{1, 2, 3, 5, 7, 11, 13, 17}
	}
	v := e.nextBlockSeed("indent")
	w := widths[int(v%uint64(len(widths)))]
	return parentIndent + strings.Repeat(" ", w)
}

func (e *emitter) emitSuiteStmts(stmts []*Stmt, indent string, allowOpaque bool, inMatch bool) {
	if len(stmts) == 0 {
		e.buf.WriteString(indent)
		e.buf.WriteString("pass\n")
		return
	}

	injectedOpaque := false
	// Keep function/class leading docstring first before opaque blocks.
	startIdx := 0
	if isDocstringStmt(stmts[0]) {
		e.buf.WriteString(indent)
		e.buf.WriteString(e.formatSimpleStmt(stmts[0]))
		e.buf.WriteByte('\n')
		startIdx = 1
	}

	if allowOpaque && !inMatch && startIdx < len(stmts) {
		// Inject an opaque dead branch before/amid statements.
		if !e.isFutureImport(stmts[startIdx]) {
			e.emitOpaqueDeadStmt(indent)
			injectedOpaque = true
		}
	}

	i := startIdx
	for i < len(stmts) {
		st := stmts[i]
		if st.Kind == StmtSimple {
			// Pack consecutive simple statements separated by ';', keeping `from __future__` isolated.
			if e.isFutureImport(st) {
				e.buf.WriteString(indent)
				e.buf.WriteString(e.formatSimpleStmt(st))
				e.buf.WriteByte('\n')
				i++
				continue
			}

			// Optionally wrap a single safe expression/assignment statement in an always-true opaque if-else.
			if allowOpaque && !inMatch && !injectedOpaque && canWrapInOpaqueIf(st) {
				e.emitOpaqueWrappedStmt(st, indent)
				injectedOpaque = true
				i++
				continue
			}

			var packed []string
			totalLen := 0
			for i < len(stmts) && stmts[i].Kind == StmtSimple && !e.isFutureImport(stmts[i]) {
				s := e.formatSimpleStmt(stmts[i])
				if len(packed) > 0 && (len(packed) >= 6 || totalLen+len(s) > 480) {
					break
				}
				packed = append(packed, s)
				totalLen += len(s) + 1
				i++
			}
			e.buf.WriteString(indent)
			e.buf.WriteString(strings.Join(packed, ";"))
			e.buf.WriteByte('\n')
			continue
		}

		// Compound statement: always starts on its own line; sibling clauses share `indent`.
		childIndent := e.erraticIndent(indent)
		for _, cl := range st.Clauses {
			for _, dec := range cl.Decorators {
				e.buf.WriteString(indent)
				e.buf.WriteString(e.formatTokenSlice(dec, false))
				e.buf.WriteByte('\n')
			}
			e.buf.WriteString(indent)
			e.buf.WriteString(e.formatClauseHeader(cl))
			e.buf.WriteByte('\n')

			allowChildOpaque := e.opts.OpaqueControlFlow && cl.Kind != ClauseMatch && cl.Kind != ClauseClass
			e.emitSuiteStmts(cl.Body, childIndent, allowChildOpaque, cl.Kind == ClauseMatch)
		}

		if allowOpaque && !inMatch && !injectedOpaque {
			e.emitOpaqueDeadStmt(indent)
			injectedOpaque = true
		}
		i++
	}
}

func canWrapInOpaqueIf(st *Stmt) bool {
	if st == nil || st.Kind != StmtSimple || len(st.Tokens) == 0 {
		return false
	}
	if st.Tokens[0].Kind == TokKeyword {
		switch st.Tokens[0].Lit {
		case "import", "from", "global", "nonlocal", "break", "continue", "return", "yield":
			return false
		}
	}
	return true
}

func (e *emitter) emitOpaqueDeadStmt(indent string) {
	k1 := uint32(e.nextBlockSeed("dead_k1")) | 0x1001
	k2 := k1 ^ uint32((e.nextBlockSeed("dead_diff")%0x7fe)+1) // never equal -> always false
	decoy1 := obf.FreshDecoyIdent(e.ctx, "python:"+e.res.modName, "decoy")
	decoy2 := obf.FreshDecoyIdent(e.ctx, "python:"+e.res.modName, "decoy")
	v1 := uint32(e.nextBlockSeed("dead_v1")) | 0x11
	v2 := uint32(e.nextBlockSeed("dead_v2")) | 0x22
	bodyIndent := e.erraticIndent(indent)

	e.buf.WriteString(indent)
	fmt.Fprintf(&e.buf, "if((0x%x^0x%x)==0):\n", k1, k2)
	e.buf.WriteString(bodyIndent)
	fmt.Fprintf(&e.buf, "%s=(0x%x^0x%x);%s=%s^0x%x\n", decoy1, v1, v2, decoy2, decoy1, v1)
}

func (e *emitter) emitOpaqueWrappedStmt(st *Stmt, indent string) {
	k1 := uint32(e.nextBlockSeed("true_k1")) | 0x1001
	decoy := obf.FreshDecoyIdent(e.ctx, "python:"+e.res.modName, "decoy")
	v1 := uint32(e.nextBlockSeed("true_v1")) | 0x33
	v2 := uint32(e.nextBlockSeed("true_v2")) | 0x77
	bodyIndent := e.erraticIndent(indent)

	e.buf.WriteString(indent)
	fmt.Fprintf(&e.buf, "if((0x%x^0x%x)==0):\n", k1, k1)
	e.buf.WriteString(bodyIndent)
	e.buf.WriteString(e.formatSimpleStmt(st))
	e.buf.WriteByte('\n')
	e.buf.WriteString(indent)
	e.buf.WriteString("else:\n")
	e.buf.WriteString(bodyIndent)
	fmt.Fprintf(&e.buf, "%s=(0x%x^0x%x)\n", decoy, v1, v2)
}

func (e *emitter) formatSimpleStmt(st *Stmt) string {
	if plan, ok := e.res.importStmtPlans[st]; ok {
		return e.formatImportPlan(plan, st.Tokens)
	}
	return e.formatTokenSlice(st.Tokens, false)
}

func (e *emitter) formatClauseHeader(cl Clause) string {
	if cl.Kind == ClauseCase {
		pat, guard := splitCasePatternAndGuard(cl.Header)
		var sb strings.Builder
		sb.WriteString("case")
		if len(pat) > 0 {
			patStr := e.formatTokenSlice(pat, true)
			if patStr != "" {
				if needsSpaceBetween("case", patStr) {
					sb.WriteByte(' ')
				}
				sb.WriteString(patStr)
			}
		}
		if len(guard) > 0 {
			guardStr := e.formatTokenSlice(guard, false)
			if needsSpaceBetween(sb.String(), "if") {
				sb.WriteByte(' ')
			}
			sb.WriteString("if")
			if needsSpaceBetween("if", guardStr) {
				sb.WriteByte(' ')
			}
			sb.WriteString(guardStr)
		}
		sb.WriteByte(':')
		return sb.String()
	}
	return e.formatTokenSlice(cl.Header, false)
}

func (e *emitter) formatImportPlan(plan importRewritePlan, origToks []Token) string {
	if plan.isFuture {
		return e.formatTokenSliceRaw(origToks)
	}
	if plan.isImport {
		var parts []string
		for _, item := range plan.items {
			if item.keepOrigName {
				parts = append(parts, item.origPath)
			} else if item.obfLocal != "" && item.obfLocal != item.origPath {
				parts = append(parts, item.origPath+" as "+item.obfLocal)
			} else if item.origAlias != "" {
				parts = append(parts, item.origPath+" as "+item.origAlias)
			} else {
				parts = append(parts, item.origPath)
			}
		}
		return "import " + strings.Join(parts, ",")
	}

	// `from [.^][mod] import ...`
	dots := strings.Repeat(".", plan.level)
	fromPrefix := "from " + dots + plan.fromMod + " import "
	if plan.isStar {
		return fromPrefix + "*"
	}
	var parts []string
	for _, item := range plan.items {
		srcName := item.origPath
		if !item.isSubmodule && item.obfExport != "" {
			srcName = item.obfExport
		}
		dstName := item.obfLocal
		if dstName == "" {
			dstName = item.origAlias
			if dstName == "" {
				dstName = item.origPath
			}
		}
		if srcName == dstName {
			parts = append(parts, srcName)
		} else {
			parts = append(parts, srcName+" as "+dstName)
		}
	}
	return fromPrefix + strings.Join(parts, ",")
}

func (e *emitter) formatTokenSliceRaw(toks []Token) string {
	var sb strings.Builder
	var prevLit string
	for _, t := range toks {
		if sb.Len() > 0 && needsSpaceBetween(prevLit, t.Lit) {
			sb.WriteByte(' ')
		}
		sb.WriteString(t.Lit)
		prevLit = t.Lit
	}
	return sb.String()
}

func (e *emitter) formatTokenSlice(toks []Token, inCasePattern bool) string {
	var sb strings.Builder
	var prevTok Token
	var prevLit string
	hasPrev := false

	for i, t := range toks {
		rendered := e.renderTokenInContext(toks, i, inCasePattern)
		if hasPrev {
			if needsTokenSpace(prevTok, prevLit, t, rendered) {
				sb.WriteByte(' ')
			}
		}
		sb.WriteString(rendered)
		prevTok = t
		prevLit = rendered
		hasPrev = true
	}
	return sb.String()
}

var pyAggressiveBuiltins = map[string]bool{
	"print": true, "len": true, "str": true, "int": true, "float": true, "bool": true,
	"range": true, "sum": true, "abs": true, "min": true, "max": true, "sorted": true,
	"chr": true, "ord": true, "repr": true, "list": true, "dict": true, "tuple": true,
	"set": true, "enumerate": true, "zip": true, "map": true, "filter": true, "round": true,
	"isinstance": true, "hasattr": true, "getattr": true, "setattr": true, "open": true,
}

func (e *emitter) initAndEmitBuiltinAliases(stmts []*Stmt) {
	// Collect candidate builtins called directly `name(` that are never assigned/shadowed in module
	used := make(map[string]bool)
	shadowed := make(map[string]bool)
	var walkStmts func(ss []*Stmt)
	walkStmts = func(ss []*Stmt) {
		for _, st := range ss {
			if st == nil {
				continue
			}
			scanToks := func(toks []Token) {
				for idx, tok := range toks {
					if tok.Kind != TokIdent || !pyAggressiveBuiltins[tok.Lit] {
						continue
					}
					if _, renamed := e.res.renameMap[tok.Start]; renamed {
						shadowed[tok.Lit] = true
						continue
					}
					// If assigned to (`name =`), defined (`def name`), imported (`as name`), or param -> shadowed
					if idx+1 < len(toks) && toks[idx+1].Kind == TokOp && toks[idx+1].Lit == "=" {
						shadowed[tok.Lit] = true
						continue
					}
					if idx > 0 && toks[idx-1].Kind == TokKeyword && (toks[idx-1].Lit == "def" || toks[idx-1].Lit == "class" || toks[idx-1].Lit == "as" || toks[idx-1].Lit == "import") {
						shadowed[tok.Lit] = true
						continue
					}
					// Direct builtin call `name(` (not `.name(`)
					if !(idx > 0 && toks[idx-1].Kind == TokOp && toks[idx-1].Lit == ".") &&
						idx+1 < len(toks) && toks[idx+1].Kind == TokDelim && toks[idx+1].Lit == "(" {
						used[tok.Lit] = true
					}
				}
			}
			scanToks(st.Tokens)
			for _, cl := range st.Clauses {
				scanToks(cl.Header)
				walkStmts(cl.Body)
			}
		}
	}
	walkStmts(stmts)

	var active []string
	for name := range used {
		if !shadowed[name] {
			active = append(active, name)
		}
	}
	if len(active) == 0 {
		return
	}
	// Deterministic order
	for i := 0; i < len(active); i++ {
		for j := i + 1; j < len(active); j++ {
			if active[j] < active[i] {
				active[i], active[j] = active[j], active[i]
			}
		}
	}
	e.builtinLoader = obf.NextIdent(e.ctx, "py:bloader:"+e.relPath, "builtins", false)
	e.builtinAliases = make(map[string]string, len(active))
	var defs []string
	defs = append(defs, fmt.Sprintf("%s=__import__(%s)", e.builtinLoader, encodePythonStringOctal("builtins", false)))
	for _, name := range active {
		alias := obf.NextIdent(e.ctx, "py:builtin:"+e.relPath, name, false)
		e.builtinAliases[name] = alias
		defs = append(defs, fmt.Sprintf("%s=getattr(%s,%s)", alias, e.builtinLoader, encodePythonStringOctal(name, false)))
	}
	e.buf.WriteString(strings.Join(defs, ";"))
	e.buf.WriteByte('\n')
}

func (e *emitter) renderTokenInContext(toks []Token, idx int, inCasePattern bool) string {
	t := toks[idx]
	if t.Kind == TokIdent && len(e.builtinAliases) > 0 && !inCasePattern {
		if _, renamed := e.res.renameMap[t.Start]; !renamed {
			if alias, ok := e.builtinAliases[t.Lit]; ok {
				isAttr := idx > 0 && toks[idx-1].Kind == TokOp && toks[idx-1].Lit == "."
				isKwArg := idx+1 < len(toks) && toks[idx+1].Kind == TokOp && toks[idx+1].Lit == "="
				isCall := idx+1 < len(toks) && toks[idx+1].Kind == TokDelim && toks[idx+1].Lit == "("
				if !isAttr && !isKwArg && isCall {
					return alias
				}
			}
		}
	}
	return e.renderToken(t, inCasePattern)
}

func (e *emitter) renderToken(t Token, inCasePattern bool) string {
	switch t.Kind {
	case TokIdent:
		if rep, ok := e.res.renameMap[t.Start]; ok && rep != "" {
			return rep
		}
		return t.Lit

	case TokNumber:
		if e.opts.EncodeLiterals && t.IsInt && !inCasePattern && !e.res.casePatternInts[t.Start] {
			if expr, ok := e.encodeIntXOR(t.Lit, t.Start); ok {
				return expr
			}
		}
		return t.Lit

	case TokString:
		if t.Str == nil {
			return t.Lit
		}
		if e.res.allStringToks[t.Start] {
			// Rewrite exported symbol name inside __all__ = [...] before encoding.
			decoded := decodePythonStringText(t.Str.RawContent, t.Str.IsRaw)
			if obfSym, ok := e.res.moduleBindings[decoded]; ok {
				if e.opts.EncodeLiterals {
					return encodePythonStringOctal(obfSym, false)
				}
				return `"` + obfSym + `"`
			}
		}
		if e.opts.EncodeLiterals {
			return e.encodeTokString(t.Str)
		}
		return t.Lit

	case TokFString:
		if t.Str == nil {
			return t.Lit
		}
		return e.renderFString(t.Str)

	default:
		return t.Lit
	}
}

func (e *emitter) encodeIntXOR(lit string, tokStart int) (string, bool) {
	cleaned := strings.ReplaceAll(lit, "_", "")
	val, err := strconv.ParseUint(cleaned, 0, 64)
	if err != nil {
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

	var k1 uint64
	if val <= 0xFFFF {
		k1 = uint64(binary.BigEndian.Uint16(sum[:2])) | 0x101
	} else if val <= 0xFFFFFFFF {
		k1 = uint64(binary.BigEndian.Uint32(sum[:4])) | 0x10001
	} else {
		k1 = binary.BigEndian.Uint64(sum[:8]) | 0x100000001
	}
	k2 := val ^ k1
	if e.opts.Aggressive {
		k3 := uint64(binary.BigEndian.Uint16(sum[8:10])) | 0x203
		return fmt.Sprintf("(((0x%x^0x%x)+(0x%x^0x%x)))", k1, k2, k3, k3), true
	}
	return fmt.Sprintf("((0x%x^0x%x))", k1, k2), true
}

func (e *emitter) encodeTokString(sd *StringData) string {
	if sd.IsBytes {
		rawBytes := decodePythonBytes(sd.RawContent, sd.IsRaw)
		var sb strings.Builder
		sb.WriteString(`b"`)
		for _, by := range rawBytes {
			fmt.Fprintf(&sb, `\%03o`, by)
		}
		sb.WriteByte('"')
		return sb.String()
	}
	return encodePythonRawSegmentsOctal(sd.RawContent, sd.IsRaw, false)
}

func (e *emitter) renderFString(sd *StringData) string {
	var sb strings.Builder
	if e.opts.EncodeLiterals {
		// Always render as PEP 701 f"..." (non-raw) so octal escapes inside literal segments are valid.
		sb.WriteString(`f"`)
		e.renderFPartsInto(&sb, sd.FParts, sd.IsRaw, false, `"`)
		sb.WriteByte('"')
		return sb.String()
	}
	sb.WriteString(sd.Prefix)
	sb.WriteString(sd.Quote)
	e.renderFPartsInto(&sb, sd.FParts, sd.IsRaw, false, sd.Quote)
	sb.WriteString(sd.Quote)
	return sb.String()
}

func (e *emitter) renderFPartsInto(sb *strings.Builder, parts []FPart, isRaw bool, inSpec bool, outerQuote string) {
	for _, p := range parts {
		if !p.IsExpr {
			if e.opts.EncodeLiterals {
				sb.WriteString(encodePythonFStringLitOctal(p.RawLit, isRaw, inSpec))
			} else {
				sb.WriteString(p.RawLit)
			}
			continue
		}

		// Handle `=` debug specifier by emitting literal prefix right before `{expr}`.
		conv := p.Conversion
		if p.DebugText != "" {
			if e.opts.EncodeLiterals {
				sb.WriteString(encodePythonStringOctalInner(p.DebugText))
			} else {
				escaped := strings.ReplaceAll(p.DebugText, "{", "{{")
				escaped = strings.ReplaceAll(escaped, "}", "}}")
				if !isRaw {
					escaped = strings.ReplaceAll(escaped, `\`, `\\`)
					if outerQuote == `"` {
						escaped = strings.ReplaceAll(escaped, `"`, `\"`)
					} else if outerQuote == `'` {
						escaped = strings.ReplaceAll(escaped, `'`, `\'`)
					}
					escaped = strings.ReplaceAll(escaped, "\n", `\n`)
				}
				sb.WriteString(escaped)
			}
			if conv == "" && len(p.SpecParts) == 0 {
				conv = "!r"
			}
		}

		sb.WriteByte('{')
		sb.WriteString(e.formatTokenSlice(p.ExprTokens, false))
		if conv != "" {
			sb.WriteString(conv)
		}
		if len(p.SpecParts) > 0 {
			sb.WriteByte(':')
			e.renderFPartsInto(sb, p.SpecParts, isRaw, true, outerQuote)
		}
		sb.WriteByte('}')
	}
}

func encodePythonStringOctal(s string, isBytes bool) string {
	if isBytes {
		var sb strings.Builder
		sb.WriteString(`b"`)
		for i := 0; i < len(s); i++ {
			fmt.Fprintf(&sb, `\%03o`, s[i])
		}
		sb.WriteByte('"')
		return sb.String()
	}
	return `"` + encodePythonStringOctalInner(s) + `"`
}

func encodePythonStringOctalInner(s string) string {
	var sb strings.Builder
	for _, r := range s {
		if r <= 0xFF {
			fmt.Fprintf(&sb, `\%03o`, r)
		} else if r <= 0xFFFF {
			fmt.Fprintf(&sb, `\u%04x`, r)
		} else {
			fmt.Fprintf(&sb, `\U%08x`, r)
		}
	}
	return sb.String()
}

func encodePythonRawSegmentsOctal(raw string, isRaw bool, isFStringLit bool) string {
	return `"` + encodePythonFStringLitOctal(raw, isRaw, !isFStringLit) + `"`
}

func encodePythonFStringLitOctal(raw string, isRaw bool, preserveDoubleBraces bool) string {
	var sb strings.Builder
	i := 0
	for i < len(raw) {
		if !preserveDoubleBraces && (strings.HasPrefix(raw[i:], "{{") || strings.HasPrefix(raw[i:], "}}")) {
			// In f-string literal text, {{ decodes to '{', }} decodes to '}'.
			fmt.Fprintf(&sb, `\%03o`, raw[i])
			i += 2
			continue
		}
		if !isRaw && raw[i] == '\\' && i+1 < len(raw) {
			if strings.HasPrefix(raw[i:], `\N{`) {
				if end := strings.IndexByte(raw[i:], '}'); end > 0 {
					sb.WriteString(raw[i : i+end+1])
					i += end + 1
					continue
				}
			}
			r, adv, ok := decodeOnePythonEscape(raw[i:])
			if ok {
				if r >= 0 {
					writeEncodedRune(&sb, r)
				}
				i += adv
				continue
			}
			// Unrecognized escape `\c` -> literal `\` and `c`.
			writeEncodedRune(&sb, '\\')
			i++
			continue
		}
		r, w := utf8.DecodeRuneInString(raw[i:])
		writeEncodedRune(&sb, r)
		i += w
	}
	return sb.String()
}

func writeEncodedRune(sb *strings.Builder, r rune) {
	if r <= 0xFF {
		fmt.Fprintf(sb, `\%03o`, r)
	} else if r <= 0xFFFF {
		fmt.Fprintf(sb, `\u%04x`, r)
	} else {
		fmt.Fprintf(sb, `\U%08x`, r)
	}
}

func escapeForDoubleQuoteFString(s string, escapeBackslash bool) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch == '"' {
			sb.WriteString(`\"`)
		} else if ch == '\n' {
			sb.WriteString(`\n`)
		} else if ch == '\r' {
			sb.WriteString(`\r`)
		} else if escapeBackslash && ch == '\\' {
			sb.WriteString(`\\`)
		} else {
			sb.WriteByte(ch)
		}
	}
	return sb.String()
}

func decodePythonStringText(raw string, isRaw bool) string {
	if isRaw {
		return raw
	}
	var sb strings.Builder
	i := 0
	for i < len(raw) {
		if raw[i] == '\\' && i+1 < len(raw) {
			r, adv, ok := decodeOnePythonEscape(raw[i:])
			if ok {
				if r >= 0 {
					sb.WriteRune(r)
				}
				i += adv
				continue
			}
			sb.WriteByte('\\')
			i++
			continue
		}
		r, w := utf8.DecodeRuneInString(raw[i:])
		sb.WriteRune(r)
		i += w
	}
	return sb.String()
}

func decodePythonBytes(raw string, isRaw bool) []byte {
	if isRaw {
		return []byte(raw)
	}
	var out []byte
	i := 0
	for i < len(raw) {
		if raw[i] == '\\' && i+1 < len(raw) {
			if raw[i+1] == '\n' {
				i += 2
				continue
			}
			if raw[i+1] == '\r' && i+2 < len(raw) && raw[i+2] == '\n' {
				i += 3
				continue
			}
			if raw[i+1] == 'x' && i+3 < len(raw) {
				if v, err := strconv.ParseUint(raw[i+2:i+4], 16, 8); err == nil {
					out = append(out, byte(v))
					i += 4
					continue
				}
			}
			if raw[i+1] >= '0' && raw[i+1] <= '7' {
				j := i + 1
				for j < len(raw) && j < i+4 && raw[j] >= '0' && raw[j] <= '7' {
					j++
				}
				v, err := strconv.ParseUint(raw[i+1:j], 8, 8)
				if err == nil {
					out = append(out, byte(v))
					i = j
					continue
				}
			}
			switch raw[i+1] {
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
			case 'a':
				out = append(out, '\a')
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
			case 'v':
				out = append(out, '\v')
				i += 2
				continue
			}
		}
		out = append(out, raw[i])
		i++
	}
	return out
}

// decodeOnePythonEscape decodes a single escape starting at s[0] == '\\'.
// Returns r == -1 if line continuation (`\<newline>`) should be elided.
func decodeOnePythonEscape(s string) (r rune, adv int, ok bool) {
	if len(s) < 2 || s[0] != '\\' {
		return 0, 0, false
	}
	switch s[1] {
	case '\n':
		return -1, 2, true
	case '\r':
		if len(s) >= 3 && s[2] == '\n' {
			return -1, 3, true
		}
	case '\\':
		return '\\', 2, true
	case '\'':
		return '\'', 2, true
	case '"':
		return '"', 2, true
	case 'a':
		return '\a', 2, true
	case 'b':
		return '\b', 2, true
	case 'f':
		return '\f', 2, true
	case 'n':
		return '\n', 2, true
	case 'r':
		return '\r', 2, true
	case 't':
		return '\t', 2, true
	case 'v':
		return '\v', 2, true
	case 'x':
		if len(s) >= 4 {
			if v, err := strconv.ParseUint(s[2:4], 16, 8); err == nil {
				return rune(v), 4, true
			}
		}
	case 'u':
		if len(s) >= 6 {
			if v, err := strconv.ParseUint(s[2:6], 16, 16); err == nil {
				return rune(v), 6, true
			}
		}
	case 'U':
		if len(s) >= 10 {
			if v, err := strconv.ParseUint(s[2:10], 16, 32); err == nil {
				return rune(v), 10, true
			}
		}
	default:
		if s[1] >= '0' && s[1] <= '7' {
			j := 1
			for j < len(s) && j < 4 && s[j] >= '0' && s[j] <= '7' {
				j++
			}
			if v, err := strconv.ParseUint(s[1:j], 8, 9); err == nil {
				return rune(v), j, true
			}
		}
	}
	return 0, 0, false
}

func needsTokenSpace(prevTok Token, prevLit string, nextTok Token, nextLit string) bool {
	if prevLit == "" || nextLit == "" {
		return false
	}
	// Implicit string concatenation.
	if (prevTok.Kind == TokString || prevTok.Kind == TokFString) && (nextTok.Kind == TokString || nextTok.Kind == TokFString) {
		return true
	}
	// Pure unparenthesized integer followed by '.' needs space (`1 .real`).
	if prevTok.Kind == TokNumber && prevLit[len(prevLit)-1] != ')' && nextLit == "." {
		return true
	}
	// Keyword/soft-keyword followed by '*' / '**' (`return *a`, `case *rest`).
	if (prevTok.Kind == TokKeyword || prevTok.Lit == "case" || prevTok.Lit == "match") && (nextLit == "*" || nextLit == "**" || nextLit == "...") {
		return true
	}
	return needsSpaceBetween(prevLit, nextLit)
}

func needsSpaceBetween(prev, next string) bool {
	if prev == "" || next == "" {
		return false
	}
	rPrev, _ := utf8.DecodeLastRuneInString(prev)
	rNext, _ := utf8.DecodeRuneInString(next)
	if isWordRune(rPrev) && isWordRune(rNext) {
		return true
	}
	// Avoid merging adjacent operators (`- -`, `+ +`, `/ /`, `* *`, `< =`, etc.).
	if (rPrev == '+' && rNext == '+') ||
		(rPrev == '-' && rNext == '-') ||
		(rPrev == '/' && rNext == '/') ||
		(rPrev == '*' && rNext == '*') ||
		(rPrev == '<' && (rNext == '<' || rNext == '=')) ||
		(rPrev == '>' && (rNext == '>' || rNext == '=')) ||
		(rPrev == '=' && rNext == '=') ||
		(rPrev == '!' && rNext == '=') ||
		(rPrev == ':' && rNext == '=') {
		return true
	}
	return false
}

func isWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}
