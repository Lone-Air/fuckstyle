package cpp

import (
	"strings"
	"unicode"
)

type tokenKind int

const (
	tokIdent tokenKind = iota
	tokInt
	tokFloat
	tokString
	tokRawString
	tokChar
	tokPunct
	tokDirective
	tokHeaderName
)

type token struct {
	kind    tokenKind
	raw     string
	ppKind  string
	ppParts []token
}

func lexCpp(src []byte) []token {
	s := string(src)
	n := len(s)
	i := 0
	atLineStart := true
	var out []token

	for i < n {
		c := s[i]

		// Line splice
		if c == '\\' {
			if i+1 < n && s[i+1] == '\n' {
				i += 2
				continue
			}
			if i+2 < n && s[i+1] == '\r' && s[i+2] == '\n' {
				i += 3
				continue
			}
		}

		// Whitespace
		if c == ' ' || c == '\t' || c == '\v' || c == '\f' || c == '\r' {
			i++
			continue
		}
		if c == '\n' {
			atLineStart = true
			i++
			continue
		}

		// Line comment //
		if c == '/' && i+1 < n && s[i+1] == '/' {
			i += 2
			for i < n {
				if s[i] == '\\' {
					if i+1 < n && s[i+1] == '\n' {
						i += 2
						continue
					}
					if i+2 < n && s[i+1] == '\r' && s[i+2] == '\n' {
						i += 3
						continue
					}
				}
				if s[i] == '\n' {
					atLineStart = true
					i++
					break
				}
				i++
			}
			continue
		}

		// Block comment /* ... */
		if c == '/' && i+1 < n && s[i+1] == '*' {
			i += 2
			for i+1 < n {
				if s[i] == '*' && s[i+1] == '/' {
					i += 2
					break
				}
				i++
			}
			if i == n-1 {
				i = n
			}
			continue
		}

		// Preprocessor directive
		if atLineStart && c == '#' {
			start := i
			i++
			for i < n {
				ch := s[i]
				if ch == '\\' {
					if i+1 < n && s[i+1] == '\n' {
						i += 2
						continue
					}
					if i+2 < n && s[i+1] == '\r' && s[i+2] == '\n' {
						i += 3
						continue
					}
					i++
					continue
				}
				if ch == '\n' {
					i++
					break
				}
				if ch == '/' && i+1 < n && s[i+1] == '/' {
					i += 2
					for i < n && s[i] != '\n' {
						if s[i] == '\\' && i+1 < n && s[i+1] == '\n' {
							i += 2
							continue
						}
						i++
					}
					continue
				}
				if ch == '/' && i+1 < n && s[i+1] == '*' {
					i += 2
					for i+1 < n {
						if s[i] == '*' && s[i+1] == '/' {
							i += 2
							break
						}
						i++
					}
					if i == n-1 {
						i = n
					}
					continue
				}
				if ch == '"' || ch == '\'' {
					end := scanQuoted(s, i, ch)
					i = end
					continue
				}
				i++
			}
			rawDir := strings.TrimRight(s[start:i], "\r\n")
			out = append(out, parseDirectiveToken(rawDir))
			atLineStart = true
			continue
		}

		atLineStart = false

		// Raw string literal: R"d(...)d", u8R"...", uR"...", UR"...", LR"..."
		if pLen := matchRawStringPrefix(s, i); pLen > 0 {
			end := scanRawString(s, i+pLen)
			// Optional user-defined literal suffix
			end = scanIdentSuffix(s, end)
			out = append(out, token{kind: tokRawString, raw: s[i:end]})
			i = end
			continue
		}

		// Prefixed string or char literal
		if pLen := matchLiteralPrefix(s, i); pLen > 0 {
			quotePos := i + pLen
			quote := s[quotePos]
			end := scanQuoted(s, quotePos, quote)
			end = scanIdentSuffix(s, end)
			kind := tokString
			if quote == '\'' {
				kind = tokChar
			}
			out = append(out, token{kind: kind, raw: s[i:end]})
			i = end
			continue
		}

		// Plain string or char literal
		if c == '"' || c == '\'' {
			end := scanQuoted(s, i, c)
			end = scanIdentSuffix(s, end)
			kind := tokString
			if c == '\'' {
				kind = tokChar
			}
			out = append(out, token{kind: kind, raw: s[i:end]})
			i = end
			continue
		}

		// Number literal
		if isDigit(c) || (c == '.' && i+1 < n && isDigit(s[i+1])) {
			end := scanPPNumber(s, i)
			raw := s[i:end]
			out = append(out, token{kind: classifyNumber(raw), raw: raw})
			i = end
			continue
		}

		// Identifier
		if isIdentStart(c) {
			start := i
			i++
			for i < n && isIdentCont(s[i]) {
				i++
			}
			out = append(out, token{kind: tokIdent, raw: s[start:i]})
			continue
		}

		// Punctuator
		pEnd := scanPunctuator(s, i)
		out = append(out, token{kind: tokPunct, raw: s[i:pEnd]})
		i = pEnd
	}

	return out
}

func matchRawStringPrefix(s string, i int) int {
	n := len(s)
	if i+3 < n && s[i] == 'u' && s[i+1] == '8' && s[i+2] == 'R' && s[i+3] == '"' {
		return 3
	}
	if i+2 < n && (s[i] == 'u' || s[i] == 'U' || s[i] == 'L') && s[i+1] == 'R' && s[i+2] == '"' {
		return 2
	}
	if i+1 < n && s[i] == 'R' && s[i+1] == '"' {
		return 1
	}
	return 0
}

func scanRawString(s string, quotePos int) int {
	n := len(s)
	i := quotePos + 1
	delimStart := i
	for i < n && s[i] != '(' && s[i] != '\n' {
		i++
	}
	if i >= n || s[i] != '(' {
		return scanQuoted(s, quotePos, '"')
	}
	delim := s[delimStart:i]
	i++ // skip '('
	endMarker := ")" + delim + "\""
	if idx := strings.Index(s[i:], endMarker); idx >= 0 {
		return i + idx + len(endMarker)
	}
	return n
}

func matchLiteralPrefix(s string, i int) int {
	n := len(s)
	if i+2 < n && s[i] == 'u' && s[i+1] == '8' && (s[i+2] == '"' || s[i+2] == '\'') {
		return 2
	}
	if i+1 < n && (s[i] == 'u' || s[i] == 'U' || s[i] == 'L') && (s[i+1] == '"' || s[i+1] == '\'') {
		return 1
	}
	return 0
}

func scanIdentSuffix(s string, i int) int {
	if i < len(s) && isIdentStart(s[i]) {
		i++
		for i < len(s) && isIdentCont(s[i]) {
			i++
		}
	}
	return i
}

func scanQuoted(s string, start int, quote byte) int {
	n := len(s)
	i := start + 1
	for i < n {
		c := s[i]
		if c == '\\' && i+1 < n {
			if s[i+1] == '\r' && i+2 < n && s[i+2] == '\n' {
				i += 3
				continue
			}
			i += 2
			continue
		}
		if c == quote {
			return i + 1
		}
		if c == '\n' {
			return i
		}
		i++
	}
	return n
}

func scanPPNumber(s string, start int) int {
	n := len(s)
	i := start
	if s[i] == '.' {
		i++
	}
	for i < n {
		c := s[i]
		if (c == 'e' || c == 'E' || c == 'p' || c == 'P') && i+1 < n && (s[i+1] == '+' || s[i+1] == '-') {
			i += 2
			continue
		}
		if c == '\'' && i+1 < n && isIdentCont(s[i+1]) {
			i += 2
			continue
		}
		if isIdentCont(c) || c == '.' {
			i++
			continue
		}
		break
	}
	return i
}

func classifyNumber(raw string) tokenKind {
	lower := strings.ToLower(strings.ReplaceAll(raw, "'", ""))
	if strings.ContainsRune(lower, '.') {
		return tokFloat
	}
	if strings.HasPrefix(lower, "0x") {
		if strings.ContainsAny(lower, "p") {
			return tokFloat
		}
		return tokInt
	}
	if strings.ContainsAny(lower, "ef") {
		return tokFloat
	}
	return tokInt
}

func scanPunctuator(s string, i int) int {
	n := len(s)
	if i+3 <= n {
		tri := s[i : i+3]
		if tri == "..." || tri == "<<=" || tri == ">>=" || tri == "<=>" || tri == "->*" {
			return i + 3
		}
	}
	if i+2 <= n {
		di := s[i : i+2]
		switch di {
		case "::", "->", ".*", "++", "--", "<<", ">>", "<=", ">=", "==", "!=",
			"&&", "||", "+=", "-=", "*=", "/=", "%=", "&=", "^=", "|=", "##":
			return i + 2
		}
	}
	return i + 1
}

func parseDirectiveToken(rawDir string) token {
	body := stripDirectiveCommentsAndSplices(rawDir)
	pos := 0
	for pos < len(body) && (body[pos] == ' ' || body[pos] == '\t') {
		pos++
	}
	if pos < len(body) && body[pos] == '#' {
		pos++
	}
	parts := lexDirectiveParts(body[pos:])
	ppKind := ""
	if len(parts) > 0 && parts[0].kind == tokIdent {
		ppKind = parts[0].raw
	}
	if ppKind == "include" || ppKind == "include_next" {
		parts = relexIncludeParts(body[pos:])
	}
	return token{
		kind:    tokDirective,
		raw:     rawDir,
		ppKind:  ppKind,
		ppParts: parts,
	}
}

func stripDirectiveCommentsAndSplices(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	n := len(raw)
	i := 0
	for i < n {
		c := raw[i]
		if c == '\\' {
			if i+1 < n && raw[i+1] == '\n' {
				i += 2
				continue
			}
			if i+2 < n && raw[i+1] == '\r' && raw[i+2] == '\n' {
				i += 3
				continue
			}
		}
		if c == '"' || c == '\'' {
			end := scanQuoted(raw, i, c)
			b.WriteString(raw[i:end])
			i = end
			continue
		}
		if c == '/' && i+1 < n && raw[i+1] == '/' {
			break
		}
		if c == '/' && i+1 < n && raw[i+1] == '*' {
			i += 2
			for i+1 < n {
				if raw[i] == '*' && raw[i+1] == '/' {
					i += 2
					break
				}
				i++
			}
			if i == n-1 {
				i = n
			}
			b.WriteByte(' ')
			continue
		}
		b.WriteByte(c)
		i++
	}
	return b.String()
}

func lexDirectiveParts(s string) []token {
	var parts []token
	n := len(s)
	i := 0
	for i < n {
		c := s[i]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\v' || c == '\f' {
			i++
			continue
		}
		if pLen := matchLiteralPrefix(s, i); pLen > 0 {
			q := s[i+pLen]
			end := scanQuoted(s, i+pLen, q)
			kind := tokString
			if q == '\'' {
				kind = tokChar
			}
			parts = append(parts, token{kind: kind, raw: s[i:end]})
			i = end
			continue
		}
		if c == '"' || c == '\'' {
			end := scanQuoted(s, i, c)
			kind := tokString
			if c == '\'' {
				kind = tokChar
			}
			parts = append(parts, token{kind: kind, raw: s[i:end]})
			i = end
			continue
		}
		if isDigit(c) || (c == '.' && i+1 < n && isDigit(s[i+1])) {
			end := scanPPNumber(s, i)
			raw := s[i:end]
			parts = append(parts, token{kind: classifyNumber(raw), raw: raw})
			i = end
			continue
		}
		if isIdentStart(c) {
			start := i
			i++
			for i < n && isIdentCont(s[i]) {
				i++
			}
			parts = append(parts, token{kind: tokIdent, raw: s[start:i]})
			continue
		}
		pEnd := scanPunctuator(s, i)
		parts = append(parts, token{kind: tokPunct, raw: s[i:pEnd]})
		i = pEnd
	}
	return parts
}

func relexIncludeParts(s string) []token {
	var parts []token
	n := len(s)
	i := 0
	for i < n && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	start := i
	for i < n && isIdentCont(s[i]) {
		i++
	}
	if i > start {
		parts = append(parts, token{kind: tokIdent, raw: s[start:i]})
	}
	for i < n && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	if i < n && s[i] == '<' {
		end := i + 1
		for end < n && s[end] != '>' {
			end++
		}
		if end < n && s[end] == '>' {
			end++
		}
		parts = append(parts, token{kind: tokHeaderName, raw: s[i:end]})
		return parts
	}
	parts = append(parts, lexDirectiveParts(s[i:])...)
	return parts
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

func isIdentStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || (c >= 0x80 && unicode.IsLetter(rune(c)))
}

func isIdentCont(c byte) bool {
	return isIdentStart(c) || isDigit(c)
}
