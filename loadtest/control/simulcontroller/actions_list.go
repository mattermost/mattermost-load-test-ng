// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See License.txt for license information.

package simulcontroller

import (
	"fmt"

	"github.com/blang/semver"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/sim"
)

// ActionInfo describes an action of the simulation under a configuration.
type ActionInfo struct {
	// Name is the registered name of the action, such as "core:CreatePost".
	Name string
	// Weight is how often the action is picked relative to the others. It is 0
	// if the action is off, because the selection turns it off or because it
	// needs a newer server.
	Weight float64
	// Share is the percentage of the picks that go to the action.
	Share float64
	// MinServerVersion is the oldest server version the action works with.
	MinServerVersion semver.Version
	// Supported is whether the action works with the server version.
	Supported bool
}

// ListActions returns every action of the simulation, sorted by name, with the
// weight and the share of the picks it gets under the configuration for a
// server of the given version. Use [AnyServerVersion] to leave no action out
// because of its version.
//
// It resolves the selection the way a controller does, so it returns the same
// error if the selection is not valid.
func ListActions(config *Config, serverVersion semver.Version) ([]ActionInfo, error) {
	spawned := spawnPlugins()
	weights, err := sim.NewWeights(selectionOf(config, spawned), serverVersion)
	if err != nil {
		return nil, fmt.Errorf("could not resolve the actions to run: %w", err)
	}

	picked := map[string]sim.Weight{}
	for _, wa := range weights.Actions() {
		picked[wa.Name] = wa.Weight
	}
	share := weights.Share()

	var infos []ActionInfo
	for _, a := range sim.Actions() {
		infos = append(infos, ActionInfo{
			Name:             a.Name,
			Weight:           float64(picked[a.Name]),
			Share:            share[a.Name],
			MinServerVersion: a.MinServerVersion,
			Supported:        a.Supports(serverVersion),
		})
	}
	return infos, nil
}
