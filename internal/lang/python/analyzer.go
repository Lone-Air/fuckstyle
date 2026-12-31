package python

import (
	"path"
	"strings"

	"fuckstyle/internal/obf"
)

// RelPathToModName converts a normalized Python file path (e.g. "pkg/mod.py", "pkg/__init__.py")
// into its dotted module name (e.g. "pkg.mod", "pkg").
func RelPathToModName(relPath string) string {
	norm := obf.NormalizeRelPath(relPath)
	noExt := strings.TrimSuffix(norm, ".py")
	if noExt == "__init__" {
		return "__init__"
	}
	noExt = strings.TrimSuffix(noExt, "/__init__")
	return strings.ReplaceAll(noExt, "/", ".")
}

// PackageDirDotted returns the dotted package directory for relPath.
func PackageDirDotted(relPath string) string {
	norm := obf.NormalizeRelPath(relPath)
	if norm == "__init__.py" {
		return ""
	}
	if strings.HasSuffix(norm, "/__init__.py") {
		dir := strings.TrimSuffix(norm, "/__init__.py")
		return strings.ReplaceAll(dir, "/", ".")
	}
	dir := path.Dir(norm)
	if dir == "." || dir == "" {
		return ""
	}
	return strings.ReplaceAll(dir, "/", ".")
}

// ResolveModulePath resolves an import target (supporting level > 0 relative imports
// and subdirectory entrypoint packages) against ctx.ProjectFiles.
// Returns (dottedModName, true) if the target resolves to a tracked Python file in ProjectFiles.
func ResolveModulePath(currentRelPath string, level int, modSpec string, projectFiles map[string]obf.Language) (string, bool) {
	if level == 0 {
		if modSpec == "" {
			return "", false
		}
		if hasPythonModuleFile(modSpec, projectFiles) {
			return modSpec, true
		}
		pkg := PackageDirDotted(currentRelPath)
		if pkg != "" {
			parts := strings.Split(pkg, ".")
			for i := len(parts); i >= 1; i-- {
				cand := strings.Join(parts[:i], ".") + "." + modSpec
				if hasPythonModuleFile(cand, projectFiles) {
					return cand, true
				}
			}
		}
		return "", false
	}

	pkg := PackageDirDotted(currentRelPath)
	var baseParts []string
	if pkg != "" {
		baseParts = strings.Split(pkg, ".")
	}
	pop := level - 1
	if pop > len(baseParts) {
		return "", false
	}
	baseParts = baseParts[:len(baseParts)-pop]
	if modSpec != "" {
		baseParts = append(baseParts, strings.Split(modSpec, ".")...)
	}
	if len(baseParts) == 0 {
		if projectFiles["__init__.py"] == obf.LangPython {
			return "__init__", true
		}
		return "", false
	}
	cand := strings.Join(baseParts, ".")
	if hasPythonModuleFile(cand, projectFiles) {
		return cand, true
	}
	return "", false
}

func resolvePythonPkgOrDir(currentRelPath, dotted string, projectFiles map[string]obf.Language) (string, bool) {
	if dotted == "" || projectFiles == nil {
		return "", false
	}
	if isPythonPkgOrDirExact(dotted, projectFiles) {
		return dotted, true
	}
	pkg := PackageDirDotted(currentRelPath)
	if pkg != "" {
		parts := strings.Split(pkg, ".")
		for i := len(parts); i >= 1; i-- {
			cand := strings.Join(parts[:i], ".") + "." + dotted
			if isPythonPkgOrDirExact(cand, projectFiles) {
				return cand, true
			}
		}
	}
	return "", false
}

func isPythonPkgOrDirExact(dotted string, projectFiles map[string]obf.Language) bool {
	if hasPythonModuleFile(dotted, projectFiles) {
		return true
	}
	prefix := strings.ReplaceAll(dotted, ".", "/") + "/"
	for p, lang := range projectFiles {
		if lang == obf.LangPython && strings.HasPrefix(p, prefix) {
			return true
		}
	}
	return false
}

func hasPythonModuleFile(dotted string, projectFiles map[string]obf.Language) bool {
	if dotted == "" || projectFiles == nil {
		return false
	}
	slashed := strings.ReplaceAll(dotted, ".", "/")
	if projectFiles[slashed+".py"] == obf.LangPython {
		return true
	}
	if projectFiles[slashed+"/__init__.py"] == obf.LangPython {
		return true
	}
	return false
}

type importBinding struct {
	localName   string
	isStar      bool
	isFuture    bool
	isProject   bool
	targetMod   string // For `import pkg.mod as alias` or `from pkg import submod`, the module path
	importedSym string // For `from mod import sym`, the original symbol name in targetMod (empty if module import)
	keepLocal   bool   // True for dotted `import pkg.mod` without `as`, where top-level pkg is kept
	rawTokens   []Token
}

type funcDeclInfo struct {
	name           string
	params         []string
	hasKwargs      bool
	hasDecorators  bool
	preserveParams bool
}

type analysisResult struct {
	modName         string
	renameMap       map[int]string             // tok.Start -> obfuscated ident
	importStmtPlans map[*Stmt]importRewritePlan
	moduleBindings  map[string]string          // origName -> obfName
	classAttrs      map[string]string          // origAttr -> obfAttr
	funcParams      map[string]map[string]string // origFunc -> param -> obfParam
	starImportMods  []string                   // tracked project modules imported via `from mod import *`
	casePatternInts map[int]bool               // tok.Start of ints inside `case <pattern>:` (do not XOR)
	allStringToks   map[int]bool               // tok.Start of string tokens inside __all__ = [...]
}

type importRewritePlan struct {
	isImport     bool // true: `import ...`, false: `from ... import ...`
	isFuture     bool
	isStar       bool
	level        int
	fromMod      string // original module spec after `from`
	targetMod    string // resolved project module (if isProject)
	isProject    bool
	items        []importItemPlan
}

type importItemPlan struct {
	origPath     string // e.g. "pkg.mod" for import, or "sym" for from-import
	origAlias    string // bound local name (same as origPath if no `as`, or top pkg if dotted import)
	obfExport    string // renamed symbol in target project module (if applicable)
	obfLocal     string // renamed local binding (if renamed)
	isSubmodule  bool   // in `from pkg import submod`, submod is a child module
	keepOrigName bool   // e.g. `import pkg.mod` without `as`
}

const sharedPythonAttrsMod = "__attrs__"

// collectModuleExports inspects parsed Python module and populates ctx.ModuleExports and ctx.PackageSymbols.
func collectModuleExports(mod *Module, relPath string, ctx *obf.SymbolContext) {
	ctx.EnsureInitialized()
	modName := RelPathToModName(relPath)

	// Detect dynamic reflection usage across the entire module.
	hasDynamicRef := moduleHasDynamicReflection(mod)
	allTokens := collectAllTokens(mod)
	nonCallRefs := findNonCallIdentifierRefs(allTokens)

	// Collect all module-level bindings (including _private, excluding dunders/reserved).
	bindings := make(map[string]bool)
	collectSuiteBindings(mod.Body, bindings, false)

	for name := range bindings {
		if !shouldRenameIdent(name) {
			continue
		}
		obfName := obf.EnsureModuleExport(ctx, obf.LangPython, modName, name, false)
		tblPkg := ctx.EnsurePackageSymbols(obf.LangPython, modName)
		if _, exists := tblPkg[name]; !exists {
			tblPkg[name] = obfName
		}
	}

	// Collect parameter names for module-level functions that don't have **kwargs, decorators, or dynamic non-call refs.
	for _, st := range mod.Body {
		if st.Kind != StmtCompound || len(st.Clauses) == 0 {
			continue
		}
		cl := st.Clauses[0]
		if cl.Kind == ClauseDef {
			fnName, params, hasKwargs := parseDefHeader(cl.Header)
			if fnName != "" && shouldRenameIdent(fnName) && !hasKwargs && len(cl.Decorators) == 0 && !nonCallRefs[fnName] {
				for _, p := range params {
					if shouldRenameIdent(p) {
						obf.EnsurePackageSymbol(ctx, obf.LangPython, modName, fnName+":param:"+p, false)
					}
				}
			}
		} else if cl.Kind == ClauseClass && !hasDynamicRef {
			clsName, _, isDataclass := parseClassHeader(cl.Header, cl.Decorators)
			if clsName != "" && !isDataclass && !classHasExternalBase(cl.Header, bindings, ctx.ProjectFiles, relPath) {
				attrs := collectClassAttrs(cl.Body)
				for attr := range attrs {
					if shouldRenameIdent(attr) && !commonBuiltinAttrs[attr] {
						obfA := obf.EnsurePackageSymbol(ctx, obf.LangPython, sharedPythonAttrsMod, "attr:"+attr, false)
						tbl := ctx.EnsurePackageSymbols(obf.LangPython, modName)
						tbl["attr:"+attr] = obfA
					}
				}
				for _, cst := range cl.Body {
					if cst.Kind != StmtCompound || len(cst.Clauses) == 0 || cst.Clauses[0].Kind != ClauseDef {
						continue
					}
					mcl := cst.Clauses[0]
					mName, mParams, mKwargs := parseDefHeader(mcl.Header)
					if mName != "" && !mKwargs && len(mcl.Decorators) == 0 {
						for _, mp := range mParams {
							if shouldRenameIdent(mp) {
								if mName == "__init__" {
									obf.EnsurePackageSymbol(ctx, obf.LangPython, modName, clsName+":__init__:param:"+mp, false)
								} else if !commonBuiltinAttrs[mName] {
									obfP := obf.EnsurePackageSymbol(ctx, obf.LangPython, sharedPythonAttrsMod, "method:"+mName+":param:"+mp, false)
									tbl := ctx.EnsurePackageSymbols(obf.LangPython, modName)
									tbl["method:"+mName+":param:"+mp] = obfP
								}
							}
						}
					}
				}
			}
		}
	}
}

// analyzeModule performs full scope, cross-file import, attribute, and kwarg resolution.
func analyzeModule(mod *Module, relPath string, ctx *obf.SymbolContext) *analysisResult {
	ctx.EnsureInitialized()
	modName := RelPathToModName(relPath)

	res := &analysisResult{
		modName:         modName,
		renameMap:       make(map[int]string),
		importStmtPlans: make(map[*Stmt]importRewritePlan),
		moduleBindings:  make(map[string]string),
		classAttrs:      make(map[string]string),
		funcParams:      make(map[string]map[string]string),
		casePatternInts: make(map[int]bool),
		allStringToks:   make(map[int]bool),
	}

	hasDynamicRef := moduleHasDynamicReflection(mod)
	allTokens := collectAllTokens(mod)
	nonCallRefs := findNonCallIdentifierRefs(allTokens)

	// 1. Gather module-level bindings and ensure consistent obfuscated names.
	modBindingsSet := make(map[string]bool)
	collectSuiteBindings(mod.Body, modBindingsSet, false)

	// Load existing ModuleExports / PackageSymbols and ensure all module bindings are mapped.
	if expTbl, ok := ctx.ModuleExports[obf.NamespaceKey(obf.LangPython, modName)]; ok {
		for k, v := range expTbl {
			res.moduleBindings[k] = v
		}
	}
	for name := range modBindingsSet {
		if !shouldRenameIdent(name) {
			continue
		}
		obfName := obf.EnsureModuleExport(ctx, obf.LangPython, modName, name, false)
		tblPkg := ctx.EnsurePackageSymbols(obf.LangPython, modName)
		if _, exists := tblPkg[name]; !exists {
			tblPkg[name] = obfName
		}
		res.moduleBindings[name] = obfName
	}

	// Load/assign class attribute mappings if safe (propagating cross-module user class attrs).
	if !hasDynamicRef {
		if sharedTbl, ok := ctx.PackageSymbols[obf.NamespaceKey(obf.LangPython, sharedPythonAttrsMod)]; ok {
			for k, v := range sharedTbl {
				if strings.HasPrefix(k, "attr:") {
					attr := strings.TrimPrefix(k, "attr:")
					res.classAttrs[attr] = v
				}
			}
		}
		if pkgTbl, ok := ctx.PackageSymbols[obf.NamespaceKey(obf.LangPython, modName)]; ok {
			for k, v := range pkgTbl {
				if strings.HasPrefix(k, "attr:") {
					attr := strings.TrimPrefix(k, "attr:")
					res.classAttrs[attr] = v
				}
			}
		}
		// Collect class attrs from user classes in this module (even nested).
		collectAllUserClassAttrs(mod.Body, modBindingsSet, res.classAttrs, ctx, modName, relPath)
	}

	// Track which local identifiers bind to project modules vs external modules.
	modScope := &pyScope{
		kind:         scopeModule,
		relPath:      relPath,
		modName:      modName,
		bindings:     res.moduleBindings,
		projModRefs:  make(map[string]string),
		extModRefs:   make(map[string]bool),
		impFuncOrig:  make(map[string]importedSymOrigin),
		funcInfo:     make(map[string]*funcDeclInfo),
		ctx:          ctx,
		res:          res,
	}

	// Pre-scan import statements at module level for module references & rewrite plans.
	scanImportsInSuite(mod.Body, relPath, modScope, ctx, res)

	// Pre-scan module-level function declarations for kwarg rewriting.
	for _, st := range mod.Body {
		if st.Kind == StmtCompound && len(st.Clauses) > 0 && st.Clauses[0].Kind == ClauseDef {
			cl := st.Clauses[0]
			fnName, params, hasKwargs := parseDefHeader(cl.Header)
			if fnName == "" {
				continue
			}
			preserve := hasKwargs || len(cl.Decorators) > 0 || nonCallRefs[fnName]
			finfo := &funcDeclInfo{
				name:           fnName,
				params:         params,
				hasKwargs:      hasKwargs,
				hasDecorators:  len(cl.Decorators) > 0,
				preserveParams: preserve,
			}
			modScope.funcInfo[fnName] = finfo
			if !preserve && shouldRenameIdent(fnName) {
				pmap := make(map[string]string)
				for _, p := range params {
					if shouldRenameIdent(p) {
						pmap[p] = obf.EnsurePackageSymbol(ctx, obf.LangPython, modName, fnName+":param:"+p, false)
					}
				}
				res.funcParams[fnName] = pmap
			}
		}
	}

	// Walk module statements resolving all identifiers, attrs, kwargs, and case patterns.
	walkSuite(mod.Body, modScope, relPath, nonCallRefs)

	return res
}

type scopeKind int

const (
	scopeModule scopeKind = iota
	scopeFunction
	scopeClass
	scopeComp
)

type importedSymOrigin struct {
	mod      string
	origFunc string
}

type pyScope struct {
	kind        scopeKind
	parent      *pyScope
	relPath     string
	modName     string
	funcName    string
	bindings    map[string]string
	globals     map[string]bool
	nonlocals   map[string]bool
	projModRefs map[string]string // local ident -> dotted project module
	extModRefs  map[string]bool   // local ident -> external/stdlib module
	impFuncOrig map[string]importedSymOrigin
	funcInfo    map[string]*funcDeclInfo
	ctx         *obf.SymbolContext
	res         *analysisResult
}

func (s *pyScope) moduleScope() *pyScope {
	cur := s
	for cur != nil {
		if cur.kind == scopeModule {
			return cur
		}
		cur = cur.parent
	}
	return s
}

func (s *pyScope) resolve(name string) (string, bool) {
	if !shouldRenameIdent(name) {
		return "", false
	}
	if s.globals != nil && s.globals[name] {
		ms := s.moduleScope()
		if v, ok := ms.bindings[name]; ok {
			return v, true
		}
		return "", false
	}
	if s.nonlocals != nil && s.nonlocals[name] {
		cur := s.parent
		for cur != nil && cur.kind != scopeModule {
			if cur.kind == scopeFunction || cur.kind == scopeComp {
				if v, ok := cur.bindings[name]; ok {
					return v, true
				}
			}
			cur = cur.parent
		}
	}

	cur := s
	first := true
	for cur != nil {
		// Python LEGB: nested defs/expressions skip enclosing class bodies!
		if !first && cur.kind == scopeClass {
			cur = cur.parent
			continue
		}
		first = false
		if v, ok := cur.bindings[name]; ok {
			return v, true
		}
		cur = cur.parent
	}

	// Fallback: check star imports from tracked project modules.
	ms := s.moduleScope()
	for _, starMod := range ms.res.starImportMods {
		if expTbl, ok := ms.ctx.ModuleExports[obf.NamespaceKey(obf.LangPython, starMod)]; ok {
			if v, ok := expTbl[name]; ok {
				return v, true
			}
		}
	}
	return "", false
}

func (s *pyScope) resolveProjMod(name string) (string, bool) {
	cur := s
	first := true
	for cur != nil {
		if !first && cur.kind == scopeClass {
			cur = cur.parent
			continue
		}
		first = false
		if cur.projModRefs != nil {
			if m, ok := cur.projModRefs[name]; ok {
				return m, true
			}
		}
		if cur.bindings != nil {
			if _, shadowed := cur.bindings[name]; shadowed && cur.kind != scopeModule {
				return "", false
			}
		}
		cur = cur.parent
	}
	return "", false
}

func (s *pyScope) resolveExtMod(name string) bool {
	cur := s
	first := true
	for cur != nil {
		if !first && cur.kind == scopeClass {
			cur = cur.parent
			continue
		}
		first = false
		if cur.extModRefs != nil && cur.extModRefs[name] {
			return true
		}
		if cur.bindings != nil {
			if _, shadowed := cur.bindings[name]; shadowed && cur.kind != scopeModule {
				return false
			}
		}
		cur = cur.parent
	}
	return false
}

func walkSuite(stmts []*Stmt, scope *pyScope, relPath string, nonCallRefs map[string]bool) {
	for _, st := range stmts {
		if st.Kind == StmtSimple {
			walkSimpleStmt(st, scope, relPath)
			continue
		}
		walkCompoundStmt(st, scope, relPath, nonCallRefs)
	}
}

func walkSimpleStmt(st *Stmt, scope *pyScope, relPath string) {
	toks := st.Tokens
	if len(toks) == 0 {
		return
	}

	// Import statements handled via importStmtPlans.
	if toks[0].Kind == TokKeyword && (toks[0].Lit == "import" || toks[0].Lit == "from") {
		if _, ok := scope.res.importStmtPlans[st]; !ok {
			// Local import inside function/if block.
			plan := buildImportPlan(toks, relPath, scope, scope.ctx, scope.res)
			scope.res.importStmtPlans[st] = plan
		}
		return
	}

	// `global ...` / `nonlocal ...`: resolve the listed identifiers in target scope!
	if toks[0].Kind == TokKeyword && (toks[0].Lit == "global" || toks[0].Lit == "nonlocal") {
		for i := 1; i < len(toks); i++ {
			if toks[i].Kind == TokIdent {
				if obfName, ok := scope.resolve(toks[i].Lit); ok {
					scope.res.renameMap[toks[i].Start] = obfName
				}
			}
		}
		return
	}

	// Check `__all__ = [...]` at module scope.
	if scope.kind == scopeModule && len(toks) >= 3 && toks[0].Kind == TokIdent && toks[0].Lit == "__all__" && toks[1].Kind == TokOp && toks[1].Lit == "=" {
		for i := 2; i < len(toks); i++ {
			if toks[i].Kind == TokString && toks[i].Str != nil && !toks[i].Str.IsBytes {
				scope.res.allStringToks[toks[i].Start] = true
			}
		}
	}

	// Soft keyword PEP 695 `type Alias[...] = ...`
	if toks[0].Kind == TokIdent && toks[0].Lit == "type" && len(toks) >= 4 && toks[1].Kind == TokIdent {
		hasEq := false
		for i := 2; i < len(toks); i++ {
			if toks[i].Kind == TokOp && toks[i].Lit == "=" {
				hasEq = true
				break
			}
		}
		if hasEq {
			if obfName, ok := scope.resolve(toks[1].Lit); ok {
				scope.res.renameMap[toks[1].Start] = obfName
			}
			walkExprTokens(toks[2:], scope)
			return
		}
	}

	walkExprTokens(toks, scope)
}

func walkCompoundStmt(st *Stmt, scope *pyScope, relPath string, nonCallRefs map[string]bool) {
	for i := range st.Clauses {
		cl := &st.Clauses[i]
		// Decorators are evaluated in the enclosing scope!
		for _, dec := range cl.Decorators {
			walkExprTokens(dec, scope)
		}

		switch cl.Kind {
		case ClauseDef:
			fnName, params, hasKwargs := parseDefHeader(cl.Header)
			if fnName != "" {
				if obfName, ok := scope.resolve(fnName); ok {
					scope.res.renameMap[findHeaderFuncNameTok(cl.Header).Start] = obfName
				}
			}

			// Evaluate annotations, default values, and return annotation in enclosing `scope`,
			// and create function scope for params + body.
			preserve := hasKwargs || len(cl.Decorators) > 0 || nonCallRefs[fnName]
			if scope.kind == scopeClass {
				preserve = hasKwargs || len(cl.Decorators) > 0
			}

			fnScope := buildFunctionScope(cl.Header, cl.Body, fnName, params, preserve, scope)
			walkDefHeaderExprs(cl.Header, scope, fnScope)
			walkSuite(cl.Body, fnScope, relPath, nonCallRefs)

		case ClauseClass:
			clsName, _, _ := parseClassHeader(cl.Header, cl.Decorators)
			if clsName != "" {
				if obfName, ok := scope.resolve(clsName); ok {
					if tok := findHeaderClassNameTok(cl.Header); tok.Kind == TokIdent {
						scope.res.renameMap[tok.Start] = obfName
					}
				}
			}
			// Base classes and metaclass=... evaluated in enclosing scope.
			walkClassHeaderBases(cl.Header, scope)

			clsBindings := make(map[string]bool)
			collectSuiteBindings(cl.Body, clsBindings, false)
			clsMap := make(map[string]string)
			for b := range clsBindings {
				if !shouldRenameIdent(b) {
					continue
				}
				if attrObf, ok := scope.res.classAttrs[b]; ok {
					clsMap[b] = attrObf
				}
			}
			clsScope := &pyScope{
				kind:        scopeClass,
				parent:      scope,
				relPath:     relPath,
				modName:     scope.modName,
				funcName:    clsName,
				bindings:    clsMap,
				projModRefs: make(map[string]string),
				extModRefs:  make(map[string]bool),
				funcInfo:    make(map[string]*funcDeclInfo),
				ctx:         scope.ctx,
				res:         scope.res,
			}
			walkSuite(cl.Body, clsScope, relPath, nonCallRefs)

		case ClauseCase:
			// `case <pattern> [if <guard>]:`
			// Mark integers inside <pattern> so they won't be XOR-encoded.
			patToks, guardToks := splitCasePatternAndGuard(cl.Header)
			for _, pt := range patToks {
				if pt.Kind == TokNumber && pt.IsInt {
					scope.res.casePatternInts[pt.Start] = true
				}
			}
			walkCasePattern(patToks, scope)
			if len(guardToks) > 0 {
				walkExprTokens(guardToks, scope)
			}
			walkSuite(cl.Body, scope, relPath, nonCallRefs)

		default:
			// if, elif, else, for, while, with, try, except, finally, match
			walkExprTokens(cl.Header, scope)
			walkSuite(cl.Body, scope, relPath, nonCallRefs)
		}
	}
}

func buildFunctionScope(header []Token, body []*Stmt, fnName string, params []string, preserveParams bool, parent *pyScope) *pyScope {
	globals := make(map[string]bool)
	nonlocals := make(map[string]bool)
	collectGlobalNonlocal(body, globals, nonlocals)

	locals := make(map[string]bool)
	for _, p := range params {
		locals[p] = true
	}
	collectSuiteBindings(body, locals, true)

	bindings := make(map[string]string)
	paramSet := make(map[string]bool, len(params))
	for _, p := range params {
		paramSet[p] = true
	}

	// Reuse pre-computed module-level function or method parameter mappings if available.
	var preParams map[string]string
	if parent.kind == scopeModule && fnName != "" {
		preParams = parent.res.funcParams[fnName]
	}

	for name := range locals {
		if globals[name] || nonlocals[name] || !shouldRenameIdent(name) {
			continue
		}
		if paramSet[name] && preserveParams {
			// Keep parameter name unchanged so **kwargs / callbacks match.
			continue
		}
		if paramSet[name] && parent.kind == scopeClass {
			if fnName == "__init__" && parent.funcName != "" {
				bindings[name] = obf.EnsurePackageSymbol(parent.ctx, obf.LangPython, parent.modName, parent.funcName+":__init__:param:"+name, false)
				continue
			}
			if fnName != "" && !commonBuiltinAttrs[fnName] {
				obfP := obf.EnsurePackageSymbol(parent.ctx, obf.LangPython, sharedPythonAttrsMod, "method:"+fnName+":param:"+name, false)
				tbl := parent.ctx.EnsurePackageSymbols(obf.LangPython, parent.modName)
				tbl["method:"+fnName+":param:"+name] = obfP
				bindings[name] = obfP
				continue
			}
		}
		if paramSet[name] && preParams != nil {
			if obfP, ok := preParams[name]; ok {
				bindings[name] = obfP
				continue
			}
		}
		ns := "python:" + parent.modName + ":fn:" + fnName
		bindings[name] = obf.NextIdent(parent.ctx, ns, name, false)
	}

	return &pyScope{
		kind:        scopeFunction,
		parent:      parent,
		relPath:     parent.relPath,
		modName:     parent.modName,
		funcName:    fnName,
		bindings:    bindings,
		globals:     globals,
		nonlocals:   nonlocals,
		projModRefs: make(map[string]string),
		extModRefs:  make(map[string]bool),
		funcInfo:    make(map[string]*funcDeclInfo),
		ctx:         parent.ctx,
		res:         parent.res,
	}
}

// walkExprTokens resolves identifiers, f-strings, lambdas, comprehensions, .attr, and call kwargs.
func walkExprTokens(toks []Token, scope *pyScope) {
	if len(toks) == 0 {
		return
	}

	type callFrame struct {
		parenDepth   int
		calleeName   string // direct ident
		calleeMod    string // if `mod.fn`, target project mod
		calleeAttr   string // if `mod.fn`, `fn`
		calleeMethod string // if `obj.method`, `method` (not external mod)
	}
	var callStack []callFrame
	parenDepth := 0

	for i := 0; i < len(toks); i++ {
		t := toks[i]

		// Handle TokFString recursively on expression parts & spec parts.
		if t.Kind == TokFString && t.Str != nil {
			walkFParts(t.Str.FParts, scope)
			continue
		}

		// Handle `lambda ... : ...`
		if t.Kind == TokKeyword && t.Lit == "lambda" {
			endIdx := findLambdaEnd(toks, i)
			walkLambda(toks[i:endIdx], scope)
			i = endIdx - 1
			continue
		}

		if t.Kind == TokDelim {
			switch t.Lit {
			case "(":
				if compEnd := findMatchingBracket(toks, i); compEnd > i {
					if hasTopLevelFor(toks[i+1 : compEnd]) {
						walkComprehension(toks[i+1:compEnd], scope)
						i = compEnd
						continue
					}
				}
				parenDepth++
				if isCallOpenParen(toks, i) {
					cf := callFrame{parenDepth: parenDepth}
					if i >= 1 && toks[i-1].Kind == TokIdent {
						if i >= 2 && toks[i-2].Kind == TokOp && toks[i-2].Lit == "." {
							if pm, ok := resolveAttrBaseProjectMod(toks, i-2, scope); ok {
								cf.calleeMod = pm
								cf.calleeAttr = toks[i-1].Lit
							} else if !isAttrBaseExternalMod(toks, i-2, scope) && !commonBuiltinAttrs[toks[i-1].Lit] {
								cf.calleeMethod = toks[i-1].Lit
							}
						} else {
							cf.calleeName = toks[i-1].Lit
						}
					}
					callStack = append(callStack, cf)
				}
			case "[", "{":
				// Check for comprehension: `[ ... for ... in ... ]` or `{ ... for ... in ... }`
				if compEnd := findMatchingBracket(toks, i); compEnd > i {
					if hasTopLevelFor(toks[i+1 : compEnd]) {
						walkComprehension(toks[i+1:compEnd], scope)
						i = compEnd
						continue
					}
				}
				parenDepth++
			case ")", "]", "}":
				if len(callStack) > 0 && callStack[len(callStack)-1].parenDepth == parenDepth && t.Lit == ")" {
					callStack = callStack[:len(callStack)-1]
				}
				if parenDepth > 0 {
					parenDepth--
				}
			}
			continue
		}

		if t.Kind != TokIdent {
			continue
		}

		// Attribute access: `... . ident`
		if i > 0 && toks[i-1].Kind == TokOp && toks[i-1].Lit == "." {
			// Check if base is a tracked project module chain: e.g. `mod.sym` or `pkg.sub.mod.sym`
			if baseProjMod, isMod := resolveAttrBaseProjectMod(toks, i-1, scope); isMod {
				// Is this `.ident` itself a submodule or subpackage of `baseProjMod`?
				subMod := baseProjMod + "." + t.Lit
				if isPythonPkgOrDirExact(subMod, scope.ctx.ProjectFiles) {
					// Keep submodule/subpackage segment on import/attribute chain intact!
					continue
				}
				if expTbl, ok := scope.ctx.ModuleExports[obf.NamespaceKey(obf.LangPython, baseProjMod)]; ok {
					if obfSym, ok := expTbl[t.Lit]; ok {
						scope.res.renameMap[t.Start] = obfSym
						continue
					}
				}
				if pkgTbl, ok := scope.ctx.PackageSymbols[obf.NamespaceKey(obf.LangPython, baseProjMod)]; ok {
					if obfSym, ok := pkgTbl[t.Lit]; ok {
						scope.res.renameMap[t.Start] = obfSym
						continue
					}
				}
				continue
			}

			// Check if base is an external/stdlib module: e.g. `os.path`, `json.loads`
			if isAttrBaseExternalMod(toks, i-1, scope) {
				continue
			}

			// Check tracked user-defined class attributes in this module or imported project classes.
			if obfAttr, ok := scope.res.classAttrs[t.Lit]; ok && !commonBuiltinAttrs[t.Lit] {
				scope.res.renameMap[t.Start] = obfAttr
			}
			continue
		}

		// Keyword argument name in call: `fn(..., kw=val)`
		if len(callStack) > 0 && parenDepth == callStack[len(callStack)-1].parenDepth {
			if i+1 < len(toks) && toks[i+1].Kind == TokOp && toks[i+1].Lit == "=" {
				prevIsArgStart := i > 0 && toks[i-1].Kind == TokDelim && (toks[i-1].Lit == "(" || toks[i-1].Lit == ",")
				if prevIsArgStart {
					cf := callStack[len(callStack)-1]
					if cf.calleeMod != "" && cf.calleeAttr != "" {
						if pkgTbl, ok := scope.ctx.PackageSymbols[obf.NamespaceKey(obf.LangPython, cf.calleeMod)]; ok {
							if obfParam, ok := pkgTbl[cf.calleeAttr+":param:"+t.Lit]; ok {
								scope.res.renameMap[t.Start] = obfParam
							} else if obfParam, ok := pkgTbl[cf.calleeAttr+":__init__:param:"+t.Lit]; ok {
								scope.res.renameMap[t.Start] = obfParam
							}
						}
					} else if cf.calleeMethod != "" {
						if pkgTbl, ok := scope.ctx.PackageSymbols[obf.NamespaceKey(obf.LangPython, sharedPythonAttrsMod)]; ok {
							if obfParam, ok := pkgTbl["method:"+cf.calleeMethod+":param:"+t.Lit]; ok {
								scope.res.renameMap[t.Start] = obfParam
							}
						} else if pkgTbl, ok := scope.ctx.PackageSymbols[obf.NamespaceKey(obf.LangPython, scope.modName)]; ok {
							if obfParam, ok := pkgTbl["method:"+cf.calleeMethod+":param:"+t.Lit]; ok {
								scope.res.renameMap[t.Start] = obfParam
							}
						}
					} else if cf.calleeName != "" {
						if obfParam, ok := resolveFuncParam(scope, cf.calleeName, t.Lit); ok {
							scope.res.renameMap[t.Start] = obfParam
						}
					}
					continue
				}
			}
		}

		// Check if `(` comprehension inside `(...)`
		// Wait: handled `[` and `{` above; handle `(` generator expression `sum(x for x in xs)`:
		// Already handled if `(` was not a call, or wait: `sum(x for x in xs)` has `sum(` as call!
		// Let's handle generator expressions at top of `(` check too!

		// Normal identifier resolution.
		if obfName, ok := scope.resolve(t.Lit); ok {
			scope.res.renameMap[t.Start] = obfName
		}
	}
}

func walkFParts(parts []FPart, scope *pyScope) {
	for i := range parts {
		if parts[i].IsExpr {
			walkExprTokens(parts[i].ExprTokens, scope)
			if len(parts[i].SpecParts) > 0 {
				walkFParts(parts[i].SpecParts, scope)
			}
		}
	}
}

func walkLambda(toks []Token, parent *pyScope) {
	// toks[0] is `lambda`. Find top-level `:` separating params from body.
	colonIdx := -1
	depth := 0
	for i := 1; i < len(toks); i++ {
		if toks[i].Kind == TokDelim {
			switch toks[i].Lit {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				if depth > 0 {
					depth--
				}
			case ":":
				if depth == 0 {
					colonIdx = i
				}
			}
		}
		if colonIdx >= 0 {
			break
		}
	}
	if colonIdx < 0 {
		walkExprTokens(toks[1:], parent)
		return
	}

	paramToks := toks[1:colonIdx]
	params := parseParamList(paramToks)
	lamScope := &pyScope{
		kind:        scopeFunction,
		parent:      parent,
		modName:     parent.modName,
		funcName:    "<lambda>",
		bindings:    make(map[string]string),
		projModRefs: make(map[string]string),
		extModRefs:  make(map[string]bool),
		funcInfo:    make(map[string]*funcDeclInfo),
		ctx:         parent.ctx,
		res:         parent.res,
	}
	for _, p := range params {
		if shouldRenameIdent(p) {
			lamScope.bindings[p] = obf.NextIdent(parent.ctx, "python:"+parent.modName+":lambda", p, false)
		}
	}

	// Rename parameter definitions and evaluate default expressions in `parent` scope.
	walkLambdaParams(paramToks, parent, lamScope)
	walkExprTokens(toks[colonIdx+1:], lamScope)
}

func walkLambdaParams(paramToks []Token, parent, lamScope *pyScope) {
	depth := 0
	expectParam := true
	for i := 0; i < len(paramToks); i++ {
		t := paramToks[i]
		if t.Kind == TokDelim {
			switch t.Lit {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				if depth > 0 {
					depth--
				}
			case ",":
				if depth == 0 {
					expectParam = true
				}
			}
			continue
		}
		if depth == 0 && t.Kind == TokOp && t.Lit == "=" {
			// Default value tokens up to next ',' at depth 0 belong to parent scope.
			j := i + 1
			d := 0
			for j < len(paramToks) {
				if paramToks[j].Kind == TokDelim {
					switch paramToks[j].Lit {
					case "(", "[", "{":
						d++
					case ")", "]", "}":
						if d > 0 {
							d--
						}
					case ",":
						if d == 0 {
							goto doneDefault
						}
					}
				}
				j++
			}
		doneDefault:
			walkExprTokens(paramToks[i+1:j], parent)
			i = j - 1
			expectParam = false
			continue
		}
		if expectParam && depth == 0 && t.Kind == TokIdent {
			if obfP, ok := lamScope.bindings[t.Lit]; ok {
				parent.res.renameMap[t.Start] = obfP
			}
			expectParam = false
		}
	}
}

func walkComprehension(inner []Token, parent *pyScope) {
	// Split into clauses by top-level `for` / `async for` / `if`.
	type compClause struct {
		isFor      bool
		targetToks []Token
		iterToks   []Token
		condToks   []Token
	}

	firstFor := -1
	depth := 0
	for i := 0; i < len(inner); i++ {
		if inner[i].Kind == TokDelim {
			switch inner[i].Lit {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				if depth > 0 {
					depth--
				}
			}
			continue
		}
		if depth == 0 && inner[i].Kind == TokKeyword && (inner[i].Lit == "for" || inner[i].Lit == "async") {
			firstFor = i
			break
		}
	}
	if firstFor < 0 {
		walkExprTokens(inner, parent)
		return
	}

	eltToks := inner[:firstFor]
	rest := inner[firstFor:]

	// Collect all loop target identifiers into compScope.
	compScope := &pyScope{
		kind:        scopeComp,
		parent:      parent,
		modName:     parent.modName,
		bindings:    make(map[string]string),
		projModRefs: make(map[string]string),
		extModRefs:  make(map[string]bool),
		funcInfo:    make(map[string]*funcDeclInfo),
		ctx:         parent.ctx,
		res:         parent.res,
	}

	// Scan `for <target> in <iter>` segments.
	// Note: first iter expression evaluates in `parent` scope; targets & subsequent iters/ifs/elt evaluate in `compScope`.
	isFirstIter := true
	pos := 0
	for pos < len(rest) {
		if rest[pos].Kind == TokKeyword && rest[pos].Lit == "async" {
			pos++
			continue
		}
		if rest[pos].Kind == TokKeyword && rest[pos].Lit == "for" {
			pos++
			inIdx := findTopLevelKeyword(rest, pos, "in")
			if inIdx < 0 {
				break
			}
			targetToks := rest[pos:inIdx]
			targets := extractTargetIdents(targetToks)
			for _, tg := range targets {
				if shouldRenameIdent(tg) {
					if _, exists := compScope.bindings[tg]; !exists {
						compScope.bindings[tg] = obf.NextIdent(parent.ctx, "python:"+parent.modName+":comp", tg, false)
					}
				}
			}
			walkExprTokens(targetToks, compScope)

			pos = inIdx + 1
			nextClause := findNextCompClause(rest, pos)
			iterToks := rest[pos:nextClause]
			if isFirstIter {
				walkExprTokens(iterToks, parent)
				isFirstIter = false
			} else {
				walkExprTokens(iterToks, compScope)
			}
			pos = nextClause
			continue
		}
		if rest[pos].Kind == TokKeyword && rest[pos].Lit == "if" {
			pos++
			nextClause := findNextCompClause(rest, pos)
			walkExprTokens(rest[pos:nextClause], compScope)
			pos = nextClause
			continue
		}
		pos++
	}

	walkExprTokens(eltToks, compScope)
}

func walkCasePattern(patToks []Token, scope *pyScope) {
	// Inside `case <pattern>`, bare identifiers (not followed by `(` as class name, not after `.` as attr, not `kw=` inside Class(kw=val), not `_`) bind in `scope`.
	for i := 0; i < len(patToks); i++ {
		t := patToks[i]
		if t.Kind != TokIdent {
			continue
		}
		// Attribute pattern like `Color.RED`: `Color` is class/enum lookup, `.RED` is attribute!
		if i > 0 && patToks[i-1].Kind == TokOp && patToks[i-1].Lit == "." {
			if baseMod, ok := resolveAttrBaseProjectMod(patToks, i-1, scope); ok {
				if expTbl, ok := scope.ctx.ModuleExports[obf.NamespaceKey(obf.LangPython, baseMod)]; ok {
					if obfSym, ok := expTbl[t.Lit]; ok {
						scope.res.renameMap[t.Start] = obfSym
					}
				}
			} else if obfAttr, ok := scope.res.classAttrs[t.Lit]; ok && !commonBuiltinAttrs[t.Lit] {
				scope.res.renameMap[t.Start] = obfAttr
			}
			continue
		}
		// Class pattern `Point(x=a, y=b)` -> `x=` and `y=` are attribute names, NOT variable bindings!
		if i+1 < len(patToks) && patToks[i+1].Kind == TokOp && patToks[i+1].Lit == "=" {
			if obfAttr, ok := scope.res.classAttrs[t.Lit]; ok && !commonBuiltinAttrs[t.Lit] {
				scope.res.renameMap[t.Start] = obfAttr
			}
			continue
		}
		if obfName, ok := scope.resolve(t.Lit); ok {
			scope.res.renameMap[t.Start] = obfName
		}
	}
}

func resolveFuncParam(scope *pyScope, fnName, paramName string) (string, bool) {
	if scope.kind == scopeModule || scope.moduleScope().res.funcParams[fnName] != nil {
		if pmap, ok := scope.moduleScope().res.funcParams[fnName]; ok {
			if v, ok := pmap[paramName]; ok {
				return v, true
			}
		}
	}
	if pkgTbl, ok := scope.ctx.PackageSymbols[obf.NamespaceKey(obf.LangPython, scope.modName)]; ok {
		if v, ok := pkgTbl[fnName+":param:"+paramName]; ok {
			return v, true
		}
		if v, ok := pkgTbl[fnName+":__init__:param:"+paramName]; ok {
			return v, true
		}
	}
	// Check functions/classes imported from tracked project modules (`from pkg.mod import fn`).
	cur := scope
	for cur != nil {
		if cur.impFuncOrig != nil {
			if orig, ok := cur.impFuncOrig[fnName]; ok {
				if pkgTbl, ok := scope.ctx.PackageSymbols[obf.NamespaceKey(obf.LangPython, orig.mod)]; ok {
					if v, ok := pkgTbl[orig.origFunc+":param:"+paramName]; ok {
						return v, true
					}
					if v, ok := pkgTbl[orig.origFunc+":__init__:param:"+paramName]; ok {
						return v, true
					}
				}
			}
		}
		if cur.bindings != nil && cur.kind != scopeModule {
			if _, shadowed := cur.bindings[fnName]; shadowed {
				break
			}
		}
		cur = cur.parent
	}
	return "", false
}

func resolveAttrBaseProjectMod(toks []Token, dotIdx int, scope *pyScope) (string, bool) {
	if dotIdx <= 0 {
		return "", false
	}
	// Collect dotted chain backwards: e.g. pkg.sub.mod.sym -> chain ["pkg", "sub", "mod"]
	var chain []string
	idx := dotIdx - 1
	for idx >= 0 && toks[idx].Kind == TokIdent {
		chain = append(chain, toks[idx].Lit)
		if idx >= 2 && toks[idx-1].Kind == TokOp && toks[idx-1].Lit == "." {
			idx -= 2
		} else {
			break
		}
	}
	if len(chain) == 0 {
		return "", false
	}
	for l, r := 0, len(chain)-1; l < r; l, r = l+1, r-1 {
		chain[l], chain[r] = chain[r], chain[l]
	}
	modScope := scope.moduleScope()
	if len(chain) == 1 {
		if pm, ok := scope.resolveProjMod(chain[0]); ok {
			return pm, true
		}
		return resolvePythonPkgOrDir(modScope.relPath, chain[0], scope.ctx.ProjectFiles)
	}
	// Check if full dotted chain matches a project package/module directly (e.g. `import pkg.sub.mod` -> `pkg.sub.mod.Base`)
	// even if `sub` also exists as a `from pkg import sub` alias in scope!
	cand := strings.Join(chain, ".")
	if resolved, ok := resolvePythonPkgOrDir(modScope.relPath, cand, scope.ctx.ProjectFiles); ok {
		return resolved, true
	}
	if pm, ok := scope.resolveProjMod(chain[0]); ok {
		subCand := pm + "." + strings.Join(chain[1:], ".")
		if isPythonPkgOrDirExact(subCand, scope.ctx.ProjectFiles) {
			return subCand, true
		}
	}
	return "", false
}

func isAttrBaseExternalMod(toks []Token, dotIdx int, scope *pyScope) bool {
	if dotIdx <= 0 {
		return false
	}
	idx := dotIdx - 1
	for idx >= 2 && toks[idx].Kind == TokIdent && toks[idx-1].Kind == TokOp && toks[idx-1].Lit == "." {
		idx -= 2
	}
	if idx >= 0 && toks[idx].Kind == TokIdent {
		return scope.resolveExtMod(toks[idx].Lit)
	}
	return false
}

func scanImportsInSuite(stmts []*Stmt, relPath string, scope *pyScope, ctx *obf.SymbolContext, res *analysisResult) {
	for _, st := range stmts {
		if st.Kind == StmtSimple && len(st.Tokens) > 0 {
			if st.Tokens[0].Kind == TokKeyword && (st.Tokens[0].Lit == "import" || st.Tokens[0].Lit == "from") {
				plan := buildImportPlan(st.Tokens, relPath, scope, ctx, res)
				res.importStmtPlans[st] = plan
			}
		} else if st.Kind == StmtCompound {
			for i := range st.Clauses {
				cl := st.Clauses[i]
				if cl.Kind != ClauseDef && cl.Kind != ClauseClass {
					scanImportsInSuite(cl.Body, relPath, scope, ctx, res)
				}
			}
		}
	}
}

func buildImportPlan(toks []Token, relPath string, scope *pyScope, ctx *obf.SymbolContext, res *analysisResult) importRewritePlan {
	if toks[0].Lit == "import" {
		plan := importRewritePlan{isImport: true}
		// Parse comma-separated `pkg.mod [as alias]`
		segs := splitCommaTokens(toks[1:])
		for _, seg := range segs {
			item := parseImportSeg(seg)
			if item.origPath == "" {
				continue
			}
			resolvedMod, isProj := ResolveModulePath(relPath, 0, item.origPath, ctx.ProjectFiles)
			if item.origAlias != "" {
				// Has `as alias`
				item.obfLocal, _ = scope.resolve(item.origAlias)
				if item.obfLocal == "" {
					item.obfLocal = item.origAlias
				}
				if isProj {
					scope.projModRefs[item.origAlias] = resolvedMod
				} else {
					scope.extModRefs[item.origAlias] = true
				}
			} else if !strings.Contains(item.origPath, ".") {
				// Single-segment `import mod` -> can rewrite `import mod as _O_mod`
				item.obfLocal, _ = scope.resolve(item.origPath)
				if item.obfLocal == "" {
					item.obfLocal = item.origPath
				}
				if isProj {
					scope.projModRefs[item.origPath] = resolvedMod
				} else {
					scope.extModRefs[item.origPath] = true
				}
			} else {
				// Dotted `import pkg.mod` without `as`: keep `pkg.mod` intact.
				item.keepOrigName = true
				topPkg := strings.Split(item.origPath, ".")[0]
				if isProj {
					if resolvedTop, ok := resolvePythonPkgOrDir(relPath, topPkg, ctx.ProjectFiles); ok {
						if _, shadowed := scope.bindings[topPkg]; !shadowed {
							scope.projModRefs[topPkg] = resolvedTop
						}
					}
				} else {
					scope.extModRefs[topPkg] = true
				}
			}
			plan.items = append(plan.items, item)
		}
		return plan
	}

	// `from [.^] [mod] import (a [as b], ...)`
	plan := importRewritePlan{isImport: false}
	idx := 1
	for idx < len(toks) && toks[idx].Kind == TokOp && (toks[idx].Lit == "." || toks[idx].Lit == "...") {
		if toks[idx].Lit == "..." {
			plan.level += 3
		} else {
			plan.level++
		}
		idx++
	}
	var modParts []string
	for idx < len(toks) && !(toks[idx].Kind == TokKeyword && toks[idx].Lit == "import") {
		if toks[idx].Kind == TokIdent {
			modParts = append(modParts, toks[idx].Lit)
		}
		idx++
	}
	plan.fromMod = strings.Join(modParts, ".")
	if plan.level == 0 && plan.fromMod == "__future__" {
		plan.isFuture = true
		return plan
	}

	targetMod, isProj := ResolveModulePath(relPath, plan.level, plan.fromMod, ctx.ProjectFiles)
	plan.targetMod = targetMod
	plan.isProject = isProj

	if idx < len(toks) && toks[idx].Kind == TokKeyword && toks[idx].Lit == "import" {
		idx++
	}
	// Strip outer parens if `from m import (a, b)`.
	impToks := toks[idx:]
	if len(impToks) >= 2 && impToks[0].Kind == TokDelim && impToks[0].Lit == "(" && impToks[len(impToks)-1].Kind == TokDelim && impToks[len(impToks)-1].Lit == ")" {
		impToks = impToks[1 : len(impToks)-1]
	}

	if len(impToks) == 1 && impToks[0].Kind == TokOp && impToks[0].Lit == "*" {
		plan.isStar = true
		if isProj && targetMod != "" {
			res.starImportMods = append(res.starImportMods, targetMod)
		}
		return plan
	}

	segs := splitCommaTokens(impToks)
	for _, seg := range segs {
		item := parseImportSeg(seg)
		if item.origPath == "" {
			continue
		}
		localSym := item.origAlias
		if localSym == "" {
			localSym = item.origPath
		}
		item.obfLocal, _ = scope.resolve(localSym)
		if item.obfLocal == "" {
			item.obfLocal = localSym
		}

		// Check if imported item is actually a submodule (e.g. `from pkg import mod` where `pkg/mod.py` exists).
		var candSub string
		if targetMod != "" && targetMod != "__init__" {
			candSub = targetMod + "." + item.origPath
		} else if plan.level > 0 {
			// Relative `from . import mod` at root.
			pkgDir := PackageDirDotted(relPath)
			if pkgDir != "" {
				candSub = pkgDir + "." + item.origPath
			} else {
				candSub = item.origPath
			}
		} else if plan.fromMod != "" {
			candSub = plan.fromMod + "." + item.origPath
		}

		if candSub != "" && isPythonPkgOrDirExact(candSub, ctx.ProjectFiles) {
			item.isSubmodule = true
			scope.projModRefs[localSym] = candSub
		} else if isProj && targetMod != "" {
			if scope.impFuncOrig != nil {
				scope.impFuncOrig[localSym] = importedSymOrigin{mod: targetMod, origFunc: item.origPath}
			}
			if expTbl, ok := ctx.ModuleExports[obf.NamespaceKey(obf.LangPython, targetMod)]; ok {
				if obfExp, ok := expTbl[item.origPath]; ok {
					item.obfExport = obfExp
				}
			}
			if item.obfExport == "" {
				if pkgTbl, ok := ctx.PackageSymbols[obf.NamespaceKey(obf.LangPython, targetMod)]; ok {
					if obfExp, ok := pkgTbl[item.origPath]; ok {
						item.obfExport = obfExp
					}
				}
			}
		}
		plan.items = append(plan.items, item)
	}
	return plan
}

func parseImportSeg(seg []Token) importItemPlan {
	var pathParts []string
	asIdx := -1
	for i, t := range seg {
		if t.Kind == TokKeyword && t.Lit == "as" {
			asIdx = i
			break
		}
		if t.Kind == TokIdent {
			pathParts = append(pathParts, t.Lit)
		}
	}
	item := importItemPlan{
		origPath: strings.Join(pathParts, "."),
	}
	if asIdx >= 0 && asIdx+1 < len(seg) && seg[asIdx+1].Kind == TokIdent {
		item.origAlias = seg[asIdx+1].Lit
	}
	return item
}

func splitCommaTokens(toks []Token) [][]Token {
	var res [][]Token
	start := 0
	for i, t := range toks {
		if t.Kind == TokDelim && t.Lit == "," {
			if i > start {
				res = append(res, toks[start:i])
			}
			start = i + 1
		}
	}
	if start < len(toks) {
		res = append(res, toks[start:])
	}
	return res
}

func shouldRenameIdent(name string) bool {
	if name == "" || name == "_" {
		return false
	}
	if obf.IsReservedWord(obf.LangPython, name) {
		return false
	}
	if isDunder(name) {
		return false
	}
	return true
}

func isDunder(name string) bool {
	return len(name) >= 4 && strings.HasPrefix(name, "__") && strings.HasSuffix(name, "__")
}

func collectAllTokens(mod *Module) []Token {
	var out []Token
	var walk func([]*Stmt)
	walk = func(stmts []*Stmt) {
		for _, st := range stmts {
			if st.Kind == StmtSimple {
				out = append(out, st.Tokens...)
			} else {
				for _, cl := range st.Clauses {
					for _, dec := range cl.Decorators {
						out = append(out, dec...)
					}
					out = append(out, cl.Header...)
					walk(cl.Body)
				}
			}
		}
	}
	walk(mod.Body)
	return out
}

func moduleHasDynamicReflection(mod *Module) bool {
	toks := collectAllTokens(mod)
	for _, t := range toks {
		if t.Kind == TokIdent {
			switch t.Lit {
			case "getattr", "setattr", "hasattr", "delattr", "__dict__", "vars":
				return true
			}
		}
	}
	return false
}

func findNonCallIdentifierRefs(toks []Token) map[string]bool {
	out := make(map[string]bool)
	var scan func([]Token)
	scan = func(ts []Token) {
		for i, t := range ts {
			if t.Kind == TokFString && t.Str != nil {
				for _, fp := range t.Str.FParts {
					if fp.IsExpr {
						scan(fp.ExprTokens)
					}
				}
				continue
			}
			if t.Kind != TokIdent {
				continue
			}
			if i > 0 && ts[i-1].Kind == TokOp && ts[i-1].Lit == "." {
				continue
			}
			if i > 0 && ts[i-1].Kind == TokKeyword && (ts[i-1].Lit == "def" || ts[i-1].Lit == "class" || ts[i-1].Lit == "import") {
				continue
			}
			// If not immediately followed by '(', it might be passed as a value/callback.
			if !(i+1 < len(ts) && ts[i+1].Kind == TokDelim && ts[i+1].Lit == "(") {
				out[t.Lit] = true
			}
		}
	}
	scan(toks)
	return out
}

func collectSuiteBindings(stmts []*Stmt, out map[string]bool, includeNested bool) {
	for _, st := range stmts {
		if st.Kind == StmtSimple {
			collectSimpleBindings(st.Tokens, out)
			continue
		}
		for _, cl := range st.Clauses {
			switch cl.Kind {
			case ClauseDef:
				fnName, _, _ := parseDefHeader(cl.Header)
				if fnName != "" {
					out[fnName] = true
				}
			case ClauseClass:
				clsName, _, _ := parseClassHeader(cl.Header, cl.Decorators)
				if clsName != "" {
					out[clsName] = true
				}
			case ClauseFor:
				// `for <targets> in <iter>:`
				start := 1
				if cl.IsAsync {
					start = 2
				}
				inIdx := findTopLevelKeyword(cl.Header, start, "in")
				if inIdx > start {
					for _, id := range extractTargetIdents(cl.Header[start:inIdx]) {
						out[id] = true
					}
				}
				collectWalrusInTokens(cl.Header, out)
				collectSuiteBindings(cl.Body, out, includeNested)
			case ClauseWith:
				collectWithTargets(cl.Header, out)
				collectWalrusInTokens(cl.Header, out)
				collectSuiteBindings(cl.Body, out, includeNested)
			case ClauseExcept:
				collectExceptTarget(cl.Header, out)
				collectSuiteBindings(cl.Body, out, includeNested)
			case ClauseCase:
				patToks, guardToks := splitCasePatternAndGuard(cl.Header)
				collectCasePatternBindings(patToks, out)
				collectWalrusInTokens(guardToks, out)
				collectSuiteBindings(cl.Body, out, includeNested)
			default:
				collectWalrusInTokens(cl.Header, out)
				collectSuiteBindings(cl.Body, out, includeNested)
			}
		}
	}
	_ = includeNested
}

func collectSimpleBindings(toks []Token, out map[string]bool) {
	if len(toks) == 0 {
		return
	}
	// Walrus `:=` anywhere in expression.
	collectWalrusInTokens(toks, out)

	if toks[0].Kind == TokKeyword {
		switch toks[0].Lit {
		case "import":
			segs := splitCommaTokens(toks[1:])
			for _, seg := range segs {
				item := parseImportSeg(seg)
				if item.origAlias != "" {
					out[item.origAlias] = true
				} else if item.origPath != "" && !strings.Contains(item.origPath, ".") {
					out[item.origPath] = true
				}
			}
			return
		case "from":
			idx := 1
			for idx < len(toks) && !(toks[idx].Kind == TokKeyword && toks[idx].Lit == "import") {
				idx++
			}
			if idx >= len(toks) {
				return
			}
			impToks := toks[idx+1:]
			if len(impToks) >= 2 && impToks[0].Kind == TokDelim && impToks[0].Lit == "(" {
				impToks = impToks[1 : len(impToks)-1]
			}
			segs := splitCommaTokens(impToks)
			for _, seg := range segs {
				item := parseImportSeg(seg)
				if item.origAlias != "" {
					out[item.origAlias] = true
				} else if item.origPath != "" && item.origPath != "*" {
					out[item.origPath] = true
				}
			}
			return
		case "return", "raise", "assert", "del", "global", "nonlocal", "pass", "break", "continue":
			return
		}
	}

	// PEP 695 `type Alias = ...`
	if toks[0].Kind == TokIdent && toks[0].Lit == "type" && len(toks) >= 4 && toks[1].Kind == TokIdent {
		for i := 2; i < len(toks); i++ {
			if toks[i].Kind == TokOp && toks[i].Lit == "=" {
				out[toks[1].Lit] = true
				return
			}
		}
	}

	// Annotated assignment: `x: T [= val]`
	depth := 0
	for i := 0; i < len(toks); i++ {
		if toks[i].Kind == TokDelim {
			switch toks[i].Lit {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				if depth > 0 {
					depth--
				}
			case ":":
				if depth == 0 && i == 1 && toks[0].Kind == TokIdent {
					out[toks[0].Lit] = true
					return
				}
			}
		}
		// Chained or simple assignment `a = b = expr` or `a += expr`
		if depth == 0 && toks[i].Kind == TokOp && isAssignOp(toks[i].Lit) {
			start := 0
			for j := 0; j < len(toks); j++ {
				d2 := 0
				_ = d2
			}
			// Collect LHS of every top-level '='
			d := 0
			for j := 0; j < len(toks); j++ {
				if toks[j].Kind == TokDelim {
					switch toks[j].Lit {
					case "(", "[", "{":
						d++
					case ")", "]", "}":
						if d > 0 {
							d--
						}
					}
				} else if d == 0 && toks[j].Kind == TokOp && isAssignOp(toks[j].Lit) {
					for _, id := range extractTargetIdents(toks[start:j]) {
						out[id] = true
					}
					start = j + 1
				}
			}
			return
		}
	}
}

func isAssignOp(op string) bool {
	switch op {
	case "=", "+=", "-=", "*=", "/=", "//=", "%=", "**=", "&=", "|=", "^=", ">>=", "<<=", "@=":
		return true
	default:
		return false
	}
}

func collectWalrusInTokens(toks []Token, out map[string]bool) {
	for i := 1; i < len(toks); i++ {
		if toks[i].Kind == TokOp && toks[i].Lit == ":=" && toks[i-1].Kind == TokIdent {
			out[toks[i-1].Lit] = true
		}
		if toks[i].Kind == TokFString && toks[i].Str != nil {
			for _, fp := range toks[i].Str.FParts {
				if fp.IsExpr {
					collectWalrusInTokens(fp.ExprTokens, out)
				}
			}
		}
	}
}

func extractTargetIdents(toks []Token) []string {
	var out []string
	var bracketStack []bool // true if subscript '[...]', false if unpacking '[...]' or '(...)'
	subscriptDepth := 0
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if t.Kind == TokDelim {
			switch t.Lit {
			case "[":
				isSubscript := i > 0 && ((toks[i-1].Kind == TokIdent) || (toks[i-1].Kind == TokDelim && (toks[i-1].Lit == ")" || toks[i-1].Lit == "]")))
				bracketStack = append(bracketStack, isSubscript)
				if isSubscript {
					subscriptDepth++
				}
			case "(", "{":
				bracketStack = append(bracketStack, false)
			case ")", "]", "}":
				if len(bracketStack) > 0 {
					wasSub := bracketStack[len(bracketStack)-1]
					bracketStack = bracketStack[:len(bracketStack)-1]
					if wasSub && subscriptDepth > 0 {
						subscriptDepth--
					}
				}
			}
			continue
		}
		if subscriptDepth > 0 {
			continue
		}
		if t.Kind == TokIdent {
			if i > 0 && toks[i-1].Kind == TokOp && toks[i-1].Lit == "." {
				continue
			}
			if i+1 < len(toks) && ((toks[i+1].Kind == TokDelim && (toks[i+1].Lit == "[" || toks[i+1].Lit == "(")) || (toks[i+1].Kind == TokOp && toks[i+1].Lit == ".")) {
				continue
			}
			out = append(out, t.Lit)
		}
	}
	return out
}

func collectWithTargets(header []Token, out map[string]bool) {
	depth := 0
	for i := 0; i < len(header); i++ {
		if header[i].Kind == TokDelim {
			switch header[i].Lit {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				if depth > 0 {
					depth--
				}
			}
			continue
		}
		if header[i].Kind == TokKeyword && header[i].Lit == "as" && i+1 < len(header) {
			j := i + 1
			d := 0
			for j < len(header) {
				if header[j].Kind == TokDelim {
					switch header[j].Lit {
					case "(", "[", "{":
						d++
					case ")", "]", "}":
						if d > 0 {
							d--
						} else if depth > 0 {
							goto doneTarget
						}
					case ",", ":":
						if d == 0 {
							goto doneTarget
						}
					}
				}
				j++
			}
		doneTarget:
			for _, id := range extractTargetIdents(header[i+1 : j]) {
				out[id] = true
			}
		}
	}
}

func collectExceptTarget(header []Token, out map[string]bool) {
	for i := 0; i+1 < len(header); i++ {
		if header[i].Kind == TokKeyword && header[i].Lit == "as" && header[i+1].Kind == TokIdent {
			out[header[i+1].Lit] = true
		}
	}
}

func collectCasePatternBindings(patToks []Token, out map[string]bool) {
	for i := 0; i < len(patToks); i++ {
		t := patToks[i]
		if t.Kind != TokIdent {
			continue
		}
		if i > 0 && patToks[i-1].Kind == TokOp && patToks[i-1].Lit == "." {
			continue
		}
		if i+1 < len(patToks) && patToks[i+1].Kind == TokOp && patToks[i+1].Lit == "=" {
			continue
		}
		if i+1 < len(patToks) && patToks[i+1].Kind == TokDelim && patToks[i+1].Lit == "(" {
			continue
		}
		if t.Lit != "_" {
			out[t.Lit] = true
		}
	}
}

func collectGlobalNonlocal(stmts []*Stmt, globals, nonlocals map[string]bool) {
	for _, st := range stmts {
		if st.Kind == StmtSimple && len(st.Tokens) > 1 && st.Tokens[0].Kind == TokKeyword {
			if st.Tokens[0].Lit == "global" {
				for _, t := range st.Tokens[1:] {
					if t.Kind == TokIdent {
						globals[t.Lit] = true
					}
				}
			} else if st.Tokens[0].Lit == "nonlocal" {
				for _, t := range st.Tokens[1:] {
					if t.Kind == TokIdent {
						nonlocals[t.Lit] = true
					}
				}
			}
		} else if st.Kind == StmtCompound {
			for _, cl := range st.Clauses {
				if cl.Kind != ClauseDef && cl.Kind != ClauseClass {
					collectGlobalNonlocal(cl.Body, globals, nonlocals)
				}
			}
		}
	}
}

func collectAllUserClassAttrs(stmts []*Stmt, modBindings map[string]bool, classAttrs map[string]string, ctx *obf.SymbolContext, modName, relPath string) {
	for _, st := range stmts {
		if st.Kind != StmtCompound {
			continue
		}
		for _, cl := range st.Clauses {
			if cl.Kind == ClauseClass {
				clsName, _, isDataclass := parseClassHeader(cl.Header, cl.Decorators)
				if clsName != "" && !isDataclass && !classHasExternalBase(cl.Header, modBindings, ctx.ProjectFiles, relPath) {
					attrs := collectClassAttrs(cl.Body)
					for attr := range attrs {
						if shouldRenameIdent(attr) && !commonBuiltinAttrs[attr] {
							if _, exists := classAttrs[attr]; !exists {
								obfA := obf.EnsurePackageSymbol(ctx, obf.LangPython, sharedPythonAttrsMod, "attr:"+attr, false)
								tbl := ctx.EnsurePackageSymbols(obf.LangPython, modName)
								tbl["attr:"+attr] = obfA
								classAttrs[attr] = obfA
							}
						}
					}
				}
			}
			collectAllUserClassAttrs(cl.Body, modBindings, classAttrs, ctx, modName, relPath)
		}
	}
}

func collectClassAttrs(body []*Stmt) map[string]bool {
	attrs := make(map[string]bool)
	for _, st := range body {
		if st.Kind == StmtSimple {
			collectSimpleBindings(st.Tokens, attrs)
			continue
		}
		for _, cl := range st.Clauses {
			if cl.Kind == ClauseDef {
				fnName, params, _ := parseDefHeader(cl.Header)
				if fnName != "" {
					attrs[fnName] = true
				}
				// Scan `self.attr = ...` or `cls.attr = ...` inside method body.
				if len(params) > 0 && (params[0] == "self" || params[0] == "cls") {
					scanSelfAttrs(cl.Body, params[0], attrs)
				}
			}
		}
	}
	return attrs
}

func scanSelfAttrs(stmts []*Stmt, selfName string, attrs map[string]bool) {
	for _, st := range stmts {
		if st.Kind == StmtSimple {
			toks := st.Tokens
			for i := 0; i+2 < len(toks); i++ {
				if toks[i].Kind == TokIdent && toks[i].Lit == selfName && toks[i+1].Kind == TokOp && toks[i+1].Lit == "." && toks[i+2].Kind == TokIdent {
					if i+3 < len(toks) && toks[i+3].Kind == TokOp && isAssignOp(toks[i+3].Lit) {
						attrs[toks[i+2].Lit] = true
					}
				}
			}
		} else {
			for _, cl := range st.Clauses {
				scanSelfAttrs(cl.Body, selfName, attrs)
			}
		}
	}
}

func parseDefHeader(header []Token) (fnName string, params []string, hasKwargs bool) {
	idx := 0
	if idx < len(header) && header[idx].Kind == TokKeyword && header[idx].Lit == "async" {
		idx++
	}
	if idx < len(header) && header[idx].Kind == TokKeyword && header[idx].Lit == "def" {
		idx++
	}
	if idx < len(header) && header[idx].Kind == TokIdent {
		fnName = header[idx].Lit
		idx++
	}
	// Skip PEP 695 type params `[...]` if present.
	if idx < len(header) && header[idx].Kind == TokDelim && header[idx].Lit == "[" {
		end := findMatchingBracket(header, idx)
		if end > idx {
			idx = end + 1
		}
	}
	if idx < len(header) && header[idx].Kind == TokDelim && header[idx].Lit == "(" {
		end := findMatchingBracket(header, idx)
		if end > idx {
			params, hasKwargs = parseDefParamList(header[idx+1 : end])
		}
	}
	return fnName, params, hasKwargs
}

func parseDefParamList(toks []Token) (params []string, hasKwargs bool) {
	depth := 0
	expectParam := true
	sawDoubleStar := false
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if t.Kind == TokDelim {
			switch t.Lit {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				if depth > 0 {
					depth--
				}
			case ",":
				if depth == 0 {
					expectParam = true
					sawDoubleStar = false
				}
			case ":":
				if depth == 0 {
					expectParam = false
				}
			}
			continue
		}
		if depth == 0 && t.Kind == TokOp {
			if t.Lit == "**" {
				sawDoubleStar = true
				hasKwargs = true
			} else if t.Lit == "=" {
				expectParam = false
			}
			continue
		}
		if expectParam && depth == 0 && t.Kind == TokIdent {
			params = append(params, t.Lit)
			expectParam = false
			_ = sawDoubleStar
		}
	}
	return params, hasKwargs
}

func parseParamList(toks []Token) []string {
	params, _ := parseDefParamList(toks)
	return params
}

func findHeaderFuncNameTok(header []Token) Token {
	idx := 0
	if idx < len(header) && header[idx].Kind == TokKeyword && header[idx].Lit == "async" {
		idx++
	}
	if idx < len(header) && header[idx].Kind == TokKeyword && header[idx].Lit == "def" {
		idx++
	}
	if idx < len(header) && header[idx].Kind == TokIdent {
		return header[idx]
	}
	return Token{}
}

func findHeaderClassNameTok(header []Token) Token {
	if len(header) >= 2 && header[0].Kind == TokKeyword && header[0].Lit == "class" && header[1].Kind == TokIdent {
		return header[1]
	}
	return Token{}
}

func parseClassHeader(header []Token, decos [][]Token) (clsName string, bases []string, isDataclass bool) {
	for _, dec := range decos {
		for _, t := range dec {
			if t.Kind == TokIdent && (t.Lit == "dataclass" || t.Lit == "dataclasses") {
				isDataclass = true
			}
		}
	}
	if len(header) >= 2 && header[0].Kind == TokKeyword && header[0].Lit == "class" && header[1].Kind == TokIdent {
		clsName = header[1].Lit
	}
	idx := 2
	if idx < len(header) && header[idx].Kind == TokDelim && header[idx].Lit == "[" {
		if end := findMatchingBracket(header, idx); end > idx {
			idx = end + 1
		}
	}
	if idx < len(header) && header[idx].Kind == TokDelim && header[idx].Lit == "(" {
		if end := findMatchingBracket(header, idx); end > idx {
			for _, t := range header[idx+1 : end] {
				if t.Kind == TokIdent {
					bases = append(bases, t.Lit)
				}
			}
		}
	}
	return clsName, bases, isDataclass
}

func classHasExternalBase(header []Token, modBindings map[string]bool, projectFiles map[string]obf.Language, relPath string) bool {
	idx := 2
	if idx < len(header) && header[idx].Kind == TokDelim && header[idx].Lit == "[" {
		if end := findMatchingBracket(header, idx); end > idx {
			idx = end + 1
		}
	}
	if idx >= len(header) || header[idx].Kind != TokDelim || header[idx].Lit != "(" {
		return false
	}
	end := findMatchingBracket(header, idx)
	if end <= idx {
		return false
	}
	for _, seg := range splitCommaTokens(header[idx+1 : end]) {
		if len(seg) == 0 {
			continue
		}
		// Skip keyword arguments like `metaclass=...`
		if len(seg) >= 2 && seg[0].Kind == TokIdent && seg[1].Kind == TokOp && seg[1].Lit == "=" {
			continue
		}
		if len(seg) == 1 && seg[0].Kind == TokIdent {
			b := seg[0].Lit
			if !modBindings[b] && b != "object" {
				return true
			}
			continue
		}
		// Dotted base like `pkg.sub.mod.Base`: check if prefix resolves to a project module!
		if len(seg) >= 3 && seg[len(seg)-1].Kind == TokIdent && seg[len(seg)-2].Kind == TokOp && seg[len(seg)-2].Lit == "." {
			var parts []string
			okChain := true
			for k := 0; k < len(seg)-2; k++ {
				if k%2 == 0 {
					if seg[k].Kind != TokIdent {
						okChain = false
						break
					}
					parts = append(parts, seg[k].Lit)
				} else if seg[k].Kind != TokOp || seg[k].Lit != "." {
					okChain = false
					break
				}
			}
			if okChain && len(parts) > 0 {
				if modBindings[parts[0]] {
					continue
				}
				if _, ok := resolvePythonPkgOrDir(relPath, strings.Join(parts, "."), projectFiles); ok {
					continue
				}
			}
		}
		return true
	}
	return false
}

func walkDefHeaderExprs(header []Token, outerScope, fnScope *pyScope) {
	idx := 0
	if idx < len(header) && header[idx].Kind == TokKeyword && header[idx].Lit == "async" {
		idx++
	}
	if idx < len(header) && header[idx].Kind == TokKeyword && header[idx].Lit == "def" {
		idx++
	}
	if idx < len(header) && header[idx].Kind == TokIdent {
		idx++
	}
	// PEP 695 type params
	if idx < len(header) && header[idx].Kind == TokDelim && header[idx].Lit == "[" {
		if end := findMatchingBracket(header, idx); end > idx {
			idx = end + 1
		}
	}
	if idx < len(header) && header[idx].Kind == TokDelim && header[idx].Lit == "(" {
		end := findMatchingBracket(header, idx)
		if end > idx {
			paramToks := header[idx+1 : end]
			depth := 0
			expectParam := true
			for i := 0; i < len(paramToks); i++ {
				t := paramToks[i]
				if t.Kind == TokDelim {
					switch t.Lit {
					case "(", "[", "{":
						depth++
					case ")", "]", "}":
						if depth > 0 {
							depth--
						}
					case ",":
						if depth == 0 {
							expectParam = true
						}
					case ":":
						if depth == 0 {
							// Type annotation up to '=' or ',' at depth 0
							j := i + 1
							d := 0
							for j < len(paramToks) {
								if paramToks[j].Kind == TokDelim {
									switch paramToks[j].Lit {
									case "(", "[", "{":
										d++
									case ")", "]", "}":
										if d > 0 {
											d--
										}
									case ",":
										if d == 0 {
											goto doneAnn
										}
									}
								} else if d == 0 && paramToks[j].Kind == TokOp && paramToks[j].Lit == "=" {
									goto doneAnn
								}
								j++
							}
						doneAnn:
							walkExprTokens(paramToks[i+1:j], outerScope)
							i = j - 1
							expectParam = false
						}
					}
					continue
				}
				if depth == 0 && t.Kind == TokOp && t.Lit == "=" {
					j := i + 1
					d := 0
					for j < len(paramToks) {
						if paramToks[j].Kind == TokDelim {
							switch paramToks[j].Lit {
							case "(", "[", "{":
								d++
							case ")", "]", "}":
								if d > 0 {
									d--
								}
							case ",":
								if d == 0 {
									goto doneDef
								}
							}
						}
						j++
					}
				doneDef:
					walkExprTokens(paramToks[i+1:j], outerScope)
					i = j - 1
					expectParam = false
					continue
				}
				if expectParam && depth == 0 && t.Kind == TokIdent {
					if obfP, ok := fnScope.bindings[t.Lit]; ok {
						outerScope.res.renameMap[t.Start] = obfP
					}
					expectParam = false
				}
			}
			// Walk return annotation `-> Ret:` in outerScope
			if end+1 < len(header) {
				walkExprTokens(header[end+1:], outerScope)
			}
		}
	}
}

func walkClassHeaderBases(header []Token, outerScope *pyScope) {
	idx := 2
	if idx < len(header) && header[idx].Kind == TokDelim && header[idx].Lit == "[" {
		if end := findMatchingBracket(header, idx); end > idx {
			idx = end + 1
		}
	}
	if idx < len(header) && header[idx].Kind == TokDelim && header[idx].Lit == "(" {
		end := findMatchingBracket(header, idx)
		if end > idx {
			// Skip `kw=val` like `metaclass=Meta` key name, evaluate base expressions with walkExprTokens!
			inner := header[idx+1 : end]
			for _, seg := range splitCommaTokens(inner) {
				if len(seg) >= 2 && seg[0].Kind == TokIdent && seg[1].Kind == TokOp && seg[1].Lit == "=" {
					walkExprTokens(seg[2:], outerScope)
				} else {
					walkExprTokens(seg, outerScope)
				}
			}
		}
	}
}

func splitCasePatternAndGuard(header []Token) (pat []Token, guard []Token) {
	// header[0] is `case`, last token is `:`.
	start := 1
	end := len(header)
	if end > 0 && header[end-1].Kind == TokDelim && header[end-1].Lit == ":" {
		end--
	}
	if start >= end {
		return nil, nil
	}
	depth := 0
	for i := start; i < end; i++ {
		if header[i].Kind == TokDelim {
			switch header[i].Lit {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				if depth > 0 {
					depth--
				}
			}
		}
		if depth == 0 && header[i].Kind == TokKeyword && header[i].Lit == "if" {
			return header[start:i], header[i+1 : end]
		}
	}
	return header[start:end], nil
}

func findMatchingBracket(toks []Token, openIdx int) int {
	depth := 0
	for i := openIdx; i < len(toks); i++ {
		if toks[i].Kind == TokDelim {
			switch toks[i].Lit {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				depth--
				if depth == 0 {
					return i
				}
			}
		}
	}
	return -1
}

func hasTopLevelFor(toks []Token) bool {
	depth := 0
	for _, t := range toks {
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
		if depth == 0 && t.Kind == TokKeyword && t.Lit == "for" {
			return true
		}
	}
	return false
}

func findTopLevelKeyword(toks []Token, start int, kw string) int {
	depth := 0
	for i := start; i < len(toks); i++ {
		if toks[i].Kind == TokDelim {
			switch toks[i].Lit {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				if depth > 0 {
					depth--
				}
			}
		}
		if depth == 0 && toks[i].Kind == TokKeyword && toks[i].Lit == kw {
			return i
		}
	}
	return -1
}

func findNextCompClause(toks []Token, start int) int {
	depth := 0
	for i := start; i < len(toks); i++ {
		if toks[i].Kind == TokDelim {
			switch toks[i].Lit {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				if depth > 0 {
					depth--
				}
			}
		}
		if depth == 0 && toks[i].Kind == TokKeyword && (toks[i].Lit == "for" || toks[i].Lit == "if" || toks[i].Lit == "async") {
			return i
		}
	}
	return len(toks)
}

func findLambdaEnd(toks []Token, start int) int {
	depth := 0
	seenColon := false
	for i := start + 1; i < len(toks); i++ {
		if toks[i].Kind == TokDelim {
			switch toks[i].Lit {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				if depth == 0 {
					return i
				}
				depth--
			case ":":
				if depth == 0 && !seenColon {
					seenColon = true
				} else if depth == 0 && seenColon {
					return i
				}
			case ",", ";":
				if depth == 0 && seenColon {
					return i
				}
			}
		}
	}
	return len(toks)
}

func isCallOpenParen(toks []Token, openIdx int) bool {
	if openIdx == 0 {
		return false
	}
	prev := toks[openIdx-1]
	if prev.Kind == TokIdent {
		return true
	}
	if prev.Kind == TokDelim && (prev.Lit == ")" || prev.Lit == "]") {
		return true
	}
	return false
}

// commonBuiltinAttrs prevents renaming Python stdlib/builtin attributes & methods.
var commonBuiltinAttrs = map[string]bool{
	"append": true, "extend": true, "insert": true, "pop": true, "remove": true,
	"clear": true, "copy": true, "count": true, "index": true, "sort": true,
	"reverse": true, "get": true, "items": true, "keys": true, "values": true,
	"setdefault": true, "popitem": true, "update": true, "fromkeys": true,
	"add": true, "discard": true, "union": true, "intersection": true,
	"difference": true, "symmetric_difference": true, "issubset": true, "issuperset": true,
	"split": true, "rsplit": true, "splitlines": true, "join": true,
	"strip": true, "lstrip": true, "rstrip": true, "replace": true,
	"find": true, "rfind": true, "startswith": true, "endswith": true,
	"lower": true, "upper": true, "title": true, "capitalize": true,
	"isdigit": true, "isalpha": true, "isalnum": true, "isspace": true,
	"encode": true, "decode": true, "format": true, "format_map": true,
	"read": true, "readline": true, "readlines": true, "write": true, "writelines": true,
	"close": true, "flush": true, "seek": true, "tell": true,
	"name": true, "value": true, "args": true, "kwargs": true,
	"path": true, "exists": true, "isfile": true, "isdir": true,
	"stem": true, "suffix": true, "parent": true, "parts": true,
	"read_text": true, "write_text": true, "mkdir": true, "resolve": true,
	"group": true, "groups": true, "span": true, "start": true, "end": true,
	"match": true, "search": true, "findall": true, "sub": true,
	"dumps": true, "loads": true, "dump": true, "load": true,
	"argv": true, "exit": true, "stdin": true, "stdout": true, "stderr": true,
	"environ": true, "real": true, "imag": true, "bit_length": true,
	"to_bytes": true, "from_bytes": true, "returncode": true,
	"real_path": true, "realpath": true, "abspath": true, "dirname": true, "basename": true,
	"strftime": true, "total_seconds": true, "now": true, "today": true,
	"next": true, "send": true, "throw": true,
}
