package java

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf16"

	"fuckstyle/internal/license"
	"fuckstyle/internal/obf"
)

type transformer struct{}

// New returns the Java Transformer implementation supporting Java 8–25 with JLS Unicode escape obfuscation.
func New() obf.Transformer {
	return &transformer{}
}

func (t *transformer) Language() obf.Language {
	return obf.LangJava
}

func (t *transformer) Extensions() []string {
	return []string{".java"}
}

func (t *transformer) CollectExports(src []byte, relPath string, ctx *obf.SymbolContext) error {
	if ctx == nil {
		return fmt.Errorf("java: nil SymbolContext")
	}
	toks := lexJava(src)
	collectJavaExports(toks, relPath, ctx)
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
	if _, err := obf.NormalizeStandard(obf.LangJava, opts.Standard); err != nil {
		return nil, err
	}

	toks := lexJava(src)
	relPath := obf.NormalizeRelPath(opts.RelPath)

	globalSyms := ctx.EnsureModuleExports(obf.LangJava, nsJavaSyms)
	pubTypes := ctx.EnsureModuleExports(obf.LangJava, nsJavaPublicTypes)
	overrideMeths := ctx.EnsureModuleExports(obf.LangJava, nsJavaOverrideMeth)

	// Collect file-local variables, method parameters, catch vars, enhanced-for vars, lambda params
	fileLocals := preScanJavaFileLocals(toks, relPath, globalSyms, pubTypes, overrideMeths, ctx)

	var emitted []token
	i := 0
	n := len(toks)
	inPackageOrImport := false

	resolveIdent := func(name string) string {
		if isJavaReserved(name) || pubTypes[name] != "" || overrideMeths[name] != "" {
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

	for i < n {
		tok := toks[i]

		// Handle package/import statements: keep identifiers structurally intact (will be Unicode-escaped in aggressive mode!)
		if tok.kind == tokIdent && (tok.raw == "package" || tok.raw == "import") {
			inPackageOrImport = true
			emitted = append(emitted, tok)
			i++
			continue
		}
		if inPackageOrImport {
			emitted = append(emitted, tok)
			if tok.kind == tokPunct && tok.raw == ";" {
				inPackageOrImport = false
			}
			i++
			continue
		}

		// Annotations: `@Override`, `@SuppressWarnings(...)` -> keep annotation name intact
		if tok.kind == tokPunct && tok.raw == "@" {
			emitted = append(emitted, tok)
			i++
			if i < n && toks[i].kind == tokIdent {
				emitted = append(emitted, toks[i])
				i++
			}
			continue
		}

		// Punctuator `{`: inject opaque dead code inside method/control blocks (never before `this(...)`/`super(...)`!)
		if tok.kind == tokPunct && tok.raw == "{" {
			emitted = append(emitted, tok)
			if opts.OpaqueControlFlow && isJavaOpaqueSafeBrace(toks, i) {
				emitted = append(emitted, makeJavaOpaqueTokens(ctx, relPath, opts.Seed, i)...)
			}
			i++
			continue
		}

		// String literals & text blocks
		if tok.kind == tokString {
			if opts.EncodeLiterals {
				emitted = append(emitted, token{kind: tokString, raw: encodeJavaStringLiteral(tok.raw)})
			} else {
				emitted = append(emitted, tok)
			}
			i++
			continue
		}
		if tok.kind == tokTextBlock {
			if opts.EncodeLiterals {
				if enc, ok := encodeJavaTextBlock(tok.raw); ok {
					emitted = append(emitted, token{kind: tokString, raw: enc})
					i++
					continue
				}
			}
			emitted = append(emitted, tok)
			i++
			continue
		}

		// Integer literals
		if tok.kind == tokInt {
			if opts.EncodeLiterals {
				emitted = append(emitted, token{kind: tokInt, raw: encodeJavaIntLiteral(tok.raw, opts.Seed, i)})
			} else {
				emitted = append(emitted, tok)
			}
			i++
			continue
		}

		// Char / Float / Punct
		if tok.kind != tokIdent {
			emitted = append(emitted, tok)
			i++
			continue
		}

		// Identifier after `.` or `::`: only rename if in globalSyms (never JDK methods/fields!)
		if i > 0 && toks[i-1].kind == tokPunct && (toks[i-1].raw == "." || toks[i-1].raw == "::") {
			if v, ok := globalSyms[tok.raw]; ok && !isJavaReserved(tok.raw) && pubTypes[tok.raw] == "" && overrideMeths[tok.raw] == "" {
				emitted = append(emitted, token{kind: tokIdent, raw: v})
			} else {
				emitted = append(emitted, tok)
			}
			i++
			continue
		}

		emitted = append(emitted, token{kind: tokIdent, raw: resolveIdent(tok.raw)})
		i++
	}

	out := emitJavaTokens(emitted, opts.IncludeLicense, opts.Aggressive)
	return []byte(out), nil
}

func preScanJavaFileLocals(
	toks []token,
	relPath string,
	globalSyms, pubTypes, overrideMeths map[string]string,
	ctx *obf.SymbolContext,
) map[string]string {
	locals := make(map[string]string)
	regLocal := func(name string) {
		if isJavaReserved(name) || pubTypes[name] != "" || overrideMeths[name] != "" {
			return
		}
		if _, exists := globalSyms[name]; exists {
			return
		}
		if _, exists := locals[name]; !exists {
			locals[name] = obf.NextIdent(ctx, "java:local:"+relPath, name, false)
		}
	}

	n := len(toks)
	for i := 0; i < n; i++ {
		t := toks[i]
		// Method / constructor parameter list: `name(Type a, Type b) [throws ...] {`
		if t.kind == tokPunct && t.raw == "(" && isJavaMethodParamParen(toks, i) {
			closeP := skipBalanced(toks, i, "(", ")")
			extractJavaParamNames(toks[i+1:closeP-1], regLocal)
			continue
		}
		// `catch (Exception e)`
		if t.kind == tokIdent && t.raw == "catch" && i+1 < n && toks[i+1].kind == tokPunct && toks[i+1].raw == "(" {
			closeP := skipBalanced(toks, i+1, "(", ")")
			if closeP-2 > i+1 && toks[closeP-2].kind == tokIdent {
				regLocal(toks[closeP-2].raw)
			}
			continue
		}
		// `for (Type item : list)` or `for (int idx = 0; ...)`
		if t.kind == tokIdent && t.raw == "for" && i+1 < n && toks[i+1].kind == tokPunct && toks[i+1].raw == "(" {
			closeP := skipBalanced(toks, i+1, "(", ")")
			inner := toks[i+2 : closeP-1]
			cut := len(inner)
			for k, it := range inner {
				if it.kind == tokPunct && (it.raw == ";" || it.raw == ":") {
					cut = k
					break
				}
			}
			for _, nm := range extractJavaDeclNames(inner[:cut]) {
				regLocal(nm)
			}
			continue
		}
		// Lambda parameters: `x -> ...` or `(a, b) -> ...` or `(int a, String b) -> ...`
		if t.kind == tokPunct && t.raw == "->" && i > 0 {
			if toks[i-1].kind == tokIdent {
				regLocal(toks[i-1].raw)
			} else if toks[i-1].kind == tokPunct && toks[i-1].raw == ")" {
				// Walk back to matching '('
				depth := 0
				for j := i - 1; j >= 0; j-- {
					if toks[j].kind == tokPunct {
						if toks[j].raw == ")" {
							depth++
						} else if toks[j].raw == "(" {
							depth--
							if depth == 0 {
								inner := toks[j+1 : i-1]
								// Could be untyped `(a, b)` or typed `(int a, String b)`
								extractJavaLambdaParams(inner, regLocal)
								break
							}
						}
					}
				}
			}
			continue
		}
		// Local variable declarations inside method bodies after `{`, `;`, `}`
		if t.kind == tokPunct && (t.raw == "{" || t.raw == ";" || t.raw == "}") && i+1 < n {
			nextIdx := i + 1
			if looksLikeJavaLocalVarDecl(toks, nextIdx, globalSyms, pubTypes) {
				endStmt := findJavaStmtEnd(toks, nextIdx)
				for _, nm := range extractJavaDeclNames(toks[nextIdx:endStmt]) {
					regLocal(nm)
				}
			}
		}
	}
	return locals
}

func extractJavaLambdaParams(inner []token, reg func(string)) {
	if len(inner) == 0 {
		return
	}
	// Split by ','
	i := 0
	for i < len(inner) {
		end := i
		angle := 0
		for end < len(inner) {
			if inner[end].kind == tokPunct {
				switch inner[end].raw {
				case "<":
					angle++
				case ">":
					if angle > 0 {
						angle--
					}
				case ",":
					if angle == 0 {
						goto gotLP
					}
				}
			}
			end++
		}
	gotLP:
		seg := inner[i:end]
		if len(seg) >= 1 && seg[len(seg)-1].kind == tokIdent {
			reg(seg[len(seg)-1].raw)
		}
		i = end + 1
	}
}

func isJavaMethodParamParen(toks []token, openParen int) bool {
	if openParen == 0 || toks[openParen-1].kind != tokIdent {
		return false
	}
	prev := toks[openParen-1].raw
	if javaKeywords[prev] {
		return false
	}
	closeP := skipBalanced(toks, openParen, "(", ")")
	if closeP >= len(toks) {
		return false
	}
	j := closeP
	if j < len(toks) && toks[j].kind == tokIdent && toks[j].raw == "throws" {
		j++
		for j < len(toks) && !(toks[j].kind == tokPunct && (toks[j].raw == "{" || toks[j].raw == ";")) {
			j++
		}
	}
	return j < len(toks) && toks[j].kind == tokPunct && toks[j].raw == "{"
}

func looksLikeJavaLocalVarDecl(toks []token, idx int, globalSyms, pubTypes map[string]string) bool {
	if idx >= len(toks) {
		return false
	}
	t := toks[idx]
	if t.kind != tokIdent {
		return false
	}
	w := t.raw
	if w == "return" || w == "if" || w == "else" || w == "for" || w == "while" || w == "do" ||
		w == "switch" || w == "case" || w == "default" || w == "break" || w == "continue" ||
		w == "try" || w == "catch" || w == "finally" || w == "throw" || w == "new" ||
		w == "package" || w == "import" || w == "class" || w == "interface" || w == "enum" || w == "record" ||
		w == "public" || w == "private" || w == "protected" || w == "static" || w == "this" || w == "super" || w == "yield" || w == "assert" {
		return false
	}
	if w == "final" || javaTypeKeywords[w] {
		after := skipJavaType(toks, idx)
		return after < len(toks) && toks[after].kind == tokIdent && !javaKeywords[toks[after].raw]
	}
	// Starts with an uppercase Type name (JDK or user class) or known user type: `String s = ...;` or `List<Integer> nums = ...;`
	if (w[0] >= 'A' && w[0] <= 'Z') || globalSyms[w] != "" || pubTypes[w] != "" {
		after := skipJavaType(toks, idx)
		if after < len(toks) && toks[after].kind == tokIdent && !javaKeywords[toks[after].raw] {
			// Verify followed by `=`, `;`, `,`, `[` (not `(` which would be a method decl!)
			if after+1 < len(toks) && toks[after+1].kind == tokPunct {
				r := toks[after+1].raw
				return r == "=" || r == ";" || r == "," || r == "["
			}
		}
	}
	return false
}

func findJavaStmtEnd(toks []token, start int) int {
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

func isJavaOpaqueSafeBrace(toks []token, braceIdx int) bool {
	if braceIdx == 0 || braceIdx+1 >= len(toks) {
		return false
	}
	// Never inject before `this(...)` or `super(...)` inside a constructor!
	if toks[braceIdx+1].kind == tokIdent && (toks[braceIdx+1].raw == "this" || toks[braceIdx+1].raw == "super") {
		if braceIdx+2 < len(toks) && toks[braceIdx+2].kind == tokPunct && toks[braceIdx+2].raw == "(" {
			return false
		}
	}
	// Never inject into empty `{}` or class/interface/enum/record/switch/array-initializer bodies
	prev := toks[braceIdx-1]
	if prev.kind == tokIdent {
		if prev.raw == "else" || prev.raw == "do" || prev.raw == "try" || prev.raw == "finally" {
			return true
		}
		// Could be `throws FooException {`
		for j := braceIdx - 1; j >= 0 && j >= braceIdx-10; j-- {
			if toks[j].kind == tokIdent && toks[j].raw == "throws" {
				return true
			}
			if toks[j].kind == tokIdent && (toks[j].raw == "class" || toks[j].raw == "interface" || toks[j].raw == "enum" || toks[j].raw == "record" || toks[j].raw == "extends" || toks[j].raw == "implements") {
				return false
			}
			if toks[j].kind == tokPunct && (toks[j].raw == ";" || toks[j].raw == "{" || toks[j].raw == "}") {
				break
			}
		}
		return false
	}
	if prev.kind == tokPunct && prev.raw == ")" {
		// Walk back to matching '('
		depth := 0
		for j := braceIdx - 1; j >= 0; j-- {
			if toks[j].kind == tokPunct {
				if toks[j].raw == ")" {
					depth++
				} else if toks[j].raw == "(" {
					depth--
					if depth == 0 {
						k := j - 1
						if k >= 0 && toks[k].kind == tokIdent {
							w := toks[k].raw
							if w == "switch" {
								return false
							}
							if w == "if" || w == "for" || w == "while" || w == "catch" || w == "synchronized" {
								return true
							}
							// Check it's not a `record Name(...) {` or `new Foo(...) {` (anonymous class)
							if k > 0 && toks[k-1].kind == tokIdent && (toks[k-1].raw == "record" || toks[k-1].raw == "new") {
								return false
							}
							// Regular method or constructor body!
							return true
						}
						return false
					}
				}
			}
		}
	}
	return false
}

func makeJavaOpaqueTokens(ctx *obf.SymbolContext, relPath, seed string, salt int) []token {
	h := sha256.Sum256([]byte(fmt.Sprintf("%s:javaopq:%s:%d", seed, relPath, salt)))
	k1 := (binary.BigEndian.Uint32(h[0:4]) & 0x7fffffff) | 0x01010101
	k2 := k1 ^ 0x00000017
	k3 := (binary.BigEndian.Uint32(h[4:8]) & 0x7fffffff) | 0x02020202
	k4 := k3 ^ 0x0000002d
	decoy := obf.FreshDecoyIdent(ctx, "java:decoy:"+relPath, fmt.Sprintf("d%d", salt))
	code := fmt.Sprintf("if(((0x%x^0x%x)==0)){long %s=((0x%xL^0x%xL));if(%s==0L){throw new RuntimeException();}}", k1, k2, decoy, k3, k4, decoy)
	return lexJava([]byte(code))
}

// encodeJavaStringLiteral encodes a Java string literal using 3-digit octal escapes for ASCII
// and \uXXXX for non-ASCII BMP/surrogate units. Valid in all Java versions & constant expressions!
func encodeJavaStringLiteral(raw string) string {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return raw
	}
	inner := raw[1 : len(raw)-1]
	runes, ok := decodeJavaString(inner)
	if !ok {
		return raw
	}
	return formatJavaOctalString(runes)
}

func encodeJavaTextBlock(raw string) (string, bool) {
	if len(raw) < 6 || !strings.HasPrefix(raw, `"""`) || !strings.HasSuffix(raw, `"""`) {
		return "", false
	}
	// Strip opening """ and optional trailing spaces + newline
	body := raw[3 : len(raw)-3]
	nl := strings.IndexByte(body, '\n')
	if nl < 0 {
		return "", false
	}
	body = body[nl+1:]
	// Keep text block conversion only for simple unindented / single-indent blocks without escape tricks
	// Otherwise leave untouched to preserve exact JLS incidental whitespace stripping!
	if strings.Contains(body, "\\\n") || strings.Contains(body, "\\s") {
		return "", false
	}
	// Compute common incidental indentation per JLS §3.10.6
	lines := strings.Split(body, "\n")
	minIndent := -1
	for idx, ln := range lines {
		ln = strings.TrimRight(ln, "\r")
		lines[idx] = ln
		if strings.TrimSpace(ln) == "" && idx < len(lines)-1 {
			continue
		}
		sp := 0
		for sp < len(ln) && (ln[sp] == ' ' || ln[sp] == '\t') {
			sp++
		}
		if minIndent < 0 || sp < minIndent {
			minIndent = sp
		}
	}
	if minIndent < 0 {
		minIndent = 0
	}
	var rebuilt strings.Builder
	for idx, ln := range lines {
		if idx > 0 {
			rebuilt.WriteByte('\n')
		}
		if len(ln) >= minIndent {
			ln = ln[minIndent:]
		} else {
			ln = ""
		}
		ln = strings.TrimRight(ln, " \t")
		rebuilt.WriteString(ln)
	}
	runes, ok := decodeJavaString(rebuilt.String())
	if !ok {
		return "", false
	}
	return formatJavaOctalString(runes), true
}

func formatJavaOctalString(runes []rune) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range runes {
		if r >= 0 && r <= 0x7f {
			fmt.Fprintf(&b, "\\%03o", r)
		} else {
			for _, u := range utf16.Encode([]rune{r}) {
				fmt.Fprintf(&b, "\\u%04x", u)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func decodeJavaString(inner string) ([]rune, bool) {
	var out []rune
	i := 0
	n := len(inner)
	for i < n {
		if inner[i] != '\\' {
			r := rune(inner[i])
			if r >= 0x80 {
				// Decode UTF-8 rune
				for _, rr := range inner[i:] {
					out = append(out, rr)
					i += len(string(rr))
					break
				}
				continue
			}
			out = append(out, r)
			i++
			continue
		}
		if i+1 >= n {
			return nil, false
		}
		esc := inner[i+1]
		switch esc {
		case 'b':
			out = append(out, '\b')
			i += 2
		case 't':
			out = append(out, '\t')
			i += 2
		case 'n':
			out = append(out, '\n')
			i += 2
		case 'f':
			out = append(out, '\f')
			i += 2
		case 'r':
			out = append(out, '\r')
			i += 2
		case 's':
			out = append(out, ' ')
			i += 2
		case '"':
			out = append(out, '"')
			i += 2
		case '\'':
			out = append(out, '\'')
			i += 2
		case '\\':
			out = append(out, '\\')
			i += 2
		case 'u':
			// Leave pre-existing unicode escapes untouched
			return nil, false
		default:
			if esc >= '0' && esc <= '7' {
				j := i + 1
				var val uint32
				maxDigits := 3
				if esc > '3' {
					maxDigits = 2
				}
				cnt := 0
				for j < n && cnt < maxDigits && inner[j] >= '0' && inner[j] <= '7' {
					val = val*8 + uint32(inner[j]-'0')
					j++
					cnt++
				}
				out = append(out, rune(val))
				i = j
			} else {
				return nil, false
			}
		}
	}
	return out, true
}

func encodeJavaIntLiteral(raw, seed string, salt int) string {
	clean := strings.ReplaceAll(raw, "_", "")
	isLong := false
	if strings.HasSuffix(clean, "L") || strings.HasSuffix(clean, "l") {
		isLong = true
		clean = clean[:len(clean)-1]
	}
	val, err := parseJavaUint64(clean)
	if err != nil {
		return raw
	}
	h := sha256.Sum256([]byte(fmt.Sprintf("%s:javaint:%d:%s", seed, salt, raw)))
	r64 := binary.BigEndian.Uint64(h[:8])

	if isLong {
		if val > 0x7fffffffffffffff {
			return raw
		}
		k1 := (r64 & 0x7fffffffffffffff) | 0x0102030405060708
		k2 := val ^ k1
		return fmt.Sprintf("((0x%xL^0x%xL))", k1, k2)
	}
	if val > 0x7fffffff {
		return raw
	}
	k1 := (r64 & 0x7fffffff) | 0x01020304
	k2 := val ^ k1
	return fmt.Sprintf("((0x%x^0x%x))", k1, k2)
}

func parseJavaUint64(s string) (uint64, error) {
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

// unicodeEscapeJavaIdent encodes every ASCII character of a Java keyword or identifier as \uXXXX
// per JLS §3.3 (decoded prior to lexing, valid everywhere including keywords, package, class, main!).
func unicodeEscapeJavaIdent(ident string) string {
	var b strings.Builder
	b.Grow(len(ident) * 6)
	for _, r := range ident {
		if r >= 0x20 && r <= 0x7e {
			fmt.Fprintf(&b, "\\u%04x", r)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func emitJavaTokens(toks []token, includeLicense, aggressive bool) string {
	var b strings.Builder
	if includeLicense {
		b.WriteString(license.HeaderForLanguage("java"))
		b.WriteByte('\n')
	}

	var prev token
	hasPrev := false
	for _, tok := range toks {
		if hasPrev && needsJavaSpace(prev, tok) {
			b.WriteByte(' ')
		}
		if aggressive && tok.kind == tokIdent {
			b.WriteString(unicodeEscapeJavaIdent(tok.raw))
		} else {
			b.WriteString(tok.raw)
		}
		prev = tok
		hasPrev = true
	}
	b.WriteByte('\n')
	return b.String()
}

func needsJavaSpace(prev, cur token) bool {
	if isJavaWordToken(prev) && isJavaWordToken(cur) {
		return true
	}
	if prev.kind == tokPunct && cur.kind == tokPunct {
		if strings.HasSuffix(prev.raw, "+") && strings.HasPrefix(cur.raw, "+") {
			return true
		}
		if strings.HasSuffix(prev.raw, "-") && (strings.HasPrefix(cur.raw, "-") || strings.HasPrefix(cur.raw, ">")) {
			return true
		}
		if strings.HasSuffix(prev.raw, "/") && (strings.HasPrefix(cur.raw, "*") || strings.HasPrefix(cur.raw, "/")) {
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

func isJavaWordToken(t token) bool {
	return t.kind == tokIdent || t.kind == tokInt || t.kind == tokFloat
}
