// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

// Mirrors W/reducers/entities/posts.ts and W/selectors/entities/posts.ts.

import (
	"errors"
	"slices"
	"sort"
	"strings"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"

	"github.com/mattermost/mattermost/server/public/model"
)

// postsState holds the posts slice.
type postsState struct {
	// byId holds the stored posts, bounded by MaxStoredPosts.
	byId *ringMap[string, model.Post]
	// trackOrder is Config.TrackPostOrder.
	trackOrder bool
	// inChannel (postsInChannel) lists the ids of the stored posts of each
	// channel, newest first. It is only kept when trackOrder is set. Evicting
	// a post drops its id, so the total number of ids is at most MaxStoredPosts.
	inChannel map[string][]string
	// inThread (postsInThread) lists the ids of the stored replies of each
	// thread, oldest first. Same rules as inChannel.
	inThread map[string][]string
}

func newPostsState(config *Config) (postsState, error) {
	byId, err := newRingMap[string, model.Post](config.MaxStoredPosts)
	if err != nil {
		return postsState{}, err
	}
	// Posts hold a mutex, so they are copied with ShallowCopy.
	byId.copyFn = func(dst, src *model.Post) { src.ShallowCopy(dst) }
	return postsState{
		byId:       byId,
		trackOrder: config.TrackPostOrder,
		inChannel:  map[string][]string{},
		inThread:   map[string][]string{},
	}, nil
}

// reset empties the slice (LOGOUT_SUCCESS). The container is kept.
func (p *postsState) reset() {
	p.byId.reset()
	p.inChannel = map[string][]string{}
	p.inThread = map[string][]string{}
}

// postLocked returns the stored post for the given id.
// The caller holds s.lock.
func (s *MemStore) postLocked(postId string) (*model.Post, bool) {
	return s.posts.byId.get(postId)
}

// Post returns the post for the given postId.
func (s *MemStore) Post(postId string) (*model.Post, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	if post, ok := s.postLocked(postId); ok {
		p := post.Clone()
		return p, nil
	}
	return nil, ErrPostNotFound
}

// UserForPost returns the userId for the user who created the specified post.
func (s *MemStore) UserForPost(postId string) (string, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	if postId == "" {
		return "", errors.New("memstore: postId should not be empty")
	}
	if post, ok := s.postLocked(postId); ok {
		return post.UserId, nil
	}
	return "", ErrPostNotFound
}

// ChannelPosts returns all posts for the specified channel.
func (s *MemStore) ChannelPosts(channelId string) ([]*model.Post, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	return s.channelPosts(channelId)
}

func (s *MemStore) channelPosts(channelId string) ([]*model.Post, error) {
	var channelPosts []*model.Post
	s.posts.byId.each(func(_ string, post *model.Post) bool {
		if post.ChannelId == channelId {
			channelPosts = append(channelPosts, post.Clone())
		}
		return true
	})

	return channelPosts, nil
}

// ChannelPostsSorted returns all posts for specified channel, sorted by CreateAt.
func (s *MemStore) ChannelPostsSorted(channelId string, asc bool) ([]*model.Post, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	posts, err := s.channelPosts(channelId)
	if err != nil {
		return nil, err
	}
	sort.Slice(posts, func(i, j int) bool {
		if asc {
			return posts[i].CreateAt < posts[j].CreateAt
		}
		return posts[i].CreateAt > posts[j].CreateAt
	})
	return posts, nil
}

// PostsIdsSince returns a list of post ids for posts created after a specified timestamp in milliseconds.
func (s *MemStore) PostsIdsSince(ts int64) ([]string, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	var postsIds []string
	s.posts.byId.each(func(_ string, post *model.Post) bool {
		if post.CreateAt > ts {
			postsIds = append(postsIds, post.Id)
		}
		return true
	})
	return postsIds, nil
}

// UsersIdsForPostsIds returns a list of user ids that created the specified
// posts.
func (s *MemStore) UsersIdsForPostsIds(postIds []string) ([]string, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	users := map[string]bool{}
	for _, postId := range postIds {
		if post, ok := s.postLocked(postId); ok {
			users[post.UserId] = true
		}
	}
	var i int
	userIds := make([]string, len(users))
	for id := range users {
		userIds[i] = id
		i++
	}
	return userIds, nil
}

// SetPost stores the given post.
func (s *MemStore) SetPost(post *model.Post) error {
	s.lock.Lock()
	defer s.lock.Unlock()
	if post == nil {
		return errors.New("memstore: post should not be nil")
	}

	if post.Id == "" {
		return errors.New("memstore: post id should not be empty")
	}

	// Avoid storing deleted posts.
	if post.DeleteAt > 0 {
		return nil
	}

	s.storePostLocked(post)

	return nil
}

// DeletePost deletes the specified post. It is the legacy equivalent of
// POST_REMOVED: the post, its replies and the data coupled to them are dropped.
func (s *MemStore) DeletePost(postId string) error {
	s.lock.Lock()
	defer s.lock.Unlock()
	// The channel and root ids let the other slices clean up their data.
	removed := &model.Post{Id: postId}
	if stored, ok := s.postLocked(postId); ok {
		removed.ChannelId = stored.ChannelId
		removed.RootId = stored.RootId
	}
	s.dispatchLocked(store.Action{Type: store.PostsPostRemoved, Data: removed})
	return nil
}

// SetPosts stores the given posts.
func (s *MemStore) SetPosts(posts []*model.Post) error {
	if len(posts) == 0 {
		return errors.New("memstore: posts should not be nil or empty")
	}
	for _, post := range posts {
		if err := s.SetPost(post); err != nil {
			return err
		}
	}
	return nil
}

// PostsWithAckRequests returns IDs of the posts that asked for acknowledgment.
func (s *MemStore) PostsWithAckRequests() ([]string, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	var ids []string
	s.posts.byId.each(func(_ string, p *model.Post) bool {
		if p.Metadata != nil && p.Metadata.Priority != nil && p.Metadata.Priority.RequestedAck != nil && *p.Metadata.Priority.RequestedAck {
			ids = append(ids, p.Id)
		}
		return true
	})

	return ids, nil
}

// storePostLocked copies the post into the ring, reusing its slot if it is
// already stored, and drops the data coupled to the post it evicts, if any.
// The caller holds s.lock.
func (s *MemStore) storePostLocked(post *model.Post) {
	if _, evicted, didEvict := s.posts.byId.upsert(post.Id, post); didEvict {
		s.postGoneLocked(evicted)
	}
}

// postGoneLocked drops the data coupled to a post that is no longer stored:
// its id in the ordered lists, its reactions and its files.
// The caller holds s.lock.
func (s *MemStore) postGoneLocked(post *model.Post) {
	removeId(s.posts.inChannel, post.ChannelId, post.Id)
	if post.RootId != "" {
		removeId(s.posts.inThread, post.RootId, post.Id)
	}
	s.reactions.removePost(post.Id)
	s.filesEmojis.removePost(post.Id)
}

// removePostLocked removes the post and the data coupled to it. It returns
// whether the post was stored. Replies are not removed, see removeRepliesLocked.
// The caller holds s.lock.
func (s *MemStore) removePostLocked(postId string) bool {
	post, ok := s.postLocked(postId)
	if !ok {
		return false
	}
	// postGoneLocked reads the post, so it runs before the slot is cleared.
	s.postGoneLocked(post)
	s.posts.byId.remove(postId)
	return true
}

// removeRepliesLocked removes the stored replies of the given root post.
// The caller holds s.lock.
func (s *MemStore) removeRepliesLocked(rootId string) {
	var ids []string
	s.posts.byId.each(func(id string, p *model.Post) bool {
		if p.RootId == rootId {
			ids = append(ids, id)
		}
		return true
	})
	for _, id := range ids {
		s.removePostLocked(id)
	}
	delete(s.posts.inThread, rootId)
}

// removePostsForChannelLocked removes every stored post of the given channel.
// It is used by LEAVE_CHANNEL. The caller holds s.lock.
func (s *MemStore) removePostsForChannelLocked(channelId string) {
	var ids []string
	s.posts.byId.each(func(id string, p *model.Post) bool {
		if p.ChannelId == channelId {
			ids = append(ids, id)
		}
		return true
	})
	for _, id := range ids {
		s.removePostLocked(id)
	}
	delete(s.posts.inChannel, channelId)
}

// removeId removes id from the list stored under key, deleting empty lists.
func removeId(m map[string][]string, key, id string) {
	ids := m[key]
	i := slices.Index(ids, id)
	if i < 0 {
		return
	}
	if len(ids) == 1 {
		delete(m, key)
		return
	}
	m[key] = slices.Delete(ids, i, i+1)
}

// shouldUpdatePost reports whether the received post must replace the stored one.
// It mirrors shouldUpdatePost in W/utils/post_utils.ts. One difference:
// property_values_unavailable is a plain bool here, so a missing flag cannot be
// told from false and only a change to true is taken into account.
func shouldUpdatePost(received, stored *model.Post) bool {
	if stored == nil {
		return true
	}
	if stored.UpdateAt > received.UpdateAt {
		return false
	}
	if stored.UpdateAt == 0 || stored.UpdateAt != received.UpdateAt {
		return true
	}
	// Same update_at: only a change in the transient fields matters.
	if !equalBoolPtr(stored.IsFollowing, received.IsFollowing) ||
		stored.ReplyCount != received.ReplyCount ||
		len(stored.Participants) != len(received.Participants) {
		return true
	}
	if stored.Metadata == nil && received.Metadata != nil {
		return true
	}
	if stored.Metadata != nil && received.Metadata != nil {
		if stored.Metadata.RedactedFileCount != received.Metadata.RedactedFileCount {
			return true
		}
		if received.Metadata.PropertyValuesUnavailable && !stored.Metadata.PropertyValuesUnavailable {
			return true
		}
	}
	return false
}

func equalBoolPtr(a, b *bool) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// handlePostReceivedLocked implements handlePostReceived of the posts reducer:
// it stores the post if it is newer than the stored one and updates the root post.
// isNew tells RECEIVED_NEW_POST from RECEIVED_POST: only new posts (and the
// posts replacing a pending one) are added to postsInChannel.
// The caller holds s.lock.
func (s *MemStore) handlePostReceivedLocked(post *model.Post, isNew bool) {
	if post == nil || post.Id == "" {
		return
	}
	stored, _ := s.postLocked(post.Id)
	if !shouldUpdatePost(post, stored) {
		return
	}

	p := post
	if stored != nil {
		// The received post must not be modified, so a copy is made.
		var c model.Post
		post.ShallowCopy(&c)
		p = &c
		// Posts that don't have CRT fields keep the stored ones.
		if p.UpdateAt > 0 {
			if p.IsFollowing == nil {
				p.IsFollowing = stored.IsFollowing
			}
			if p.Participants == nil {
				p.Participants = stored.Participants
			}
			if p.LastReplyAt == 0 {
				p.LastReplyAt = stored.LastReplyAt
			}
		}
	}

	if p.DeleteAt > 0 {
		// A deleted post is only kept, as deleted, if it was already stored.
		if stored != nil {
			p.FileIds = nil
			p.HasReactions = false
			s.storePostLocked(p)
		}
		return
	}

	// Whether a pending post is replaced must be known before storing the post,
	// since storing it may evict the pending one from the ring.
	var replacedPending bool
	if p.PendingPostId != "" && p.PendingPostId != p.Id {
		replacedPending = slices.Contains(s.posts.inChannel[p.ChannelId], p.PendingPostId)
	}

	s.storePostLocked(p)

	// Delete any pending post that existed for this post.
	if p.PendingPostId != "" && p.PendingPostId != p.Id {
		s.removePostLocked(p.PendingPostId)
	}

	if root, ok := s.postLocked(p.RootId); ok && p.RootId != "" {
		if !slices.ContainsFunc(root.Participants, func(u *model.User) bool { return u.Id == p.UserId }) {
			participants := make([]*model.User, 0, len(root.Participants)+1)
			participants = append(participants, root.Participants...)
			root.Participants = append(participants, &model.User{Id: p.UserId})
		}
		if p.ReplyCount != 0 {
			root.ReplyCount = p.ReplyCount
		}
	}

	if s.posts.trackOrder {
		if p.RootId != "" {
			s.addToThreadOrderLocked(p)
		}
		if isNew || replacedPending {
			s.addToChannelOrderLocked(p)
		}
	}
}

// addToChannelOrderLocked inserts the id of the stored post in the list of its
// channel, which is sorted from newest to oldest. The caller holds s.lock.
func (s *MemStore) addToChannelOrderLocked(p *model.Post) {
	ids := s.posts.inChannel[p.ChannelId]
	if slices.Contains(ids, p.Id) {
		return
	}
	i := slices.IndexFunc(ids, func(id string) bool {
		o, ok := s.postLocked(id)
		return !ok || o.CreateAt <= p.CreateAt
	})
	if i < 0 {
		i = len(ids)
	}
	s.posts.inChannel[p.ChannelId] = slices.Insert(ids, i, p.Id)
}

// addToThreadOrderLocked inserts the id of the stored reply in the list of its
// thread, which is sorted from oldest to newest. The caller holds s.lock.
func (s *MemStore) addToThreadOrderLocked(p *model.Post) {
	ids := s.posts.inThread[p.RootId]
	if slices.Contains(ids, p.Id) {
		return
	}
	i := slices.IndexFunc(ids, func(id string) bool {
		o, ok := s.postLocked(id)
		return !ok || o.CreateAt > p.CreateAt
	})
	if i < 0 {
		i = len(ids)
	}
	s.posts.inThread[p.RootId] = slices.Insert(ids, i, p.Id)
}

// receivedPostLocked handles RECEIVED_POST.
func (s *MemStore) receivedPostLocked(post *model.Post) {
	s.handlePostReceivedLocked(post, false)
}

// receivedNewPostLocked handles RECEIVED_NEW_POST. The last_post_at fields of
// the channel are bumped by the channels reducer.
func (s *MemStore) receivedNewPostLocked(post *model.Post) {
	if post == nil {
		return
	}
	s.handlePostReceivedLocked(post, true)
}

// receivedPostsLocked handles RECEIVED_POSTS. Posts are applied from oldest to
// newest, so that the newest ones are the last ones evicted.
func (s *MemStore) receivedPostsLocked(list *model.PostList) {
	if list == nil || len(list.Posts) == 0 {
		return
	}
	posts := make([]*model.Post, 0, len(list.Posts))
	for _, p := range list.Posts {
		if p != nil {
			posts = append(posts, p)
		}
	}
	slices.SortFunc(posts, func(a, b *model.Post) int {
		return compareCreateAt(a.CreateAt, b.CreateAt, a.Id, b.Id)
	})
	for _, p := range posts {
		s.handlePostReceivedLocked(p, false)
	}
}

// compareCreateAt orders by creation time, then id.
func compareCreateAt(a, b int64, idA, idB string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return strings.Compare(idA, idB)
}

// storedIdsSorted returns the ids of both lists that are stored posts, without
// duplicates, sorted by CreateAt (newest first if desc).
func (s *MemStore) storedIdsSorted(ids, extra []string, desc bool) []string {
	seen := make(map[string]struct{}, len(ids)+len(extra))
	merged := make([]string, 0, len(ids)+len(extra))
	for _, list := range [][]string{ids, extra} {
		for _, id := range list {
			if _, dup := seen[id]; dup {
				continue
			}
			seen[id] = struct{}{}
			if _, ok := s.postLocked(id); ok {
				merged = append(merged, id)
			}
		}
	}
	slices.SortFunc(merged, func(a, b string) int {
		pa, _ := s.postLocked(a)
		pb, _ := s.postLocked(b)
		c := compareCreateAt(pa.CreateAt, pb.CreateAt, a, b)
		if desc {
			return -c
		}
		return c
	})
	return merged
}

// receivedPostsInChannelLocked handles RECEIVED_POSTS_IN_CHANNEL: the given
// ids are merged into the list of the channel. The posts themselves are stored
// by RECEIVED_POSTS, so ids of unknown posts are ignored.
func (s *MemStore) receivedPostsInChannelLocked(channelId string, order []string) {
	if !s.posts.trackOrder || channelId == "" {
		return
	}
	var channelIds []string
	for _, id := range order {
		p, ok := s.postLocked(id)
		if !ok || p.ChannelId != channelId {
			continue
		}
		channelIds = append(channelIds, id)
		// Replies also feed the thread lists, as in the postsInThread reducer.
		if p.RootId != "" {
			s.addToThreadOrderLocked(p)
		}
	}
	if len(channelIds) == 0 {
		return
	}
	s.posts.inChannel[channelId] = s.storedIdsSorted(s.posts.inChannel[channelId], channelIds, true)
}

// receivedPostsInThreadLocked handles RECEIVED_POSTS_IN_THREAD: the given ids
// of the replies of the thread are merged into its list.
func (s *MemStore) receivedPostsInThreadLocked(rootId string, order []string) {
	if !s.posts.trackOrder || rootId == "" {
		return
	}
	var replies []string
	for _, id := range order {
		if p, ok := s.postLocked(id); ok && p.RootId == rootId {
			replies = append(replies, id)
		}
	}
	if len(replies) == 0 {
		return
	}
	s.posts.inThread[rootId] = s.storedIdsSorted(s.posts.inThread[rootId], replies, false)
}

// postDeletedLocked handles POST_DELETED: the post is kept as a deleted one,
// without message, files and reactions, and its replies are removed.
func (s *MemStore) postDeletedLocked(post *model.Post) {
	if post == nil {
		return
	}
	stored, ok := s.postLocked(post.Id)
	if !ok {
		return
	}
	removeId(s.posts.inChannel, stored.ChannelId, stored.Id)
	if stored.RootId != "" {
		removeId(s.posts.inThread, stored.RootId, stored.Id)
	}
	s.removeRepliesLocked(post.Id)

	// The post has no "deleted" state in Go: DeleteAt marks it.
	stored.Message = ""
	stored.FileIds = nil
	stored.HasReactions = false
	if post.DeleteAt > 0 {
		stored.DeleteAt = post.DeleteAt
	} else if stored.DeleteAt == 0 {
		stored.DeleteAt = model.GetMillis()
	}
	if stored.Metadata != nil {
		// The metadata is shared with the post that was copied into the
		// store, so it must be copied before it is modified.
		m := *stored.Metadata
		m.Embeds = nil
		stored.Metadata = &m
	}
}

// postRemovedLocked handles POST_REMOVED: the post and its replies are removed.
func (s *MemStore) postRemovedLocked(post *model.Post) {
	if post == nil || !s.removePostLocked(post.Id) {
		return
	}
	s.removeRepliesLocked(post.Id)
}

// postPinnedChangedLocked handles POST_PINNED_CHANGED.
func (s *MemStore) postPinnedChangedLocked(postId string, isPinned bool, updateAt int64) {
	post, ok := s.postLocked(postId)
	if !ok {
		return
	}
	post.IsPinned = isPinned
	if updateAt > 0 {
		post.UpdateAt = updateAt
	}
}

// ReceivedPost stores the post if it is newer than the stored one.
// Handles RECEIVED_POST.
func (s *MemStore) ReceivedPost(post *model.Post) {
	s.dispatchPostAction(store.PostsReceivedPost, post)
}

// ReceivedNewPost stores a post created in real time.
// Handles RECEIVED_NEW_POST.
func (s *MemStore) ReceivedNewPost(post *model.Post) {
	s.dispatchPostAction(store.PostsReceivedNewPost, post)
}

// ReceivedPosts stores the posts of the list.
// Handles RECEIVED_POSTS.
func (s *MemStore) ReceivedPosts(list *model.PostList) {
	s.dispatchPostAction(store.PostsReceivedPosts, list)
}

// ReceivedPostsInChannel records the ids of posts of the channel, newest first.
// Handles RECEIVED_POSTS_IN_CHANNEL.
func (s *MemStore) ReceivedPostsInChannel(channelId string, order []string) {
	s.dispatchPostAction(store.PostsReceivedPostsInChannel, &store.PostsInChannelPayload{ChannelId: channelId, Order: order})
}

// ReceivedPostsInThread records the ids of the replies of the thread.
// Handles RECEIVED_POSTS_IN_THREAD.
func (s *MemStore) ReceivedPostsInThread(rootId string, order []string) {
	s.dispatchPostAction(store.PostsReceivedPostsInThread, &store.PostsInThreadPayload{RootId: rootId, Order: order})
}

// PostDeleted soft deletes the post.
// Handles POST_DELETED.
func (s *MemStore) PostDeleted(post *model.Post) {
	s.dispatchPostAction(store.PostsPostDeleted, post)
}

// PostRemoved removes the post.
// Handles POST_REMOVED.
func (s *MemStore) PostRemoved(post *model.Post) {
	s.dispatchPostAction(store.PostsPostRemoved, post)
}

// PostPinnedChanged updates the pinned state of the post.
// Handles POST_PINNED_CHANGED.
func (s *MemStore) PostPinnedChanged(postId string, isPinned bool, updateAt int64) {
	s.dispatchPostAction(store.PostsPostPinnedChanged, &store.PostPinnedChangedPayload{PostId: postId, IsPinned: isPinned, UpdateAt: updateAt})
}

// dispatchPostAction runs the reducers of the action holding the lock. Typed
// methods go through the table so that every slice listening to the action
// (e.g. the reactions of RECEIVED_POST) is updated, as with Dispatch.
func (s *MemStore) dispatchPostAction(t store.ActionType, data any) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.dispatchLocked(store.Action{Type: t, Data: data})
}

// PostIdsInChannel returns the ids of the stored posts of the channel, newest
// first. It returns false if the order is not tracked (Config.TrackPostOrder)
// or nothing is known for the channel.
func (s *MemStore) PostIdsInChannel(channelId string) ([]string, bool) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	ids, ok := s.posts.inChannel[channelId]
	if !ok {
		return nil, false
	}
	return slices.Clone(ids), true
}

// MostRecentPostIdInChannel returns the id of the newest stored post of the channel.
func (s *MemStore) MostRecentPostIdInChannel(channelId string) (string, bool) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	if s.posts.trackOrder {
		if ids := s.posts.inChannel[channelId]; len(ids) > 0 {
			return ids[0], true
		}
		return "", false
	}
	var newest *model.Post
	s.posts.byId.each(func(_ string, p *model.Post) bool {
		if p.ChannelId == channelId && (newest == nil || p.CreateAt > newest.CreateAt) {
			newest = p
		}
		return true
	})
	if newest == nil {
		return "", false
	}
	return newest.Id, true
}

// PostsForThread returns the stored root post and replies of the thread, newest
// first. It returns false if none of them is stored.
func (s *MemStore) PostsForThread(rootId string) ([]*model.Post, bool) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	var posts []*model.Post
	s.posts.byId.each(func(id string, p *model.Post) bool {
		if id == rootId || p.RootId == rootId {
			posts = append(posts, p.Clone())
		}
		return true
	})
	if len(posts) == 0 {
		return nil, false
	}
	slices.SortFunc(posts, func(a, b *model.Post) int {
		return -compareCreateAt(a.CreateAt, b.CreateAt, a.Id, b.Id)
	})
	return posts, true
}

// postsReducers returns the reducers of the slice by action type.
func postsReducers() map[store.ActionType]reducerFn {
	post := func(f func(s *MemStore, p *model.Post)) reducerFn {
		return func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(*model.Post); ok {
				f(s, p)
			}
		}
	}
	return map[store.ActionType]reducerFn{
		store.PostsReceivedPost:    post((*MemStore).receivedPostLocked),
		store.PostsReceivedNewPost: post((*MemStore).receivedNewPostLocked),
		store.PostsPostDeleted:     post((*MemStore).postDeletedLocked),
		store.PostsPostRemoved:     post((*MemStore).postRemovedLocked),
		store.PostsReceivedPosts: func(s *MemStore, a store.Action) {
			if l, ok := a.Data.(*model.PostList); ok {
				s.receivedPostsLocked(l)
			}
		},
		store.PostsReceivedPostsInChannel: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(*store.PostsInChannelPayload); ok {
				s.receivedPostsInChannelLocked(p.ChannelId, p.Order)
			}
		},
		store.PostsReceivedPostsInThread: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(*store.PostsInThreadPayload); ok {
				s.receivedPostsInThreadLocked(p.RootId, p.Order)
			}
		},
		store.PostsPostPinnedChanged: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(*store.PostPinnedChangedPayload); ok {
				s.postPinnedChangedLocked(p.PostId, p.IsPinned, p.UpdateAt)
			}
		},
		store.UsersLogoutSuccess: func(s *MemStore, _ store.Action) {
			s.posts.reset()
		},
	}
}
