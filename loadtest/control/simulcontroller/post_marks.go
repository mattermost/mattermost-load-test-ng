// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See License.txt for license information.

package simulcontroller

import (
	"errors"
	"fmt"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/control"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/store/memstore"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/user"

	"github.com/mattermost/mattermost/server/public/model"
)

// Frequencies of the actions that mirror the pinned posts list, the saved posts
// list, pinning a post, marking a post as unread and muting a channel. They are
// only added to the action list when Config.EnablePostMarkActions is set.
//
// These values are NOT calibrated against production telemetry (see
// docs/coverage-frequency.md). They are intentionally far below the other
// actions: all five together add about 0.4% of the weight of the action list.
const (
	freqViewPinnedPosts = 0.02
	freqViewSavedPosts  = 0.02
	freqPinPost         = 0.005
	freqMarkPostUnread  = 0.01
	freqToggleMute      = 0.005

	// The webapp requests the saved posts with the default page size of
	// Client4.getFlaggedPosts (webapp/platform/client/src/client4.ts, PER_PAGE_DEFAULT).
	savedPostsPerPage = 60

	notifyPropMarkUnread = "mark_unread"
	markUnreadAll        = "all"
	markUnreadMention    = "mention"
)

// postMarkActions returns the actions added by EnablePostMarkActions.
func (c *SimulController) postMarkActions() []userAction {
	return []userAction{
		{
			name:             "ViewPinnedPosts",
			run:              viewPinnedPosts,
			frequency:        freqViewPinnedPosts,
			minServerVersion: control.MinSupportedVersion,
		},
		{
			name:             "ViewSavedPosts",
			run:              viewSavedPosts,
			frequency:        freqViewSavedPosts,
			minServerVersion: control.MinSupportedVersion,
		},
		{
			name:             "PinPost",
			run:              pinPost,
			frequency:        freqPinPost,
			minServerVersion: control.MinSupportedVersion,
		},
		{
			name:             "MarkPostUnread",
			run:              markPostUnread,
			frequency:        freqMarkPostUnread,
			minServerVersion: control.MinSupportedVersion,
		},
		{
			name:             "ToggleChannelMute",
			run:              toggleChannelMute,
			frequency:        freqToggleMute,
			minServerVersion: control.MinSupportedVersion,
		},
	}
}

// viewPinnedPosts models opening the pinned messages of the current channel in
// the RHS (webapp actions/views/rhs.ts showPinnedPosts ->
// mattermost-redux actions/search.ts getPinnedPosts).
func viewPinnedPosts(u user.User) control.UserActionResponse {
	channel, err := u.Store().CurrentChannel()
	if errors.Is(err, memstore.ErrChannelNotFound) {
		return control.UserActionResponse{Info: "current channel is not set"}
	} else if err != nil {
		return control.UserActionResponse{Err: control.NewUserError(err)}
	}

	list, err := u.GetPinnedPosts(channel.Id)
	if err != nil {
		return control.UserActionResponse{Err: control.NewUserError(err)}
	}

	if err := fetchPostListInfo(u, list); err != nil {
		return control.UserActionResponse{Err: control.NewUserError(err)}
	}

	return control.UserActionResponse{Info: fmt.Sprintf("found %d pinned posts in channel %s", len(list.Posts), channel.Id)}
}

// viewSavedPosts models opening the saved messages in the RHS (webapp
// actions/views/rhs.ts showFlaggedPosts -> mattermost-redux actions/search.ts
// getFlaggedPosts).
func viewSavedPosts(u user.User) control.UserActionResponse {
	list, err := u.GetFlaggedPosts(0, savedPostsPerPage)
	if err != nil {
		return control.UserActionResponse{Err: control.NewUserError(err)}
	}

	if err := fetchPostListInfo(u, list); err != nil {
		return control.UserActionResponse{Err: control.NewUserError(err)}
	}

	return control.UserActionResponse{Info: fmt.Sprintf("found %d saved posts", len(list.Posts))}
}

// fetchPostListInfo mirrors what the webapp does after receiving a list of posts
// that it shows outside of a channel (mattermost-redux actions/posts.ts
// getMentionsAndStatusesForPosts and actions/search.ts getMissingChannelsFromPosts):
// it loads the profiles and statuses of the authors it does not know, the
// profiles of mentioned users and the channels of the posts it does not know.
//
// Unlike fetchPostsInfo it does not request profile pictures or file
// thumbnails (the browser fetches and caches those by itself) and it does not
// put the posts in the store: they are not a contiguous part of a channel and
// would break the logic that pages through the stored posts of a channel.
//
// Not modeled: the webapp also loads the membership of a post's channel when
// it does not know it (getChannelAndMyMember, getChannelMembers).
func fetchPostListInfo(u user.User, list *model.PostList) error {
	if list == nil || len(list.Posts) == 0 {
		return nil
	}

	var missingUsers, missingStatuses, missingUsernames, missingChannels []string
	seenUsers := map[string]bool{}
	seenStatuses := map[string]bool{}
	seenUsernames := map[string]bool{}
	seenChannels := map[string]bool{}

	for _, id := range list.Order {
		post, ok := list.Posts[id]
		if !ok {
			continue
		}

		if username := extractMentionFromMessage(post.Message); username != "" && !seenUsernames[username] {
			missingUsernames = append(missingUsernames, username)
			seenUsernames[username] = true
		}

		if status, err := u.Store().Status(post.UserId); err != nil {
			return err
		} else if status.UserId == "" && !seenStatuses[post.UserId] {
			missingStatuses = append(missingStatuses, post.UserId)
			seenStatuses[post.UserId] = true
		}

		// The webapp does not load the profile of the current user.
		if post.UserId != u.Store().Id() {
			if user, err := u.Store().GetUser(post.UserId); err != nil {
				return err
			} else if user.Id == "" && !seenUsers[post.UserId] {
				missingUsers = append(missingUsers, post.UserId)
				seenUsers[post.UserId] = true
			}
		}

		if !seenChannels[post.ChannelId] {
			seenChannels[post.ChannelId] = true
			// The store returns a nil channel (and no error) for unknown ids.
			if ch, err := u.Store().Channel(post.ChannelId); err != nil {
				return err
			} else if ch == nil {
				missingChannels = append(missingChannels, post.ChannelId)
			}
		}
	}

	if len(missingUsers) > 0 {
		if _, err := u.GetUsersByIds(missingUsers, 0); err != nil {
			return err
		}
	}

	if len(missingStatuses) > 0 {
		if err := u.GetUsersStatusesByIds(missingStatuses); err != nil {
			return err
		}
	}

	if len(missingUsernames) > 0 {
		if _, err := u.GetUsersByUsernames(missingUsernames); err != nil {
			return err
		}
	}

	for _, id := range missingChannels {
		if err := u.GetChannel(id); err != nil {
			return err
		}
	}

	return nil
}

// pinPost models pinning a post of the current channel from the post menu
// (webapp actions/post_actions.ts pinPost -> POST /posts/{id}/pin). It only
// pins posts that are not pinned yet, as the menu offers "Pin" only for those.
func pinPost(u user.User) control.UserActionResponse {
	channel, err := u.Store().CurrentChannel()
	if errors.Is(err, memstore.ErrChannelNotFound) {
		return control.UserActionResponse{Info: "current channel is not set"}
	} else if err != nil {
		return control.UserActionResponse{Err: control.NewUserError(err)}
	}

	post, err := u.Store().RandomPostForChannel(channel.Id)
	if errors.Is(err, memstore.ErrPostNotFound) {
		return control.UserActionResponse{Info: fmt.Sprintf("no post in channel %s", channel.Id)}
	} else if err != nil {
		return control.UserActionResponse{Err: control.NewUserError(err)}
	}
	if post.IsPinned {
		return control.UserActionResponse{Info: fmt.Sprintf("post %s is already pinned", post.Id)}
	}

	if err := u.PinPost(post.Id); err != nil {
		return control.UserActionResponse{Err: control.NewUserError(err)}
	}

	return control.UserActionResponse{Info: fmt.Sprintf("pinned post %s", post.Id)}
}

// markPostUnread models "Mark as Unread" in the post menu (webapp
// actions/post_actions.ts markPostAsUnread -> mattermost-redux actions/posts.ts
// setUnreadPost). The webapp always sends collapsed_threads_supported=true
// (webapp/platform/client/src/client4.ts markPostAsUnread).
func markPostUnread(u user.User) control.UserActionResponse {
	channel, err := u.Store().CurrentChannel()
	if errors.Is(err, memstore.ErrChannelNotFound) {
		return control.UserActionResponse{Info: "current channel is not set"}
	} else if err != nil {
		return control.UserActionResponse{Err: control.NewUserError(err)}
	}

	post, err := u.Store().RandomPostForChannel(channel.Id)
	if errors.Is(err, memstore.ErrPostNotFound) {
		return control.UserActionResponse{Info: fmt.Sprintf("no post in channel %s", channel.Id)}
	} else if err != nil {
		return control.UserActionResponse{Err: control.NewUserError(err)}
	}

	if err := u.SetPostUnread(post.Id, true); err != nil {
		return control.UserActionResponse{Err: control.NewUserError(err)}
	}

	return control.UserActionResponse{Info: fmt.Sprintf("marked post %s as unread", post.Id)}
}

// toggleChannelMute models the "Mute Channel"/"Unmute Channel" item of the
// channel header menu (webapp components/channel_header_menu/menu_items/toggle_mute_channel.tsx):
// it sets mark_unread to "mention" on a channel that is not muted and back to
// "all" on a muted one, so users do not end up with every channel muted.
func toggleChannelMute(u user.User) control.UserActionResponse {
	channel, err := u.Store().CurrentChannel()
	if errors.Is(err, memstore.ErrChannelNotFound) {
		return control.UserActionResponse{Info: "current channel is not set"}
	} else if err != nil {
		return control.UserActionResponse{Err: control.NewUserError(err)}
	}

	member, err := u.Store().ChannelMember(channel.Id, u.Store().Id())
	if err != nil {
		return control.UserActionResponse{Err: control.NewUserError(err)}
	}
	if member.ChannelId == "" {
		return control.UserActionResponse{Info: fmt.Sprintf("no membership stored for channel %s", channel.Id)}
	}

	newLevel := markUnreadMention
	if member.NotifyProps[notifyPropMarkUnread] == markUnreadMention {
		newLevel = markUnreadAll
	}

	if err := u.UpdateChannelNotifyProps(channel.Id, map[string]string{notifyPropMarkUnread: newLevel}); err != nil {
		return control.UserActionResponse{Err: control.NewUserError(err)}
	}

	return control.UserActionResponse{Info: fmt.Sprintf("set mark_unread to %s in channel %s", newLevel, channel.Id)}
}
