// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package cluster

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	client "github.com/mattermost/mattermost-load-test-ng/api/client/agent"
	"github.com/mattermost/mattermost-load-test-ng/loadtest"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/control/simplecontroller"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/control/simulcontroller"
	"github.com/stretchr/testify/require"
)

// fakeAgent returns an agent client that talks to a server that records the
// body of the request to create the agent.
func fakeAgent(t *testing.T) (*client.Agent, chan []byte) {
	t.Helper()

	bodies := make(chan []byte, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var raw json.RawMessage
		require.NoError(t, json.NewDecoder(r.Body).Decode(&raw))
		bodies <- raw
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"status":{}}`))
	}))
	t.Cleanup(server.Close)

	agent, err := client.New("agent0", server.URL, nil)
	require.NoError(t, err)
	return agent, bodies
}

func TestCreateAgentSendsTheControllerConfig(t *testing.T) {
	var ltConfig loadtest.Config
	ltConfig.UserControllerConfiguration.Type = loadtest.UserControllerSimulative

	t.Run("the configuration of the cluster reaches the agent", func(t *testing.T) {
		agent, bodies := fakeAgent(t)

		ucConfig := &simulcontroller.Config{
			MinIdleTimeMs: 10,
			AvgIdleTimeMs: 100,
			Disable:       []string{"core:FullReload"},
			Weights:       map[string]float64{"core:CreatePost": 8},
		}
		require.NoError(t, createAgent(agent, ltConfig, ControllerConfigs{Simul: ucConfig}))

		var sent struct{ SimulControllerConfig *simulcontroller.Config }
		require.NoError(t, json.Unmarshal(<-bodies, &sent))
		require.Equal(t, ucConfig, sent.SimulControllerConfig)
	})

	t.Run("the configuration of another controller type is not sent", func(t *testing.T) {
		agent, bodies := fakeAgent(t)

		other := &simplecontroller.Config{}
		require.NoError(t, createAgent(agent, ltConfig, ControllerConfigs{Simple: other, Simul: &simulcontroller.Config{AvgIdleTimeMs: 100, Weights: map[string]float64{"core:CreatePost": 2}}}))

		var sent struct {
			SimpleControllerConfig *simplecontroller.Config
			SimulControllerConfig  *simulcontroller.Config
		}
		require.NoError(t, json.Unmarshal(<-bodies, &sent))
		require.Nil(t, sent.SimpleControllerConfig)
		require.NotNil(t, sent.SimulControllerConfig)
	})

	t.Run("without a configuration the default file is read, as before", func(t *testing.T) {
		agent, bodies := fakeAgent(t)

		require.NoError(t, createAgent(agent, ltConfig, ControllerConfigs{}))

		var sent struct{ SimulControllerConfig *simulcontroller.Config }
		require.NoError(t, json.Unmarshal(<-bodies, &sent))
		require.NotNil(t, sent.SimulControllerConfig)
		require.Empty(t, sent.SimulControllerConfig.Weights)
	})
}
