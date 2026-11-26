// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package store

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestActionTypesGolden checks that every action type constant is a real webapp
// action type (present in the generated golden file) or a load-test-only type.
func TestActionTypesGolden(t *testing.T) {
	data, err := os.ReadFile("testdata/webapp_action_types.txt")
	require.NoError(t, err)
	golden := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			golden[line] = true
		}
	}
	require.NotEmpty(t, golden)

	file, err := parser.ParseFile(token.NewFileSet(), "action_types.go", nil, 0)
	require.NoError(t, err)

	count := 0
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			vs := spec.(*ast.ValueSpec)
			require.Lenf(t, vs.Values, len(vs.Names), "constant %s needs an explicit value", vs.Names[0].Name)
			for i, name := range vs.Names {
				lit, ok := vs.Values[i].(*ast.BasicLit)
				require.Truef(t, ok, "constant %s must be a string literal", name.Name)
				value, err := strconv.Unquote(lit.Value)
				require.NoError(t, err)
				count++
				if strings.HasPrefix(value, "LT_") {
					continue
				}
				require.Truef(t, golden[value],
					"%s = %q is not a webapp action type. Fix the value, prefix it with LT_ if it is load-test only, "+
						"or regenerate the golden file with scripts/gen_webapp_action_types.sh if the webapp changed.",
					name.Name, value)
			}
		}
	}
	require.NotZero(t, count)
}
