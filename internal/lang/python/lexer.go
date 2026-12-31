package python

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// TokenKind identifies the lexical category of a Python token.
type TokenKind int

const (
	TokEOF TokenKind = iota
	TokNewline
	TokIndent
	TokDedent
	TokIdent
	TokKeyword
	TokNumber
	TokString
	TokFString
	TokOp
	TokDelim
)

// FPart represents one segment of an f-string or format specifier.
type FPart struct {
	IsExpr     bool
	RawLit     string  // Literal text (in raw source encoding of the literal segment)
	ExprTokens []Token // Tokens inside {...} (without outer braces, '=', conversion, or spec)
	DebugText  string  // Exact debug prefix (e.g. "x = ") when '=' specifier is present
	Conversion string  // "", "!r", "!s", "!a"
	SpecParts  []FPart // Nested parts of :format_spec
}

// StringData holds metadata for TokString and TokFString.
type StringData struct {
	Prefix     string  // e.g. "", "r", "b", "rb", "f", "rf"
	Quote      string  // "'", "\"", "'''", "\"\"\""
	IsRaw      bool
	IsBytes    bool
	IsFString  bool
	RawContent string  // For non-f-string: content between quotes
	FParts     []FPart // For f-string
}

// Token represents a single Python lexical token.
type Token struct {
	Kind   TokenKind
	Lit    string
	Start  int
	End    int
	Line   int
	IsInt  bool        // True for pure non-negative integer literals (not float/complex)
	Str    *StringData // Populated for TokString and TokFString
}

// LexResult holds the tokenized stream plus any leading shebang line.
type LexResult struct {
	Shebang string // e.g. "#!/usr/bin/env python3" (without trailing newline), empty if absent
	Tokens  []Token
}

var pythonKeywords = map[string]bool{
	"False": true, "None": true, "True": true, "and": true, "as": true,
	"assert": true, "async": true, "await": true, "break": true, "class": true,
	"continue": true, "def": true, "del": true, "elif": true, "else": true,
	"except": true, "finally": true, "for": true, "from": true, "global": true,
	"if": true, "import": true, "in": true, "is": true, "lambda": true,
	"nonlocal": true, "not": true, "or": true, "pass": true, "raise": true,
	"return": true, "try": true, "while": true, "with": true, "yield": true,
}

var multiCharOps = []string{
	"//=", "**=", ">>=", "<<=",
	"//", "**", ">>", "<<", "==", "!=", "<=", ">=", "->", ":=",
	"+=", "-=", "*=", "/=", "%=", "@=", "&=", "|=", "^=",
}

// Lex tokenizes Python 3.14 source code, handling shebangs, comments, INDENT/DEDENT,
// line continuations, raw/byte/triple strings, and PEP 701 f-strings.
func Lex(src []byte) (*LexResult, error) {
	s := string(src)
	// Strip UTF-8 BOM if present.
	s = strings.TrimPrefix(s, "\xef\xbb\xbf")

	l := &lexer{
		src:         s,
		line:        1,
		indentStack: []int{0},
		atLineStart: true,
	}

	// Preserve line-1 shebang if present.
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

	if err := l.run(); err != nil {
		return nil, err
	}

	return &LexResult{
		Shebang: l.shebang,
		Tokens:  l.tokens,
	}, nil
}

type lexer struct {
	src          string
	pos          int
	line         int
	shebang      string
	tokens       []Token
	indentStack  []int
	bracketDepth int
	atLineStart  bool
	hasLineToken bool
}

func (l *lexer) run() error {
	for l.pos < len(l.src) {
		if l.atLineStart && l.bracketDepth == 0 {
			if err := l.handleLineStart(); err != nil {
				return err
			}
			if l.pos >= len(l.src) {
				break
			}
			continue
		}

		ch := l.src[l.pos]

		// Horizontal whitespace inside a line.
		if ch == ' ' || ch == '\t' || ch == '\f' || ch == '\v' {
			l.pos++
			continue
		}

		// Explicit backslash line continuation.
		if ch == '\\' {
			if l.pos+1 < len(l.src) && l.src[l.pos+1] == '\n' {
				l.pos += 2
				l.line++
				continue
			}
			if l.pos+2 < len(l.src) && l.src[l.pos+1] == '\r' && l.src[l.pos+2] == '\n' {
				l.pos += 3
				l.line++
				continue
			}
		}

		// Comment.
		if ch == '#' {
			for l.pos < len(l.src) && l.src[l.pos] != '\n' {
				l.pos++
			}
			continue
		}

		// Newline.
		if ch == '\r' || ch == '\n' {
			if ch == '\r' && l.pos+1 < len(l.src) && l.src[l.pos+1] == '\n' {
				l.pos += 2
			} else {
				l.pos++
			}
			l.line++
			if l.bracketDepth == 0 && l.hasLineToken {
				l.tokens = append(l.tokens, Token{
					Kind:  TokNewline,
					Lit:   "\n",
					Start: l.pos - 1,
					End:   l.pos,
					Line:  l.line - 1,
				})
				l.hasLineToken = false
			}
			if l.bracketDepth == 0 {
				l.atLineStart = true
			}
			continue
		}

		tok, err := l.nextToken()
		if err != nil {
			return err
		}
		l.tokens = append(l.tokens, tok)
		l.hasLineToken = true
	}

	// Ensure trailing NEWLINE if last logical line had tokens.
	if l.hasLineToken {
		l.tokens = append(l.tokens, Token{
			Kind:  TokNewline,
			Lit:   "\n",
			Start: l.pos,
			End:   l.pos,
			Line:  l.line,
		})
		l.hasLineToken = false
	}

	// Close remaining indentation levels.
	for len(l.indentStack) > 1 {
		l.indentStack = l.indentStack[:len(l.indentStack)-1]
		l.tokens = append(l.tokens, Token{
			Kind:  TokDedent,
			Start: l.pos,
			End:   l.pos,
			Line:  l.line,
		})
	}

	l.tokens = append(l.tokens, Token{
		Kind:  TokEOF,
		Start: l.pos,
		End:   l.pos,
		Line:  l.line,
	})
	return nil
}

func (l *lexer) handleLineStart() error {
	startPos := l.pos
	col := 0
	for l.pos < len(l.src) {
		ch := l.src[l.pos]
		if ch == ' ' {
			col++
			l.pos++
		} else if ch == '\t' {
			// Standard Python tab stop = 8.
			col = ((col / 8) + 1) * 8
			l.pos++
		} else if ch == '\f' {
			l.pos++
		} else {
			break
		}
	}

	// Blank line or comment-only line: ignore for INDENT/DEDENT.
	if l.pos >= len(l.src) {
		l.atLineStart = false
		return nil
	}
	ch := l.src[l.pos]
	if ch == '#' {
		for l.pos < len(l.src) && l.src[l.pos] != '\n' {
			l.pos++
		}
		if l.pos < len(l.src) && l.src[l.pos] == '\n' {
			l.pos++
			l.line++
		}
		return nil
	}
	if ch == '\r' || ch == '\n' {
		if ch == '\r' && l.pos+1 < len(l.src) && l.src[l.pos+1] == '\n' {
			l.pos += 2
		} else {
			l.pos++
		}
		l.line++
		return nil
	}

	l.atLineStart = false
	top := l.indentStack[len(l.indentStack)-1]
	if col > top {
		l.indentStack = append(l.indentStack, col)
		l.tokens = append(l.tokens, Token{
			Kind:  TokIndent,
			Start: startPos,
			End:   l.pos,
			Line:  l.line,
		})
	} else if col < top {
		for len(l.indentStack) > 1 && l.indentStack[len(l.indentStack)-1] > col {
			l.indentStack = l.indentStack[:len(l.indentStack)-1]
			l.tokens = append(l.tokens, Token{
				Kind:  TokDedent,
				Start: startPos,
				End:   l.pos,
				Line:  l.line,
			})
		}
		if l.indentStack[len(l.indentStack)-1] != col {
			return fmt.Errorf("line %d: unindent does not match any outer indentation level", l.line)
		}
	}
	return nil
}

func (l *lexer) nextToken() (Token, error) {
	startPos := l.pos
	startLine := l.line
	ch := l.src[l.pos]

	// Check for string / f-string prefix before identifier.
	if prefix, quote, ok := l.matchStringPrefix(); ok {
		return l.lexStringToken(startPos, startLine, prefix, quote)
	}

	// Numeric literal or leading dot float (.5).
	if isASCIIDigit(ch) || (ch == '.' && l.pos+1 < len(l.src) && isASCIIDigit(l.src[l.pos+1])) {
		return l.lexNumber(startPos, startLine), nil
	}

	// Ellipsis '...'
	if strings.HasPrefix(l.src[l.pos:], "...") {
		l.pos += 3
		return Token{Kind: TokOp, Lit: "...", Start: startPos, End: l.pos, Line: startLine}, nil
	}

	// Multi-char operators.
	for _, op := range multiCharOps {
		if strings.HasPrefix(l.src[l.pos:], op) {
			l.pos += len(op)
			return Token{Kind: TokOp, Lit: op, Start: startPos, End: l.pos, Line: startLine}, nil
		}
	}

	// Delimiters and brackets.
	switch ch {
	case '(', '[', '{':
		l.pos++
		l.bracketDepth++
		return Token{Kind: TokDelim, Lit: string(ch), Start: startPos, End: l.pos, Line: startLine}, nil
	case ')', ']', '}':
		l.pos++
		if l.bracketDepth > 0 {
			l.bracketDepth--
		}
		return Token{Kind: TokDelim, Lit: string(ch), Start: startPos, End: l.pos, Line: startLine}, nil
	case ',', ':', ';', '@':
		l.pos++
		return Token{Kind: TokDelim, Lit: string(ch), Start: startPos, End: l.pos, Line: startLine}, nil
	case '.', '+', '-', '*', '/', '%', '&', '|', '^', '~', '<', '>', '=', '!':
		l.pos++
		return Token{Kind: TokOp, Lit: string(ch), Start: startPos, End: l.pos, Line: startLine}, nil
	}

	// Identifier or keyword (ASCII or Unicode).
	r, w := utf8.DecodeRuneInString(l.src[l.pos:])
	if isIdentStart(r) {
		l.pos += w
		for l.pos < len(l.src) {
			r2, w2 := utf8.DecodeRuneInString(l.src[l.pos:])
			if !isIdentContinue(r2) {
				break
			}
			l.pos += w2
		}
		lit := l.src[startPos:l.pos]
		kind := TokIdent
		if pythonKeywords[lit] {
			kind = TokKeyword
		}
		return Token{Kind: kind, Lit: lit, Start: startPos, End: l.pos, Line: startLine}, nil
	}

	l.pos += w
	return Token{Kind: TokOp, Lit: l.src[startPos:l.pos], Start: startPos, End: l.pos, Line: startLine}, nil
}

func (l *lexer) matchStringPrefix() (prefix, quote string, ok bool) {
	rest := l.src[l.pos:]
	if len(rest) == 0 {
		return "", "", false
	}
	// Check 0, 1, or 2 char prefix followed by ' or ".
	for _, plen := range []int{2, 1, 0} {
		if len(rest) <= plen {
			continue
		}
		p := rest[:plen]
		if !isValidStringPrefix(p) {
			continue
		}
		q := rest[plen]
		if q != '\'' && q != '"' {
			continue
		}
		if len(rest) >= plen+3 && rest[plen+1] == q && rest[plen+2] == q {
			return p, rest[plen : plen+3], true
		}
		return p, string(q), true
	}
	return "", "", false
}

func isValidStringPrefix(p string) bool {
	switch strings.ToLower(p) {
	case "", "r", "u", "b", "f", "fr", "rf", "br", "rb":
		return true
	default:
		return false
	}
}

func (l *lexer) lexStringToken(startPos, startLine int, prefix, quote string) (Token, error) {
	l.pos += len(prefix) + len(quote)
	lower := strings.ToLower(prefix)
	isRaw := strings.ContainsRune(lower, 'r')
	isBytes := strings.ContainsRune(lower, 'b')
	isFStr := strings.ContainsRune(lower, 'f')

	if !isFStr {
		contentStart := l.pos
		for l.pos < len(l.src) {
			if strings.HasPrefix(l.src[l.pos:], quote) {
				contentEnd := l.pos
				l.pos += len(quote)
				return Token{
					Kind:  TokString,
					Lit:   l.src[startPos:l.pos],
					Start: startPos,
					End:   l.pos,
					Line:  startLine,
					Str: &StringData{
						Prefix:     prefix,
						Quote:      quote,
						IsRaw:      isRaw,
						IsBytes:    isBytes,
						IsFString:  false,
						RawContent: l.src[contentStart:contentEnd],
					},
				}, nil
			}
			ch := l.src[l.pos]
			if ch == '\n' {
				if len(quote) == 1 {
					return Token{}, fmt.Errorf("line %d: unterminated string literal", startLine)
				}
				l.line++
				l.pos++
				continue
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

	parts, err := l.lexFStringParts(startLine, isRaw, quote)
	if err != nil {
		return Token{}, err
	}
	return Token{
		Kind:  TokFString,
		Lit:   l.src[startPos:l.pos],
		Start: startPos,
		End:   l.pos,
		Line:  startLine,
		Str: &StringData{
			Prefix:    prefix,
			Quote:     quote,
			IsRaw:     isRaw,
			IsBytes:   isBytes,
			IsFString: true,
			FParts:    parts,
		},
	}, nil
}

func (l *lexer) lexFStringParts(startLine int, isRaw bool, quote string) ([]FPart, error) {
	var parts []FPart
	var litBuf strings.Builder

	flushLit := func() {
		if litBuf.Len() > 0 {
			parts = append(parts, FPart{IsExpr: false, RawLit: litBuf.String()})
			litBuf.Reset()
		}
	}

	for l.pos < len(l.src) {
		if strings.HasPrefix(l.src[l.pos:], quote) {
			flushLit()
			l.pos += len(quote)
			return parts, nil
		}
		ch := l.src[l.pos]
		if ch == '\n' {
			if len(quote) == 1 {
				return nil, fmt.Errorf("line %d: unterminated f-string literal", startLine)
			}
			litBuf.WriteByte(ch)
			l.line++
			l.pos++
			continue
		}
		if ch == '\\' {
			if !isRaw && strings.HasPrefix(l.src[l.pos:], `\N{`) {
				closeIdx := strings.IndexByte(l.src[l.pos:], '}')
				if closeIdx > 0 {
					litBuf.WriteString(l.src[l.pos : l.pos+closeIdx+1])
					l.pos += closeIdx + 1
					continue
				}
			}
			litBuf.WriteByte('\\')
			l.pos++
			if l.pos < len(l.src) {
				if l.src[l.pos] == '\r' && l.pos+1 < len(l.src) && l.src[l.pos+1] == '\n' {
					litBuf.WriteString("\r\n")
					l.pos += 2
					l.line++
				} else {
					if l.src[l.pos] == '\n' {
						l.line++
					}
					r, w := utf8.DecodeRuneInString(l.src[l.pos:])
					litBuf.WriteRune(r)
					l.pos += w
				}
			}
			continue
		}
		if ch == '{' {
			if l.pos+1 < len(l.src) && l.src[l.pos+1] == '{' {
				litBuf.WriteString("{{")
				l.pos += 2
				continue
			}
			flushLit()
			exprPart, err := l.lexFStringExpr(startLine, isRaw)
			if err != nil {
				return nil, err
			}
			parts = append(parts, exprPart)
			continue
		}
		if ch == '}' {
			if l.pos+1 < len(l.src) && l.src[l.pos+1] == '}' {
				litBuf.WriteString("}}")
				l.pos += 2
				continue
			}
			return nil, fmt.Errorf("line %d: single '}' in f-string", l.line)
		}
		r, w := utf8.DecodeRuneInString(l.src[l.pos:])
		litBuf.WriteRune(r)
		l.pos += w
	}
	return nil, fmt.Errorf("line %d: unterminated f-string literal", startLine)
}

func (l *lexer) lexFStringExpr(startLine int, isRaw bool) (FPart, error) {
	// Consume '{'.
	l.pos++
	exprTextStart := l.pos
	exprTextEnd := -1
	debugText := ""
	conv := ""
	var specParts []FPart
	var exprTokens []Token

	parenDepth := 0
	for l.pos < len(l.src) {
		ch := l.src[l.pos]

		// Horizontal / newline whitespace inside expression.
		if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' || ch == '\f' || ch == '\v' {
			if ch == '\n' {
				l.line++
			}
			l.pos++
			continue
		}

		// Explicit backslash continuation inside expression.
		if ch == '\\' {
			if l.pos+1 < len(l.src) && l.src[l.pos+1] == '\n' {
				l.pos += 2
				l.line++
				continue
			}
			if l.pos+2 < len(l.src) && l.src[l.pos+1] == '\r' && l.src[l.pos+2] == '\n' {
				l.pos += 3
				l.line++
				continue
			}
		}

		// Comment inside multiline f-string expression (PEP 701).
		if ch == '#' {
			for l.pos < len(l.src) && l.src[l.pos] != '\n' {
				l.pos++
			}
			continue
		}

		if parenDepth == 0 {
			// Check conversion (!r, !s, !a) vs != operator.
			if ch == '!' && l.pos+1 < len(l.src) && l.src[l.pos+1] != '=' {
				c := l.src[l.pos+1]
				if c == 'r' || c == 's' || c == 'a' {
					if exprTextEnd < 0 {
						exprTextEnd = l.pos
					}
					conv = "!" + string(c)
					l.pos += 2
					l.skipFExprWS()
					if l.pos < len(l.src) && l.src[l.pos] == ':' {
						var err error
						specParts, err = l.lexFStringSpec(startLine, isRaw)
						if err != nil {
							return FPart{}, err
						}
						return FPart{
							IsExpr:     true,
							ExprTokens: exprTokens,
							DebugText:  debugText,
							Conversion: conv,
							SpecParts:  specParts,
						}, nil
					}
					if l.pos < len(l.src) && l.src[l.pos] == '}' {
						l.pos++
						return FPart{
							IsExpr:     true,
							ExprTokens: exprTokens,
							DebugText:  debugText,
							Conversion: conv,
						}, nil
					}
					return FPart{}, fmt.Errorf("line %d: unexpected character after conversion in f-string", l.line)
				}
			}

			// Check format spec ':'.
			if ch == ':' && !(l.pos+1 < len(l.src) && l.src[l.pos+1] == '=') {
				if exprTextEnd < 0 {
					exprTextEnd = l.pos
				}
				var err error
				specParts, err = l.lexFStringSpec(startLine, isRaw)
				if err != nil {
					return FPart{}, err
				}
				return FPart{
					IsExpr:     true,
					ExprTokens: exprTokens,
					DebugText:  debugText,
					Conversion: conv,
					SpecParts:  specParts,
				}, nil
			}

			// Check debug specifier '=' (not ==, !=, <=, >=, :=).
			if ch == '=' && l.isDebugEquals() {
				// DebugText includes everything from after '{' up through '=' and trailing spaces before ! / : / }.
				l.pos++
				l.skipFExprWS()
				debugText = l.src[exprTextStart:l.pos]
				continue
			}

			// Closing '}'.
			if ch == '}' {
				l.pos++
				return FPart{
					IsExpr:     true,
					ExprTokens: exprTokens,
					DebugText:  debugText,
					Conversion: conv,
					SpecParts:  specParts,
				}, nil
			}
		}

		// Lex next Python token inside expression.
		if prefix, quote, ok := l.matchStringPrefix(); ok {
			tok, err := l.lexStringToken(l.pos, l.line, prefix, quote)
			if err != nil {
				return FPart{}, err
			}
			exprTokens = append(exprTokens, tok)
			continue
		}

		tok, err := l.nextTokenForFExpr(&parenDepth)
		if err != nil {
			return FPart{}, err
		}
		exprTokens = append(exprTokens, tok)
	}
	return FPart{}, fmt.Errorf("line %d: unterminated '{' in f-string", startLine)
}

func (l *lexer) isDebugEquals() bool {
	if l.pos+1 < len(l.src) && l.src[l.pos+1] == '=' {
		return false
	}
	if l.pos > 0 {
		switch l.src[l.pos-1] {
		case ':', '!', '<', '>', '=':
			return false
		}
	}
	return true
}

func (l *lexer) skipFExprWS() {
	for l.pos < len(l.src) {
		ch := l.src[l.pos]
		if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' {
			if ch == '\n' {
				l.line++
			}
			l.pos++
			continue
		}
		break
	}
}

func (l *lexer) nextTokenForFExpr(parenDepth *int) (Token, error) {
	startPos := l.pos
	startLine := l.line
	ch := l.src[l.pos]

	if isASCIIDigit(ch) || (ch == '.' && l.pos+1 < len(l.src) && isASCIIDigit(l.src[l.pos+1])) {
		return l.lexNumber(startPos, startLine), nil
	}
	if strings.HasPrefix(l.src[l.pos:], "...") {
		l.pos += 3
		return Token{Kind: TokOp, Lit: "...", Start: startPos, End: l.pos, Line: startLine}, nil
	}
	for _, op := range multiCharOps {
		if strings.HasPrefix(l.src[l.pos:], op) {
			l.pos += len(op)
			return Token{Kind: TokOp, Lit: op, Start: startPos, End: l.pos, Line: startLine}, nil
		}
	}
	switch ch {
	case '(', '[', '{':
		*parenDepth++
		l.pos++
		return Token{Kind: TokDelim, Lit: string(ch), Start: startPos, End: l.pos, Line: startLine}, nil
	case ')', ']', '}':
		*parenDepth--
		l.pos++
		return Token{Kind: TokDelim, Lit: string(ch), Start: startPos, End: l.pos, Line: startLine}, nil
	case ',', ':', ';', '@':
		l.pos++
		return Token{Kind: TokDelim, Lit: string(ch), Start: startPos, End: l.pos, Line: startLine}, nil
	case '.', '+', '-', '*', '/', '%', '&', '|', '^', '~', '<', '>', '=', '!':
		l.pos++
		return Token{Kind: TokOp, Lit: string(ch), Start: startPos, End: l.pos, Line: startLine}, nil
	}

	r, w := utf8.DecodeRuneInString(l.src[l.pos:])
	if isIdentStart(r) {
		l.pos += w
		for l.pos < len(l.src) {
			r2, w2 := utf8.DecodeRuneInString(l.src[l.pos:])
			if !isIdentContinue(r2) {
				break
			}
			l.pos += w2
		}
		lit := l.src[startPos:l.pos]
		kind := TokIdent
		if pythonKeywords[lit] {
			kind = TokKeyword
		}
		return Token{Kind: kind, Lit: lit, Start: startPos, End: l.pos, Line: startLine}, nil
	}

	l.pos += w
	return Token{Kind: TokOp, Lit: l.src[startPos:l.pos], Start: startPos, End: l.pos, Line: startLine}, nil
}

func (l *lexer) lexFStringSpec(startLine int, isRaw bool) ([]FPart, error) {
	// Consume ':'.
	l.pos++
	var parts []FPart
	var litBuf strings.Builder
	flushLit := func() {
		if litBuf.Len() > 0 {
			parts = append(parts, FPart{IsExpr: false, RawLit: litBuf.String()})
			litBuf.Reset()
		}
	}

	for l.pos < len(l.src) {
		ch := l.src[l.pos]
		if ch == '}' {
			flushLit()
			l.pos++
			return parts, nil
		}
		if ch == '{' {
			flushLit()
			nested, err := l.lexFStringExpr(startLine, isRaw)
			if err != nil {
				return nil, err
			}
			parts = append(parts, nested)
			continue
		}
		if ch == '\n' {
			l.line++
		}
		if ch == '\\' && l.pos+1 < len(l.src) {
			litBuf.WriteByte('\\')
			l.pos++
			r, w := utf8.DecodeRuneInString(l.src[l.pos:])
			if r == '\n' {
				l.line++
			}
			litBuf.WriteRune(r)
			l.pos += w
			continue
		}
		r, w := utf8.DecodeRuneInString(l.src[l.pos:])
		litBuf.WriteRune(r)
		l.pos += w
	}
	return nil, fmt.Errorf("line %d: unterminated format spec in f-string", startLine)
}

func (l *lexer) lexNumber(startPos, startLine int) Token {
	isFloatOrComplex := false
	if l.src[l.pos] == '0' && l.pos+1 < len(l.src) {
		n := l.src[l.pos+1]
		switch n {
		case 'x', 'X':
			l.pos += 2
			for l.pos < len(l.src) && (isHexDigit(l.src[l.pos]) || l.src[l.pos] == '_') {
				l.pos++
			}
			return Token{Kind: TokNumber, Lit: l.src[startPos:l.pos], Start: startPos, End: l.pos, Line: startLine, IsInt: true}
		case 'b', 'B':
			l.pos += 2
			for l.pos < len(l.src) && (l.src[l.pos] == '0' || l.src[l.pos] == '1' || l.src[l.pos] == '_') {
				l.pos++
			}
			return Token{Kind: TokNumber, Lit: l.src[startPos:l.pos], Start: startPos, End: l.pos, Line: startLine, IsInt: true}
		case 'o', 'O':
			l.pos += 2
			for l.pos < len(l.src) && ((l.src[l.pos] >= '0' && l.src[l.pos] <= '7') || l.src[l.pos] == '_') {
				l.pos++
			}
			return Token{Kind: TokNumber, Lit: l.src[startPos:l.pos], Start: startPos, End: l.pos, Line: startLine, IsInt: true}
		}
	}

	if l.src[l.pos] == '.' {
		isFloatOrComplex = true
		l.pos++
	}
	for l.pos < len(l.src) && (isASCIIDigit(l.src[l.pos]) || l.src[l.pos] == '_') {
		l.pos++
	}
	if l.pos < len(l.src) && l.src[l.pos] == '.' {
		isFloatOrComplex = true
		l.pos++
		for l.pos < len(l.src) && (isASCIIDigit(l.src[l.pos]) || l.src[l.pos] == '_') {
			l.pos++
		}
	}
	if l.pos < len(l.src) && (l.src[l.pos] == 'e' || l.src[l.pos] == 'E') {
		isFloatOrComplex = true
		l.pos++
		if l.pos < len(l.src) && (l.src[l.pos] == '+' || l.src[l.pos] == '-') {
			l.pos++
		}
		for l.pos < len(l.src) && (isASCIIDigit(l.src[l.pos]) || l.src[l.pos] == '_') {
			l.pos++
		}
	}
	if l.pos < len(l.src) && (l.src[l.pos] == 'j' || l.src[l.pos] == 'J') {
		isFloatOrComplex = true
		l.pos++
	}

	return Token{
		Kind:  TokNumber,
		Lit:   l.src[startPos:l.pos],
		Start: startPos,
		End:   l.pos,
		Line:  startLine,
		IsInt: !isFloatOrComplex,
	}
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func isHexDigit(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

func isIdentStart(r rune) bool {
	return r == '_' || unicode.IsLetter(r)
}

func isIdentContinue(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}
