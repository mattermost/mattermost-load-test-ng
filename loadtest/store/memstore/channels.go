// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

// Mirrors W/reducers/entities/channels.ts and W/selectors/entities/channels.ts.

import (
	"errors"
	"sort"
	"time"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"

	"github.com/mattermost/mattermost/server/public/model"
)

// channelMemberKey identifies a channel member.
type channelMemberKey struct {
	channelId, userId string
}

// channelsState holds the channels slice.
type channelsState struct {
	byId map[string]*model.Channel
	// current is the selected channel (currentChannelId in the webapp). Only
	// its Id is authoritative: CurrentChannel resolves it through byId.
	current *model.Channel
	stats   map[string]*model.ChannelStats
	// myMembers holds the members of the current user by channel id. It is
	// unbounded: it only has one entry per joined channel, and it must never
	// be evicted by the members of other users.
	myMembers map[string]*model.ChannelMember
	// members holds the stored members of other users, bounded by
	// MaxStoredChannelMembers.
	members *ringMap[channelMemberKey, model.ChannelMember]
	// membersByChannel indexes the user ids of the members in members by
	// channel id, so that listing the members of a channel does not scan every
	// stored member. It is kept in sync with members by upsertMember and
	// removeMember.
	membersByChannel map[string]map[string]struct{}
	// messageCounts holds the total and root message counts by channel id.
	messageCounts map[string]store.ChannelMessageCount
	// views maps channel id -> timestamp of the last view. It is Go-only state.
	views map[string]int64
}

func newChannelsState(config *Config) (channelsState, error) {
	members, err := newRingMap[channelMemberKey, model.ChannelMember](config.MaxStoredChannelMembers)
	if err != nil {
		return channelsState{}, err
	}
	return channelsState{members: members, membersByChannel: map[string]map[string]struct{}{}}, nil
}

// reset empties the slice (LOGOUT_SUCCESS). The container is kept.
func (c *channelsState) reset() {
	c.byId = map[string]*model.Channel{}
	c.current = nil
	c.stats = map[string]*model.ChannelStats{}
	c.myMembers = map[string]*model.ChannelMember{}
	c.members.reset()
	c.membersByChannel = map[string]map[string]struct{}{}
	c.messageCounts = map[string]store.ChannelMessageCount{}
	c.views = map[string]int64{}
}

// channelLocked returns the stored channel for the given id.
// The caller holds s.lock.
func (s *MemStore) channelLocked(channelId string) (*model.Channel, bool) {
	ch, ok := s.channels.byId[channelId]
	return ch, ok
}

// myChannelMemberLocked returns the member of the current user for the given channel.
// The caller holds s.lock.
func (s *MemStore) myChannelMemberLocked(channelId string) (*model.ChannelMember, bool) {
	cm, ok := s.channels.myMembers[channelId]
	return cm, ok
}

// upsertMember stores the member and updates the per-channel index, dropping
// the entry of any member evicted to make room.
func (c *channelsState) upsertMember(cm *model.ChannelMember) {
	evictedKey, _, didEvict := c.members.upsert(channelMemberKey{cm.ChannelId, cm.UserId}, cm)
	if didEvict {
		c.unindexMember(evictedKey)
	}
	users := c.membersByChannel[cm.ChannelId]
	if users == nil {
		users = map[string]struct{}{}
		c.membersByChannel[cm.ChannelId] = users
	}
	users[cm.UserId] = struct{}{}
}

// removeMember deletes the member and its entry in the per-channel index.
func (c *channelsState) removeMember(channelId, userId string) {
	k := channelMemberKey{channelId, userId}
	c.members.remove(k)
	c.unindexMember(k)
}

func (c *channelsState) unindexMember(k channelMemberKey) {
	if users := c.membersByChannel[k.channelId]; users != nil {
		delete(users, k.userId)
		if len(users) == 0 {
			delete(c.membersByChannel, k.channelId)
		}
	}
}

// isMeLocked reports whether the given user is the current user.
// The caller holds s.lock.
func (s *MemStore) isMeLocked(userId string) bool {
	id := s.currentUserIdLocked()
	return id != "" && id == userId
}

// memberLocked returns the stored member of the given user in the channel,
// whether it is the current user or not.
// The caller holds s.lock.
func (s *MemStore) memberLocked(channelId, userId string) (*model.ChannelMember, bool) {
	if s.isMeLocked(userId) {
		return s.myChannelMemberLocked(channelId)
	}
	return s.channels.members.get(channelMemberKey{channelId, userId})
}

// storeMemberLocked replaces the member of the current user or stores the
// member of another user.
// The caller holds s.lock.
func (s *MemStore) storeMemberLocked(cm *model.ChannelMember) {
	if s.isMeLocked(cm.UserId) {
		s.setMyMemberLocked(cm)
		return
	}
	s.channels.upsertMember(cm)
}

// setMyMemberLocked replaces the member of the current user for the channel,
// reusing its allocation if there is one.
// The caller holds s.lock.
func (s *MemStore) setMyMemberLocked(cm *model.ChannelMember) {
	if existing, ok := s.channels.myMembers[cm.ChannelId]; ok {
		*existing = *cm
		return
	}
	c := *cm
	s.channels.myMembers[cm.ChannelId] = &c
}

// removeMemberLocked removes the stored member of the user in the channel.
// The caller holds s.lock.
func (s *MemStore) removeMemberLocked(channelId, userId string) {
	if s.isMeLocked(userId) {
		delete(s.channels.myMembers, channelId)
		return
	}
	s.channels.removeMember(channelId, userId)
}

// channelMembersLocked returns the stored members of the given channel,
// including the one of the current user.
// The caller holds s.lock.
func (s *MemStore) channelMembersLocked(channelId string) model.ChannelMembers {
	var members model.ChannelMembers
	if cm, ok := s.channels.myMembers[channelId]; ok {
		members = append(members, *cm)
	}
	for userId := range s.channels.membersByChannel[channelId] {
		if cm, ok := s.channels.members.get(channelMemberKey{channelId, userId}); ok {
			members = append(members, *cm)
		}
	}
	return members
}

// channelsInTeamLocked returns copies of the channels of the team.
// The caller holds s.lock.
func (s *MemStore) channelsInTeamLocked(teamId string) []model.Channel {
	var channels []model.Channel
	for _, channel := range s.channels.byId {
		if channel.TeamId == teamId {
			channels = append(channels, *channel)
		}
	}
	return channels
}

// ---------------------------------------------------------------------------
// Reducers. The callers hold s.lock.
// ---------------------------------------------------------------------------

// selectChannelLocked handles SELECT_CHANNEL. An unknown channel is selected
// as a placeholder holding only its id.
func (s *MemStore) selectChannelLocked(channelId string) {
	if channelId == "" {
		s.channels.current = nil
		return
	}
	if ch, ok := s.channels.byId[channelId]; ok {
		s.channels.current = ch
		return
	}
	s.channels.current = &model.Channel{Id: channelId}
}

// receivedChannelLocked handles RECEIVED_CHANNEL (and each channel of
// RECEIVED_CHANNELS): it replaces the channel and updates its message counts.
// The DM display name is kept if the received channel has none.
func (s *MemStore) receivedChannelLocked(channel *model.Channel) {
	if channel == nil {
		return
	}
	existing, ok := s.channels.byId[channel.Id]
	if !ok {
		c := *channel
		s.channels.byId[channel.Id] = &c
	} else {
		displayName := existing.DisplayName
		*existing = *channel
		if channel.Type == model.ChannelTypeDirect && channel.DisplayName == "" {
			existing.DisplayName = displayName
		}
	}
	s.channels.messageCounts[channel.Id] = store.ChannelMessageCount{
		Total: channel.TotalMsgCount,
		Root:  channel.TotalMsgCountRoot,
	}
}

// receivedChannelsLocked handles RECEIVED_CHANNELS and RECEIVED_CHANNELS_LIST.
func (s *MemStore) receivedChannelsLocked(channels []*model.Channel) {
	for _, ch := range channels {
		s.receivedChannelLocked(ch)
	}
}

// receivedMyChannelMemberLocked handles RECEIVED_MY_CHANNEL_MEMBER (receiveChannelMember in the webapp).
// A received member never moves the unread state of the stored one backwards.
func (s *MemStore) receivedMyChannelMemberLocked(received *model.ChannelMember) {
	if received == nil {
		return
	}
	updated := *received
	if existing, ok := s.channels.myMembers[received.ChannelId]; ok {
		switch {
		case updated.LastViewedAt < existing.LastViewedAt && updated.LastUpdateAt <= existing.LastUpdateAt:
			// The last_viewed_at should almost never decrease upon receiving a
			// member, so assume that the unread state of the stored one is correct.
			updated.LastViewedAt = max(existing.LastViewedAt, received.LastViewedAt)
			updated.LastUpdateAt = max(existing.LastUpdateAt, received.LastUpdateAt)
			updated.MsgCount = max(existing.MsgCount, received.MsgCount)
			updated.MsgCountRoot = max(existing.MsgCountRoot, received.MsgCountRoot)
			updated.MentionCount = min(existing.MentionCount, received.MentionCount)
			updated.UrgentMentionCount = min(existing.UrgentMentionCount, received.UrgentMentionCount)
			updated.MentionCountRoot = min(existing.MentionCountRoot, received.MentionCountRoot)
		case updated.LastViewedAt == existing.LastViewedAt && updated.MentionCount < existing.MentionCount:
			// The channel was not read, so the server cannot have legitimately
			// decremented the mention count: keep the higher values.
			updated.MentionCount = existing.MentionCount
			updated.MentionCountRoot = max(existing.MentionCountRoot, received.MentionCountRoot)
			updated.UrgentMentionCount = max(existing.UrgentMentionCount, received.UrgentMentionCount)
		}
	}
	s.setMyMemberLocked(&updated)
}

// receivedMyChannelMembersLocked handles RECEIVED_MY_CHANNEL_MEMBERS: it
// merges the members and drops the ones of the channels in remove (the webapp
// computes that removal but then discards it).
func (s *MemStore) receivedMyChannelMembersLocked(members model.ChannelMembers, remove []string) {
	for _, channelId := range remove {
		delete(s.channels.myMembers, channelId)
	}
	for i := range members {
		s.receivedMyChannelMemberLocked(&members[i])
	}
}

// receivedChannelMemberLocked handles RECEIVED_CHANNEL_MEMBER: the member
// is stored if it is new, newer or has other roles than the stored one.
func (s *MemStore) receivedChannelMemberLocked(member *model.ChannelMember) {
	if member == nil {
		return
	}
	existing, ok := s.memberLocked(member.ChannelId, member.UserId)
	if !ok || member.LastUpdateAt > existing.LastUpdateAt || member.Roles != existing.Roles {
		s.storeMemberLocked(member)
	}
}

// receivedChannelMembersLocked handles RECEIVED_CHANNEL_MEMBERS: it replaces
// the members.
func (s *MemStore) receivedChannelMembersLocked(members model.ChannelMembers) {
	for i := range members {
		s.storeMemberLocked(&members[i])
	}
}

// adjustMemberCountLocked adds delta to the member count of the channel stats,
// if stored. The count never goes below one, like in the webapp.
func (s *MemStore) adjustMemberCountLocked(channelId string, delta int64) {
	if stats, ok := s.channels.stats[channelId]; ok {
		stats.MemberCount = max(stats.MemberCount+delta, 1)
	}
}

// channelMemberAddedLocked handles CHANNEL_MEMBER_ADDED.
func (s *MemStore) channelMemberAddedLocked(member *model.ChannelMember) {
	if member == nil {
		return
	}
	_, existed := s.memberLocked(member.ChannelId, member.UserId)
	s.storeMemberLocked(member)
	if !existed {
		s.adjustMemberCountLocked(member.ChannelId, 1)
	}
}

// channelMemberRemovedLocked handles CHANNEL_MEMBER_REMOVED and
// REMOVE_MEMBER_FROM_CHANNEL.
func (s *MemStore) channelMemberRemovedLocked(channelId, userId string) {
	_, existed := s.memberLocked(channelId, userId)
	s.removeMemberLocked(channelId, userId)
	if existed {
		s.adjustMemberCountLocked(channelId, -1)
	}
}

// receivedChannelStatsLocked handles RECEIVED_CHANNEL_STATS.
func (s *MemStore) receivedChannelStatsLocked(stats *model.ChannelStats) {
	if stats == nil {
		return
	}
	if _, ok := s.channels.byId[stats.ChannelId]; !ok {
		return
	}
	c := *stats
	s.channels.stats[stats.ChannelId] = &c
}

// leaveChannelLocked handles LEAVE_CHANNEL: the channel and everything stored
// about it in this slice, the categories and the bookmarks.
// The posts of the channel are removed too; its threads are removed by the
// LEAVE_CHANNEL reducer of the threads slice.
func (s *MemStore) leaveChannelLocked(channelId string) {
	s.removePostsForChannelLocked(channelId)
	delete(s.channels.byId, channelId)
	delete(s.channels.myMembers, channelId)
	for userId := range s.channels.membersByChannel[channelId] {
		s.channels.members.remove(channelMemberKey{channelId, userId})
	}
	delete(s.channels.membersByChannel, channelId)
	delete(s.channels.stats, channelId)
	delete(s.channels.messageCounts, channelId)
	delete(s.channels.views, channelId)
	delete(s.categoriesBookmarks.bookmarks, channelId)
	s.removeChannelFromCategoriesLocked(channelId)
}

// removeChannelsForTeamLocked removes the channels of the team, as leaving
// the team does, together with the categories of the team.
// It is called by the LEAVE_TEAM reducer of the teams slice.
func (s *MemStore) removeChannelsForTeamLocked(teamId string) {
	for id, ch := range s.channels.byId {
		if ch.TeamId == teamId {
			s.leaveChannelLocked(id)
		}
	}
	s.categoriesLeaveTeamLocked(teamId)
}

// receivedChannelDeletedLocked handles RECEIVED_CHANNEL_DELETED, and
// RECEIVED_CHANNEL_UNARCHIVED with a zero delete time.
func (s *MemStore) receivedChannelDeletedLocked(channelId string, deleteAt int64) {
	if ch, ok := s.channels.byId[channelId]; ok {
		ch.DeleteAt = deleteAt
	}
}

// channelPostedLocked is the channels part of RECEIVED_NEW_POST: it bumps the
// last post times of the channel, if stored. A thread reply does not bump the
// last root post time.
func (s *MemStore) channelPostedLocked(channelId string, createAt int64, isCrtReply bool) {
	ch, ok := s.channels.byId[channelId]
	if !ok {
		return
	}
	ch.LastPostAt = max(createAt, ch.LastPostAt)
	if !isCrtReply {
		ch.LastRootPostAt = max(createAt, ch.LastRootPostAt)
	}
}

// incrementTotalMsgCountLocked handles INCREMENT_TOTAL_MSG_COUNT.
func (s *MemStore) incrementTotalMsgCountLocked(c store.ChannelCountsChange) {
	if mc, ok := s.channels.messageCounts[c.ChannelId]; ok {
		mc.Total += c.Amount
		mc.Root += c.AmountRoot
		s.channels.messageCounts[c.ChannelId] = mc
	}
}

// incrementUnreadMsgCountLocked handles INCREMENT_UNREAD_MSG_COUNT. Only the
// channels where just mentions are notified change: otherwise incrementing the
// count would mark the channel as read.
func (s *MemStore) incrementUnreadMsgCountLocked(c store.ChannelCountsChange) {
	if c.Amount == 0 && c.AmountRoot == 0 {
		return
	}
	member, ok := s.channels.myMembers[c.ChannelId]
	if !ok || !c.OnlyMentions || c.FetchedChannelMember {
		return
	}
	member.MsgCount += c.Amount
	member.MsgCountRoot += c.AmountRoot
}

// decrementUnreadMsgCountLocked handles DECREMENT_UNREAD_MSG_COUNT. As in the
// webapp, the amounts are added: callers pass the (negative) change.
func (s *MemStore) decrementUnreadMsgCountLocked(c store.ChannelCountsChange) {
	if c.Amount == 0 && c.AmountRoot == 0 {
		return
	}
	if member, ok := s.channels.myMembers[c.ChannelId]; ok {
		member.MsgCount += c.Amount
		member.MsgCountRoot += c.AmountRoot
	}
}

// incrementUnreadMentionCountLocked handles INCREMENT_UNREAD_MENTION_COUNT.
func (s *MemStore) incrementUnreadMentionCountLocked(c store.ChannelCountsChange) {
	if c.Amount == 0 && c.AmountRoot == 0 {
		return
	}
	member, ok := s.channels.myMembers[c.ChannelId]
	if !ok || c.FetchedChannelMember {
		return
	}
	member.MentionCount += c.Amount
	member.MentionCountRoot += c.AmountRoot
	member.UrgentMentionCount += c.AmountUrgent
}

// decrementUnreadMentionCountLocked handles DECREMENT_UNREAD_MENTION_COUNT.
func (s *MemStore) decrementUnreadMentionCountLocked(c store.ChannelCountsChange) {
	if c.Amount == 0 && c.AmountRoot == 0 {
		return
	}
	member, ok := s.channels.myMembers[c.ChannelId]
	if !ok {
		return
	}
	member.MentionCount = max(member.MentionCount-c.Amount, 0)
	member.MentionCountRoot = max(member.MentionCountRoot-c.AmountRoot, 0)
	member.UrgentMentionCount = max(member.UrgentMentionCount-c.AmountUrgent, 0)
}

// markChannelViewedLocked marks a stored channel as read, with the deltas
// computed from the current state (actionsToMarkChannelAsRead of the webapp).
func (s *MemStore) markChannelViewedLocked(channelId string, viewedAt int64) {
	member, ok := s.channels.myMembers[channelId]
	if !ok {
		return
	}
	if _, ok := s.channels.byId[channelId]; !ok {
		return
	}
	msgs := store.ChannelCountsChange{ChannelId: channelId}
	if mc, ok := s.channels.messageCounts[channelId]; ok {
		msgs.Amount = mc.Total - member.MsgCount
		msgs.AmountRoot = mc.Root - member.MsgCountRoot
	}
	mentions := store.ChannelCountsChange{
		ChannelId:    channelId,
		Amount:       member.MentionCount,
		AmountRoot:   member.MentionCountRoot,
		AmountUrgent: member.UrgentMentionCount,
	}
	s.decrementUnreadMsgCountLocked(msgs)
	s.decrementUnreadMentionCountLocked(mentions)
	s.receivedLastViewedAtLocked(channelId, viewedAt)
}

// receivedLastViewedAtLocked handles RECEIVED_LAST_VIEWED_AT.
func (s *MemStore) receivedLastViewedAtLocked(channelId string, lastViewedAt int64) {
	if member, ok := s.channels.myMembers[channelId]; ok {
		member.LastViewedAt = lastViewedAt
	}
}

// postUnreadSuccessLocked handles POST_UNREAD_SUCCESS.
func (s *MemStore) postUnreadSuccessLocked(p store.PostUnreadPayload) {
	member, ok := s.channels.myMembers[p.ChannelId]
	if !ok {
		return
	}
	member.MsgCount = p.MsgCount
	member.MentionCount = p.MentionCount
	member.MsgCountRoot = p.MsgCountRoot
	member.MentionCountRoot = p.MentionCountRoot
	member.UrgentMentionCount = p.UrgentMentionCount
	member.LastViewedAt = p.LastViewedAt
}

// ---------------------------------------------------------------------------
// Typed reducers.
// ---------------------------------------------------------------------------

// SelectChannel selects the channel with the given id.
// Handles SELECT_CHANNEL.
func (s *MemStore) SelectChannel(channelId string) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.selectChannelLocked(channelId)
}

// ReceivedChannel stores the channel and its message counts.
// Handles RECEIVED_CHANNEL.
func (s *MemStore) ReceivedChannel(channel *model.Channel) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedChannelLocked(channel)
}

// ReceivedChannels stores the channels and their message counts.
// Handles RECEIVED_CHANNELS.
func (s *MemStore) ReceivedChannels(channels []*model.Channel) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedChannelsLocked(channels)
}

// ReceivedMyChannelMember merges the member of the current user.
// Handles RECEIVED_MY_CHANNEL_MEMBER.
func (s *MemStore) ReceivedMyChannelMember(member *model.ChannelMember) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedMyChannelMemberLocked(member)
}

// ReceivedMyChannelMembers merges the members of the current user and removes
// the ones of the channels in remove.
// Handles RECEIVED_MY_CHANNEL_MEMBERS.
func (s *MemStore) ReceivedMyChannelMembers(members model.ChannelMembers, remove []string) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedMyChannelMembersLocked(members, remove)
}

// ReceivedChannelMember stores the member of a channel.
// Handles RECEIVED_CHANNEL_MEMBER.
func (s *MemStore) ReceivedChannelMember(member *model.ChannelMember) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedChannelMemberLocked(member)
}

// ReceivedChannelMembers stores the members of channels.
// Handles RECEIVED_CHANNEL_MEMBERS.
func (s *MemStore) ReceivedChannelMembers(members model.ChannelMembers) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedChannelMembersLocked(members)
}

// ChannelMemberAdded stores the member and counts it in the channel stats.
// Handles CHANNEL_MEMBER_ADDED.
func (s *MemStore) ChannelMemberAdded(member *model.ChannelMember) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.channelMemberAddedLocked(member)
}

// ChannelMemberRemoved removes the member and discounts it from the channel stats.
// Handles CHANNEL_MEMBER_REMOVED.
func (s *MemStore) ChannelMemberRemoved(channelId, userId string) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.channelMemberRemovedLocked(channelId, userId)
}

// ReceivedChannelStats stores the stats of a channel.
// Handles RECEIVED_CHANNEL_STATS.
func (s *MemStore) ReceivedChannelStats(stats *model.ChannelStats) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedChannelStatsLocked(stats)
}

// LeaveChannel removes the channel and everything stored about it.
// Handles LEAVE_CHANNEL.
func (s *MemStore) LeaveChannel(channelId string) {
	s.lock.Lock()
	defer s.lock.Unlock()
	p := store.ChannelRemovalPayload{Id: channelId}
	if ch, ok := s.channels.byId[channelId]; ok {
		p.TeamId = ch.TeamId
		p.Type = ch.Type
	}
	s.dispatchLocked(store.Action{Type: store.ChannelsLeaveChannel, Data: p})
}

// ReceivedChannelDeleted sets the delete time of the channel.
// Handles RECEIVED_CHANNEL_DELETED.
func (s *MemStore) ReceivedChannelDeleted(channelId string, deleteAt int64) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.dispatchLocked(store.Action{Type: store.ChannelsReceivedChannelDeleted, Data: store.ChannelDeletedPayload{Id: channelId, DeleteAt: deleteAt}})
}

// ReceivedChannelUnarchived clears the delete time of the channel.
// Handles RECEIVED_CHANNEL_UNARCHIVED.
func (s *MemStore) ReceivedChannelUnarchived(channelId string) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedChannelDeletedLocked(channelId, 0)
}

// IncrementTotalMsgCount adds to the message counts of the channel.
// Handles INCREMENT_TOTAL_MSG_COUNT.
func (s *MemStore) IncrementTotalMsgCount(c store.ChannelCountsChange) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.incrementTotalMsgCountLocked(c)
}

// IncrementUnreadMsgCount adds to the message counts of the member.
// Handles INCREMENT_UNREAD_MSG_COUNT.
func (s *MemStore) IncrementUnreadMsgCount(c store.ChannelCountsChange) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.incrementUnreadMsgCountLocked(c)
}

// DecrementUnreadMsgCount adds the given (negative) amounts to the message counts of the member.
// Handles DECREMENT_UNREAD_MSG_COUNT.
func (s *MemStore) DecrementUnreadMsgCount(c store.ChannelCountsChange) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.decrementUnreadMsgCountLocked(c)
}

// IncrementUnreadMentionCount adds to the mention counts of the member.
// Handles INCREMENT_UNREAD_MENTION_COUNT.
func (s *MemStore) IncrementUnreadMentionCount(c store.ChannelCountsChange) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.incrementUnreadMentionCountLocked(c)
}

// DecrementUnreadMentionCount subtracts from the mention counts of the member, down to zero.
// Handles DECREMENT_UNREAD_MENTION_COUNT.
func (s *MemStore) DecrementUnreadMentionCount(c store.ChannelCountsChange) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.decrementUnreadMentionCountLocked(c)
}

// ReceivedLastViewedAt sets the last viewed time of the member.
// Handles RECEIVED_LAST_VIEWED_AT.
func (s *MemStore) ReceivedLastViewedAt(channelId string, lastViewedAt int64) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedLastViewedAtLocked(channelId, lastViewedAt)
}

// PostUnreadSuccess sets the unread state of the member.
// Handles POST_UNREAD_SUCCESS.
func (s *MemStore) PostUnreadSuccess(p store.PostUnreadPayload) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.postUnreadSuccessLocked(p)
}

// ---------------------------------------------------------------------------
// Legacy API, kept as thin wrappers over the reducers.
// ---------------------------------------------------------------------------

// Channel returns the channel for the given channelId.
func (s *MemStore) Channel(channelId string) (*model.Channel, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	if channel, ok := s.channelLocked(channelId); ok {
		channelCopy := *channel
		return &channelCopy, nil
	}
	return nil, nil
}

// SetChannel stores the given channel.
func (s *MemStore) SetChannel(channel *model.Channel) error {
	if channel == nil {
		return errors.New("memstore: channel should not be nil")
	}
	s.ReceivedChannel(channel)
	return nil
}

// CurrentChannel returns the channel the user is currently viewing.
func (s *MemStore) CurrentChannel() (*model.Channel, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	if s.channels.current == nil {
		return nil, ErrChannelNotFound
	}
	chanCopy := *s.channels.current
	if ch, ok := s.channelLocked(s.channels.current.Id); ok {
		chanCopy = *ch
	}
	return &chanCopy, nil
}

// SetCurrentChannel stores the channel the user is currently viewing.
func (s *MemStore) SetCurrentChannel(channel *model.Channel) error {
	s.lock.Lock()
	defer s.lock.Unlock()
	if channel == nil {
		return errors.New("memstore: channel should not be nil")
	}
	c := *channel
	s.channels.current = &c
	return nil
}

// Channels returns all the channels for a team.
// This means no DM/GM channels are returned.
func (s *MemStore) Channels(teamId string) ([]model.Channel, error) {
	return s.ChannelsInTeam(teamId), nil
}

// SetChannels adds the given channels to the store.
func (s *MemStore) SetChannels(channels []*model.Channel) error {
	if channels == nil {
		return errors.New("memstore: channels should not be nil")
	}
	for _, channel := range channels {
		if channel == nil {
			return errors.New("memstore: channel should not be nil")
		}
	}
	s.ReceivedChannels(channels)
	return nil
}

// SetChannelView marks the given channel as viewed and updates the store with the
// current timestamp.
func (s *MemStore) SetChannelView(channelId string) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	if len(channelId) == 0 {
		return errors.New("memstore: channelId should not be empty")
	}

	if _, ok := s.channels.byId[channelId]; !ok {
		return nil
	}
	s.channels.views[channelId] = time.Now().Unix() * 1000

	return nil
}

// ChannelView returns the timestamp of the last view for the given channelId.
func (s *MemStore) ChannelView(channelId string) (int64, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	if len(channelId) == 0 {
		return 0, errors.New("memstore: channelId should not be empty")
	}

	return s.channels.views[channelId], nil
}

// ChannelStats returns statistics for the given channelId.
func (s *MemStore) ChannelStats(channelId string) (*model.ChannelStats, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	if channelId == "" {
		return nil, errors.New("memstore: channelId should not be empty")
	}

	stats, ok := s.channels.stats[channelId]
	if !ok {
		return nil, nil
	}
	statsCopy := *stats
	return &statsCopy, nil
}

// SetChannelStats stores statistics for the given channelId.
func (s *MemStore) SetChannelStats(channelId string, stats *model.ChannelStats) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	if channelId == "" {
		return errors.New("memstore: channelId should not be empty")
	}

	if stats == nil {
		delete(s.channels.stats, channelId)
		return nil
	}
	c := *stats
	s.channels.stats[channelId] = &c

	return nil
}

// SetChannelMembers stores the given channel members in the store.
func (s *MemStore) SetChannelMembers(channelMembers model.ChannelMembers) error {
	if channelMembers == nil {
		return errors.New("memstore: channelMembers should not be nil")
	}
	s.ReceivedChannelMembers(channelMembers)
	return nil
}

// ChannelMembers returns a list of members for the specified channel.
func (s *MemStore) ChannelMembers(channelId string) (model.ChannelMembers, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	channelMembers := s.channelMembersLocked(channelId)
	if channelMembers == nil {
		channelMembers = model.ChannelMembers{}
	}
	return channelMembers, nil
}

// SetChannelMember stores the given channel member.
func (s *MemStore) SetChannelMember(channelId string, channelMember *model.ChannelMember) error {
	if channelMember == nil {
		return errors.New("memstore: channelMember should not be nil")
	}

	if channelId != channelMember.ChannelId {
		return errors.New("memstore: channelMember is not valid")
	}

	s.ReceivedChannelMembers(model.ChannelMembers{*channelMember})
	return nil
}

// ChannelMember returns the channel member for the given channelId and userId.
func (s *MemStore) ChannelMember(channelId, userId string) (model.ChannelMember, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	var cm model.ChannelMember
	if m, ok := s.memberLocked(channelId, userId); ok {
		cm = *m
	}
	return cm, nil
}

// RemoveChannelMember removes the channel member for the specified channel and user.
func (s *MemStore) RemoveChannelMember(channelId string, userId string) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	s.removeMemberLocked(channelId, userId)
	return nil
}

// ---------------------------------------------------------------------------
// Selectors.
// ---------------------------------------------------------------------------

// CurrentChannelId returns the id of the selected channel, or "".
func (s *MemStore) CurrentChannelId() string {
	s.lock.RLock()
	defer s.lock.RUnlock()
	if s.channels.current == nil {
		return ""
	}
	return s.channels.current.Id
}

// MyChannelMember returns the member of the current user for the channel.
func (s *MemStore) MyChannelMember(channelId string) (model.ChannelMember, bool) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	if cm, ok := s.myChannelMemberLocked(channelId); ok {
		return *cm, true
	}
	return model.ChannelMember{}, false
}

// MyChannelMembers returns the members of the current user, one per joined
// channel, sorted by channel id.
func (s *MemStore) MyChannelMembers() []model.ChannelMember {
	s.lock.RLock()
	defer s.lock.RUnlock()
	members := make([]model.ChannelMember, 0, len(s.channels.myMembers))
	for _, cm := range s.channels.myMembers {
		members = append(members, *cm)
	}
	sort.Slice(members, func(i, j int) bool { return members[i].ChannelId < members[j].ChannelId })
	return members
}

// ChannelsInTeam returns the stored channels of the team (no DM/GM).
func (s *MemStore) ChannelsInTeam(teamId string) []model.Channel {
	s.lock.RLock()
	defer s.lock.RUnlock()
	return s.channelsInTeamLocked(teamId)
}

// MyChannels returns the channels of the team plus the DM/GM channels the
// current user is a member of.
func (s *MemStore) MyChannels(teamId string) []model.Channel {
	s.lock.RLock()
	defer s.lock.RUnlock()
	var channels []model.Channel
	for id := range s.channels.myMembers {
		ch, ok := s.channelLocked(id)
		if ok && (ch.TeamId == teamId || ch.TeamId == "") {
			channels = append(channels, *ch)
		}
	}
	return channels
}

// OtherChannels returns the open channels of the team the current user is
// not a member of, optionally leaving out the archived ones.
func (s *MemStore) OtherChannels(teamId string, includeArchived bool) []model.Channel {
	s.lock.RLock()
	defer s.lock.RUnlock()
	var channels []model.Channel
	for id, ch := range s.channels.byId {
		if ch.TeamId != teamId || ch.Type != model.ChannelTypeOpen {
			continue
		}
		if _, isMember := s.myChannelMemberLocked(id); isMember {
			continue
		}
		if includeArchived || ch.DeleteAt == 0 {
			channels = append(channels, *ch)
		}
	}
	return channels
}

// ChannelByName returns the stored channel with the given name.
func (s *MemStore) ChannelByName(name string) (model.Channel, bool) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	for _, ch := range s.channels.byId {
		if ch.Name == name {
			return *ch, true
		}
	}
	return model.Channel{}, false
}

// ChannelMessageCount returns the total and root message counts of the channel.
func (s *MemStore) ChannelMessageCount(channelId string) (store.ChannelMessageCount, bool) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	mc, ok := s.channels.messageCounts[channelId]
	return mc, ok
}

// UnreadCount returns the unread messages and mentions of the channel for the
// current user. It is all zeros if the counts or the member are not stored.
func (s *MemStore) UnreadCount(channelId string, crtEnabled bool) (msgs, mentions int64, hasUnread bool) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	var mc *store.ChannelMessageCount
	if c, ok := s.channels.messageCounts[channelId]; ok {
		mc = &c
	}
	member, _ := s.myChannelMemberLocked(channelId)
	return store.CalculateUnreadCount(mc, member, crtEnabled)
}

func receivedChannelsReducer(s *MemStore, a store.Action) {
	if chs, ok := a.Data.([]*model.Channel); ok {
		s.receivedChannelsLocked(chs)
	}
}

func receivedChannelUnarchivedReducer(s *MemStore, a store.Action) {
	if p, ok := a.Data.(store.ChannelDeletedPayload); ok {
		s.receivedChannelDeletedLocked(p.Id, 0)
	}
}

// countsReducer builds the reducer of an action carrying a ChannelCountsChange.
func countsReducer(fn func(*MemStore, store.ChannelCountsChange)) reducerFn {
	return func(s *MemStore, a store.Action) {
		if c, ok := a.Data.(store.ChannelCountsChange); ok {
			fn(s, c)
		}
	}
}

// channelsReducers returns the reducers of the slice by action type.
func channelsReducers() map[store.ActionType]reducerFn {
	return map[store.ActionType]reducerFn{
		store.ChannelsSelectChannel: func(s *MemStore, a store.Action) {
			if id, ok := a.Data.(string); ok {
				s.selectChannelLocked(id)
			}
		},
		store.ChannelsReceivedChannel: func(s *MemStore, a store.Action) {
			if ch, ok := a.Data.(*model.Channel); ok {
				s.receivedChannelLocked(ch)
			}
		},
		store.ChannelsReceivedChannels:     receivedChannelsReducer,
		store.ChannelsReceivedChannelsList: receivedChannelsReducer,
		store.ChannelsReceivedMyChannelMember: func(s *MemStore, a store.Action) {
			if cm, ok := a.Data.(*model.ChannelMember); ok {
				s.receivedMyChannelMemberLocked(cm)
			}
		},
		store.ChannelsReceivedMyChannelMembers: func(s *MemStore, a store.Action) {
			switch p := a.Data.(type) {
			case store.ChannelMembersPayload:
				s.receivedMyChannelMembersLocked(p.Members, p.Remove)
			case model.ChannelMembers:
				s.receivedMyChannelMembersLocked(p, nil)
			}
		},
		store.ChannelsReceivedChannelMember: func(s *MemStore, a store.Action) {
			if cm, ok := a.Data.(*model.ChannelMember); ok {
				s.receivedChannelMemberLocked(cm)
			}
		},
		store.ChannelsReceivedChannelMembers: func(s *MemStore, a store.Action) {
			if cms, ok := a.Data.(model.ChannelMembers); ok {
				s.receivedChannelMembersLocked(cms)
			}
		},
		store.ChannelsChannelMemberAdded: func(s *MemStore, a store.Action) {
			if cm, ok := a.Data.(*model.ChannelMember); ok {
				s.channelMemberAddedLocked(cm)
			}
		},
		store.ChannelsChannelMemberRemoved: func(s *MemStore, a store.Action) {
			if cm, ok := a.Data.(*model.ChannelMember); ok && cm != nil {
				s.channelMemberRemovedLocked(cm.ChannelId, cm.UserId)
			}
		},
		store.ChannelsRemoveMemberFromChannel: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(store.ChannelRemovalPayload); ok {
				s.channelMemberRemovedLocked(p.Id, p.UserId)
			}
		},
		store.ChannelsReceivedChannelStats: func(s *MemStore, a store.Action) {
			if stats, ok := a.Data.(*model.ChannelStats); ok {
				s.receivedChannelStatsLocked(stats)
			}
		},
		store.ChannelsLeaveChannel: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(store.ChannelRemovalPayload); ok {
				s.leaveChannelLocked(p.Id)
			}
		},
		store.PostsReceivedNewPost: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(*model.Post); ok && p != nil && p.DeleteAt == 0 {
				s.channelPostedLocked(p.ChannelId, p.CreateAt, p.RootId != "")
			}
		},
		store.ChannelsReceivedChannelDeleted: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(store.ChannelDeletedPayload); ok {
				s.receivedChannelDeletedLocked(p.Id, p.DeleteAt)
			}
		},
		store.ChannelsUnarchivedChannelSuccess:    receivedChannelUnarchivedReducer,
		store.ChannelsReceivedChannelUnarchived:   receivedChannelUnarchivedReducer,
		store.ChannelsIncrementTotalMsgCount:      countsReducer((*MemStore).incrementTotalMsgCountLocked),
		store.ChannelsIncrementUnreadMsgCount:     countsReducer((*MemStore).incrementUnreadMsgCountLocked),
		store.ChannelsDecrementUnreadMsgCount:     countsReducer((*MemStore).decrementUnreadMsgCountLocked),
		store.ChannelsIncrementUnreadMentionCount: countsReducer((*MemStore).incrementUnreadMentionCountLocked),
		store.ChannelsDecrementUnreadMentionCount: countsReducer((*MemStore).decrementUnreadMentionCountLocked),
		store.ChannelsReceivedLastViewedAt: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(store.LastViewedAtPayload); ok {
				s.receivedLastViewedAtLocked(p.ChannelId, p.LastViewedAt)
			}
		},
		store.ChannelsMarkViewed: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(store.ChannelViewedPayload); ok {
				s.markChannelViewedLocked(p.ChannelId, p.ViewedAt)
			}
		},
		store.ChannelsRemoveUserFromTeamChannels: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(store.TeamUserPayload); ok {
				for id, ch := range s.channels.byId {
					if ch.TeamId == p.TeamId {
						s.channelMemberRemovedLocked(id, p.UserId)
					}
				}
			}
		},
		store.ChannelsPostUnreadSuccess: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(store.PostUnreadPayload); ok {
				s.postUnreadSuccessLocked(p)
			}
		},
	}
}
