// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See License.txt for license information.

package simulcontroller

import (
	"testing"

	"github.com/blang/semver"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/sim"
	"github.com/stretchr/testify/require"
)

func TestLogWeightsOncePerSelection(t *testing.T) {

	sel := sim.Selection{Only: []string{"core:CreatePost"}, Weights: map[string]float64{"core:CreatePost": 3.5}}
	version := semver.MustParse("10.11.0")
	w, err := sim.NewWeights(sel, version)
	require.NoError(t, err)

	key := func() int {
		n := 0
		loggedWeights.Range(func(_, _ any) bool { n++; return true })
		return n
	}

	before := key()
	logWeights(sel, version, w)
	require.Equal(t, before+1, key())

	// The same selection and version are not logged again, for any user.
	logWeights(sel, version, w)
	require.Equal(t, before+1, key())

	// Another selection, or another version, is.
	logWeights(sim.Selection{Only: []string{"core:CreatePost"}}, version, w)
	require.Equal(t, before+2, key())
	logWeights(sel, semver.MustParse("11.0.0"), w)
	require.Equal(t, before+3, key())
}
