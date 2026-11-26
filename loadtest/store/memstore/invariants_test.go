// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"strings"
	"testing"
	"unicode"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"
	"github.com/mattermost/mattermost/server/public/model"

	"github.com/stretchr/testify/require"
)

// TestNoReentrantLock checks that code running with the store lock held never
// calls an exported MemStore method or touches the lock, since the RWMutex is
// not reentrant. Such code is every MemStore method whose name ends in
// "Locked" or starts with "reduce".
func TestNoReentrantLock(t *testing.T) {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(fi fs.FileInfo) bool {
		return !strings.HasSuffix(fi.Name(), "_test.go")
	}, 0)
	require.NoError(t, err)
	require.Contains(t, pkgs, "memstore")

	type method struct {
		decl *ast.FuncDecl
		recv string
	}
	var methods []method
	exported := map[string]bool{}
	for _, f := range pkgs["memstore"].Files {
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Recv == nil || len(fd.Recv.List) != 1 {
				continue
			}
			star, ok := fd.Recv.List[0].Type.(*ast.StarExpr)
			if !ok {
				continue
			}
			if id, ok := star.X.(*ast.Ident); !ok || id.Name != "MemStore" {
				continue
			}
			recv := "_"
			if names := fd.Recv.List[0].Names; len(names) == 1 {
				recv = names[0].Name
			}
			methods = append(methods, method{fd, recv})
			if unicode.IsUpper(rune(fd.Name.Name[0])) {
				exported[fd.Name.Name] = true
			}
		}
	}
	require.NotEmpty(t, methods)

	var checked int
	for _, m := range methods {
		name := m.decl.Name.Name
		if !strings.HasSuffix(name, "Locked") && !strings.HasPrefix(name, "reduce") {
			continue
		}
		checked++
		ast.Inspect(m.decl.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pos := fset.Position(call.Pos())
			// s.Exported(...)
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == m.recv && exported[sel.Sel.Name] {
				t.Errorf("%s: %s calls the exported method %s while holding the lock", pos, name, sel.Sel.Name)
			}
			// s.lock.Lock(), s.lock.RUnlock(), ...
			if inner, ok := sel.X.(*ast.SelectorExpr); ok {
				if id, ok := inner.X.(*ast.Ident); ok && id.Name == m.recv && inner.Sel.Name == "lock" {
					t.Errorf("%s: %s touches the store lock", pos, name)
				}
			}
			return true
		})
	}
	require.NotZero(t, checked)
}

// TestMemoryBounds applies far more events than the configured limits and
// checks that every bounded container stays within its capacity.
func TestMemoryBounds(t *testing.T) {
	const events = 100000

	cfg := &Config{
		MaxStoredPosts:          50,
		MaxStoredUsers:          40,
		MaxStoredChannelMembers: 30,
		MaxStoredStatuses:       20,
		MaxStoredThreads:        10,
		MaxStoredReactions:      15,
	}
	s, err := New(cfg)
	require.NoError(t, err)

	for i := 0; i < events; i++ {
		id := fmt.Sprintf("%d", i)
		require.NoError(t, s.SetPost(&model.Post{Id: id, ChannelId: "ch"}))
		require.NoError(t, s.SetUsers([]*model.User{{Id: id}}))
		require.NoError(t, s.SetStatus(id, &model.Status{UserId: id}))
		require.NoError(t, s.SetChannelMember("ch", &model.ChannelMember{ChannelId: "ch", UserId: id}))
		require.NoError(t, s.SetThread(&store.ThreadResponseWrapped{ThreadResponse: model.ThreadResponse{PostId: id}}))
		require.NoError(t, s.SetReaction(&model.Reaction{PostId: fmt.Sprintf("%d", i%7), UserId: id, EmojiName: "smile"}))
	}

	s.lock.RLock()
	defer s.lock.RUnlock()
	require.Equal(t, cfg.MaxStoredPosts, s.posts.byId.len())
	require.Equal(t, cfg.MaxStoredUsers, s.users.profiles.len())
	require.Equal(t, cfg.MaxStoredStatuses, s.users.statuses.len())
	require.Equal(t, cfg.MaxStoredChannelMembers, s.channels.members.len())
	require.Equal(t, cfg.MaxStoredThreads, s.threads.byId.len())
	require.Equal(t, cfg.MaxStoredReactions, s.reactions.byKey.len())

	// The per-post index of reactions must agree with the ring.
	var indexed int
	for _, keys := range s.reactions.byPost {
		indexed += len(keys)
	}
	require.Equal(t, cfg.MaxStoredReactions, indexed)
}
