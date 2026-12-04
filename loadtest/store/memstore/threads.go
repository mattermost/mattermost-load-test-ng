// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

// Mirrors W/reducers/entities/threads/ and W/selectors/entities/threads.ts.
//
// Deviations from the webapp:
//   - threadsInTeam and unreadThreadsInTeam are not stored: the selectors derive
//     them from the stored threads and their channels.
//   - counts mirrors countsIncludingDirect; the counts without DM/GM threads are not tracked.
//   - Threads are only created by the RECEIVED_* actions: READ_CHANGED_THREAD
//     and FOLLOW_CHANGED_THREAD do not create a thread that is not stored.
//   - is_following is kept in threadsState.unfollowed, since the thread
//     response of the model has no such field.

import (
	"errors"
	"sort"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"
	"github.com/mattermost/mattermost/server/public/model"
)

// threadsState holds the threads slice.
type threadsState struct {
	// byId holds the stored threads by root post id, bounded by MaxStoredThreads.
	byId *ringMap[string, store.ThreadResponseWrapped]
	// unfollowed holds the ids of the stored threads the user does not follow
	// (is_following == false). A stored thread is followed unless listed here.
	// It never holds an id that is not in byId, so it is bounded as well.
	unfollowed map[string]struct{}
	// counts maps team id -> thread counters. It mirrors countsIncludingDirect
	// of the webapp.
	counts map[string]store.ThreadCounts
}

func newThreadsState(config *Config) (threadsState, error) {
	byId, err := newRingMap[string, store.ThreadResponseWrapped](config.MaxStoredThreads)
	if err != nil {
		return threadsState{}, err
	}
	byId.copyFn = func(dst, src *store.ThreadResponseWrapped) { cloneThreadResponse(src, dst) }
	return threadsState{
		byId:       byId,
		unfollowed: map[string]struct{}{},
		counts:     map[string]store.ThreadCounts{},
	}, nil
}

// reset empties the slice (LOGOUT_SUCCESS). The container is kept.
func (t *threadsState) reset() {
	t.byId.reset()
	t.unfollowed = map[string]struct{}{}
	t.counts = map[string]store.ThreadCounts{}
}

// threadLocked returns the stored thread for the given root post id.
// The caller holds s.lock.
func (s *MemStore) threadLocked(threadId string) (*store.ThreadResponseWrapped, bool) {
	return s.threads.byId.get(threadId)
}

// SetThread stores the given thread reponse.
func (s *MemStore) SetThread(thread *store.ThreadResponseWrapped) error {
	s.lock.Lock()
	defer s.lock.Unlock()
	if thread == nil {
		return errors.New("memstore: thread should not be nil")
	}

	s.upsertThreadLocked(thread)

	return nil
}

// SetThreadLastUpdateAt stores the lastUpdateAt value of the given root post.
func (s *MemStore) SetThreadLastUpdateAt(threadID string, lastUpdateAt int64) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	t, ok := s.threadLocked(threadID)
	if !ok {
		return ErrThreadNotFound
	}

	t.LastUpdateAt = lastUpdateAt

	return nil
}

// SetThreads stores the given thread response as a thread.
func (s *MemStore) SetThreads(trs []*store.ThreadResponseWrapped) error {
	if len(trs) == 0 {
		return nil
	}
	for _, tr := range trs {
		if err := s.SetThread(tr); err != nil {
			return err
		}
	}
	return nil
}

func (s *MemStore) getThreads(unreadOnly bool) ([]*store.ThreadResponseWrapped, error) {
	var threads []*store.ThreadResponseWrapped
	s.threads.byId.each(func(_ string, thread *store.ThreadResponseWrapped) bool {
		if unreadOnly && thread.UnreadReplies == 0 {
			return true
		}
		threads = append(threads, cloneThreadResponse(thread, &store.ThreadResponseWrapped{}))
		return true
	})
	return threads, nil
}

// ThreadsSorted returns all threads, sorted by LastReplyAt
func (s *MemStore) ThreadsSorted(unreadOnly, asc bool) ([]*store.ThreadResponseWrapped, error) {
	s.lock.RLock()
	threads, err := s.getThreads(unreadOnly)
	s.lock.RUnlock()
	if err != nil {
		return nil, err
	}
	sort.Slice(threads, func(i, j int) bool {
		if asc {
			return threads[i].LastReplyAt < threads[j].LastReplyAt
		}
		return threads[i].LastReplyAt > threads[j].LastReplyAt
	})
	return threads, nil
}

// cloneThreadResponse copies the given source threadResponse into the given destination
// ThreadResponse.
// It also returns the destination ThreadReponse. This lets us:
// 1. directly call this function in the parent's return statement, i.e. return cloneThreadResponse(...)
// 2. use inplace, e.g. append(threads, cloneThreadResponse(thread, &model.ThreadResponse{}))
// 3. pass the threadResponse object in the case where we need to update an existing object
func cloneThreadResponse(src *store.ThreadResponseWrapped, dst *store.ThreadResponseWrapped) *store.ThreadResponseWrapped {
	dst.PostId = src.PostId
	dst.ReplyCount = src.ReplyCount
	dst.LastReplyAt = src.LastReplyAt
	dst.LastViewedAt = src.LastViewedAt
	if src.Participants == nil {
		dst.Participants = nil
	} else {
		// The participants themselves are shared, the slice is not.
		dst.Participants = append(dst.Participants[:0], src.Participants...)
	}
	if src.Post != nil {
		if dst.Post == nil {
			dst.Post = &model.Post{}
		}
		src.Post.ShallowCopy(dst.Post)
	} else {
		dst.Post = nil
	}
	dst.UnreadReplies = src.UnreadReplies
	dst.UnreadMentions = src.UnreadMentions
	dst.IsUrgent = src.IsUrgent
	dst.DeleteAt = src.DeleteAt
	dst.LastUpdateAt = src.LastUpdateAt
	return dst
}

// upsertThreadLocked stores the thread, which is followed unless the server
// says otherwise (the lists of threads only hold followed threads).
// The caller holds s.lock.
func (s *MemStore) upsertThreadLocked(t *store.ThreadResponseWrapped) {
	if evictedId, _, evicted := s.threads.byId.upsert(t.PostId, t); evicted {
		delete(s.threads.unfollowed, evictedId)
	}
	delete(s.threads.unfollowed, t.PostId)
}

// removeThreadLocked drops the thread, if stored. The caller holds s.lock.
func (s *MemStore) removeThreadLocked(threadId string) {
	s.threads.byId.remove(threadId)
	delete(s.threads.unfollowed, threadId)
}

// threadInTeamLocked tells whether the thread belongs to the given team, i.e.
// its channel is known and is in that team or is a DM/GM, which belongs to every team.
// The caller holds s.lock.
func (s *MemStore) threadInTeamLocked(t *store.ThreadResponseWrapped, teamId string) bool {
	if t.Post == nil {
		return false
	}
	ch, ok := s.channelLocked(t.Post.ChannelId)
	return ok && (ch.TeamId == teamId || ch.TeamId == "")
}

func isDirectOrGroup(t model.ChannelType) bool {
	return t == model.ChannelTypeDirect || t == model.ChannelTypeGroup
}

// receivedThreadLocked stores a thread.
func (s *MemStore) receivedThreadLocked(thread *store.ThreadResponseWrapped) {
	if thread == nil {
		return
	}
	s.upsertThreadLocked(thread)
}

// receivedThreadsLocked stores the threads of a list.
func (s *MemStore) receivedThreadsLocked(threads []*store.ThreadResponseWrapped) {
	for _, t := range threads {
		s.receivedThreadLocked(t)
	}
}

// receivedThreadCountsLocked replaces the counters of a team.
func (s *MemStore) receivedThreadCountsLocked(teamId string, counts store.ThreadCounts) {
	s.threads.counts[teamId] = counts
}

// readChangedThreadLocked updates the unread state of a stored thread, which
// becomes followed, and applies the difference to the counters of the team (or
// of every known team for a DM/GM thread). Counters are updated even if the
// thread is not stored.
func (s *MemStore) readChangedThreadLocked(p *store.ThreadReadChanged) {
	if p.UseStoredPrev {
		if t, ok := s.threadLocked(p.Id); ok {
			q := *p
			q.UseStoredPrev = false
			q.PrevUnreadMentions = t.UnreadMentions
			q.PrevUnreadReplies = t.UnreadReplies
			q.IsUrgent = t.IsUrgent
			p = &q
		}
	}
	if t, ok := s.threadLocked(p.Id); ok {
		t.LastViewedAt = p.LastViewedAt
		t.UnreadMentions = p.NewUnreadMentions
		t.UnreadReplies = p.NewUnreadReplies
		delete(s.threads.unfollowed, p.Id)
	}

	if p.TeamId != "" {
		s.applyReadChangedLocked(p.TeamId, p)
	}
	if isDirectOrGroup(p.ChannelType) {
		for teamId := range s.threads.counts {
			if teamId != p.TeamId {
				s.applyReadChangedLocked(teamId, p)
			}
		}
	}
}

// threadUpdatedFromWebSocketLocked handles THREAD_UPDATED_FROM_WS: a stored
// thread is replaced, and the read state is applied with the previous counts
// read from the store.
func (s *MemStore) threadUpdatedFromWebSocketLocked(p *store.ThreadUpdatedFromWebSocket) {
	t := p.Thread
	prevMentions, prevReplies := p.PrevUnreadMentions, p.PrevUnreadReplies
	var channelId string
	if t.Post != nil {
		channelId = t.Post.ChannelId
	}
	old, stored := s.threadLocked(t.PostId)
	if stored {
		prevMentions, prevReplies = old.UnreadMentions, old.UnreadReplies
		s.receivedThreadLocked(&store.ThreadResponseWrapped{ThreadResponse: *t, LastUpdateAt: old.LastUpdateAt})
	}
	if stored || p.HasPrev {
		s.readChangedThreadLocked(&store.ThreadReadChanged{
			Id:                 t.PostId,
			TeamId:             p.TeamId,
			ChannelId:          channelId,
			ChannelType:        p.ChannelType,
			LastViewedAt:       t.LastViewedAt,
			PrevUnreadMentions: prevMentions,
			NewUnreadMentions:  t.UnreadMentions,
			PrevUnreadReplies:  prevReplies,
			NewUnreadReplies:   t.UnreadReplies,
			IsUrgent:           t.IsUrgent,
		})
	}
}

// allChannelThreadsReadLocked marks the stored threads of a channel as read,
// walking the stored threads in place.
func (s *MemStore) allChannelThreadsReadLocked(p *store.AllChannelThreadsRead) {
	var ct model.ChannelType
	if ch, ok := s.channelLocked(p.ChannelId); ok {
		ct = ch.Type
	}
	var ids []string
	s.threads.byId.each(func(id string, t *store.ThreadResponseWrapped) bool {
		if t.Post != nil && t.Post.ChannelId == p.ChannelId {
			ids = append(ids, id)
		}
		return true
	})
	for _, id := range ids {
		s.readChangedThreadLocked(&store.ThreadReadChanged{
			Id:            id,
			TeamId:        p.TeamId,
			ChannelId:     p.ChannelId,
			ChannelType:   ct,
			LastViewedAt:  p.Timestamp,
			UseStoredPrev: true,
		})
	}
}

func (s *MemStore) applyReadChangedLocked(teamId string, p *store.ThreadReadChanged) {
	c, ok := s.threads.counts[teamId]
	if !ok {
		c = store.ThreadCounts{
			TotalUnreadThreads:  p.PrevUnreadReplies,
			TotalUnreadMentions: p.PrevUnreadMentions,
		}
		if p.IsUrgent {
			c.TotalUnreadUrgentMentions = p.PrevUnreadMentions
		}
	}

	diff := p.NewUnreadMentions - p.PrevUnreadMentions
	c.TotalUnreadMentions = max(c.TotalUnreadMentions+diff, 0)
	if p.IsUrgent {
		c.TotalUnreadUrgentMentions = max(c.TotalUnreadUrgentMentions+diff, 0)
	}

	if p.NewUnreadReplies > 0 && p.PrevUnreadReplies == 0 {
		c.TotalUnreadThreads++
	} else if p.PrevUnreadReplies > 0 && p.NewUnreadReplies == 0 {
		c.TotalUnreadThreads = max(c.TotalUnreadThreads-1, 0)
	}
	s.threads.counts[teamId] = c
}

// followChangedThreadLocked records whether the user follows a stored thread
// and adjusts the total of the team, if known.
func (s *MemStore) followChangedThreadLocked(threadId, teamId string, following bool) {
	if _, ok := s.threadLocked(threadId); ok {
		if following {
			delete(s.threads.unfollowed, threadId)
		} else {
			s.threads.unfollowed[threadId] = struct{}{}
		}
	}

	if c, ok := s.threads.counts[teamId]; ok {
		if following {
			c.Total++
		} else {
			c.Total = max(c.Total-1, 0)
		}
		s.threads.counts[teamId] = c
	}
}

// allTeamThreadsReadLocked marks the stored threads of the team as read and
// zeroes the unread counters of the team. A positive lastViewedAt is also stored
// as the last view time of those threads (the webapp does not touch it).
func (s *MemStore) allTeamThreadsReadLocked(teamId string, lastViewedAt int64) {
	s.threads.byId.each(func(_ string, t *store.ThreadResponseWrapped) bool {
		if s.threadInTeamLocked(t, teamId) {
			t.UnreadMentions = 0
			t.UnreadReplies = 0
			if lastViewedAt > 0 {
				t.LastViewedAt = lastViewedAt
			}
		}
		return true
	})

	if c, ok := s.threads.counts[teamId]; ok {
		c.TotalUnreadMentions = 0
		c.TotalUnreadThreads = 0
		c.TotalUnreadUrgentMentions = 0
		s.threads.counts[teamId] = c
	}
}

// decrementThreadCountsLocked applies the removal of one unread thread to the
// counters of the team, if known.
func (s *MemStore) decrementThreadCountsLocked(teamId string, replies, mentions int64) {
	c, ok := s.threads.counts[teamId]
	if !ok {
		return
	}
	c.Total = max(c.Total-1, 0)
	c.TotalUnreadMentions = max(c.TotalUnreadMentions-mentions, 0)
	c.TotalUnreadThreads = max(c.TotalUnreadThreads-replies, 0)
	s.threads.counts[teamId] = c
}

// receivedNewPostThreadsLocked updates the participants and the reply count of
// the thread a new reply belongs to, if that thread is stored.
func (s *MemStore) receivedNewPostThreadsLocked(post *model.Post) {
	if post == nil || post.RootId == "" {
		return
	}
	t, ok := s.threadLocked(post.RootId)
	if !ok {
		return
	}
	found := false
	for _, p := range t.Participants {
		if p != nil && p.Id == post.UserId {
			found = true
			break
		}
	}
	if !found {
		t.Participants = append(t.Participants, &model.User{Id: post.UserId})
	}
	if post.ReplyCount != 0 {
		t.ReplyCount = post.ReplyCount
	}
}

// postRemovedThreadsLocked drops the thread of a deleted or removed root post.
func (s *MemStore) postRemovedThreadsLocked(post *model.Post) {
	if post == nil || post.RootId != "" {
		return
	}
	s.removeThreadLocked(post.Id)
}

// removeThreadsForChannelLocked drops the stored threads of the channel and
// takes them out of the counters of its team (teamId may be empty).
// The caller holds s.lock.
func (s *MemStore) removeThreadsForChannelLocked(channelId, teamId string) {
	s.removeThreadsLocked(func(t *store.ThreadResponseWrapped) bool {
		return t.Post != nil && t.Post.ChannelId == channelId
	}, teamId)
}

// removeThreadsForTeamLocked drops the stored threads of the channels of the
// team, which must still be stored, and the counters of the team.
// The caller holds s.lock.
func (s *MemStore) removeThreadsForTeamLocked(teamId string) {
	s.removeThreadsLocked(func(t *store.ThreadResponseWrapped) bool {
		if t.Post == nil {
			return false
		}
		ch, ok := s.channelLocked(t.Post.ChannelId)
		return ok && ch.TeamId == teamId
	}, "")
	delete(s.threads.counts, teamId)
}

// removeThreadsLocked drops the threads matching the predicate and subtracts
// them from the counters of countsTeamId, if set and known.
func (s *MemStore) removeThreadsLocked(match func(*store.ThreadResponseWrapped) bool, countsTeamId string) {
	var ids []string
	var removed store.ThreadCounts
	s.threads.byId.each(func(id string, t *store.ThreadResponseWrapped) bool {
		if match(t) {
			ids = append(ids, id)
			removed.TotalUnreadMentions += t.UnreadMentions
			if t.UnreadReplies > 0 {
				removed.TotalUnreadThreads++
			}
			if t.IsUrgent {
				removed.TotalUnreadUrgentMentions += t.UnreadMentions
			}
		}
		return true
	})
	if len(ids) == 0 {
		return
	}
	for _, id := range ids {
		s.removeThreadLocked(id)
	}

	if c, ok := s.threads.counts[countsTeamId]; ok && countsTeamId != "" {
		c.Total = max(c.Total-int64(len(ids)), 0)
		c.TotalUnreadMentions = max(c.TotalUnreadMentions-removed.TotalUnreadMentions, 0)
		c.TotalUnreadThreads = max(c.TotalUnreadThreads-removed.TotalUnreadThreads, 0)
		c.TotalUnreadUrgentMentions = max(c.TotalUnreadUrgentMentions-removed.TotalUnreadUrgentMentions, 0)
		s.threads.counts[countsTeamId] = c
	}
}

// ReceivedThread stores a thread.
//
// Handles RECEIVED_THREAD.
func (s *MemStore) ReceivedThread(thread *store.ThreadResponseWrapped) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedThreadLocked(thread)
}

// ReceivedThreads stores the threads of a list of followed threads.
//
// Handles RECEIVED_THREADS and RECEIVED_UNREAD_THREADS.
func (s *MemStore) ReceivedThreads(threads []*store.ThreadResponseWrapped) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedThreadsLocked(threads)
}

// ReceivedThreadCounts replaces the thread counters of a team.
//
// Handles RECEIVED_THREAD_COUNTS.
func (s *MemStore) ReceivedThreadCounts(teamId string, counts store.ThreadCounts) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedThreadCountsLocked(teamId, counts)
}

// ReadChangedThread applies a change of the unread state of a thread.
//
// Handles READ_CHANGED_THREAD.
func (s *MemStore) ReadChangedThread(p *store.ThreadReadChanged) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.readChangedThreadLocked(p)
}

// FollowChangedThread applies a change of the follow state of a thread.
//
// Handles FOLLOW_CHANGED_THREAD.
func (s *MemStore) FollowChangedThread(threadId, teamId string, following bool) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.followChangedThreadLocked(threadId, teamId, following)
}

// AllTeamThreadsRead marks all the threads of a team as read.
//
// Handles ALL_TEAM_THREADS_READ.
func (s *MemStore) AllTeamThreadsRead(teamId string) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.allTeamThreadsReadLocked(teamId, 0)
}

// DecrementThreadCounts removes one unread thread from the counters of a team.
//
// Handles DECREMENT_THREAD_COUNTS.
func (s *MemStore) DecrementThreadCounts(teamId string, replies, mentions int64) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.decrementThreadCountsLocked(teamId, replies, mentions)
}

// MarkAllThreadsInTeamAsRead marks all threads in the given team as read.
// Threads whose channel is not stored are skipped: we do our best to keep the
// local store in sync, instead of making API calls or failing the whole operation.
func (s *MemStore) MarkAllThreadsInTeamAsRead(teamId string) error {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.allTeamThreadsReadLocked(teamId, model.GetMillis())
	return nil
}

// Thread returns the thread for the given the threadId.
func (s *MemStore) Thread(threadId string) (*store.ThreadResponseWrapped, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	if thread, ok := s.threadLocked(threadId); ok {
		return cloneThreadResponse(thread, &store.ThreadResponseWrapped{}), nil
	}
	return nil, ErrThreadNotFound
}

// ThreadsInTeam returns the ids of the stored threads of the team (followed or
// not), in no particular order. It is derived from the stored threads and channels.
func (s *MemStore) ThreadsInTeam(teamId string) []string {
	s.lock.RLock()
	defer s.lock.RUnlock()
	return s.threadIdsLocked(func(t *store.ThreadResponseWrapped) bool {
		return s.threadInTeamLocked(t, teamId)
	})
}

// ThreadsInChannel returns copies of the stored threads of the channel.
func (s *MemStore) ThreadsInChannel(channelId string) []*store.ThreadResponseWrapped {
	s.lock.RLock()
	defer s.lock.RUnlock()
	var threads []*store.ThreadResponseWrapped
	s.threads.byId.each(func(_ string, t *store.ThreadResponseWrapped) bool {
		if t.Post != nil && t.Post.ChannelId == channelId {
			threads = append(threads, cloneThreadResponse(t, &store.ThreadResponseWrapped{}))
		}
		return true
	})
	return threads
}

// ThreadCounts returns the thread counters of the team.
func (s *MemStore) ThreadCounts(teamId string) (store.ThreadCounts, bool) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	c, ok := s.threads.counts[teamId]
	return c, ok
}

// IsFollowingThread tells whether the user follows the stored thread.
func (s *MemStore) IsFollowingThread(threadId string) (following, ok bool) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	if _, ok := s.threadLocked(threadId); !ok {
		return false, false
	}
	_, unfollowed := s.threads.unfollowed[threadId]
	return !unfollowed, true
}

// NewestThreadInTeam returns the followed thread of the team with the latest reply.
func (s *MemStore) NewestThreadInTeam(teamId string) (*store.ThreadResponseWrapped, bool) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	ids := s.threadOrderLocked(teamId, false)
	if len(ids) == 0 {
		return nil, false
	}
	t, _ := s.threadLocked(ids[0])
	return cloneThreadResponse(t, &store.ThreadResponseWrapped{}), true
}

// ThreadOrderInTeam returns the ids of the followed threads of the team, the
// latest reply first. With unreadOnly, only threads with unread replies or
// mentions are returned. Threads without replies are left out.
func (s *MemStore) ThreadOrderInTeam(teamId string, unreadOnly bool) []string {
	s.lock.RLock()
	defer s.lock.RUnlock()
	return s.threadOrderLocked(teamId, unreadOnly)
}

// ThreadOrderInCurrentTeam is ThreadOrderInTeam for the selected team.
func (s *MemStore) ThreadOrderInCurrentTeam(unreadOnly bool) []string {
	s.lock.RLock()
	defer s.lock.RUnlock()
	return s.threadOrderLocked(s.currentTeamIdLocked(), unreadOnly)
}

func (s *MemStore) threadIdsLocked(match func(*store.ThreadResponseWrapped) bool) []string {
	var ids []string
	s.threads.byId.each(func(id string, t *store.ThreadResponseWrapped) bool {
		if match(t) {
			ids = append(ids, id)
		}
		return true
	})
	return ids
}

func (s *MemStore) threadOrderLocked(teamId string, unreadOnly bool) []string {
	ids := s.threadIdsLocked(func(t *store.ThreadResponseWrapped) bool {
		if _, unfollowed := s.threads.unfollowed[t.PostId]; unfollowed || t.LastReplyAt == 0 {
			return false
		}
		if unreadOnly && t.UnreadReplies == 0 && t.UnreadMentions == 0 {
			return false
		}
		return s.threadInTeamLocked(t, teamId)
	})
	sort.Slice(ids, func(i, j int) bool {
		a, _ := s.threadLocked(ids[i])
		b, _ := s.threadLocked(ids[j])
		return a.LastReplyAt > b.LastReplyAt
	})
	return ids
}

// threadsReducers returns the reducers of the slice by action type.
func threadsReducers() map[store.ActionType]reducerFn {
	return map[store.ActionType]reducerFn{
		store.ThreadsReceivedThread: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(*store.ThreadReceived); ok {
				s.receivedThreadLocked(p.Thread)
			}
		},
		store.ThreadsReceivedThreads:       receivedThreadsReducer,
		store.ThreadsReceivedUnreadThreads: receivedThreadsReducer,
		store.ThreadsReceivedThreadCounts: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(*store.ThreadCountsReceived); ok {
				s.receivedThreadCountsLocked(p.TeamId, p.Counts)
			}
		},
		store.ThreadsReadChangedThread: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(*store.ThreadReadChanged); ok {
				s.readChangedThreadLocked(p)
			}
		},
		store.ThreadsUpdatedFromWebSocket: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(*store.ThreadUpdatedFromWebSocket); ok {
				s.threadUpdatedFromWebSocketLocked(p)
			}
		},
		store.ThreadsAllChannelThreadsRead: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(*store.AllChannelThreadsRead); ok {
				s.allChannelThreadsReadLocked(p)
			}
		},
		store.ThreadsFollowChangedThread: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(*store.ThreadFollowChanged); ok {
				s.followChangedThreadLocked(p.Id, p.TeamId, p.Following)
			}
		},
		store.ThreadsAllTeamThreadsRead: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(*store.AllTeamThreadsRead); ok {
				s.allTeamThreadsReadLocked(p.TeamId, 0)
			}
		},
		store.ThreadsDecrementThreadCounts: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(*store.ThreadCountsDecremented); ok {
				s.decrementThreadCountsLocked(p.TeamId, p.Replies, p.Mentions)
			}
		},
		store.PostsReceivedNewPost: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(*model.Post); ok {
				s.receivedNewPostThreadsLocked(p)
			}
		},
		store.PostsPostDeleted: postRemovedThreadsReducer,
		store.PostsPostRemoved: postRemovedThreadsReducer,
		store.ChannelsLeaveChannel: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(store.ChannelRemovalPayload); ok {
				s.removeThreadsForChannelLocked(p.Id, p.TeamId)
			}
		},
		// The channel is still stored (the channels reducer only marks it as
		// deleted), so its team can be read.
		store.ChannelsReceivedChannelDeleted: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(store.ChannelDeletedPayload); ok {
				if ch, ok := s.channelLocked(p.Id); ok && p.DeleteAt != 0 {
					s.removeThreadsForChannelLocked(p.Id, ch.TeamId)
				}
			}
		},
		store.UsersLogoutSuccess: func(s *MemStore, _ store.Action) {
			s.threads.reset()
		},
	}
}

func receivedThreadsReducer(s *MemStore, a store.Action) {
	if p, ok := a.Data.(*store.ThreadsReceived); ok {
		s.receivedThreadsLocked(p.Threads)
	}
}

func postRemovedThreadsReducer(s *MemStore, a store.Action) {
	if p, ok := a.Data.(*model.Post); ok {
		s.postRemovedThreadsLocked(p)
	}
}
