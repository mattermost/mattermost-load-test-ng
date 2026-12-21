// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See License.txt for license information.

package simulcontroller

import (
	"encoding/json"
	"sync"

	"github.com/blang/semver"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/sim"
	"github.com/mattermost/mattermost/server/public/shared/mlog"
)

// loggedWeights holds the keys of the weights that have already been logged by
// this process.
var loggedWeights sync.Map

// logWeights logs the actions that the simulated users pick from, with their
// weight and the share of the picks each one gets, so that the log of every
// agent records the mix its test ran with.
//
// All the simulated users of an agent resolve the same weights, so they are
// logged once, when the first user starts, and not once per user.
func logWeights(sel sim.Selection, serverVersion semver.Version, w *sim.Weights) {
	key, err := json.Marshal(struct {
		Selection sim.Selection
		Version   string
	}{sel, serverVersion.String()})
	if err != nil {
		mlog.Warn("Could not encode the selection of actions", mlog.Err(err))
		return
	}
	if _, logged := loggedWeights.LoadOrStore(string(key), true); logged {
		return
	}

	mlog.Info("Resolved the actions of the simulation",
		mlog.String("server_version", serverVersion.String()),
		mlog.Any("only", sel.Only),
		mlog.Any("enable", sel.Enable),
		mlog.Any("disable", sel.Disable),
		mlog.Any("weights", sel.Weights),
		mlog.Int("num_actions", len(w.Actions())))

	share := w.Share()
	for _, wa := range w.Actions() {
		mlog.Info("Simulation action",
			mlog.String("action", wa.Name),
			mlog.Float("weight", float64(wa.Weight)),
			mlog.Float("share_percent", share[wa.Name]))
	}
}
