// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See License.txt for license information.

package sim

import (
	"context"
	"math"
	"sync"
	"testing"

	"github.com/blang/semver"
	"github.com/mattermost/mattermost/server/public/model"
	"github.com/stretchr/testify/require"
)

func testAction(name string, minVersion string) Action {
	return Action{
		Name:             name,
		MinServerVersion: semver.MustParse(minVersion),
		Run: func(_ context.Context, _ User) Result {
			return Result{Info: name}
		},
	}
}

func TestRegisterActions(t *testing.T) {
	t.Run("is sorted by name and allows lookups", func(t *testing.T) {
		r := NewRegistry()
		r.Register(testAction("core:B", "1.0.0"), 1)
		r.Register(testAction("core:A", "1.0.0"), 1)
		r.Register(testAction("other:C", "2.0.0"), 1)

		var names []string
		for _, a := range r.Actions() {
			names = append(names, a.Name)
		}
		require.Equal(t, []string{"core:A", "core:B", "other:C"}, names)
		require.Equal(t, []string{"core", "other"}, r.Prefixes())

		a, ok := r.LookupAction("other:C")
		require.True(t, ok)
		require.Equal(t, "other", a.Prefix())
		require.Equal(t, "other:C", a.Run(context.Background(), nil).Info)

		_, ok = r.LookupAction("other:D")
		require.False(t, ok)
	})

	t.Run("the returned list is a copy", func(t *testing.T) {
		r := NewRegistry()
		r.Register(testAction("core:A", "1.0.0"), 1)
		actions := r.Actions()
		actions[0].Name = "core:Z"
		require.Equal(t, "core:A", r.Actions()[0].Name)
	})

	t.Run("invalid actions panic", func(t *testing.T) {
		noRun := testAction("core:A", "1.0.0")
		noRun.Run = nil
		noVersion := testAction("core:A", "1.0.0")
		noVersion.MinServerVersion = semver.Version{}

		for name, a := range map[string]Action{
			"no prefix":     testAction("A", "1.0.0"),
			"empty prefix":  testAction(":A", "1.0.0"),
			"empty name":    testAction("core:", "1.0.0"),
			"wildcard":      testAction("core:*", "1.0.0"),
			"space":         testAction("core: A", "1.0.0"),
			"no run":        noRun,
			"zero version":  noVersion,
			"empty":         {},
			"only wildcard": testAction("*", "1.0.0"),
		} {
			t.Run(name, func(t *testing.T) {
				require.Panics(t, func() { NewRegistry().Register(a, 1) })
			})
		}
	})

	t.Run("duplicates panic", func(t *testing.T) {
		r := NewRegistry()
		r.Register(testAction("core:A", "1.0.0"), 1)
		require.Panics(t, func() { r.Register(testAction("core:A", "2.0.0"), 1) })
	})

	t.Run("concurrent registrations", func(t *testing.T) {
		r := NewRegistry()
		var wg sync.WaitGroup
		for _, name := range []string{"a:A", "b:B", "c:C", "d:D"} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r.Register(testAction(name, "1.0.0"), 1)
				_ = r.Actions()
			}()
		}
		wg.Wait()
		require.Len(t, r.Actions(), 4)
	})
}

func TestWeights(t *testing.T) {
	newRegistry := func() *Registry {
		r := NewRegistry()
		r.Register(testAction("core:A", "1.0.0"), 1.5)
		r.Register(testAction("core:B", "1.0.0"), 2)
		r.Register(testAction("plug:C", "1.0.0"), 0)
		return r
	}
	weightsOf := func(r *Registry) map[string]Weight {
		weights := map[string]Weight{}
		for _, wa := range r.Actions() {
			weights[wa.Name] = wa.Weight
		}
		return weights
	}

	t.Run("actions weigh what they were registered with, 0 turns an action off", func(t *testing.T) {
		r := newRegistry()
		require.Equal(t, map[string]Weight{"core:A": 1.5, "core:B": 2, "plug:C": 0}, weightsOf(r))

		wa, ok := r.LookupAction("core:A")
		require.True(t, ok)
		require.Equal(t, Weight(1.5), wa.Weight)
	})

	t.Run("actions are listed sorted by name", func(t *testing.T) {
		var names []string
		for _, wa := range newRegistry().Actions() {
			names = append(names, wa.Name)
		}
		require.Equal(t, []string{"core:A", "core:B", "plug:C"}, names)
	})

	t.Run("overrides replace the registered weight, the last one stays", func(t *testing.T) {
		r := newRegistry()
		require.NoError(t, r.OverrideWeights(map[string]Weight{"core:A": 3.5, "plug:C": 4}))
		require.NoError(t, r.OverrideWeights(map[string]Weight{"core:A": 9, "core:B": 0}))
		require.Equal(t, map[string]Weight{"core:A": 9, "core:B": 0, "plug:C": 4}, weightsOf(r))

		wa, ok := r.LookupAction("core:A")
		require.True(t, ok)
		require.Equal(t, Weight(9), wa.Weight)
	})

	t.Run("overriding the weight of an action that is not registered does nothing", func(t *testing.T) {
		r := newRegistry()
		require.NoError(t, r.OverrideWeights(map[string]Weight{"core:Z": 5, "core:A": 3}))
		require.Equal(t, map[string]Weight{"core:A": 3, "core:B": 2, "plug:C": 0}, weightsOf(r))

		// The action is not affected by the override when it is registered later.
		r.Register(testAction("core:Z", "1.0.0"), 1)
		require.Equal(t, Weight(1), weightsOf(r)["core:Z"])
	})

	t.Run("invalid weights panic when registering", func(t *testing.T) {
		for name, w := range map[string]Weight{
			"negative": -1,
			"NaN":      Weight(math.NaN()),
			"infinite": Weight(math.Inf(1)),
		} {
			t.Run(name, func(t *testing.T) {
				require.Panics(t, func() { NewRegistry().Register(testAction("core:A", "1.0.0"), w) })
			})
		}
	})

	t.Run("invalid overrides return an error and change nothing", func(t *testing.T) {
		for name, w := range map[string]Weight{
			"negative": -1,
			"NaN":      Weight(math.NaN()),
			"infinite": Weight(math.Inf(1)),
		} {
			t.Run(name, func(t *testing.T) {
				r := newRegistry()
				err := r.OverrideWeights(map[string]Weight{"core:A": 7, "core:B": w})
				require.Error(t, err)
				require.ErrorContains(t, err, "core:B")
				require.Equal(t, map[string]Weight{"core:A": 1.5, "core:B": 2, "plug:C": 0}, weightsOf(r))
			})
		}
	})
}

func TestSupports(t *testing.T) {
	a := testAction("core:A", "10.5.0")
	require.False(t, a.Supports(semver.MustParse("10.4.9")))
	require.True(t, a.Supports(semver.MustParse("10.5.0")))
	require.True(t, a.Supports(semver.MustParse("11.0.0")))
}

func TestPackageLevelFunctions(t *testing.T) {
	// The shared registry is process-wide and registrations are never removed,
	// so every run registers an action name that nobody else uses.
	name := "simtest:" + model.NewId()

	Register(testAction(name, "1.0.0"), 2)
	require.NoError(t, OverrideWeights(map[string]Weight{name: 4}))

	wa, ok := LookupAction(name)
	require.True(t, ok)
	require.Equal(t, name, wa.Name)
	require.Equal(t, Weight(4), wa.Weight)
	var listed []string
	for _, act := range Actions() {
		listed = append(listed, act.Name)
	}
	require.Contains(t, listed, name)
	require.Contains(t, Prefixes(), "simtest")
}
