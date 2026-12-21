// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See License.txt for license information.

package simulcontroller

import (
	"encoding/json"
	"testing"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/control"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/plugins"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/sim"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/store/memstore"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/user/userentity"
	"github.com/stretchr/testify/require"
)

// resolvedWeights returns the weights the controller picks its actions with,
// by name, for the newest server.
func resolvedWeights(t *testing.T, c *SimulController) map[string]float64 {
	t.Helper()

	w, err := sim.NewWeights(c.selection, maxServerVersion)
	require.NoError(t, err)

	res := map[string]float64{}
	for _, wa := range w.Actions() {
		res[wa.Name] = float64(wa.Weight)
	}
	return res
}

// newControllerFromJSON creates a controller out of a JSON configuration.
func newControllerFromJSON(t *testing.T, cfg string) (*SimulController, error) {
	t.Helper()

	pinAgentsLoadtestEnv(t)

	config, err := ReadConfig("")
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal([]byte(cfg), config))

	store, err := memstore.New(nil)
	require.NoError(t, err)
	user := userentity.New(userentity.Setup{Store: store}, userentity.Config{
		ServerURL:    "http://localhost:8065",
		WebSocketURL: "ws://localhost:8065",
	})

	statusChan := make(chan control.UserStatus)
	t.Cleanup(func() { close(statusChan) })

	return New(1, user, config, statusChan)
}

func TestSelectionOfTheController(t *testing.T) {
	var calls int
	plugin := &fakeSimulPlugin{id: "selplugin", frequency: 0.25, calls: &calls, actions: []string{"One", "Two"}}
	plugins.RegisterController(plugins.TypeSimulController, func() plugins.Controller { return plugin })

	registeredCore := map[string]float64{}

	t.Run("an empty configuration runs the core actions with their registered weights", func(t *testing.T) {
		c, err := newControllerFromJSON(t, `{}`)
		require.NoError(t, err)

		weights := resolvedWeights(t, c)
		for _, wa := range sim.Actions() {
			if wa.Prefix() == corePrefix {
				registeredCore[wa.Name] = float64(wa.Weight)
			}
		}
		require.NotEmpty(t, registeredCore)
		require.Equal(t, registeredCore, weights)
		require.Empty(t, c.plugins)
	})

	t.Run("the old names of the core actions are accepted", func(t *testing.T) {
		c, err := newControllerFromJSON(t, `{
			"Disable": ["FullReload"],
			"Weights": {"CreatePost": 8, "core:SwitchChannel": 0}
		}`)
		require.NoError(t, err)

		weights := resolvedWeights(t, c)
		require.NotContains(t, weights, "core:FullReload")
		require.NotContains(t, weights, "core:SwitchChannel")
		require.Equal(t, 8.0, weights["core:CreatePost"])
		require.Equal(t, registeredCore["core:ViewThread"], weights["core:ViewThread"])
	})

	t.Run("only keeps the actions it names", func(t *testing.T) {
		c, err := newControllerFromJSON(t, `{"Only": ["core:CreatePost", "UnreadCheck"]}`)
		require.NoError(t, err)
		require.Equal(t, map[string]float64{"core:CreatePost": 1, "core:UnreadCheck": 1}, resolvedWeights(t, c))
	})

	t.Run("a plugin that is selected is used, and it is not if it is not", func(t *testing.T) {
		c, err := newControllerFromJSON(t, `{"Enable": ["selplugin:*"]}`)
		require.NoError(t, err)
		weights := resolvedWeights(t, c)
		require.Equal(t, 1.0, weights["selplugin:One"])
		require.Equal(t, 1.0, weights["selplugin:Two"])
		require.Len(t, c.plugins, 1)
		require.Contains(t, c.actionMap, "selplugin:One")

		c, err = newControllerFromJSON(t, `{"Weights": {"selplugin:Two": 3}}`)
		require.NoError(t, err)
		weights = resolvedWeights(t, c)
		require.NotContains(t, weights, "selplugin:One")
		require.Equal(t, 3.0, weights["selplugin:Two"])
		require.Len(t, c.plugins, 1)

		c, err = newControllerFromJSON(t, `{}`)
		require.NoError(t, err)
		require.NotContains(t, resolvedWeights(t, c), "selplugin:One")
		require.Empty(t, c.plugins)
		require.NotContains(t, c.actionMap, "selplugin:One")
	})

	t.Run("EnabledPlugins enables the actions of the plugin with its frequency", func(t *testing.T) {
		c, err := newControllerFromJSON(t, `{"EnabledPlugins": ["selplugin"]}`)
		require.NoError(t, err)
		weights := resolvedWeights(t, c)
		require.Equal(t, 0.25, weights["selplugin:One"])
		require.Equal(t, 0.25, weights["selplugin:Two"])
		require.Equal(t, registeredCore, withoutPlugins(weights))
	})

	t.Run("the selection wins over the frequency of the plugin", func(t *testing.T) {
		c, err := newControllerFromJSON(t, `{
			"EnabledPlugins": ["selplugin"],
			"Weights": {"selplugin:One": 2},
			"Disable": ["selplugin:Two"]
		}`)
		require.NoError(t, err)
		weights := resolvedWeights(t, c)
		require.Equal(t, 2.0, weights["selplugin:One"])
		require.NotContains(t, weights, "selplugin:Two")

		c, err = newControllerFromJSON(t, `{"EnabledPlugins": ["selplugin"], "Weights": {"selplugin:*": 5}}`)
		require.NoError(t, err)
		weights = resolvedWeights(t, c)
		require.Equal(t, 5.0, weights["selplugin:One"])
		require.Equal(t, 5.0, weights["selplugin:Two"])
	})

	t.Run("a plugin that registers no action is ignored", func(t *testing.T) {
		c, err := newControllerFromJSON(t, `{"EnabledPlugins": ["not-a-plugin"]}`)
		require.NoError(t, err)
		require.Equal(t, registeredCore, resolvedWeights(t, c))
	})

	t.Run("an invalid selection does not create the controller", func(t *testing.T) {
		for cfg, msg := range map[string]string{
			`{"Only": ["core:Nope"]}`:                                          `invalid Only: unknown action "core:Nope"`,
			`{"Enable": ["nothing:*"]}`:                                        `invalid Enable: "nothing:*" does not match any action`,
			`{"Disable": ["Nope"]}`:                                            `invalid Disable: unknown action "core:Nope"`,
			`{"Weights": {"core:CreatePost": -1}}`:                             `invalid Weights: "core:CreatePost": invalid weight -1`,
			`{"Only": ["core:FullReload"], "Weights": {"core:FullReload": 0}}`: "the selection leaves no action to pick",
		} {
			c, err := newControllerFromJSON(t, cfg)
			require.ErrorContains(t, err, msg, cfg)
			require.Nil(t, c)
		}
	})
}

// withoutPlugins returns the weights of the core actions.
func withoutPlugins(weights map[string]float64) map[string]float64 {
	core := map[string]float64{}
	for name, w := range weights {
		if sim.PrefixOf(name) == corePrefix {
			core[name] = w
		}
	}
	return core
}
