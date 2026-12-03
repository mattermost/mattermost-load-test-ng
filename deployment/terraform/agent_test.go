// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package terraform

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSplitUsers(t *testing.T) {
	lines := []string{"a", "b", "c", "d", "e"}
	assert.Equal(t, [][]string{{"a", "d"}, {"b", "e"}, {"c"}}, splitUsers(lines, 3))
	assert.Equal(t, [][]string{{"a"}, {"b"}, {"c"}, {"d"}, {"e"}, nil}, splitUsers(lines, 6))
	assert.Equal(t, [][]string{nil, nil}, splitUsers(nil, 2))
}
