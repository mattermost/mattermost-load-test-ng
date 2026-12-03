// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package api

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/blang/semver"
	client "github.com/mattermost/mattermost-load-test-ng/api/client/agent"
	"github.com/mattermost/mattermost-load-test-ng/defaults"
	"github.com/mattermost/mattermost-load-test-ng/deployment"
	"github.com/mattermost/mattermost-load-test-ng/loadtest"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/accesscontrol"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/control"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/control/browsercontroller"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/control/clustercontroller"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/control/gencontroller"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/control/noopcontroller"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/control/simplecontroller"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/control/simulcontroller"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/store/memstore"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/user/userentity"
	"github.com/mattermost/mattermost-load-test-ng/performance"

	"github.com/gorilla/mux"
	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/shared/mlog"
)

func writeAgentResponse(w http.ResponseWriter, status int, resp *client.AgentResponse) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(resp)
}

func getAmount(r *http.Request) (int, error) {
	amountStr := r.FormValue("amount")
	amount, err := strconv.ParseInt(amountStr, 10, 16)
	return int(amount), err
}

func (a *api) createLoadAgentHandler(w http.ResponseWriter, r *http.Request) {
	var data struct {
		LoadTestConfig         loadtest.Config
		SimpleControllerConfig *simplecontroller.Config `json:",omitempty"`
		SimulControllerConfig  *simulcontroller.Config  `json:",omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
		writeAgentResponse(w, http.StatusBadRequest, &client.AgentResponse{
			Error: fmt.Sprintf("could not read request: %s", err),
		})
		return
	}
	ltConfig := data.LoadTestConfig
	if err := defaults.Validate(ltConfig); err != nil {
		writeAgentResponse(w, http.StatusBadRequest, &client.AgentResponse{
			Error: fmt.Sprintf("could not validate config: %s", err),
		})
		return
	}

	var ucConfig interface{}
	var err error
	switch ltConfig.UserControllerConfiguration.Type {
	case loadtest.UserControllerSimple:
		if data.SimpleControllerConfig == nil {
			mlog.Warn("could not read controller config from the request")
			ucConfig, err = simplecontroller.ReadConfig("")
			break
		}
		ucConfig = data.SimpleControllerConfig
	case loadtest.UserControllerSimulative:
		if data.SimulControllerConfig == nil {
			mlog.Warn("could not read controller config from the request")
			ucConfig, err = simulcontroller.ReadConfig("")
			break
		}
		ucConfig = data.SimulControllerConfig
	}
	if err != nil {
		writeAgentResponse(w, http.StatusBadRequest, &client.AgentResponse{
			Error: fmt.Sprintf("could not read controller configuration: %s", err),
		})
		return
	}
	if ucConfig != nil {
		if err := defaults.Validate(ucConfig); err != nil {
			writeAgentResponse(w, http.StatusBadRequest, &client.AgentResponse{
				Error: fmt.Sprintf("could not validate controller configuration: %s", err),
			})
			return
		}
	}

	agentId := r.FormValue("id")
	if val, ok := a.getResource(agentId); ok && val != nil {
		if _, ok := val.(*loadtest.LoadTester); ok {
			writeAgentResponse(w, http.StatusConflict, &client.AgentResponse{
				Error: fmt.Sprintf("load-test agent with id %s already exists", agentId),
			})
		} else {
			writeAgentResponse(w, http.StatusConflict, &client.AgentResponse{
				Error: fmt.Sprintf("resource with id %s already exists", agentId),
			})
		}
		return
	}

	isBAInstance, err := isBrowserAgentInstance()
	if err != nil {
		mlog.Warn("failed to detect agent_type. Going ahead assuming it's a server agent", mlog.Err(err))
	}

	// Read and validate the browsercontroller.json that was uploaded by
	// Terraform to confirm it landed correctly and contains valid values
	// before proceeding with browser agent creation if it's a browser agent instance.
	if isBAInstance {
		bccfg, err := browsercontroller.ReadConfig("./config/browsercontroller.json")
		if err != nil {
			writeAgentResponse(w, http.StatusBadRequest, &client.AgentResponse{
				Error: fmt.Sprintf("could not read browser controller config: %s", err),
			})
			return
		}
		if err := defaults.Validate(bccfg); err != nil {
			writeAgentResponse(w, http.StatusBadRequest, &client.AgentResponse{
				Error: fmt.Sprintf("could not validate browser controller config: %s", err),
			})
			return
		}
	}

	newC, err := NewControllerWrapper(&ltConfig, ucConfig, 0, agentId, a.metrics, isBAInstance)
	if err != nil {
		writeAgentResponse(w, http.StatusBadRequest, &client.AgentResponse{
			Id:      agentId,
			Message: "load-test agent creation failed",
			Error:   fmt.Sprintf("could not create agent: %s", err),
		})
		return
	}

	lt, err := loadtest.New(&ltConfig, newC, a.agentLog, isBAInstance)
	if err != nil {
		writeAgentResponse(w, http.StatusBadRequest, &client.AgentResponse{
			Id:      agentId,
			Message: "load-test agent creation failed",
			Error:   fmt.Sprintf("could not create agent: %s", err),
		})
		return
	}

	// Store the loadTest's LoadTester instance in the API's resource map using the agentId as the key.
	// This allows the LoadTester to be retrieved later by other API endpoints of /loadtest
	if ok := a.setResource(agentId, lt); !ok {
		writeAgentResponse(w, http.StatusConflict, &client.AgentResponse{
			Error: fmt.Sprintf("resource with id %s already exists", agentId),
		})
		return
	}

	writeAgentResponse(w, http.StatusCreated, &client.AgentResponse{
		Id:      agentId,
		Message: "load-test agent created",
		Status:  lt.Status(),
	})
}

func (a *api) getLoadAgentById(w http.ResponseWriter, r *http.Request) (*loadtest.LoadTester, error) {
	vars := mux.Vars(r)
	id := vars["id"]

	val, ok := a.getResource(id)
	if !ok || val == nil {
		err := fmt.Errorf("load-test agent with id %s not found", id)
		writeAgentResponse(w, http.StatusNotFound, &client.AgentResponse{
			Error: err.Error(),
		})
		return nil, err
	}

	lt, ok := val.(*loadtest.LoadTester)
	if !ok {
		err := fmt.Errorf("resource with id %s is not a load-test agent", id)
		writeAgentResponse(w, http.StatusBadRequest, &client.AgentResponse{
			Error: err.Error(),
		})
		return nil, err
	}

	return lt, nil
}

func (a *api) runLoadAgentHandler(w http.ResponseWriter, r *http.Request) {
	lt, err := a.getLoadAgentById(w, r)
	if err != nil {
		return
	}

	if err = lt.Run(); err != nil {
		writeAgentResponse(w, http.StatusOK, &client.AgentResponse{
			Error: err.Error(),
		})
		return
	}

	writeAgentResponse(w, http.StatusOK, &client.AgentResponse{
		Message: "load-test agent started",
		Status:  lt.Status(),
	})
}

func (a *api) stopLoadAgentHandler(w http.ResponseWriter, r *http.Request) {
	lt, err := a.getLoadAgentById(w, r)
	if err != nil {
		return
	}
	if err = lt.Stop(); err != nil {
		writeAgentResponse(w, http.StatusOK, &client.AgentResponse{
			Error: err.Error(),
		})
		return
	}
	writeAgentResponse(w, http.StatusOK, &client.AgentResponse{
		Message: "load-test agent stopped",
		Status:  lt.Status(),
	})
}

func (a *api) destroyLoadAgentHandler(w http.ResponseWriter, r *http.Request) {
	lt, err := a.getLoadAgentById(w, r)
	if err != nil {
		return
	}

	_ = lt.Stop() // we are ignoring the error here in case the load test was previously stopped

	id := mux.Vars(r)["id"]
	if ok := a.deleteResource(id); !ok {
		writeAgentResponse(w, http.StatusNotFound, &client.AgentResponse{
			Error: fmt.Sprintf("load-test agent with id %s not found", id),
		})
		return
	}
	writeAgentResponse(w, http.StatusOK, &client.AgentResponse{
		Message: "load-test agent destroyed",
		Status:  lt.Status(),
	})
}

func (a *api) getLoadAgentStatusHandler(w http.ResponseWriter, r *http.Request) {
	lt, err := a.getLoadAgentById(w, r)
	if err != nil {
		return
	}
	writeAgentResponse(w, http.StatusOK, &client.AgentResponse{
		Status: lt.Status(),
	})
}

func (a *api) addUsersHandler(w http.ResponseWriter, r *http.Request) {
	lt, err := a.getLoadAgentById(w, r)
	if err != nil {
		return
	}

	amount, err := getAmount(r)
	if amount <= 0 || err != nil {
		writeAgentResponse(w, http.StatusBadRequest, &client.AgentResponse{
			Error: fmt.Sprintf("invalid amount: %s", r.FormValue("amount")),
		})
		return
	}

	var resp client.AgentResponse
	n, err := lt.AddUsers(amount)
	if err != nil {
		resp.Error = err.Error()
	}
	resp.Message = fmt.Sprintf("%d users added", n)
	resp.Status = lt.Status()
	writeAgentResponse(w, http.StatusOK, &resp)
}

func (a *api) removeUsersHandler(w http.ResponseWriter, r *http.Request) {
	lt, err := a.getLoadAgentById(w, r)
	if err != nil {
		return
	}

	amount, err := getAmount(r)
	if amount <= 0 || err != nil {
		writeAgentResponse(w, http.StatusBadRequest, &client.AgentResponse{
			Error: fmt.Sprintf("invalid amount: %s", r.FormValue("amount")),
		})
		return
	}

	var resp client.AgentResponse
	n, err := lt.RemoveUsers(amount)
	if err != nil {
		resp.Error = err.Error()
	}

	resp.Message = fmt.Sprintf("%d users removed", n)
	resp.Status = lt.Status()
	writeAgentResponse(w, http.StatusOK, &resp)
}

func (a *api) agentInjectActionHandler(w http.ResponseWriter, r *http.Request) {
	lt, err := a.getLoadAgentById(w, r)
	if err != nil {
		return
	}

	action := r.FormValue("action")
	if action == "" {
		writeAgentResponse(w, http.StatusBadRequest, &client.AgentResponse{
			Error: "missing 'action' parameter",
		})
		return
	}

	if err := lt.InjectAction(action); err != nil {
		writeAgentResponse(w, http.StatusBadRequest, &client.AgentResponse{
			Error: fmt.Sprintf("could not inject action %q: %s", action, err),
		})
		return
	}
	writeAgentResponse(w, http.StatusOK, &client.AgentResponse{
		Message: fmt.Sprintf("action %s injected", action),
		Status:  lt.Status(),
	})
}

func getServerVersion(serverURL string) (string, error) {
	var version string
	resp, err := http.Get(serverURL)
	if err != nil {
		return version, fmt.Errorf("failed to get server version: %w", err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)

	header := resp.Header["X-Version-Id"]
	if len(header) > 0 {
		version = header[0]
	}

	if version == "" {
		return version, errors.New("server version is empty")
	}

	return version, nil
}

// NewControllerWrapper returns a constructor function used to create
// a new UserController.
func NewControllerWrapper(config *loadtest.Config, controllerConfig interface{}, userOffset int, namePrefix string, metrics *performance.Metrics, isBrowserAgentInstance bool) (loadtest.NewController, error) {
	maxHTTPconns := loadtest.MaxHTTPConns(config.UsersConfiguration.MaxActiveUsers)
	if isBrowserAgentInstance {
		maxHTTPconns = loadtest.MaxHTTPConns(config.UsersConfiguration.MaxActiveBrowserUsers)
	}

	// http.Transport to be shared amongst all clients.
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   1 * time.Second,
			KeepAlive: 30 * time.Second,
			DualStack: true,
		}).DialContext,
		MaxConnsPerHost:       maxHTTPconns,
		MaxIdleConns:          maxHTTPconns,
		MaxIdleConnsPerHost:   maxHTTPconns,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   1 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}

	var err error
	serverVersionStr := config.UserControllerConfiguration.ServerVersion
	if serverVersionStr == "" {
		serverVersionStr, err = getServerVersion(config.ConnectionConfiguration.ServerURL)
		if err != nil {
			mlog.Error("Failed to get server version", mlog.Err(err))
		}
	}

	// The server version string looks something like
	// 10.8.0.-14635315842.c5915cb6b6a40c3468ba242e5742cf35.true
	// but we are only interested in the first part, 10.8.0, which is semver-compatible
	serverVersionParts := strings.Split(serverVersionStr, ".")
	if len(serverVersionParts) < 3 {
		return nil, fmt.Errorf("unable to extract the semver-compatible version from the string %q; expecting something like 10.5.3.someotherstuff", serverVersionStr)
	}
	serverVersionStr = strings.Join(serverVersionParts[:3], ".")
	serverVersion, err := semver.Parse(serverVersionStr)
	if err != nil {
		return nil, fmt.Errorf("unable to parse server version %q: %w", serverVersionStr, err)
	}

	creds, err := getUserCredentials(config.UsersConfiguration.UsersFilePath, config)
	if err != nil {
		return nil, fmt.Errorf("error getting user credentials from file: %w", err)
	}

	modAdmins := 0
	if config.UsersConfiguration.PercentOfUsersAreAdmin > 0 {
		modAdmins = int(1 / config.UsersConfiguration.PercentOfUsersAreAdmin)
	}

	// With ExistingUsersOnly, the users only log in as the users listed in
	// the credentials file, prepared by ltctl deployment test-data. Browser
	// agents don't support it.
	existingUsersOnly := config.UsersConfiguration.ExistingUsersOnly && !isBrowserAgentInstance
	if existingUsersOnly {
		if len(creds) == 0 {
			return nil, errors.New("UsersConfiguration.ExistingUsersOnly requires the credentials of the users to log in as in UsersConfiguration.UsersFilePath: run ltctl deployment test-data")
		}
		limitActiveUsers(&config.UsersConfiguration, len(creds))
		// Only the users in the credentials file are simulated, which
		// excludes system admins.
		modAdmins = 0
		if sc, ok := controllerConfig.(*simulcontroller.Config); ok {
			scCopy := *sc
			scCopy.ExistingUsersOnly = true
			controllerConfig = &scCopy
		}
	}

	err = createCustomEmoji(config)
	if err != nil {
		return nil, fmt.Errorf("error creating custom emoji from config: %w", err)
	}
	mlog.Info("Custom emoji created")

	// The generative controller is used to generate the initial data, which
	// we don't want to be restricted by the policies.
	// With ExistingUsersOnly, ltctl deployment test-data sets up everything,
	// including the user attribute values, so the agent only checks the setup:
	// writing any user attribute would make the server refresh its attribute
	// views outside of its periodic refresh.
	var acManager *accesscontrol.Manager
	if config.AccessControlConfiguration.Enable && config.UserControllerConfiguration.Type != loadtest.UserControllerGenerative {
		acManager, err = setupAccessControl(config, existingUsersOnly)
		if err != nil {
			return nil, fmt.Errorf("error setting up access control: %w", err)
		}
	}

	return func(id int, status chan<- control.UserStatus) (control.UserController, error) {
		id += userOffset

		username := fmt.Sprintf("%s-%d", namePrefix, id)
		email := fmt.Sprintf("%s-%d@example.com", namePrefix, id)
		password := "testPass123$"
		authenticationType := userentity.AuthenticationTypeMattermost

		if existingUsersOnly {
			cred, err := existingUserCredentials(creds, id)
			if err != nil {
				return nil, err
			}
			username = cred.username
			email = cred.email
			password = cred.password
			authenticationType = cred.authService
		} else if modAdmins > 0 && id%modAdmins == 0 {
			username = ""
			email = config.ConnectionConfiguration.AdminEmail
			password = config.ConnectionConfiguration.AdminPassword
		} else if len(creds) > 0 && id < len(creds) {
			// If UsersFilePath was set, and we haven't yet consumed all of the credentials
			// provided there, ovewrite this user's credentials with the next available
			// user in that file
			username = creds[id].username
			email = creds[id].email
			password = creds[id].password
			authenticationType = creds[id].authService
		}

		ueConfig := userentity.Config{
			ServerURL:          config.ConnectionConfiguration.ServerURL,
			WebSocketURL:       config.ConnectionConfiguration.WebSocketURL,
			AuthenticationType: authenticationType,
			Username:           username,
			Email:              email,
			Password:           password,
		}
		if acManager != nil {
			ueConfig.Headers = config.AccessControlConfiguration.Headers(email)
		}

		store, err := memstore.New(&memstore.Config{
			MaxStoredPosts:          250,
			MaxStoredUsers:          500,
			MaxStoredChannelMembers: 500,
			MaxStoredStatuses:       500,
			MaxStoredThreads:        250,
			MaxStoredReactions:      10,
		})
		if err != nil {
			return nil, fmt.Errorf("error creating memory store: %w", err)
		}

		if err := store.SetServerVersion(serverVersion); err != nil {
			return nil, fmt.Errorf("error setting server version: %w", err)
		}

		ueSetup := userentity.Setup{
			Store:         store,
			Transport:     transport,
			ClientTimeout: 5 * time.Second,
		}
		if metrics != nil {
			ueSetup.Metrics = metrics.UserEntityMetrics()
		}
		if acManager != nil && !existingUsersOnly {
			ueSetup.PostLoginHook = acManager.AssignUserAttributes
		}
		ue := userentity.New(ueSetup, ueConfig)

		// We detect early on if the current instance is going to run browser agents
		// this is because of design decision to run only browser agents in the instance
		if isBrowserAgentInstance {
			return browsercontroller.New(id, ue, config.ConnectionConfiguration.ServerURL, status)
		}

		switch config.UserControllerConfiguration.Type {
		case loadtest.UserControllerSimple:
			return simplecontroller.New(id, ue, controllerConfig.(*simplecontroller.Config), status)
		case loadtest.UserControllerSimulative:
			return simulcontroller.New(id, ue, controllerConfig.(*simulcontroller.Config), status)
		case loadtest.UserControllerGenerative:
			adminStore, err := memstore.New(nil)
			if err != nil {
				return nil, err
			}
			sysadmin := createSysAdmin(adminStore, config)
			if err := sysadmin.Login(); err != nil {
				return nil, err
			}
			return gencontroller.New(id, ue, sysadmin, controllerConfig.(*gencontroller.Config), status, config.UsersConfiguration.InitialActiveUsers)
		case loadtest.UserControllerNoop:
			return noopcontroller.New(id, ue, status)
		case loadtest.UserControllerCluster:
			// For cluster controller, we only use the sysadmin
			// because we are just testing system console APIs.
			ueConfig.Username = ""
			ueConfig.Email = config.ConnectionConfiguration.AdminEmail
			ueConfig.Password = config.ConnectionConfiguration.AdminPassword

			admin := userentity.New(ueSetup, ueConfig)
			return clustercontroller.New(id, admin, status)
		default:
			panic("controller type must be valid")
		}
	}, nil
}

type user struct {
	email       string
	username    string
	password    string
	authService string
}

func getUserCredentials(usersFilePath string, _ *loadtest.Config) ([]user, error) {
	var users []user
	if usersFilePath == "" {
		return users, nil
	}
	f, err := os.Open(usersFilePath)
	if err != nil {
		return nil, fmt.Errorf("failed to open %q: %w", usersFilePath, err)
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		// Emails and passwords are separated by space.
		split := strings.Split(line, " ")
		if len(split) < 2 {
			return nil, fmt.Errorf("user credential %q does not have space in between", line)
		}
		email := split[0]
		password := split[1]
		authService := userentity.AuthenticationTypeMattermost

		// Check if the user has a custom authentication type. Custom authentication types are
		// specified by prepending the email with the authentication type followed by a colon.
		// Example: "openid:email1@xample.com"
		if strings.Contains(email, ":") {
			split := strings.Split(email, ":")
			if len(split) != 2 {
				return nil, fmt.Errorf("invalid custom authentication found in %q", email)
			}
			authService = split[0]
			switch authService {
			case userentity.AuthenticationTypeOpenID:
			case userentity.AuthenticationTypeSAML:
			case userentity.AuthenticationTypeMattermost:
			default:
				return nil, fmt.Errorf("invalid custom authentication type %q", authService)
			}

			email = strings.Replace(email, authService+":", "", 1)
		}

		emailParts := strings.Split(email, "@")
		if len(emailParts) != 2 {
			return nil, fmt.Errorf("invalid email %q", email)
		}

		// Quick and dirty hack to extract username from email.
		// This is not terribly important to be correct.
		username := emailParts[0]
		username = strings.Replace(username, "+", "-", -1)

		users = append(users, user{
			email:       email,
			username:    username,
			password:    password,
			authService: authService,
		})
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("failed to read from %s: %w", f.Name(), err)
	}

	return users, nil
}

func createSysAdmin(store *memstore.MemStore, config *loadtest.Config) *userentity.UserEntity {
	adminUeSetup := userentity.Setup{
		Store: store,
	}
	adminUeConfig := userentity.Config{
		ServerURL:    config.ConnectionConfiguration.ServerURL,
		WebSocketURL: config.ConnectionConfiguration.WebSocketURL,
		Username:     "",
		Email:        config.ConnectionConfiguration.AdminEmail,
		Password:     config.ConnectionConfiguration.AdminPassword,
	}
	return userentity.New(adminUeSetup, adminUeConfig)
}

// setupAccessControl sets up the attributes and policies on the target
// instance, or only checks them if verifyOnly is set, and returns the
// Manager assigning the user attributes, which stays logged in as the system
// admin.
func setupAccessControl(config *loadtest.Config, verifyOnly bool) (*accesscontrol.Manager, error) {
	adminStore, err := memstore.New(nil)
	if err != nil {
		return nil, err
	}
	sysadmin := createSysAdmin(adminStore, config)
	if err := sysadmin.Login(); err != nil {
		return nil, fmt.Errorf("error login as sysadmin: %w", err)
	}

	m := accesscontrol.NewManager(config.AccessControlConfiguration, sysadmin.Client())
	if verifyOnly {
		if err := m.Verify(); err != nil {
			return nil, err
		}
		return m, nil
	}
	if err := m.Setup(); err != nil {
		return nil, err
	}
	return m, nil
}

// limitActiveUsers caps the number of users the agent simulates to the
// number of users it has credentials for.
func limitActiveUsers(cfg *loadtest.UsersConfiguration, numCreds int) {
	if cfg.MaxActiveUsers > numCreds {
		mlog.Info("Limiting the active users to the number of user credentials",
			mlog.Int("max_active_users", cfg.MaxActiveUsers), mlog.Int("credentials", numCreds))
		cfg.MaxActiveUsers = numCreds
	}
	cfg.InitialActiveUsers = min(cfg.InitialActiveUsers, cfg.MaxActiveUsers)
}

// existingUserCredentials returns the credentials of the user simulated by
// the controller with the given ID when UsersConfiguration.ExistingUsersOnly
// is set. Controller IDs start at 1, except for the ones simulating extra
// sessions of existing users (AvgSessionsPerUser), which can be 0.
func existingUserCredentials(creds []user, id int) (user, error) {
	idx := max(id, 1) - 1
	if idx >= len(creds) {
		return user{}, fmt.Errorf("no user credentials left for user %d: only %d users are available (see UsersConfiguration.ExistingUsersOnly)", id, len(creds))
	}
	return creds[idx], nil
}

func createCustomEmoji(config *loadtest.Config) error {
	adminStore, err := memstore.New(nil)
	if err != nil {
		return err
	}
	sysadmin := createSysAdmin(adminStore, config)
	if err := sysadmin.Login(); err != nil {
		return fmt.Errorf("error login as sysadmin: %w", err)
	}

	emoji := &model.Emoji{
		CreatorId: sysadmin.Store().Id(),
		Name:      "give_back_money",
	}
	buf := control.MustAsset("test_emoji.png")

	err = sysadmin.UploadEmoji(emoji, buf, "image.png")
	if err != nil {
		var appErr *model.AppError
		if errors.As(err, &appErr) && appErr.Id == "api.emoji.create.duplicate.app_error" {
			return nil
		}
	}
	return err
}

// Checks if the current instance is going to run browser agents.
func isBrowserAgentInstance() (bool, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return false, fmt.Errorf("failed to get home directory for agent_type.txt: %w", err)
	}

	// Check for the agent type file created by configureAndRunAgents in deployment/terraform/agent.go
	agentTypeFilePath := filepath.Join(homeDir, deployment.AgentTypeFileName)
	agentTypeFile, err := os.ReadFile(agentTypeFilePath)
	if err != nil {
		return false, fmt.Errorf("failed to read agent_type.txt: %w", err)
	}

	fileContent := strings.TrimSpace(string(agentTypeFile))
	switch fileContent {
	case deployment.AgentTypeBrowser:
		mlog.Info("detected type as browser_agent from agent_type.txt")
		return true, nil
	case deployment.AgentTypeServer:
		mlog.Info("detected type as server_agent from agent_type.txt")
		return false, nil
	default:
		return false, fmt.Errorf("invalid agent_type in agent_type.txt")
	}
}
