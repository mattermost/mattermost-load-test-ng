// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See License.txt for license information.

package simulcontroller

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/blang/semver"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/control"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/plugins"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/sim"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/user"
	"github.com/stretchr/testify/require"
)

// fakeSimulPlugin is a plugin with a single action.
type fakeSimulPlugin struct {
	id        string
	frequency float64
	calls     *int
	actions   []string
}

func (p *fakeSimulPlugin) PluginId() string                 { return p.id }
func (p *fakeSimulPlugin) MinServerVersion() semver.Version { return semver.MustParse("12.1.0") }
func (p *fakeSimulPlugin) ClearUserData()                   {}
func (p *fakeSimulPlugin) RunHook(plugins.HookType, user.User, any) error {
	return nil
}

func (p *fakeSimulPlugin) Actions() []plugins.PluginAction {
	var actions []plugins.PluginAction
	for _, name := range p.actions {
		actions = append(actions, plugins.PluginAction{
			Name:      name,
			Frequency: p.frequency,
			Run: func(user.User) control.UserActionResponse {
				*p.calls++
				return control.UserActionResponse{Info: "ran " + name, Err: errors.New("boom")}
			},
		})
	}
	return actions
}

// newAdapterController returns a controller that has the given plugin
// instances, with their actions registered the way the adapter does.
func newAdapterController(t *testing.T, instances ...plugins.SimulController) *SimulController {
	t.Helper()

	c, statusChan := newController(t)
	close(statusChan) // not used
	c.plugins = instances
	registerPluginActions(c.plugins)
	c.pluginActions = collectPluginActions(c.plugins)
	return c
}

func TestRegisterPluginActions(t *testing.T) {
	var calls int
	first := &fakeSimulPlugin{id: "adapterreg", frequency: 2.5, calls: &calls, actions: []string{"One", "Two"}}
	second := &fakeSimulPlugin{id: "adapterreg", frequency: 9, calls: &calls, actions: []string{"One"}}

	newAdapterController(t, first)

	t.Run("actions are registered with the plugin ID as prefix and off", func(t *testing.T) {
		wa, ok := sim.LookupAction("adapterreg:One")
		require.True(t, ok)
		require.Equal(t, "adapterreg", wa.Prefix())
		require.Equal(t, semver.MustParse("12.1.0"), wa.MinServerVersion)
		require.Equal(t, sim.Weight(0), wa.Weight)

		_, ok = sim.LookupAction("adapterreg:Two")
		require.True(t, ok)
	})

	t.Run("only the actions registered by the adapter are adapted", func(t *testing.T) {
		require.True(t, isAdaptedAction("adapterreg:One"))
		require.False(t, isAdaptedAction(corePrefix+".SwitchChannel"))
		require.False(t, isAdaptedAction("adapterreg:Unknown"))
	})

	t.Run("registering again does not duplicate actions", func(t *testing.T) {
		before := len(sim.Actions())
		registerPluginActions([]plugins.SimulController{second})
		require.Len(t, sim.Actions(), before)

		wa, _ := sim.LookupAction("adapterreg:One")
		require.Equal(t, sim.Weight(0), wa.Weight)
	})

	t.Run("actions with an invalid frequency are not registered", func(t *testing.T) {
		invalid := &fakeSimulPlugin{id: "adapterinvalid", frequency: -1, calls: &calls, actions: []string{"One"}}
		newAdapterController(t, invalid)

		_, ok := sim.LookupAction("adapterinvalid:One")
		require.False(t, ok)
		require.False(t, isAdaptedAction("adapterinvalid:One"))
	})

	t.Run("the prefix of a plugin whose ID has dots is the whole ID", func(t *testing.T) {
		dotted := &fakeSimulPlugin{id: "com.adapter.dotted", frequency: 3, calls: &calls, actions: []string{"One"}}
		newAdapterController(t, dotted)

		wa, ok := sim.LookupAction("com.adapter.dotted:One")
		require.True(t, ok)
		require.Equal(t, "com.adapter.dotted", wa.Prefix())
		require.True(t, isAdaptedAction("com.adapter.dotted:One"))
	})
}

func TestCollectPluginActions(t *testing.T) {
	var calls int
	one := &fakeSimulPlugin{id: "adaptercollect", frequency: 4, calls: &calls, actions: []string{"One"}}
	two := &fakeSimulPlugin{id: "adaptercollecttwo", frequency: 6, calls: &calls, actions: []string{"One", "Two"}}

	collected := collectPluginActions([]plugins.SimulController{one, two})
	require.Len(t, collected, 3)
	require.Equal(t, 4.0, collected["adaptercollect:One"].frequency)
	require.Equal(t, 6.0, collected["adaptercollecttwo:Two"].frequency)
	require.Empty(t, collectPluginActions(nil))
}

func TestRunPluginAction(t *testing.T) {
	var calls int
	plugin := &fakeSimulPlugin{id: "adapterrun", frequency: 1, calls: &calls, actions: []string{"One"}}
	c := newAdapterController(t, plugin)

	wa, ok := sim.LookupAction("adapterrun:One")
	require.True(t, ok)

	t.Run("it runs the action of the plugin instance of the controller", func(t *testing.T) {
		res := wa.Run(c.ctx, c.user)
		require.Equal(t, 1, calls)
		require.Equal(t, "ran One", res.Info)
		require.EqualError(t, res.Err, "boom")
	})

	t.Run("it needs a controller in the context", func(t *testing.T) {
		before := calls
		res := wa.Run(context.Background(), c.user)
		require.ErrorIs(t, res.Err, errNoController)
		require.Equal(t, before, calls)
	})

	t.Run("it fails if the plugin is not enabled in the controller", func(t *testing.T) {
		other := newAdapterController(t)
		before := calls
		res := wa.Run(other.ctx, other.user)
		require.Error(t, res.Err)
		require.ErrorContains(t, res.Err, "adapterrun:One")
		require.Equal(t, before, calls)
	})

	t.Run("the user must be a user.User", func(t *testing.T) {
		before := calls
		res := wa.Run(c.ctx, "not a user")
		require.Error(t, res.Err)
		require.Equal(t, before, calls)
	})
}

func TestPluginActionsAdapter(t *testing.T) {
	var calls int
	enabled := &fakeSimulPlugin{id: "adapterenabled", frequency: 2.5, calls: &calls, actions: []string{"One", "Two"}}
	plugins.RegisterController(plugins.TypeSimulController, func() plugins.Controller { return enabled })
	other := &fakeSimulPlugin{id: "adapterdisabled", frequency: 7, calls: &calls, actions: []string{"Three"}}
	plugins.RegisterController(plugins.TypeSimulController, func() plugins.Controller { return other })

	pinAgentsLoadtestEnv(t)
	config, err := ReadConfig("../../../config/simulcontroller.sample.json")
	require.NoError(t, err)
	config.EnabledPlugins = append(config.EnabledPlugins, "adapterenabled")

	c, statusChan := newControllerWithConfig(t, config)
	close(statusChan) // not used

	t.Run("actions are registered with the plugin ID as prefix", func(t *testing.T) {
		a, ok := sim.LookupAction("adapterenabled:One")
		require.True(t, ok)
		require.Equal(t, "adapterenabled", a.Prefix())
		require.Equal(t, semver.MustParse("12.1.0"), a.MinServerVersion)
		require.True(t, isAdaptedAction("adapterenabled:One"))
		require.False(t, isAdaptedAction(corePrefix+".SwitchChannel"))

		// The actions of all the plugins are registered, so that they can be
		// selected by name, and they are off.
		wa, ok := sim.LookupAction("adapterdisabled:Three")
		require.True(t, ok)
		require.Equal(t, sim.Weight(0), wa.Weight)
	})

	t.Run("the list only has the actions of the plugins in use, and they get the weight of the plugin", func(t *testing.T) {
		byName := map[string]userAction{}
		for _, a := range c.actionList {
			byName[a.name] = a
		}
		require.Contains(t, byName, "adapterenabled:One")
		require.Contains(t, byName, "adapterenabled:Two")
		require.NotContains(t, byName, "adapterdisabled:Three")
		require.Equal(t, 2.5, resolvedWeights(t, c)["adapterenabled:One"])
		require.NotContains(t, resolvedWeights(t, c), "adapterdisabled:Three")
		require.Equal(t, 1, countPrefix(c.actionList, "playbooks:"), "other plugins are listed too")
	})

	t.Run("registering again does not duplicate actions", func(t *testing.T) {
		before := len(sim.Actions())
		registerPluginActions(c.plugins)
		require.Len(t, sim.Actions(), before)
	})

	t.Run("running the action runs the one of the controller's plugin instance", func(t *testing.T) {
		before := calls
		a := c.actionMap["adapterenabled:Two"]
		resp := a.run(c.user)
		require.Equal(t, before+1, calls)
		require.Equal(t, "ran Two", resp.Info)
		require.EqualError(t, resp.Err, "boom")
	})

	t.Run("injection accepts the prefixed names of plugin actions", func(t *testing.T) {
		require.NoError(t, c.InjectAction("adapterenabled:One"))
		require.Equal(t, "adapterenabled:One", (<-c.injectedActionChan).name)
	})
}

func countPrefix(actions []userAction, prefix string) int {
	var n int
	for _, a := range actions {
		if strings.HasPrefix(a.name, prefix) {
			n++
		}
	}
	return n
}

// TestPluginActionsAdapterDottedPluginID checks that plugins whose ID has dots
// are handled as plugins, and that their whole ID is the prefix of their
// actions.
func TestPluginActionsAdapterDottedPluginID(t *testing.T) {
	var calls int
	dotted := &fakeSimulPlugin{id: "com.adapter.dotted", frequency: 3, calls: &calls, actions: []string{"One"}}
	plugins.RegisterController(plugins.TypeSimulController, func() plugins.Controller { return dotted })

	pinAgentsLoadtestEnv(t)
	config, err := ReadConfig("../../../config/simulcontroller.sample.json")
	require.NoError(t, err)

	// A controller that does not enable the plugin must not list its actions,
	// not even after another controller has registered them.
	enabledConfig := *config
	enabledConfig.EnabledPlugins = append(slices.Clone(config.EnabledPlugins), "com.adapter.dotted")
	enabled, enabledStatus := newControllerWithConfig(t, &enabledConfig)
	close(enabledStatus) // not used
	require.True(t, isAdaptedAction("com.adapter.dotted:One"))
	require.Equal(t, 3.0, resolvedWeights(t, enabled)["com.adapter.dotted:One"])

	other, otherStatus := newControllerWithConfig(t, config)
	close(otherStatus) // not used
	require.NotContains(t, other.actionMap, "com.adapter.dotted:One")
}
