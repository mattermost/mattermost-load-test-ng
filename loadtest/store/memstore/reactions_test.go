// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

import (
	"testing"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/stretchr/testify/require"
)

func TestReducer_RECEIVED_REACTION(t *testing.T) {
	s := newPostsTestStore(t, 10, false)
	r := &model.Reaction{PostId: "p", UserId: "u", EmojiName: "smile", CreateAt: 1}
	s.ReceivedReaction(r)
	// Idempotent: the same key updates in place.
	s.ReceivedReaction(&model.Reaction{PostId: "p", UserId: "u", EmojiName: "smile", CreateAt: 2})
	s.ReceivedReaction(&model.Reaction{PostId: "p", UserId: "u", EmojiName: "wave"})
	s.ReceivedReaction(nil)

	got, ok := s.ReactionsForPost("p")
	require.True(t, ok)
	require.Len(t, got, 2)
	require.EqualValues(t, 2, got[0].CreateAt)
	// The caller's reaction is copied.
	require.EqualValues(t, 1, r.CreateAt)
}

func TestReducer_REACTION_DELETED(t *testing.T) {
	s := newPostsTestStore(t, 10, false)
	s.ReceivedReaction(&model.Reaction{PostId: "p", UserId: "u", EmojiName: "smile"})
	s.ReceivedReaction(&model.Reaction{PostId: "p", UserId: "u", EmojiName: "wave"})

	s.ReactionDeleted(&model.Reaction{PostId: "p", UserId: "u", EmojiName: "smile"})
	s.ReactionDeleted(&model.Reaction{PostId: "p", UserId: "u", EmojiName: "smile"})
	s.ReactionDeleted(&model.Reaction{PostId: "other", UserId: "u", EmojiName: "smile"})
	s.ReactionDeleted(nil)

	got, ok := s.ReactionsForPost("p")
	require.True(t, ok)
	require.Len(t, got, 1)
	require.Equal(t, "wave", got[0].EmojiName)

	s.ReactionDeleted(&model.Reaction{PostId: "p", UserId: "u", EmojiName: "wave"})
	_, ok = s.ReactionsForPost("p")
	require.False(t, ok)
}

func TestReactionsRingKeepsIndexInSync(t *testing.T) {
	cfg := &Config{}
	cfg.SetDefaults()
	cfg.MaxStoredReactions = 3
	s, err := New(cfg)
	require.NoError(t, err)

	for i := 0; i < 10; i++ {
		s.ReceivedReaction(&model.Reaction{PostId: "p", UserId: string(rune('a' + i)), EmojiName: "e"})
	}
	got, _ := s.ReactionsForPost("p")
	require.Len(t, got, 3)
	s.lock.RLock()
	defer s.lock.RUnlock()
	require.Equal(t, 3, s.reactions.byKey.len())
	require.Len(t, s.reactions.byPost["p"], 3)
}

func TestReactionsWrapperEquivalence(t *testing.T) {
	reactions := []*model.Reaction{
		{PostId: "p", UserId: "a", EmojiName: "x"},
		{PostId: "p", UserId: "b", EmojiName: "x"},
		{PostId: "q", UserId: "a", EmojiName: "y"},
		{PostId: "p", UserId: "a", EmojiName: "x"},
	}
	old := newPostsTestStore(t, 10, false)
	typed := newPostsTestStore(t, 10, false)
	dispatched := newPostsTestStore(t, 10, false)
	for _, r := range reactions {
		require.NoError(t, old.SetReaction(r))
		typed.ReceivedReaction(r)
		dispatched.Dispatch(store.Action{Type: store.PostsReceivedReaction, Data: r})
	}
	deleted := &model.Reaction{PostId: "p", UserId: "b", EmojiName: "x"}
	ok, err := old.DeleteReaction(deleted)
	require.NoError(t, err)
	require.True(t, ok)
	typed.ReactionDeleted(deleted)
	dispatched.Dispatch(store.Action{Type: store.PostsReactionDeleted, Data: deleted})

	for _, id := range []string{"p", "q"} {
		want, err := old.Reactions(id)
		require.NoError(t, err)
		for _, other := range []*MemStore{typed, dispatched} {
			got, err := other.Reactions(id)
			require.NoError(t, err)
			require.Equal(t, want, got)
		}
	}
}
