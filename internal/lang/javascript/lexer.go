package javascript

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// TokenKind identifies the lexical category of a JavaScript token.
type TokenKind int

const (
	TokEOF TokenKind = iota
	TokIdent
	TokKeyword
	TokPrivateIdent
	TokNumber
	TokString
	TokTemplate
	TokRegex
	TokOp
	TokDelim
)

// TplPart is one chunk or interpolated expression inside a template literal.
type TplPart struct {
	IsExpr     bool
	RawText    string  // Raw source characters between ` and ${ or } and `
	ExprTokens []Token // Tokens inside ${...}
}

// Token represents a JavaScript lexical token.
type Token struct {
	Kind             TokenKind
	Lit              string
	Start            int
	End              int
	Line             int
	HadNewlineBefore bool      // True if a newline (or multiline /*...*/ comment) preceded this token
	IsInt            bool      // True for safe non-negative integer literals (no '.', 'e', or 'n' BigInt suffix)
	Quote            byte      // '\'' or '"' for TokString
	RawContent       string    // Inner string content for TokString
	IsTagged         bool      // True if TokTemplate is a tagged template literal
	TplParts         []TplPart // Populated for TokTemplate
}

// LexResult holds the tokenized stream plus any leading shebang line.
type LexResult struct {
	Shebang string
	Tokens  []Token
}

var jsKeywords = map[string]bool{
	"await": true, "break": true, "case": true, "catch": true, "class": true,
	"const": true, "continue": true, "debugger": true, "default": true, "delete": true,
	"do": true, "else": true, "enum": true, "export": true, "extends": true,
	"false": true, "finally": true, "for": true, "function": true, "if": true,
	"import": true, "in": true, "instanceof": true, "let": true, "new": true,
	"null": true, "return": true, "static": true, "super": true, "switch": true,
	"this": true, "throw": true, "true": true, "try": true, "typeof": true,
	"var": true, "void": true, "while": true, "with": true, "yield": true,
}

var jsMultiOps = []string{
	">>>=", "===", "!==", ">>>", "<<=", ">>=", "**=", "&&=", "||=", "??=",
	"=>", "++", "--", "==", "!=", "<=", ">=", "<<", ">>", "&&", "||", "??",
	"**", "+=", "-=", "*=", "/=", "%=", "&=", "|=", "^=", "...",
}

type parenKind int

const (
	parenExpr parenKind = iota
	parenControlHeader
)

type braceKind int

const (
	braceBlock braceKind = iota
	braceExpr
)

// Lex tokenizes JavaScript (CJS & ESM) source code, distinguishing `/` division vs `/.../flags` regexes,
// strings, and nested template literals.
func Lex(src []byte) (*LexResult, error) {
	s := string(src)
	s = strings.TrimPrefix(s, "\xef\xbb\xbf")

	l := &lexer{
		src:  s,
		line: 1,
	}

	if strings.HasPrefix(l.src, "#!") {
		nl := strings.IndexByte(l.src, '\n')
		if nl < 0 {
			l.shebang = strings.TrimRight(l.src, "\r")
			l.pos = len(l.src)
		} else {
			l.shebang = strings.TrimRight(l.src[:nl], "\r")
			l.pos = nl + 1
			l.line = 2
		}
	}

	toks, err := l.lexUntil(false)
	if err != nil {
		return nil, err
	}
	toks = append(toks, Token{Kind: TokEOF, Start: l.pos, End: l.pos, Line: l.line})
	return &LexResult{
		Shebang: l.shebang,
		Tokens:  toks,
	}, nil
}

type lexer struct {
	src            string
	pos            int
	line           int
	shebang        string
	parenStack     []parenKind
	braceStack     []braceKind
	lastSigTok     Token
	hasLastSig     bool
	prevLastSigTok Token
	hasPrevLastSig bool
	lastPoppedPar  parenKind
	lastPoppedBr   braceKind
}

func (l *lexer) lexUntil(stopOnTplCloseBrace bool) ([]Token, error) {
	var toks []Token
	tplBraceDepth := 0
	pendingNewline := false

	for l.pos < len(l.src) {
		ch := l.src[l.pos]

		// Whitespace
		if ch == ' ' || ch == '\t' || ch == '\f' || ch == '\v' {
			l.pos++
			continue
		}
		if ch == '\r' || ch == '\n' {
			if ch == '\r' && l.pos+1 < len(l.src) && l.src[l.pos+1] == '\n' {
				l.pos += 2
			} else {
				l.pos++
			}
			l.line++
			pendingNewline = true
			continue
		}

		// Line comment
		if ch == '/' && l.pos+1 < len(l.src) && l.src[l.pos+1] == '/' {
			l.pos += 2
			for l.pos < len(l.src) && l.src[l.pos] != '\n' {
				l.pos++
			}
			continue
		}

		// Block comment
		if ch == '/' && l.pos+1 < len(l.src) && l.src[l.pos+1] == '*' {
			l.pos += 2
			closed := false
			for l.pos < len(l.src) {
				if l.src[l.pos] == '\n' {
					l.line++
					pendingNewline = true
				}
				if l.src[l.pos] == '*' && l.pos+1 < len(l.src) && l.src[l.pos+1] == '/' {
					l.pos += 2
					closed = true
					break
				}
				l.pos++
			}
			if !closed {
				return nil, fmt.Errorf("line %d: unterminated block comment", l.line)
			}
			continue
		}

		if stopOnTplCloseBrace && ch == '}' && tplBraceDepth == 0 {
			// Consume '}' closing ${...} and return to template literal scanner.
			l.pos++
			return toks, nil
		}

		tok, err := l.nextToken(&tplBraceDepth, stopOnTplCloseBrace)
		if err != nil {
			return nil, err
		}
		tok.HadNewlineBefore = pendingNewline
		pendingNewline = false
		toks = append(toks, tok)
		l.prevLastSigTok = l.lastSigTok
		l.hasPrevLastSig = l.hasLastSig
		l.lastSigTok = tok
		l.hasLastSig = true
	}

	if stopOnTplCloseBrace {
		return nil, fmt.Errorf("line %d: unterminated '${' in template literal", l.line)
	}
	return toks, nil
}

func (l *lexer) nextToken(tplBraceDepth *int, inTplExpr bool) (Token, error) {
	startPos := l.pos
	startLine := l.line
	ch := l.src[l.pos]

	// String literal
	if ch == '\'' || ch == '"' {
		return l.lexString(startPos, startLine, ch)
	}

	// Template literal
	if ch == '`' {
		isTagged := l.isTaggedTemplatePrev()
		parts, err := l.lexTemplate(startLine)
		if err != nil {
			return Token{}, err
		}
		return Token{
			Kind:     TokTemplate,
			Lit:      l.src[startPos:l.pos],
			Start:    startPos,
			End:      l.pos,
			Line:     startLine,
			IsTagged: isTagged,
			TplParts: parts,
		}, nil
	}

	// Regex literal vs '/' division
	if ch == '/' && !l.prevCanEndExpr() {
		return l.lexRegex(startPos, startLine)
	}

	// Optional chaining `?.` (only when not followed by digit like `a ? .5 : 1`)
	if ch == '?' && l.pos+1 < len(l.src) && l.src[l.pos+1] == '.' {
		if l.pos+2 >= len(l.src) || !isASCIIDigit(l.src[l.pos+2]) {
			l.pos += 2
			return Token{Kind: TokOp, Lit: "?.", Start: startPos, End: l.pos, Line: startLine}, nil
		}
	}

	// Numeric literal
	if isASCIIDigit(ch) || (ch == '.' && l.pos+1 < len(l.src) && isASCIIDigit(l.src[l.pos+1])) {
		return l.lexNumber(startPos, startLine), nil
	}

	// Private identifier `#name`
	if ch == '#' && l.pos+1 < len(l.src) {
		r, w := utf8.DecodeRuneInString(l.src[l.pos+1:])
		if isJSIdentStart(r) {
			l.pos += 1 + w
			for l.pos < len(l.src) {
				r2, w2 := utf8.DecodeRuneInString(l.src[l.pos:])
				if !isJSIdentContinue(r2) {
					break
				}
				l.pos += w2
			}
			return Token{Kind: TokPrivateIdent, Lit: l.src[startPos:l.pos], Start: startPos, End: l.pos, Line: startLine}, nil
		}
	}

	// Multi-char operators
	for _, op := range jsMultiOps {
		if strings.HasPrefix(l.src[l.pos:], op) {
			l.pos += len(op)
			return Token{Kind: TokOp, Lit: op, Start: startPos, End: l.pos, Line: startLine}, nil
		}
	}

	// Delimiters & brackets
	switch ch {
	case '(':
		pk := parenExpr
		if l.hasLastSig && l.lastSigTok.Kind == TokKeyword &&
			(l.lastSigTok.Lit == "if" || l.lastSigTok.Lit == "while" || l.lastSigTok.Lit == "for" || l.lastSigTok.Lit == "with") &&
			!l.prevWasDot() {
			pk = parenControlHeader
		}
		l.parenStack = append(l.parenStack, pk)
		l.pos++
		return Token{Kind: TokDelim, Lit: "(", Start: startPos, End: l.pos, Line: startLine}, nil
	case ')':
		if len(l.parenStack) > 0 {
			l.lastPoppedPar = l.parenStack[len(l.parenStack)-1]
			l.parenStack = l.parenStack[:len(l.parenStack)-1]
		} else {
			l.lastPoppedPar = parenExpr
		}
		l.pos++
		return Token{Kind: TokDelim, Lit: ")", Start: startPos, End: l.pos, Line: startLine}, nil
	case '[':
		l.pos++
		return Token{Kind: TokDelim, Lit: "[", Start: startPos, End: l.pos, Line: startLine}, nil
	case ']':
		l.pos++
		return Token{Kind: TokDelim, Lit: "]", Start: startPos, End: l.pos, Line: startLine}, nil
	case '{':
		if inTplExpr {
			*tplBraceDepth++
		}
		bk := l.classifyBraceOpen()
		l.braceStack = append(l.braceStack, bk)
		l.pos++
		return Token{Kind: TokDelim, Lit: "{", Start: startPos, End: l.pos, Line: startLine}, nil
	case '}':
		if inTplExpr && *tplBraceDepth > 0 {
			*tplBraceDepth--
		}
		if len(l.braceStack) > 0 {
			l.lastPoppedBr = l.braceStack[len(l.braceStack)-1]
			l.braceStack = l.braceStack[:len(l.braceStack)-1]
		} else {
			l.lastPoppedBr = braceBlock
		}
		l.pos++
		return Token{Kind: TokDelim, Lit: "}", Start: startPos, End: l.pos, Line: startLine}, nil
	case ',', ':', ';':
		l.pos++
		return Token{Kind: TokDelim, Lit: string(ch), Start: startPos, End: l.pos, Line: startLine}, nil
	case '.', '+', '-', '*', '/', '%', '&', '|', '^', '~', '!', '<', '>', '=', '?':
		l.pos++
		return Token{Kind: TokOp, Lit: string(ch), Start: startPos, End: l.pos, Line: startLine}, nil
	}

	r, w := utf8.DecodeRuneInString(l.src[l.pos:])
	if isJSIdentStart(r) {
		l.pos += w
		for l.pos < len(l.src) {
			r2, w2 := utf8.DecodeRuneInString(l.src[l.pos:])
			if !isJSIdentContinue(r2) {
				break
			}
			l.pos += w2
		}
		lit := l.src[startPos:l.pos]
		kind := TokIdent
		if jsKeywords[lit] {
			kind = TokKeyword
		}
		return Token{Kind: kind, Lit: lit, Start: startPos, End: l.pos, Line: startLine}, nil
	}

	l.pos += w
	return Token{Kind: TokOp, Lit: l.src[startPos:l.pos], Start: startPos, End: l.pos, Line: startLine}, nil
}

func (l *lexer) prevWasDot() bool {
	return l.hasPrevLastSig && (l.prevLastSigTok.Lit == "." || l.prevLastSigTok.Lit == "?.")
}

func (l *lexer) classifyBraceOpen() braceKind {
	if !l.hasLastSig {
		return braceBlock
	}
	p := l.lastSigTok
	if p.Kind == TokDelim {
		switch p.Lit {
		case "(", "[", ",", ":", "?":
			return braceExpr
		default:
			return braceBlock
		}
	}
	if p.Kind == TokOp {
		return braceExpr
	}
	if p.Kind == TokKeyword {
		switch p.Lit {
		case "return", "throw", "yield", "await", "typeof", "void", "delete", "new", "in", "instanceof", "case":
			return braceExpr
		}
	}
	if p.Kind == TokIdent && p.Lit == "of" && len(l.parenStack) > 0 && l.parenStack[len(l.parenStack)-1] == parenControlHeader {
		return braceExpr
	}
	return braceBlock
}

func (l *lexer) prevCanEndExpr() bool {
	if !l.hasLastSig {
		return false
	}
	p := l.lastSigTok
	switch p.Kind {
	case TokNumber, TokString, TokRegex, TokTemplate, TokPrivateIdent, TokIdent:
		if p.Kind == TokIdent && p.Lit == "of" && len(l.parenStack) > 0 && l.parenStack[len(l.parenStack)-1] == parenControlHeader {
			return false
		}
		return true
	case TokKeyword:
		if l.prevWasDot() {
			return true
		}
		switch p.Lit {
		case "this", "super", "true", "false", "null":
			return true
		default:
			return false
		}
	case TokOp:
		return p.Lit == "++" || p.Lit == "--"
	case TokDelim:
		switch p.Lit {
		case "]":
			return true
		case ")":
			return l.lastPoppedPar != parenControlHeader
		case "}":
			return l.lastPoppedBr == braceExpr
		default:
			return false
		}
	}
	return false
}

func (l *lexer) isTaggedTemplatePrev() bool {
	if !l.hasLastSig {
		return false
	}
	p := l.lastSigTok
	switch p.Kind {
	case TokIdent:
		if p.Lit == "of" && len(l.parenStack) > 0 && l.parenStack[len(l.parenStack)-1] == parenControlHeader {
			return false
		}
		return true
	case TokTemplate:
		return true
	case TokKeyword:
		return p.Lit == "this" || p.Lit == "super"
	case TokDelim:
		if p.Lit == "]" {
			return true
		}
		if p.Lit == ")" {
			return l.lastPoppedPar != parenControlHeader
		}
	}
	return false
}

func (l *lexer) lexString(startPos, startLine int, quote byte) (Token, error) {
	l.pos++
	contentStart := l.pos
	for l.pos < len(l.src) {
		ch := l.src[l.pos]
		if ch == quote {
			contentEnd := l.pos
			l.pos++
			return Token{
				Kind:       TokString,
				Lit:        l.src[startPos:l.pos],
				Start:      startPos,
				End:        l.pos,
				Line:       startLine,
				Quote:      quote,
				RawContent: l.src[contentStart:contentEnd],
			}, nil
		}
		if ch == '\n' {
			return Token{}, fmt.Errorf("line %d: unterminated string literal", startLine)
		}
		if ch == '\\' {
			l.pos++
			if l.pos < len(l.src) {
				if l.src[l.pos] == '\r' && l.pos+1 < len(l.src) && l.src[l.pos+1] == '\n' {
					l.pos += 2
					l.line++
				} else {
					if l.src[l.pos] == '\n' {
						l.line++
					}
					_, w := utf8.DecodeRuneInString(l.src[l.pos:])
					l.pos += w
				}
			}
			continue
		}
		_, w := utf8.DecodeRuneInString(l.src[l.pos:])
		l.pos += w
	}
	return Token{}, fmt.Errorf("line %d: unterminated string literal", startLine)
}

func (l *lexer) lexTemplate(startLine int) ([]TplPart, error) {
	l.pos++ // consume opening '`'
	var parts []TplPart
	var buf strings.Builder

	flush := func() {
		if buf.Len() > 0 {
			parts = append(parts, TplPart{IsExpr: false, RawText: buf.String()})
			buf.Reset()
		}
	}

	for l.pos < len(l.src) {
		ch := l.src[l.pos]
		if ch == '`' {
			flush()
			l.pos++
			return parts, nil
		}
		if ch == '\\' {
			buf.WriteByte('\\')
			l.pos++
			if l.pos < len(l.src) {
				if l.src[l.pos] == '\r' && l.pos+1 < len(l.src) && l.src[l.pos+1] == '\n' {
					buf.WriteString("\r\n")
					l.pos += 2
					l.line++
				} else {
					if l.src[l.pos] == '\n' {
						l.line++
					}
					r, w := utf8.DecodeRuneInString(l.src[l.pos:])
					buf.WriteRune(r)
					l.pos += w
				}
			}
			continue
		}
		if ch == '$' && l.pos+1 < len(l.src) && l.src[l.pos+1] == '{' {
			flush()
			l.pos += 2 // consume '${'
			savedLast := l.lastSigTok
			savedHas := l.hasLastSig
			l.hasLastSig = false
			exprToks, err := l.lexUntil(true)
			l.lastSigTok = savedLast
			l.hasLastSig = savedHas
			if err != nil {
				return nil, err
			}
			parts = append(parts, TplPart{IsExpr: true, ExprTokens: exprToks})
			continue
		}
		if ch == '\n' {
			l.line++
		}
		r, w := utf8.DecodeRuneInString(l.src[l.pos:])
		buf.WriteRune(r)
		l.pos += w
	}
	return nil, fmt.Errorf("line %d: unterminated template literal", startLine)
}

func (l *lexer) lexRegex(startPos, startLine int) (Token, error) {
	l.pos++ // consume '/'
	inClass := false
	for l.pos < len(l.src) {
		ch := l.src[l.pos]
		if ch == '\n' || ch == '\r' {
			return Token{}, fmt.Errorf("line %d: unterminated regex literal", startLine)
		}
		if ch == '\\' {
			l.pos++
			if l.pos < len(l.src) && l.src[l.pos] != '\n' && l.src[l.pos] != '\r' {
				_, w := utf8.DecodeRuneInString(l.src[l.pos:])
				l.pos += w
			}
			continue
		}
		if ch == '[' {
			inClass = true
			l.pos++
			continue
		}
		if ch == ']' && inClass {
			inClass = false
			l.pos++
			continue
		}
		if ch == '/' && !inClass {
			l.pos++
			for l.pos < len(l.src) {
				r, w := utf8.DecodeRuneInString(l.src[l.pos:])
				if !isJSIdentContinue(r) {
					break
				}
				l.pos += w
			}
			return Token{
				Kind:  TokRegex,
				Lit:   l.src[startPos:l.pos],
				Start: startPos,
				End:   l.pos,
				Line:  startLine,
			}, nil
		}
		_, w := utf8.DecodeRuneInString(l.src[l.pos:])
		l.pos += w
	}
	return Token{}, fmt.Errorf("line %d: unterminated regex literal", startLine)
}

func (l *lexer) lexNumber(startPos, startLine int) Token {
	isNonInt := false
	if l.src[l.pos] == '0' && l.pos+1 < len(l.src) {
		n := l.src[l.pos+1]
		switch n {
		case 'x', 'X':
			l.pos += 2
			for l.pos < len(l.src) && (isHexDigit(l.src[l.pos]) || l.src[l.pos] == '_') {
				l.pos++
			}
			if l.pos < len(l.src) && l.src[l.pos] == 'n' {
				isNonInt = true
				l.pos++
			}
			return Token{Kind: TokNumber, Lit: l.src[startPos:l.pos], Start: startPos, End: l.pos, Line: startLine, IsInt: !isNonInt}
		case 'b', 'B':
			l.pos += 2
			for l.pos < len(l.src) && (l.src[l.pos] == '0' || l.src[l.pos] == '1' || l.src[l.pos] == '_') {
				l.pos++
			}
			if l.pos < len(l.src) && l.src[l.pos] == 'n' {
				isNonInt = true
				l.pos++
			}
			return Token{Kind: TokNumber, Lit: l.src[startPos:l.pos], Start: startPos, End: l.pos, Line: startLine, IsInt: !isNonInt}
		case 'o', 'O':
			l.pos += 2
			for l.pos < len(l.src) && ((l.src[l.pos] >= '0' && l.src[l.pos] <= '7') || l.src[l.pos] == '_') {
				l.pos++
			}
			if l.pos < len(l.src) && l.src[l.pos] == 'n' {
				isNonInt = true
				l.pos++
			}
			return Token{Kind: TokNumber, Lit: l.src[startPos:l.pos], Start: startPos, End: l.pos, Line: startLine, IsInt: !isNonInt}
		}
	}

	if l.src[l.pos] == '.' {
		isNonInt = true
		l.pos++
	}
	for l.pos < len(l.src) && (isASCIIDigit(l.src[l.pos]) || l.src[l.pos] == '_') {
		l.pos++
	}
	if l.pos < len(l.src) && l.src[l.pos] == '.' {
		isNonInt = true
		l.pos++
		for l.pos < len(l.src) && (isASCIIDigit(l.src[l.pos]) || l.src[l.pos] == '_') {
			l.pos++
		}
	}
	if l.pos < len(l.src) && (l.src[l.pos] == 'e' || l.src[l.pos] == 'E') {
		isNonInt = true
		l.pos++
		if l.pos < len(l.src) && (l.src[l.pos] == '+' || l.src[l.pos] == '-') {
			l.pos++
		}
		for l.pos < len(l.src) && (isASCIIDigit(l.src[l.pos]) || l.src[l.pos] == '_') {
			l.pos++
		}
	}
	if l.pos < len(l.src) && l.src[l.pos] == 'n' {
		isNonInt = true
		l.pos++
	}

	return Token{
		Kind:  TokNumber,
		Lit:   l.src[startPos:l.pos],
		Start: startPos,
		End:   l.pos,
		Line:  startLine,
		IsInt: !isNonInt,
	}
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func isHexDigit(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

func isJSIdentStart(r rune) bool {
	return r == '_' || r == '$' || unicode.IsLetter(r)
}

func isJSIdentContinue(r rune) bool {
	return r == '_' || r == '$' || unicode.IsLetter(r) || unicode.IsDigit(r)
}
