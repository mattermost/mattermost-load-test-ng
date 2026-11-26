// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package userentity

import (
	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/shared/mlog"
)

// shouldStorePost returns whether a post received through the WebSocket has to
// be stored (when it has an id and a channel): only the posts of the current channel are, unless
// Config.StoreAllPostsFromWS is set.
func shouldStorePost(ue *UserEntity, post *model.Post) bool {
	if post.Id == "" || post.ChannelId == "" {
		return false
	}
	return ue.config.StoreAllPostsFromWS || ue.store.CurrentChannelId() == post.ChannelId
}

// isPostStored returns whether the post is in the store.
func (ue *UserEntity) isPostStored(postId string) bool {
	_, err := ue.store.UserForPost(postId)
	return err == nil
}

// handleNewPostEvent handles the posted event.
// Mirrors handleNewPostEvent of websocket_actions.
func (ue *UserEntity) handleNewPostEvent(ev *model.WebSocketEvent) {
	post, err := decodeEventString[model.Post](ev, "post")
	if err != nil {
		mlog.Warn("userentity: failed to decode posted event", mlog.Err(err))
		return
	}

	var actions [2]store.Action
	n := 0
	if shouldStorePost(ue, post) {
		actions[n] = store.Action{Type: store.PostsReceivedNewPost, Data: post}
		n++
	}

	// Since status updates aren't real time, assume another user is online if
	// they have posted and the server did not say otherwise.
	if setOnline, _ := ev.GetData()["set_online"].(bool); setOnline && post.UserId != ue.store.CurrentUserId() {
		if manual, _ := ue.store.IsManualStatusForUserId(post.UserId); !manual {
			actions[n] = store.Action{
				Type: store.UsersReceivedStatuses,
				Data: map[string]string{post.UserId: model.StatusOnline},
			}
			n++
		}
	}

	switch n {
	case 0:
	case 1:
		ue.store.Dispatch(actions[0])
	default:
		ue.store.BatchActions(actions[:n]...)
	}
}

// handlePostEditEvent handles the post_edited event.
// Mirrors handlePostEditEvent of websocket_actions.
func (ue *UserEntity) handlePostEditEvent(ev *model.WebSocketEvent) {
	post, err := decodeEventString[model.Post](ev, "post")
	if err != nil {
		mlog.Warn("userentity: failed to decode post_edited event", mlog.Err(err))
		return
	}
	if shouldStorePost(ue, post) || ue.isPostStored(post.Id) {
		ue.store.ReceivedPost(post)
	}
}

// handlePostDeleteEvent handles the post_deleted event.
// Mirrors handlePostDeleteEvent of websocket_actions.
func (ue *UserEntity) handlePostDeleteEvent(ev *model.WebSocketEvent) {
	post, err := decodeEventString[model.Post](ev, "post")
	if err != nil {
		mlog.Warn("userentity: failed to decode post_deleted event", mlog.Err(err))
		return
	}
	if ue.isPostStored(post.Id) {
		ue.store.PostDeleted(post)
	}
}

// handleReactionAddedEvent handles the reaction_added event.
// Mirrors handleReactionAddedEvent of websocket_actions.
func (ue *UserEntity) handleReactionAddedEvent(ev *model.WebSocketEvent) {
	reaction, err := decodeEventString[model.Reaction](ev, "reaction")
	if err != nil {
		mlog.Warn("userentity: failed to decode reaction_added event", mlog.Err(err))
		return
	}
	if ue.isPostStored(reaction.PostId) {
		ue.store.ReceivedReaction(reaction)
	}
}

// handleReactionRemovedEvent handles the reaction_removed event.
// Mirrors handleReactionRemovedEvent of websocket_actions.
func (ue *UserEntity) handleReactionRemovedEvent(ev *model.WebSocketEvent) {
	reaction, err := decodeEventString[model.Reaction](ev, "reaction")
	if err != nil {
		mlog.Warn("userentity: failed to decode reaction_removed event", mlog.Err(err))
		return
	}
	if ue.isPostStored(reaction.PostId) {
		ue.store.ReactionDeleted(reaction)
	}
}
