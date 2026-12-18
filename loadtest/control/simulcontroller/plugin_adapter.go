// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See License.txt for license information.

package simulcontroller

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/blang/semver"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/control"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/plugins"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/sim"
	"github.com/mattermost/mattermost/server/public/shared/mlog"
)

// This file is a TEMPORARY adapter between the plugins that register
// themselves through the [plugins] package and the [sim] registry. It goes
// away when plugins register their actions with [sim.Register] directly.
//
// Plugin controllers are created per user and their actions are closures bound
// to the instance that holds the per-user state of the plugin. The set of
// actions and their frequency can also depend on the configuration the plugin
// reads when the instance is created. For these reasons, the adapter:
//   - registers a [sim.Action] named "<plugin ID>.<action name>" the first time
//     it sees it. The registered action does not hold any state: it looks the
//     instance up in the controller running it, so it can be shared by all the
//     users.
//   - tracks the registered names and not the IDs: the prefix of a name is the
//     text before its first colon, and a plugin ID is a valid prefix because
//     it cannot have colons.
//   - registers it with the frequency the first instance declares, and leaves
//     the frequency of the action to the plugin, which is the way it is
//     declared today. The controller overlays the frequency of its own
//     instance on the registered weight.

// pluginAction is an action of a plugin, as provided by one plugin instance.
type pluginAction struct {
	run       control.UserAction
	frequency float64
}

var (
	// pluginRegistrationMu serializes the registration of plugin actions, so
	// that checking whether an action is already registered and registering
	// it is atomic.
	pluginRegistrationMu sync.Mutex
	// adaptedActions holds the registered names of the actions that have been
	// registered by the adapter on behalf of a plugin. They are tracked by
	// full name and not by prefix, so that the actions of the adapter are told
	// apart from any other action with the same prefix.
	adaptedActions = map[string]bool{}
)

// isAdaptedAction returns whether the action with the given registered name
// was registered by the adapter on behalf of a plugin.
func isAdaptedAction(name string) bool {
	pluginRegistrationMu.Lock()
	defer pluginRegistrationMu.Unlock()

	return adaptedActions[name]
}

// pluginActionName returns the name under which an action of a plugin is
// registered.
func pluginActionName(pluginID, actionName string) string {
	return pluginID + sim.PrefixSeparator + actionName
}

// collectPluginActions returns the actions provided by the plugin instances,
// indexed by their registered name.
func collectPluginActions(pluginInstances []plugins.SimulController) map[string]pluginAction {
	collected := map[string]pluginAction{}
	for _, p := range pluginInstances {
		for _, a := range p.Actions() {
			collected[pluginActionName(p.PluginId(), a.Name)] = pluginAction{
				run:       a.Run,
				frequency: a.Frequency,
			}
		}
	}
	return collected
}

// registerPluginActions makes sure that the actions of the plugin instances are
// in the [sim] registry.
func registerPluginActions(pluginInstances []plugins.SimulController) {
	pluginRegistrationMu.Lock()
	defer pluginRegistrationMu.Unlock()

	for _, p := range pluginInstances {
		minServerVersion := p.MinServerVersion()
		if minServerVersion.EQ(semver.Version{}) {
			// A plugin that does not set a version can run in any version the
			// load-test supports.
			minServerVersion = control.MinSupportedVersion
		}

		for _, a := range p.Actions() {
			name := pluginActionName(p.PluginId(), a.Name)
			if _, ok := sim.LookupAction(name); ok {
				continue
			}

			action := sim.Action{
				Name:             name,
				MinServerVersion: minServerVersion,
				Run:              runPluginAction(name),
			}
			weight := sim.Weight(a.Frequency)
			if err := errors.Join(action.Validate(), weight.Validate()); err != nil {
				mlog.Error("Ignoring an invalid plugin action", mlog.String("plugin_id", p.PluginId()), mlog.String("action", a.Name), mlog.Err(err))
				continue
			}

			sim.Register(action, weight)
			adaptedActions[name] = true
		}
	}
}

// runPluginAction returns the function to run the plugin action with the given
// name. It runs the action provided by the instance of the plugin that belongs
// to the controller running it.
func runPluginAction(name string) func(ctx context.Context, u sim.User) sim.Result {
	return func(ctx context.Context, u sim.User) sim.Result {
		c := controllerFrom(ctx)
		if c == nil {
			return sim.Result{Err: errNoController}
		}
		action, ok := c.pluginActions[name]
		if !ok {
			return sim.Result{Err: fmt.Errorf("action %q is not provided by any plugin enabled in the controller", name)}
		}
		typed, err := asUser(u)
		if err != nil {
			return sim.Result{Err: err}
		}
		return toResult(action.run(typed))
	}
}
