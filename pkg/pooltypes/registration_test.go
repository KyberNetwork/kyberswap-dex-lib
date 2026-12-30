package pooltypes

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	modulePath = "github.com/KyberNetwork/kyberswap-dex-lib"
	moduleRoot = "../.."
)

// registeredStructs maps the file that holds a registered type to the type's name.
var registeredStructs = map[string]string{"pool_simulator.go": "PoolSimulator", "hook.go": "Hook"}

// goPkg is the parsed non-test source of one package of this module.
type goPkg struct {
	name    string
	types   map[string]typeDecl
	methods map[string]map[string]bool // receiver type name -> declared methods
	imports map[string]bool
}

type typeDecl struct {
	expr ast.Expr
	file *ast.File
}

type goModule map[string]*goPkg // by import path

func (m goModule) load(t *testing.T, importPath string) *goPkg {
	if p, ok := m[importPath]; ok {
		return p
	}
	rel, ok := strings.CutPrefix(importPath, modulePath+"/")
	if !ok {
		return nil
	}
	files, err := filepath.Glob(filepath.Join(moduleRoot, rel, "*.go"))
	require.NoError(t, err)
	p := &goPkg{types: map[string]typeDecl{}, methods: map[string]map[string]bool{}, imports: map[string]bool{}}
	m[importPath] = p
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
		require.NoError(t, err)
		p.add(f)
	}
	return p
}

func (p *goPkg) add(f *ast.File) {
	p.name = f.Name.Name
	for _, spec := range f.Imports {
		importPath, _ := strconv.Unquote(spec.Path.Value)
		p.imports[importPath] = true
	}
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				if ts, ok := spec.(*ast.TypeSpec); ok {
					p.types[ts.Name.Name] = typeDecl{ts.Type, f}
				}
			}
		case *ast.FuncDecl:
			if d.Recv == nil {
				continue
			}
			if recv, ok := baseType(d.Recv.List[0].Type).(*ast.Ident); ok {
				if p.methods[recv.Name] == nil {
					p.methods[recv.Name] = map[string]bool{}
				}
				p.methods[recv.Name][d.Name.Name] = true
			}
		}
	}
}

// baseType strips the pointer, parentheses and type arguments of e.
func baseType(e ast.Expr) ast.Expr {
	for {
		switch x := e.(type) {
		case *ast.StarExpr:
			e = x.X
		case *ast.ParenExpr:
			e = x.X
		case *ast.IndexExpr:
			e = x.X
		case *ast.IndexListExpr:
			e = x.X
		default:
			return e
		}
	}
}

// has reports whether the type e, written in file f of package importPath, has the method, declared or promoted.
func (m goModule) has(t *testing.T, importPath string, f *ast.File, e ast.Expr, method string) bool {
	switch x := baseType(e).(type) {
	case *ast.Ident:
		p := m.load(t, importPath)
		if p.methods[x.Name][method] {
			return true
		}
		decl, ok := p.types[x.Name]
		return ok && m.has(t, importPath, decl.file, decl.expr, method)
	case *ast.SelectorExpr:
		qualifier, ok := x.X.(*ast.Ident)
		if !ok {
			return false
		}
		for _, spec := range f.Imports {
			target, _ := strconv.Unquote(spec.Path.Value)
			p := m.load(t, target)
			if p == nil {
				continue
			}
			if name := p.name; (spec.Name == nil && name == qualifier.Name) ||
				(spec.Name != nil && spec.Name.Name == qualifier.Name) {
				return m.has(t, target, nil, x.Sel, method)
			}
		}
	case *ast.StructType:
		return m.embeds(t, importPath, f, x.Fields, method)
	case *ast.InterfaceType:
		for _, field := range x.Methods.List {
			for _, name := range field.Names {
				if name.Name == method {
					return true
				}
			}
		}
		return m.embeds(t, importPath, f, x.Methods, method)
	}
	return false
}

func (m goModule) embeds(t *testing.T, importPath string, f *ast.File, fields *ast.FieldList, method string) bool {
	return slices.ContainsFunc(fields.List, func(field *ast.Field) bool {
		return len(field.Names) == 0 && m.has(t, importPath, f, field.Type, method)
	})
}

var nativePairs = [][2]string{
	{"CalcAmountOut", "CalcAmtOut"},
	{"CalcAmountIn", "CalcAmtIn"},
	{"UpdateBalance", "UpdateState"},
	{"CalculateLimit", "CalcLimit"},
}

// staleInherited lists the legacy methods the type declares whose native twin it inherits. Dispatch prefers the
// native method, so such a type would silently quote with the embedded parent's math. Shadow the native method on
// the embedder (reimplement it, or return an error).
func (m goModule) staleInherited(t *testing.T, importPath, typeName string) (stale []string) {
	declared := m.load(t, importPath).methods[typeName]
	for _, pair := range nativePairs {
		if declared[pair[0]] && !declared[pair[1]] && m.has(t, importPath, nil, ast.NewIdent(typeName), pair[1]) {
			stale = append(stale, pair[0])
		}
	}
	return stale
}

// TestSimulatorAndHookPackages checks every package that holds a pool simulator or a hook: pooltypes imports it, so
// its factories register, and it does not quote with the native method of a type it embeds.
func TestSimulatorAndHookPackages(t *testing.T) {
	t.Parallel()
	mod := goModule{}
	imported := mod.load(t, modulePath+"/pkg/pooltypes").imports
	checked := 0
	require.NoError(t, filepath.WalkDir(filepath.Join(moduleRoot, "pkg"), func(file string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || registeredStructs[d.Name()] == "" {
			return err
		}
		rel, err := filepath.Rel(moduleRoot, filepath.Dir(file))
		if err != nil {
			return err
		}
		importPath, typeName := path.Join(modulePath, filepath.ToSlash(rel)), registeredStructs[d.Name()]
		if _, ok := mod.load(t, importPath).types[typeName].expr.(*ast.StructType); !ok {
			return nil
		}
		checked++
		if !imported[importPath] {
			t.Errorf("%s is not registered: add a blank import of it to register_imports.go", importPath)
		}
		if stale := mod.staleInherited(t, importPath, typeName); len(stale) > 0 {
			t.Errorf("%s.%s declares %v but inherits the native twin", importPath, typeName, stale)
		}
		return nil
	}))
	require.Greater(t, checked, 300, "the walk found too few packages")
}

// The check must flag the embedder that overrides only the legacy method, across packages too, and not the parent.
func TestStaleInheritedDetectsEmbedder(t *testing.T) {
	t.Parallel()
	mod := goModule{}
	for name, src := range map[string]string{
		"parent": `package parent
type Sim struct{}
func (*Sim) CalcAmountOut() {}
func (*Sim) CalcAmtOut() {}`,
		"child": `package child
import p "` + modulePath + `/parent"
type Sim struct{ *p.Sim }
func (*Sim) CalcAmountOut() {}
type Shadowed struct{ *p.Sim }
func (*Shadowed) CalcAmountOut() {}
func (*Shadowed) CalcAmtOut() {}`,
	} {
		f, err := parser.ParseFile(token.NewFileSet(), name+".go", src, parser.SkipObjectResolution)
		require.NoError(t, err)
		p := &goPkg{types: map[string]typeDecl{}, methods: map[string]map[string]bool{}, imports: map[string]bool{}}
		p.add(f)
		mod[modulePath+"/"+name] = p
	}
	require.Equal(t, []string{"CalcAmountOut"}, mod.staleInherited(t, modulePath+"/child", "Sim"))
	require.Empty(t, mod.staleInherited(t, modulePath+"/child", "Shadowed"))
	require.Empty(t, mod.staleInherited(t, modulePath+"/parent", "Sim"))
}
