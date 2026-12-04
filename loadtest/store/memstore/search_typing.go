// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

// Mirrors W/reducers/entities/search.ts and typing.ts.
//
// Deviations from the webapp: only the ids of the posts of a search are kept
// (capped), not the matches, files or flagged posts, and typing is bounded and
// expires lazily, without timers: stale entries are dropped when the bucket
// they are in is written, and selectors take the current time.

import (
	"slices"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"

	"github.com/mattermost/mattermost/server/public/model"
)

const (
	// maxSearchResults caps the ids kept of the results of a search.
	maxSearchResults = 100
	// maxPinnedChannels caps the channels whose pinned post ids are kept.
	maxPinnedChannels = 20
	// maxTypingBuckets caps the channels (or threads) with typing users.
	maxTypingBuckets = 50
	// maxTypingUsers caps the typing users of a bucket.
	maxTypingUsers = 50
	// typingStaleMillis is the age after which a typing entry is dropped when its bucket is written.
	typingStaleMillis = 30000
)

// searchTypingState holds the search and typing slices.
type searchTypingState struct {
	results []string
	// pinned maps channel id -> ids of its pinned posts.
	pinned map[string][]string
	typing store.TypingState
}

// reset empties the slices (LOGOUT_SUCCESS).
func (s *searchTypingState) reset() {
	s.results = nil
	s.pinned = map[string][]string{}
	s.typing = store.TypingState{}
}

// receivedSearchPostsLocked stores the ids of the posts found, replacing the
// previous ones unless more are being fetched.
func (s *MemStore) receivedSearchPostsLocked(order []string, isGettingMore bool) {
	st := &s.searchTyping
	if !isGettingMore {
		st.results = st.results[:0]
	}
	for _, id := range order {
		if len(st.results) >= maxSearchResults {
			break
		}
		if !slices.Contains(st.results, id) {
			st.results = append(st.results, id)
		}
	}
}

func (s *MemStore) removeSearchPostsLocked() {
	s.searchTyping.results = s.searchTyping.results[:0]
}

// receivedSearchPinnedPostsLocked stores the pinned post ids of a channel,
// reversed as the webapp does.
func (s *MemStore) receivedSearchPinnedPostsLocked(channelId string, order []string) {
	st := &s.searchTyping
	if _, ok := st.pinned[channelId]; !ok && len(st.pinned) >= maxPinnedChannels {
		for id := range st.pinned {
			delete(st.pinned, id)
			break
		}
	}
	ids := slices.Clone(order)
	slices.Reverse(ids)
	if len(ids) > maxSearchResults {
		ids = ids[:maxSearchResults]
	}
	st.pinned[channelId] = ids
}

// searchPostRemovedLocked drops a post from the results (if hard is set) and from the pinned posts.
func (s *MemStore) searchPostRemovedLocked(post *model.Post, hard bool) {
	if post == nil {
		return
	}
	st := &s.searchTyping
	if hard {
		if i := slices.Index(st.results, post.Id); i >= 0 {
			st.results = slices.Delete(st.results, i, i+1)
		}
	}
	s.removePinnedPostLocked(post.ChannelId, post.Id)
}

func (s *MemStore) removePinnedPostLocked(channelId, postId string) {
	ids := s.searchTyping.pinned[channelId]
	if i := slices.Index(ids, postId); i >= 0 {
		s.searchTyping.pinned[channelId] = slices.Delete(ids, i, i+1)
	}
}

// searchReceivedPostLocked keeps the pinned posts of its channel in sync with an updated post.
func (s *MemStore) searchReceivedPostLocked(post *model.Post) {
	if post == nil {
		return
	}
	if !post.IsPinned {
		s.removePinnedPostLocked(post.ChannelId, post.Id)
		return
	}
	// Like the webapp, add to the pinned posts of the channel, however if
	// nothing is stored for it we do not make up a partial list.
	ids, ok := s.searchTyping.pinned[post.ChannelId]
	if ok && !slices.Contains(ids, post.Id) && len(ids) < maxSearchResults {
		s.searchTyping.pinned[post.ChannelId] = slices.Insert(ids, 0, post.Id)
	}
}

// typingLocked records that the user is typing in the bucket.
func (s *MemStore) typingLocked(id, userId string, now int64) {
	if id == "" || userId == "" {
		return
	}
	typing := s.searchTyping.typing
	bucket, ok := typing[id]
	if !ok {
		if len(typing) >= maxTypingBuckets {
			s.evictTypingBucketLocked()
		}
		bucket = map[string]int64{}
		typing[id] = bucket
	}
	for u, t := range bucket {
		if now-t > typingStaleMillis {
			delete(bucket, u)
		}
	}
	if _, ok := bucket[userId]; !ok && len(bucket) >= maxTypingUsers {
		var oldest string
		var oldestAt int64
		for u, t := range bucket {
			if oldest == "" || t < oldestAt {
				oldest, oldestAt = u, t
			}
		}
		delete(bucket, oldest)
	}
	bucket[userId] = now
}

// evictTypingBucketLocked drops the bucket whose latest typing is the oldest.
func (s *MemStore) evictTypingBucketLocked() {
	var oldest string
	var oldestAt int64
	for id, bucket := range s.searchTyping.typing {
		var latest int64
		for _, t := range bucket {
			latest = max(latest, t)
		}
		if oldest == "" || latest < oldestAt {
			oldest, oldestAt = id, latest
		}
	}
	delete(s.searchTyping.typing, oldest)
}

// stoppedTypingLocked drops the user from the bucket, unless they typed after now.
func (s *MemStore) stoppedTypingLocked(id, userId string, now int64) {
	bucket, ok := s.searchTyping.typing[id]
	if !ok {
		return
	}
	if t, ok := bucket[userId]; !ok || t > now {
		return
	}
	delete(bucket, userId)
	if len(bucket) == 0 {
		delete(s.searchTyping.typing, id)
	}
}

// ReceivedSearchPosts stores the ids of the posts found by a search.
//
// Handles RECEIVED_SEARCH_POSTS.
func (s *MemStore) ReceivedSearchPosts(order []string, isGettingMore bool) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedSearchPostsLocked(order, isGettingMore)
}

// RemoveSearchPosts clears the results of the search.
//
// Handles REMOVE_SEARCH_POSTS.
func (s *MemStore) RemoveSearchPosts() {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.removeSearchPostsLocked()
}

// ReceivedSearchPinnedPosts stores the ids of the pinned posts of a channel.
//
// Handles RECEIVED_SEARCH_PINNED_POSTS.
func (s *MemStore) ReceivedSearchPinnedPosts(channelId string, order []string) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedSearchPinnedPostsLocked(channelId, order)
}

// UserTyping records that the user is typing in the channel (or thread, by root id).
//
// Handles TYPING.
func (s *MemStore) UserTyping(id, userId string, now int64) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.typingLocked(id, userId, now)
}

// UserStoppedTyping records that the user stopped typing in the channel (or thread, by root id).
//
// Handles STOPPED_TYPING.
func (s *MemStore) UserStoppedTyping(id, userId string, now int64) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.stoppedTypingLocked(id, userId, now)
}

// Search returns a copy of the stored search state.
func (s *MemStore) Search() store.SearchState {
	s.lock.RLock()
	defer s.lock.RUnlock()

	st := store.SearchState{
		Results: slices.Clone(s.searchTyping.results),
		Pinned:  make(map[string][]string, len(s.searchTyping.pinned)),
	}
	for id, ids := range s.searchTyping.pinned {
		st.Pinned[id] = slices.Clone(ids)
	}
	return st
}

// TypingUsers returns the ids of the users who typed in the channel (or
// thread, by root id) less than timeoutMillis before now (milliseconds), sorted.
func (s *MemStore) TypingUsers(id string, now, timeoutMillis int64) []string {
	s.lock.RLock()
	defer s.lock.RUnlock()

	var users []string
	for u, t := range s.searchTyping.typing[id] {
		if now-t < timeoutMillis {
			users = append(users, u)
		}
	}
	slices.Sort(users)
	return users
}

// searchTypingReducers returns the reducers of the slice by action type.
func searchTypingReducers() map[store.ActionType]reducerFn {
	return map[store.ActionType]reducerFn{
		store.SearchReceivedSearchPosts: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(*store.SearchPostsReceived); ok {
				s.receivedSearchPostsLocked(p.Order, p.IsGettingMore)
			}
		},
		store.SearchRemoveSearchPosts: func(s *MemStore, _ store.Action) {
			s.removeSearchPostsLocked()
		},
		store.SearchReceivedSearchPinnedPosts: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(*store.SearchPinnedPostsReceived); ok {
				s.receivedSearchPinnedPostsLocked(p.ChannelId, p.Order)
			}
		},
		store.PostsPostRemoved: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(*model.Post); ok {
				s.searchPostRemovedLocked(p, true)
			}
		},
		store.PostsPostDeleted: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(*model.Post); ok {
				s.searchPostRemovedLocked(p, false)
			}
		},
		store.PostsReceivedPost: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(*model.Post); ok {
				s.searchReceivedPostLocked(p)
			}
		},
		store.WebSocketTyping: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(*store.TypingReceived); ok {
				s.typingLocked(p.Id, p.UserId, p.Now)
			}
		},
		store.WebSocketStoppedTyping: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(*store.TypingReceived); ok {
				s.stoppedTypingLocked(p.Id, p.UserId, p.Now)
			}
		},
		store.UsersLogoutSuccess: func(s *MemStore, _ store.Action) {
			s.searchTyping.reset()
		},
	}
}
