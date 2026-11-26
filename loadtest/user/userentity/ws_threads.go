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
	teamId := ev.GetBroadcast().TeamId
	prevMentions, hasPrevMentions := eventInt64(ev, "previous_unread_mentions")
	prevReplies, hasPrevReplies := eventInt64(ev, "previous_unread_replies")

	var actions [2]store.Action
	n := 0

	old, err := ue.store.Thread(thread.PostId)
	stored := err == nil
	if stored {
		actions[n] = store.Action{
			Type: store.ThreadsReceivedThread,
			Data: &store.ThreadReceived{
				Thread: &store.ThreadResponseWrapped{ThreadResponse: *thread, LastUpdateAt: old.LastUpdateAt},
				TeamId: teamId,
			},
		}
		n++
		prevMentions, prevReplies = old.UnreadMentions, old.UnreadReplies
	}

	// Update the thread read state only if the previous unread values are
	// known: otherwise fetching a thread would skew the counts.
	if stored || (hasPrevMentions && hasPrevReplies) {
		var channelId string
		if thread.Post != nil {
			channelId = thread.Post.ChannelId
		}
		actions[n] = store.Action{
			Type: store.ThreadsReadChangedThread,
			Data: &store.ThreadReadChanged{
				Id:                 thread.PostId,
				TeamId:             teamId,
				ChannelId:          channelId,
				ChannelType:        ue.channelType(channelId),
				LastViewedAt:       thread.LastViewedAt,
				PrevUnreadMentions: prevMentions,
				NewUnreadMentions:  thread.UnreadMentions,
				PrevUnreadReplies:  prevReplies,
				NewUnreadReplies:   thread.UnreadReplies,
				IsUrgent:           thread.IsUrgent,
			},
		}
		n++
	}

	switch n {
	case 0:
	case 1:
		ue.store.Dispatch(actions[0])
	default:
		ue.store.BatchActions(actions[:n]...)
	}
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
		if thread, err := ue.store.Thread(threadId); err == nil {
			p.PrevUnreadMentions = thread.UnreadMentions
			p.PrevUnreadReplies = thread.UnreadReplies
			p.IsUrgent = thread.IsUrgent
		}
		ue.store.Dispatch(store.Action{Type: store.ThreadsReadChangedThread, Data: p})
		return
	}

	if channelId := broadcast.ChannelId; channelId != "" {
		ch, ok := ue.storedChannel(channelId)
		if !ok {
			return
		}
		threads, err := ue.store.ThreadsSorted(false, false)
		if err != nil {
			return
		}
		var actions []store.Action
		for _, thread := range threads {
			if thread.Post == nil || thread.Post.ChannelId != channelId {
				continue
			}
			actions = append(actions, store.Action{
				Type: store.ThreadsReadChangedThread,
				Data: &store.ThreadReadChanged{
					Id:           thread.PostId,
					TeamId:       ch.TeamId,
					ChannelId:    channelId,
					LastViewedAt: timestamp,
					IsUrgent:     thread.IsUrgent,
				},
			})
		}
		if len(actions) > 0 {
			ue.store.BatchActions(actions...)
		}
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
