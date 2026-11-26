// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package store

import "github.com/mattermost/mattermost/server/public/model"

// Mirrors W/reducers/entities/channels.ts, channel_categories.ts and
// channel_bookmarks.ts, and the matching selectors.

// ChannelCountsChange is the payload of the INCREMENT_TOTAL_MSG_COUNT,
// INCREMENT_UNREAD_MSG_COUNT, DECREMENT_UNREAD_MSG_COUNT,
// INCREMENT_UNREAD_MENTION_COUNT and DECREMENT_UNREAD_MENTION_COUNT actions.
// Each action uses only the fields its webapp counterpart reads.
type ChannelCountsChange struct {
	ChannelId    string
	Amount       int64
	AmountRoot   int64
	AmountUrgent int64
	// OnlyMentions and FetchedChannelMember are read by
	// INCREMENT_UNREAD_MSG_COUNT and INCREMENT_UNREAD_MENTION_COUNT.
	OnlyMentions         bool
	FetchedChannelMember bool
}

// PostUnreadPayload is the payload of POST_UNREAD_SUCCESS.
type PostUnreadPayload struct {
	ChannelId          string
	MsgCount           int64
	MentionCount       int64
	MsgCountRoot       int64
	MentionCountRoot   int64
	UrgentMentionCount int64
	LastViewedAt       int64
}

// ChannelMembersPayload is the payload of RECEIVED_MY_CHANNEL_MEMBERS (the
// webapp action also carries a "remove" list of channel ids).
type ChannelMembersPayload struct {
	Members model.ChannelMembers
	Remove  []string
}

// ChannelRemovalPayload is the payload of LEAVE_CHANNEL and
// REMOVE_MEMBER_FROM_CHANNEL: the channel id and the user that leaves it.
type ChannelRemovalPayload struct {
	Id     string
	UserId string
	TeamId string
	Type   model.ChannelType
}

// ChannelDeletedPayload is the payload of RECEIVED_CHANNEL_DELETED. The
// unarchive actions only read Id.
type ChannelDeletedPayload struct {
	Id       string
	DeleteAt int64
}

// ChannelViewedPayload is the payload of MARK_CHANNEL_VIEWED.
type ChannelViewedPayload struct {
	ChannelId string
	ViewedAt  int64
}

// TeamUserPayload is the payload of REMOVE_USER_FROM_TEAM_CHANNELS.
type TeamUserPayload struct {
	TeamId string
	UserId string
}

// LastViewedAtPayload is the payload of RECEIVED_LAST_VIEWED_AT.
type LastViewedAtPayload struct {
	ChannelId    string
	LastViewedAt int64
}

// CategoriesPayload is the payload of RECEIVED_CATEGORIES. With IsWebSocket
// the collapsed state of the stored categories is kept.
type CategoriesPayload struct {
	Categories  []*model.SidebarCategoryWithChannels
	IsWebSocket bool
}

// CategoryOrderPayload is the payload of RECEIVED_CATEGORY_ORDER.
type CategoryOrderPayload struct {
	TeamId string
	Order  []string
}

// BookmarksPayload is the payload of RECEIVED_BOOKMARKS.
type BookmarksPayload struct {
	ChannelId string
	Bookmarks []*model.ChannelBookmarkWithFileInfo
}

// ChannelsReader is the read side of the channels, categories and bookmarks slice. It is embedded in UserStore.
// Selectors are added here only when a consumer outside memstore needs them.
// All the selectors return copies.
type ChannelsReader interface {
	// CurrentChannelId returns the id of the selected channel, or "".
	CurrentChannelId() string
	// MyChannelMember returns the member of the current user for the channel.
	MyChannelMember(channelId string) (model.ChannelMember, bool)
	// MyChannelMembers returns the members of the current user, one per joined channel.
	MyChannelMembers() []model.ChannelMember
	// ChannelsInTeam returns the stored channels of the team (no DM/GM).
	ChannelsInTeam(teamId string) []model.Channel
	// MyChannels returns the channels of the team plus the DM/GM channels the current user belongs to.
	MyChannels(teamId string) []model.Channel
	// OtherChannels returns the open channels of the team the current user is not a member of.
	OtherChannels(teamId string, includeArchived bool) []model.Channel
	// ChannelByName returns the stored channel with the given name.
	ChannelByName(name string) (model.Channel, bool)
	// ChannelMessageCount returns the total and root message counts of the channel.
	ChannelMessageCount(channelId string) (ChannelMessageCount, bool)
	// UnreadCount returns the unread messages and mentions of the channel for the current user.
	UnreadCount(channelId string, crtEnabled bool) (msgs, mentions int64, hasUnread bool)
	// CategoryIdsForTeam returns the ordered ids of the categories of the team.
	CategoryIdsForTeam(teamId string) []string
	// CategoryInTeamByType returns the first category of the given type in the team.
	CategoryInTeamByType(teamId string, categoryType model.SidebarCategoryType) (model.SidebarCategoryWithChannels, bool)
	// CategoryInTeamWithChannel returns the category of the team holding the channel.
	CategoryInTeamWithChannel(teamId, channelId string) (model.SidebarCategoryWithChannels, bool)
}

// ChannelsWriter is the write side of the channels, categories and bookmarks slice. It is embedded in MutableUserStore.
// Reducers are added here only when a consumer outside memstore needs them.
// Every method takes the lock once and is equivalent to dispatching the
// action named in its memstore comment.
type ChannelsWriter interface {
	SelectChannel(channelId string)
	ReceivedChannel(channel *model.Channel)
	ReceivedChannels(channels []*model.Channel)
	ReceivedMyChannelMember(member *model.ChannelMember)
	ReceivedMyChannelMembers(members model.ChannelMembers, remove []string)
	ReceivedChannelMember(member *model.ChannelMember)
	ReceivedChannelMembers(members model.ChannelMembers)
	ChannelMemberAdded(member *model.ChannelMember)
	ChannelMemberRemoved(channelId, userId string)
	ReceivedChannelStats(stats *model.ChannelStats)
	LeaveChannel(channelId string)
	ReceivedChannelDeleted(channelId string, deleteAt int64)
	ReceivedChannelUnarchived(channelId string)
	IncrementTotalMsgCount(c ChannelCountsChange)
	IncrementUnreadMsgCount(c ChannelCountsChange)
	DecrementUnreadMsgCount(c ChannelCountsChange)
	IncrementUnreadMentionCount(c ChannelCountsChange)
	DecrementUnreadMentionCount(c ChannelCountsChange)
	ReceivedLastViewedAt(channelId string, lastViewedAt int64)
	PostUnreadSuccess(p PostUnreadPayload)
	ReceivedCategories(categories []*model.SidebarCategoryWithChannels, isWebSocket bool)
	ReceivedCategory(category *model.SidebarCategoryWithChannels)
	ReceivedCategoryOrder(teamId string, order []string)
	CategoryDeleted(categoryId string)
	ReceivedBookmarks(channelId string, bookmarks []*model.ChannelBookmarkWithFileInfo)
	ReceivedBookmark(bookmark *model.ChannelBookmarkWithFileInfo)
	BookmarkDeleted(channelId, bookmarkId string)
}
