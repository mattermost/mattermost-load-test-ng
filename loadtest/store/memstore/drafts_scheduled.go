// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

// Mirrors W/reducers/entities/drafts.ts (via W/reducers/storage) and scheduled_posts.ts.

import (
	"errors"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"

	"github.com/mattermost/mattermost/server/public/model"
)

// draftsScheduledState holds the drafts and scheduled posts slices.
type draftsScheduledState struct {
	// drafts maps team id -> channel or root id -> draft.
	drafts map[string]map[string]*model.Draft
	// scheduledPosts maps team id -> channel or thread id -> scheduled posts.
	scheduledPosts map[string]map[string][]*model.ScheduledPost
}

// reset empties the slices (LOGOUT_SUCCESS).
func (d *draftsScheduledState) reset() {
	d.drafts = map[string]map[string]*model.Draft{}
	d.scheduledPosts = map[string]map[string][]*model.ScheduledPost{}
}

// SetDraft stores the draft for the given teamId, and channelId or rootId.
func (s *MemStore) SetDraft(teamId, id string, draft *model.Draft) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	if draft == nil {
		return errors.New("memstore: draft should not be nil")
	}

	if s.draftsScheduled.drafts[teamId] == nil {
		s.draftsScheduled.drafts[teamId] = map[string]*model.Draft{}
	}

	s.draftsScheduled.drafts[teamId][id] = draft
	return nil
}

// SetDrafts stores the given drafts.
func (s *MemStore) SetDrafts(teamId string, drafts []*model.Draft) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	s.draftsScheduled.drafts[teamId] = map[string]*model.Draft{}
	for _, d := range drafts {
		rootID := d.RootId
		// Note: rootID should never be empty.
		// Need to verify if this is the right logic.
		if rootID == "" {
			rootID = d.ChannelId
		}
		s.draftsScheduled.drafts[teamId][rootID] = d
	}

	return nil
}

// DeleteDraft removes the draft of the given channel, or of the given thread
// if rootId is set, from the given team.
func (s *MemStore) DeleteDraft(teamId, channelId, rootId string) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	id := rootId
	if id == "" {
		id = channelId
	}

	delete(s.draftsScheduled.drafts[teamId], id)
	return nil
}

func (s *MemStore) SetScheduledPost(teamId string, scheduledPost *model.ScheduledPost) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	if scheduledPost == nil {
		return errors.New("memstore: scheduled post should not be nil")
	}

	if s.draftsScheduled.scheduledPosts == nil {
		s.draftsScheduled.scheduledPosts = map[string]map[string][]*model.ScheduledPost{}
	}

	if s.draftsScheduled.scheduledPosts[teamId] == nil {
		s.draftsScheduled.scheduledPosts[teamId] = map[string][]*model.ScheduledPost{}
	}

	channelOrThreadId := scheduledPost.ChannelId
	if scheduledPost.RootId != "" {
		channelOrThreadId = scheduledPost.RootId
	}

	s.draftsScheduled.scheduledPosts[teamId][channelOrThreadId] = append(s.draftsScheduled.scheduledPosts[teamId][channelOrThreadId], scheduledPost)
	return nil
}

func (s *MemStore) DeleteScheduledPost(scheduledPost *model.ScheduledPost) {
	s.lock.Lock()
	defer s.lock.Unlock()

	for teamId := range s.draftsScheduled.scheduledPosts {
		channelOrThreadId := scheduledPost.ChannelId
		if scheduledPost.RootId != "" {
			channelOrThreadId = scheduledPost.RootId
		}

		// find index of scheduledPost in s.draftsScheduled.scheduledPosts[teamId][channelOrThreadId] and if found, delete it
		for i, sp := range s.draftsScheduled.scheduledPosts[teamId][channelOrThreadId] {
			if sp.Id == scheduledPost.Id {
				s.draftsScheduled.scheduledPosts[teamId][channelOrThreadId] = append(s.draftsScheduled.scheduledPosts[teamId][channelOrThreadId][:i], s.draftsScheduled.scheduledPosts[teamId][channelOrThreadId][i+1:]...)
				break
			}
		}
	}
}

func (s *MemStore) UpdateScheduledPost(teamId string, scheduledPost *model.ScheduledPost) {
	s.lock.Lock()
	defer s.lock.Unlock()

	channelOrThreadId := scheduledPost.ChannelId
	if scheduledPost.RootId != "" {
		channelOrThreadId = scheduledPost.RootId
	}

	if _, ok := s.draftsScheduled.scheduledPosts[teamId]; !ok {
		s.draftsScheduled.scheduledPosts[teamId] = map[string][]*model.ScheduledPost{
			channelOrThreadId: {scheduledPost},
		}
		return
	}

	for i := range s.draftsScheduled.scheduledPosts[teamId][channelOrThreadId] {
		if s.draftsScheduled.scheduledPosts[teamId][channelOrThreadId][i].Id == scheduledPost.Id {
			s.draftsScheduled.scheduledPosts[teamId][channelOrThreadId][i] = scheduledPost
			break
		}
	}
}

// draftsScheduledReducers returns the reducers of the slice by action type.
func draftsScheduledReducers() map[store.ActionType]reducerFn {
	return map[store.ActionType]reducerFn{}
}
