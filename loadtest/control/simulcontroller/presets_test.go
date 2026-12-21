// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See License.txt for license information.

package simulcontroller

import (
	"path/filepath"
	"testing"

	"github.com/mattermost/mattermost-load-test-ng/defaults"
	"github.com/stretchr/testify/require"
)

// presetShares returns the share of the picks of each action under a preset,
// for the newest server.
func presetShares(t *testing.T, file string) map[string]float64 {
	t.Helper()

	pinAgentsLoadtestEnv(t)
	config, err := ReadConfig(filepath.Join("..", "..", "..", "config", "presets", file))
	require.NoError(t, err)
	require.NoError(t, defaults.Validate(config))

	infos, err := ListActions(config, AnyServerVersion)
	require.NoError(t, err)

	shares := map[string]float64{}
	for _, info := range infos {
		shares[info.Name] = info.Share
	}
	return shares
}

func TestPresetsAreValid(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "..", "config", "presets", "*.json"))
	require.NoError(t, err)
	require.NotEmpty(t, files)

	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			shares := presetShares(t, filepath.Base(file))

			var total float64
			for _, share := range shares {
				total += share
			}
			require.InDelta(t, 100, total, 0.001)
		})
	}
}

func TestPresetsDoWhatTheyName(t *testing.T) {
	t.Run("chat-core is only about chatting", func(t *testing.T) {
		shares := presetShares(t, "chat-core.json")
		require.Positive(t, shares["core:CreatePost"])
		require.Zero(t, shares["core:FullReload"])
		require.Zero(t, shares["core:AddChannelBookmark"])
	})

	t.Run("read-heavy posts less and reads more than the default", func(t *testing.T) {
		pinAgentsLoadtestEnv(t)
		infos, err := ListActions(&Config{}, AnyServerVersion)
		require.NoError(t, err)
		base := map[string]float64{}
		for _, info := range infos {
			base[info.Name] = info.Share
		}

		shares := presetShares(t, "read-heavy.json")
		require.Less(t, shares["core:CreatePost"], base["core:CreatePost"])
		require.Greater(t, shares["core:SwitchChannel"], base["core:SwitchChannel"])
		require.Zero(t, shares["core:EditPost"])
	})

	t.Run("threads-heavy is led by threads", func(t *testing.T) {
		shares := presetShares(t, "threads-heavy.json")
		require.Greater(t, shares["core:ViewGlobalThreads"], shares["core:CreatePost"])
		require.Zero(t, shares["core:SearchPosts"])
	})

	t.Run("the plugin presets turn the plugin on and leave the core as it is", func(t *testing.T) {
		pinAgentsLoadtestEnv(t)
		agents := presetShares(t, "agents.json")
		require.Positive(t, agents["mattermost-ai:AskAgentDM"])
		require.Positive(t, agents["core:CreatePost"])

		playbooks := presetShares(t, "playbooks.json")
		require.Positive(t, playbooks["playbooks:OpenRHS"])
		require.Positive(t, playbooks["core:CreatePost"])
	})
}
