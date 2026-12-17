// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/mattermost/mattermost-load-test-ng/defaults"
	"github.com/mattermost/mattermost-load-test-ng/deployment"
	"github.com/mattermost/mattermost-load-test-ng/loadtest"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/control"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/control/simplecontroller"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/control/simulcontroller"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/user/userentity"
	"github.com/mattermost/mattermost-load-test-ng/logger"

	"github.com/gavv/httpexpect"
	"github.com/stretchr/testify/require"
)

type requestData struct {
	LoadTestConfig         loadtest.Config
	SimpleControllerConfig *simplecontroller.Config `json:",omitempty"`
	SimulControllerConfig  *simulcontroller.Config  `json:",omitempty"`
}

func setupAgentType(t *testing.T, agentType string) {
	t.Helper()
	tempDir := t.TempDir()
	agentTypeFile := filepath.Join(tempDir, deployment.AgentTypeFileName)
	require.NoError(t, os.WriteFile(agentTypeFile, []byte(agentType), 0644))
	t.Setenv("HOME", tempDir)
}

func TestAgentAPI(t *testing.T) {
	setupAgentType(t, deployment.AgentTypeServer)

	// create http.Handler
	handler := SetupAPIRouter(logger.New(&logger.Settings{}), logger.New(&logger.Settings{}))

	// run server using httptest
	server := httptest.NewServer(handler)
	defer server.Close()

	mmServer := createFakeMMServer()
	defer mmServer.Close()

	// create httpexpect instance
	e := httpexpect.New(t, server.URL+"/loadagent")

	// is it working?
	e.GET("/123/status").
		Expect().
		Status(http.StatusNotFound)

	ltConfig := loadtest.Config{}
	err := defaults.Set(&ltConfig)
	require.NoError(t, err)

	ltConfig.UserControllerConfiguration.ServerVersion = control.MinSupportedVersion.String()
	ltConfig.ConnectionConfiguration.ServerURL = mmServer.URL
	ltConfig.UsersConfiguration.MaxActiveUsers = 100

	ucConfig1, err := simplecontroller.ReadConfig("../config/simplecontroller.sample.json")
	require.NoError(t, err)

	ucConfig2, err := simulcontroller.ReadConfig("../config/simulcontroller.sample.json")
	require.NoError(t, err)

	t.Run("test with loadtest.Config only", func(t *testing.T) {
		rd := requestData{
			LoadTestConfig: ltConfig,
		}
		ltId := "lt0"
		obj := e.POST("/create").WithQuery("id", ltId).WithJSON(rd).
			Expect().Status(http.StatusCreated).
			JSON().Object().ValueEqual("id", ltId)
		rawMsg := obj.Value("message").String().Raw()
		require.Equal(t, rawMsg, "load-test agent created")

		e.GET(ltId + "/status").
			Expect().
			Status(http.StatusOK).
			JSON().Object().NotContainsKey("error")

		e.GET(ltId).
			Expect().
			Status(http.StatusOK).
			JSON().Object().NotContainsKey("error")

		obj = e.POST("/create").WithQuery("id", ltId).WithJSON(rd).
			Expect().Status(http.StatusConflict).
			JSON().Object().ContainsKey("error")
		rawMsg = obj.Value("error").String().Raw()
		require.Equal(t, fmt.Sprintf("load-test agent with id %s already exists", ltId), rawMsg)

		eCoord := httpexpect.New(t, server.URL+"/coordinator")
		obj = eCoord.GET(ltId).Expect().Status(http.StatusBadRequest).
			JSON().Object().ContainsKey("error")
		rawMsg = obj.Value("error").String().Raw()
		require.Equal(t, fmt.Sprintf("resource with id %s is not a load-test coordinator", ltId), rawMsg)

		e.POST(ltId + "/run").Expect().Status(http.StatusOK)
		e.POST(ltId+"/addusers").WithQuery("amount", 10).Expect().Status(http.StatusOK)
		e.POST(ltId+"/removeusers").WithQuery("amount", 3).Expect().Status(http.StatusOK)
		e.POST(ltId+"/addusers").WithQuery("amount", 0).Expect().
			Status(http.StatusBadRequest).
			JSON().Object().ContainsKey("error")

		e.POST(ltId+"/addusers").WithQuery("amount", -2).Expect().
			Status(http.StatusBadRequest).
			JSON().Object().ContainsKey("error")

		e.POST(ltId+"/addusers").WithQuery("amount", "bad").Expect().
			Status(http.StatusBadRequest).
			JSON().Object().ContainsKey("error")

		e.POST(ltId+"/removeusers").WithQuery("amount", 0).Expect().
			Status(http.StatusBadRequest).
			JSON().Object().ContainsKey("error")

		e.POST(ltId+"/removeusers").WithQuery("amount", -2).Expect().
			Status(http.StatusBadRequest).
			JSON().Object().ContainsKey("error")

		e.POST(ltId+"/removeusers").WithQuery("amount", "bad").Expect().
			Status(http.StatusBadRequest).
			JSON().Object().ContainsKey("error")

		e.POST(ltId + "/stop").Expect().Status(http.StatusOK)
		e.DELETE(ltId).Expect().Status(http.StatusOK)
	})

	t.Run("start agent with a simplecontroller.Config", func(t *testing.T) {
		ltConfig.UserControllerConfiguration.Type = loadtest.UserControllerSimple
		rd := requestData{
			LoadTestConfig:         ltConfig,
			SimpleControllerConfig: ucConfig1,
		}
		ltId := "lt0"
		obj := e.POST("/create").WithQuery("id", ltId).WithJSON(rd).
			Expect().Status(http.StatusCreated).
			JSON().Object().ValueEqual("id", ltId)
		rawMsg := obj.Value("message").String().Raw()
		require.Equal(t, rawMsg, "load-test agent created")
		e.POST(ltId + "/run").Expect().Status(http.StatusOK)
		e.POST(ltId + "/stop").Expect().Status(http.StatusOK)
		e.DELETE(ltId).Expect().Status(http.StatusOK)
	})

	t.Run("start agent with simulcontroller.Config", func(t *testing.T) {
		ltConfig.UserControllerConfiguration.Type = loadtest.UserControllerSimulative
		rd := requestData{
			LoadTestConfig:        ltConfig,
			SimulControllerConfig: ucConfig2,
		}
		ltId := "lt0"
		obj := e.POST("/create").WithQuery("id", ltId).WithJSON(rd).
			Expect().Status(http.StatusCreated).
			JSON().Object().ValueEqual("id", ltId)
		rawMsg := obj.Value("message").String().Raw()
		require.Equal(t, rawMsg, "load-test agent created")
		e.POST(ltId + "/run").Expect().Status(http.StatusOK)
		e.POST(ltId + "/stop").Expect().Status(http.StatusOK)
		e.DELETE(ltId).Expect().Status(http.StatusOK)
	})

	t.Run("start agent with no controller config", func(t *testing.T) {
		ltConfig.UserControllerConfiguration.Type = loadtest.UserControllerSimulative
		rd := requestData{
			LoadTestConfig: ltConfig,
		}
		ltId := "lt0"
		obj := e.POST("/create").WithQuery("id", ltId).WithJSON(rd).
			Expect().Status(http.StatusCreated).
			JSON().Object().ValueEqual("id", ltId)
		rawMsg := obj.Value("message").String().Raw()
		require.Equal(t, rawMsg, "load-test agent created")
		e.POST(ltId + "/run").Expect().Status(http.StatusOK)
		e.POST(ltId + "/stop").Expect().Status(http.StatusOK)
		e.DELETE(ltId).Expect().Status(http.StatusOK)
	})
}

func TestAgentAPIConcurrency(t *testing.T) {
	setupAgentType(t, deployment.AgentTypeServer)

	// create http.Handler
	handler := SetupAPIRouter(logger.New(&logger.Settings{}), logger.New(&logger.Settings{}))

	// run server using httptest
	server := httptest.NewServer(handler)
	defer server.Close()

	mmServer := createFakeMMServer()
	defer mmServer.Close()

	// create httpexpect instance
	e := httpexpect.New(t, server.URL+"/loadagent")

	ltConfig := loadtest.Config{}
	err := defaults.Set(&ltConfig)
	require.NoError(t, err)

	ltConfig.UserControllerConfiguration.ServerVersion = control.MinSupportedVersion.String()
	ltConfig.ConnectionConfiguration.ServerURL = mmServer.URL
	ltConfig.UsersConfiguration.MaxActiveUsers = 100

	ucConfig, err := simulcontroller.ReadConfig("../config/simulcontroller.sample.json")
	require.NoError(t, err)

	n := 4
	var wg sync.WaitGroup
	wg.Add(n)

	for i := 0; i < n; i++ {
		go func(id int) {
			defer wg.Done()
			rd := requestData{
				LoadTestConfig:        ltConfig,
				SimulControllerConfig: ucConfig,
			}
			ltId := fmt.Sprintf("lt%d", id)
			obj := e.POST("/create").WithQuery("id", ltId).WithJSON(rd).
				Expect().Status(http.StatusCreated).
				JSON().Object().ValueEqual("id", ltId)
			rawMsg := obj.Value("message").String().Raw()
			require.Equal(t, rawMsg, "load-test agent created")

			e.GET(ltId + "/status").
				Expect().
				Status(http.StatusOK).
				JSON().Object().NotContainsKey("error")
		}(i)
	}

	wg.Wait()
}

func TestGetUserCredentials(t *testing.T) {
	for _, tc := range []struct {
		name          string
		fileContents  []string
		expectedCreds []user
		expectErr     bool
	}{
		{
			name: "get simple credentials",
			expectedCreds: []user{{
				email:       "email1@sample.mattermost.com",
				password:    "password",
				username:    "email1",
				authService: userentity.AuthenticationTypeMattermost,
			}, {
				email:       "email2@sample.mattermost.com",
				password:    "password",
				username:    "email2",
				authService: userentity.AuthenticationTypeMattermost,
			}},
			fileContents: []string{
				"email1@sample.mattermost.com password",
				"email2@sample.mattermost.com password",
			},
		}, {
			name: "get credentials with custom auth provider",
			expectedCreds: []user{{
				email:       "email1@sample.mattermost.com",
				password:    "password",
				username:    "email1",
				authService: userentity.AuthenticationTypeOpenID,
			}},
			fileContents: []string{
				"openid:email1@sample.mattermost.com password",
			},
		}, {
			name:      "incorrect auth provider",
			expectErr: true,
			fileContents: []string{
				"incorrect:email@sample.mattermost.com password",
			},
		}, {
			name:      "incorrect number of fields",
			expectErr: true,
			fileContents: []string{
				"bogus",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmpFile, err := os.CreateTemp("", "credentials")
			require.NoError(t, err)
			defer os.Remove(tmpFile.Name())

			_, err = tmpFile.Write([]byte(strings.Join(tc.fileContents, "\n")))
			require.NoError(t, err)

			creds, err := getUserCredentials(tmpFile.Name(), nil)

			if tc.expectErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				require.Equal(t, tc.expectedCreds, creds)
			}
		})
	}
}

func TestIsBrowserAgentInstance(t *testing.T) {
	t.Run("returns true when agent_type.txt contains browser_agent", func(t *testing.T) {
		setupAgentType(t, deployment.AgentTypeBrowser)

		result, err := isBrowserAgentInstance()
		require.NoError(t, err)
		require.True(t, result)
	})

	t.Run("returns false when agent_type.txt contains server_agent", func(t *testing.T) {
		setupAgentType(t, deployment.AgentTypeServer)

		result, err := isBrowserAgentInstance()
		require.NoError(t, err)
		require.False(t, result)
	})

	t.Run("returns false when agent_type.txt file does not exist", func(t *testing.T) {
		tempDir := t.TempDir()
		t.Setenv("HOME", tempDir)

		result, err := isBrowserAgentInstance()
		require.Error(t, err)
		require.False(t, result)
	})

	t.Run("returns false when agent_type.txt contains unknown content", func(t *testing.T) {
		tempDir := t.TempDir()
		t.Setenv("HOME", tempDir)

		agentTypeFile := filepath.Join(tempDir, deployment.AgentTypeFileName)
		require.NoError(t, os.WriteFile(agentTypeFile, []byte("unknown_agent_type"), 0644))

		result, err := isBrowserAgentInstance()
		require.Error(t, err)
		require.False(t, result)
	})
}

func TestBrowserAgentConfigValidation(t *testing.T) {
	handler := SetupAPIRouter(logger.New(&logger.Settings{}), logger.New(&logger.Settings{}))
	server := httptest.NewServer(handler)
	defer server.Close()

	mmServer := createFakeMMServer()
	defer mmServer.Close()

	e := httpexpect.New(t, server.URL+"/loadagent")

	ltConfig := loadtest.Config{}
	err := defaults.Set(&ltConfig)
	require.NoError(t, err)
	ltConfig.UserControllerConfiguration.ServerVersion = control.MinSupportedVersion.String()
	ltConfig.ConnectionConfiguration.ServerURL = mmServer.URL
	ltConfig.UsersConfiguration.MaxActiveUsers = 100

	setupBaseCfgDir := func(t *testing.T) string {
		t.Helper()
		tempDir := t.TempDir()
		t.Chdir(tempDir)
		cfgDir := filepath.Join(tempDir, "config")
		require.NoError(t, os.MkdirAll(cfgDir, 0755))

		return cfgDir
	}

	t.Run("fails when browsercontroller.json is missing", func(t *testing.T) {
		setupAgentType(t, deployment.AgentTypeBrowser)

		// Empty config directory
		_ = setupBaseCfgDir(t)

		rd := requestData{LoadTestConfig: ltConfig}
		e.POST("/create").WithQuery("id", "ltb0").WithJSON(rd).
			Expect().Status(http.StatusBadRequest).
			JSON().Object().ContainsKey("error")
	})

	t.Run("succeeds with valid browsercontroller.json", func(t *testing.T) {
		setupAgentType(t, deployment.AgentTypeBrowser)

		// Config directory with a valid browsercontroller.json
		cfgDir := setupBaseCfgDir(t)

		validConfig := `{
			"SimulationId": "mattermostPostAndScroll",
			"RunInHeadless": true,
			"SimulationTimeoutMs": 60000,
			"EnabledPlugins": false,
			"LogSettings": {
				"EnableConsole": true,
				"ConsoleLevel": "debug",
				"EnableFile": true,
				"FileLevel": "debug",
				"FileLocation": "browseragent.log"
			}
		}`
		require.NoError(t, os.WriteFile(filepath.Join(cfgDir, "browsercontroller.json"), []byte(validConfig), 0644))

		rd := requestData{LoadTestConfig: ltConfig}
		obj := e.POST("/create").WithQuery("id", "ltb1").WithJSON(rd).
			Expect().Status(http.StatusCreated).
			JSON().Object().ValueEqual("id", "ltb1")
		rawMsg := obj.Value("message").String().Raw()
		require.Equal(t, "load-test agent created", rawMsg)

		e.POST("ltb1/stop").Expect().Status(http.StatusOK)
		e.DELETE("ltb1").Expect().Status(http.StatusOK)
	})

	t.Run("fails with invalid browsercontroller.json values", func(t *testing.T) {
		setupAgentType(t, deployment.AgentTypeBrowser)

		// Config directory with an invalid browsercontroller.json
		cfgDir := setupBaseCfgDir(t)

		invalidConfig := `{
			"SimulationId": "",
			"RunInHeadless": true,
			"SimulationTimeoutMs": -1,
			"EnabledPlugins": false,
			"LogSettings": {
				"EnableConsole": true,
				"ConsoleLevel": "invalid_level",
				"EnableFile": true,
				"FileLevel": "debug",
				"FileLocation": "browseragent.log"
			}
		}`
		require.NoError(t, os.WriteFile(filepath.Join(cfgDir, "browsercontroller.json"), []byte(invalidConfig), 0644))

		rd := requestData{LoadTestConfig: ltConfig}
		e.POST("/create").WithQuery("id", "ltb2").WithJSON(rd).
			Expect().Status(http.StatusBadRequest).
			JSON().Object().ContainsKey("error")
	})
}

func TestResolveAgentUserIdentity(t *testing.T) {
	t.Run("defaults to zero offset and agentId prefix", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/loadagent/create?id=lt0", nil)
		offset, prefix, err := resolveAgentUserIdentity(req, "lt0", nil, "")
		require.NoError(t, err)
		require.Equal(t, 0, offset)
		require.Equal(t, "lt0", prefix)
	})

	t.Run("env var fallback", func(t *testing.T) {
		t.Setenv("LT_USER_OFFSET", "1000")
		t.Setenv("LT_USER_PREFIX", "testuser")
		req := httptest.NewRequest(http.MethodPost, "/loadagent/create?id=lt1", nil)
		offset, prefix, err := resolveAgentUserIdentity(req, "lt1", nil, "")
		require.NoError(t, err)
		require.Equal(t, 1000, offset)
		require.Equal(t, "testuser", prefix)
	})

	t.Run("query params override body and env", func(t *testing.T) {
		t.Setenv("LT_USER_OFFSET", "1000")
		t.Setenv("LT_USER_PREFIX", "envuser")
		bodyOffset := 500
		req := httptest.NewRequest(http.MethodPost, "/loadagent/create?id=lt2&user_offset=2000&user_prefix=qprefix", nil)
		offset, prefix, err := resolveAgentUserIdentity(req, "lt2", &bodyOffset, "bodyprefix")
		require.NoError(t, err)
		require.Equal(t, 2000, offset)
		require.Equal(t, "qprefix", prefix)
	})

	t.Run("rejects negative or invalid user_offset", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/loadagent/create?id=lt0&user_offset=-5", nil)
		_, _, err := resolveAgentUserIdentity(req, "lt0", nil, "")
		require.Error(t, err)

		reqBad := httptest.NewRequest(http.MethodPost, "/loadagent/create?id=lt0&user_offset=abc", nil)
		_, _, err = resolveAgentUserIdentity(reqBad, "lt0", nil, "")
		require.Error(t, err)
	})
}

func TestAgentCreateWithUserOffsetAndPrefix(t *testing.T) {
	setupAgentType(t, deployment.AgentTypeServer)

	handler := SetupAPIRouter(logger.New(&logger.Settings{}), logger.New(&logger.Settings{}))
	server := httptest.NewServer(handler)
	defer server.Close()

	mmServer := createFakeMMServer()
	defer mmServer.Close()

	e := httpexpect.New(t, server.URL+"/loadagent")

	ltConfig := loadtest.Config{}
	require.NoError(t, defaults.Set(&ltConfig))
	ltConfig.UserControllerConfiguration.ServerVersion = control.MinSupportedVersion.String()
	ltConfig.ConnectionConfiguration.ServerURL = mmServer.URL
	ltConfig.UsersConfiguration.MaxActiveUsers = 100

	rd := requestData{LoadTestConfig: ltConfig}

	e.POST("/create").
		WithQuery("id", "lt0").
		WithQuery("user_offset", 500).
		WithQuery("user_prefix", "testuser").
		WithJSON(rd).
		Expect().Status(http.StatusCreated).
		JSON().Object().ValueEqual("id", "lt0")
	e.DELETE("lt0").Expect().Status(http.StatusOK)

	e.POST("/create").
		WithQuery("id", "lt1").
		WithQuery("user_offset", -1).
		WithJSON(rd).
		Expect().Status(http.StatusBadRequest).
		JSON().Object().ContainsKey("error")
}
