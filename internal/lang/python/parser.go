package python

import (
	"fmt"
	"slices"
)

// StmtKind distinguishes simple statements from compound statements.
type StmtKind int

const (
	StmtSimple StmtKind = iota
	StmtCompound
)

// ClauseKind identifies the kind of compound statement header.
type ClauseKind int

const (
	ClauseIf ClauseKind = iota
	ClauseElif
	ClauseElse
	ClauseFor
	ClauseWhile
	ClauseWith
	ClauseTry
	ClauseExcept
	ClauseFinally
	ClauseDef
	ClauseClass
	ClauseMatch
	ClauseCase
)

// Clause is a single header+body pair inside a compound statement.
type Clause struct {
	Kind       ClauseKind
	IsAsync    bool
	Decorators [][]Token // Decorator lines immediately preceding def/class (excluding leading '@'? No, full token slice including '@')
	Header     []Token   // Header tokens up to and including trailing ':'
	Body       []*Stmt
}

// Stmt represents a Python simple or compound statement.
type Stmt struct {
	Kind     StmtKind
	Tokens   []Token  // For StmtSimple: tokens without trailing ';' or TokNewline
	Clauses  []Clause // For StmtCompound: main clause + sibling clauses (elif/else/except/finally/case)
	IsMatch  bool     // True if this StmtCompound is a match statement (Clauses[0]=match, Clauses[1..]=cases)
}

// Module represents a parsed Python file.
type Module struct {
	Shebang string
	Body    []*Stmt
}

// Parse builds a statement/suite AST from a LexResult.
func Parse(lr *LexResult) (*Module, error) {
	p := &parser{
		toks: lr.Tokens,
	}
	stmts, err := p.parseSuite(false, false)
	if err != nil {
		return nil, err
	}
	return &Module{
		Shebang: lr.Shebang,
		Body:    stmts,
	}, nil
}

type parser struct {
	toks []Token
	pos  int
}

func (p *parser) peek() Token {
	if p.pos >= len(p.toks) {
		return Token{Kind: TokEOF}
	}
	return p.toks[p.pos]
}

func (p *parser) advance() Token {
	t := p.peek()
	if p.pos < len(p.toks) {
		p.pos++
	}
	return t
}

func (p *parser) parseSuite(stopOnDedent bool, inMatch bool) ([]*Stmt, error) {
	var stmts []*Stmt
	var pendingDecos [][]Token

	for {
		tok := p.peek()
		if tok.Kind == TokEOF {
			break
		}
		if tok.Kind == TokDedent {
			if stopOnDedent {
				p.advance()
				break
			}
			p.advance()
			continue
		}
		if tok.Kind == TokNewline {
			p.advance()
			continue
		}

		// Collect decorator lines: '@' ... TokNewline
		if tok.Kind == TokDelim && tok.Lit == "@" {
			lineToks := p.readLogicalLine()
			pendingDecos = append(pendingDecos, lineToks)
			continue
		}

		if p.isCompoundStart(inMatch) {
			st, err := p.parseCompound(pendingDecos)
			pendingDecos = nil
			if err != nil {
				return nil, err
			}
			stmts = append(stmts, st)
			continue
		}

		if len(pendingDecos) > 0 {
			return nil, fmt.Errorf("line %d: decorator not followed by def or class", tok.Line)
		}

		lineToks := p.readLogicalLine()
		parts := splitTopLevelSemicolons(lineToks)
		for _, part := range parts {
			if len(part) == 0 {
				continue
			}
			stmts = append(stmts, &Stmt{
				Kind:   StmtSimple,
				Tokens: part,
			})
		}
	}

	if len(pendingDecos) > 0 {
		return nil, fmt.Errorf("dangling decorator at EOF")
	}
	return stmts, nil
}

func (p *parser) readLogicalLine() []Token {
	var out []Token
	for {
		t := p.peek()
		if t.Kind == TokEOF || t.Kind == TokNewline || t.Kind == TokDedent {
			if t.Kind == TokNewline {
				p.advance()
			}
			break
		}
		if t.Kind == TokIndent {
			p.advance()
			continue
		}
		out = append(out, p.advance())
	}
	return out
}

func splitTopLevelSemicolons(toks []Token) [][]Token {
	var res [][]Token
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
			case ";":
				if depth == 0 {
					if i > start {
						res = append(res, slices.Clone(toks[start:i]))
					}
					start = i + 1
				}
			}
		}
	}
	if start < len(toks) {
		res = append(res, slices.Clone(toks[start:]))
	}
	return res
}

func (p *parser) isCompoundStart(inMatch bool) bool {
	t0 := p.peek()
	if t0.Kind == TokKeyword {
		switch t0.Lit {
		case "if", "for", "while", "with", "try", "def", "class":
			return true
		case "async":
			if p.pos+1 < len(p.toks) {
				t1 := p.toks[p.pos+1]
				if t1.Kind == TokKeyword && (t1.Lit == "def" || t1.Lit == "for" || t1.Lit == "with") {
					return true
				}
			}
		}
	}
	if t0.Kind == TokIdent && t0.Lit == "match" {
		return p.looksLikeHeaderColon(1)
	}
	if inMatch && t0.Kind == TokIdent && t0.Lit == "case" {
		return p.looksLikeHeaderColon(1)
	}
	return false
}

// looksLikeHeaderColon scans forward from p.pos+offset on the current logical line
// to check if a soft keyword ('match'/'case') is followed by an expression and ':'
// at bracket depth 0 (and not an assignment/attribute/call without colon).
func (p *parser) looksLikeHeaderColon(offset int) bool {
	if p.pos+offset >= len(p.toks) {
		return false
	}
	first := p.toks[p.pos+offset]
	if first.Kind == TokOp && (first.Lit == "=" || first.Lit == ".") {
		return false
	}
	if first.Kind == TokDelim && (first.Lit == ":" || first.Lit == "," || first.Lit == ";") {
		return false
	}
	depth := 0
	for i := p.pos + offset; i < len(p.toks); i++ {
		t := p.toks[i]
		if t.Kind == TokNewline || t.Kind == TokEOF || t.Kind == TokDedent {
			return false
		}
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
					// If next token is Newline/EOF, or inline suite after ':', it's a compound header!
					// Reject type annotation `match: int = 1` (already rejected above when first == ':').
					return true
				}
			}
		}
	}
	return false
}

func (p *parser) parseCompound(decos [][]Token) (*Stmt, error) {
	firstClause, err := p.parseSingleClause(decos, false)
	if err != nil {
		return nil, err
	}

	st := &Stmt{
		Kind:    StmtCompound,
		Clauses: []Clause{firstClause},
		IsMatch: firstClause.Kind == ClauseMatch,
	}

	// Check for match body containing case clauses.
	if firstClause.Kind == ClauseMatch {
		// In parseSingleClause, Body was parsed with inMatch=false; instead, let's re-design:
		// parseSingleClause parses Body directly when called with inMatch flag!
		// Wait: for ClauseMatch, its Body contains ClauseCase children, which we can keep in Body
		// OR promote into st.Clauses? Keeping ClauseCase inside firstClause.Body (as StmtCompound)
		// OR lifting them? Keeping them as StmtCompound in firstClause.Body vs st.Clauses:
		// Let's check: if we parse match body with inMatch=true, each `case` is parsed as a StmtCompound
		// with ClauseCase, and every case in firstClause.Body shares the same depth!
		// Even simpler: lift `case` clauses or ensure match's children all share the same indent!
		return st, nil
	}

	// Consume sibling clauses (elif/else, except/else/finally, for/else, while/else).
	for {
		nxt := p.peek()
		if nxt.Kind != TokKeyword {
			break
		}
		validSibling := false
		switch firstClause.Kind {
		case ClauseIf:
			validSibling = nxt.Lit == "elif" || nxt.Lit == "else"
		case ClauseTry:
			validSibling = nxt.Lit == "except" || nxt.Lit == "else" || nxt.Lit == "finally"
		case ClauseFor, ClauseWhile:
			validSibling = nxt.Lit == "else"
		}
		if !validSibling {
			break
		}
		sib, err := p.parseSingleClause(nil, false)
		if err != nil {
			return nil, err
		}
		st.Clauses = append(st.Clauses, sib)
		if sib.Kind == ClauseFinally || (sib.Kind == ClauseElse && firstClause.Kind != ClauseTry) {
			break
		}
	}

	return st, nil
}

func (p *parser) parseSingleClause(decos [][]Token, inMatch bool) (Clause, error) {
	isAsync := false
	if p.peek().Kind == TokKeyword && p.peek().Lit == "async" {
		isAsync = true
	}

	kind := p.classifyClauseKind(isAsync)

	// Read header tokens up to the top-level ':' that terminates the header.
	var header []Token
	var inlineRest []Token
	depth := 0
	foundColon := false
	for {
		t := p.peek()
		if t.Kind == TokEOF || t.Kind == TokNewline || t.Kind == TokDedent {
			if t.Kind == TokNewline {
				p.advance()
			}
			break
		}
		tok := p.advance()
		if foundColon {
			inlineRest = append(inlineRest, tok)
			continue
		}
		header = append(header, tok)
		if tok.Kind == TokDelim {
			switch tok.Lit {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				if depth > 0 {
					depth--
				}
			case ":":
				if depth == 0 {
					foundColon = true
				}
			}
		}
	}

	if !foundColon {
		return Clause{}, fmt.Errorf("expected ':' in compound statement header")
	}

	var body []*Stmt
	if len(inlineRest) > 0 {
		for _, part := range splitTopLevelSemicolons(inlineRest) {
			if len(part) > 0 {
				body = append(body, &Stmt{Kind: StmtSimple, Tokens: part})
			}
		}
	} else if p.peek().Kind == TokIndent {
		p.advance() // consume TokIndent
		var err error
		body, err = p.parseSuite(true, kind == ClauseMatch)
		if err != nil {
			return Clause{}, err
		}
	} else {
		// Edge case: empty/missing suite shouldn't happen in valid Python.
		return Clause{}, fmt.Errorf("expected indented block after ':'")
	}

	return Clause{
		Kind:       kind,
		IsAsync:    isAsync,
		Decorators: decos,
		Header:     header,
		Body:       body,
	}, nil
}

func (p *parser) classifyClauseKind(isAsync bool) ClauseKind {
	idx := p.pos
	if isAsync {
		idx++
	}
	if idx >= len(p.toks) {
		return ClauseIf
	}
	switch p.toks[idx].Lit {
	case "if":
		return ClauseIf
	case "elif":
		return ClauseElif
	case "else":
		return ClauseElse
	case "for":
		return ClauseFor
	case "while":
		return ClauseWhile
	case "with":
		return ClauseWith
	case "try":
		return ClauseTry
	case "except":
		return ClauseExcept
	case "finally":
		return ClauseFinally
	case "def":
		return ClauseDef
	case "class":
		return ClauseClass
	case "match":
		return ClauseMatch
	case "case":
		return ClauseCase
	default:
		return ClauseIf
	}
}
