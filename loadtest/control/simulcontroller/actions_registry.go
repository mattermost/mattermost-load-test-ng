// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See License.txt for license information.

package simulcontroller

import (
	"context"
	"errors"
	"fmt"

	"github.com/blang/semver"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/control"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/sim"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/user"
)

const (
	// corePrefix is the prefix of the names of the actions implemented by the
	// simulative controller itself.
	corePrefix = "core"
)

// controllerContextKey is the key under which the controller running an action
// is stored in the context the action is run with.
type controllerContextKey struct{}

// withController returns a context carrying the controller.
//
// Core actions are still methods of the controller, which they use to report
// statuses and to access its configuration, so they need a way to reach it from
// the generic signature of [sim.Action].
func withController(ctx context.Context, c *SimulController) context.Context {
	return context.WithValue(ctx, controllerContextKey{}, c)
}

// controllerFrom returns the controller carried by the context, if any.
func controllerFrom(ctx context.Context) *SimulController {
	c, _ := ctx.Value(controllerContextKey{}).(*SimulController)
	return c
}

var errNoController = errors.New("the action was run without a simulative controller")

// toResult converts the response of an action into a [sim.Result].
func toResult(resp control.UserActionResponse) sim.Result {
	return sim.Result{Info: resp.Info, Err: resp.Err}
}

// toResponse converts a [sim.Result] into the response of an action.
func toResponse(res sim.Result) control.UserActionResponse {
	return control.UserActionResponse{Info: res.Info, Err: res.Err}
}

// asUser casts the generic user an action is run for.
func asUser(u sim.User) (user.User, error) {
	typed, ok := u.(user.User)
	if !ok {
		return nil, fmt.Errorf("unexpected type %T for the user running the action", u)
	}
	return typed, nil
}

// registerCoreFunc registers a core action, with the given weight, out of a
// function that does not need the controller.
func registerCoreFunc(name string, minServerVersion semver.Version, weight sim.Weight, run control.UserAction) {
	sim.Register(sim.Action{
		Name:             corePrefix + sim.PrefixSeparator + name,
		MinServerVersion: minServerVersion,
		Run: func(_ context.Context, u sim.User) sim.Result {
			typed, err := asUser(u)
			if err != nil {
				return sim.Result{Err: err}
			}
			return toResult(run(typed))
		},
	}, weight)
}

// registerCoreMethod registers a core action, with the given weight, out of a
// method of the controller. The controller is taken from the context the action
// is run with.
func registerCoreMethod(name string, minServerVersion semver.Version, weight sim.Weight, run func(c *SimulController, u user.User) control.UserActionResponse) {
	sim.Register(sim.Action{
		Name:             corePrefix + sim.PrefixSeparator + name,
		MinServerVersion: minServerVersion,
		Run: func(ctx context.Context, u sim.User) sim.Result {
			c := controllerFrom(ctx)
			if c == nil {
				return sim.Result{Err: errNoController}
			}
			typed, err := asUser(u)
			if err != nil {
				return sim.Result{Err: err}
			}
			return toResult(run(c, typed))
		},
	}, weight)
}

func init() {
	// All actions are required to contain a valid minServerVersion:
	//   - If the action is present in server versions equal or older than
	//     control.MinSupportedVersion, use control.MinSupportedVersion.
	//   - If the action is not released in any stable version of the
	//     server, use control.UnreleasedVersion
	//
	// The weight of each action is its frequency: how often it is picked
	// relative to the others. A weight of 0 turns the action off.
	registerCoreMethod("SwitchChannel", control.MinSupportedVersion, 6.5219, (*SimulController).switchChannel)
	registerCoreMethod("SwitchTeam", control.MinSupportedVersion, 0.0001, (*SimulController).switchTeam)
	registerCoreMethod("ScrollChannel", control.MinSupportedVersion, 1.9873, (*SimulController).scrollChannel)
	registerCoreFunc("OpenDirectOrGroupChannel", control.MinSupportedVersion, 0.9843, openDirectOrGroupChannel)
	registerCoreFunc("UnreadCheck", control.MinSupportedVersion, 1, unreadCheck)
	registerCoreMethod("CreatePost", control.MinSupportedVersion, 1, (*SimulController).createPost)
	registerCoreMethod("JoinChannel", control.MinSupportedVersion, 0.0049, (*SimulController).joinChannel)
	registerCoreMethod("SearchChannels", control.MinSupportedVersion, 0.0150, (*SimulController).searchChannels)
	registerCoreMethod("AddReaction", control.MinSupportedVersion, 0.1306, (*SimulController).addReaction)
	registerCoreMethod("FullReload", control.MinSupportedVersion, 0.0008, (*SimulController).fullReload)
	registerCoreMethod("CreateDirectChannel", control.MinSupportedVersion, 0.0055, (*SimulController).createDirectChannel)
	registerCoreMethod("LogoutLogin", control.MinSupportedVersion, 0.0006, (*SimulController).logoutLogin)
	registerCoreFunc("SearchUsers", control.MinSupportedVersion, 0.0320, searchUsers)
	registerCoreFunc("SearchPosts", control.MinSupportedVersion, 0.0218, searchPosts)
	registerCoreFunc("SearchPostsAllTeams", semver.MustParse("10.7.0"), 0.0109, searchPostsAllTeams)
	registerCoreMethod("CreatePostReminder", control.MinSupportedVersion, 0.0005, (*SimulController).createPostReminder) // 7.3.0
	registerCoreFunc("EditPost", control.MinSupportedVersion, 0.0400, editPost)
	registerCoreFunc("DeletePost", control.MinSupportedVersion, 0.0049, deletePost)
	registerCoreMethod("UpdateCustomStatus", control.MinSupportedVersion, 0.0028, (*SimulController).updateCustomStatus)       // 5.33.0
	registerCoreMethod("RemoveCustomStatus", control.MinSupportedVersion, 0.0026, (*SimulController).removeCustomStatus)       // 5.33.0
	registerCoreMethod("CreateSidebarCategory", control.MinSupportedVersion, 0.0001, (*SimulController).createSidebarCategory) // 5.26.0
	registerCoreMethod("UpdateSidebarCategory", control.MinSupportedVersion, 0.0040, (*SimulController).updateSidebarCategory) // 5.26.0
	registerCoreMethod("UpdateCustomAttribute", semver.MustParse("10.9.0"), 0.0040, (*SimulController).updateCustomAttribute)
	registerCoreFunc("SearchGroupChannels", control.MinSupportedVersion, 0.0204, searchGroupChannels) // 5.14.0
	registerCoreMethod("CreateGroupChannel", control.MinSupportedVersion, 0.0029, (*SimulController).createGroupChannel)
	registerCoreFunc("CreatePrivateChannel", control.MinSupportedVersion, 0.0002, createPrivateChannel)
	registerCoreFunc("CreatePublicChannel", control.MinSupportedVersion, 0.0001, createPublicChannel)
	registerCoreMethod("ViewGlobalThreads", control.MinSupportedVersion, 0.6023, (*SimulController).viewGlobalThreads)                   // 5.37.0
	registerCoreMethod("FollowThread", control.MinSupportedVersion, 0.0005, (*SimulController).followThread)                             // 5.37.0
	registerCoreMethod("UnfollowThread", control.MinSupportedVersion, 0.0050, (*SimulController).unfollowThread)                         // 5.37.0
	registerCoreMethod("ViewThread", control.MinSupportedVersion, 0.2841, (*SimulController).viewThread)                                 // 5.37.0
	registerCoreMethod("MarkAllThreadsInTeamAsRead", control.MinSupportedVersion, 0.0001, (*SimulController).markAllThreadsInTeamAsRead) // 5.37.0
	registerCoreMethod("UpdateThreadRead", control.MinSupportedVersion, 0.3236, (*SimulController).updateThreadRead)                     // 5.37.0
	registerCoreFunc("CreateAckPost", semver.MustParse("8.0.0"), 0.0001, control.CreateAckPost)
	registerCoreFunc("AckToPost", semver.MustParse("8.0.0"), 0.0001, control.AckToPost)
	registerCoreFunc("CreatePersistentNotificationPost", semver.MustParse("8.0.0"), 0.0001, control.CreatePersistentNotificationPost)
	registerCoreMethod("ClickUserProfile", control.MinSupportedVersion, 0.03, (*SimulController).openUserProfile)       // 5.37.0
	registerCoreMethod("ClickPermalink", control.MinSupportedVersion, 0.3, (*SimulController).openPermalink)            // 5.37.0
	registerCoreMethod("ReconnectWebSocket", control.MinSupportedVersion, 0.144, (*SimulController).reconnectWebSocket) // 5.37.0
	registerCoreMethod("GenerateUserReport", semver.MustParse("8.0.0"), 0.0001, (*SimulController).generateUserReport)
	registerCoreMethod("UpsertDraft", control.MinSupportedVersion, 0.504, (*SimulController).upsertDraft)                                // 7.7.0
	registerCoreMethod("GetDrafts", control.MinSupportedVersion, 0.037, (*SimulController).getDrafts)                                    // 7.7.0
	registerCoreMethod("DeleteDraft", control.MinSupportedVersion, 1.41, (*SimulController).deleteDraft)                                 // 7.7.0
	registerCoreMethod("AddChannelBookmark", semver.MustParse("10.0.0"), 0.0003, (*SimulController).addChannelBookmark)                  // https://mattermost.atlassian.net/browse/MM-61131
	registerCoreMethod("UpdateOrAddChannelBookark", semver.MustParse("10.0.0"), 0.0002, (*SimulController).updateBookmark)               // https://mattermost.atlassian.net/browse/MM-61131
	registerCoreMethod("UpdateChannelBookarkSortOrder", semver.MustParse("10.0.0"), 0.0002, (*SimulController).updateBookmarksSortOrder) // https://mattermost.atlassian.net/browse/MM-61131
	registerCoreMethod("DeleteChannelBookark", semver.MustParse("10.0.0"), 0.0001, (*SimulController).deleteBookmark)                    // https://mattermost.atlassian.net/browse/MM-61131
	registerCoreMethod("CreateScheduledPost", semver.MustParse("10.3.0"), 0.001, (*SimulController).createScheduledPost)
	registerCoreMethod("UpdateScheduledPost", semver.MustParse("10.3.0"), 0.001, (*SimulController).updateScheduledPost)
	registerCoreMethod("DeleteScheduledPost", semver.MustParse("10.3.0"), 0.001, (*SimulController).deleteScheduledPost)
	registerCoreMethod("SendScheduledPost", semver.MustParse("10.3.0"), 0.001, (*SimulController).sendScheduledPostNow)
	registerCoreFunc("ViewPinnedPosts", control.MinSupportedVersion, 0.0022, viewPinnedPosts)
	registerCoreFunc("ViewSavedPosts", control.MinSupportedVersion, 0.019, viewSavedPosts)
	registerCoreFunc("PinPost", control.MinSupportedVersion, 0.0003, pinPost)
	registerCoreFunc("MarkPostUnread", control.MinSupportedVersion, 0.013, markPostUnread)
	registerCoreFunc("ToggleChannelMute", control.MinSupportedVersion, 0.00025, toggleChannelMute)
}
