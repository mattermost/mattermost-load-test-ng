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

// SetReaction stores the given reaction.
func (s *MemStore) SetReaction(reaction *model.Reaction) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	// If the same reaction (post, user and emoji) is already stored, it is
	// updated in place instead of adding a duplicate.
	k := reactionKey{reaction.PostId, reaction.UserId, reaction.EmojiName}
	_, isStored := s.reactions.byKey.get(k)
	if evictedKey, _, didEvict := s.reactions.byKey.upsert(k, reaction); didEvict {
		s.reactions.removeFromPost(evictedKey)
	}
	if !isStored {
		s.reactions.byPost[k.postId] = append(s.reactions.byPost[k.postId], k)
	}

	return nil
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
	return map[store.ActionType]reducerFn{}
}
