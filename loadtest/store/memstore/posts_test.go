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

func newPostsTestStore(t *testing.T, maxPosts int, track bool) *MemStore {
	t.Helper()
	cfg := &Config{}
	cfg.SetDefaults()
	cfg.MaxStoredPosts = maxPosts
	cfg.TrackPostOrder = track
	s, err := New(cfg)
	require.NoError(t, err)
	return s
}

func mustPost(t *testing.T, s *MemStore, id string) *model.Post {
	t.Helper()
	p, err := s.Post(id)
	require.NoError(t, err)
	return p
}

func requirePostMissing(t *testing.T, s *MemStore, id string) {
	t.Helper()
	_, err := s.Post(id)
	require.ErrorIs(t, err, ErrPostNotFound)
}

func TestReducer_RECEIVED_POST(t *testing.T) {
	t.Run("update_at guard", func(t *testing.T) {
		s := newPostsTestStore(t, 10, false)
		s.ReceivedPost(&model.Post{Id: "p", UpdateAt: 10, Message: "v10"})
		s.ReceivedPost(&model.Post{Id: "p", UpdateAt: 5, Message: "v5"})
		require.Equal(t, "v10", mustPost(t, s, "p").Message)
		s.ReceivedPost(&model.Post{Id: "p", UpdateAt: 20, Message: "v20"})
		require.Equal(t, "v20", mustPost(t, s, "p").Message)
	})

	t.Run("same update_at is ignored unless CRT fields differ", func(t *testing.T) {
		s := newPostsTestStore(t, 10, false)
		s.ReceivedPost(&model.Post{Id: "p", UpdateAt: 10, Message: "a", ReplyCount: 1})
		s.ReceivedPost(&model.Post{Id: "p", UpdateAt: 10, Message: "b", ReplyCount: 1})
		require.Equal(t, "a", mustPost(t, s, "p").Message)
		s.ReceivedPost(&model.Post{Id: "p", UpdateAt: 10, Message: "c", ReplyCount: 2})
		require.Equal(t, "c", mustPost(t, s, "p").Message)
	})

	t.Run("CRT fields are kept when missing", func(t *testing.T) {
		s := newPostsTestStore(t, 10, false)
		following := true
		s.ReceivedPost(&model.Post{Id: "p", UpdateAt: 10, IsFollowing: &following, LastReplyAt: 7, Participants: []*model.User{{Id: "u"}}})
		s.ReceivedPost(&model.Post{Id: "p", UpdateAt: 11})
		got := mustPost(t, s, "p")
		require.NotNil(t, got.IsFollowing)
		require.True(t, *got.IsFollowing)
		require.EqualValues(t, 7, got.LastReplyAt)
		require.Len(t, got.Participants, 1)
	})

	t.Run("the received post is not modified", func(t *testing.T) {
		s := newPostsTestStore(t, 10, false)
		s.ReceivedPost(&model.Post{Id: "p", UpdateAt: 10, LastReplyAt: 7})
		in := &model.Post{Id: "p", UpdateAt: 11}
		s.ReceivedPost(in)
		require.Zero(t, in.LastReplyAt)
	})

	t.Run("deleted posts are kept only if stored", func(t *testing.T) {
		s := newPostsTestStore(t, 10, false)
		s.ReceivedPost(&model.Post{Id: "new", DeleteAt: 5})
		requirePostMissing(t, s, "new")

		s.ReceivedPost(&model.Post{Id: "p", UpdateAt: 1, Message: "m", FileIds: []string{"f"}, HasReactions: true})
		s.ReceivedPost(&model.Post{Id: "p", UpdateAt: 2, DeleteAt: 5, Message: "m", FileIds: []string{"f"}, HasReactions: true})
		got := mustPost(t, s, "p")
		require.EqualValues(t, 5, got.DeleteAt)
		require.Empty(t, got.FileIds)
		require.False(t, got.HasReactions)
	})

	t.Run("pending post is removed and root post updated", func(t *testing.T) {
		s := newPostsTestStore(t, 10, false)
		s.ReceivedPost(&model.Post{Id: "root", UserId: "a"})
		s.ReceivedPost(&model.Post{Id: "pending", RootId: "root", UserId: "b"})
		s.ReceivedPost(&model.Post{Id: "reply", RootId: "root", UserId: "b", PendingPostId: "pending", ReplyCount: 3})
		requirePostMissing(t, s, "pending")
		root := mustPost(t, s, "root")
		require.EqualValues(t, 3, root.ReplyCount)
		require.Len(t, root.Participants, 1)
		require.Equal(t, "b", root.Participants[0].Id)

		// A second reply of the same user does not duplicate the participant.
		s.ReceivedPost(&model.Post{Id: "reply2", RootId: "root", UserId: "b"})
		require.Len(t, mustPost(t, s, "root").Participants, 1)
		s.ReceivedPost(&model.Post{Id: "reply3", RootId: "root", UserId: "c"})
		require.Len(t, mustPost(t, s, "root").Participants, 2)
	})

	t.Run("reactions of the metadata replace the stored ones", func(t *testing.T) {
		s := newPostsTestStore(t, 10, false)
		s.ReceivedReaction(&model.Reaction{PostId: "p", UserId: "a", EmojiName: "x"})
		s.ReceivedPost(&model.Post{Id: "p", UpdateAt: 1, Metadata: &model.PostMetadata{
			Reactions: []*model.Reaction{{PostId: "p", UserId: "b", EmojiName: "y"}},
		}})
		rs, _ := s.Reactions("p")
		require.Len(t, rs, 1)
		require.Equal(t, "b", rs[0].UserId)
	})
}

func TestReducer_RECEIVED_NEW_POST(t *testing.T) {
	s := newPostsTestStore(t, 10, true)
	require.NoError(t, s.SetChannel(&model.Channel{Id: "ch"}))

	s.ReceivedNewPost(&model.Post{Id: "root", ChannelId: "ch", CreateAt: 10})
	s.ReceivedNewPost(&model.Post{Id: "reply", ChannelId: "ch", RootId: "root", CreateAt: 20})
	ch, err := s.Channel("ch")
	require.NoError(t, err)
	require.EqualValues(t, 20, ch.LastPostAt)
	require.EqualValues(t, 10, ch.LastRootPostAt)

	ids, ok := s.PostIdsInChannel("ch")
	require.True(t, ok)
	require.Equal(t, []string{"reply", "root"}, ids)

	// An older post is inserted in its place, and the guard avoids duplicates.
	s.ReceivedNewPost(&model.Post{Id: "old", ChannelId: "ch", CreateAt: 5})
	s.ReceivedNewPost(&model.Post{Id: "old", ChannelId: "ch", CreateAt: 5})
	ids, _ = s.PostIdsInChannel("ch")
	require.Equal(t, []string{"reply", "root", "old"}, ids)

	id, ok := s.MostRecentPostIdInChannel("ch")
	require.True(t, ok)
	require.Equal(t, "reply", id)

	// A new post replacing a pending one takes its place in the list.
	s.ReceivedNewPost(&model.Post{Id: "pending", ChannelId: "ch", CreateAt: 30})
	s.ReceivedPost(&model.Post{Id: "real", ChannelId: "ch", CreateAt: 31, PendingPostId: "pending"})
	ids, _ = s.PostIdsInChannel("ch")
	require.Equal(t, []string{"real", "reply", "root", "old"}, ids)
}

func TestReducer_RECEIVED_POSTS(t *testing.T) {
	s := newPostsTestStore(t, 3, true)
	list := &model.PostList{Posts: map[string]*model.Post{}}
	for i := 1; i <= 5; i++ {
		id := fmt.Sprintf("p%d", i)
		list.Order = append([]string{id}, list.Order...)
		list.Posts[id] = &model.Post{Id: id, ChannelId: "ch", CreateAt: int64(i)}
	}
	s.ReceivedPosts(list)
	s.ReceivedPostsInChannel("ch", list.Order)

	// The newest posts are the ones kept.
	requirePostMissing(t, s, "p1")
	requirePostMissing(t, s, "p2")
	ids, ok := s.PostIdsInChannel("ch")
	require.True(t, ok)
	require.Equal(t, []string{"p5", "p4", "p3"}, ids)

	s.ReceivedPosts(nil)
	s.ReceivedPosts(&model.PostList{})
}

func TestReducer_RECEIVED_POSTS_IN_CHANNEL(t *testing.T) {
	t.Run("merges pages in order", func(t *testing.T) {
		s := newPostsTestStore(t, 10, true)
		list := &model.PostList{Posts: map[string]*model.Post{
			"a": {Id: "a", ChannelId: "ch", CreateAt: 1},
			"b": {Id: "b", ChannelId: "ch", CreateAt: 2},
			"c": {Id: "c", ChannelId: "ch", CreateAt: 3},
			"d": {Id: "d", ChannelId: "ch", CreateAt: 4, RootId: "a"},
		}}
		s.ReceivedPosts(list)
		s.ReceivedPostsInChannel("ch", []string{"c", "b"})
		s.ReceivedPostsInChannel("ch", []string{"d", "a", "unknown"})
		ids, _ := s.PostIdsInChannel("ch")
		require.Equal(t, []string{"d", "c", "b", "a"}, ids)
		// The reply fed the thread list.
		s.lock.RLock()
		require.Equal(t, []string{"d"}, s.posts.inThread["a"])
		s.lock.RUnlock()
	})

	t.Run("ignores the order when it is not tracked", func(t *testing.T) {
		s := newPostsTestStore(t, 10, false)
		s.ReceivedNewPost(&model.Post{Id: "a", ChannelId: "ch", CreateAt: 1})
		s.ReceivedPostsInChannel("ch", []string{"a"})
		_, ok := s.PostIdsInChannel("ch")
		require.False(t, ok)
		// Without tracking, the most recent post is found by scanning.
		id, ok := s.MostRecentPostIdInChannel("ch")
		require.True(t, ok)
		require.Equal(t, "a", id)
	})
}

func TestReducer_RECEIVED_POSTS_IN_THREAD(t *testing.T) {
	s := newPostsTestStore(t, 10, true)
	s.ReceivedPosts(&model.PostList{Posts: map[string]*model.Post{
		"root":  {Id: "root", ChannelId: "ch", CreateAt: 1},
		"r1":    {Id: "r1", ChannelId: "ch", RootId: "root", CreateAt: 2},
		"r2":    {Id: "r2", ChannelId: "ch", RootId: "root", CreateAt: 3},
		"other": {Id: "other", ChannelId: "ch", RootId: "else", CreateAt: 4},
	}})
	s.ReceivedPostsInThread("root", []string{"r2", "r1", "other", "missing"})
	s.lock.RLock()
	require.Equal(t, []string{"r1", "r2"}, s.posts.inThread["root"])
	s.lock.RUnlock()

	posts, ok := s.PostsForThread("root")
	require.True(t, ok)
	require.Len(t, posts, 3)
	require.Equal(t, "r2", posts[0].Id)
	require.Equal(t, "root", posts[2].Id)

	_, ok = s.PostsForThread("nothing")
	require.False(t, ok)
}

func TestReducer_POST_DELETED(t *testing.T) {
	s := newPostsTestStore(t, 10, true)
	s.ReceivedNewPost(&model.Post{Id: "root", ChannelId: "ch", CreateAt: 1, Message: "m", FileIds: []string{"f"}, HasReactions: true})
	s.ReceivedNewPost(&model.Post{Id: "reply", ChannelId: "ch", RootId: "root", CreateAt: 2})
	s.ReceivedReaction(&model.Reaction{PostId: "root", UserId: "u", EmojiName: "e"})
	s.ReceivedReaction(&model.Reaction{PostId: "reply", UserId: "u", EmojiName: "e"})
	s.ReceivedFilesForPost("root", []*model.FileInfo{{Id: "f", PostId: "root"}})

	s.PostDeleted(&model.Post{Id: "unknown"})
	s.PostDeleted(&model.Post{Id: "root", DeleteAt: 99})

	got := mustPost(t, s, "root")
	require.Empty(t, got.Message)
	require.Empty(t, got.FileIds)
	require.False(t, got.HasReactions)
	require.EqualValues(t, 99, got.DeleteAt)
	requirePostMissing(t, s, "reply")

	_, ok := s.ReactionsForPost("root")
	require.False(t, ok)
	_, ok = s.ReactionsForPost("reply")
	require.False(t, ok)
	files, err := s.FileInfoForPost("root")
	require.NoError(t, err)
	require.Empty(t, files)

	ids, _ := s.PostIdsInChannel("ch")
	require.Empty(t, ids)
}

func TestReducer_POST_REMOVED(t *testing.T) {
	s := newPostsTestStore(t, 10, true)
	s.ReceivedNewPost(&model.Post{Id: "root", ChannelId: "ch", CreateAt: 1})
	s.ReceivedNewPost(&model.Post{Id: "reply", ChannelId: "ch", RootId: "root", CreateAt: 2})
	s.ReceivedNewPost(&model.Post{Id: "keep", ChannelId: "ch", CreateAt: 3})
	s.ReceivedReaction(&model.Reaction{PostId: "root", UserId: "u", EmojiName: "e"})
	s.ReceivedFilesForPost("root", []*model.FileInfo{{Id: "f"}})

	s.PostRemoved(&model.Post{Id: "unknown"})
	s.PostRemoved(&model.Post{Id: "root"})

	requirePostMissing(t, s, "root")
	requirePostMissing(t, s, "reply")
	mustPost(t, s, "keep")
	_, ok := s.ReactionsForPost("root")
	require.False(t, ok)
	ids, _ := s.PostIdsInChannel("ch")
	require.Equal(t, []string{"keep"}, ids)
	s.lock.RLock()
	require.Empty(t, s.posts.inThread)
	require.Empty(t, s.filesEmojis.filesByPost)
	s.lock.RUnlock()

	// Removing keeps the capacity: the ring is full again after refilling.
	for i := 0; i < 20; i++ {
		s.ReceivedNewPost(&model.Post{Id: fmt.Sprintf("n%d", i), ChannelId: "ch", CreateAt: int64(10 + i)})
	}
	s.lock.RLock()
	require.Equal(t, 10, s.posts.byId.len())
	s.lock.RUnlock()
}

func TestReducer_POST_PINNED_CHANGED(t *testing.T) {
	s := newPostsTestStore(t, 10, false)
	s.ReceivedPost(&model.Post{Id: "p", UpdateAt: 1})
	s.PostPinnedChanged("p", true, 5)
	got := mustPost(t, s, "p")
	require.True(t, got.IsPinned)
	require.EqualValues(t, 5, got.UpdateAt)
	s.PostPinnedChanged("p", false, 0)
	got = mustPost(t, s, "p")
	require.False(t, got.IsPinned)
	require.EqualValues(t, 5, got.UpdateAt)
	s.PostPinnedChanged("unknown", true, 1)
}

func TestReducer_LOGOUT_SUCCESS_Posts(t *testing.T) {
	s := newPostsTestStore(t, 10, true)
	s.ReceivedNewPost(&model.Post{Id: "p", ChannelId: "ch"})
	s.ReceivedReaction(&model.Reaction{PostId: "p", UserId: "u", EmojiName: "e"})
	s.Dispatch(store.Action{Type: store.UsersLogoutSuccess})
	requirePostMissing(t, s, "p")
	_, ok := s.PostIdsInChannel("ch")
	require.False(t, ok)
	_, ok = s.ReactionsForPost("p")
	require.False(t, ok)
}

func TestShouldUpdatePost(t *testing.T) {
	tru, fls := true, false
	tests := []struct {
		name             string
		received, stored *model.Post
		want             bool
	}{
		{"not stored", &model.Post{}, nil, true},
		{"older", &model.Post{UpdateAt: 1}, &model.Post{UpdateAt: 2}, false},
		{"newer", &model.Post{UpdateAt: 3}, &model.Post{UpdateAt: 2}, true},
		{"stored without update_at", &model.Post{}, &model.Post{}, true},
		{"same", &model.Post{UpdateAt: 2}, &model.Post{UpdateAt: 2}, false},
		{"following changed", &model.Post{UpdateAt: 2, IsFollowing: &tru}, &model.Post{UpdateAt: 2, IsFollowing: &fls}, true},
		{"following set", &model.Post{UpdateAt: 2, IsFollowing: &tru}, &model.Post{UpdateAt: 2}, true},
		{"participants changed", &model.Post{UpdateAt: 2, Participants: []*model.User{{}}}, &model.Post{UpdateAt: 2}, true},
		{"metadata appeared", &model.Post{UpdateAt: 2, Metadata: &model.PostMetadata{}}, &model.Post{UpdateAt: 2}, true},
		{"metadata missing", &model.Post{UpdateAt: 2}, &model.Post{UpdateAt: 2, Metadata: &model.PostMetadata{}}, false},
		{"redacted count", &model.Post{UpdateAt: 2, Metadata: &model.PostMetadata{RedactedFileCount: 1}}, &model.Post{UpdateAt: 2, Metadata: &model.PostMetadata{}}, true},
		{"property values unavailable", &model.Post{UpdateAt: 2, Metadata: &model.PostMetadata{PropertyValuesUnavailable: true}}, &model.Post{UpdateAt: 2, Metadata: &model.PostMetadata{}}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, shouldUpdatePost(tc.received, tc.stored))
		})
	}
}

func TestPostEvictionDropsCoupledData(t *testing.T) {
	s := newPostsTestStore(t, 3, true)
	s.ReceivedNewPost(&model.Post{Id: "p0", ChannelId: "ch", CreateAt: 0})
	s.ReceivedNewPost(&model.Post{Id: "r0", ChannelId: "ch", RootId: "p0", CreateAt: 1})
	s.ReceivedReaction(&model.Reaction{PostId: "r0", UserId: "u", EmojiName: "e"})
	s.ReceivedFilesForPost("r0", []*model.FileInfo{{Id: "f"}})
	s.ReceivedNewPost(&model.Post{Id: "p1", ChannelId: "ch", CreateAt: 2})

	// Evicts p0 (the oldest slot).
	s.ReceivedNewPost(&model.Post{Id: "p2", ChannelId: "ch", CreateAt: 3})
	requirePostMissing(t, s, "p0")
	// Evicts r0.
	s.ReceivedNewPost(&model.Post{Id: "p3", ChannelId: "ch", CreateAt: 4})
	requirePostMissing(t, s, "r0")

	_, ok := s.ReactionsForPost("r0")
	require.False(t, ok)
	s.lock.RLock()
	defer s.lock.RUnlock()
	require.Empty(t, s.filesEmojis.filesByPost)
	require.Empty(t, s.reactions.byPost)
	require.Empty(t, s.posts.inThread)
	require.Equal(t, []string{"p3", "p2", "p1"}, s.posts.inChannel["ch"])
}

func TestRemovePostsForChannel(t *testing.T) {
	s := newPostsTestStore(t, 10, true)
	s.ReceivedNewPost(&model.Post{Id: "a1", ChannelId: "a", CreateAt: 1})
	s.ReceivedNewPost(&model.Post{Id: "a2", ChannelId: "a", RootId: "a1", CreateAt: 2})
	s.ReceivedNewPost(&model.Post{Id: "b1", ChannelId: "b", CreateAt: 3})
	s.ReceivedReaction(&model.Reaction{PostId: "a1", UserId: "u", EmojiName: "e"})

	s.lock.Lock()
	s.removePostsForChannelLocked("a")
	s.lock.Unlock()

	requirePostMissing(t, s, "a1")
	requirePostMissing(t, s, "a2")
	mustPost(t, s, "b1")
	_, ok := s.PostIdsInChannel("a")
	require.False(t, ok)
	_, ok = s.ReactionsForPost("a1")
	require.False(t, ok)
}

func TestPostIdsDisabledByDefault(t *testing.T) {
	s, err := New(nil)
	require.NoError(t, err)
	s.ReceivedNewPost(&model.Post{Id: "p", ChannelId: "ch"})
	_, ok := s.PostIdsInChannel("ch")
	require.False(t, ok)
	mustPost(t, s, "p")
}

// TestPostsWrapperEquivalence checks that the legacy API and the reducers
// give the same selector results.
func TestPostsWrapperEquivalence(t *testing.T) {
	posts := []*model.Post{
		{Id: "a", ChannelId: "ch", CreateAt: 1, UpdateAt: 1, Message: "a"},
		{Id: "b", ChannelId: "ch", CreateAt: 2, UpdateAt: 2, Message: "b"},
		{Id: "c", ChannelId: "ch2", CreateAt: 3, UpdateAt: 3, Message: "c"},
		{Id: "a", ChannelId: "ch", CreateAt: 1, UpdateAt: 4, Message: "a2"},
	}
	old := newPostsTestStore(t, 5, false)
	reducers := newPostsTestStore(t, 5, false)
	dispatched := newPostsTestStore(t, 5, false)
	for _, p := range posts {
		require.NoError(t, old.SetPost(p))
		reducers.ReceivedPost(p)
		dispatched.Dispatch(store.Action{Type: store.PostsReceivedPost, Data: p})
	}
	require.NoError(t, old.DeletePost("b"))
	reducers.PostRemoved(&model.Post{Id: "b"})
	dispatched.Dispatch(store.Action{Type: store.PostsPostRemoved, Data: &model.Post{Id: "b"}})
	require.NoError(t, old.SetReaction(&model.Reaction{PostId: "a", UserId: "u", EmojiName: "e"}))
	reducers.ReceivedReaction(&model.Reaction{PostId: "a", UserId: "u", EmojiName: "e"})
	dispatched.BatchActions(store.Action{Type: store.PostsReceivedReaction, Data: &model.Reaction{PostId: "a", UserId: "u", EmojiName: "e"}})

	for _, other := range []*MemStore{reducers, dispatched} {
		for _, ch := range []string{"ch", "ch2"} {
			want, err := old.ChannelPostsSorted(ch, true)
			require.NoError(t, err)
			got, err := other.ChannelPostsSorted(ch, true)
			require.NoError(t, err)
			require.Equal(t, want, got)
		}
		for _, id := range []string{"a", "b", "c"} {
			want, wantErr := old.Post(id)
			got, gotErr := other.Post(id)
			require.Equal(t, wantErr, gotErr)
			require.Equal(t, want, got)
		}
		want, _ := old.Reactions("a")
		got, _ := other.Reactions("a")
		require.Equal(t, want, got)
	}
}

func TestMemoryBoundsPosts(t *testing.T) {
	const events = 100000
	cfg := &Config{}
	cfg.SetDefaults()
	cfg.MaxStoredPosts = 50
	cfg.MaxStoredReactions = 20
	cfg.TrackPostOrder = true
	s, err := New(cfg)
	require.NoError(t, err)

	for i := 0; i < events; i++ {
		id := fmt.Sprintf("p%d", i)
		root := ""
		if i%3 == 0 && i > 0 {
			root = fmt.Sprintf("p%d", i-1)
		}
		s.ReceivedNewPost(&model.Post{Id: id, ChannelId: fmt.Sprintf("ch%d", i%5), RootId: root, CreateAt: int64(i)})
		s.ReceivedReaction(&model.Reaction{PostId: id, UserId: "u", EmojiName: "smile"})
		s.ReceivedFilesForPost(id, []*model.FileInfo{{Id: "f" + id, PostId: id}})
		if i%10 == 0 {
			s.PostRemoved(&model.Post{Id: id})
		}
	}

	s.lock.RLock()
	defer s.lock.RUnlock()
	require.LessOrEqual(t, s.posts.byId.len(), cfg.MaxStoredPosts)
	require.LessOrEqual(t, s.reactions.byKey.len(), cfg.MaxStoredReactions)
	require.LessOrEqual(t, len(s.filesEmojis.filesByPost), cfg.MaxStoredPosts)

	var inChannel, inThread int
	for ch, ids := range s.posts.inChannel {
		for _, id := range ids {
			p, ok := s.posts.byId.get(id)
			require.True(t, ok, "dangling id %s in channel %s", id, ch)
			require.Equal(t, ch, p.ChannelId)
		}
		inChannel += len(ids)
	}
	for root, ids := range s.posts.inThread {
		for _, id := range ids {
			p, ok := s.posts.byId.get(id)
			require.True(t, ok, "dangling id %s in thread %s", id, root)
			require.Equal(t, root, p.RootId)
		}
		inThread += len(ids)
	}
	require.LessOrEqual(t, inChannel, cfg.MaxStoredPosts)
	require.LessOrEqual(t, inThread, cfg.MaxStoredPosts)
}
