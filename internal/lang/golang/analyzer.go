package golang

import (
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"path"
	"slices"
	"strings"

	"fuckstyle/internal/obf"
)

type parsedGoFile struct {
	relPath    string
	importPath string
	src        []byte
	fset       *token.FileSet
	astFile    *ast.File
}

type analyzedPkg struct {
	importPath string
	pkgName    string
	typesPkg   *types.Package
	info       *types.Info
	files      map[string]*parsedGoFile // relPath -> parsedGoFile
}

type projectAnalysis struct {
	fset       *token.FileSet
	goModule   string
	pkgs       map[string]*analyzedPkg // importPath -> analyzedPkg
	extIfaces  []*types.Interface
	projectSet map[string]bool // importPath -> true
}

// computePackageImportPath resolves the canonical Go import path for a .go file at relPath.
func computePackageImportPath(relPath, pkgName, goModule string) string {
	norm := obf.NormalizeRelPath(relPath)
	dir := path.Dir(norm)
	if dir == "." || dir == "" {
		if goModule != "" {
			return goModule
		}
		if pkgName != "" {
			return "local/" + pkgName
		}
		return "local/main"
	}
	if goModule != "" {
		return goModule + "/" + dir
	}
	return "local/" + dir
}

// analyzeProject parses and type-checks all .go files available in ctx.ProjectRawSources (plus current src/relPath).
func analyzeProject(src []byte, relPath string, ctx *obf.SymbolContext) (*projectAnalysis, error) {
	fset := token.NewFileSet()
	normRel := obf.NormalizeRelPath(relPath)
	goModule := ""
	if ctx != nil && ctx.Metadata != nil {
		goModule = strings.TrimSpace(ctx.Metadata["go_module"])
	}

	rawMap := make(map[string][]byte)
	if ctx != nil {
		for rp, b := range ctx.ProjectRawSources {
			nr := obf.NormalizeRelPath(rp)
			if strings.HasSuffix(strings.ToLower(nr), ".go") {
				rawMap[nr] = b
			}
		}
	}
	if normRel != "" && len(src) > 0 {
		rawMap[normRel] = src
	}

	// Sort paths deterministically
	relPaths := make([]string, 0, len(rawMap))
	for rp := range rawMap {
		relPaths = append(relPaths, rp)
	}
	slices.Sort(relPaths)

	// Group parsed files by importPath (directory)
	pkgFiles := make(map[string][]*parsedGoFile)
	pkgOrder := make([]string, 0)
	seenPkg := make(map[string]bool)

	for _, rp := range relPaths {
		raw := rawMap[rp]
		af, err := parser.ParseFile(fset, rp, raw, parser.ParseComments)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", rp, err)
		}
		impPath := computePackageImportPath(rp, af.Name.Name, goModule)
		pf := &parsedGoFile{
			relPath:    rp,
			importPath: impPath,
			src:        raw,
			fset:       fset,
			astFile:    af,
		}
		pkgFiles[impPath] = append(pkgFiles[impPath], pf)
		if !seenPkg[impPath] {
			seenPkg[impPath] = true
			pkgOrder = append(pkgOrder, impPath)
		}
	}

	pa := &projectAnalysis{
		fset:       fset,
		goModule:   goModule,
		pkgs:       make(map[string]*analyzedPkg, len(pkgOrder)),
		projectSet: seenPkg,
	}

	srcImp := importer.ForCompiler(fset, "source", nil)
	gcImp := importer.ForCompiler(fset, "gc", nil)
	extCache := make(map[string]*types.Package)
	inProgress := make(map[string]bool)

	var checkPkg func(impPath string) (*analyzedPkg, error)
	var imp types.Importer
	imp = importerFunc(func(path string) (*types.Package, error) {
		if path == "unsafe" {
			return types.Unsafe, nil
		}
		if seenPkg[path] {
			if ap, ok := pa.pkgs[path]; ok {
				return ap.typesPkg, nil
			}
			if inProgress[path] {
				return nil, fmt.Errorf("import cycle involving %s", path)
			}
			ap, err := checkPkg(path)
			if err != nil {
				return nil, err
			}
			return ap.typesPkg, nil
		}
		if cached, ok := extCache[path]; ok {
			return cached, nil
		}
		pkg, err := srcImp.Import(path)
		if err != nil && gcImp != nil {
			if pkg2, err2 := gcImp.Import(path); err2 == nil {
				pkg = pkg2
				err = nil
			}
		}
		if err != nil {
			return nil, err
		}
		extCache[path] = pkg
		return pkg, nil
	})

	checkPkg = func(impPath string) (*analyzedPkg, error) {
		if ap, ok := pa.pkgs[impPath]; ok {
			return ap, nil
		}
		pfs := pkgFiles[impPath]
		if len(pfs) == 0 {
			return nil, fmt.Errorf("no files for package %s", impPath)
		}
		inProgress[impPath] = true
		defer delete(inProgress, impPath)

		astFiles := make([]*ast.File, len(pfs))
		fileMap := make(map[string]*parsedGoFile, len(pfs))
		for i, pf := range pfs {
			astFiles[i] = pf.astFile
			fileMap[pf.relPath] = pf
		}

		info := &types.Info{
			Types:      make(map[ast.Expr]types.TypeAndValue),
			Defs:       make(map[*ast.Ident]types.Object),
			Uses:       make(map[*ast.Ident]types.Object),
			Implicits:  make(map[ast.Node]types.Object),
			Selections: make(map[*ast.SelectorExpr]*types.Selection),
			Scopes:     make(map[ast.Node]*types.Scope),
		}

		conf := types.Config{
			Importer:                 imp,
			IgnoreFuncBodies:         false,
			DisableUnusedImportCheck: true,
			Error:                    func(error) {}, // allow partial/add checking when sibling files aren't in ProjectRawSources
		}
		tPkg, _ := conf.Check(impPath, fset, astFiles, info)
		ap := &analyzedPkg{
			importPath: impPath,
			pkgName:    pfs[0].astFile.Name.Name,
			typesPkg:   tPkg,
			info:       info,
			files:      fileMap,
		}
		pa.pkgs[impPath] = ap
		return ap, nil
	}

	for _, impPath := range pkgOrder {
		if _, err := checkPkg(impPath); err != nil {
			return nil, err
		}
	}

	// Ensure core stdlib interfaces are always loaded so stdlib interface methods
	// (fmt.Stringer, io.Reader/Writer/Closer, sort.Interface, json.Marshaler, etc.) are never renamed.
	for _, corePkg := range []string{"io", "fmt", "sort", "encoding", "encoding/json", "encoding/xml", "net/http"} {
		if _, ok := extCache[corePkg]; !ok {
			if pkg, err := imp.Import(corePkg); err == nil {
				extCache[corePkg] = pkg
			}
		}
	}

	pa.extIfaces = collectExternalInterfaces(extCache)
	return pa, nil
}

type importerFunc func(path string) (*types.Package, error)

func (f importerFunc) Import(path string) (*types.Package, error) {
	return f(path)
}

func collectExternalInterfaces(extCache map[string]*types.Package) []*types.Interface {
	var out []*types.Interface
	seen := make(map[*types.Interface]bool)

	// Builtin error interface from Universe
	if errObj := types.Universe.Lookup("error"); errObj != nil {
		if iface, ok := errObj.Type().Underlying().(*types.Interface); ok && iface.NumMethods() > 0 {
			seen[iface] = true
			out = append(out, iface)
		}
	}

	visitedPkgs := make(map[*types.Package]bool)
	var walkPkg func(pkg *types.Package)
	walkPkg = func(pkg *types.Package) {
		if pkg == nil || visitedPkgs[pkg] {
			return
		}
		visitedPkgs[pkg] = true
		scope := pkg.Scope()
		for _, name := range scope.Names() {
			obj := scope.Lookup(name)
			tn, ok := obj.(*types.TypeName)
			if !ok || !tn.Exported() {
				continue
			}
			if iface, ok := tn.Type().Underlying().(*types.Interface); ok && iface.NumMethods() > 0 {
				if !seen[iface] {
					seen[iface] = true
					out = append(out, iface)
				}
			}
		}
		for _, sub := range pkg.Imports() {
			walkPkg(sub)
		}
	}

	pkgPaths := make([]string, 0, len(extCache))
	for p := range extCache {
		pkgPaths = append(pkgPaths, p)
	}
	slices.Sort(pkgPaths)
	for _, p := range pkgPaths {
		walkPkg(extCache[p])
	}
	return out
}

// methodKey identifies a (pkgPath, typeName, methodName) pair for union-find equivalence classes.
type methodKey struct {
	pkgPath  string
	typeName string
	method   string
}

type methodUF struct {
	parent map[methodKey]methodKey
	pinned map[methodKey]bool
	isIface map[methodKey]bool
}

func newMethodUF() *methodUF {
	return &methodUF{
		parent:  make(map[methodKey]methodKey),
		pinned:  make(map[methodKey]bool),
		isIface: make(map[methodKey]bool),
	}
}

func (u *methodUF) find(k methodKey) methodKey {
	p, ok := u.parent[k]
	if !ok {
		u.parent[k] = k
		return k
	}
	if p != k {
		root := u.find(p)
		u.parent[k] = root
		return root
	}
	return k
}

func (u *methodUF) union(a, b methodKey) {
	ra := u.find(a)
	rb := u.find(b)
	if ra == rb {
		return
	}
	// Prefer interface key or lexicographically smaller key as root
	if (!u.isIface[ra] && u.isIface[rb]) || (u.isIface[ra] == u.isIface[rb] && compareMethodKey(rb, ra) < 0) {
		ra, rb = rb, ra
	}
	u.parent[rb] = ra
	if u.pinned[rb] {
		u.pinned[ra] = true
	}
}

func (u *methodUF) pin(k methodKey) {
	r := u.find(k)
	u.pinned[r] = true
}

func compareMethodKey(a, b methodKey) int {
	if c := strings.Compare(a.pkgPath, b.pkgPath); c != 0 {
		return c
	}
	if c := strings.Compare(a.typeName, b.typeName); c != 0 {
		return c
	}
	return strings.Compare(a.method, b.method)
}

type renamePlan struct {
	pa            *projectAnalysis
	objectRenames map[types.Object]string
	identRenames  map[token.Pos]string // exact token position overrides (e.g., type-switch guard, add fallback)
	pinnedStructs map[*types.Named]bool
	pinnedFields  map[types.Object]bool
}

func originObj(obj types.Object) types.Object {
	if obj == nil {
		return nil
	}
	switch o := obj.(type) {
	case *types.Var:
		return o.Origin()
	case *types.Func:
		return o.Origin()
	default:
		return obj
	}
}

func buildRenamePlan(pa *projectAnalysis, ctx *obf.SymbolContext) *renamePlan {
	ctx.EnsureInitialized()
	plan := &renamePlan{
		pa:            pa,
		objectRenames: make(map[types.Object]string),
		identRenames:  make(map[token.Pos]string),
		pinnedStructs: make(map[*types.Named]bool),
		pinnedFields:  make(map[types.Object]bool),
	}

	// 1. Identify pinned structs (struct tags OR passed to json/xml/reflect/template/fmt %+v)
	detectPinnedStructs(pa, plan)

	// 2. Collect all project named types (structs/other vs interfaces)
	type namedEntry struct {
		pkgPath string
		named   *types.Named
		isIface bool
	}
	var allTypes []namedEntry
	pkgOrder := make([]string, 0, len(pa.pkgs))
	for p := range pa.pkgs {
		pkgOrder = append(pkgOrder, p)
	}
	slices.Sort(pkgOrder)

	for _, impPath := range pkgOrder {
		ap := pa.pkgs[impPath]
		if ap.typesPkg == nil {
			continue
		}
		scope := ap.typesPkg.Scope()
		for _, name := range scope.Names() {
			obj := scope.Lookup(name)
			tn, ok := obj.(*types.TypeName)
			if !ok || tn.IsAlias() {
				continue
			}
			named, ok := tn.Type().(*types.Named)
			if !ok {
				continue
			}
			_, isIface := named.Underlying().(*types.Interface)
			allTypes = append(allTypes, namedEntry{pkgPath: impPath, named: named, isIface: isIface})
		}
	}

	// 3. Build method equivalence classes across project interfaces, concrete types, and external interfaces
	uf := newMethodUF()

	// Register explicit methods on project types and interfaces
	for _, te := range allTypes {
		if te.isIface {
			iface := te.named.Underlying().(*types.Interface)
			for m := range iface.ExplicitMethods() {
				k := methodKey{pkgPath: te.pkgPath, typeName: te.named.Obj().Name(), method: m.Name()}
				uf.isIface[k] = true
				uf.find(k)
			}
			// Also check if interface implements any external interface
			for _, ext := range pa.extIfaces {
				if types.Implements(te.named, ext) {
					for m := range ext.Methods() {
						uf.pin(methodKey{pkgPath: te.pkgPath, typeName: te.named.Obj().Name(), method: m.Name()})
					}
				}
			}
		} else {
			for m := range te.named.Methods() {
				k := methodKey{pkgPath: te.pkgPath, typeName: te.named.Obj().Name(), method: m.Name()}
				uf.find(k)
			}
			// Check if concrete type or pointer implements any external interface
			ptr := types.NewPointer(te.named)
			for _, ext := range pa.extIfaces {
				if types.Implements(te.named, ext) || types.Implements(ptr, ext) {
					for m := range ext.Methods() {
						uf.pin(methodKey{pkgPath: te.pkgPath, typeName: te.named.Obj().Name(), method: m.Name()})
					}
				}
			}
		}
	}

	// Unify project interfaces with implementing project types & embedded providers
	for _, it := range allTypes {
		if !it.isIface {
			continue
		}
		iface := it.named.Underlying().(*types.Interface)
		if iface.NumMethods() == 0 {
			continue
		}
		for _, ct := range allTypes {
			if ct.isIface {
				// Interface embedding another interface
				if ct.named != it.named && types.Implements(ct.named, iface) {
					for m := range iface.Methods() {
						k1 := methodKey{pkgPath: it.pkgPath, typeName: it.named.Obj().Name(), method: m.Name()}
						k2 := methodKey{pkgPath: ct.pkgPath, typeName: ct.named.Obj().Name(), method: m.Name()}
						uf.union(k1, k2)
					}
				}
				continue
			}
			ptr := types.NewPointer(ct.named)
			if types.Implements(ct.named, iface) || types.Implements(ptr, iface) {
				for m := range iface.Methods() {
					ik := methodKey{pkgPath: it.pkgPath, typeName: it.named.Obj().Name(), method: m.Name()}
					// Find the concrete type that actually declares method m (could be embedded!)
					selObj, _, _ := types.LookupFieldOrMethod(ct.named, true, ct.named.Obj().Pkg(), m.Name())
					if fn, ok := selObj.(*types.Func); ok && fn.Pkg() != nil {
						if !pa.projectSet[fn.Pkg().Path()] {
							// Method promoted from an external embedded type -> pin!
							uf.pin(ik)
							continue
						}
						if recv := fn.Type().(*types.Signature).Recv(); recv != nil {
							if recvNamed := unwrapNamed(recv.Type()); recvNamed != nil {
								ck := methodKey{pkgPath: fn.Pkg().Path(), typeName: recvNamed.Obj().Name(), method: m.Name()}
								uf.union(ik, ck)
								continue
							}
						}
					}
					ck := methodKey{pkgPath: ct.pkgPath, typeName: ct.named.Obj().Name(), method: m.Name()}
					uf.union(ik, ck)
				}
			}
		}
	}

	// Also ensure any concrete method promoted from an external embedded struct is pinned
	for _, ct := range allTypes {
		if ct.isIface {
			continue
		}
		ptr := types.NewPointer(ct.named)
		ms := types.NewMethodSet(ptr)
		for sel := range ms.Methods() {
			if fn, ok := sel.Obj().(*types.Func); ok && fn.Pkg() != nil && !pa.projectSet[fn.Pkg().Path()] {
				uf.pin(methodKey{pkgPath: ct.pkgPath, typeName: ct.named.Obj().Name(), method: fn.Name()})
			}
		}
	}

	// Assign obfuscated names to non-pinned method equivalence classes
	classNames := make(map[methodKey]string)
	allKeys := make([]methodKey, 0, len(uf.parent))
	for k := range uf.parent {
		allKeys = append(allKeys, k)
	}
	slices.SortFunc(allKeys, compareMethodKey)

	for _, k := range allKeys {
		root := uf.find(k)
		if uf.pinned[root] {
			continue
		}
		if _, ok := classNames[root]; !ok {
			exported := ast.IsExported(root.method)
			// Reuse persisted ifaceMethod mapping during `add` if this method matches a project interface
			var obfName string
			if exported {
				if existing, ok := ctx.GlobalSymbols[obf.NamespaceKey(obf.LangGo, "ifaceMethod:"+root.method)]; ok && existing != "" {
					obfName = existing
					ctx.UsedNames[obfName] = true
				}
			}
			if obfName == "" {
				// Check if already in PackageSymbols / ModuleExports for root.pkgPath
				memberKey := root.typeName + "." + root.method
				if exported {
					obfName = obf.EnsureModuleExport(ctx, obf.LangGo, root.pkgPath, memberKey, true)
					ctx.EnsurePackageSymbols(obf.LangGo, root.pkgPath)[memberKey] = obfName
				} else {
					obfName = obf.EnsurePackageSymbol(ctx, obf.LangGo, root.pkgPath, memberKey, false)
				}
			}
			if exported && uf.isIface[root] {
				ctx.GlobalSymbols[obf.NamespaceKey(obf.LangGo, "ifaceMethod:"+root.method)] = obfName
			}
			classNames[root] = obfName
		}
		obfName := classNames[root]
		memberKey := k.typeName + "." + k.method
		if ast.IsExported(k.method) {
			ctx.EnsureModuleExports(obf.LangGo, k.pkgPath)[memberKey] = obfName
		}
		ctx.EnsurePackageSymbols(obf.LangGo, k.pkgPath)[memberKey] = obfName
	}

	// 4. Assign obfuscated names to package-level symbols, struct fields, methods, and locals
	for _, impPath := range pkgOrder {
		ap := pa.pkgs[impPath]
		if ap.typesPkg == nil {
			continue
		}
		pkgSymTbl := ctx.EnsurePackageSymbols(obf.LangGo, impPath)
		modExpTbl := ctx.EnsureModuleExports(obf.LangGo, impPath)

		// Package-level objects in typesPkg.Scope()
		scope := ap.typesPkg.Scope()
		for _, name := range scope.Names() {
			obj := originObj(scope.Lookup(name))
			if obj == nil || isPreservedGoDecl(ap.pkgName, obj) {
				continue
			}
			exported := obj.Exported()
			var obfName string
			if exported {
				obfName = obf.EnsureModuleExport(ctx, obf.LangGo, impPath, name, true)
				pkgSymTbl[name] = obfName
			} else {
				obfName = obf.EnsurePackageSymbol(ctx, obf.LangGo, impPath, name, false)
			}
			plan.objectRenames[obj] = obfName
		}

		// Methods and struct fields of project named types in this package
		for _, name := range scope.Names() {
			obj := scope.Lookup(name)
			tn, ok := obj.(*types.TypeName)
			if !ok || tn.IsAlias() {
				continue
			}
			named, ok := tn.Type().(*types.Named)
			if !ok {
				continue
			}
			// Methods on named
			for m := range named.Methods() {
				mOrig := originObj(m)
				k := methodKey{pkgPath: impPath, typeName: name, method: m.Name()}
				root := uf.find(k)
				if uf.pinned[root] {
					continue
				}
				if obfName, ok := classNames[root]; ok {
					plan.objectRenames[mOrig] = obfName
				}
			}
			// Interface explicit methods
			if iface, ok := named.Underlying().(*types.Interface); ok {
				for m := range iface.ExplicitMethods() {
					mOrig := originObj(m)
					k := methodKey{pkgPath: impPath, typeName: name, method: m.Name()}
					root := uf.find(k)
					if uf.pinned[root] {
						continue
					}
					if obfName, ok := classNames[root]; ok {
						plan.objectRenames[mOrig] = obfName
					}
				}
			}
			// Struct fields
			if st, ok := named.Underlying().(*types.Struct); ok {
				isPinnedStruct := plan.pinnedStructs[named]
				for f := range st.Fields() {
					fOrig := originObj(f)
					if f.Embedded() {
						// Embedded field name MUST match its embedded type name if that type is a project type,
						// even if the parent struct has struct tags or is passed to json/reflection!
						if embNamed := unwrapNamed(f.Type()); embNamed != nil && embNamed.Obj() != nil && embNamed.Obj().Pkg() != nil {
							if pa.projectSet[embNamed.Obj().Pkg().Path()] {
								embPkg := embNamed.Obj().Pkg().Path()
								var embTypeObf string
								if embNamed.Obj().Exported() {
									embTypeObf = obf.EnsureModuleExport(ctx, obf.LangGo, embPkg, embNamed.Obj().Name(), true)
									ctx.EnsurePackageSymbols(obf.LangGo, embPkg)[embNamed.Obj().Name()] = embTypeObf
								} else {
									embTypeObf = obf.EnsurePackageSymbol(ctx, obf.LangGo, embPkg, embNamed.Obj().Name(), false)
								}
								plan.objectRenames[fOrig] = embTypeObf
								fieldKey := name + "." + f.Name()
								pkgSymTbl[fieldKey] = embTypeObf
								if f.Exported() {
									modExpTbl[fieldKey] = embTypeObf
								}
							}
						}
						continue
					}
					if plan.pinnedFields[fOrig] || (isPinnedStruct && f.Exported()) {
						continue
					}
					fieldKey := name + "." + f.Name()
					var obfField string
					if f.Exported() {
						obfField = obf.EnsureModuleExport(ctx, obf.LangGo, impPath, fieldKey, true)
						pkgSymTbl[fieldKey] = obfField
					} else {
						obfField = obf.EnsurePackageSymbol(ctx, obf.LangGo, impPath, fieldKey, false)
					}
					plan.objectRenames[fOrig] = obfField
				}
			}
		}

		// Record unambiguous ".MemberName" helpers in PackageSymbols/ModuleExports for `add` fallback
		memberCandidates := make(map[string]map[string]bool)
		pkgSymKeys := make([]string, 0, len(pkgSymTbl))
		for k := range pkgSymTbl {
			pkgSymKeys = append(pkgSymKeys, k)
		}
		slices.Sort(pkgSymKeys)
		for _, k := range pkgSymKeys {
			v := pkgSymTbl[k]
			if _, member, ok := strings.Cut(k, "."); ok && member != "" {
				if memberCandidates[member] == nil {
					memberCandidates[member] = make(map[string]bool)
				}
				memberCandidates[member][v] = true
			}
		}
		memberNames := make([]string, 0, len(memberCandidates))
		for member := range memberCandidates {
			memberNames = append(memberNames, member)
		}
		slices.Sort(memberNames)
		for _, member := range memberNames {
			vals := memberCandidates[member]
			if len(vals) == 1 {
				for v := range vals {
					pkgSymTbl["."+member] = v
					if ast.IsExported(member) {
						modExpTbl["."+member] = v
					}
				}
			}
		}

		// Local variables, parameters, labels, type-switch vars, and local types inside AST files
		filePaths := make([]string, 0, len(ap.files))
		for rp := range ap.files {
			filePaths = append(filePaths, rp)
		}
		slices.Sort(filePaths)

		for _, rp := range filePaths {
			pf := ap.files[rp]
			assignLocalRenames(pf, ap.info, pa, ctx, plan)
		}
	}

	return plan
}

func isPreservedGoDecl(pkgName string, obj types.Object) bool {
	if obj.Name() == "_" {
		return true
	}
	if fn, ok := obj.(*types.Func); ok {
		sig := fn.Type().(*types.Signature)
		if sig.Recv() == nil {
			if fn.Name() == "init" {
				return true
			}
			if pkgName == "main" && fn.Name() == "main" {
				return true
			}
		}
	}
	return false
}

func detectPinnedStructs(pa *projectAnalysis, plan *renamePlan) {
	var pinTypeFields func(t types.Type, seen map[types.Type]bool)
	pinTypeFields = func(t types.Type, seen map[types.Type]bool) {
		if t == nil || seen[t] {
			return
		}
		seen[t] = true
		switch tt := t.(type) {
		case *types.Named:
			if tt.Obj() != nil && tt.Obj().Pkg() != nil && pa.projectSet[tt.Obj().Pkg().Path()] {
				plan.pinnedStructs[tt] = true
			}
			pinTypeFields(tt.Underlying(), seen)
		case *types.Pointer:
			pinTypeFields(tt.Elem(), seen)
		case *types.Slice:
			pinTypeFields(tt.Elem(), seen)
		case *types.Array:
			pinTypeFields(tt.Elem(), seen)
		case *types.Map:
			pinTypeFields(tt.Key(), seen)
			pinTypeFields(tt.Elem(), seen)
		case *types.Struct:
			for f := range tt.Fields() {
				if f.Exported() {
					plan.pinnedFields[originObj(f)] = true
				}
				pinTypeFields(f.Type(), seen)
			}
		}
	}

	for _, ap := range pa.pkgs {
		for _, pf := range ap.files {
			ast.Inspect(pf.astFile, func(n ast.Node) bool {
				switch node := n.(type) {
				case *ast.StructType:
					if node.Fields == nil {
						return true
					}
					hasTag := false
					for _, fl := range node.Fields.List {
						if fl.Tag != nil && strings.TrimSpace(fl.Tag.Value) != "" {
							hasTag = true
							break
						}
					}
					if hasTag {
						// Pin all exported fields of this struct
						for _, fl := range node.Fields.List {
							for _, id := range fl.Names {
								if ast.IsExported(id.Name) {
									if obj := ap.info.Defs[id]; obj != nil {
										plan.pinnedFields[originObj(obj)] = true
									}
								}
							}
						}
						if tv, ok := ap.info.Types[node]; ok && tv.Type != nil {
							pinTypeFields(tv.Type, make(map[types.Type]bool))
						}
					}
				case *ast.CallExpr:
					if isReflectionOrSerializationCall(node, ap.info) {
						for _, arg := range node.Args {
							if tv, ok := ap.info.Types[arg]; ok && tv.Type != nil {
								pinTypeFields(tv.Type, make(map[types.Type]bool))
							}
						}
					}
				}
				return true
			})
		}
	}
}

func isReflectionOrSerializationCall(call *ast.CallExpr, info *types.Info) bool {
	var fnObj types.Object
	switch fun := call.Fun.(type) {
	case *ast.SelectorExpr:
		if sel, ok := info.Selections[fun]; ok {
			fnObj = sel.Obj()
		} else {
			fnObj = info.Uses[fun.Sel]
		}
	case *ast.Ident:
		fnObj = info.Uses[fun]
	}
	if fnObj == nil || fnObj.Pkg() == nil {
		return false
	}
	pkgPath := fnObj.Pkg().Path()
	name := fnObj.Name()
	switch pkgPath {
	case "encoding/json", "encoding/xml", "reflect", "text/template", "html/template":
		return true
	case "fmt":
		// Pin structs passed with %+v or %#v format specifiers
		for _, arg := range call.Args {
			if lit, ok := arg.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if strings.Contains(lit.Value, "%+v") || strings.Contains(lit.Value, "%#v") {
					return true
				}
			}
		}
	}
	_ = name
	return false
}

func unwrapNamed(t types.Type) *types.Named {
	for {
		switch tt := t.(type) {
		case *types.Named:
			return tt
		case *types.Pointer:
			t = tt.Elem()
		default:
			return nil
		}
	}
}

func assignLocalRenames(pf *parsedGoFile, info *types.Info, pa *projectAnalysis, ctx *obf.SymbolContext, plan *renamePlan) {
	ns := "go:local:" + pf.relPath
	counter := 0
	nextLocal := func(name string) string {
		counter++
		return obf.NextIdent(ctx, ns, fmt.Sprintf("%s#%d", name, counter), false)
	}

	// Handle TypeSwitchStmt implicit CaseClause variables cleanly
	ast.Inspect(pf.astFile, func(n ast.Node) bool {
		ts, ok := n.(*ast.TypeSwitchStmt)
		if !ok {
			return true
		}
		assignStmt, ok := ts.Assign.(*ast.AssignStmt)
		if !ok || len(assignStmt.Lhs) == 0 {
			return true
		}
		lhsIdent, ok := assignStmt.Lhs[0].(*ast.Ident)
		if !ok || lhsIdent.Name == "_" {
			return true
		}
		obfVar := nextLocal(lhsIdent.Name)
		plan.identRenames[lhsIdent.Pos()] = obfVar
		if ts.Body != nil {
			for _, st := range ts.Body.List {
				if cc, ok := st.(*ast.CaseClause); ok {
					if impObj := info.Implicits[cc]; impObj != nil {
						plan.objectRenames[originObj(impObj)] = obfVar
					}
				}
			}
		}
		return true
	})

	// Handle local Defs deterministically sorted by source Pos
	defIdents := make([]*ast.Ident, 0, len(info.Defs))
	for id := range info.Defs {
		defIdents = append(defIdents, id)
	}
	slices.SortFunc(defIdents, func(a, b *ast.Ident) int {
		if a.Pos() < b.Pos() {
			return -1
		}
		if a.Pos() > b.Pos() {
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	for _, id := range defIdents {
		obj := info.Defs[id]
		if obj == nil || id.Name == "_" {
			continue
		}
		if id.Pos() < pf.astFile.FileStart || id.Pos() > pf.astFile.FileEnd {
			continue
		}
		orig := originObj(obj)
		if _, already := plan.objectRenames[orig]; already {
			continue
		}
		// Skip package-level declarations (already handled)
		if ap := pa.pkgs[pf.importPath]; ap != nil && ap.typesPkg != nil && obj.Parent() == ap.typesPkg.Scope() {
			continue
		}
		switch o := obj.(type) {
		case *types.PkgName:
			// Only rename explicit import aliases (not default pkg names)
			if o.Name() != "." && o.Name() != "_" {
				// Check if this PkgName came from an explicit ImportSpec.Name
				if isExplicitImportAlias(pf.astFile, id.Pos()) {
					plan.objectRenames[orig] = nextLocal(o.Name())
				}
			}
		case *types.Var:
			if o.IsField() {
				continue // struct fields handled separately
			}
			plan.objectRenames[orig] = nextLocal(o.Name())
		case *types.Func:
			if o.Name() == "_" {
				continue
			}
			if sig, ok := o.Type().(*types.Signature); ok && sig.Recv() != nil {
				continue // methods handled separately (e.g. pinned stdlib interface methods)
			}
			if ap := pa.pkgs[pf.importPath]; ap != nil && isPreservedGoDecl(ap.pkgName, o) {
				continue
			}
			plan.objectRenames[orig] = nextLocal(o.Name())
		case *types.Const, *types.TypeName, *types.Label:
			if o.Name() == "_" {
				continue
			}
			plan.objectRenames[orig] = nextLocal(o.Name())
		}
	}

	// Fallback for `add`: when a newly added file references same-package or project-package symbols
	// that are persisted in ctx.PackageSymbols / ctx.ModuleExports (not in ProjectRawSources).
	applyPersistedFallback(pf, info, pa, ctx, plan)
}

func isExplicitImportAlias(af *ast.File, pos token.Pos) bool {
	for _, imp := range af.Imports {
		if imp.Name != nil && imp.Name.Pos() == pos {
			return true
		}
	}
	return false
}

func applyPersistedFallback(pf *parsedGoFile, info *types.Info, pa *projectAnalysis, ctx *obf.SymbolContext, plan *renamePlan) {
	// Map import local alias -> importPath for project imports
	importAliasToPath := make(map[string]string)
	for _, imp := range pf.astFile.Imports {
		impPath := strings.Trim(imp.Path.Value, `"`)
		var alias string
		if imp.Name != nil {
			alias = imp.Name.Name
		} else {
			alias = path.Base(impPath)
		}
		if alias != "" && alias != "_" && alias != "." {
			importAliasToPath[alias] = impPath
		}
	}

	curPkgSyms := ctx.PackageSymbols[obf.NamespaceKey(obf.LangGo, pf.importPath)]
	curModExps := ctx.ModuleExports[obf.NamespaceKey(obf.LangGo, pf.importPath)]

	// Collect AST type hints for local vars/params/receivers (varName -> (pkgImportPath, typeName))
	type refType struct {
		pkgPath  string
		typeName string
	}
	varTypeHints := make(map[string]refType)
	extractTypeRef := func(expr ast.Expr) (refType, bool) {
		for {
			if st, ok := expr.(*ast.StarExpr); ok {
				expr = st.X
				continue
			}
			break
		}
		switch te := expr.(type) {
		case *ast.Ident:
			return refType{pkgPath: pf.importPath, typeName: te.Name}, true
		case *ast.SelectorExpr:
			if pkgId, ok := te.X.(*ast.Ident); ok {
				if impPath, isImp := importAliasToPath[pkgId.Name]; isImp {
					return refType{pkgPath: impPath, typeName: te.Sel.Name}, true
				}
			}
		}
		return refType{}, false
	}
	ast.Inspect(pf.astFile, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.FuncDecl:
			if node.Recv != nil {
				for _, fl := range node.Recv.List {
					if rt, ok := extractTypeRef(fl.Type); ok {
						for _, id := range fl.Names {
							varTypeHints[id.Name] = rt
						}
					}
				}
			}
			if node.Type != nil && node.Type.Params != nil {
				for _, fl := range node.Type.Params.List {
					if rt, ok := extractTypeRef(fl.Type); ok {
						for _, id := range fl.Names {
							varTypeHints[id.Name] = rt
						}
					}
				}
			}
		case *ast.ValueSpec:
			if node.Type != nil {
				if rt, ok := extractTypeRef(node.Type); ok {
					for _, id := range node.Names {
						varTypeHints[id.Name] = rt
					}
				}
			}
		case *ast.AssignStmt:
			if node.Tok == token.DEFINE && len(node.Lhs) == len(node.Rhs) {
				for idx, lhs := range node.Lhs {
					if id, ok := lhs.(*ast.Ident); ok {
						rhs := node.Rhs[idx]
						if ue, ok := rhs.(*ast.UnaryExpr); ok && ue.Op == token.AND {
							rhs = ue.X
						}
						if cl, ok := rhs.(*ast.CompositeLit); ok && cl.Type != nil {
							if rt, ok := extractTypeRef(cl.Type); ok {
								varTypeHints[id.Name] = rt
							}
						}
					}
				}
			}
		}
		return true
	})

	lookupMemberInPkg := func(pkgPath, typeName, member string) (string, bool) {
		ns := obf.NamespaceKey(obf.LangGo, pkgPath)
		if tbl, ok := ctx.PackageSymbols[ns]; ok {
			if typeName != "" {
				if v, ok := tbl[typeName+"."+member]; ok {
					return v, true
				}
			}
			if v, ok := tbl["."+member]; ok {
				return v, true
			}
		}
		if tbl, ok := ctx.ModuleExports[ns]; ok {
			if typeName != "" {
				if v, ok := tbl[typeName+"."+member]; ok {
					return v, true
				}
			}
			if v, ok := tbl["."+member]; ok {
				return v, true
			}
		}
		return "", false
	}

	// Deterministic sorted fallback member lookup across current package, imported packages, and all Go packages
	modExpNamespaces := make([]string, 0, len(ctx.ModuleExports))
	for ns := range ctx.ModuleExports {
		if strings.HasPrefix(ns, "go:") {
			modExpNamespaces = append(modExpNamespaces, ns)
		}
	}
	slices.Sort(modExpNamespaces)

	importedPaths := make([]string, 0, len(importAliasToPath))
	for _, p := range importAliasToPath {
		importedPaths = append(importedPaths, p)
	}
	slices.Sort(importedPaths)

	allMemberByDot := make(map[string]string)
	for _, ns := range modExpNamespaces {
		tbl := ctx.ModuleExports[ns]
		keys := make([]string, 0, len(tbl))
		for k := range tbl {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			if strings.HasPrefix(k, ".") {
				if _, exists := allMemberByDot[k]; !exists {
					allMemberByDot[k] = tbl[k]
				}
			}
		}
	}
	// Imported packages take precedence over unrelated packages
	for _, impPath := range importedPaths {
		if tbl, ok := ctx.ModuleExports[obf.NamespaceKey(obf.LangGo, impPath)]; ok {
			keys := make([]string, 0, len(tbl))
			for k := range tbl {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				if strings.HasPrefix(k, ".") {
					allMemberByDot[k] = tbl[k]
				}
			}
		}
	}
	// Current package symbols take highest precedence for dot fallback
	if curPkgSyms != nil {
		keys := make([]string, 0, len(curPkgSyms))
		for k := range curPkgSyms {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			if strings.HasPrefix(k, ".") {
				allMemberByDot[k] = curPkgSyms[k]
			}
		}
	}

	ast.Inspect(pf.astFile, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.CompositeLit:
			if node.Type != nil {
				if rt, ok := extractTypeRef(node.Type); ok {
					for _, elt := range node.Elts {
						if kv, ok := elt.(*ast.KeyValueExpr); ok {
							if keyId, ok := kv.Key.(*ast.Ident); ok && info.Uses[keyId] == nil && info.Defs[keyId] == nil {
								if obfName, ok := lookupMemberInPkg(rt.pkgPath, rt.typeName, keyId.Name); ok {
									plan.identRenames[keyId.Pos()] = obfName
								}
							}
						}
					}
				}
			}
		case *ast.SelectorExpr:
			// Check pkgAlias.Symbol
			if base, ok := node.X.(*ast.Ident); ok {
				if impPath, isImp := importAliasToPath[base.Name]; isImp {
					if tbl, ok := ctx.ModuleExports[obf.NamespaceKey(obf.LangGo, impPath)]; ok {
						if obfName, ok := tbl[node.Sel.Name]; ok {
							plan.identRenames[node.Sel.Pos()] = obfName
							return true
						}
					}
				}
			}
			// Check unresolved selector (when receiver came from an earlier file during `add`)
			if info.Selections[node] == nil && info.Uses[node.Sel] == nil {
				if base, ok := node.X.(*ast.Ident); ok {
					if rt, hasHint := varTypeHints[base.Name]; hasHint {
						if obfName, ok := lookupMemberInPkg(rt.pkgPath, rt.typeName, node.Sel.Name); ok {
							plan.identRenames[node.Sel.Pos()] = obfName
							return true
						}
					}
				}
				if obfName, ok := allMemberByDot["."+node.Sel.Name]; ok {
					plan.identRenames[node.Sel.Pos()] = obfName
				}
			}
		case *ast.KeyValueExpr:
			// Struct literal field key fallback when not resolved by CompositeLit above
			if keyId, ok := node.Key.(*ast.Ident); ok && info.Uses[keyId] == nil && info.Defs[keyId] == nil {
				if _, already := plan.identRenames[keyId.Pos()]; !already {
					if obfName, ok := allMemberByDot["."+keyId.Name]; ok {
						plan.identRenames[keyId.Pos()] = obfName
					}
				}
			}
		case *ast.Ident:
			if node.Pos() == pf.astFile.Name.Pos() {
				return true
			}
			if info.Defs[node] != nil || info.Uses[node] != nil {
				return true
			}
			if _, ok := plan.identRenames[node.Pos()]; ok {
				return true
			}
			// Check current package symbols (unexported/exported from earlier file in same pkg)
			if curPkgSyms != nil {
				if obfName, ok := curPkgSyms[node.Name]; ok {
					plan.identRenames[node.Pos()] = obfName
					return true
				}
			}
			if curModExps != nil {
				if obfName, ok := curModExps[node.Name]; ok {
					plan.identRenames[node.Pos()] = obfName
					return true
				}
			}
		}
		return true
	})

	// Also handle methods defined in a newly added package implementing an existing project interface!
	if ap := pa.pkgs[pf.importPath]; ap != nil && ap.typesPkg != nil {
		scope := ap.typesPkg.Scope()
		for _, name := range scope.Names() {
			tn, ok := scope.Lookup(name).(*types.TypeName)
			if !ok {
				continue
			}
			named, ok := tn.Type().(*types.Named)
			if !ok {
				continue
			}
			for m := range named.Methods() {
				mOrig := originObj(m)
				if _, already := plan.objectRenames[mOrig]; already {
					continue
				}
				if m.Exported() {
					if ifaceObf, ok := ctx.GlobalSymbols[obf.NamespaceKey(obf.LangGo, "ifaceMethod:"+m.Name())]; ok && ifaceObf != "" {
						// Check it isn't pinned by external interfaces
						pinned := false
						ptr := types.NewPointer(named)
						for _, ext := range pa.extIfaces {
							if types.Implements(named, ext) || types.Implements(ptr, ext) {
								for em := range ext.Methods() {
									if em.Name() == m.Name() {
										pinned = true
										break
									}
								}
							}
							if pinned {
								break
							}
						}
						if !pinned {
							plan.objectRenames[mOrig] = ifaceObf
							ctx.EnsureModuleExports(obf.LangGo, pf.importPath)[name+"."+m.Name()] = ifaceObf
							ctx.EnsurePackageSymbols(obf.LangGo, pf.importPath)[name+"."+m.Name()] = ifaceObf
						}
					}
				}
			}
		}
	}
}
