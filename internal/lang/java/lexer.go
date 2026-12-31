package java

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

type tokenKind int

const (
	tokIdent tokenKind = iota
	tokInt
	tokFloat
	tokString
	tokTextBlock
	tokChar
	tokPunct
)

type token struct {
	kind tokenKind
	raw  string
}

func lexJava(src []byte) []token {
	s := string(src)
	n := len(s)
	i := 0
	var out []token

	for i < n {
		c := s[i]

		// Whitespace
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\f' {
			i++
			continue
		}

		// Line comment //
		if c == '/' && i+1 < n && s[i+1] == '/' {
			i += 2
			for i < n && s[i] != '\n' {
				i++
			}
			continue
		}

		// Block / Javadoc comment /* ... */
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

		// Text block """...""" (Java 15+)
		if c == '"' && i+2 < n && s[i+1] == '"' && s[i+2] == '"' {
			start := i
			i += 3
			for i < n {
				if s[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if s[i] == '"' && i+2 < n && s[i+1] == '"' && s[i+2] == '"' {
					i += 3
					break
				}
				i++
			}
			out = append(out, token{kind: tokTextBlock, raw: s[start:i]})
			continue
		}

		// String or char literal
		if c == '"' || c == '\'' {
			start := i
			quote := c
			i++
			for i < n {
				if s[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if s[i] == quote {
					i++
					break
				}
				if s[i] == '\n' {
					break
				}
				i++
			}
			kind := tokString
			if quote == '\'' {
				kind = tokChar
			}
			out = append(out, token{kind: kind, raw: s[start:i]})
			continue
		}

		// Numeric literal
		if isDigit(c) || (c == '.' && i+1 < n && isDigit(s[i+1])) {
			end := scanJavaNumber(s, i)
			raw := s[i:end]
			out = append(out, token{kind: classifyJavaNumber(raw), raw: raw})
			i = end
			continue
		}

		// Identifier
		if isJavaIdentStart(s, i) {
			start := i
			_, size := utf8.DecodeRuneInString(s[i:])
			i += size
			for i < n && isJavaIdentPart(s, i) {
				_, sz := utf8.DecodeRuneInString(s[i:])
				i += sz
			}
			out = append(out, token{kind: tokIdent, raw: s[start:i]})
			continue
		}

		// Punctuator
		pEnd := scanJavaPunct(s, i)
		out = append(out, token{kind: tokPunct, raw: s[i:pEnd]})
		i = pEnd
	}
	return out
}

func scanJavaNumber(s string, start int) int {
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
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || c == '.' {
			i++
			continue
		}
		break
	}
	return i
}

func classifyJavaNumber(raw string) tokenKind {
	lower := strings.ToLower(strings.ReplaceAll(raw, "_", ""))
	if strings.ContainsRune(lower, '.') {
		return tokFloat
	}
	if strings.HasPrefix(lower, "0x") {
		if strings.ContainsAny(lower, "p") {
			return tokFloat
		}
		return tokInt
	}
	if strings.HasPrefix(lower, "0b") {
		return tokInt
	}
	if strings.HasSuffix(lower, "f") || strings.HasSuffix(lower, "d") || strings.ContainsRune(lower, 'e') {
		return tokFloat
	}
	return tokInt
}

func scanJavaPunct(s string, i int) int {
	n := len(s)
	if i+4 <= n && s[i:i+4] == ">>>=" {
		return i + 4
	}
	if i+3 <= n {
		tri := s[i : i+3]
		if tri == ">>>" || tri == "<<=" || tri == ">>=" || tri == "..." {
			return i + 3
		}
	}
	if i+2 <= n {
		di := s[i : i+2]
		switch di {
		case "->", "::", "++", "--", "<<", ">>", "<=", ">=", "==", "!=",
			"&&", "||", "+=", "-=", "*=", "/=", "%=", "&=", "^=", "|=":
			return i + 2
		}
	}
	return i + 1
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

func isJavaIdentStart(s string, i int) bool {
	c := s[i]
	if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || c == '$' {
		return true
	}
	if c >= 0x80 {
		r, _ := utf8.DecodeRuneInString(s[i:])
		return unicode.IsLetter(r)
	}
	return false
}

func isJavaIdentPart(s string, i int) bool {
	c := s[i]
	if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '$' {
		return true
	}
	if c >= 0x80 {
		r, _ := utf8.DecodeRuneInString(s[i:])
		return unicode.IsLetter(r) || unicode.IsDigit(r)
	}
	return false
}
