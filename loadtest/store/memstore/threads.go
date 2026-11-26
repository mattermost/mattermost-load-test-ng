// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

// Mirrors W/reducers/entities/threads.ts and W/selectors/entities/threads.ts.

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
}

func newThreadsState(config *Config) (threadsState, error) {
	byId, err := newRingMap[string, store.ThreadResponseWrapped](config.MaxStoredThreads)
	if err != nil {
		return threadsState{}, err
	}
	byId.copyFn = func(dst, src *store.ThreadResponseWrapped) { cloneThreadResponse(src, dst) }
	return threadsState{byId: byId}, nil
}

// reset empties the slice (LOGOUT_SUCCESS). The container is kept.
func (t *threadsState) reset() {
	t.byId.reset()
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

	s.threads.byId.upsert(thread.PostId, thread)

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
	dst.Participants = src.Participants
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
	dst.LastUpdateAt = src.LastUpdateAt
	return dst
}

// MarkAllThreadsInTeamAsRead marks all threads in the given team as read
func (s *MemStore) MarkAllThreadsInTeamAsRead(teamId string) error {
	s.lock.RLock()
	threads, err := s.getThreads(false)
	s.lock.RUnlock()
	if err != nil {
		return err
	}
	now := model.GetMillis()
	for _, thread := range threads {
		ch, _ := s.Channel(thread.Post.ChannelId)
		if ch == nil || ch.TeamId != teamId {
			// We do our best to keep the local store threads in sync
			// If we don't have data in local store, we skip it
			// instead of making API calls or failing the whole
			// operation
			continue
		}
		thread.UnreadMentions = 0
		thread.UnreadReplies = 0
		thread.LastViewedAt = now
	}
	return s.SetThreads(threads)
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

// threadsReducers returns the reducers of the slice by action type.
func threadsReducers() map[store.ActionType]reducerFn {
	return map[store.ActionType]reducerFn{}
}
