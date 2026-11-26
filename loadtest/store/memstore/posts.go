// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

// Mirrors W/reducers/entities/posts.ts and W/selectors/entities/posts.ts.

import (
	"errors"
	"sort"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"

	"github.com/mattermost/mattermost/server/public/model"
)

// postsState holds the posts slice.
type postsState struct {
	// byId holds the stored posts, bounded by MaxStoredPosts.
	byId *ringMap[string, model.Post]
}

func newPostsState(config *Config) (postsState, error) {
	byId, err := newRingMap[string, model.Post](config.MaxStoredPosts)
	if err != nil {
		return postsState{}, err
	}
	// Posts hold a mutex, so they are copied with ShallowCopy.
	byId.copyFn = func(dst, src *model.Post) { src.ShallowCopy(dst) }
	return postsState{byId: byId}, nil
}

// reset empties the slice (LOGOUT_SUCCESS). The container is kept.
func (p *postsState) reset() {
	p.byId.reset()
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

	// If the post is already stored, its slot is reused so that no other
	// element is evicted and no slot is left dead.
	s.posts.byId.upsert(post.Id, post)

	return nil
}

// DeletePost deletes the specified post.
func (s *MemStore) DeletePost(postId string) error {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.posts.byId.remove(postId)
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

// postsReducers returns the reducers of the slice by action type.
func postsReducers() map[store.ActionType]reducerFn {
	return map[store.ActionType]reducerFn{}
}
