// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"sort"
	"strings"
	"testing"
	"unicode"

	"github.com/stretchr/testify/require"
)

// lockUnit is a function body that may run with the store lock held.
type lockUnit struct {
	name  string
	recv  *ast.FieldList
	typ   *ast.FuncType
	body  *ast.BlockStmt
	isLit bool
}

func isMemStorePtr(e ast.Expr) bool {
	star, ok := e.(*ast.StarExpr)
	if !ok {
		return false
	}
	id, ok := star.X.(*ast.Ident)
	return ok && id.Name == "MemStore"
}

// memStoreParams returns the names of the *MemStore receiver and parameters.
func memStoreParams(recv *ast.FieldList, typ *ast.FuncType) map[string]bool {
	names := map[string]bool{}
	add := func(fl *ast.FieldList) {
		if fl == nil {
			return
		}
		for _, f := range fl.List {
			if !isMemStorePtr(f.Type) {
				continue
			}
			for _, n := range f.Names {
				names[n.Name] = true
			}
		}
	}
	add(recv)
	if typ != nil {
		add(typ.Params)
	}
	return names
}

// withAliases extends names with the variables assigned from a name already in
// the set (st := s), until nothing changes.
func withAliases(names map[string]bool, body *ast.BlockStmt) {
	for changed := true; changed; {
		changed = false
		ast.Inspect(body, func(n ast.Node) bool {
			as, ok := n.(*ast.AssignStmt)
			if !ok || len(as.Lhs) != len(as.Rhs) {
				return true
			}
			for i, rhs := range as.Rhs {
				r, ok := rhs.(*ast.Ident)
				l, ok2 := as.Lhs[i].(*ast.Ident)
				if ok && ok2 && names[r.Name] && !names[l.Name] {
					names[l.Name] = true
					changed = true
				}
			}
			return true
		})
	}
}

// lockCheckResult is the outcome of checkReentrantLock.
type lockCheckResult struct {
	Violations []string
	Roots      int
}

// checkReentrantLock reports every place where code that runs with the store
// lock held calls an exported MemStore method (directly, through an alias or
// as a method value) or touches the lock. Roots are:
//   - MemStore methods whose name ends in "Locked" or starts with "reduce",
//   - every top-level function and function literal with a *MemStore
//     parameter, which covers the reducers built by the *Reducers() functions.
//
// The check follows calls to unexported MemStore methods and to functions with
// a *MemStore parameter transitively.
func checkReentrantLock(fset *token.FileSet, files []*ast.File) lockCheckResult {
	methods := map[string]lockUnit{}
	free := map[string]lockUnit{}
	exported := map[string]bool{}
	var roots []lockUnit

	for _, f := range files {
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			u := lockUnit{name: fd.Name.Name, recv: fd.Recv, typ: fd.Type, body: fd.Body}
			if fd.Recv != nil && len(fd.Recv.List) == 1 {
				if !isMemStorePtr(fd.Recv.List[0].Type) {
					continue
				}
				methods[fd.Name.Name] = u
				if unicode.IsUpper(rune(fd.Name.Name[0])) {
					exported[fd.Name.Name] = true
				} else if strings.HasSuffix(fd.Name.Name, "Locked") || strings.HasPrefix(fd.Name.Name, "reduce") {
					roots = append(roots, u)
				}
				continue
			}
			if len(memStoreParams(nil, fd.Type)) > 0 {
				free[fd.Name.Name] = u
				roots = append(roots, u)
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if fl, ok := n.(*ast.FuncLit); ok && len(memStoreParams(nil, fl.Type)) > 0 {
				roots = append(roots, lockUnit{
					name:  fmt.Sprintf("func literal at %s", fset.Position(fl.Pos())),
					typ:   fl.Type,
					body:  fl.Body,
					isLit: true,
				})
			}
			return true
		})
	}

	found := map[string]bool{}
	visited := map[*ast.BlockStmt]bool{}
	var visit func(u lockUnit, root string)
	visit = func(u lockUnit, root string) {
		if visited[u.body] {
			return
		}
		visited[u.body] = true
		names := memStoreParams(u.recv, u.typ)
		withAliases(names, u.body)

		report := func(pos token.Pos, what string) {
			via := ""
			if u.name != root {
				via = fmt.Sprintf(" (reached from %s)", root)
			}
			found[fmt.Sprintf("%s: %s %s while holding the lock%s", fset.Position(pos), u.name, what, via)] = true
		}
		ast.Inspect(u.body, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.SelectorExpr:
				// s.Exported, called or taken as a method value.
				if id, ok := x.X.(*ast.Ident); ok && names[id.Name] && exported[x.Sel.Name] {
					report(x.Pos(), "uses the exported method "+x.Sel.Name)
				}
				// s.lock.Lock(), s.lock.RUnlock(), ...
				if inner, ok := x.X.(*ast.SelectorExpr); ok && inner.Sel.Name == "lock" {
					if id, ok := inner.X.(*ast.Ident); ok && names[id.Name] {
						report(x.Pos(), "touches the store lock")
					}
				}
			case *ast.CallExpr:
				switch fn := x.Fun.(type) {
				case *ast.SelectorExpr:
					if id, ok := fn.X.(*ast.Ident); ok && names[id.Name] {
						if m, ok := methods[fn.Sel.Name]; ok && !exported[fn.Sel.Name] {
							visit(m, root)
						}
					}
				case *ast.Ident:
					if f, ok := free[fn.Name]; ok {
						visit(f, root)
					}
				}
			}
			return true
		})
	}
	for _, r := range roots {
		visit(r, r.name)
	}

	res := lockCheckResult{Roots: len(roots)}
	for v := range found {
		res.Violations = append(res.Violations, v)
	}
	sort.Strings(res.Violations)
	return res
}

// TestNoReentrantLock checks that code running with the store lock held never
// calls an exported MemStore method or touches the lock, since the RWMutex is
// not reentrant. See checkReentrantLock for what counts as such code.
func TestNoReentrantLock(t *testing.T) {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(fi fs.FileInfo) bool {
		return !strings.HasSuffix(fi.Name(), "_test.go")
	}, 0)
	require.NoError(t, err)
	require.Contains(t, pkgs, "memstore")

	var files []*ast.File
	for _, f := range pkgs["memstore"].Files {
		files = append(files, f)
	}
	res := checkReentrantLock(fset, files)
	require.NotZero(t, res.Roots)
	for _, v := range res.Violations {
		t.Error(v)
	}
}

// TestNoReentrantLockDetectsViolations makes sure the lint can fail.
func TestNoReentrantLockDetectsViolations(t *testing.T) {
	const src = `package memstore

import "sync"

type MemStore struct{ lock sync.RWMutex }

func (s *MemStore) SetPost() {}

// direct call
func (s *MemStore) directLocked() { s.SetPost() }

// transitive through an unexported helper
func (s *MemStore) transitiveLocked() { s.helper() }
func (s *MemStore) helper()           { s.SetPost() }

// method value
func (s *MemStore) valueLocked() { f := s.SetPost; f() }

// free reducer function taking the lock
func reduceFree(s *MemStore, a int) { s.lock.Lock() }

// reducer closure using an alias
var closure = func(s *MemStore, a int) {
	st := s
	st.SetPost()
}

// clean code must not be flagged
func (s *MemStore) cleanLocked()      { s.clean() }
func (s *MemStore) clean()            {}
func cleanReducer(s *MemStore, a int) { s.clean() }
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "violations.go", src, 0)
	require.NoError(t, err)

	res := checkReentrantLock(fset, []*ast.File{f})
	joined := strings.Join(res.Violations, "\n")
	require.Len(t, res.Violations, 5, joined)
	for _, want := range []string{
		"directLocked uses the exported method SetPost",
		"(reached from transitiveLocked)",
		"valueLocked uses the exported method SetPost",
		"reduceFree touches the store lock",
		"uses the exported method SetPost",
	} {
		require.Contains(t, joined, want)
	}
	require.NotContains(t, joined, "clean")
}
