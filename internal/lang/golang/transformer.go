package golang

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"go/types"
	"strconv"
	"strings"

	"fuckstyle/internal/license"
	"fuckstyle/internal/obf"
)

type transformer struct{}

// New returns the Go Transformer implementation.
func New() obf.Transformer {
	return &transformer{}
}

func (t *transformer) Language() obf.Language {
	return obf.LangGo
}

func (t *transformer) Extensions() []string {
	return []string{".go"}
}

func (t *transformer) CollectExports(src []byte, relPath string, ctx *obf.SymbolContext) error {
	if ctx == nil {
		return fmt.Errorf("golang: nil SymbolContext")
	}
	pa, err := analyzeProject(src, relPath, ctx)
	if err != nil {
		return err
	}
	buildRenamePlan(pa, ctx)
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

	normRel := obf.NormalizeRelPath(opts.RelPath)
	if normRel == "" {
		normRel = "main.go"
	}

	pa, err := analyzeProject(src, normRel, ctx)
	if err != nil {
		return nil, err
	}
	plan := buildRenamePlan(pa, ctx)

	// Locate the parsedGoFile and analyzedPkg for normRel
	var pf *parsedGoFile
	var ap *analyzedPkg
	for _, pkg := range pa.pkgs {
		if f, ok := pkg.files[normRel]; ok {
			pf = f
			ap = pkg
			break
		}
	}
	if pf == nil || ap == nil {
		return nil, fmt.Errorf("golang: file %s not found after analysis", normRel)
	}

	// Build AST lookup tables for this file
	skipStringPos := make(map[token.Pos]bool)
	safeIntPos := make(map[token.Pos]bool)
	opaqueBraceOffsets := make(map[int]bool)
	selBySelPos := make(map[token.Pos]*types.Selection)
	identByPos := make(map[token.Pos]*ast.Ident)

	for _, imp := range pf.astFile.Imports {
		if imp.Path != nil {
			skipStringPos[imp.Path.Pos()] = true
		}
	}
	for selExpr, sel := range ap.info.Selections {
		if selExpr.Sel != nil && selExpr.Sel.Pos() >= pf.astFile.FileStart && selExpr.Sel.Pos() <= pf.astFile.FileEnd {
			selBySelPos[selExpr.Sel.Pos()] = sel
		}
	}

	ast.Inspect(pf.astFile, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.Ident:
			identByPos[node.Pos()] = node
		case *ast.StructType:
			if node.Fields != nil {
				for _, fl := range node.Fields.List {
					if fl.Tag != nil {
						skipStringPos[fl.Tag.Pos()] = true
					}
				}
			}
		case *ast.BasicLit:
			if node.Kind == token.INT {
				safeIntPos[node.Pos()] = true
			}
		case *ast.FuncDecl:
			if opts.OpaqueControlFlow && node.Body != nil {
				opaqueBraceOffsets[pa.fset.Position(node.Body.Lbrace).Offset] = true
			}
		case *ast.FuncLit:
			if opts.OpaqueControlFlow && node.Body != nil {
				opaqueBraceOffsets[pa.fset.Position(node.Body.Lbrace).Offset] = true
			}
		case *ast.IfStmt:
			if opts.OpaqueControlFlow {
				if node.Body != nil {
					opaqueBraceOffsets[pa.fset.Position(node.Body.Lbrace).Offset] = true
				}
				if elseBlk, ok := node.Else.(*ast.BlockStmt); ok {
					opaqueBraceOffsets[pa.fset.Position(elseBlk.Lbrace).Offset] = true
				}
			}
		case *ast.ForStmt:
			if opts.OpaqueControlFlow && node.Body != nil {
				opaqueBraceOffsets[pa.fset.Position(node.Body.Lbrace).Offset] = true
			}
		case *ast.RangeStmt:
			if opts.OpaqueControlFlow && node.Body != nil {
				opaqueBraceOffsets[pa.fset.Position(node.Body.Lbrace).Offset] = true
			}
		}
		return true
	})

	// Scan file with go/scanner
	tokFile := pa.fset.File(pf.astFile.Pos())
	if tokFile == nil {
		return nil, fmt.Errorf("golang: missing token.File for %s", normRel)
	}

	var sc scanner.Scanner
	sc.Init(tokFile, pf.src, nil, scanner.ScanComments)

	var buildTags []string
	var body strings.Builder
	atLineStart := true
	hasPrev := false
	var prevTok token.Token
	var prevLit string

	emitRaw := func(tok token.Token, lit string) {
		if hasPrev && goNeedsSpace(prevTok, prevLit, tok, lit) {
			body.WriteByte(' ')
		}
		body.WriteString(lit)
		prevTok = tok
		prevLit = lit
		hasPrev = true
		atLineStart = false
	}

	for {
		pos, tok, lit := sc.Scan()
		if tok == token.EOF {
			break
		}

		if tok == token.COMMENT {
			if pos < pf.astFile.Package && (isBuildConstraintComment(lit)) {
				buildTags = append(buildTags, lit)
				continue
			}
			if strings.HasPrefix(lit, "//go:") {
				if !atLineStart {
					body.WriteByte('\n')
				}
				body.WriteString(lit)
				body.WriteByte('\n')
				atLineStart = true
				hasPrev = false
			}
			// Strip all plain comments
			continue
		}

		if tok == token.SEMICOLON {
			// Emit explicit semicolon
			if hasPrev && prevTok == token.SEMICOLON {
				// Preserve explicit empty semicolons inside `for ;;` headers
				if lit == ";" {
					body.WriteByte(';')
					prevTok = token.SEMICOLON
					prevLit = ";"
					atLineStart = false
				}
				continue
			}
			body.WriteByte(';')
			prevTok = token.SEMICOLON
			prevLit = ";"
			hasPrev = true
			atLineStart = false
			continue
		}

		if tok == token.IDENT {
			outIdent := resolveGoIdent(pos, lit, identByPos, selBySelPos, ap.info, plan)
			emitRaw(tok, outIdent)
			continue
		}

		if tok == token.STRING {
			if opts.EncodeLiterals && !skipStringPos[pos] {
				if strings.HasPrefix(lit, "\"") || (opts.Aggressive && strings.HasPrefix(lit, "`")) {
					emitRaw(tok, encodeGoStringLiteral(lit, opts.Aggressive))
				} else {
					emitRaw(tok, lit)
				}
			} else {
				emitRaw(tok, lit)
			}
			continue
		}

		if tok == token.INT {
			off := tokFile.Offset(pos)
			if opts.EncodeLiterals && safeIntPos[pos] {
				emitRaw(token.LPAREN, encodeGoIntLiteral(lit, opts.Seed, off, opts.Aggressive))
			} else {
				emitRaw(tok, lit)
			}
			continue
		}

		if tok == token.LBRACE {
			emitRaw(tok, "{")
			off := tokFile.Offset(pos)
			if opaqueBraceOffsets[off] {
				opq := makeGoOpaqueBlock(ctx, normRel, opts.Seed, off)
				body.WriteString(opq)
				prevTok = token.SEMICOLON
				prevLit = ";"
				hasPrev = true
				atLineStart = false
			}
			continue
		}

		// Reconstruct literal text for tokens where scanner returns empty lit
		outLit := lit
		if outLit == "" {
			outLit = tok.String()
		}
		emitRaw(tok, outLit)
	}

	var final strings.Builder
	if len(buildTags) > 0 {
		for _, bt := range buildTags {
			final.WriteString(bt)
			final.WriteByte('\n')
		}
		final.WriteByte('\n')
	}
	if opts.IncludeLicense {
		final.WriteString(license.HeaderForLanguage("go"))
		final.WriteByte('\n')
	}
	final.WriteString(body.String())
	if !strings.HasSuffix(final.String(), "\n") {
		final.WriteByte('\n')
	}

	result := []byte(final.String())

	// Verify generated Go code parses cleanly with go/parser
	checkFset := token.NewFileSet()
	if _, err := parser.ParseFile(checkFset, normRel, result, 0); err != nil {
		return nil, fmt.Errorf("golang: transformed output for %s failed to parse: %w", normRel, err)
	}
	return result, nil
}

func isBuildConstraintComment(lit string) bool {
	return strings.HasPrefix(lit, "//go:build") || strings.HasPrefix(lit, "// +build")
}

func resolveGoIdent(
	pos token.Pos,
	lit string,
	identByPos map[token.Pos]*ast.Ident,
	selBySelPos map[token.Pos]*types.Selection,
	info *types.Info,
	plan *renamePlan,
) string {
	if lit == "_" {
		return lit
	}
	if obfName, ok := plan.identRenames[pos]; ok && obfName != "" {
		return obfName
	}
	if sel, ok := selBySelPos[pos]; ok && sel != nil {
		if obfName, ok := plan.objectRenames[originObj(sel.Obj())]; ok && obfName != "" {
			return obfName
		}
		return lit
	}
	if id, ok := identByPos[pos]; ok && id != nil {
		if obj := info.Defs[id]; obj != nil {
			if obfName, ok := plan.objectRenames[originObj(obj)]; ok && obfName != "" {
				return obfName
			}
		}
		if obj := info.Uses[id]; obj != nil {
			if obfName, ok := plan.objectRenames[originObj(obj)]; ok && obfName != "" {
				return obfName
			}
		}
	}
	return lit
}

func encodeGoStringLiteral(lit string, aggressive bool) string {
	decoded, err := strconv.Unquote(lit)
	if err != nil {
		return lit
	}
	raw := []byte(decoded)
	var b strings.Builder
	b.Grow(2 + len(raw)*4)
	b.WriteByte('"')
	for idx, c := range raw {
		if aggressive && idx%2 == 1 {
			fmt.Fprintf(&b, "\\x%02x", c)
		} else {
			fmt.Fprintf(&b, "\\%03o", c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func encodeGoIntLiteral(lit, seed string, salt int, aggressive bool) string {
	val, err := strconv.ParseUint(lit, 0, 64)
	if err != nil {
		return lit
	}
	h := sha256.Sum256([]byte(fmt.Sprintf("%s:goint:%d:%s", seed, salt, lit)))
	r64 := binary.BigEndian.Uint64(h[:8])
	var k1 uint64
	if val <= 0x7fffffff {
		k1 = (r64 & 0x7fffffff) | 0x01020304
	} else {
		k1 = r64 | 0x1020304050607080
	}
	k2 := val ^ k1
	if aggressive {
		k3 := (binary.BigEndian.Uint32(h[8:12]) & 0x7fffffff) | 0x05060708
		return fmt.Sprintf("(((0x%x^0x%x)+(0x%x^0x%x)))", k1, k2, k3, k3)
	}
	return fmt.Sprintf("((0x%x^0x%x))", k1, k2)
}

func makeGoOpaqueBlock(ctx *obf.SymbolContext, relPath, seed string, salt int) string {
	h := sha256.Sum256([]byte(fmt.Sprintf("%s:goopq:%s:%d", seed, relPath, salt)))
	k1 := (binary.BigEndian.Uint32(h[0:4]) & 0x7fffffff) | 0x01010101
	k2 := k1 ^ 0x00000017 // non-zero so (k1 ^ k2) != 0
	k3 := (binary.BigEndian.Uint32(h[4:8]) & 0x7fffffff) | 0x02020202
	k4 := k3 ^ 0x0000002d
	d0 := obf.FreshDecoyIdent(ctx, "go:decoy:"+relPath, fmt.Sprintf("p%d", salt))
	d1 := obf.FreshDecoyIdent(ctx, "go:decoy:"+relPath, fmt.Sprintf("q%d", salt))
	return fmt.Sprintf("if %s:=((0x%x^0x%x));%s==0{%s:=((0x%x^0x%x));_=%s};", d0, k1, k2, d0, d1, k3, k4, d1)
}

func goNeedsSpace(prevTok token.Token, prevLit string, curTok token.Token, curLit string) bool {
	if isGoWordTok(prevTok) && isGoWordTok(curTok) {
		return true
	}
	// Prevent number + '.' or '.' + number merging
	if (prevTok == token.INT || prevTok == token.FLOAT) && curTok == token.PERIOD {
		return true
	}
	if prevTok == token.PERIOD && (curTok == token.INT || curTok == token.FLOAT || curTok == token.PERIOD || curTok == token.ELLIPSIS) {
		return true
	}
	// Prevent multi-char operator merging
	switch prevTok {
	case token.ADD:
		if curTok == token.ADD || curTok == token.INC || curTok == token.ASSIGN || curTok == token.ADD_ASSIGN {
			return true
		}
	case token.SUB:
		if curTok == token.SUB || curTok == token.DEC || curTok == token.ASSIGN || curTok == token.SUB_ASSIGN {
			return true
		}
	case token.MUL:
		if curTok == token.ASSIGN || curTok == token.QUO || curTok == token.QUO_ASSIGN {
			return true
		}
	case token.QUO:
		if curTok == token.MUL || curTok == token.QUO || curTok == token.ASSIGN {
			return true
		}
	case token.REM, token.XOR, token.ASSIGN, token.NOT, token.COLON, token.SHL, token.SHR, token.AND_NOT:
		if curTok == token.ASSIGN {
			return true
		}
	case token.AND:
		if curTok == token.AND || curTok == token.LAND || curTok == token.XOR || curTok == token.XOR_ASSIGN || curTok == token.ASSIGN || curTok == token.AND_NOT || curTok == token.AND_NOT_ASSIGN {
			return true
		}
	case token.OR:
		if curTok == token.OR || curTok == token.LOR || curTok == token.ASSIGN {
			return true
		}
	case token.LSS:
		if curTok == token.LSS || curTok == token.SHL || curTok == token.SHL_ASSIGN || curTok == token.SUB || curTok == token.ARROW || curTok == token.ASSIGN {
			return true
		}
	case token.GTR:
		if curTok == token.GTR || curTok == token.SHR || curTok == token.SHR_ASSIGN || curTok == token.ASSIGN {
			return true
		}
	}
	// Extra safety check on string prefixes
	if prevLit != "" && curLit != "" {
		last := prevLit[len(prevLit)-1]
		first := curLit[0]
		if (last == '<' && first == '-') || (last == '&' && first == '^') {
			return true
		}
	}
	return false
}

func isGoWordTok(tok token.Token) bool {
	if tok.IsKeyword() {
		return true
	}
	switch tok {
	case token.IDENT, token.INT, token.FLOAT, token.IMAG, token.CHAR, token.STRING:
		return true
	}
	return false
}
