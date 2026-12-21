// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See License.txt for license information.

package simulcontroller

import (
	"strings"

	"github.com/mattermost/mattermost-load-test-ng/defaults"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/sim"
)

// Config holds information needed to run a SimulController.
type Config struct {
	// The minium amount of time (in milliseconds) the controlled users
	// will wait between actions.
	MinIdleTimeMs int `default:"1000" validate:"range:[0,]"`
	// The average amount of time (in milliseconds) the controlled users
	// will wait between actions.
	AvgIdleTimeMs int `default:"20000" validate:"range:($MinIdleTimeMs,]"`

	// The percentage of root posts that are marked as urgent
	PercentUrgentPosts float64 `default:"0.001" validate:"range:[0,1]"`
	// The percentage of all posts that are replies
	PercentReplies float64 `default:"0.18" validate:"range:[0,1]"`

	// The actions the simulated users run and how often. The weights start
	// from the ones the actions are registered with, and then Only, Enable,
	// Disable and Weights are applied, in that order. They take exact names
	// ("core:FullReload"), prefixes ("playbooks:*") or "*". All of them are
	// optional: an empty selection runs the core actions with the weights they
	// have always had. See [sim.Selection].

	// Only is an allowlist: if it is not empty, the actions it does not match
	// are off.
	Only []string
	// Enable turns on the actions that are off, such as the ones of a plugin
	// ("playbooks:*"). They take the weight in Weights, or 1 if there is none.
	Enable []string
	// Disable turns actions off.
	Disable []string
	// Weights sets the weight of actions, by exact name or by prefix. It is
	// applied last, and an exact name wins over a prefix. A weight of 0 turns
	// the action off.
	Weights map[string]float64

	// The IDs of the enabled plugins. It is the same as adding "<ID>:*" to
	// Enable, with the weights the plugin gives to its actions, which Weights
	// can override.
	EnabledPlugins []string
}

// Selection returns the selection of actions of the configuration. It does not
// include EnabledPlugins, which the controller adds when it knows the actions
// of the plugins.
//
// Actions used to have no prefix, and the names of the core actions are still
// accepted without it: "CreatePost" is "core:CreatePost".
func (c *Config) Selection() sim.Selection {
	weights := make(map[string]float64, len(c.Weights))
	for name, w := range c.Weights {
		weights[canonicalName(name)] = w
	}

	return sim.Selection{
		Only:    canonicalNames(c.Only),
		Enable:  canonicalNames(c.Enable),
		Disable: canonicalNames(c.Disable),
		Weights: weights,
	}
}

// canonicalName returns the name an action has in the registry for a name that
// can be one of the old, unprefixed names of the core actions.
func canonicalName(name string) string {
	if name == "*" || strings.Contains(name, sim.PrefixSeparator) {
		return name
	}
	return corePrefix + sim.PrefixSeparator + name
}

func canonicalNames(names []string) []string {
	if names == nil {
		return nil
	}
	canonical := make([]string, len(names))
	for i, name := range names {
		canonical[i] = canonicalName(name)
	}
	return canonical
}

// ReadConfig reads the configuration file from the given string. If the string
// is empty, it will return a config with default values.
func ReadConfig(configFilePath string) (*Config, error) {
	var cfg Config

	if err := defaults.ReadFrom(configFilePath, "./config/simulcontroller.json", &cfg); err != nil {
		return nil, err
	}

	return &cfg, nil
}
