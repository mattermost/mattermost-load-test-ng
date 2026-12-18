// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See License.txt for license information.

package simulcontroller

import (
	"context"
	"testing"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/sim"
	"github.com/stretchr/testify/require"
)

func TestCoreActionsAreRegistered(t *testing.T) {
	var core []string
	for _, a := range sim.Actions() {
		if a.Prefix() == corePrefix {
			core = append(core, a.Name)
			require.NotZero(t, a.MinServerVersion, "%s must set MinServerVersion", a.Name)
			require.NotNil(t, a.Run, "%s must have a Run function", a.Name)
		}
	}
	require.NotEmpty(t, core)
}

func TestCoreActionsRunWithTheControllerFromTheContext(t *testing.T) {
	c, statusChan := newController(t)
	close(statusChan) // not used

	a, ok := sim.LookupAction("core:SearchUsers")
	require.True(t, ok)

	t.Run("methods need a controller in the context", func(t *testing.T) {
		m, ok := sim.LookupAction("core:SwitchChannel")
		require.True(t, ok)
		res := m.Run(context.Background(), c.user)
		require.ErrorIs(t, res.Err, errNoController)
	})

	t.Run("the user must be a user.User", func(t *testing.T) {
		res := a.Run(c.ctx, "not a user")
		require.Error(t, res.Err)
	})

	t.Run("the controller is found in the context", func(t *testing.T) {
		require.Same(t, c, controllerFrom(c.ctx))
		require.Nil(t, controllerFrom(context.Background()))
	})
}

func TestActionListFromTheRegisteredWeights(t *testing.T) {
	c, statusChan := newController(t)
	close(statusChan) // not used

	frequencies := map[string]float64{}
	for _, a := range c.actionList {
		frequencies[a.name] = a.frequency
	}

	// Core actions are picked with the weight they were registered with.
	for _, wa := range sim.Actions() {
		if wa.Prefix() == corePrefix {
			require.Contains(t, frequencies, wa.Name)
			require.Equal(t, float64(wa.Weight), frequencies[wa.Name], wa.Name)
		}
	}

	// The registry and the list of the controller have the same actions,
	// except for the ones of plugins that are not enabled.
	for _, a := range sim.Actions() {
		_, inList := frequencies[a.Name]
		switch {
		case a.Prefix() == corePrefix:
			require.True(t, inList, a.Name)
		case !isAdaptedAction(a.Name):
			require.True(t, inList, a.Name)
		}
	}
}

func TestInjectActionNames(t *testing.T) {
	c, statusChan := newController(t)
	close(statusChan) // not used

	require.NoError(t, c.InjectAction("core:SearchUsers"))
	require.Equal(t, "core:SearchUsers", (<-c.injectedActionChan).name)

	// Actions used to be named without a prefix: the old names of the core
	// actions are still accepted.
	require.NoError(t, c.InjectAction("SearchUsers"))
	require.Equal(t, "core:SearchUsers", (<-c.injectedActionChan).name)

	require.NoError(t, c.InjectAction("Reload"))
	require.Equal(t, "Reload", (<-c.injectedActionChan).name)

	// Unknown actions are ignored, as they always have been.
	require.NoError(t, c.InjectAction("DoesNotExist"))
	require.Empty(t, c.injectedActionChan)
}
