// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

import (
	"fmt"
	"testing"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/stretchr/testify/require"
)

func TestReducer_RECEIVED_SEARCH_POSTS(t *testing.T) {
	s := newStore(t)

	s.Dispatch(store.Action{Type: store.SearchReceivedSearchPosts, Data: &store.SearchPostsReceived{Order: []string{"a", "b"}}})
	require.Equal(t, []string{"a", "b"}, s.Search().Results)

	// Getting more appends without duplicates.
	s.ReceivedSearchPosts([]string{"b", "c"}, true)
	require.Equal(t, []string{"a", "b", "c"}, s.Search().Results)

	// Otherwise the results are replaced.
	s.ReceivedSearchPosts([]string{"z"}, false)
	require.Equal(t, []string{"z"}, s.Search().Results)

	// Capped.
	var many []string
	for i := 0; i < 3*maxSearchResults; i++ {
		many = append(many, fmt.Sprintf("p%d", i))
	}
	s.ReceivedSearchPosts(many, false)
	require.Len(t, s.Search().Results, maxSearchResults)
	s.ReceivedSearchPosts(many, true)
	require.Len(t, s.Search().Results, maxSearchResults)
}

func TestReducer_REMOVE_SEARCH_POSTS(t *testing.T) {
	s := newStore(t)
	s.ReceivedSearchPosts([]string{"a"}, false)
	s.Dispatch(store.Action{Type: store.SearchRemoveSearchPosts})
	require.Empty(t, s.Search().Results)
}

func TestReducer_RECEIVED_SEARCH_PINNED_POSTS(t *testing.T) {
	s := newStore(t)

	order := []string{"a", "b", "c"}
	s.Dispatch(store.Action{Type: store.SearchReceivedSearchPinnedPosts, Data: &store.SearchPinnedPostsReceived{ChannelId: "ch", Order: order}})
	require.Equal(t, map[string][]string{"ch": {"c", "b", "a"}}, s.Search().Pinned)
	require.Equal(t, []string{"a", "b", "c"}, order, "the payload is not modified")

	// Replaced, and the result is a copy.
	s.ReceivedSearchPinnedPosts("ch", []string{"x"})
	got := s.Search()
	require.Equal(t, []string{"x"}, got.Pinned["ch"])
	got.Pinned["ch"][0] = "changed"
	require.Equal(t, []string{"x"}, s.Search().Pinned["ch"])

	for i := 0; i < 3*maxPinnedChannels; i++ {
		s.ReceivedSearchPinnedPosts(fmt.Sprintf("ch%d", i), []string{"p"})
	}
	require.LessOrEqual(t, len(s.Search().Pinned), maxPinnedChannels)
}

func TestReducer_POST_REMOVED_Search(t *testing.T) {
	s := newStore(t)
	s.ReceivedSearchPosts([]string{"a", "b"}, false)
	s.ReceivedSearchPinnedPosts("ch", []string{"b", "a"})

	// Soft deletion only touches the pinned posts.
	s.Dispatch(store.Action{Type: store.PostsPostDeleted, Data: &model.Post{Id: "a", ChannelId: "ch"}})
	require.Equal(t, []string{"a", "b"}, s.Search().Results)
	require.Equal(t, []string{"b"}, s.Search().Pinned["ch"])

	s.Dispatch(store.Action{Type: store.PostsPostRemoved, Data: &model.Post{Id: "a", ChannelId: "ch"}})
	require.Equal(t, []string{"b"}, s.Search().Results)

	s.Dispatch(store.Action{Type: store.PostsPostRemoved, Data: &model.Post{Id: "unknown", ChannelId: "none"}})
	require.Equal(t, []string{"b"}, s.Search().Results)
}

func TestReducer_RECEIVED_POST_Pinned(t *testing.T) {
	s := newStore(t)
	s.ReceivedSearchPinnedPosts("ch", []string{"a"})

	s.Dispatch(store.Action{Type: store.PostsReceivedPost, Data: &model.Post{Id: "b", ChannelId: "ch", IsPinned: true}})
	s.Dispatch(store.Action{Type: store.PostsReceivedPost, Data: &model.Post{Id: "b", ChannelId: "ch", IsPinned: true}})
	require.Equal(t, []string{"b", "a"}, s.Search().Pinned["ch"])

	s.Dispatch(store.Action{Type: store.PostsReceivedPost, Data: &model.Post{Id: "a", ChannelId: "ch"}})
	require.Equal(t, []string{"b"}, s.Search().Pinned["ch"])

	// No partial list is made up for a channel without one.
	s.Dispatch(store.Action{Type: store.PostsReceivedPost, Data: &model.Post{Id: "x", ChannelId: "other", IsPinned: true}})
	require.NotContains(t, s.Search().Pinned, "other")
}

func TestReducer_TYPING(t *testing.T) {
	s := newStore(t)

	s.Dispatch(store.Action{Type: store.WebSocketTyping, Data: &store.TypingReceived{Id: "ch", UserId: "u1", Now: 1000}})
	s.UserTyping("ch", "u2", 1500)
	require.Equal(t, []string{"u1", "u2"}, s.TypingUsers("ch", 2000, 5000))

	// Lazy expiry: the timeout is applied when reading.
	require.Equal(t, []string{"u2"}, s.TypingUsers("ch", 6200, 5000))
	require.Empty(t, s.TypingUsers("ch", 100000, 5000))
	require.Empty(t, s.TypingUsers("other", 2000, 5000))

	// Events without ids are ignored.
	s.UserTyping("", "u", 1)
	s.UserTyping("ch", "", 1)
	require.Len(t, s.searchTyping.typing, 1)

	// Entries that are too old are dropped when their bucket is written.
	s.UserTyping("ch", "u3", 1000+typingStaleMillis+1)
	require.Len(t, s.searchTyping.typing["ch"], 2)
}

func TestReducer_STOPPED_TYPING(t *testing.T) {
	s := newStore(t)
	s.UserTyping("ch", "u1", 1000)
	s.UserTyping("ch", "u2", 1000)

	// Typing after the event time wins.
	s.Dispatch(store.Action{Type: store.WebSocketStoppedTyping, Data: &store.TypingReceived{Id: "ch", UserId: "u1", Now: 500}})
	require.Equal(t, []string{"u1", "u2"}, s.TypingUsers("ch", 1000, 5000))

	s.Dispatch(store.Action{Type: store.WebSocketStoppedTyping, Data: &store.TypingReceived{Id: "ch", UserId: "u1", Now: 1000}})
	require.Equal(t, []string{"u2"}, s.TypingUsers("ch", 1000, 5000))

	// Empty buckets are dropped.
	s.UserStoppedTyping("ch", "u2", 2000)
	require.Empty(t, s.searchTyping.typing)
	s.UserStoppedTyping("ch", "u2", 2000)
}

func TestTypingIsBounded(t *testing.T) {
	s := newStore(t)
	for i := 0; i < 3*maxTypingBuckets; i++ {
		s.UserTyping(fmt.Sprintf("ch%d", i), "u", int64(i))
	}
	require.Len(t, s.searchTyping.typing, maxTypingBuckets)
	// The most recent buckets are the ones kept.
	require.NotEmpty(t, s.TypingUsers(fmt.Sprintf("ch%d", 3*maxTypingBuckets-1), int64(3*maxTypingBuckets), 1000))

	for i := 0; i < 3*maxTypingUsers; i++ {
		s.UserTyping("busy", fmt.Sprintf("u%d", i), int64(i))
	}
	require.Len(t, s.searchTyping.typing["busy"], maxTypingUsers)
}

func TestReducer_LOGOUT_SUCCESS_SearchTyping(t *testing.T) {
	s := newStore(t)
	s.ReceivedSearchPosts([]string{"a"}, false)
	s.ReceivedSearchPinnedPosts("ch", []string{"a"})
	s.UserTyping("ch", "u", 1)
	s.Dispatch(store.Action{Type: store.UsersLogoutSuccess})
	require.Empty(t, s.Search().Results)
	require.Empty(t, s.Search().Pinned)
	require.Empty(t, s.searchTyping.typing)
}
