package javascript

import (
	"strings"

	"fuckstyle/internal/obf"
)

type jsScopeKind int

const (
	jsScopeModule jsScopeKind = iota
	jsScopeFunction
	jsScopeBlock
)

type jsScope struct {
	kind               jsScopeKind
	parent             *jsScope
	relPath            string
	scopeTag           string
	bindings           map[string]string // origName -> obfName
	trackedModRefs     map[string]string // local ident -> tracked JS relPath (via require / import * as / default CJS / await import)
	requireFuncs       map[string]bool   // local idents that act like CommonJS require()
	createRequireFuncs map[string]bool   // local idents imported as createRequire
	moduleBuiltinRefs  map[string]bool   // local idents bound to 'node:module' / 'module'
	labels             map[string]string // label name -> obfLabel
	ctx                *obf.SymbolContext
	res                *analysisResult
}

func (s *jsScope) fnOrModScope() *jsScope {
	cur := s
	for cur != nil {
		if cur.kind == jsScopeFunction || cur.kind == jsScopeModule {
			return cur
		}
		cur = cur.parent
	}
	return s
}

func (s *jsScope) resolve(name string) (string, bool) {
	if !shouldRenameJSIdent(name) {
		return "", false
	}
	cur := s
	for cur != nil {
		if v, ok := cur.bindings[name]; ok {
			return v, true
		}
		cur = cur.parent
	}
	return "", false
}

func (s *jsScope) resolveTrackedMod(name string) (string, bool) {
	cur := s
	for cur != nil {
		if cur.trackedModRefs != nil {
			if target, ok := cur.trackedModRefs[name]; ok {
				return target, true
			}
		}
		if cur.bindings != nil {
			if _, shadowed := cur.bindings[name]; shadowed {
				return "", false
			}
		}
		cur = cur.parent
	}
	return "", false
}

func (s *jsScope) isRequireFunc(name string) bool {
	cur := s
	for cur != nil {
		if cur.requireFuncs != nil && cur.requireFuncs[name] {
			return true
		}
		if cur.bindings != nil {
			if _, shadowed := cur.bindings[name]; shadowed && cur.kind != jsScopeModule {
				return false
			}
		}
		cur = cur.parent
	}
	return name == "require"
}

func (s *jsScope) isCreateRequireFunc(name string) bool {
	cur := s
	for cur != nil {
		if cur.createRequireFuncs != nil && cur.createRequireFuncs[name] {
			return true
		}
		cur = cur.parent
	}
	return name == "createRequire"
}

func (s *jsScope) isModuleBuiltinRef(name string) bool {
	cur := s
	for cur != nil {
		if cur.moduleBuiltinRefs != nil && cur.moduleBuiltinRefs[name] {
			return true
		}
		cur = cur.parent
	}
	return false
}

func (s *jsScope) resolveLabel(lbl string) (string, bool) {
	cur := s
	for cur != nil {
		if cur.labels != nil {
			if v, ok := cur.labels[lbl]; ok {
				return v, true
			}
		}
		cur = cur.parent
	}
	return "", false
}

func (s *jsScope) bind(name string) string {
	if !shouldRenameJSIdent(name) {
		return name
	}
	if existing, ok := s.bindings[name]; ok {
		return existing
	}
	ns := "js:" + s.relPath + ":" + s.scopeTag
	obfName := obf.NextIdent(s.ctx, ns, name, false)
	s.bindings[name] = obfName
	return obfName
}

func analyzeJSModule(nodes []*JSNode, relPath string, ctx *obf.SymbolContext) *analysisResult {
	ctx.EnsureInitialized()
	normPath := obf.NormalizeRelPath(relPath)

	res := &analysisResult{
		relPath:           normPath,
		renameMap:         make(map[int]string),
		shorthandExpand:   make(map[int]string),
		shorthandEncode:   make(map[int]ShorthandEntry),
		encodeObjKey:      make(map[int]bool),
		propKeyRewrite:    make(map[int]string),
		exportSpecRewrite: make(map[int]string),
		importSpecRewrite: make(map[int]string),
		labelRewrite:      make(map[*JSNode]string),
		parsedBodies:      make(map[int]ParsedBody),
		directiveToks:     make(map[int]bool),
		numericKeyToks:    make(map[int]bool),
	}

	modScope := &jsScope{
		kind:               jsScopeModule,
		relPath:            normPath,
		scopeTag:           "mod",
		bindings:           make(map[string]string),
		trackedModRefs:     make(map[string]string),
		requireFuncs:       map[string]bool{"require": true},
		createRequireFuncs: map[string]bool{"createRequire": true},
		moduleBuiltinRefs:  make(map[string]bool),
		labels:             make(map[string]string),
		ctx:                ctx,
		res:                res,
	}

	// Pre-populate ModuleExports bindings so exported decls keep exact ModuleExports name.
	ns := obf.NamespaceKey(obf.LangJavaScript, normPath)
	if expTbl, ok := ctx.ModuleExports[ns]; ok {
		for k, v := range expTbl {
			if shouldRenameJSIdent(k) && v != "" {
				// Reserve/prefer export name for matching top-level declaration.
				_ = v
			}
		}
	}

	// Hoist module-level var/function/let/const/class/import bindings.
	hoistBindings(nodes, modScope, true)
	// Walk all module statements.
	walkNodeList(nodes, modScope)

	return res
}

func hoistBindings(nodes []*JSNode, scope *jsScope, isFuncOrMod bool) {
	fnScope := scope.fnOrModScope()

	for _, n := range nodes {
		if n == nil {
			continue
		}
		switch n.StmtKind {
		case JSStmtImport:
			names := extractImportBindings(n.Tokens)
			for _, name := range names {
				fnScope.bind(name)
			}
		case JSStmtExport:
			hoistExportBindings(n.Tokens, fnScope)
		case JSStmtDecl:
			hoistDeclBindings(n.Tokens, scope, fnScope)
		case JSStmtControl:
			if isFuncOrMod {
				// Hoist `var` inside blocks, `for (var i ...)`, `if`, `try`, etc.
				hoistVarsInControl(n, fnScope)
			}
		}
	}
}

func hoistExportBindings(toks []Token, modScope *jsScope) {
	if len(toks) < 2 {
		return
	}
	i := 1
	if toks[i].Kind == TokKeyword && toks[i].Lit == "default" {
		i++
		if i >= len(toks) {
			return
		}
	}
	if toks[i].Kind == TokIdent && toks[i].Lit == "async" && i+1 < len(toks) && toks[i+1].Kind == TokKeyword && toks[i+1].Lit == "function" {
		i++
	}
	if i < len(toks) && toks[i].Kind == TokKeyword {
		switch toks[i].Lit {
		case "function":
			j := i + 1
			if j < len(toks) && toks[j].Kind == TokOp && toks[j].Lit == "*" {
				j++
			}
			if j < len(toks) && toks[j].Kind == TokIdent {
				bindExportOrLocal(modScope, toks[j].Lit)
			}
		case "class":
			if i+1 < len(toks) && toks[i+1].Kind == TokIdent {
				bindExportOrLocal(modScope, toks[i+1].Lit)
			}
		case "const", "let", "var":
			for _, name := range extractVarDeclBindings(toks[i+1:]) {
				bindExportOrLocal(modScope, name)
			}
		}
	}
}

func bindExportOrLocal(modScope *jsScope, name string) {
	if !shouldRenameJSIdent(name) {
		return
	}
	if exp, ok := lookupModuleExport(modScope.ctx, modScope.relPath, name); ok {
		modScope.bindings[name] = exp
		modScope.ctx.UsedNames[exp] = true
		return
	}
	modScope.bind(name)
}

func hoistDeclBindings(toks []Token, blockScope, fnScope *jsScope) {
	if len(toks) == 0 {
		return
	}
	i := 0
	if toks[i].Kind == TokIdent && toks[i].Lit == "async" && i+1 < len(toks) && toks[i+1].Kind == TokKeyword && toks[i+1].Lit == "function" {
		i++
	}
	if i >= len(toks) || toks[i].Kind != TokKeyword {
		return
	}
	switch toks[i].Lit {
	case "function":
		j := i + 1
		if j < len(toks) && toks[j].Kind == TokOp && toks[j].Lit == "*" {
			j++
		}
		if j < len(toks) && toks[j].Kind == TokIdent {
			fnScope.bind(toks[j].Lit)
		}
	case "class":
		if i+1 < len(toks) && toks[i+1].Kind == TokIdent {
			blockScope.bind(toks[i+1].Lit)
		}
	case "const", "let":
		for _, name := range extractVarDeclBindings(toks[i+1:]) {
			blockScope.bind(name)
		}
	case "var":
		for _, name := range extractVarDeclBindings(toks[i+1:]) {
			fnScope.bind(name)
		}
	}
}

func hoistVarsInControl(n *JSNode, fnScope *jsScope) {
	if n == nil {
		return
	}
	if len(n.CondToks) > 0 {
		// `for (var i = 0; ...)` or `for (var x of ...)`
		if len(n.CondToks) >= 2 && n.CondToks[1].Kind == TokKeyword && n.CondToks[1].Lit == "var" {
			end := len(n.CondToks) - 1
			for k := 2; k < end; k++ {
				if (n.CondToks[k].Kind == TokDelim && n.CondToks[k].Lit == ";") ||
					(n.CondToks[k].Kind == TokKeyword && n.CondToks[k].Lit == "in") ||
					(n.CondToks[k].Kind == TokIdent && n.CondToks[k].Lit == "of") {
					end = k
					break
				}
			}
			for _, name := range extractVarDeclBindings(n.CondToks[2:end]) {
				fnScope.bind(name)
			}
		}
	}
	for _, child := range n.Body {
		if child.StmtKind == JSStmtDecl && len(child.Tokens) > 0 && child.Tokens[0].Kind == TokKeyword && child.Tokens[0].Lit == "var" {
			for _, name := range extractVarDeclBindings(child.Tokens[1:]) {
				fnScope.bind(name)
			}
		} else if child.StmtKind == JSStmtControl {
			hoistVarsInControl(child, fnScope)
		}
	}
	for _, sc := range n.SwitchCases {
		for _, child := range sc.Body {
			if child.StmtKind == JSStmtDecl && len(child.Tokens) > 0 && child.Tokens[0].Kind == TokKeyword && child.Tokens[0].Lit == "var" {
				for _, name := range extractVarDeclBindings(child.Tokens[1:]) {
					fnScope.bind(name)
				}
			} else if child.StmtKind == JSStmtControl {
				hoistVarsInControl(child, fnScope)
			}
		}
	}
	if n.ElseNode != nil {
		hoistVarsInControl(n.ElseNode, fnScope)
	}
}

func extractImportBindings(toks []Token) []string {
	var names []string
	if len(toks) < 2 {
		return nil
	}
	// `import 'side-effect';`
	if toks[1].Kind == TokString {
		return nil
	}
	fromIdx := -1
	for i := 1; i < len(toks); i++ {
		if toks[i].Kind == TokIdent && toks[i].Lit == "from" {
			fromIdx = i
			break
		}
	}
	clause := toks[1:]
	if fromIdx > 1 {
		clause = toks[1:fromIdx]
	}

	i := 0
	// Default import: `import defName ...`
	if i < len(clause) && clause[i].Kind == TokIdent {
		names = append(names, clause[i].Lit)
		i++
		if i < len(clause) && clause[i].Kind == TokDelim && clause[i].Lit == "," {
			i++
		}
	}
	// Namespace import: `* as ns`
	if i+2 < len(clause) && clause[i].Kind == TokOp && clause[i].Lit == "*" &&
		clause[i+1].Kind == TokIdent && clause[i+1].Lit == "as" && clause[i+2].Kind == TokIdent {
		names = append(names, clause[i+2].Lit)
		return names
	}
	// Named imports: `{ a, b as c }`
	if i < len(clause) && clause[i].Kind == TokDelim && clause[i].Lit == "{" {
		end := findMatchingJSBracket(clause, i)
		if end > i {
			for _, sp := range parseNamedSpecifiers(clause[i+1 : end]) {
				if sp.hasAlias {
					names = append(names, sp.alias)
				} else {
					names = append(names, sp.orig)
				}
			}
		}
	}
	return names
}

func walkNodeList(nodes []*JSNode, scope *jsScope) {
	for idx, n := range nodes {
		if n == nil {
			continue
		}
		if n.Label != "" {
			obfLbl := obf.NextIdent(scope.ctx, "js:"+scope.relPath+":lbl", n.Label, false)
			scope.labels[n.Label] = obfLbl
			scope.res.labelRewrite[n] = obfLbl
		}
		switch n.StmtKind {
		case JSStmtDirective:
			if idx == 0 && len(n.Tokens) > 0 {
				scope.res.directiveToks[n.Tokens[0].Start] = true
			}
		case JSStmtImport:
			walkImportNode(n.Tokens, scope)
		case JSStmtExport:
			walkExportNode(n.Tokens, scope)
		case JSStmtDecl:
			walkDeclNode(n.Tokens, scope)
		case JSStmtExpr:
			walkExprTokens(n.Tokens, scope)
		case JSStmtControl:
			walkControlNode(n, scope)
		}
	}
}

func walkImportNode(toks []Token, scope *jsScope) {
	fromSpec := findFromStringSpec(toks)
	targetMod, isTracked := ResolveJSModule(scope.relPath, fromSpec, scope.ctx.ProjectFiles)
	isNodeModulePkg := fromSpec == "node:module" || fromSpec == "module"

	fromIdx := -1
	for i := 1; i < len(toks); i++ {
		if toks[i].Kind == TokIdent && toks[i].Lit == "from" {
			fromIdx = i
			break
		}
	}
	if fromIdx < 0 {
		return
	}
	clause := toks[1:fromIdx]
	i := 0
	if i < len(clause) && clause[i].Kind == TokIdent {
		defName := clause[i].Lit
		if obfN, ok := scope.resolve(defName); ok {
			scope.res.renameMap[clause[i].Start] = obfN
		}
		if isNodeModulePkg {
			scope.moduleBuiltinRefs[defName] = true
		}
		if isTracked {
			ns := obf.NamespaceKey(obf.LangJavaScript, targetMod)
			pkgTbl := scope.ctx.PackageSymbols[ns]
			expTbl := scope.ctx.ModuleExports[ns]
			hasESMDef := pkgTbl != nil && pkgTbl[hasESMDefaultKey] == "1"
			hasNamedOrStars := len(expTbl) > 0 || (pkgTbl != nil && pkgTbl[starReexportMetaKey] != "")
			if !hasESMDef && (strings.HasSuffix(targetMod, ".cjs") || hasNamedOrStars) {
				scope.trackedModRefs[defName] = targetMod
			}
		}
		i++
		if i < len(clause) && clause[i].Kind == TokDelim && clause[i].Lit == "," {
			i++
		}
	}
	if i+2 < len(clause) && clause[i].Kind == TokOp && clause[i].Lit == "*" &&
		clause[i+1].Kind == TokIdent && clause[i+1].Lit == "as" && clause[i+2].Kind == TokIdent {
		nsName := clause[i+2].Lit
		if obfN, ok := scope.resolve(nsName); ok {
			scope.res.renameMap[clause[i+2].Start] = obfN
		}
		if isTracked {
			scope.trackedModRefs[nsName] = targetMod
		}
		if isNodeModulePkg {
			scope.moduleBuiltinRefs[nsName] = true
		}
		return
	}
	if i < len(clause) && clause[i].Kind == TokDelim && clause[i].Lit == "{" {
		end := findMatchingJSBracket(clause, i)
		if end > i {
			specs := parseNamedSpecifiers(clause[i+1 : end])
			for _, sp := range specs {
				localName := sp.orig
				if sp.hasAlias {
					localName = sp.alias
				}
				obfLocal, ok := scope.resolve(localName)
				if !ok {
					obfLocal = localName
				}
				if isNodeModulePkg && sp.orig == "createRequire" {
					scope.createRequireFuncs[localName] = true
				}

				if isTracked {
					expSym := sp.orig
					if mapped, ok := lookupModuleExport(scope.ctx, targetMod, sp.orig); ok {
						expSym = mapped
					}
					if sp.hasAlias {
						scope.res.renameMap[sp.origTok.Start] = expSym
						scope.res.renameMap[sp.aliasTok.Start] = obfLocal
					} else if expSym != obfLocal {
						scope.res.importSpecRewrite[sp.origTok.Start] = expSym + " as " + obfLocal
					} else {
						scope.res.renameMap[sp.origTok.Start] = expSym
					}
				} else {
					if sp.hasAlias {
						scope.res.renameMap[sp.aliasTok.Start] = obfLocal
					} else if sp.orig != obfLocal {
						scope.res.importSpecRewrite[sp.origTok.Start] = sp.orig + " as " + obfLocal
					}
				}
			}
		}
	}
}

func walkExportNode(toks []Token, scope *jsScope) {
	if len(toks) < 2 {
		return
	}
	i := 1
	isDefault := false
	if toks[i].Kind == TokKeyword && toks[i].Lit == "default" {
		isDefault = true
		i++
		if i >= len(toks) {
			return
		}
	}

	// `export * as ns from './mod'`
	if toks[i].Kind == TokOp && toks[i].Lit == "*" {
		if i+2 < len(toks) && toks[i+1].Kind == TokIdent && toks[i+1].Lit == "as" && toks[i+2].Kind == TokIdent {
			if expObf, ok := lookupModuleExport(scope.ctx, scope.relPath, toks[i+2].Lit); ok {
				scope.res.renameMap[toks[i+2].Start] = expObf
			}
		}
		return
	}

	// `export { a, b as c } [from './mod']`
	if toks[i].Kind == TokDelim && toks[i].Lit == "{" {
		end := findMatchingJSBracket(toks, i)
		if end > i {
			fromSpec := findFromStringSpec(toks[end+1:])
			targetMod, isReexportTracked := ResolveJSModule(scope.relPath, fromSpec, scope.ctx.ProjectFiles)
			specs := parseNamedSpecifiers(toks[i+1 : end])
			for _, sp := range specs {
				expName := sp.orig
				if sp.hasAlias {
					expName = sp.alias
				}
				expObf, ok := lookupModuleExport(scope.ctx, scope.relPath, expName)
				if !ok {
					expObf = expName
				}

				if fromSpec != "" {
					// Re-export from another module
					srcSym := sp.orig
					if isReexportTracked {
						if mapped, ok := lookupModuleExport(scope.ctx, targetMod, sp.orig); ok {
							srcSym = mapped
						}
					}
					if sp.hasAlias {
						scope.res.renameMap[sp.origTok.Start] = srcSym
						scope.res.renameMap[sp.aliasTok.Start] = expObf
					} else if srcSym != expObf {
						scope.res.exportSpecRewrite[sp.origTok.Start] = srcSym + " as " + expObf
					} else {
						scope.res.renameMap[sp.origTok.Start] = srcSym
					}
				} else {
					// Re-export of local module binding
					localObf, ok := scope.resolve(sp.orig)
					if !ok {
						localObf = sp.orig
					}
					if sp.hasAlias {
						scope.res.renameMap[sp.origTok.Start] = localObf
						scope.res.renameMap[sp.aliasTok.Start] = expObf
					} else if localObf != expObf {
						scope.res.exportSpecRewrite[sp.origTok.Start] = localObf + " as " + expObf
					} else {
						scope.res.renameMap[sp.origTok.Start] = expObf
					}
				}
			}
		}
		return
	}

	if isDefault {
		if toks[i].Kind == TokIdent && toks[i].Lit == "async" && i+1 < len(toks) && toks[i+1].Kind == TokKeyword && toks[i+1].Lit == "function" {
			walkFunctionExpr(toks[i:], scope, false)
			return
		}
		if toks[i].Kind == TokKeyword && toks[i].Lit == "function" {
			walkFunctionExpr(toks[i:], scope, false)
			return
		}
		if toks[i].Kind == TokKeyword && toks[i].Lit == "class" {
			walkClassExpr(toks[i:], scope, false)
			return
		}
		walkExprTokens(toks[i:], scope)
		return
	}

	walkDeclNode(toks[i:], scope)
}

func walkDeclNode(toks []Token, scope *jsScope) {
	if len(toks) == 0 {
		return
	}
	i := 0
	if toks[i].Kind == TokIdent && toks[i].Lit == "async" && i+1 < len(toks) && toks[i+1].Kind == TokKeyword && toks[i+1].Lit == "function" {
		walkFunctionExpr(toks, scope, true)
		return
	}
	if toks[i].Kind == TokKeyword {
		switch toks[i].Lit {
		case "function":
			walkFunctionExpr(toks, scope, true)
			return
		case "class":
			walkClassExpr(toks, scope, true)
			return
		case "const", "let", "var":
			walkVarDeclList(toks[1:], scope)
			return
		}
	}
	walkExprTokens(toks, scope)
}

func walkVarDeclList(toks []Token, scope *jsScope) {
	for _, decl := range splitJSTopCommas(toks) {
		if len(decl) == 0 {
			continue
		}
		eqIdx := -1
		depth := 0
		for i, t := range decl {
			if t.Kind == TokDelim {
				switch t.Lit {
				case "(", "[", "{":
					depth++
				case ")", "]", "}":
					if depth > 0 {
						depth--
					}
				}
			} else if depth == 0 && t.Kind == TokOp && t.Lit == "=" {
				eqIdx = i
				break
			}
		}
		if eqIdx < 0 {
			walkDestructurePattern(decl, scope, "")
			continue
		}
		patToks := decl[:eqIdx]
		initToks := decl[eqIdx+1:]

		// Check if initializer creates a custom require via createRequire(...)
		if matchesCreateRequireCall(initToks, scope) && len(patToks) == 1 && patToks[0].Kind == TokIdent {
			if scope.requireFuncs == nil {
				scope.requireFuncs = make(map[string]bool)
			}
			scope.requireFuncs[patToks[0].Lit] = true
		}

		// Check if initializer is `require('./trackedMod')`, `req('./trackedMod')`, `await import('./mod')`, or tracked alias.
		trackedTarget := ""
		if target, ok := matchRequireExpr(initToks, scope); ok {
			trackedTarget = target
		} else if len(initToks) == 1 && initToks[0].Kind == TokIdent {
			if target, ok := scope.resolveTrackedMod(initToks[0].Lit); ok {
				trackedTarget = target
			}
		}

		if trackedTarget != "" && len(patToks) == 1 && patToks[0].Kind == TokIdent {
			scope.trackedModRefs[patToks[0].Lit] = trackedTarget
		}

		walkDestructurePattern(patToks, scope, trackedTarget)
		walkExprTokens(initToks, scope)
	}
}

func matchesCreateRequireCall(toks []Token, scope *jsScope) bool {
	if len(toks) >= 3 && toks[0].Kind == TokIdent && scope.isCreateRequireFunc(toks[0].Lit) &&
		toks[1].Kind == TokDelim && toks[1].Lit == "(" &&
		toks[len(toks)-1].Kind == TokDelim && toks[len(toks)-1].Lit == ")" {
		return true
	}
	if len(toks) >= 5 && toks[0].Kind == TokIdent && scope.isModuleBuiltinRef(toks[0].Lit) &&
		toks[1].Kind == TokOp && toks[1].Lit == "." &&
		toks[2].Kind == TokIdent && toks[2].Lit == "createRequire" &&
		toks[3].Kind == TokDelim && toks[3].Lit == "(" &&
		toks[len(toks)-1].Kind == TokDelim && toks[len(toks)-1].Lit == ")" {
		return true
	}
	return false
}

func matchRequireExpr(toks []Token, scope *jsScope) (string, bool) {
	if len(toks) > 0 && toks[0].Kind == TokKeyword && toks[0].Lit == "await" {
		toks = toks[1:]
	}
	if len(toks) == 4 && toks[1].Kind == TokDelim && toks[1].Lit == "(" &&
		toks[2].Kind == TokString && toks[3].Kind == TokDelim && toks[3].Lit == ")" {
		if (toks[0].Kind == TokKeyword && toks[0].Lit == "import") ||
			(toks[0].Kind == TokIdent && scope.isRequireFunc(toks[0].Lit)) {
			spec := decodeJSStringContent(toks[2].RawContent)
			return ResolveJSModule(scope.relPath, spec, scope.ctx.ProjectFiles)
		}
	}
	return "", false
}

func walkDestructurePattern(pat []Token, scope *jsScope, trackedTarget string) {
	if len(pat) == 0 {
		return
	}
	i := 0
	if pat[0].Kind == TokOp && pat[0].Lit == "..." {
		i = 1
	}
	if i >= len(pat) {
		return
	}
	if pat[i].Kind == TokIdent {
		if obfN, ok := scope.resolve(pat[i].Lit); ok {
			scope.res.renameMap[pat[i].Start] = obfN
		}
		return
	}
	if pat[i].Kind == TokDelim && pat[i].Lit == "[" {
		end := findMatchingJSBracket(pat, i)
		if end > i {
			for _, elem := range splitJSTopCommas(pat[i+1 : end]) {
				subPat := stripDefaultVal(elem)
				walkDestructurePattern(subPat, scope, "")
				if len(subPat) < len(elem) && len(subPat)+1 < len(elem) {
					walkExprTokens(elem[len(subPat)+1:], scope)
				}
			}
		}
		return
	}
	if pat[i].Kind == TokDelim && pat[i].Lit == "{" {
		end := findMatchingJSBracket(pat, i)
		if end > i {
			for _, prop := range splitJSTopCommas(pat[i+1 : end]) {
				if len(prop) == 0 {
					continue
				}
				if prop[0].Kind == TokOp && prop[0].Lit == "..." {
					walkDestructurePattern(prop[1:], scope, "")
					continue
				}
				colon := findJSTopDelim(prop, ":")
				if colon >= 0 {
					keyToks := prop[:colon]
					valPart := prop[colon+1:]
					// Computed key `[expr]: target`
					if len(keyToks) >= 2 && keyToks[0].Kind == TokDelim && keyToks[0].Lit == "[" {
						walkExprTokens(keyToks[1:len(keyToks)-1], scope)
					} else if len(keyToks) == 1 && keyToks[0].Kind == TokIdent {
						if trackedTarget != "" {
							if obfKey, ok := lookupModuleExport(scope.ctx, trackedTarget, keyToks[0].Lit); ok {
								scope.res.propKeyRewrite[keyToks[0].Start] = obfKey
							}
						} else if keyToks[0].Lit != "__proto__" {
							scope.res.encodeObjKey[keyToks[0].Start] = true
						}
					} else if len(keyToks) == 1 && keyToks[0].Kind == TokNumber {
						scope.res.numericKeyToks[keyToks[0].Start] = true
					}
					subPat := stripDefaultVal(valPart)
					walkDestructurePattern(subPat, scope, "")
					if len(subPat) < len(valPart) && len(subPat)+1 < len(valPart) {
						walkExprTokens(valPart[len(subPat)+1:], scope)
					}
				} else {
					// Shorthand `{ x }` or `{ x = defaultExpr }`
					subPat := stripDefaultVal(prop)
					if len(subPat) == 1 && subPat[0].Kind == TokIdent {
						t := subPat[0]
						obfVal, ok := scope.resolve(t.Lit)
						if !ok {
							obfVal = t.Lit
						}
						if trackedTarget != "" {
							keyName := t.Lit
							if obfKey, ok := lookupModuleExport(scope.ctx, trackedTarget, t.Lit); ok {
								keyName = obfKey
							}
							if keyName != obfVal {
								scope.res.shorthandExpand[t.Start] = keyName + ": " + obfVal
							} else {
								scope.res.renameMap[t.Start] = obfVal
							}
						} else if t.Lit != "__proto__" {
							scope.res.shorthandEncode[t.Start] = ShorthandEntry{OrigKey: t.Lit, ObfVal: obfVal}
						}
					}
					if len(subPat) < len(prop) && len(subPat)+1 < len(prop) {
						walkExprTokens(prop[len(subPat)+1:], scope)
					}
				}
			}
		}
	}
}

func walkControlNode(n *JSNode, parent *jsScope) {
	if n == nil {
		return
	}
	blkScope := &jsScope{
		kind:           jsScopeBlock,
		parent:         parent,
		relPath:        parent.relPath,
		scopeTag:       parent.scopeTag,
		bindings:       make(map[string]string),
		trackedModRefs: make(map[string]string),
		labels:         make(map[string]string),
		ctx:            parent.ctx,
		res:            parent.res,
	}

	// Pre-hoist `let`/`const`/`class` in `for (...)` header or `catch (err)` param!
	if len(n.Tokens) > 0 && n.Tokens[0].Kind == TokKeyword && n.Tokens[0].Lit == "for" && len(n.CondToks) > 2 {
		inner := n.CondToks[1 : len(n.CondToks)-1]
		if len(inner) > 0 && inner[0].Kind == TokKeyword && (inner[0].Lit == "let" || inner[0].Lit == "const") {
			end := len(inner)
			for k := 1; k < len(inner); k++ {
				if (inner[k].Kind == TokDelim && inner[k].Lit == ";") ||
					(inner[k].Kind == TokKeyword && inner[k].Lit == "in") ||
					(inner[k].Kind == TokIdent && inner[k].Lit == "of") {
					end = k
					break
				}
			}
			for _, name := range extractVarDeclBindings(inner[1:end]) {
				blkScope.bind(name)
			}
		}
		walkForHeader(inner, blkScope)
	} else if len(n.Tokens) > 0 && n.Tokens[0].Kind == TokKeyword && n.Tokens[0].Lit == "catch" && len(n.CondToks) > 2 {
		inner := n.CondToks[1 : len(n.CondToks)-1]
		for _, name := range extractPatternBindings(inner) {
			blkScope.bind(name)
		}
		walkDestructurePattern(inner, blkScope, "")
	} else if len(n.CondToks) > 0 {
		walkExprTokens(n.CondToks, blkScope)
	}

	if n.IsSwitch {
		var allCaseNodes []*JSNode
		for _, sc := range n.SwitchCases {
			allCaseNodes = append(allCaseNodes, sc.Body...)
		}
		hoistBindings(allCaseNodes, blkScope, false)
		for _, sc := range n.SwitchCases {
			if len(sc.ExprToks) > 0 {
				walkExprTokens(sc.ExprToks, blkScope)
			}
			walkNodeList(sc.Body, blkScope)
		}
	} else {
		hoistBindings(n.Body, blkScope, false)
		walkNodeList(n.Body, blkScope)
	}

	if len(n.PostToks) > 0 && !n.IsSwitch {
		walkExprTokens(n.PostToks, blkScope)
	}
	if n.ElseNode != nil {
		walkControlNode(n.ElseNode, parent)
	}
}

func walkForHeader(inner []Token, scope *jsScope) {
	// Check `for (let/const/var x of/in expr)` vs `for (init; cond; post)`
	semi := findJSTopDelim(inner, ";")
	if semi >= 0 {
		initPart := inner[:semi]
		rest := inner[semi+1:]
		if len(initPart) > 0 && initPart[0].Kind == TokKeyword && (initPart[0].Lit == "let" || initPart[0].Lit == "const" || initPart[0].Lit == "var") {
			walkVarDeclList(initPart[1:], scope)
		} else {
			walkExprTokens(initPart, scope)
		}
		walkExprTokens(rest, scope)
		return
	}
	// `for (let x of expr)` or `for (x in expr)`
	kwIdx := -1
	depth := 0
	for i, t := range inner {
		if t.Kind == TokDelim {
			switch t.Lit {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				if depth > 0 {
					depth--
				}
			}
		}
		if depth == 0 && ((t.Kind == TokKeyword && t.Lit == "in") || (t.Kind == TokIdent && t.Lit == "of")) {
			kwIdx = i
			break
		}
	}
	if kwIdx < 0 {
		walkExprTokens(inner, scope)
		return
	}
	lhs := inner[:kwIdx]
	rhs := inner[kwIdx+1:]
	if len(lhs) > 0 && lhs[0].Kind == TokKeyword && (lhs[0].Lit == "let" || lhs[0].Lit == "const" || lhs[0].Lit == "var") {
		walkDestructurePattern(lhs[1:], scope, "")
	} else {
		walkDestructurePattern(lhs, scope, "")
	}
	walkExprTokens(rhs, scope)
}

func hoistBlockDeclsOnly(toks []Token, blkScope *jsScope) {
	// Inside switch { case ...: let x = ... }
	for i := 0; i < len(toks); i++ {
		if toks[i].Kind == TokKeyword && (toks[i].Lit == "let" || toks[i].Lit == "const" || toks[i].Lit == "class") {
			if toks[i].Lit == "class" && i+1 < len(toks) && toks[i+1].Kind == TokIdent {
				blkScope.bind(toks[i+1].Lit)
			}
		}
	}
}

func walkFunctionExpr(toks []Token, parent *jsScope, isDecl bool) int {
	// Returns number of tokens consumed in `toks`.
	i := 0
	if i < len(toks) && toks[i].Kind == TokIdent && toks[i].Lit == "async" {
		i++
	}
	if i < len(toks) && toks[i].Kind == TokKeyword && toks[i].Lit == "function" {
		i++
	}
	if i < len(toks) && toks[i].Kind == TokOp && toks[i].Lit == "*" {
		i++
	}

	fnName := ""
	fnNameTokIdx := -1
	if i < len(toks) && toks[i].Kind == TokIdent {
		fnName = toks[i].Lit
		fnNameTokIdx = i
		i++
	}

	fnScope := &jsScope{
		kind:           jsScopeFunction,
		parent:         parent,
		relPath:        parent.relPath,
		scopeTag:       "fn:" + fnName,
		bindings:       make(map[string]string),
		trackedModRefs: make(map[string]string),
		labels:         make(map[string]string),
		ctx:            parent.ctx,
		res:            parent.res,
	}

	if fnName != "" {
		if isDecl {
			if obfN, ok := parent.resolve(fnName); ok {
				parent.res.renameMap[toks[fnNameTokIdx].Start] = obfN
			}
		} else {
			// Function expression name is bound inside `fnScope`
			obfN := fnScope.bind(fnName)
			parent.res.renameMap[toks[fnNameTokIdx].Start] = obfN
		}
	}

	// Parameters `(...)`
	if i < len(toks) && toks[i].Kind == TokDelim && toks[i].Lit == "(" {
		endP := findMatchingJSBracket(toks, i)
		if endP > i {
			paramToks := toks[i+1 : endP]
			for _, elem := range splitJSTopCommas(paramToks) {
				subPat := stripDefaultVal(elem)
				for _, pName := range extractPatternBindings(subPat) {
					fnScope.bind(pName)
				}
				walkDestructurePattern(subPat, fnScope, "")
				if len(subPat) < len(elem) && len(subPat)+1 < len(elem) {
					walkExprTokens(elem[len(subPat)+1:], fnScope)
				}
			}
			i = endP + 1
		}
	}

	// Body `{ ... }`
	if i < len(toks) && toks[i].Kind == TokDelim && toks[i].Lit == "{" {
		endB := findMatchingJSBracket(toks, i)
		if endB > i {
			bodyToks := toks[i+1 : endB]
			bp := &stmtParser{toks: bodyToks}
			bodyNodes := bp.parseTopLevel()
			hoistBindings(bodyNodes, fnScope, true)
			walkNodeList(bodyNodes, fnScope)
			parent.res.parsedBodies[toks[i].Start] = ParsedBody{Nodes: bodyNodes, EndOffset: toks[endB].Start}
			return endB + 1
		}
	}
	return len(toks)
}

func walkClassExpr(toks []Token, parent *jsScope, isDecl bool) int {
	i := 1 // skip 'class'
	clsName := ""
	clsNameIdx := -1
	if i < len(toks) && toks[i].Kind == TokIdent {
		clsName = toks[i].Lit
		clsNameIdx = i
		i++
	}
	innerScope := parent
	if clsName != "" {
		if isDecl {
			if obfN, ok := parent.resolve(clsName); ok {
				parent.res.renameMap[toks[clsNameIdx].Start] = obfN
			}
		} else {
			innerScope = &jsScope{
				kind:           jsScopeBlock,
				parent:         parent,
				relPath:        parent.relPath,
				scopeTag:       "cls:" + clsName,
				bindings:       make(map[string]string),
				trackedModRefs: make(map[string]string),
				labels:         make(map[string]string),
				ctx:            parent.ctx,
				res:            parent.res,
			}
			obfN := innerScope.bind(clsName)
			parent.res.renameMap[toks[clsNameIdx].Start] = obfN
		}
	}

	// Optional `extends <expr>` before `{`
	braceIdx := -1
	depth := 0
	for j := i; j < len(toks); j++ {
		if toks[j].Kind == TokDelim {
			switch toks[j].Lit {
			case "(", "[":
				depth++
			case ")", "]":
				if depth > 0 {
					depth--
				}
			case "{":
				if depth == 0 {
					braceIdx = j
				}
			}
		}
		if braceIdx >= 0 {
			break
		}
	}
	if braceIdx > i {
		if toks[i].Kind == TokKeyword && toks[i].Lit == "extends" {
			walkExprTokens(toks[i+1:braceIdx], innerScope)
		}
	}
	if braceIdx < 0 {
		return len(toks)
	}
	endB := findMatchingJSBracket(toks, braceIdx)
	if endB <= braceIdx {
		return len(toks)
	}
	walkClassBody(toks[braceIdx+1:endB], innerScope)
	return endB + 1
}

func walkClassBody(body []Token, scope *jsScope) {
	i := 0
	for i < len(body) {
		t := body[i]
		if t.Kind == TokDelim && t.Lit == ";" {
			i++
			continue
		}
		// `static { ... }` static initializer block
		if t.Kind == TokKeyword && t.Lit == "static" && i+1 < len(body) && body[i+1].Kind == TokDelim && body[i+1].Lit == "{" {
			endB := findMatchingJSBracket(body, i+1)
			if endB > i+1 {
				bp := &stmtParser{toks: body[i+2 : endB]}
				nodes := bp.parseTopLevel()
				blk := &jsScope{
					kind:           jsScopeFunction,
					parent:         scope,
					relPath:        scope.relPath,
					scopeTag:       "static",
					bindings:       make(map[string]string),
					trackedModRefs: make(map[string]string),
					labels:         make(map[string]string),
					ctx:            scope.ctx,
					res:            scope.res,
				}
				hoistBindings(nodes, blk, true)
				walkNodeList(nodes, blk)
				scope.res.parsedBodies[body[i+1].Start] = ParsedBody{Nodes: nodes, EndOffset: body[endB].Start}
				i = endB + 1
				continue
			}
		}
		// Skip modifiers: `static`, `async`, `get`, `set`, `*`
		for i < len(body) {
			cur := body[i]
			if cur.Kind == TokKeyword && cur.Lit == "static" {
				i++
				continue
			}
			if cur.Kind == TokIdent && (cur.Lit == "async" || cur.Lit == "get" || cur.Lit == "set") &&
				i+1 < len(body) && (body[i+1].Kind == TokIdent || body[i+1].Kind == TokPrivateIdent || (body[i+1].Kind == TokDelim && body[i+1].Lit == "[") || (body[i+1].Kind == TokOp && body[i+1].Lit == "*")) {
				i++
				continue
			}
			if cur.Kind == TokOp && cur.Lit == "*" {
				i++
				continue
			}
			break
		}
		if i >= len(body) {
			break
		}
		// Computed key `[expr]`
		if body[i].Kind == TokDelim && body[i].Lit == "[" {
			endK := findMatchingJSBracket(body, i)
			if endK > i {
				walkExprTokens(body[i+1:endK], scope)
				i = endK + 1
			} else {
				i++
			}
		} else {
			// Property / method name token (kept intact!)
			i++
		}
		if i >= len(body) {
			break
		}
		// Method `(params) { body }`
		if body[i].Kind == TokDelim && body[i].Lit == "(" {
			endP := findMatchingJSBracket(body, i)
			if endP > i && endP+1 < len(body) && body[endP+1].Kind == TokDelim && body[endP+1].Lit == "{" {
				endB := findMatchingJSBracket(body, endP+1)
				if endB > endP+1 {
					mScope := &jsScope{
						kind:           jsScopeFunction,
						parent:         scope,
						relPath:        scope.relPath,
						scopeTag:       "method",
						bindings:       make(map[string]string),
						trackedModRefs: make(map[string]string),
						labels:         make(map[string]string),
						ctx:            scope.ctx,
						res:            scope.res,
					}
					for _, elem := range splitJSTopCommas(body[i+1 : endP]) {
						subPat := stripDefaultVal(elem)
						for _, pName := range extractPatternBindings(subPat) {
							mScope.bind(pName)
						}
						walkDestructurePattern(subPat, mScope, "")
						if len(subPat) < len(elem) && len(subPat)+1 < len(elem) {
							walkExprTokens(elem[len(subPat)+1:], mScope)
						}
					}
					bp := &stmtParser{toks: body[endP+2 : endB]}
					nodes := bp.parseTopLevel()
					hoistBindings(nodes, mScope, true)
					walkNodeList(nodes, mScope)
					scope.res.parsedBodies[body[endP+1].Start] = ParsedBody{Nodes: nodes, EndOffset: body[endB].Start}
					i = endB + 1
					continue
				}
			}
		}
		// Field `= init`
		if body[i].Kind == TokOp && body[i].Lit == "=" {
			i++
			startInit := i
			d := 0
			for i < len(body) {
				if body[i].Kind == TokDelim {
					switch body[i].Lit {
					case "(", "[", "{":
						d++
					case ")", "]", "}":
						if d > 0 {
							d--
						}
					case ";":
						if d == 0 {
							goto doneField
						}
					}
				}
				if d == 0 && i > startInit && body[i].HadNewlineBefore && shouldInsertASI(body[i-1], body[i]) {
					goto doneField
				}
				i++
			}
		doneField:
			walkExprTokens(body[startInit:i], scope)
			continue
		}
		i++
	}
}

func walkExprTokens(toks []Token, scope *jsScope) {
	if len(toks) == 0 {
		return
	}

	// Check for `module.exports = { ... }` special CJS export pattern.
	if len(toks) >= 5 && toks[0].Kind == TokIdent && toks[0].Lit == "module" &&
		toks[1].Kind == TokOp && toks[1].Lit == "." &&
		toks[2].Kind == TokIdent && toks[2].Lit == "exports" &&
		toks[3].Kind == TokOp && toks[3].Lit == "=" &&
		toks[4].Kind == TokDelim && toks[4].Lit == "{" {
		endB := findMatchingJSBracket(toks, 4)
		if endB == len(toks)-1 {
			walkObjectLiteral(toks[5:endB], scope, true)
			return
		}
	}

	for i := 0; i < len(toks); i++ {
		t := toks[i]

		// Template literal interpolation expressions
		if t.Kind == TokTemplate {
			for pIdx := range t.TplParts {
				if t.TplParts[pIdx].IsExpr {
					walkExprTokens(t.TplParts[pIdx].ExprTokens, scope)
				}
			}
			continue
		}

		// `function ...` expression
		if (t.Kind == TokKeyword && t.Lit == "function") ||
			(t.Kind == TokIdent && t.Lit == "async" && i+1 < len(toks) && toks[i+1].Kind == TokKeyword && toks[i+1].Lit == "function") {
			consumed := walkFunctionExpr(toks[i:], scope, false)
			i += consumed - 1
			continue
		}

		// `class ...` expression
		if t.Kind == TokKeyword && t.Lit == "class" {
			consumed := walkClassExpr(toks[i:], scope, false)
			i += consumed - 1
			continue
		}

		// Arrow function `(params) => body` or `async (params) => body`
		if t.Kind == TokIdent && t.Lit == "async" && i+1 < len(toks) && toks[i+1].Kind == TokDelim && toks[i+1].Lit == "(" {
			if endP := findMatchingJSBracket(toks, i+1); endP > i+1 && endP+1 < len(toks) && toks[endP+1].Kind == TokOp && toks[endP+1].Lit == "=>" {
				consumed := walkArrowFunction(toks[i:], 1, endP-i, scope)
				i += consumed - 1
				continue
			}
		}
		if t.Kind == TokDelim && t.Lit == "(" {
			if endP := findMatchingJSBracket(toks, i); endP > i && endP+1 < len(toks) && toks[endP+1].Kind == TokOp && toks[endP+1].Lit == "=>" {
				consumed := walkArrowFunction(toks[i:], 0, endP-i, scope)
				i += consumed - 1
				continue
			}
		}
		// Single-param arrow `x => body` or `async x => body`
		if t.Kind == TokIdent && t.Lit == "async" && i+2 < len(toks) && toks[i+1].Kind == TokIdent && toks[i+2].Kind == TokOp && toks[i+2].Lit == "=>" {
			consumed := walkSingleParamArrow(toks[i:], 1, scope)
			i += consumed - 1
			continue
		}
		if t.Kind == TokIdent && i+1 < len(toks) && toks[i+1].Kind == TokOp && toks[i+1].Lit == "=>" {
			consumed := walkSingleParamArrow(toks[i:], 0, scope)
			i += consumed - 1
			continue
		}

		// Object literal or assignment destructuring `{ ... }`
		if t.Kind == TokDelim && t.Lit == "{" {
			endB := findMatchingJSBracket(toks, i)
			if endB > i {
				// Check if destructuring assignment `({ ... } = rhs)` or `{ ... } = rhs`
				if endB+1 < len(toks) && toks[endB+1].Kind == TokOp && toks[endB+1].Lit == "=" {
					walkDestructurePattern(toks[i:endB+1], scope, "")
				} else {
					walkObjectLiteral(toks[i+1:endB], scope, false)
				}
				i = endB
				continue
			}
		}

		if t.Kind != TokIdent {
			continue
		}

		// Member property access `obj.prop` or `obj?.prop`
		if i > 0 && toks[i-1].Kind == TokOp && (toks[i-1].Lit == "." || toks[i-1].Lit == "?.") {
			// `exports.foo` or `module.exports.foo`
			if (i >= 2 && toks[i-2].Kind == TokIdent && toks[i-2].Lit == "exports" &&
				(i == 2 || !(toks[i-3].Kind == TokOp && (toks[i-3].Lit == "." || toks[i-3].Lit == "?.")))) ||
				(i >= 4 && toks[i-4].Kind == TokIdent && toks[i-4].Lit == "module" && toks[i-3].Lit == "." && toks[i-2].Lit == "exports") {
				if obfExp, ok := lookupModuleExport(scope.ctx, scope.relPath, t.Lit); ok {
					scope.res.renameMap[t.Start] = obfExp
				}
				continue
			}
			// `trackedMod.sym`
			if i >= 2 && toks[i-2].Kind == TokIdent {
				if targetMod, ok := scope.resolveTrackedMod(toks[i-2].Lit); ok {
					if obfExp, ok := lookupModuleExport(scope.ctx, targetMod, t.Lit); ok {
						scope.res.renameMap[t.Start] = obfExp
					}
				}
			}
			continue
		}

		// `break label` / `continue label`
		if i > 0 && toks[i-1].Kind == TokKeyword && (toks[i-1].Lit == "break" || toks[i-1].Lit == "continue") {
			if obfLbl, ok := scope.resolveLabel(t.Lit); ok {
				scope.res.renameMap[t.Start] = obfLbl
			}
			continue
		}

		// `x = require('./trackedMod')` or `x = await import('./mod')` or `req = createRequire(...)`
		if i+2 < len(toks) && toks[i+1].Kind == TokOp && toks[i+1].Lit == "=" {
			rhsEnd := i + 2
			d := 0
			for rhsEnd < len(toks) {
				if toks[rhsEnd].Kind == TokDelim {
					switch toks[rhsEnd].Lit {
					case "(", "[", "{":
						d++
					case ")", "]", "}":
						if d == 0 {
							goto doneRhs
						}
						d--
					case ",", ";":
						if d == 0 {
							goto doneRhs
						}
					}
				}
				rhsEnd++
			}
		doneRhs:
			if matchesCreateRequireCall(toks[i+2:rhsEnd], scope) {
				if scope.requireFuncs == nil {
					scope.requireFuncs = make(map[string]bool)
				}
				scope.requireFuncs[t.Lit] = true
			}
			if target, ok := matchRequireExpr(toks[i+2:rhsEnd], scope); ok {
				scope.trackedModRefs[t.Lit] = target
			}
		}

		if obfN, ok := scope.resolve(t.Lit); ok {
			scope.res.renameMap[t.Start] = obfN
		}
	}
}

func walkObjectLiteral(inner []Token, scope *jsScope, isModuleExports bool) {
	props := splitJSTopCommas(inner)
	for _, prop := range props {
		if len(prop) == 0 {
			continue
		}
		if prop[0].Kind == TokOp && prop[0].Lit == "..." {
			walkExprTokens(prop[1:], scope)
			continue
		}

		// Check method / getter / setter / async method inside object literal
		kIdx := 0
		if prop[0].Kind == TokIdent && (prop[0].Lit == "get" || prop[0].Lit == "set" || prop[0].Lit == "async") &&
			len(prop) > 1 && (prop[1].Kind == TokIdent || (prop[1].Kind == TokDelim && prop[1].Lit == "[") || (prop[1].Kind == TokOp && prop[1].Lit == "*")) {
			kIdx = 1
		}
		if kIdx < len(prop) && prop[kIdx].Kind == TokOp && prop[kIdx].Lit == "*" {
			kIdx++
		}
		if kIdx < len(prop) && prop[kIdx].Kind == TokDelim && prop[kIdx].Lit == "[" {
			// Computed property `[keyExpr]: val` or `[keyExpr]() { ... }`
			endK := findMatchingJSBracket(prop, kIdx)
			if endK > kIdx {
				walkExprTokens(prop[kIdx+1:endK], scope)
				if endK+1 < len(prop) && prop[endK+1].Kind == TokDelim && prop[endK+1].Lit == "(" {
					walkMethodRemainder(prop[endK+1:], scope)
				} else if endK+1 < len(prop) && prop[endK+1].Kind == TokDelim && prop[endK+1].Lit == ":" {
					walkExprTokens(prop[endK+2:], scope)
				}
				continue
			}
		}

		// Check method shorthand `foo(a, b) { ... }`
		if kIdx+1 < len(prop) && prop[kIdx].Kind == TokIdent && prop[kIdx+1].Kind == TokDelim && prop[kIdx+1].Lit == "(" {
			if isModuleExports {
				if expObf, ok := lookupModuleExport(scope.ctx, scope.relPath, prop[kIdx].Lit); ok {
					scope.res.propKeyRewrite[prop[kIdx].Start] = expObf
				}
			}
			walkMethodRemainder(prop[kIdx+1:], scope)
			continue
		}

		// Normal `key: val`
		colon := findJSTopDelim(prop, ":")
		if colon >= 0 {
			keyToks := prop[:colon]
			if len(keyToks) == 1 {
				if keyToks[0].Kind == TokNumber {
					scope.res.numericKeyToks[keyToks[0].Start] = true
				} else if keyToks[0].Kind == TokIdent {
					if isModuleExports {
						if expObf, ok := lookupModuleExport(scope.ctx, scope.relPath, keyToks[0].Lit); ok {
							scope.res.propKeyRewrite[keyToks[0].Start] = expObf
						}
					} else if keyToks[0].Lit != "__proto__" {
						scope.res.encodeObjKey[keyToks[0].Start] = true
					}
				}
			}
			walkExprTokens(prop[colon+1:], scope)
			continue
		}

		// Shorthand `{ x }` (or `{ x = def }` in destructuring assignment wrapped in parens)
		subPat := stripDefaultVal(prop)
		if len(subPat) == 1 && subPat[0].Kind == TokIdent {
			t := subPat[0]
			obfVal, ok := scope.resolve(t.Lit)
			if !ok {
				obfVal = t.Lit
			}
			if isModuleExports {
				expKey := t.Lit
				if expObf, ok := lookupModuleExport(scope.ctx, scope.relPath, t.Lit); ok {
					expKey = expObf
				}
				scope.res.shorthandExpand[t.Start] = expKey + ": " + obfVal
			} else if t.Lit != "__proto__" {
				scope.res.shorthandEncode[t.Start] = ShorthandEntry{OrigKey: t.Lit, ObfVal: obfVal}
			}
		}
		if len(subPat) < len(prop) && len(subPat)+1 < len(prop) {
			walkExprTokens(prop[len(subPat)+1:], scope)
		}
	}
}

func walkMethodRemainder(toks []Token, parent *jsScope) {
	if len(toks) == 0 || toks[0].Kind != TokDelim || toks[0].Lit != "(" {
		walkExprTokens(toks, parent)
		return
	}
	endP := findMatchingJSBracket(toks, 0)
	if endP <= 0 {
		walkExprTokens(toks, parent)
		return
	}
	mScope := &jsScope{
		kind:           jsScopeFunction,
		parent:         parent,
		relPath:        parent.relPath,
		scopeTag:       "objmethod",
		bindings:       make(map[string]string),
		trackedModRefs: make(map[string]string),
		labels:         make(map[string]string),
		ctx:            parent.ctx,
		res:            parent.res,
	}
	for _, elem := range splitJSTopCommas(toks[1:endP]) {
		subPat := stripDefaultVal(elem)
		for _, pName := range extractPatternBindings(subPat) {
			mScope.bind(pName)
		}
		walkDestructurePattern(subPat, mScope, "")
		if len(subPat) < len(elem) && len(subPat)+1 < len(elem) {
			walkExprTokens(elem[len(subPat)+1:], mScope)
		}
	}
	if endP+1 < len(toks) && toks[endP+1].Kind == TokDelim && toks[endP+1].Lit == "{" {
		endB := findMatchingJSBracket(toks, endP+1)
		if endB > endP+1 {
			bp := &stmtParser{toks: toks[endP+2 : endB]}
			nodes := bp.parseTopLevel()
			hoistBindings(nodes, mScope, true)
			walkNodeList(nodes, mScope)
			parent.res.parsedBodies[toks[endP+1].Start] = ParsedBody{Nodes: nodes, EndOffset: toks[endB].Start}
		}
	}
}

func walkArrowFunction(toks []Token, openIdx, closeIdx int, parent *jsScope) int {
	fnScope := &jsScope{
		kind:           jsScopeFunction,
		parent:         parent,
		relPath:        parent.relPath,
		scopeTag:       "arrow",
		bindings:       make(map[string]string),
		trackedModRefs: make(map[string]string),
		labels:         make(map[string]string),
		ctx:            parent.ctx,
		res:            parent.res,
	}
	for _, elem := range splitJSTopCommas(toks[openIdx+1 : closeIdx]) {
		subPat := stripDefaultVal(elem)
		for _, pName := range extractPatternBindings(subPat) {
			fnScope.bind(pName)
		}
		walkDestructurePattern(subPat, fnScope, "")
		if len(subPat) < len(elem) && len(subPat)+1 < len(elem) {
			walkExprTokens(elem[len(subPat)+1:], fnScope)
		}
	}
	bodyStart := closeIdx + 2 // skip ')' and '=>'
	return walkArrowBody(toks, bodyStart, fnScope)
}

func walkSingleParamArrow(toks []Token, paramIdx int, parent *jsScope) int {
	fnScope := &jsScope{
		kind:           jsScopeFunction,
		parent:         parent,
		relPath:        parent.relPath,
		scopeTag:       "arrow",
		bindings:       make(map[string]string),
		trackedModRefs: make(map[string]string),
		labels:         make(map[string]string),
		ctx:            parent.ctx,
		res:            parent.res,
	}
	pTok := toks[paramIdx]
	obfP := fnScope.bind(pTok.Lit)
	parent.res.renameMap[pTok.Start] = obfP
	return walkArrowBody(toks, paramIdx+2, fnScope)
}

func walkArrowBody(toks []Token, bodyStart int, fnScope *jsScope) int {
	if bodyStart >= len(toks) {
		return len(toks)
	}
	if toks[bodyStart].Kind == TokDelim && toks[bodyStart].Lit == "{" {
		endB := findMatchingJSBracket(toks, bodyStart)
		if endB > bodyStart {
			bp := &stmtParser{toks: toks[bodyStart+1 : endB]}
			nodes := bp.parseTopLevel()
			hoistBindings(nodes, fnScope, true)
			walkNodeList(nodes, fnScope)
			fnScope.res.parsedBodies[toks[bodyStart].Start] = ParsedBody{Nodes: nodes, EndOffset: toks[endB].Start}
			return endB + 1
		}
	}
	// Concise arrow expression body up to top-level ',' / ';' / ')' / ']' / '}'
	depth := 0
	end := bodyStart
	for end < len(toks) {
		t := toks[end]
		if t.Kind == TokDelim {
			switch t.Lit {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				if depth == 0 {
					goto doneArrowExpr
				}
				depth--
			case ",", ";":
				if depth == 0 {
					goto doneArrowExpr
				}
			}
		}
		end++
	}
doneArrowExpr:
	walkExprTokens(toks[bodyStart:end], fnScope)
	return end
}

func shouldRenameJSIdent(name string) bool {
	if name == "" || name == "arguments" || name == "undefined" || name == "NaN" || name == "Infinity" {
		return false
	}
	if strings.HasPrefix(name, "#") {
		return false
	}
	return !obf.IsReservedWord(obf.LangJavaScript, name)
}
