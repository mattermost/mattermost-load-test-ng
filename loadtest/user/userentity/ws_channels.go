// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package userentity

import (
	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/shared/mlog"
)

// eventString returns the string found under key in the data of the event, or "".
func eventString(ev *model.WebSocketEvent, key string) string {
	s, _ := ev.GetData()[key].(string)
	return s
}

// eventInt64 returns the number found under key in the data of the event.
// Numbers decoded from JSON are float64.
func eventInt64(ev *model.WebSocketEvent, key string) (int64, bool) {
	switch v := ev.GetData()[key].(type) {
	case float64:
		return int64(v), true
	case int64:
		return v, true
	case int:
		return int64(v), true
	}
	return 0, false
}

// storedChannel returns the channel if it is stored.
func (ue *UserEntity) storedChannel(channelId string) (*model.Channel, bool) {
	if channelId == "" {
		return nil, false
	}
	ch, err := ue.store.Channel(channelId)
	return ch, err == nil && ch != nil
}

// handleChannelUpdatedEvent handles the channel_updated event. Only stored
// channels are updated.
// Mirrors handleChannelUpdatedEvent of websocket_actions.
func (ue *UserEntity) handleChannelUpdatedEvent(ev *model.WebSocketEvent) {
	channel, err := decodeEventString[model.Channel](ev, "channel")
	if err != nil {
		mlog.Warn("userentity: failed to decode channel_updated event", mlog.Err(err))
		return
	}
	if _, ok := ue.storedChannel(channel.Id); ok {
		ue.store.ReceivedChannel(channel)
	}
}

// handleChannelDeletedEvent handles the channel_deleted event.
// Mirrors handleChannelDeletedEvent of websocket_actions.
func (ue *UserEntity) handleChannelDeletedEvent(ev *model.WebSocketEvent) {
	channelId := eventString(ev, "channel_id")
	if channelId == "" {
		return
	}
	deleteAt, _ := eventInt64(ev, "delete_at")
	ue.store.ReceivedChannelDeleted(channelId, deleteAt)
}

// handleChannelRestoredEvent handles the channel_restored event.
// Mirrors handleChannelUnarchivedEvent of websocket_actions.
func (ue *UserEntity) handleChannelRestoredEvent(ev *model.WebSocketEvent) {
	if channelId := eventString(ev, "channel_id"); channelId != "" {
		ue.store.ReceivedChannelUnarchived(channelId)
	}
}

// handleChannelMemberUpdatedEvent handles the channel_member_updated event.
// Mirrors handleChannelMemberUpdatedEvent of websocket_actions.
func (ue *UserEntity) handleChannelMemberUpdatedEvent(ev *model.WebSocketEvent) {
	member, err := decodeEventString[model.ChannelMember](ev, "channelMember")
	if err != nil {
		mlog.Warn("userentity: failed to decode channel_member_updated event", mlog.Err(err))
		return
	}
	if member.UserId == ue.store.CurrentUserId() {
		ue.store.ReceivedMyChannelMember(member)
	}
}

// handleUserAddedEvent handles the user_added event. The membership and the
// stats of stored channels are updated. When the added user is the current one
// the event does not have the channel nor the member, which the webapp fetches:
// that is left to the controllers.
// Mirrors handleUserAddedEvent of websocket_actions.
func (ue *UserEntity) handleUserAddedEvent(ev *model.WebSocketEvent) {
	channelId := ev.GetBroadcast().ChannelId
	userId := eventString(ev, "user_id")
	if userId == "" || userId == ue.store.CurrentUserId() {
		return
	}
	if _, ok := ue.storedChannel(channelId); ok {
		ue.store.ChannelMemberAdded(&model.ChannelMember{ChannelId: channelId, UserId: userId})
	}
}

// handleUserRemovedEvent handles the user_removed event: the current user
// leaves the channel, and for the others only the membership is removed.
// Mirrors handleUserRemovedEvent of websocket_actions.
func (ue *UserEntity) handleUserRemovedEvent(ev *model.WebSocketEvent) {
	me := ue.store.CurrentUserId()
	if channelId := eventString(ev, "channel_id"); channelId != "" && ev.GetBroadcast().UserId == me {
		ue.store.LeaveChannel(channelId)
		return
	}

	channelId := ev.GetBroadcast().ChannelId
	userId := eventString(ev, "user_id")
	if channelId == "" || userId == "" {
		return
	}
	if userId == me {
		ue.store.LeaveChannel(channelId)
		return
	}
	ue.store.ChannelMemberRemoved(channelId, userId)
}

// handlePostUnreadEvent handles the post_unread event.
// Mirrors handlePostUnreadEvent of websocket_actions.
func (ue *UserEntity) handlePostUnreadEvent(ev *model.WebSocketEvent) {
	channelId := ev.GetBroadcast().ChannelId
	if channelId == "" {
		return
	}
	p := store.PostUnreadPayload{ChannelId: channelId}
	p.LastViewedAt, _ = eventInt64(ev, "last_viewed_at")
	p.MsgCount, _ = eventInt64(ev, "msg_count")
	p.MsgCountRoot, _ = eventInt64(ev, "msg_count_root")
	p.MentionCount, _ = eventInt64(ev, "mention_count")
	p.MentionCountRoot, _ = eventInt64(ev, "mention_count_root")
	p.UrgentMentionCount, _ = eventInt64(ev, "urgent_mention_count")
	ue.store.PostUnreadSuccess(p)
}

// handleMultipleChannelsViewedEvent handles the multiple_channels_viewed
// event, marking the stored channels as read.
// Mirrors handleMultipleChannelsViewedEvent of websocket_actions, which uses
// actionsToMarkChannelAsRead.
func (ue *UserEntity) handleMultipleChannelsViewedEvent(ev *model.WebSocketEvent) {
	if ev.GetBroadcast().UserId != ue.store.CurrentUserId() {
		return
	}
	times, err := decodeEventObject[map[string]int64](ev, "channel_times")
	if err != nil {
		mlog.Warn("userentity: failed to decode multiple_channels_viewed event", mlog.Err(err))
		return
	}

	var actions []store.Action
	for channelId, viewedAt := range *times {
		member, ok := ue.store.MyChannelMember(channelId)
		if !ok {
			continue
		}
		if _, ok := ue.storedChannel(channelId); !ok {
			continue
		}

		msgs := store.ChannelCountsChange{ChannelId: channelId}
		if mc, ok := ue.store.ChannelMessageCount(channelId); ok {
			msgs.Amount = mc.Total - member.MsgCount
			msgs.AmountRoot = mc.Root - member.MsgCountRoot
		}
		actions = append(actions,
			store.Action{Type: store.ChannelsDecrementUnreadMsgCount, Data: msgs},
			store.Action{Type: store.ChannelsDecrementUnreadMentionCount, Data: store.ChannelCountsChange{
				ChannelId:    channelId,
				Amount:       member.MentionCount,
				AmountRoot:   member.MentionCountRoot,
				AmountUrgent: member.UrgentMentionCount,
			}},
			store.Action{Type: store.ChannelsReceivedLastViewedAt, Data: store.LastViewedAtPayload{ChannelId: channelId, LastViewedAt: viewedAt}},
		)
	}
	if len(actions) > 0 {
		ue.store.BatchActions(actions...)
	}
}

// handleSidebarCategoryCreatedEvent handles the sidebar_category_created
// event. The event only has the id of the category, which the webapp fetches
// along with the rest of the categories, so there is nothing to store.
// Mirrors handleSidebarCategoryCreated of websocket_actions.
func (ue *UserEntity) handleSidebarCategoryCreatedEvent(ev *model.WebSocketEvent) {}

// handleSidebarCategoryUpdatedEvent handles the sidebar_category_updated
// event, for the current team only.
// Mirrors handleSidebarCategoryUpdated of websocket_actions.
func (ue *UserEntity) handleSidebarCategoryUpdatedEvent(ev *model.WebSocketEvent) {
	teamId := ev.GetBroadcast().TeamId
	if teamId == "" || teamId != ue.store.CurrentTeamId() {
		return
	}
	categories, err := decodeEventString[[]*model.SidebarCategoryWithChannels](ev, "updatedCategories")
	if err != nil {
		mlog.Warn("userentity: failed to decode sidebar_category_updated event", mlog.Err(err))
		return
	}
	ue.store.ReceivedCategories(*categories, true)
}

// handleSidebarCategoryDeletedEvent handles the sidebar_category_deleted event.
// Unlike the webapp, the channels of the category are not refetched.
// Mirrors handleSidebarCategoryDeleted of websocket_actions.
func (ue *UserEntity) handleSidebarCategoryDeletedEvent(ev *model.WebSocketEvent) {
	if categoryId := eventString(ev, "category_id"); categoryId != "" {
		ue.store.CategoryDeleted(categoryId)
	}
}

// handleSidebarCategoryOrderUpdatedEvent handles the
// sidebar_category_order_updated event.
// Mirrors handleSidebarCategoryOrderUpdated of websocket_actions.
func (ue *UserEntity) handleSidebarCategoryOrderUpdatedEvent(ev *model.WebSocketEvent) {
	teamId := ev.GetBroadcast().TeamId
	if teamId == "" {
		return
	}
	order, err := decodeEventObject[[]string](ev, "order")
	if err != nil {
		mlog.Warn("userentity: failed to decode sidebar_category_order_updated event", mlog.Err(err))
		return
	}
	ue.store.ReceivedCategoryOrder(teamId, *order)
}

// handleChannelBookmarkCreatedEvent handles the channel_bookmark_created
// event, for stored channels.
// Mirrors handleChannelBookmarkCreated of websocket_actions.
func (ue *UserEntity) handleChannelBookmarkCreatedEvent(ev *model.WebSocketEvent) {
	bookmark, err := decodeEventString[model.ChannelBookmarkWithFileInfo](ev, "bookmark")
	if err != nil || bookmark.ChannelBookmark == nil {
		mlog.Warn("userentity: failed to decode channel_bookmark_created event", mlog.Err(err))
		return
	}
	if _, ok := ue.storedChannel(bookmark.ChannelId); ok {
		ue.store.ReceivedBookmark(bookmark)
	}
}

// handleChannelBookmarkUpdatedEvent handles the channel_bookmark_updated
// event, for stored channels.
// Mirrors handleChannelBookmarkUpdated of websocket_actions.
func (ue *UserEntity) handleChannelBookmarkUpdatedEvent(ev *model.WebSocketEvent) {
	resp, err := decodeEventString[model.UpdateChannelBookmarkResponse](ev, "bookmarks")
	if err != nil {
		mlog.Warn("userentity: failed to decode channel_bookmark_updated event", mlog.Err(err))
		return
	}
	if b := resp.Updated; b != nil && b.ChannelBookmark != nil {
		if _, ok := ue.storedChannel(b.ChannelId); ok {
			ue.store.ReceivedBookmark(b)
		}
	}
	if b := resp.Deleted; b != nil && b.ChannelBookmark != nil {
		ue.store.BookmarkDeleted(b.ChannelId, b.Id)
	}
}

// handleChannelBookmarkDeletedEvent handles the channel_bookmark_deleted event.
// Mirrors handleChannelBookmarkDeleted of websocket_actions.
func (ue *UserEntity) handleChannelBookmarkDeletedEvent(ev *model.WebSocketEvent) {
	bookmark, err := decodeEventString[model.ChannelBookmarkWithFileInfo](ev, "bookmark")
	if err != nil || bookmark.ChannelBookmark == nil {
		mlog.Warn("userentity: failed to decode channel_bookmark_deleted event", mlog.Err(err))
		return
	}
	ue.store.BookmarkDeleted(bookmark.ChannelId, bookmark.Id)
}

// handleChannelBookmarkSortedEvent handles the channel_bookmark_sorted event,
// for stored channels.
// Mirrors handleChannelBookmarkSorted of websocket_actions.
func (ue *UserEntity) handleChannelBookmarkSortedEvent(ev *model.WebSocketEvent) {
	channelId := ev.GetBroadcast().ChannelId
	if _, ok := ue.storedChannel(channelId); !ok {
		return
	}
	bookmarks, err := decodeEventString[[]*model.ChannelBookmarkWithFileInfo](ev, "bookmarks")
	if err != nil {
		mlog.Warn("userentity: failed to decode channel_bookmark_sorted event", mlog.Err(err))
		return
	}
	ue.store.ReceivedBookmarks(channelId, *bookmarks)
}
