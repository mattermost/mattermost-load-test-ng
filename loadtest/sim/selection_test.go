// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See License.txt for license information.

package sim

import (
	"math"
	"testing"

	"github.com/blang/semver"
	"github.com/stretchr/testify/require"
)

var testServerVersion = semver.MustParse("10.0.0")

// newSelectionRegistry returns a registry with a few core actions, one that
// is off, one that needs a new server and the actions of a plugin, which are
// off.
func newSelectionRegistry() *Registry {
	r := NewRegistry()
	r.Register(testAction("core:A", "1.0.0"), 4)
	r.Register(testAction("core:B", "1.0.0"), 2)
	r.Register(testAction("core:C", "1.0.0"), 0)
	r.Register(testAction("core:New", "11.0.0"), 1)
	r.Register(testAction("plug:One", "1.0.0"), 0)
	r.Register(testAction("plug:Two", "1.0.0"), 0)
	return r
}

func weightsOf(t *testing.T, r *Registry, sel Selection) map[string]float64 {
	t.Helper()

	w, err := r.NewWeights(sel, testServerVersion)
	require.NoError(t, err)

	res := map[string]float64{}
	for _, wa := range w.Actions() {
		res[wa.Name] = float64(wa.Weight)
	}
	return res
}

func TestNewWeights(t *testing.T) {
	r := newSelectionRegistry()

	testCases := []struct {
		name     string
		sel      Selection
		expected map[string]float64
	}{
		{
			name:     "an empty selection is the registered weights, without the actions that need a newer server",
			sel:      Selection{},
			expected: map[string]float64{"core:A": 4, "core:B": 2},
		},
		{
			name:     "only keeps the actions it matches",
			sel:      Selection{Only: []string{"core:B", "plug:*"}},
			expected: map[string]float64{"core:B": 2},
		},
		{
			name:     "enable turns on the actions that are off with the default weight",
			sel:      Selection{Enable: []string{"plug:*", "core:C"}},
			expected: map[string]float64{"core:A": 4, "core:B": 2, "core:C": 1, "plug:One": 1, "plug:Two": 1},
		},
		{
			name:     "enable does not change an action that is on",
			sel:      Selection{Enable: []string{"core:*"}},
			expected: map[string]float64{"core:A": 4, "core:B": 2, "core:C": 1},
		},
		{
			name:     "enable brings back what only left out, with its weight",
			sel:      Selection{Only: []string{"core:A"}, Enable: []string{"core:B"}},
			expected: map[string]float64{"core:A": 4, "core:B": 2},
		},
		{
			name:     "disable turns actions off",
			sel:      Selection{Disable: []string{"core:A"}},
			expected: map[string]float64{"core:B": 2},
		},
		{
			name:     "disable wins over enable",
			sel:      Selection{Enable: []string{"plug:*"}, Disable: []string{"plug:Two"}},
			expected: map[string]float64{"core:A": 4, "core:B": 2, "plug:One": 1},
		},
		{
			name:     "weights set the weight and turn the action on",
			sel:      Selection{Weights: map[string]float64{"core:A": 8, "plug:One": 3}},
			expected: map[string]float64{"core:A": 8, "core:B": 2, "plug:One": 3},
		},
		{
			name:     "weights win over only and disable",
			sel:      Selection{Only: []string{"core:A"}, Disable: []string{"core:A"}, Weights: map[string]float64{"core:A": 5, "core:B": 1}},
			expected: map[string]float64{"core:A": 5, "core:B": 1},
		},
		{
			name:     "a weight of 0 turns the action off",
			sel:      Selection{Weights: map[string]float64{"core:A": 0}},
			expected: map[string]float64{"core:B": 2},
		},
		{
			name:     "a prefix sets the weight of all its actions",
			sel:      Selection{Weights: map[string]float64{"plug:*": 3}},
			expected: map[string]float64{"core:A": 4, "core:B": 2, "plug:One": 3, "plug:Two": 3},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.expected, weightsOf(t, r, tc.sel))
		})
	}
}

func TestNewWeightsPrecedence(t *testing.T) {
	r := newSelectionRegistry()

	t.Run("exact names win over prefixes, and longer prefixes over shorter", func(t *testing.T) {
		got := weightsOf(t, r, Selection{Weights: map[string]float64{
			"*":        7,
			"core:*":   5,
			"core:B":   1,
			"plug:*":   3,
			"plug:One": 2,
		}})
		require.Equal(t, map[string]float64{
			"core:A":   5,
			"core:B":   1,
			"core:C":   5,
			"plug:One": 2,
			"plug:Two": 3,
		}, got)
	})

	t.Run("the whole selection is applied in order", func(t *testing.T) {
		got := weightsOf(t, r, Selection{
			Only:    []string{"core:*"},
			Enable:  []string{"plug:*", "core:C"},
			Disable: []string{"core:A", "plug:Two"},
			Weights: map[string]float64{"core:B": 6, "plug:One": 0.5},
		})
		// plug:One is on because Weights gives it a weight, and plug:Two is
		// off because nothing turned it on.
		require.Equal(t, map[string]float64{"core:B": 6, "core:C": 1, "plug:One": 0.5}, got)
	})

	t.Run("the server version leaves out actions", func(t *testing.T) {
		w, err := r.NewWeights(Selection{Weights: map[string]float64{"core:New": 9}}, semver.MustParse("11.0.0"))
		require.NoError(t, err)
		require.Contains(t, weightsByName(w), "core:New")

		w, err = r.NewWeights(Selection{Weights: map[string]float64{"core:New": 9}}, testServerVersion)
		require.NoError(t, err)
		require.NotContains(t, weightsByName(w), "core:New")
	})

	t.Run("the registry is not changed", func(t *testing.T) {
		_, err := r.NewWeights(Selection{Only: []string{"core:A"}, Weights: map[string]float64{"plug:One": 3}}, testServerVersion)
		require.NoError(t, err)
		wa, ok := r.LookupAction("plug:One")
		require.True(t, ok)
		require.Equal(t, Weight(0), wa.Weight)
	})
}

func weightsByName(w *Weights) map[string]Weight {
	res := map[string]Weight{}
	for _, wa := range w.Actions() {
		res[wa.Name] = wa.Weight
	}
	return res
}

func TestNewWeightsErrors(t *testing.T) {
	r := newSelectionRegistry()

	testCases := []struct {
		name string
		sel  Selection
		err  string
	}{
		{"unknown name in Only", Selection{Only: []string{"core:Nope"}}, `invalid Only: unknown action "core:Nope"`},
		{"unknown name in Enable", Selection{Enable: []string{"core:A", "core:Nope"}}, `invalid Enable: unknown action "core:Nope"`},
		{"unknown name in Disable", Selection{Disable: []string{"CreatePost"}}, `invalid Disable: unknown action "CreatePost"`},
		{"unknown name in Weights", Selection{Weights: map[string]float64{"core:Nope": 1}}, `invalid Weights: unknown action "core:Nope"`},
		{"prefix that matches nothing", Selection{Enable: []string{"nothing:*"}}, `invalid Enable: "nothing:*" does not match any action`},
		{"wildcard in the middle", Selection{Only: []string{"co*re:A"}}, `invalid Only: "co*re:A" is not a valid name`},
		{"wildcard without a separator", Selection{Only: []string{"core*"}}, `invalid Only: "core*" is not a valid name`},
		{"negative weight", Selection{Weights: map[string]float64{"core:A": -1}}, `invalid Weights: "core:A": invalid weight -1`},
		{"NaN weight", Selection{Weights: map[string]float64{"core:A": math.NaN()}}, `invalid Weights: "core:A": invalid weight NaN`},
		{"no action left", Selection{Disable: []string{"*"}}, "the selection leaves no action to pick"},
		{"only leaves nothing on", Selection{Only: []string{"core:C"}}, "the selection leaves no action to pick"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			w, err := r.NewWeights(tc.sel, testServerVersion)
			require.ErrorContains(t, err, tc.err)
			require.Nil(t, w)
		})
	}

	t.Run("an empty registry has nothing to pick", func(t *testing.T) {
		_, err := NewRegistry().NewWeights(Selection{}, testServerVersion)
		require.Error(t, err)
	})
}

func TestMatchName(t *testing.T) {
	require.True(t, MatchName("*", "core:A"))
	require.True(t, MatchName("core:*", "core:A"))
	require.True(t, MatchName("core:A", "core:A"))
	require.False(t, MatchName("core:A", "core:AB"))
	require.False(t, MatchName("core:*", "corex:A"))
	require.False(t, MatchName("core:*", "core"))
}

func TestPick(t *testing.T) {
	r := NewRegistry()
	r.Register(testAction("core:A", "1.0.0"), 1)
	r.Register(testAction("core:B", "1.0.0"), 0.25)
	r.Register(testAction("core:C", "1.0.0"), 0.0001)
	r.Register(testAction("core:Off", "1.0.0"), 0)

	w, err := r.NewWeights(Selection{}, testServerVersion)
	require.NoError(t, err)

	t.Run("points of the interval map to actions in proportion to the weights", func(t *testing.T) {
		total := 1.2501
		require.Equal(t, "core:A", w.pickAt(0).Name)
		require.Equal(t, "core:A", w.pickAt(0.99/total).Name)
		require.Equal(t, "core:B", w.pickAt(1.01/total).Name)
		require.Equal(t, "core:B", w.pickAt(1.249/total).Name)
		require.Equal(t, "core:C", w.pickAt(1.25005/total).Name)
		require.Equal(t, "core:C", w.pickAt(1).Name)
	})

	t.Run("the picked mix follows the weights, without rounding them", func(t *testing.T) {
		const picks = 200000
		counts := map[string]int{}
		for range picks {
			counts[w.Pick().Name]++
		}

		require.Zero(t, counts["core:Off"])
		for name, share := range w.Share() {
			got := 100 * float64(counts[name]) / picks
			require.InDelta(t, share, got, 0.5, name)
		}
		// The weight of C is far below the one of A: dividing by the smallest
		// weight and rounding to integers, as the previous picker did, would
		// make a very different mix.
		require.InDelta(t, 79.99, w.Share()["core:A"], 0.01)
	})

	t.Run("weights are read only", func(t *testing.T) {
		actions := w.Actions()
		actions[0].Weight = 100
		require.Equal(t, Weight(1), w.Actions()[0].Weight)
	})
}
