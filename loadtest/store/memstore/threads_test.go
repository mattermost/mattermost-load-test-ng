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

func newThread(id, channelId string, lastReplyAt, unreadReplies, unreadMentions int64) *store.ThreadResponseWrapped {
	return &store.ThreadResponseWrapped{ThreadResponse: model.ThreadResponse{
		PostId:         id,
		Post:           &model.Post{Id: id, ChannelId: channelId},
		LastReplyAt:    lastReplyAt,
		UnreadReplies:  unreadReplies,
		UnreadMentions: unreadMentions,
	}}
}

func mustThread(t *testing.T, s *MemStore, id string) *store.ThreadResponseWrapped {
	t.Helper()
	th, err := s.Thread(id)
	require.NoError(t, err)
	return th
}

func TestCloneThreadResponse(t *testing.T) {
	src := &store.ThreadResponseWrapped{
		ThreadResponse: model.ThreadResponse{
			PostId:         "p",
			ReplyCount:     3,
			LastReplyAt:    4,
			LastViewedAt:   5,
			Participants:   []*model.User{{Id: "u1"}},
			Post:           &model.Post{Id: "p"},
			UnreadReplies:  6,
			UnreadMentions: 7,
			IsUrgent:       true,
			DeleteAt:       8,
		},
		LastUpdateAt: 9,
	}
	dst := cloneThreadResponse(src, &store.ThreadResponseWrapped{})
	require.Equal(t, src, dst)
	require.NotSame(t, src.Post, dst.Post)

	// The participants slice is not shared.
	dst.Participants = append(dst.Participants[:0], &model.User{Id: "other"})
	require.Equal(t, "u1", src.Participants[0].Id)

	// A nil post and nil participants are copied over a previous value.
	src.Post, src.Participants = nil, nil
	cloneThreadResponse(src, dst)
	require.Nil(t, dst.Post)
	require.Nil(t, dst.Participants)
}

func TestReducer_RECEIVED_THREAD(t *testing.T) {
	s := newStore(t)

	s.Dispatch(store.Action{Type: store.ThreadsReceivedThread, Data: &store.ThreadReceived{Thread: newThread("t1", "c1", 10, 1, 0), TeamId: "team"}})
	require.Equal(t, int64(10), mustThread(t, s, "t1").LastReplyAt)

	// Replace, not merge.
	s.ReceivedThread(newThread("t1", "c1", 20, 0, 0))
	th := mustThread(t, s, "t1")
	require.Equal(t, int64(20), th.LastReplyAt)
	require.Zero(t, th.UnreadReplies)

	// Wrong payloads and nil threads are ignored.
	s.Dispatch(store.Action{Type: store.ThreadsReceivedThread, Data: "nope"})
	s.ReceivedThread(nil)
	require.Equal(t, 1, s.threads.byId.len())
}

func TestReducer_RECEIVED_THREADS(t *testing.T) {
	for _, typ := range []store.ActionType{store.ThreadsReceivedThreads, store.ThreadsReceivedUnreadThreads} {
		t.Run(typ, func(t *testing.T) {
			s := newStore(t)
			s.ReceivedThread(newThread("t0", "c1", 1, 0, 0))
			s.Dispatch(store.Action{Type: typ, Data: &store.ThreadsReceived{
				TeamId:  "team",
				Threads: []*store.ThreadResponseWrapped{newThread("t1", "c1", 10, 0, 0), newThread("t2", "c1", 20, 0, 0)},
			}})
			// Merge: the previous thread is kept.
			for _, id := range []string{"t0", "t1", "t2"} {
				mustThread(t, s, id)
			}
		})
	}
}

func TestReducer_RECEIVED_THREAD_COUNTS(t *testing.T) {
	s := newStore(t)
	_, ok := s.ThreadCounts("team")
	require.False(t, ok)

	counts := store.ThreadCounts{Total: 5, TotalUnreadThreads: 2, TotalUnreadMentions: 1, TotalUnreadUrgentMentions: 1}
	s.Dispatch(store.Action{Type: store.ThreadsReceivedThreadCounts, Data: &store.ThreadCountsReceived{TeamId: "team", Counts: counts}})
	got, ok := s.ThreadCounts("team")
	require.True(t, ok)
	require.Equal(t, counts, got)

	// Replace.
	s.ReceivedThreadCounts("team", store.ThreadCounts{Total: 1})
	got, _ = s.ThreadCounts("team")
	require.Equal(t, store.ThreadCounts{Total: 1}, got)
}

func TestReducer_READ_CHANGED_THREAD(t *testing.T) {
	setup := func() *MemStore {
		s := newStore(t)
		s.ReceivedThread(newThread("t1", "c1", 10, 2, 3))
		s.FollowChangedThread("t1", "team", false)
		s.ReceivedThreadCounts("team", store.ThreadCounts{Total: 4, TotalUnreadThreads: 1, TotalUnreadMentions: 3, TotalUnreadUrgentMentions: 2})
		return s
	}

	t.Run("read thread", func(t *testing.T) {
		s := setup()
		s.Dispatch(store.Action{Type: store.ThreadsReadChangedThread, Data: &store.ThreadReadChanged{
			Id: "t1", TeamId: "team", ChannelType: model.ChannelTypeOpen, LastViewedAt: 99,
			PrevUnreadMentions: 3, NewUnreadMentions: 0, PrevUnreadReplies: 2, NewUnreadReplies: 0, IsUrgent: true,
		}})
		th := mustThread(t, s, "t1")
		require.Equal(t, int64(99), th.LastViewedAt)
		require.Zero(t, th.UnreadMentions)
		require.Zero(t, th.UnreadReplies)
		// Reading forces following.
		following, ok := s.IsFollowingThread("t1")
		require.True(t, ok)
		require.True(t, following)
		got, _ := s.ThreadCounts("team")
		require.Equal(t, store.ThreadCounts{Total: 4, TotalUnreadThreads: 0, TotalUnreadMentions: 0, TotalUnreadUrgentMentions: 0}, got)
	})

	t.Run("counters are clamped at zero", func(t *testing.T) {
		s := setup()
		s.ReadChangedThread(&store.ThreadReadChanged{Id: "t1", TeamId: "team", PrevUnreadMentions: 50, NewUnreadMentions: 0, PrevUnreadReplies: 1, NewUnreadReplies: 0})
		s.ReadChangedThread(&store.ThreadReadChanged{Id: "t1", TeamId: "team", PrevUnreadReplies: 1, NewUnreadReplies: 0})
		got, _ := s.ThreadCounts("team")
		require.Zero(t, got.TotalUnreadMentions)
		require.Zero(t, got.TotalUnreadThreads)
	})

	t.Run("becoming unread", func(t *testing.T) {
		s := setup()
		s.ReadChangedThread(&store.ThreadReadChanged{Id: "t1", TeamId: "team", PrevUnreadReplies: 0, NewUnreadReplies: 1, NewUnreadMentions: 2})
		got, _ := s.ThreadCounts("team")
		require.Equal(t, int64(2), got.TotalUnreadThreads)
		require.Equal(t, int64(5), got.TotalUnreadMentions)
	})

	t.Run("not stored thread still updates counts and is not created", func(t *testing.T) {
		s := setup()
		s.ReadChangedThread(&store.ThreadReadChanged{Id: "other", TeamId: "team", PrevUnreadReplies: 1, NewUnreadReplies: 0})
		_, err := s.Thread("other")
		require.ErrorIs(t, err, ErrThreadNotFound)
		got, _ := s.ThreadCounts("team")
		require.Zero(t, got.TotalUnreadThreads)
	})

	t.Run("counts of an unknown team start from the previous values", func(t *testing.T) {
		s := newStore(t)
		s.ReadChangedThread(&store.ThreadReadChanged{Id: "x", TeamId: "new", PrevUnreadReplies: 1, NewUnreadReplies: 0, PrevUnreadMentions: 2, NewUnreadMentions: 1})
		got, ok := s.ThreadCounts("new")
		require.True(t, ok)
		require.Equal(t, store.ThreadCounts{TotalUnreadMentions: 1}, got)
	})

	t.Run("direct channels update every team", func(t *testing.T) {
		s := newStore(t)
		s.ReceivedThreadCounts("a", store.ThreadCounts{TotalUnreadThreads: 1, TotalUnreadMentions: 1})
		s.ReceivedThreadCounts("b", store.ThreadCounts{TotalUnreadThreads: 1, TotalUnreadMentions: 1})
		s.ReadChangedThread(&store.ThreadReadChanged{Id: "x", TeamId: "", ChannelType: model.ChannelTypeDirect, PrevUnreadReplies: 1, NewUnreadReplies: 0, PrevUnreadMentions: 1, NewUnreadMentions: 0})
		for _, id := range []string{"a", "b"} {
			got, _ := s.ThreadCounts(id)
			require.Zero(t, got.TotalUnreadThreads, id)
			require.Zero(t, got.TotalUnreadMentions, id)
		}
		_, ok := s.ThreadCounts("")
		require.False(t, ok)
	})
}

func TestReducer_FOLLOW_CHANGED_THREAD(t *testing.T) {
	s := newStore(t)
	s.ReceivedThread(newThread("t1", "c1", 10, 0, 0))
	s.ReceivedThreadCounts("team", store.ThreadCounts{Total: 1})

	s.Dispatch(store.Action{Type: store.ThreadsFollowChangedThread, Data: &store.ThreadFollowChanged{Id: "t1", TeamId: "team", Following: false}})
	following, ok := s.IsFollowingThread("t1")
	require.True(t, ok)
	require.False(t, following)
	got, _ := s.ThreadCounts("team")
	require.Equal(t, int64(0), got.Total)

	s.FollowChangedThread("t1", "team", true)
	following, _ = s.IsFollowingThread("t1")
	require.True(t, following)
	got, _ = s.ThreadCounts("team")
	require.Equal(t, int64(1), got.Total)

	// Unfollowing below zero is clamped, and a thread that is not stored is not created.
	s.FollowChangedThread("t1", "team", false)
	s.FollowChangedThread("t1", "team", false)
	got, _ = s.ThreadCounts("team")
	require.Equal(t, int64(0), got.Total)
	s.FollowChangedThread("nope", "team", false)
	_, ok = s.IsFollowingThread("nope")
	require.False(t, ok)

	// An unfollowed thread is followed again when it is received.
	s.FollowChangedThread("t1", "team", false)
	s.ReceivedThread(newThread("t1", "c1", 11, 0, 0))
	following, _ = s.IsFollowingThread("t1")
	require.True(t, following)
}

func TestReducer_ALL_TEAM_THREADS_READ(t *testing.T) {
	s := newStore(t)
	require.NoError(t, s.SetChannels([]*model.Channel{
		{Id: "c1", TeamId: "team1"},
		{Id: "c2", TeamId: "team2"},
		{Id: "dm", TeamId: ""},
	}))
	s.ReceivedThreads([]*store.ThreadResponseWrapped{
		newThread("t1", "c1", 1, 2, 2),
		newThread("t2", "c2", 1, 3, 3),
		newThread("t3", "dm", 1, 4, 4),
		newThread("t4", "unknown", 1, 5, 5),
	})
	s.ReceivedThreadCounts("team1", store.ThreadCounts{Total: 3, TotalUnreadThreads: 2, TotalUnreadMentions: 2, TotalUnreadUrgentMentions: 1})
	s.ReceivedThreadCounts("team2", store.ThreadCounts{Total: 3, TotalUnreadThreads: 2, TotalUnreadMentions: 2})

	s.Dispatch(store.Action{Type: store.ThreadsAllTeamThreadsRead, Data: &store.AllTeamThreadsRead{TeamId: "team1"}})

	unread := func(id string) int64 { return mustThread(t, s, id).UnreadReplies }
	require.Zero(t, unread("t1"))
	require.Zero(t, unread("t3"), "DM threads belong to every team")
	require.Equal(t, int64(3), unread("t2"))
	require.Equal(t, int64(5), unread("t4"), "threads of unknown channels are left alone")

	got, _ := s.ThreadCounts("team1")
	require.Equal(t, store.ThreadCounts{Total: 3}, got)
	got, _ = s.ThreadCounts("team2")
	require.Equal(t, store.ThreadCounts{Total: 3, TotalUnreadThreads: 2, TotalUnreadMentions: 2}, got)
	require.Zero(t, mustThread(t, s, "t1").LastViewedAt)
}

func TestReducer_DECREMENT_THREAD_COUNTS(t *testing.T) {
	s := newStore(t)
	s.Dispatch(store.Action{Type: store.ThreadsDecrementThreadCounts, Data: &store.ThreadCountsDecremented{TeamId: "none", Replies: 1}})
	_, ok := s.ThreadCounts("none")
	require.False(t, ok)

	s.ReceivedThreadCounts("team", store.ThreadCounts{Total: 2, TotalUnreadThreads: 1, TotalUnreadMentions: 1})
	s.Dispatch(store.Action{Type: store.ThreadsDecrementThreadCounts, Data: &store.ThreadCountsDecremented{TeamId: "team", Replies: 1, Mentions: 5}})
	got, _ := s.ThreadCounts("team")
	require.Equal(t, store.ThreadCounts{Total: 1}, got)
}

func TestReducer_RECEIVED_NEW_POST_Threads(t *testing.T) {
	s := newStore(t)
	s.ReceivedThread(newThread("t1", "c1", 10, 0, 0))

	reply := &model.Post{Id: "r1", RootId: "t1", UserId: "u1", ReplyCount: 4}
	s.Dispatch(store.Action{Type: store.PostsReceivedNewPost, Data: reply})
	s.Dispatch(store.Action{Type: store.PostsReceivedNewPost, Data: reply})
	th := mustThread(t, s, "t1")
	require.Equal(t, int64(4), th.ReplyCount)
	require.Len(t, th.Participants, 1)
	require.Equal(t, "u1", th.Participants[0].Id)

	// A reply without a count keeps the previous one; root posts and unstored threads are ignored.
	s.Dispatch(store.Action{Type: store.PostsReceivedNewPost, Data: &model.Post{Id: "r2", RootId: "t1", UserId: "u2"}})
	th = mustThread(t, s, "t1")
	require.Equal(t, int64(4), th.ReplyCount)
	require.Len(t, th.Participants, 2)
	s.Dispatch(store.Action{Type: store.PostsReceivedNewPost, Data: &model.Post{Id: "x", RootId: "unstored", UserId: "u1"}})
	s.Dispatch(store.Action{Type: store.PostsReceivedNewPost, Data: &model.Post{Id: "t1", UserId: "u3"}})
	require.Equal(t, 1, s.threads.byId.len())
	require.Len(t, mustThread(t, s, "t1").Participants, 2)
}

func TestReducer_POST_REMOVED_Threads(t *testing.T) {
	for _, typ := range []store.ActionType{store.PostsPostDeleted, store.PostsPostRemoved} {
		t.Run(typ, func(t *testing.T) {
			s := newStore(t)
			s.ReceivedThreads([]*store.ThreadResponseWrapped{newThread("t1", "c1", 1, 0, 0), newThread("t2", "c1", 1, 0, 0)})
			s.FollowChangedThread("t1", "team", false)

			// A reply does not remove the thread.
			s.Dispatch(store.Action{Type: typ, Data: &model.Post{Id: "t1", RootId: "t2"}})
			require.Equal(t, 2, s.threads.byId.len())

			s.Dispatch(store.Action{Type: typ, Data: &model.Post{Id: "t1"}})
			_, err := s.Thread("t1")
			require.ErrorIs(t, err, ErrThreadNotFound)
			require.Empty(t, s.threads.unfollowed)
			mustThread(t, s, "t2")
		})
	}
}

func TestReducer_LEAVE_CHANNEL_Threads(t *testing.T) {
	s := newStore(t)
	s.ReceivedThreads([]*store.ThreadResponseWrapped{
		newThread("t1", "c1", 1, 1, 2),
		newThread("t2", "c1", 1, 0, 1),
		newThread("t3", "c2", 1, 1, 1),
	})
	s.ReceivedThreadCounts("team", store.ThreadCounts{Total: 3, TotalUnreadThreads: 2, TotalUnreadMentions: 4})

	s.Dispatch(store.Action{Type: store.ChannelsLeaveChannel, Data: store.ChannelRemovalPayload{Id: "c1", TeamId: "team"}})

	require.Equal(t, 1, s.threads.byId.len())
	mustThread(t, s, "t3")
	got, _ := s.ThreadCounts("team")
	require.Equal(t, store.ThreadCounts{Total: 1, TotalUnreadThreads: 1, TotalUnreadMentions: 1}, got)

	// The same cascade, called by the channels reducers.
	s.lock.Lock()
	s.removeThreadsForChannelLocked("c2", "team")
	s.lock.Unlock()
	require.Zero(t, s.threads.byId.len())
}

func TestReducer_LEAVE_TEAM_Threads(t *testing.T) {
	s := newStore(t)
	require.NoError(t, s.SetChannels([]*model.Channel{{Id: "c1", TeamId: "team1"}, {Id: "c2", TeamId: "team2"}}))
	s.ReceivedThreads([]*store.ThreadResponseWrapped{newThread("t1", "c1", 1, 0, 0), newThread("t2", "c2", 1, 0, 0)})
	s.ReceivedThreadCounts("team1", store.ThreadCounts{Total: 1})
	s.ReceivedThreadCounts("team2", store.ThreadCounts{Total: 1})

	s.Dispatch(store.Action{Type: store.TeamsLeaveTeam, Data: &model.Team{Id: "team1"}})

	_, err := s.Thread("t1")
	require.ErrorIs(t, err, ErrThreadNotFound)
	mustThread(t, s, "t2")
	_, ok := s.ThreadCounts("team1")
	require.False(t, ok)
	_, ok = s.ThreadCounts("team2")
	require.True(t, ok)
}

func TestReducer_LOGOUT_SUCCESS_Threads(t *testing.T) {
	s := newStore(t)
	s.ReceivedThread(newThread("t1", "c1", 1, 0, 0))
	s.FollowChangedThread("t1", "team", false)
	s.ReceivedThreadCounts("team", store.ThreadCounts{Total: 1})
	s.Dispatch(store.Action{Type: store.UsersLogoutSuccess})
	require.Zero(t, s.threads.byId.len())
	require.Empty(t, s.threads.unfollowed)
	require.Empty(t, s.threads.counts)
}

func TestThreadSelectors(t *testing.T) {
	s := newStore(t)
	require.NoError(t, s.SetChannels([]*model.Channel{{Id: "c1", TeamId: "team1"}, {Id: "c2", TeamId: "team2"}, {Id: "dm"}}))
	s.ReceivedThreads([]*store.ThreadResponseWrapped{
		newThread("old", "c1", 10, 0, 0),
		newThread("new", "c1", 30, 0, 1),
		newThread("mid", "c1", 20, 1, 0),
		newThread("unfollowed", "c1", 40, 1, 1),
		newThread("silent", "c1", 0, 1, 1),
		newThread("other", "c2", 50, 1, 1),
		newThread("dm", "dm", 5, 0, 0),
		newThread("orphan", "gone", 60, 1, 1),
	})
	s.FollowChangedThread("unfollowed", "team1", false)

	require.ElementsMatch(t, []string{"old", "new", "mid", "unfollowed", "silent", "dm"}, s.ThreadsInTeam("team1"))
	require.ElementsMatch(t, []string{"other", "dm"}, s.ThreadsInTeam("team2"))

	require.Equal(t, []string{"new", "mid", "old", "dm"}, s.ThreadOrderInTeam("team1", false))
	// The unread rule is replies OR mentions.
	require.Equal(t, []string{"new", "mid"}, s.ThreadOrderInTeam("team1", true))

	newest, ok := s.NewestThreadInTeam("team1")
	require.True(t, ok)
	require.Equal(t, "new", newest.PostId)
	// DM threads are in every team.
	newest, ok = s.NewestThreadInTeam("nobody")
	require.True(t, ok)
	require.Equal(t, "dm", newest.PostId)

	inChannel := s.ThreadsInChannel("c2")
	require.Len(t, inChannel, 1)
	require.Equal(t, "other", inChannel[0].PostId)
}

func TestThreadsWrapperEquivalence(t *testing.T) {
	build := func() *MemStore {
		s := newStore(t)
		require.NoError(t, s.SetChannels([]*model.Channel{{Id: "c1", TeamId: "team1"}, {Id: "c2", TeamId: "team2"}}))
		return s
	}
	threads := func() []*store.ThreadResponseWrapped {
		return []*store.ThreadResponseWrapped{newThread("t1", "c1", 1, 2, 2), newThread("t2", "c2", 2, 3, 3)}
	}

	old := build()
	require.NoError(t, old.SetThreads(threads()))
	require.NoError(t, old.MarkAllThreadsInTeamAsRead("team1"))

	reduced := build()
	reduced.BatchActions(
		store.Action{Type: store.ThreadsReceivedThreads, Data: &store.ThreadsReceived{TeamId: "team1", Threads: threads()}},
		store.Action{Type: store.ThreadsAllTeamThreadsRead, Data: &store.AllTeamThreadsRead{TeamId: "team1"}},
	)

	for _, id := range []string{"t1", "t2"} {
		a, b := mustThread(t, old, id), mustThread(t, reduced, id)
		// The legacy call also sets the last view time.
		a.LastViewedAt, b.LastViewedAt = 0, 0
		require.Equal(t, a, b, id)
	}

	oldSorted, err := old.ThreadsSorted(false, false)
	require.NoError(t, err)
	require.Equal(t, []string{"t2", "t1"}, []string{oldSorted[0].PostId, oldSorted[1].PostId})
	require.Equal(t, []string{"t1"}, reduced.ThreadOrderInTeam("team1", false))
}

func TestThreadEvictionDropsUnfollowed(t *testing.T) {
	cfg := &Config{}
	cfg.SetDefaults()
	cfg.MaxStoredThreads = 2
	s, err := New(cfg)
	require.NoError(t, err)

	s.ReceivedThread(newThread("t1", "c", 1, 0, 0))
	s.FollowChangedThread("t1", "team", false)
	s.ReceivedThread(newThread("t2", "c", 1, 0, 0))
	s.ReceivedThread(newThread("t3", "c", 1, 0, 0))

	_, err = s.Thread("t1")
	require.ErrorIs(t, err, ErrThreadNotFound)
	require.Empty(t, s.threads.unfollowed)
}

func TestMemoryBoundsThreadsMisc(t *testing.T) {
	const events = 100000

	cfg := &Config{}
	cfg.SetDefaults()
	cfg.MaxStoredThreads = 10
	s, err := New(cfg)
	require.NoError(t, err)

	for i := 0; i < events; i++ {
		id := fmt.Sprintf("%d", i)
		s.ReceivedThread(newThread(id, "c", 1, 1, 1))
		if i%2 == 0 {
			s.FollowChangedThread(id, "team", false)
		}
		s.ReadChangedThread(&store.ThreadReadChanged{Id: id, TeamId: fmt.Sprintf("team%d", i%5)})
		s.ReceivedSearchPosts([]string{id}, true)
		s.ReceivedSearchPinnedPosts("ch"+id, []string{id, "x"})
		s.UserTyping("ch"+id, "user"+id, int64(i))
		// The same team, channel and user each time, so each is replaced.
		require.NoError(t, s.SetScheduledPost("team", &model.ScheduledPost{Id: "sp", Draft: model.Draft{ChannelId: "ch"}}))
		require.NoError(t, s.SetDraft("team", "ch", &model.Draft{ChannelId: "ch", UpdateAt: int64(i)}))
	}

	s.lock.RLock()
	defer s.lock.RUnlock()
	require.Equal(t, cfg.MaxStoredThreads, s.threads.byId.len())
	require.LessOrEqual(t, len(s.threads.unfollowed), cfg.MaxStoredThreads)
	for id := range s.threads.unfollowed {
		_, ok := s.threads.byId.get(id)
		require.True(t, ok)
	}
	require.LessOrEqual(t, len(s.threads.counts), 5)
	require.LessOrEqual(t, len(s.searchTyping.results), maxSearchResults)
	require.LessOrEqual(t, len(s.searchTyping.pinned), maxPinnedChannels)
	require.LessOrEqual(t, len(s.searchTyping.typing), maxTypingBuckets)
	require.Len(t, s.draftsScheduled.scheduledPosts["team"]["ch"], 1)
	require.Len(t, s.draftsScheduled.drafts["team"], 1)
}
