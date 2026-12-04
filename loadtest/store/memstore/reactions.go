// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

// Mirrors W/reducers/entities/posts.ts (reactions) and W/selectors/entities/posts.ts.

import (
	"errors"
	"slices"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"

	"github.com/mattermost/mattermost/server/public/model"
)

// reactionKey identifies a reaction: a user reacting to a post with an emoji.
type reactionKey struct {
	postId, userId, emojiName string
}

// reactionsState holds the reactions slice.
type reactionsState struct {
	// byKey holds the stored reactions, bounded by MaxStoredReactions.
	byKey *ringMap[reactionKey, model.Reaction]
	// byPost lists, in insertion order, the keys of the reactions of each post.
	byPost map[string][]reactionKey
}

func newReactionsState(config *Config) (reactionsState, error) {
	byKey, err := newRingMap[reactionKey, model.Reaction](config.MaxStoredReactions)
	if err != nil {
		return reactionsState{}, err
	}
	return reactionsState{byKey: byKey}, nil
}

// reset empties the slice (LOGOUT_SUCCESS). The container is kept.
func (r *reactionsState) reset() {
	r.byKey.reset()
	r.byPost = map[string][]reactionKey{}
}

// removeFromPost drops the key from the list of its post.
func (r *reactionsState) removeFromPost(k reactionKey) {
	keys := r.byPost[k.postId]
	i := slices.Index(keys, k)
	if i < 0 {
		return
	}
	if len(keys) == 1 {
		delete(r.byPost, k.postId)
		return
	}
	r.byPost[k.postId] = slices.Delete(keys, i, i+1)
}

// removePost drops all the reactions of the post.
func (r *reactionsState) removePost(postId string) {
	for _, k := range r.byPost[postId] {
		r.byKey.remove(k)
	}
	delete(r.byPost, postId)
}

// upsert stores the reaction. If the same reaction (post, user and emoji) is
// already stored, it is updated in place instead of adding a duplicate.
func (r *reactionsState) upsert(reaction *model.Reaction) {
	k := reactionKey{reaction.PostId, reaction.UserId, reaction.EmojiName}
	_, isStored := r.byKey.get(k)
	if evictedKey, _, didEvict := r.byKey.upsert(k, reaction); didEvict {
		r.removeFromPost(evictedKey)
	}
	if !isStored {
		r.byPost[k.postId] = append(r.byPost[k.postId], k)
	}
}

// SetReaction stores the given reaction.
func (s *MemStore) SetReaction(reaction *model.Reaction) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	s.receivedReactionLocked(reaction)

	return nil
}

// receivedReactionLocked handles RECEIVED_REACTION.
func (s *MemStore) receivedReactionLocked(reaction *model.Reaction) {
	if reaction == nil {
		return
	}
	s.reactions.upsert(reaction)
}

// reactionDeletedLocked handles REACTION_DELETED. It is idempotent.
func (s *MemStore) reactionDeletedLocked(reaction *model.Reaction) {
	if reaction == nil {
		return
	}
	k := reactionKey{reaction.PostId, reaction.UserId, reaction.EmojiName}
	s.reactions.byKey.remove(k)
	s.reactions.removeFromPost(k)
}

// postReceivedReactionsLocked replaces the reactions of a received post with
// the ones in its metadata, like storeReactionsForPost in the posts reducer.
func (s *MemStore) postReceivedReactionsLocked(post *model.Post) {
	if post == nil || post.Metadata == nil || post.DeleteAt > 0 {
		return
	}
	s.reactions.removePost(post.Id)
	for _, reaction := range post.Metadata.Reactions {
		if reaction != nil {
			s.reactions.upsert(reaction)
		}
	}
}

// ReceivedReaction stores the reaction.
// Handles RECEIVED_REACTION.
func (s *MemStore) ReceivedReaction(reaction *model.Reaction) {
	s.dispatchPostAction(store.PostsReceivedReaction, reaction)
}

// ReactionDeleted removes the reaction. Removing a missing one is a no-op.
// Handles REACTION_DELETED.
func (s *MemStore) ReactionDeleted(reaction *model.Reaction) {
	s.dispatchPostAction(store.PostsReactionDeleted, reaction)
}

// ReactionsForPost returns the reactions of the post. It returns false if the
// post has none.
func (s *MemStore) ReactionsForPost(postId string) ([]model.Reaction, bool) {
	reactions, _ := s.Reactions(postId)
	return reactions, len(reactions) > 0
}

// Reactions returns the reactions for the specified post.
func (s *MemStore) Reactions(postId string) ([]model.Reaction, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	keys := s.reactions.byPost[postId]
	reactions := make([]model.Reaction, 0, len(keys))
	for _, k := range keys {
		if r, ok := s.reactions.byKey.get(k); ok {
			reactions = append(reactions, *r)
		}
	}

	return reactions, nil
}

// DeleteReaction deletes the given reaction.
// It returns whether or not the reaction was deleted.
func (s *MemStore) DeleteReaction(reaction *model.Reaction) (bool, error) {
	s.lock.Lock()
	defer s.lock.Unlock()

	if reaction == nil {
		return false, errors.New("memstore: reaction should not be nil")
	}
	k := reactionKey{reaction.PostId, reaction.UserId, reaction.EmojiName}
	if r, ok := s.reactions.byKey.get(k); ok && *r == *reaction {
		s.reactions.byKey.remove(k)
		s.reactions.removeFromPost(k)
		return true, nil
	}
	return false, nil
}

// reactionsReducers returns the reducers of the slice by action type.
func reactionsReducers() map[store.ActionType]reducerFn {
	post := func(f func(s *MemStore, p *model.Post)) reducerFn {
		return func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(*model.Post); ok {
				f(s, p)
			}
		}
	}
	reaction := func(f func(s *MemStore, r *model.Reaction)) reducerFn {
		return func(s *MemStore, a store.Action) {
			if r, ok := a.Data.(*model.Reaction); ok {
				f(s, r)
			}
		}
	}
	removePost := post(func(s *MemStore, p *model.Post) { s.reactions.removePost(p.Id) })
	return map[store.ActionType]reducerFn{
		store.PostsReceivedReaction: reaction((*MemStore).receivedReactionLocked),
		store.PostsReactionDeleted:  reaction((*MemStore).reactionDeletedLocked),
		store.PostsReceivedPost:     post((*MemStore).postReceivedReactionsLocked),
		store.PostsReceivedNewPost:  post((*MemStore).postReceivedReactionsLocked),
		store.PostsReceivedPosts: func(s *MemStore, a store.Action) {
			if l, ok := a.Data.(*model.PostList); ok && l != nil {
				for _, p := range l.Posts {
					s.postReceivedReactionsLocked(p)
				}
			}
		},
		store.PostsPostDeleted: removePost,
		store.PostsPostRemoved: removePost,
		store.UsersLogoutSuccess: func(s *MemStore, _ store.Action) {
			s.reactions.reset()
		},
	}
}
