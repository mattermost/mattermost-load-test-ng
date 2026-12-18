// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See License.txt for license information.

package simulcontroller

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/blang/semver"
	"github.com/mattermost/mattermost-load-test-ng/defaults"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/control"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/plugins"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/sim"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/user"
	"github.com/mattermost/mattermost/server/public/shared/mlog"
	"github.com/wiggin77/merror"

	_ "github.com/mattermost/mattermost-plugin-agents/loadtest/controller"
	_ "github.com/mattermost/mattermost-plugin-playbooks/loadtest"
)

const (
	probabilityAttachFileToPost = 0.02
)

// getActionList builds the list of actions of the controller out of the actions
// in the registry and their registered weights.
//
// Actions of plugins are only part of the list if the plugin is enabled in the
// controller, and weigh what the plugin says.
func getActionList(c *SimulController) []userAction {
	registered := sim.Actions()

	actions := make([]userAction, 0, len(registered))
	for _, wa := range registered {
		weight := float64(wa.Weight)
		if isAdaptedAction(wa.Name) {
			pa, ok := c.pluginActions[wa.Name]
			if !ok {
				continue
			}
			weight = pa.frequency
		}

		action := wa.Action
		actions = append(actions, userAction{
			name: action.Name,
			run: func(u user.User) control.UserActionResponse {
				return toResponse(action.Run(c.ctx, u))
			},
			frequency:        weight,
			minServerVersion: action.MinServerVersion,
		})
	}

	return actions
}

func getActionMap(actionList []userAction) map[string]userAction {
	actionMap := make(map[string]userAction)
	for _, action := range actionList {
		actionMap[action.name] = action
	}
	return actionMap
}

// SimulController is a simulative implementation of a UserController.
type SimulController struct {
	id                 int
	user               user.User
	status             chan<- control.UserStatus
	rate               float64
	config             *Config
	actionList         []userAction
	actionMap          map[string]userAction
	injectedActionChan chan userAction
	stopChan           chan struct{}   // this channel coordinates the stop sequence of the controller
	stoppedChan        chan struct{}   // blocks until controller cleans up everything
	disconnectChan     chan struct{}   // notifies disconnection to the ws and periodic goroutines
	connectedFlag      int32           // indicates that the controller is connected
	wg                 *sync.WaitGroup // to keep the track of every goroutine created by the controller
	serverVersion      semver.Version  // stores the current server version
	plugins            []plugins.SimulController
	pluginActions      map[string]pluginAction // actions provided by the enabled plugins, by registered name
	ctx                context.Context         // context actions are run with, it carries the controller
}

// New creates and initializes a new SimulController with given parameters.
// An id is provided to identify the controller, a User is passed as the entity to be controlled and
// a UserStatus channel is passed to communicate errors and information about the user's status.
func New(id int, user user.User, config *Config, status chan<- control.UserStatus) (*SimulController, error) {
	if config == nil || user == nil {
		return nil, errors.New("nil params passed")
	}

	if err := defaults.Validate(config); err != nil {
		return nil, fmt.Errorf("could not validate configuration: %w", err)
	}

	controller := &SimulController{
		id:                 id,
		user:               user,
		status:             status,
		rate:               1.0,
		config:             config,
		injectedActionChan: make(chan userAction, 10),
		disconnectChan:     make(chan struct{}),
		stopChan:           make(chan struct{}),
		stoppedChan:        make(chan struct{}),
		wg:                 &sync.WaitGroup{},
	}

	plugins.SpawnPluginControllers(plugins.TypeSimulController, func(p plugins.Controller) {
		if slices.Contains(config.EnabledPlugins, p.PluginId()) {
			s, ok := p.(plugins.SimulController)
			if !ok {
				// Should never happen
				mlog.Error("The provided plugins.Controller cannot be casted to plugins.SimulController", mlog.String("plugin_id", p.PluginId()))
				return
			}
			controller.plugins = append(controller.plugins, s)
		}
	})

	controller.ctx = withController(context.Background(), controller)
	registerPluginActions(controller.plugins)
	controller.pluginActions = collectPluginActions(controller.plugins)

	controller.actionList = getActionList(controller)
	controller.actionMap = getActionMap(controller.actionList)

	return controller, nil
}

// Run begins performing a set of user actions in a loop.
// It keeps on doing it until Stop() is invoked.
// This is also a blocking function, so it is recommended to invoke it
// inside a goroutine.
func (c *SimulController) Run() {
	if c.user == nil {
		c.sendFailStatus("controller was not initialized")
		return
	}

	c.status <- control.UserStatus{ControllerId: c.id, User: c.user, Info: "user started", Code: control.USER_STATUS_STARTED}

	defer func() {
		if err := c.disconnect(); err != nil {
			c.status <- c.newErrorStatus(control.NewUserError(err))
		}
		c.user.ClearUserData()
		for _, p := range c.plugins {
			p.ClearUserData()
		}
		c.sendStopStatus()
		close(c.stoppedChan)
	}()

	// Init controller's server version
	c.serverVersion = c.user.Store().ServerVersion()

	// Early check that the server version is greater or equal than the initialVersion
	if !c.isVersionSupported(control.MinSupportedVersion) {
		c.sendFailStatus(fmt.Sprintf(
			"server version %q is lower than the minimum supported version %q",
			c.serverVersion.String(),
			control.MinSupportedVersion.String(),
		))
		return
	}

	initActions := []userAction{
		{
			run: c.loginOrSignUp,
		},
		{
			run: c.initialJoinTeam,
		},
	}

	for i := 0; i < len(initActions); i++ {
		select {
		case <-c.stopChan:
			return
		case <-time.After(control.PickIdleTimeMs(c.config.MinIdleTimeMs, c.config.AvgIdleTimeMs, 1.0)):
		}

		if resp := initActions[i].run(c.user); resp.Err != nil {
			c.status <- c.newErrorStatus(resp.Err)
			i--
		} else if resp.Info != "" {
			c.status <- c.newInfoStatus(resp.Info)
		}
	}

	// Make sure client config has been set.
	if len(c.user.Store().ClientConfig()) == 0 {
		c.sendFailStatus("the login init action should have populated the user config, but it is empty")
		return
	}

	var action *userAction
	var err error

	// Filter only actions that are available for the current server
	var supportedActions []userAction
	for _, action := range c.actionList {
		if c.isVersionSupported(action.minServerVersion) {
			supportedActions = append(supportedActions, action)
		}
	}

	for {
		select {
		case ia := <-c.injectedActionChan: // injected actions are run first
			action = &ia
		default:
			action, err = pickAction(supportedActions)
			if err != nil {
				panic(fmt.Sprintf("simulcontroller: failed to pick action %s", err.Error()))
			}
		}

		c.runAction(action)

		select {
		case <-c.stopChan:
			return
		case <-time.After(control.PickIdleTimeMs(c.config.MinIdleTimeMs, c.config.AvgIdleTimeMs, c.rate)):
		case ia := <-c.injectedActionChan: // run injected actions immediately
			c.runAction(&ia)
		}
	}
}

func (c *SimulController) RunHook(hookType plugins.HookType, u user.User, payload any) error {
	merr := merror.New()
	for _, plugin := range c.plugins {
		go func(p plugins.SimulController) {
			if err := p.RunHook(hookType, u, payload); err != nil {
				merr.Append(err)
			}
		}(plugin)
	}

	return merr.ErrorOrNil()
}

func (c *SimulController) runAction(action *userAction) {
	if action == nil {
		return
	}

	if resp := action.run(c.user); resp.Err != nil {
		c.status <- c.newErrorStatus(resp.Err)
	} else if resp.Info != "" {
		c.status <- c.newInfoStatus(resp.Info)
	}
}

// SetRate sets the relative speed of execution of actions by the user.
func (c *SimulController) SetRate(rate float64) error {
	if rate < 0 {
		return errors.New("rate should be a positive value")
	}
	c.rate = rate
	return nil
}

// Stop stops the controller.
func (c *SimulController) Stop() {
	close(c.stopChan)
	<-c.stoppedChan
	// re-initialize for the next use
	c.injectedActionChan = make(chan userAction, 10)
	c.stopChan = make(chan struct{})
	c.stoppedChan = make(chan struct{})
}

func (c *SimulController) sendFailStatus(reason string) {
	c.status <- control.UserStatus{ControllerId: c.id, User: c.user, Code: control.USER_STATUS_FAILED, Err: errors.New(reason)}
}

func (c *SimulController) sendStopStatus() {
	c.status <- control.UserStatus{ControllerId: c.id, User: c.user, Info: "user stopped", Code: control.USER_STATUS_STOPPED}
}

// InjectAction allows a named UserAction to be injected that is run once, at the next
// available opportunity. These actions can be injected via the coordinator via
// CLI or Rest API.
func (c *SimulController) InjectAction(actionID string) error {
	var action userAction
	var ok bool

	// include some actions that are not normally supported by SimulController
	switch actionID {
	case "Reload":
		action = userAction{
			name: "Reload",
			run:  func(_ user.User) control.UserActionResponse { return c.reload(false) },
		}
	default:
		action, ok = c.actionMap[actionID]
		if !ok {
			// Actions used to be named without a prefix: keep accepting the
			// old names of the core actions.
			action, ok = c.actionMap[corePrefix+sim.PrefixSeparator+actionID]
		}
		if !ok {
			mlog.Debug("Could not inject action for SimulController", mlog.String("action", actionID))
			return nil
		}
	}

	select {
	case c.injectedActionChan <- action:
		return nil
	default:
		return fmt.Errorf("action %s could not be queued: %w", actionID, control.ErrInjectActionQueueFull)
	}
}

func (c *SimulController) isVersionSupported(version semver.Version) bool {
	return version.LTE(c.serverVersion)
}

// ensure SimulController implements UserController interface
var _ control.UserController = (*SimulController)(nil)
