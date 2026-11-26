// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

// Mirrors W/reducers/entities/channels.ts and W/selectors/entities/channels.ts.

import (
	"errors"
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
	byId    map[string]*model.Channel
	current *model.Channel
	stats   map[string]*model.ChannelStats
	// members holds the stored members of every channel, bounded by
	// MaxStoredChannelMembers.
	members *ringMap[channelMemberKey, model.ChannelMember]
	// membersByChannel indexes the user ids of members by channel id, so that
	// listing the members of a channel does not scan every stored member. It
	// is kept in sync with members by upsertMember and removeMember.
	membersByChannel map[string]map[string]struct{}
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
	c.members.reset()
	c.membersByChannel = map[string]map[string]struct{}{}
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
	return s.channels.members.get(channelMemberKey{channelId, s.currentUserIdLocked()})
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

// channelMembersLocked returns the stored members of the given channel.
// The caller holds s.lock.
func (s *MemStore) channelMembersLocked(channelId string) model.ChannelMembers {
	var members model.ChannelMembers
	for userId := range s.channels.membersByChannel[channelId] {
		if cm, ok := s.channels.members.get(channelMemberKey{channelId, userId}); ok {
			members = append(members, *cm)
		}
	}
	return members
}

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
	s.lock.Lock()
	defer s.lock.Unlock()
	if channel == nil {
		return errors.New("memstore: channel should not be nil")
	}
	s.channels.byId[channel.Id] = channel
	return nil
}

// GetCurrentChannel returns the channel the user is currently viewing.
func (s *MemStore) CurrentChannel() (*model.Channel, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	if s.channels.current == nil {
		return nil, ErrChannelNotFound
	}
	chanCopy := *s.channels.current
	return &chanCopy, nil
}

// SetCurrentChannel stores the channel the user is currently viewing.
func (s *MemStore) SetCurrentChannel(channel *model.Channel) error {
	s.lock.Lock()
	defer s.lock.Unlock()
	if channel == nil {
		return errors.New("memstore: channel should not be nil")
	}
	s.channels.current = channel
	return nil
}

// Channels returns all the channels for a team.
// This means no DM/GM channels are returned.
func (s *MemStore) Channels(teamId string) ([]model.Channel, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	var channels []model.Channel
	for _, channel := range s.channels.byId {
		if channel.TeamId == teamId {
			channels = append(channels, *channel)
		}
	}
	return channels, nil
}

// SetChannels adds the given channels to the store.
func (s *MemStore) SetChannels(channels []*model.Channel) error {
	if channels == nil {
		return errors.New("memstore: channels should not be nil")
	}
	for _, channel := range channels {
		if err := s.SetChannel(channel); err != nil {
			return err
		}
	}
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

	return s.channels.stats[channelId], nil
}

// SetChannelStats stores statistics for the given channelId.
func (s *MemStore) SetChannelStats(channelId string, stats *model.ChannelStats) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	if channelId == "" {
		return errors.New("memstore: channelId should not be empty")
	}

	s.channels.stats[channelId] = stats

	return nil
}

// SetChannelMembers stores the given channel members in the store.
func (s *MemStore) SetChannelMembers(channelMembers model.ChannelMembers) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	if channelMembers == nil {
		return errors.New("memstore: channelMembers should not be nil")
	}

	for i := range channelMembers {
		cm := &channelMembers[i]
		s.channels.upsertMember(cm)
	}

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
	s.lock.Lock()
	defer s.lock.Unlock()

	if channelMember == nil {
		return errors.New("memstore: channelMember should not be nil")
	}

	if channelId != channelMember.ChannelId {
		return errors.New("memstore: channelMember is not valid")
	}

	s.channels.upsertMember(channelMember)

	return nil
}

// ChannelMember returns the channel member for the given channelId and userId.
func (s *MemStore) ChannelMember(channelId, userId string) (model.ChannelMember, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	var cm model.ChannelMember
	if m, ok := s.channels.members.get(channelMemberKey{channelId, userId}); ok {
		cm = *m
	}
	return cm, nil
}

// RemoveChannelMember removes the channel member for the specified channel and user.
func (s *MemStore) RemoveChannelMember(channelId string, userId string) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	s.channels.removeMember(channelId, userId)
	return nil
}

// channelsReducers returns the reducers of the slice by action type.
func channelsReducers() map[store.ActionType]reducerFn {
	return map[store.ActionType]reducerFn{}
}
