package clang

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
	tokChar
	tokPunct
	tokDirective
	tokHeaderName // <...> inside #include
)

type token struct {
	kind    tokenKind
	raw     string
	ppKind  string  // lowercase directive name when kind == tokDirective (e.g. "include", "define")
	ppParts []token // sub-tokens inside directive (excluding leading '#')
}

func lexC(src []byte) []token {
	s := string(src)
	n := len(s)
	i := 0
	atLineStart := true
	var out []token

	for i < n {
		c := s[i]

		// Line splicing outside comments/strings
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

		// Horizontal whitespace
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

		// Preprocessor directive at logical line start
		if atLineStart && c == '#' {
			// Check for %: digraph? Standard C uses '#'.
			start := i
			i++ // skip '#'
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
							break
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
					quote := ch
					i++
					for i < n {
						if s[i] == '\\' && i+1 < n {
							if s[i+1] == '\r' && i+2 < n && s[i+2] == '\n' {
								i += 3
								continue
							}
							i += 2
							continue
						}
						if s[i] == quote || s[i] == '\n' {
							if s[i] == quote {
								i++
							}
							break
						}
						i++
					}
					continue
				}
				i++
			}
			rawDir := strings.TrimRight(s[start:i], "\r\n")
			tok := parseDirectiveToken(rawDir)
			out = append(out, tok)
			atLineStart = true
			continue
		}

		atLineStart = false

		// Prefixed string or char literal: u8"...", u"...", U"...", L"...", u'...', U'...', L'...'
		if pLen := matchLiteralPrefix(s, i); pLen > 0 {
			quotePos := i + pLen
			quote := s[quotePos]
			end := scanQuoted(s, quotePos, quote)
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
			kind := tokString
			if c == '\'' {
				kind = tokChar
			}
			out = append(out, token{kind: kind, raw: s[i:end]})
			i = end
			continue
		}

		// Number literal (including .5)
		if isDigit(c) || (c == '.' && i+1 < n && isDigit(s[i+1])) {
			end := scanPPNumber(s, i)
			raw := s[i:end]
			kind := classifyNumber(raw)
			out = append(out, token{kind: kind, raw: raw})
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

		// Punctuators (longest match)
		pEnd := scanPunctuator(s, i)
		out = append(out, token{kind: tokPunct, raw: s[i:pEnd]})
		i = pEnd
	}

	return out
}

func parseDirectiveToken(rawDir string) token {
	// Strip line splices and comments inside directive when tokenizing ppParts.
	body := stripDirectiveCommentsAndSplices(rawDir)
	// Skip leading '#'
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
	// directive name ("include" / "include_next")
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
	rest := lexDirectiveParts(s[i:])
	parts = append(parts, rest...)
	return parts
}

func matchLiteralPrefix(s string, i int) int {
	n := len(s)
	if i+2 < n && s[i] == 'u' && s[i+1] == '8' && s[i+2] == '"' {
		return 2
	}
	if i+1 < n && (s[i] == 'u' || s[i] == 'U' || s[i] == 'L') && (s[i+1] == '"' || s[i+1] == '\'') {
		return 1
	}
	return 0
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
		if c == '\'' && i+1 < n && (isIdentCont(s[i+1])) {
			// C23 digit separator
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
	lower := strings.ToLower(raw)
	if strings.ContainsRune(lower, '.') {
		return tokFloat
	}
	isHex := strings.HasPrefix(lower, "0x")
	if isHex {
		if strings.ContainsAny(lower, "p") {
			return tokFloat
		}
		return tokInt
	}
	// Non-hex: exponent 'e' or float suffix 'f'
	if strings.ContainsAny(lower, "ef") {
		return tokFloat
	}
	return tokInt
}

func scanPunctuator(s string, i int) int {
	n := len(s)
	if i+3 <= n {
		tri := s[i : i+3]
		if tri == "..." || tri == "<<=" || tri == ">>=" {
			return i + 3
		}
	}
	if i+2 <= n {
		di := s[i : i+2]
		switch di {
		case "->", "++", "--", "<<", ">>", "<=", ">=", "==", "!=",
			"&&", "||", "+=", "-=", "*=", "/=", "%=", "&=", "^=", "|=", "##":
			return i + 2
		}
	}
	return i + 1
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
