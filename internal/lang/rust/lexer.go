package rust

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
	tokRawString
	tokChar
	tokLifetime
	tokPunct
)

type token struct {
	kind tokenKind
	raw  string
}

func lexRust(src []byte) []token {
	s := string(src)
	n := len(s)
	i := 0
	var out []token

	for i < n {
		c := s[i]

		// Whitespace
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			i++
			continue
		}

		// Line comment // (including /// and //!)
		if c == '/' && i+1 < n && s[i+1] == '/' {
			i += 2
			for i < n && s[i] != '\n' {
				i++
			}
			continue
		}

		// Nested block comment /* ... /* ... */ ... */
		if c == '/' && i+1 < n && s[i+1] == '*' {
			i += 2
			depth := 1
			for i < n && depth > 0 {
				if s[i] == '/' && i+1 < n && s[i+1] == '*' {
					depth++
					i += 2
					continue
				}
				if s[i] == '*' && i+1 < n && s[i+1] == '/' {
					depth--
					i += 2
					continue
				}
				i++
			}
			continue
		}

		// Raw strings: r"...", r#"..."#, br"...", br#"..."#, cr"...", cr#"..."#
		if end, ok := tryScanRustRawString(s, i); ok {
			out = append(out, token{kind: tokRawString, raw: s[i:end]})
			i = end
			continue
		}

		// Raw identifier: r#ident (not r#"...")
		if c == 'r' && i+2 < n && s[i+1] == '#' && isRustIdentStart(s, i+2) {
			start := i
			i += 2
			_, sz := utf8.DecodeRuneInString(s[i:])
			i += sz
			for i < n && isRustIdentCont(s, i) {
				_, sz2 := utf8.DecodeRuneInString(s[i:])
				i += sz2
			}
			out = append(out, token{kind: tokIdent, raw: s[start:i]})
			continue
		}

		// Byte / C string literal: b"..." or c"..."
		if (c == 'b' || c == 'c') && i+1 < n && s[i+1] == '"' {
			end := scanRustQuoted(s, i+1, '"')
			out = append(out, token{kind: tokString, raw: s[i:end]})
			i = end
			continue
		}

		// Byte char literal: b'...'
		if c == 'b' && i+1 < n && s[i+1] == '\'' {
			end := scanRustQuoted(s, i+1, '\'')
			out = append(out, token{kind: tokChar, raw: s[i:end]})
			i = end
			continue
		}

		// Regular string literal "..."
		if c == '"' {
			end := scanRustQuoted(s, i, '"')
			out = append(out, token{kind: tokString, raw: s[i:end]})
			i = end
			continue
		}

		// Char literal vs Lifetime ('a vs 'a' vs '\n')
		if c == '\'' {
			if end, ok := tryScanRustChar(s, i); ok {
				out = append(out, token{kind: tokChar, raw: s[i:end]})
				i = end
				continue
			}
			// Lifetime or loop label: 'ident or '_
			start := i
			i++
			for i < n && isRustIdentCont(s, i) {
				_, sz := utf8.DecodeRuneInString(s[i:])
				i += sz
			}
			out = append(out, token{kind: tokLifetime, raw: s[start:i]})
			continue
		}

		// Numeric literal (note: `0..10` and `0.method()` must NOT consume `..` or `.ident`!)
		if isDigit(c) {
			end, isFloat := scanRustNumber(s, i)
			kind := tokInt
			if isFloat {
				kind = tokFloat
			}
			out = append(out, token{kind: kind, raw: s[i:end]})
			i = end
			continue
		}

		// Identifier
		if isRustIdentStart(s, i) {
			start := i
			_, sz := utf8.DecodeRuneInString(s[i:])
			i += sz
			for i < n && isRustIdentCont(s, i) {
				_, sz2 := utf8.DecodeRuneInString(s[i:])
				i += sz2
			}
			out = append(out, token{kind: tokIdent, raw: s[start:i]})
			continue
		}

		// Punctuator
		pEnd := scanRustPunct(s, i)
		out = append(out, token{kind: tokPunct, raw: s[i:pEnd]})
		i = pEnd
	}
	return out
}

func tryScanRustRawString(s string, i int) (int, bool) {
	n := len(s)
	j := i
	if j < n && (s[j] == 'b' || s[j] == 'c') {
		j++
	}
	if j >= n || s[j] != 'r' {
		return 0, false
	}
	j++
	hashes := 0
	for j < n && s[j] == '#' {
		hashes++
		j++
	}
	if j >= n || s[j] != '"' {
		return 0, false
	}
	j++ // skip opening '"'
	endMarker := `"` + strings.Repeat("#", hashes)
	if idx := strings.Index(s[j:], endMarker); idx >= 0 {
		return j + idx + len(endMarker), true
	}
	return n, true
}

func scanRustQuoted(s string, quotePos int, quote byte) int {
	n := len(s)
	i := quotePos + 1
	for i < n {
		if s[i] == '\\' && i+1 < n {
			i += 2
			continue
		}
		if s[i] == quote {
			return i + 1
		}
		i++
	}
	return n
}

func tryScanRustChar(s string, i int) (int, bool) {
	n := len(s)
	if i+2 >= n || s[i] != '\'' {
		return 0, false
	}
	j := i + 1
	if s[j] == '\\' {
		// Escaped char literal: '\n', '\x41', '\u{1234}'
		j++
		if j >= n {
			return 0, false
		}
		for j < n && s[j] != '\'' && s[j] != '\n' {
			j++
		}
		if j < n && s[j] == '\'' {
			return j + 1, true
		}
		return 0, false
	}
	// Single unicode scalar value followed immediately by '\''
	r, sz := utf8.DecodeRuneInString(s[j:])
	if r == '\n' || r == '\r' || r == '\'' {
		return 0, false
	}
	if j+sz < n && s[j+sz] == '\'' {
		return j + sz + 1, true
	}
	return 0, false
}

func scanRustNumber(s string, start int) (int, bool) {
	n := len(s)
	i := start
	isFloat := false

	// Base prefix: 0x, 0b, 0o
	if s[i] == '0' && i+1 < n && (s[i+1] == 'x' || s[i+1] == 'X' || s[i+1] == 'b' || s[i+1] == 'B' || s[i+1] == 'o' || s[i+1] == 'O') {
		i += 2
		for i < n && (isHexOrUnderscore(s[i])) {
			i++
		}
		// Optional integer suffix (i32, u64, usize, etc.)
		i = scanRustNumSuffix(s, i)
		return i, false
	}

	for i < n && (isDigit(s[i]) || s[i] == '_') {
		i++
	}
	// Fractional part: `.` followed by digit (NOT `..` and NOT `.ident`)
	if i < n && s[i] == '.' && i+1 < n && isDigit(s[i+1]) {
		isFloat = true
		i++
		for i < n && (isDigit(s[i]) || s[i] == '_') {
			i++
		}
	}
	// Exponent part: e/E [+/-] digits
	if i < n && (s[i] == 'e' || s[i] == 'E') {
		isFloat = true
		i++
		if i < n && (s[i] == '+' || s[i] == '-') {
			i++
		}
		for i < n && (isDigit(s[i]) || s[i] == '_') {
			i++
		}
	}
	sufStart := i
	i = scanRustNumSuffix(s, i)
	if suf := s[sufStart:i]; suf == "f32" || suf == "f64" || suf == "f16" || suf == "f128" {
		isFloat = true
	}
	return i, isFloat
}

func scanRustNumSuffix(s string, i int) int {
	n := len(s)
	if i < n && ((s[i] >= 'a' && s[i] <= 'z') || (s[i] >= 'A' && s[i] <= 'Z')) {
		i++
		for i < n && ((s[i] >= 'a' && s[i] <= 'z') || (s[i] >= 'A' && s[i] <= 'Z') || isDigit(s[i]) || s[i] == '_') {
			i++
		}
	}
	return i
}

func isHexOrUnderscore(c byte) bool {
	return isDigit(c) || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') || c == '_'
}

func scanRustPunct(s string, i int) int {
	n := len(s)
	if i+3 <= n {
		tri := s[i : i+3]
		if tri == "..=" || tri == "..." || tri == "<<=" || tri == ">>=" {
			return i + 3
		}
	}
	if i+2 <= n {
		di := s[i : i+2]
		switch di {
		case "::", "->", "=>", "..", "<=", ">=", "==", "!=",
			"&&", "||", "<<", ">>", "+=", "-=", "*=", "/=", "%=", "&=", "|=", "^=":
			return i + 2
		}
	}
	return i + 1
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

func isRustIdentStart(s string, i int) bool {
	c := s[i]
	if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' {
		return true
	}
	if c >= 0x80 {
		r, _ := utf8.DecodeRuneInString(s[i:])
		return unicode.IsLetter(r)
	}
	return false
}

func isRustIdentCont(s string, i int) bool {
	c := s[i]
	if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' {
		return true
	}
	if c >= 0x80 {
		r, _ := utf8.DecodeRuneInString(s[i:])
		return unicode.IsLetter(r) || unicode.IsDigit(r)
	}
	return false
}
