// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

import (
	"errors"
	"math/rand"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"
	"github.com/mattermost/mattermost/server/public/model"
)

var (
	ErrEmptyMap                = errors.New("memstore: cannot select from an empty map")
	ErrEmptySlice              = errors.New("memstore: cannot select from an empty slice")
	ErrLenMismatch             = errors.New("memstore: cannot select from a map, not enough elements")
	ErrTeamNotFound            = errors.New("memstore: team not found")
	ErrUserNotSet              = errors.New("memstore: user is not set")
	ErrTeamStoreEmpty          = errors.New("memstore: team store is empty")
	ErrChannelStoreEmpty       = errors.New("memstore: channel store is empty")
	ErrChannelNotFound         = errors.New("memstore: channel not found")
	ErrPostNotFound            = errors.New("memstore: post not found")
	ErrInvalidData             = errors.New("memstore: invalid data found")
	ErrThreadNotFound          = errors.New("memstore: thread not found")
	ErrMaxAttempts             = errors.New("memstore: maximum number of attempts tried")
	ErrDraftNotFound           = errors.New("memstore: draft not found")
	ErrScheduledPostStoreEmpty = errors.New("memstore: scheduled post store is empty")
)

func isSelectionType(st, t store.SelectionType) bool {
	return (st & t) == t
}

// RandomTeam returns a random team for the current user.
func (s *MemStore) RandomTeam(st store.SelectionType) (model.Team, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	if s.user == nil {
		return model.Team{}, ErrUserNotSet
	}

	var currTeamId string
	if s.teams.current != nil {
		currTeamId = s.teams.current.Id
	}

	var teams []*model.Team
	for teamId, team := range s.teams.byId {
		if (currTeamId == teamId) && isSelectionType(st, store.SelectNotCurrent) {
			continue
		}
		_, isMember := s.myTeamMemberLocked(teamId)
		if isMember && isSelectionType(st, store.SelectMemberOf) {
			teams = append(teams, team)
		}
		if !isMember && isSelectionType(st, store.SelectNotMemberOf) {
			teams = append(teams, team)
		}
	}

	if len(teams) == 0 {
		return model.Team{}, ErrTeamStoreEmpty
	}

	idx := rand.Intn(len(teams))

	return *teams[idx], nil
}

func excludeChannelType(st store.SelectionType, channelType model.ChannelType) bool {
	m := map[store.SelectionType]model.ChannelType{
		store.SelectNotPublic:  model.ChannelTypeOpen,
		store.SelectNotPrivate: model.ChannelTypePrivate,
		store.SelectNotDirect:  model.ChannelTypeDirect,
		store.SelectNotGroup:   model.ChannelTypeGroup,
	}

	for s, t := range m {
		if isSelectionType(st, s) && channelType == t {
			return true
		}
	}

	return false
}

// RandomChannel returns a random channel for the given teamId for the current
// user.
func (s *MemStore) RandomChannel(teamId string, st store.SelectionType) (model.Channel, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	if s.user == nil {
		return model.Channel{}, ErrUserNotSet
	}

	if s.teams.byId[teamId] == nil {
		return model.Channel{}, ErrTeamNotFound
	}

	var currChanId string
	if s.channels.current != nil {
		currChanId = s.channels.current.Id
	}

	var channels []*model.Channel
	for channelId, channel := range s.channels.byId {
		if (currChanId == channelId) && isSelectionType(st, store.SelectNotCurrent) {
			continue
		}
		if excludeChannelType(st, channel.Type) {
			continue
		}
		_, isMember := s.myChannelMemberLocked(channelId)
		if (channel.Type == model.ChannelTypeOpen || channel.Type == model.ChannelTypePrivate) && channel.TeamId != teamId {
			continue
		}
		if isMember && isSelectionType(st, store.SelectMemberOf) {
			channels = append(channels, channel)
		}
		if !isMember && isSelectionType(st, store.SelectNotMemberOf) {
			channels = append(channels, channel)
		}
	}

	if len(channels) == 0 {
		return model.Channel{}, ErrChannelStoreEmpty
	}

	idx := rand.Intn(len(channels))

	return *channels[idx], nil
}

// RandomUser returns a random user from the set of users.
func (s *MemStore) RandomUser() (model.User, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	return s.randomUser()
}

// storedUsersLocked returns the stored users, in slot order. The caller holds
// s.lock. The ringMap cannot hold nil entries.
func (s *MemStore) storedUsersLocked() []*model.User {
	users := make([]*model.User, 0, s.users.profiles.len())
	s.users.profiles.each(func(_ string, u *model.User) bool {
		users = append(users, u)
		return true
	})
	return users
}

// randomUser picks a random user other than the current one. It walks the
// ring once instead of building a slice of the users.
func (s *MemStore) randomUser() (model.User, error) {
	// If the current user is stored it is skipped on selection, so it does not
	// count as a candidate. This also avoids spinning indefinitely when the
	// store holds only the current user.
	candidates := s.users.profiles.len()
	if _, ok := s.users.profiles.get(s.user.Id); ok {
		candidates--
	}
	if candidates < 1 {
		return model.User{}, ErrLenMismatch
	}

	idx := rand.Intn(candidates)
	var picked *model.User
	s.users.profiles.each(func(_ string, u *model.User) bool {
		if u.Id == s.user.Id {
			return true
		}
		if idx == 0 {
			picked = u
			return false
		}
		idx--
		return true
	})
	if picked == nil || picked.Id == "" {
		return model.User{}, ErrInvalidData
	}
	return *picked, nil
}

// randomUserFrom picks a random user other than the current one from users,
// which must be the stored users as returned by storedUsersLocked.
func (s *MemStore) randomUserFrom(users []*model.User) (model.User, error) {
	// We check if the current user is present in the stored map of users.
	// If so we increment by one minLen since we purposely skip the current user on selection.
	// This is done to avoid spinning indefinitely in case the store holds only one
	// user and that being the current one.
	minLen := 1
	if _, ok := s.users.profiles.get(s.user.Id); ok {
		minLen++
	}
	if len(users) < minLen {
		return model.User{}, ErrLenMismatch
	}

	for {
		user := users[rand.Intn(len(users))]
		if user.Id == "" {
			return model.User{}, ErrInvalidData
		}
		// We don't want to pick ourselves.
		if user.Id == s.user.Id {
			continue
		}
		return *user, nil
	}
}

// RandomUsers returns N random users from the set of users.
func (s *MemStore) RandomUsers(n int) ([]model.User, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	// We check if the current user is present in the stored map of users.
	// If so we decrement by one the maximum number of selectable users (numUsers)
	// since RandomUser() will never return the current one.
	// This is done to avoid spinning indefinitely when trying to pick N users in
	// a store of exactly N users and one of them being the current one.
	numUsers := s.users.profiles.len()
	if _, ok := s.users.profiles.get(s.user.Id); ok {
		numUsers--
	}
	if n > numUsers {
		return nil, ErrLenMismatch
	}

	stored := s.storedUsersLocked()
	users := make([]model.User, 0, n)
	for len(users) < n {
		u, err := s.randomUserFrom(stored)
		if err != nil {
			return nil, err
		}
		var found bool
		for _, ou := range users {
			if ou.Id == u.Id {
				found = true
				break
			}
		}
		if found {
			continue
		}
		users = append(users, u)
	}
	return users, nil
}

// RandomPost returns a random post.
func (s *MemStore) RandomPost(st store.SelectionType) (model.Post, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	var pick reservoir[*model.Post]

	// Simplest case: just get a random user post from the stored posts.
	if isSelectionType(st, store.SelectAny) {
		s.posts.byId.each(func(_ string, p *model.Post) bool {
			if p.Type == "" && p.DeleteAt == 0 {
				pick.offer(p)
			}
			return true
		})
	} else {
		// Preflight checks: make sure that both user and current channel are set
		if s.user == nil {
			return model.Post{}, ErrUserNotSet
		}
		var currChanId string
		if s.channels.current != nil {
			currChanId = s.channels.current.Id
		}

		s.posts.byId.each(func(_ string, p *model.Post) bool {
			if p.Type != "" || p.DeleteAt != 0 {
				return true
			}

			channel, _ := s.channelLocked(p.ChannelId)
			if channel == nil {
				return true
			}
			if (currChanId == channel.Id) && isSelectionType(st, store.SelectNotCurrent) {
				return true
			}
			if excludeChannelType(st, channel.Type) {
				return true
			}
			if !isSelectionType(st, store.SelectMemberOf) && !isSelectionType(st, store.SelectNotMemberOf) {
				pick.offer(p)
			} else {
				_, isMember := s.myChannelMemberLocked(channel.Id)
				if isMember && isSelectionType(st, store.SelectMemberOf) {
					pick.offer(p)
				}
				if !isMember && isSelectionType(st, store.SelectNotMemberOf) {
					pick.offer(p)
				}
			}
			return true
		})
	}

	if pick.n == 0 {
		return model.Post{}, ErrPostNotFound
	}

	return *pick.picked.Clone(), nil
}

// reservoir picks one item uniformly out of a stream of candidates without
// holding them in a slice.
type reservoir[T any] struct {
	picked T
	n      int
}

func (r *reservoir[T]) offer(v T) {
	r.n++
	if rand.Intn(r.n) == 0 {
		r.picked = v
	}
}

// randomPostForChannelLocked returns a copy of a random post of the channel
// that satisfies the filter. With Config.TrackPostOrder it only visits the ids
// of the channel, otherwise it scans the stored posts. The caller holds s.lock.
func (s *MemStore) randomPostForChannelLocked(channelId string, filter func(p *model.Post) bool) (model.Post, error) {
	var pick reservoir[*model.Post]
	if s.posts.trackOrder {
		for _, id := range s.posts.inChannel[channelId] {
			if p, ok := s.posts.byId.get(id); ok && p.ChannelId == channelId && filter(p) {
				pick.offer(p)
			}
		}
	} else {
		s.posts.byId.each(func(_ string, p *model.Post) bool {
			if p.ChannelId == channelId && filter(p) {
				pick.offer(p)
			}
			return true
		})
	}

	if pick.n == 0 {
		return model.Post{}, ErrPostNotFound
	}

	return *pick.picked.Clone(), nil
}

// RandomPostForChannel returns a random post for the given channel.
func (s *MemStore) RandomPostForChannel(channelId string) (model.Post, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	return s.randomPostForChannelLocked(channelId, func(p *model.Post) bool {
		return p.Type == "" && p.DeleteAt == 0
	})
}

// RandomReplyPostForChannel returns a random reply post for the given channel.
func (s *MemStore) RandomReplyPostForChannel(channelId string) (model.Post, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	return s.randomPostForChannelLocked(channelId, func(p *model.Post) bool {
		return p.Type == "" && p.DeleteAt == 0 && p.RootId != ""
	})
}

// RandomPostForChannelForUser returns a random post for the given channel made
// by the given user.
func (s *MemStore) RandomPostForChannelByUser(channelId, userId string) (model.Post, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	return s.randomPostForChannelLocked(channelId, func(p *model.Post) bool {
		return p.UserId == userId && p.Type == "" && p.DeleteAt == 0
	})
}

// RandomEmoji returns a random emoji.
func (s *MemStore) RandomEmoji() (model.Emoji, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	if len(s.filesEmojis.emojis) == 0 {
		return model.Emoji{}, ErrEmptySlice
	}
	return *s.filesEmojis.emojis[rand.Intn(len(s.filesEmojis.emojis))], nil
}

// RandomChannelMember returns a random channel member for a channel.
func (s *MemStore) RandomChannelMember(channelId string) (model.ChannelMember, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	members := s.channelMembersLocked(channelId)
	if len(members) == 0 {
		return model.ChannelMember{}, ErrEmptyMap
	}
	return members[rand.Intn(len(members))], nil
}

// RandomTeamMember returns a random team member for a team.
func (s *MemStore) RandomTeamMember(teamId string) (model.TeamMember, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	teamMemberMap := s.teams.members[teamId]
	key, err := pickRandomKeyFromMap(teamMemberMap)
	if err != nil {
		return model.TeamMember{}, err
	}
	return *teamMemberMap[key], nil
}

func (s *MemStore) RandomCategory(teamID string) (model.SidebarCategoryWithChannels, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	teamCat := s.categoriesBookmarks.categories[teamID]

	key, err := pickRandomKeyFromMap(teamCat)
	if err != nil {
		return model.SidebarCategoryWithChannels{}, err
	}

	category := *teamCat[key]
	tmp := make([]string, len(category.Channels))
	copy(tmp, category.Channels)
	category.Channels = tmp
	return category, nil
}

func (s *MemStore) RandomProperty() *model.PropertyField {
	fields := s.GetCPAFields()
	if len(fields) > 0 {
		index := rand.Intn(len(fields))
		return fields[index]
	}
	return nil
}

func pickRandomKeyFromMap[K comparable, V any](m map[K]V) (K, error) {
	var def K
	if len(m) == 0 {
		return def, ErrEmptyMap
	}
	keys := make([]K, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	idx := rand.Intn(len(m))
	return keys[idx], nil
}

// RandomThread returns a random thread. Only the picked thread is cloned.
func (s *MemStore) RandomThread() (store.ThreadResponseWrapped, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	var pick reservoir[*store.ThreadResponseWrapped]
	s.threads.byId.each(func(_ string, t *store.ThreadResponseWrapped) bool {
		pick.offer(t)
		return true
	})
	if pick.n == 0 {
		return store.ThreadResponseWrapped{}, ErrThreadNotFound
	}
	return *cloneThreadResponse(pick.picked, &store.ThreadResponseWrapped{}), nil
}

// RandomDraftForTeam returns a random draft of the current user for the given team
func (s *MemStore) RandomDraftForTeam(teamId string) (*model.Draft, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	var drafts []*model.Draft
	for _, draft := range s.draftsScheduled.drafts[teamId] {
		if draft.UserId == s.user.Id {
			drafts = append(drafts, draft)
		}
	}

	if len(drafts) == 0 {
		return nil, ErrDraftNotFound
	}

	return drafts[rand.Intn(len(drafts))], nil
}

func (s *MemStore) GetRandomScheduledPost() (*model.ScheduledPost, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	// Check if scheduledPosts is empty
	if len(s.draftsScheduled.scheduledPosts) == 0 {
		return &model.ScheduledPost{}, ErrScheduledPostStoreEmpty
	}

	var keys []string
	for key, innerMap := range s.draftsScheduled.scheduledPosts {
		if len(innerMap) > 0 {
			keys = append(keys, key)
		}
	}

	if len(keys) == 0 {
		return &model.ScheduledPost{}, ErrScheduledPostStoreEmpty
	}

	selectedInnerMap := s.draftsScheduled.scheduledPosts[keys[rand.Intn(len(keys))]]

	// Pick a random index for the inner map
	randomInnerIndex := rand.Intn(len(selectedInnerMap))
	var selectedPost *model.ScheduledPost
	innerIndex := 0
	for _, post := range selectedInnerMap {
		if innerIndex == randomInnerIndex {
			selectedPost = post[rand.Intn(len(post))]
			break
		}
		innerIndex++
	}

	return selectedPost, nil
}
