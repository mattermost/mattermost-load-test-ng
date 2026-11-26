// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package userentity

import (
	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/shared/mlog"
)

// channelType returns the type of the channel, if stored.
func (ue *UserEntity) channelType(channelId string) model.ChannelType {
	if ch, ok := ue.storedChannel(channelId); ok {
		return ch.Type
	}
	return ""
}

// handleThreadUpdatedEvent handles the thread_updated event (collapsed reply
// threads only). Only stored threads are updated, but the counters of the team
// are kept in sync anyway.
// Mirrors handleThreadUpdated and handleThreadArrived of websocket_actions.
func (ue *UserEntity) handleThreadUpdatedEvent(ev *model.WebSocketEvent) {
	if !ue.store.CollapsedThreadsEnabled() {
		return
	}
	thread, err := decodeEventString[model.ThreadResponse](ev, "thread")
	if err != nil {
		mlog.Warn("userentity: failed to decode thread_updated event", mlog.Err(err))
		return
	}
	if thread.PostId == "" {
		return
	}
	var channelType model.ChannelType
	if thread.Post != nil {
		channelType = ue.channelType(thread.Post.ChannelId)
	}
	p := &store.ThreadUpdatedFromWebSocket{Thread: thread, TeamId: ev.GetBroadcast().TeamId, ChannelType: channelType}
	var hasMentions, hasReplies bool
	p.PrevUnreadMentions, hasMentions = eventInt64(ev, "previous_unread_mentions")
	p.PrevUnreadReplies, hasReplies = eventInt64(ev, "previous_unread_replies")
	p.HasPrev = hasMentions && hasReplies
	// Whether the thread is stored, and its previous counts, are resolved by
	// the reducer under the lock of the store.
	ue.store.Dispatch(store.Action{Type: store.ThreadsUpdatedFromWebSocket, Data: p})
}

// handleThreadReadChangedEvent handles the thread_read_changed event (collapsed
// reply threads only): one thread, all the threads of a channel or all the
// threads of a team were marked as read.
// Mirrors handleThreadReadChanged of websocket_actions.
func (ue *UserEntity) handleThreadReadChangedEvent(ev *model.WebSocketEvent) {
	if !ue.store.CollapsedThreadsEnabled() {
		return
	}
	broadcast := ev.GetBroadcast()
	timestamp, _ := eventInt64(ev, "timestamp")

	if threadId := eventString(ev, "thread_id"); threadId != "" {
		channelId := eventString(ev, "channel_id")
		p := &store.ThreadReadChanged{
			Id:           threadId,
			TeamId:       broadcast.TeamId,
			ChannelId:    channelId,
			ChannelType:  ue.channelType(channelId),
			LastViewedAt: timestamp,
		}
		p.PrevUnreadMentions, _ = eventInt64(ev, "previous_unread_mentions")
		p.NewUnreadMentions, _ = eventInt64(ev, "unread_mentions")
		p.PrevUnreadReplies, _ = eventInt64(ev, "previous_unread_replies")
		p.NewUnreadReplies, _ = eventInt64(ev, "unread_replies")
		// The previous counts of a stored thread are read by the reducer.
		p.UseStoredPrev = true
		ue.store.Dispatch(store.Action{Type: store.ThreadsReadChangedThread, Data: p})
		return
	}

	if channelId := broadcast.ChannelId; channelId != "" {
		ch, ok := ue.storedChannel(channelId)
		if !ok {
			return
		}
		ue.store.Dispatch(store.Action{
			Type: store.ThreadsAllChannelThreadsRead,
			Data: &store.AllChannelThreadsRead{ChannelId: channelId, TeamId: ch.TeamId, Timestamp: timestamp},
		})
		return
	}

	if broadcast.TeamId != "" {
		ue.store.Dispatch(store.Action{Type: store.ThreadsAllTeamThreadsRead, Data: &store.AllTeamThreadsRead{TeamId: broadcast.TeamId}})
	}
}

// handleThreadFollowChangedEvent handles the thread_follow_changed event
// (collapsed reply threads only). Unlike the webapp, a followed thread that is
// not stored is not fetched.
// Mirrors handleThreadFollowChanged of websocket_actions.
func (ue *UserEntity) handleThreadFollowChangedEvent(ev *model.WebSocketEvent) {
	if !ue.store.CollapsedThreadsEnabled() {
		return
	}
	threadId := eventString(ev, "thread_id")
	if threadId == "" {
		return
	}
	following, _ := ev.GetData()["state"].(bool)
	ue.store.Dispatch(store.Action{
		Type: store.ThreadsFollowChangedThread,
		Data: &store.ThreadFollowChanged{Id: threadId, TeamId: ev.GetBroadcast().TeamId, Following: following},
	})
}
