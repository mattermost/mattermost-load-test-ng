// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

// Mirrors W/reducers/entities/scheduled_posts.ts, and the drafts the webapp
// keeps in its storage reducers (keys draft_<channel id> and
// comment_draft_<root id>, see WA/actions/post_actions.ts).
//
// Deviations from the webapp:
//   - Drafts and scheduled posts are kept by team (the legacy API is team
//     keyed, and DM/GM scheduled posts use the "directChannels" team like the
//     webapp does) instead of by id with team lists.
//   - Both are small by construction (the server limits them per user) and not bounded.
//   - Stored values are copies of the ones given by the caller; selectors return copies.

import (
	"errors"
	"maps"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"

	"github.com/mattermost/mattermost/server/public/model"
)

const (
	draftKeyPrefix        = "draft_"
	commentDraftKeyPrefix = "comment_draft_"
	// directChannelsTeamId is where the webapp keeps the scheduled posts without team.
	directChannelsTeamId = "directChannels"
)

// draftsScheduledState holds the drafts and scheduled posts slices.
type draftsScheduledState struct {
	// drafts maps team id -> draft key -> draft.
	drafts map[string]map[string]*model.Draft
	// scheduledPosts maps team id -> channel or thread id -> scheduled posts.
	scheduledPosts map[string]map[string][]*model.ScheduledPost
}

// reset empties the slices (LOGOUT_SUCCESS).
func (d *draftsScheduledState) reset() {
	d.drafts = map[string]map[string]*model.Draft{}
	d.scheduledPosts = map[string]map[string][]*model.ScheduledPost{}
}

// draftKey returns the key of the draft of a channel, or of a thread if rootId is set.
func draftKey(channelId, rootId string) string {
	if rootId != "" {
		return commentDraftKeyPrefix + rootId
	}
	return draftKeyPrefix + channelId
}

func scheduledTeamKey(teamId string) string {
	if teamId == "" {
		return directChannelsTeamId
	}
	return teamId
}

func scheduledChannelOrThreadId(sp *model.ScheduledPost) string {
	if sp.RootId != "" {
		return sp.RootId
	}
	return sp.ChannelId
}

// upsertUserDraftLocked stores the draft unless a newer one is stored for the
// same channel or thread.
func (s *MemStore) upsertUserDraftLocked(teamId string, draft *model.Draft) {
	if draft == nil {
		return
	}
	if s.draftsScheduled.drafts[teamId] == nil {
		s.draftsScheduled.drafts[teamId] = map[string]*model.Draft{}
	}
	key := draftKey(draft.ChannelId, draft.RootId)
	if old, ok := s.draftsScheduled.drafts[teamId][key]; ok && old.UpdateAt > draft.UpdateAt {
		return
	}
	s.draftsScheduled.drafts[teamId][key] = copyDraft(&model.Draft{}, draft)
}

// deleteUserDraftLocked removes the draft of the channel, or of the thread if rootId is set.
func (s *MemStore) deleteUserDraftLocked(teamId, channelId, rootId string) {
	drafts := s.draftsScheduled.drafts[teamId]
	delete(drafts, draftKey(channelId, rootId))
	if len(drafts) == 0 {
		delete(s.draftsScheduled.drafts, teamId)
	}
}

// scheduledPostsReceivedLocked replaces the scheduled posts of each team in
// the payload, and, if prune is set, drops those of the other teams.
func (s *MemStore) scheduledPostsReceivedLocked(byTeam map[string][]*model.ScheduledPost, prune bool) {
	d := &s.draftsScheduled
	if prune {
		d.scheduledPosts = map[string]map[string][]*model.ScheduledPost{}
	}
	for teamId, sps := range byTeam {
		teamKey := scheduledTeamKey(teamId)
		delete(d.scheduledPosts, teamKey)
		for _, sp := range sps {
			s.scheduledPostReceivedLocked(teamKey, sp)
		}
	}
}

// scheduledPostReceivedLocked stores the scheduled post of the team, replacing
// the one with the same id if any.
func (s *MemStore) scheduledPostReceivedLocked(teamId string, sp *model.ScheduledPost) {
	if sp == nil {
		return
	}
	sp = copyScheduledPost(sp)
	d := &s.draftsScheduled
	teamKey := scheduledTeamKey(teamId)
	if d.scheduledPosts[teamKey] == nil {
		d.scheduledPosts[teamKey] = map[string][]*model.ScheduledPost{}
	}
	id := scheduledChannelOrThreadId(sp)
	list := d.scheduledPosts[teamKey][id]
	if sp.Id != "" {
		for i := range list {
			if list[i].Id == sp.Id {
				list[i] = sp
				return
			}
		}
	}
	d.scheduledPosts[teamKey][id] = append(list, sp)
}

// scheduledPostDeletedLocked removes the scheduled post, whatever its team.
func (s *MemStore) scheduledPostDeletedLocked(sp *model.ScheduledPost) {
	if sp == nil {
		return
	}
	d := &s.draftsScheduled
	id := scheduledChannelOrThreadId(sp)
	for teamKey, byId := range d.scheduledPosts {
		list := byId[id]
		for i := range list {
			if list[i].Id != sp.Id {
				continue
			}
			list = append(list[:i], list[i+1:]...)
			if len(list) == 0 {
				delete(byId, id)
			} else {
				byId[id] = list
			}
			if len(byId) == 0 {
				delete(d.scheduledPosts, teamKey)
			}
			return
		}
	}
}

// UpsertUserDraft stores a draft, unless a newer one is stored.
//
// Handles UPSERT_USER_DRAFT.
func (s *MemStore) UpsertUserDraft(teamId string, draft *model.Draft) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.upsertUserDraftLocked(teamId, draft)
}

// DeleteUserDraft removes the draft of the channel, or of the thread if rootId is set.
//
// Handles DELETE_USER_DRAFT.
func (s *MemStore) DeleteUserDraft(teamId, channelId, rootId string) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.deleteUserDraftLocked(teamId, channelId, rootId)
}

// ScheduledPostsReceived stores the scheduled posts of some teams.
//
// Handles SCHEDULED_POSTS_RECEIVED.
func (s *MemStore) ScheduledPostsReceived(byTeam map[string][]*model.ScheduledPost, prune bool) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.scheduledPostsReceivedLocked(byTeam, prune)
}

// SingleScheduledPostReceived stores a scheduled post.
//
// Handles SINGLE_SCHEDULED_POST_RECEIVED and SCHEDULED_POST_UPDATED.
func (s *MemStore) SingleScheduledPostReceived(teamId string, sp *model.ScheduledPost) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.scheduledPostReceivedLocked(teamId, sp)
}

// ScheduledPostDeleted removes a scheduled post.
//
// Handles SCHEDULED_POST_DELETED.
func (s *MemStore) ScheduledPostDeleted(sp *model.ScheduledPost) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.scheduledPostDeletedLocked(sp)
}

// SetDraft stores the draft for the given teamId, and channelId or rootId.
// The draft is stored under the channel or root it holds, and is ignored if a
// newer one is stored.
func (s *MemStore) SetDraft(teamId, id string, draft *model.Draft) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	if draft == nil {
		return errors.New("memstore: draft should not be nil")
	}

	s.upsertUserDraftLocked(teamId, draft)
	return nil
}

// SetDrafts stores the given drafts, replacing the ones of the team.
func (s *MemStore) SetDrafts(teamId string, drafts []*model.Draft) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	delete(s.draftsScheduled.drafts, teamId)
	for _, d := range drafts {
		s.upsertUserDraftLocked(teamId, d)
	}

	return nil
}

// DeleteDraft removes the draft of the given channel, or of the given thread
// if rootId is set, from the given team.
func (s *MemStore) DeleteDraft(teamId, channelId, rootId string) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	s.deleteUserDraftLocked(teamId, channelId, rootId)
	return nil
}

// Draft returns a copy of the draft of the channel, or of the thread if rootId is set.
func (s *MemStore) Draft(teamId, channelId, rootId string) (*model.Draft, bool) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	d, ok := s.draftsScheduled.drafts[teamId][draftKey(channelId, rootId)]
	if !ok {
		return nil, false
	}
	return copyDraft(&model.Draft{}, d), true
}

// ScheduledPostsInTeam returns copies of the scheduled posts of the team.
func (s *MemStore) ScheduledPostsInTeam(teamId string) []*model.ScheduledPost {
	s.lock.RLock()
	defer s.lock.RUnlock()

	var sps []*model.ScheduledPost
	for _, list := range s.draftsScheduled.scheduledPosts[scheduledTeamKey(teamId)] {
		for _, sp := range list {
			sps = append(sps, copyScheduledPost(sp))
		}
	}
	return sps
}

// ScheduledPostsForChannelOrThread returns copies of the scheduled posts of
// the channel, or of the thread if its root id is given.
func (s *MemStore) ScheduledPostsForChannelOrThread(id string) []*model.ScheduledPost {
	s.lock.RLock()
	defer s.lock.RUnlock()

	var sps []*model.ScheduledPost
	for _, byId := range s.draftsScheduled.scheduledPosts {
		for _, sp := range byId[id] {
			sps = append(sps, copyScheduledPost(sp))
		}
	}
	return sps
}

// SetScheduledPost stores the scheduled post, replacing the one with the same id.
func (s *MemStore) SetScheduledPost(teamId string, scheduledPost *model.ScheduledPost) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	if scheduledPost == nil {
		return errors.New("memstore: scheduled post should not be nil")
	}

	s.scheduledPostReceivedLocked(teamId, scheduledPost)
	return nil
}

// DeleteScheduledPost removes the scheduled post.
func (s *MemStore) DeleteScheduledPost(scheduledPost *model.ScheduledPost) {
	s.lock.Lock()
	defer s.lock.Unlock()

	s.scheduledPostDeletedLocked(scheduledPost)
}

// UpdateScheduledPost stores the scheduled post, replacing the one with the
// same id, or adding it if it is not stored.
func (s *MemStore) UpdateScheduledPost(teamId string, scheduledPost *model.ScheduledPost) {
	s.lock.Lock()
	defer s.lock.Unlock()

	s.scheduledPostReceivedLocked(teamId, scheduledPost)
}

// copyDraft copies the fields of src into dst, and returns dst. A model.Draft
// holds a mutex, so it cannot be copied by value.
func copyDraft(dst, src *model.Draft) *model.Draft {
	dst.CreateAt = src.CreateAt
	dst.UpdateAt = src.UpdateAt
	dst.DeleteAt = src.DeleteAt
	dst.UserId = src.UserId
	dst.ChannelId = src.ChannelId
	dst.RootId = src.RootId
	dst.Message = src.Message
	dst.Type = src.Type
	dst.SetProps(src.GetProps())
	dst.FileIds = append(model.StringArray(nil), src.FileIds...)
	dst.Metadata = nil
	if src.Metadata != nil {
		dst.Metadata = src.Metadata.Copy()
	}
	dst.Priority = maps.Clone(src.Priority)
	return dst
}

func copyScheduledPost(src *model.ScheduledPost) *model.ScheduledPost {
	dst := &model.ScheduledPost{
		Id:             src.Id,
		ScheduledAt:    src.ScheduledAt,
		ProcessedAt:    src.ProcessedAt,
		ErrorCode:      src.ErrorCode,
		RepeatType:     src.RepeatType,
		RepeatTimezone: src.RepeatTimezone,
	}
	copyDraft(&dst.Draft, &src.Draft)
	return dst
}

// draftsScheduledReducers returns the reducers of the slice by action type.
func draftsScheduledReducers() map[store.ActionType]reducerFn {
	return map[store.ActionType]reducerFn{
		store.DraftsUpsertUserDraft: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(*store.DraftUpserted); ok {
				s.upsertUserDraftLocked(p.TeamId, p.Draft)
			}
		},
		store.DraftsDeleteUserDraft: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(*store.DraftDeleted); ok {
				s.deleteUserDraftLocked(p.TeamId, p.ChannelId, p.RootId)
			}
		},
		store.ScheduledPostsScheduledPostsReceived: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(*store.ScheduledPostsReceived); ok {
				s.scheduledPostsReceivedLocked(p.ScheduledPostsByTeamId, p.Prune)
			}
		},
		store.ScheduledPostsSingleScheduledPostReceived: scheduledPostReceivedReducer,
		store.ScheduledPostsScheduledPostUpdated:        scheduledPostReceivedReducer,
		store.ScheduledPostsScheduledPostDeleted: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(*store.ScheduledPostDeleted); ok {
				s.scheduledPostDeletedLocked(p.ScheduledPost)
			}
		},
		store.UsersLogoutSuccess: func(s *MemStore, _ store.Action) {
			s.draftsScheduled.reset()
		},
	}
}

func scheduledPostReceivedReducer(s *MemStore, a store.Action) {
	if p, ok := a.Data.(*store.ScheduledPostReceived); ok {
		s.scheduledPostReceivedLocked(p.TeamId, p.ScheduledPost)
	}
}
