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

// newChannelsTestStore returns a store whose current user is "me".
func newChannelsTestStore(t testing.TB) *MemStore {
	t.Helper()
	s := newStore(t)
	require.NoError(t, s.SetUser(&model.User{Id: "me"}))
	return s
}

func chMember(channelId, userId string) *model.ChannelMember {
	return &model.ChannelMember{ChannelId: channelId, UserId: userId}
}

func TestReducer_SELECT_CHANNEL(t *testing.T) {
	s := newChannelsTestStore(t)
	require.Empty(t, s.CurrentChannelId())

	// An unknown channel is selected as a placeholder.
	s.Dispatch(store.Action{Type: store.ChannelsSelectChannel, Data: "ch1"})
	require.Equal(t, "ch1", s.CurrentChannelId())
	ch, err := s.CurrentChannel()
	require.NoError(t, err)
	require.Equal(t, "ch1", ch.Id)

	// CurrentChannel resolves through the channels.
	s.ReceivedChannel(&model.Channel{Id: "ch1", Name: "town-square"})
	ch, err = s.CurrentChannel()
	require.NoError(t, err)
	require.Equal(t, "town-square", ch.Name)

	// ... also when the channel arrives after the selection and is updated.
	s.ReceivedChannel(&model.Channel{Id: "ch1", Name: "renamed"})
	ch, err = s.CurrentChannel()
	require.NoError(t, err)
	require.Equal(t, "renamed", ch.Name)

	// Selecting an empty id deselects.
	s.Dispatch(store.Action{Type: store.ChannelsSelectChannel, Data: ""})
	require.Empty(t, s.CurrentChannelId())
	_, err = s.CurrentChannel()
	require.ErrorIs(t, err, ErrChannelNotFound)

	// A wrong payload is ignored.
	s.Dispatch(store.Action{Type: store.ChannelsSelectChannel, Data: 42})
	require.Empty(t, s.CurrentChannelId())
}

func TestReducer_RECEIVED_CHANNEL(t *testing.T) {
	t.Run("replaces and fills message counts", func(t *testing.T) {
		s := newChannelsTestStore(t)
		s.Dispatch(store.Action{Type: store.ChannelsReceivedChannel, Data: &model.Channel{
			Id: "ch1", TeamId: "t1", Name: "a", TotalMsgCount: 10, TotalMsgCountRoot: 6,
		}})
		mc, ok := s.ChannelMessageCount("ch1")
		require.True(t, ok)
		require.Equal(t, store.ChannelMessageCount{Total: 10, Root: 6}, mc)

		s.Dispatch(store.Action{Type: store.ChannelsReceivedChannel, Data: &model.Channel{
			Id: "ch1", TeamId: "t1", Name: "b", TotalMsgCount: 12, TotalMsgCountRoot: 7,
		}})
		ch, err := s.Channel("ch1")
		require.NoError(t, err)
		require.Equal(t, "b", ch.Name)
		mc, _ = s.ChannelMessageCount("ch1")
		require.Equal(t, store.ChannelMessageCount{Total: 12, Root: 7}, mc)
	})

	t.Run("does not alias the caller", func(t *testing.T) {
		s := newChannelsTestStore(t)
		in := &model.Channel{Id: "ch1", Name: "a"}
		s.ReceivedChannel(in)
		in.Name = "mutated"
		ch, _ := s.Channel("ch1")
		require.Equal(t, "a", ch.Name)
	})

	t.Run("keeps the DM display name", func(t *testing.T) {
		s := newChannelsTestStore(t)
		s.ReceivedChannel(&model.Channel{Id: "dm", Type: model.ChannelTypeDirect, DisplayName: "bob"})
		s.ReceivedChannel(&model.Channel{Id: "dm", Type: model.ChannelTypeDirect})
		ch, _ := s.Channel("dm")
		require.Equal(t, "bob", ch.DisplayName)

		// Other types take the received name.
		s.ReceivedChannel(&model.Channel{Id: "o", Type: model.ChannelTypeOpen, DisplayName: "x"})
		s.ReceivedChannel(&model.Channel{Id: "o", Type: model.ChannelTypeOpen})
		ch, _ = s.Channel("o")
		require.Empty(t, ch.DisplayName)
	})

	t.Run("nil is ignored", func(t *testing.T) {
		s := newChannelsTestStore(t)
		s.ReceivedChannel(nil)
		s.Dispatch(store.Action{Type: store.ChannelsReceivedChannel, Data: (*model.Channel)(nil)})
		require.Empty(t, s.ChannelsInTeam(""))
	})
}

func TestReducer_RECEIVED_CHANNELS(t *testing.T) {
	for _, typ := range []store.ActionType{store.ChannelsReceivedChannels, store.ChannelsReceivedChannelsList} {
		t.Run(typ, func(t *testing.T) {
			s := newChannelsTestStore(t)
			s.ReceivedChannel(&model.Channel{Id: "old", TeamId: "t1"})
			s.Dispatch(store.Action{Type: typ, Data: []*model.Channel{
				{Id: "a", TeamId: "t1", TotalMsgCount: 3, TotalMsgCountRoot: 2},
				{Id: "b", TeamId: "t2"},
			}})
			// Merge: the previous channel stays.
			require.Len(t, s.ChannelsInTeam("t1"), 2)
			require.Len(t, s.ChannelsInTeam("t2"), 1)
			mc, ok := s.ChannelMessageCount("a")
			require.True(t, ok)
			require.Equal(t, int64(3), mc.Total)
			require.Equal(t, int64(2), mc.Root)
		})
	}
}

func TestReducer_RECEIVED_MY_CHANNEL_MEMBER(t *testing.T) {
	tests := []struct {
		name     string
		existing *model.ChannelMember
		received *model.ChannelMember
		want     model.ChannelMember
	}{
		{
			name:     "new member",
			received: &model.ChannelMember{ChannelId: "ch", UserId: "me", MsgCount: 3, LastViewedAt: 10},
			want:     model.ChannelMember{ChannelId: "ch", UserId: "me", MsgCount: 3, LastViewedAt: 10},
		},
		{
			name:     "newer member replaces",
			existing: &model.ChannelMember{ChannelId: "ch", UserId: "me", MsgCount: 3, LastViewedAt: 10, LastUpdateAt: 1},
			received: &model.ChannelMember{ChannelId: "ch", UserId: "me", MsgCount: 5, LastViewedAt: 20, LastUpdateAt: 2},
			want:     model.ChannelMember{ChannelId: "ch", UserId: "me", MsgCount: 5, LastViewedAt: 20, LastUpdateAt: 2},
		},
		{
			name: "last viewed going backwards keeps the unread state",
			existing: &model.ChannelMember{
				ChannelId: "ch", UserId: "me", LastViewedAt: 20, LastUpdateAt: 5,
				MsgCount: 8, MsgCountRoot: 4, MentionCount: 1, MentionCountRoot: 1, UrgentMentionCount: 1,
			},
			received: &model.ChannelMember{
				ChannelId: "ch", UserId: "me", LastViewedAt: 10, LastUpdateAt: 3,
				MsgCount: 2, MsgCountRoot: 1, MentionCount: 3, MentionCountRoot: 2, UrgentMentionCount: 2,
				Roles: "channel_user",
			},
			want: model.ChannelMember{
				ChannelId: "ch", UserId: "me", LastViewedAt: 20, LastUpdateAt: 5,
				MsgCount: 8, MsgCountRoot: 4, MentionCount: 1, MentionCountRoot: 1, UrgentMentionCount: 1,
				Roles: "channel_user",
			},
		},
		{
			name:     "same last viewed with fewer mentions keeps the mentions",
			existing: &model.ChannelMember{ChannelId: "ch", UserId: "me", LastViewedAt: 10, MentionCount: 2, MentionCountRoot: 2, UrgentMentionCount: 1},
			received: &model.ChannelMember{ChannelId: "ch", UserId: "me", LastViewedAt: 10, MentionCount: 0, MentionCountRoot: 1, UrgentMentionCount: 0, MsgCount: 4},
			want:     model.ChannelMember{ChannelId: "ch", UserId: "me", LastViewedAt: 10, MentionCount: 2, MentionCountRoot: 2, UrgentMentionCount: 1, MsgCount: 4},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newChannelsTestStore(t)
			if tt.existing != nil {
				s.ReceivedMyChannelMember(tt.existing)
			}
			s.Dispatch(store.Action{Type: store.ChannelsReceivedMyChannelMember, Data: tt.received})
			got, ok := s.MyChannelMember("ch")
			require.True(t, ok)
			require.Equal(t, tt.want, got)
		})
	}

	t.Run("is idempotent", func(t *testing.T) {
		s := newChannelsTestStore(t)
		cm := &model.ChannelMember{ChannelId: "ch", UserId: "me", MsgCount: 3, MentionCount: 1}
		s.ReceivedMyChannelMember(cm)
		first, _ := s.MyChannelMember("ch")
		s.ReceivedMyChannelMember(cm)
		second, _ := s.MyChannelMember("ch")
		require.Equal(t, first, second)
	})

	t.Run("is not evicted by the members of other users", func(t *testing.T) {
		s := newChannelsTestStore(t)
		s.ReceivedMyChannelMember(chMember("mine", "me"))
		for i := 0; i < 10*s.channels.members.size; i++ {
			s.ReceivedChannelMember(chMember("ch", fmt.Sprintf("u%d", i)))
		}
		_, ok := s.MyChannelMember("mine")
		require.True(t, ok)
		_, ok = s.myChannelMemberLockedForTest("mine")
		require.True(t, ok)
	})
}

// myChannelMemberLockedForTest calls myChannelMemberLocked holding the lock.
func (s *MemStore) myChannelMemberLockedForTest(channelId string) (*model.ChannelMember, bool) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	return s.myChannelMemberLocked(channelId)
}

func TestReducer_RECEIVED_MY_CHANNEL_MEMBERS(t *testing.T) {
	s := newChannelsTestStore(t)
	s.ReceivedMyChannelMember(chMember("a", "me"))
	s.ReceivedMyChannelMember(chMember("b", "me"))

	s.Dispatch(store.Action{Type: store.ChannelsReceivedMyChannelMembers, Data: store.ChannelMembersPayload{
		Members: model.ChannelMembers{*chMember("c", "me"), *chMember("a", "me")},
		Remove:  []string{"b"},
	}})
	var ids []string
	for _, m := range s.MyChannelMembers() {
		ids = append(ids, m.ChannelId)
	}
	require.Equal(t, []string{"a", "c"}, ids)

	// A bare list is accepted too.
	s.Dispatch(store.Action{Type: store.ChannelsReceivedMyChannelMembers, Data: model.ChannelMembers{*chMember("d", "me")}})
	require.Len(t, s.MyChannelMembers(), 3)
}

func TestReducer_RECEIVED_CHANNEL_MEMBER(t *testing.T) {
	s := newChannelsTestStore(t)
	s.Dispatch(store.Action{Type: store.ChannelsReceivedChannelMember, Data: &model.ChannelMember{
		ChannelId: "ch", UserId: "u1", Roles: "r1", LastUpdateAt: 5,
	}})
	cm, err := s.ChannelMember("ch", "u1")
	require.NoError(t, err)
	require.Equal(t, "r1", cm.Roles)

	// Older with the same roles: ignored.
	s.ReceivedChannelMember(&model.ChannelMember{ChannelId: "ch", UserId: "u1", Roles: "r1", LastUpdateAt: 3, MsgCount: 99})
	cm, _ = s.ChannelMember("ch", "u1")
	require.Zero(t, cm.MsgCount)

	// Newer: replaces.
	s.ReceivedChannelMember(&model.ChannelMember{ChannelId: "ch", UserId: "u1", Roles: "r1", LastUpdateAt: 6, MsgCount: 1})
	cm, _ = s.ChannelMember("ch", "u1")
	require.Equal(t, int64(1), cm.MsgCount)

	// Older but with other roles: replaces.
	s.ReceivedChannelMember(&model.ChannelMember{ChannelId: "ch", UserId: "u1", Roles: "r2", LastUpdateAt: 1})
	cm, _ = s.ChannelMember("ch", "u1")
	require.Equal(t, "r2", cm.Roles)

	// A member of another user does not become one of the current user.
	_, ok := s.MyChannelMember("ch")
	require.False(t, ok)
}

func TestReducer_RECEIVED_CHANNEL_MEMBERS(t *testing.T) {
	s := newChannelsTestStore(t)
	s.Dispatch(store.Action{Type: store.ChannelsReceivedChannelMembers, Data: model.ChannelMembers{
		*chMember("ch", "u1"), *chMember("ch", "u2"), *chMember("ch", "me"), *chMember("ch2", "u1"),
	}})
	members, err := s.ChannelMembers("ch")
	require.NoError(t, err)
	require.Len(t, members, 3)
	// The one of the current user is kept apart from the bounded members.
	_, ok := s.MyChannelMember("ch")
	require.True(t, ok)
	require.Equal(t, 3, s.channels.members.len())
}

func TestReducer_CHANNEL_MEMBER_ADDED_REMOVED(t *testing.T) {
	newStoreWithStats := func(t *testing.T, count int64) *MemStore {
		s := newChannelsTestStore(t)
		s.ReceivedChannel(&model.Channel{Id: "ch"})
		s.ReceivedChannelStats(&model.ChannelStats{ChannelId: "ch", MemberCount: count})
		return s
	}
	memberCount := func(s *MemStore) int64 {
		stats, err := s.ChannelStats("ch")
		require.NoError(t, err)
		return stats.MemberCount
	}

	t.Run("added", func(t *testing.T) {
		s := newStoreWithStats(t, 2)
		s.Dispatch(store.Action{Type: store.ChannelsChannelMemberAdded, Data: chMember("ch", "u1")})
		require.Equal(t, int64(3), memberCount(s))
		members, _ := s.ChannelMembers("ch")
		require.Len(t, members, 1)
	})

	t.Run("removed", func(t *testing.T) {
		s := newStoreWithStats(t, 2)
		s.ChannelMemberAdded(chMember("ch", "u1"))
		s.Dispatch(store.Action{Type: store.ChannelsChannelMemberRemoved, Data: chMember("ch", "u1")})
		require.Equal(t, int64(2), memberCount(s))
		members, _ := s.ChannelMembers("ch")
		require.Empty(t, members)
		require.Empty(t, s.channels.membersByChannel)
	})

	t.Run("REMOVE_MEMBER_FROM_CHANNEL", func(t *testing.T) {
		s := newStoreWithStats(t, 2)
		s.ReceivedChannelMember(chMember("ch", "u1"))
		s.Dispatch(store.Action{Type: store.ChannelsRemoveMemberFromChannel, Data: store.ChannelRemovalPayload{Id: "ch", UserId: "u1"}})
		require.Equal(t, int64(1), memberCount(s))
		members, _ := s.ChannelMembers("ch")
		require.Empty(t, members)
	})

	t.Run("count never goes below one", func(t *testing.T) {
		s := newStoreWithStats(t, 1)
		s.ChannelMemberRemoved("ch", "u1")
		require.Equal(t, int64(1), memberCount(s))
	})

	t.Run("without stats", func(t *testing.T) {
		s := newChannelsTestStore(t)
		s.ChannelMemberAdded(chMember("ch", "u1"))
		stats, err := s.ChannelStats("ch")
		require.NoError(t, err)
		require.Nil(t, stats)
	})

	t.Run("my member", func(t *testing.T) {
		s := newStoreWithStats(t, 2)
		s.ChannelMemberAdded(chMember("ch", "me"))
		_, ok := s.MyChannelMember("ch")
		require.True(t, ok)
		s.ChannelMemberRemoved("ch", "me")
		_, ok = s.MyChannelMember("ch")
		require.False(t, ok)
	})
}

func TestReducer_RECEIVED_CHANNEL_STATS(t *testing.T) {
	s := newChannelsTestStore(t)
	// Stats of a channel that is not stored are dropped.
	s.ReceivedChannelStats(&model.ChannelStats{ChannelId: "unknown", MemberCount: 1})
	none, err := s.ChannelStats("unknown")
	require.NoError(t, err)
	require.Nil(t, none)

	s.ReceivedChannel(&model.Channel{Id: "ch"})
	in := &model.ChannelStats{ChannelId: "ch", MemberCount: 4}
	s.Dispatch(store.Action{Type: store.ChannelsReceivedChannelStats, Data: in})
	in.MemberCount = 99 // no aliasing
	stats, err := s.ChannelStats("ch")
	require.NoError(t, err)
	require.Equal(t, int64(4), stats.MemberCount)

	// Replace.
	s.ReceivedChannelStats(&model.ChannelStats{ChannelId: "ch", MemberCount: 5, PinnedPostCount: 1})
	stats, _ = s.ChannelStats("ch")
	require.Equal(t, int64(5), stats.MemberCount)
	require.Equal(t, int64(1), stats.PinnedPostCount)
}

func TestReducer_LEAVE_CHANNEL(t *testing.T) {
	s := newChannelsTestStore(t)
	for _, id := range []string{"gone", "kept"} {
		s.ReceivedChannel(&model.Channel{Id: id, TeamId: "t1", TotalMsgCount: 1})
		s.ReceivedMyChannelMember(chMember(id, "me"))
		s.ReceivedChannelMember(chMember(id, "u1"))
		s.ReceivedChannelMember(chMember(id, "u2"))
		s.ReceivedChannelStats(&model.ChannelStats{ChannelId: id, MemberCount: 3})
		require.NoError(t, s.SetChannelView(id))
		s.ReceivedBookmark(&model.ChannelBookmarkWithFileInfo{ChannelBookmark: &model.ChannelBookmark{Id: "b" + id, ChannelId: id}})
	}
	s.ReceivedCategory(&model.SidebarCategoryWithChannels{
		SidebarCategory: model.SidebarCategory{Id: "cat", TeamId: "t1"},
		Channels:        []string{"gone", "kept"},
	})

	s.Dispatch(store.Action{Type: store.ChannelsLeaveChannel, Data: store.ChannelRemovalPayload{Id: "gone", UserId: "me", TeamId: "t1", Type: model.ChannelTypeOpen}})

	ch, err := s.Channel("gone")
	require.NoError(t, err)
	require.Nil(t, ch)
	_, ok := s.MyChannelMember("gone")
	require.False(t, ok)
	members, _ := s.ChannelMembers("gone")
	require.Empty(t, members)
	stats, _ := s.ChannelStats("gone")
	require.Nil(t, stats)
	_, ok = s.ChannelMessageCount("gone")
	require.False(t, ok)
	require.Empty(t, s.ChannelBookmarks("gone"))
	view, _ := s.ChannelView("gone")
	require.Zero(t, view)
	cat, ok := s.CategoryInTeamWithChannel("t1", "gone")
	require.False(t, ok, "%v", cat)

	// The other channel is untouched, and so is the capacity of the members.
	ch, _ = s.Channel("kept")
	require.NotNil(t, ch)
	_, ok = s.MyChannelMember("kept")
	require.True(t, ok)
	members, _ = s.ChannelMembers("kept")
	require.Len(t, members, 3)
	require.Len(t, s.ChannelBookmarks("kept"), 1)
	_, ok = s.CategoryInTeamWithChannel("t1", "kept")
	require.True(t, ok)
	require.Equal(t, 2, s.channels.members.len())
	require.Len(t, s.channels.membersByChannel, 1)

	// Leaving an unknown channel is a no-op.
	s.LeaveChannel("unknown")
}

func TestReducer_RECEIVED_CHANNEL_DELETED_and_UNARCHIVED(t *testing.T) {
	s := newChannelsTestStore(t)
	s.ReceivedChannel(&model.Channel{Id: "ch"})
	get := func() int64 {
		ch, err := s.Channel("ch")
		require.NoError(t, err)
		return ch.DeleteAt
	}

	s.Dispatch(store.Action{Type: store.ChannelsReceivedChannelDeleted, Data: store.ChannelDeletedPayload{Id: "ch", DeleteAt: 42}})
	require.Equal(t, int64(42), get())
	s.Dispatch(store.Action{Type: store.ChannelsReceivedChannelUnarchived, Data: store.ChannelDeletedPayload{Id: "ch"}})
	require.Zero(t, get())

	s.ReceivedChannelDeleted("ch", 7)
	require.Equal(t, int64(7), get())
	s.Dispatch(store.Action{Type: store.ChannelsUnarchivedChannelSuccess, Data: store.ChannelDeletedPayload{Id: "ch"}})
	require.Zero(t, get())

	// Unknown channels are not created.
	s.ReceivedChannelDeleted("nope", 1)
	ch, _ := s.Channel("nope")
	require.Nil(t, ch)
}

func TestReducer_INCREMENT_TOTAL_MSG_COUNT(t *testing.T) {
	s := newChannelsTestStore(t)
	s.Dispatch(store.Action{Type: store.ChannelsIncrementTotalMsgCount, Data: store.ChannelCountsChange{ChannelId: "ch", Amount: 1, AmountRoot: 1}})
	_, ok := s.ChannelMessageCount("ch")
	require.False(t, ok, "unknown channels are not tracked")

	s.ReceivedChannel(&model.Channel{Id: "ch", TotalMsgCount: 10, TotalMsgCountRoot: 5})
	s.Dispatch(store.Action{Type: store.ChannelsIncrementTotalMsgCount, Data: store.ChannelCountsChange{ChannelId: "ch", Amount: 2, AmountRoot: 1}})
	mc, _ := s.ChannelMessageCount("ch")
	require.Equal(t, store.ChannelMessageCount{Total: 12, Root: 6}, mc)
}

func TestReducer_UnreadCounts(t *testing.T) {
	setup := func(t *testing.T) *MemStore {
		s := newChannelsTestStore(t)
		s.ReceivedMyChannelMember(&model.ChannelMember{
			ChannelId: "ch", UserId: "me",
			MsgCount: 10, MsgCountRoot: 6, MentionCount: 3, MentionCountRoot: 2, UrgentMentionCount: 1,
		})
		return s
	}
	member := func(s *MemStore) model.ChannelMember {
		cm, ok := s.MyChannelMember("ch")
		require.True(t, ok)
		return cm
	}

	t.Run("INCREMENT_UNREAD_MSG_COUNT", func(t *testing.T) {
		tests := []struct {
			name string
			c    store.ChannelCountsChange
			want int64
		}{
			{"only mentions", store.ChannelCountsChange{ChannelId: "ch", Amount: 2, AmountRoot: 1, OnlyMentions: true}, 12},
			{"not only mentions", store.ChannelCountsChange{ChannelId: "ch", Amount: 2, AmountRoot: 1}, 10},
			{"member already fetched", store.ChannelCountsChange{ChannelId: "ch", Amount: 2, AmountRoot: 1, OnlyMentions: true, FetchedChannelMember: true}, 10},
			{"zero amounts", store.ChannelCountsChange{ChannelId: "ch", OnlyMentions: true}, 10},
			{"unknown channel", store.ChannelCountsChange{ChannelId: "x", Amount: 2, AmountRoot: 1, OnlyMentions: true}, 10},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				s := setup(t)
				s.Dispatch(store.Action{Type: store.ChannelsIncrementUnreadMsgCount, Data: tt.c})
				require.Equal(t, tt.want, member(s).MsgCount)
			})
		}
	})

	t.Run("DECREMENT_UNREAD_MSG_COUNT adds the given amounts", func(t *testing.T) {
		s := setup(t)
		s.Dispatch(store.Action{Type: store.ChannelsDecrementUnreadMsgCount, Data: store.ChannelCountsChange{ChannelId: "ch", Amount: -4, AmountRoot: -2}})
		require.Equal(t, int64(6), member(s).MsgCount)
		require.Equal(t, int64(4), member(s).MsgCountRoot)
		s.DecrementUnreadMsgCount(store.ChannelCountsChange{ChannelId: "x", Amount: -4})
	})

	t.Run("INCREMENT_UNREAD_MENTION_COUNT", func(t *testing.T) {
		s := setup(t)
		s.Dispatch(store.Action{Type: store.ChannelsIncrementUnreadMentionCount, Data: store.ChannelCountsChange{ChannelId: "ch", Amount: 1, AmountRoot: 1, AmountUrgent: 1}})
		cm := member(s)
		require.Equal(t, int64(4), cm.MentionCount)
		require.Equal(t, int64(3), cm.MentionCountRoot)
		require.Equal(t, int64(2), cm.UrgentMentionCount)

		s.Dispatch(store.Action{Type: store.ChannelsIncrementUnreadMentionCount, Data: store.ChannelCountsChange{ChannelId: "ch", Amount: 1, AmountRoot: 1, FetchedChannelMember: true}})
		require.Equal(t, int64(4), member(s).MentionCount)
	})

	t.Run("DECREMENT_UNREAD_MENTION_COUNT clamps at zero", func(t *testing.T) {
		s := setup(t)
		s.Dispatch(store.Action{Type: store.ChannelsDecrementUnreadMentionCount, Data: store.ChannelCountsChange{ChannelId: "ch", Amount: 2, AmountRoot: 5, AmountUrgent: 2}})
		cm := member(s)
		require.Equal(t, int64(1), cm.MentionCount)
		require.Zero(t, cm.MentionCountRoot)
		require.Zero(t, cm.UrgentMentionCount)
	})

	t.Run("RECEIVED_LAST_VIEWED_AT", func(t *testing.T) {
		s := setup(t)
		s.Dispatch(store.Action{Type: store.ChannelsReceivedLastViewedAt, Data: store.LastViewedAtPayload{ChannelId: "ch", LastViewedAt: 99}})
		require.Equal(t, int64(99), member(s).LastViewedAt)
		// An unknown member is ignored.
		s.ReceivedLastViewedAt("x", 1)
		_, ok := s.MyChannelMember("x")
		require.False(t, ok)
	})

	t.Run("POST_UNREAD_SUCCESS", func(t *testing.T) {
		s := setup(t)
		s.Dispatch(store.Action{Type: store.ChannelsPostUnreadSuccess, Data: store.PostUnreadPayload{
			ChannelId: "ch", MsgCount: 1, MentionCount: 2, MsgCountRoot: 3, MentionCountRoot: 4, UrgentMentionCount: 5, LastViewedAt: 6,
		}})
		require.Equal(t, model.ChannelMember{
			ChannelId: "ch", UserId: "me",
			MsgCount: 1, MentionCount: 2, MsgCountRoot: 3, MentionCountRoot: 4, UrgentMentionCount: 5, LastViewedAt: 6,
		}, member(s))
		s.PostUnreadSuccess(store.PostUnreadPayload{ChannelId: "x"})
	})
}

func TestChannelSelectors(t *testing.T) {
	s := newChannelsTestStore(t)
	s.ReceivedChannels([]*model.Channel{
		{Id: "t1-mine", TeamId: "t1", Name: "mine", Type: model.ChannelTypeOpen, TotalMsgCount: 10, TotalMsgCountRoot: 8},
		{Id: "t1-other", TeamId: "t1", Name: "other", Type: model.ChannelTypeOpen},
		{Id: "t1-old", TeamId: "t1", Name: "old", Type: model.ChannelTypeOpen, DeleteAt: 5},
		{Id: "t1-priv", TeamId: "t1", Name: "priv", Type: model.ChannelTypePrivate},
		{Id: "t2-ch", TeamId: "t2", Name: "t2ch", Type: model.ChannelTypeOpen},
		{Id: "dm", Name: "me__bob", Type: model.ChannelTypeDirect},
	})
	s.ReceivedMyChannelMembers(model.ChannelMembers{
		{ChannelId: "t1-mine", UserId: "me", MsgCount: 7, MsgCountRoot: 6, MentionCount: 1, MentionCountRoot: 1},
		{ChannelId: "dm", UserId: "me"},
		{ChannelId: "t2-ch", UserId: "me"},
	}, nil)

	names := func(chs []model.Channel) []string {
		var out []string
		for _, ch := range chs {
			out = append(out, ch.Id)
		}
		return out
	}

	require.ElementsMatch(t, []string{"t1-mine", "t1-other", "t1-old", "t1-priv"}, names(s.ChannelsInTeam("t1")))
	require.ElementsMatch(t, []string{"t1-mine", "dm"}, names(s.MyChannels("t1")))
	require.ElementsMatch(t, []string{"t1-other", "t1-old"}, names(s.OtherChannels("t1", true)))
	require.ElementsMatch(t, []string{"t1-other"}, names(s.OtherChannels("t1", false)))

	ch, ok := s.ChannelByName("t2ch")
	require.True(t, ok)
	require.Equal(t, "t2-ch", ch.Id)
	_, ok = s.ChannelByName("nope")
	require.False(t, ok)

	msgs, mentions, unread := s.UnreadCount("t1-mine", false)
	require.Equal(t, int64(3), msgs)
	require.Equal(t, int64(1), mentions)
	require.True(t, unread)
	msgs, _, _ = s.UnreadCount("t1-mine", true)
	require.Equal(t, int64(2), msgs)
	msgs, mentions, unread = s.UnreadCount("t1-other", false)
	require.Zero(t, msgs)
	require.Zero(t, mentions)
	require.False(t, unread)

	// Selectors return copies.
	mm, _ := s.MyChannelMember("t1-mine")
	mm.MsgCount = 1000
	mm2, _ := s.MyChannelMember("t1-mine")
	require.Equal(t, int64(7), mm2.MsgCount)
	all := s.MyChannelMembers()
	require.Len(t, all, 3)
	all[0].MsgCount = 1000
	mm2, _ = s.MyChannelMember(all[0].ChannelId)
	require.NotEqual(t, int64(1000), mm2.MsgCount)
}

func TestChannelPostedLocked(t *testing.T) {
	s := newChannelsTestStore(t)
	s.ReceivedChannel(&model.Channel{Id: "ch", LastPostAt: 10, LastRootPostAt: 10})

	s.lock.Lock()
	s.channelPostedLocked("ch", 20, true)
	s.channelPostedLocked("nope", 20, false)
	ch := *s.channels.byId["ch"]
	s.channelPostedLocked("ch", 30, false)
	s.channelPostedLocked("ch", 5, false)
	ch2 := *s.channels.byId["ch"]
	s.lock.Unlock()

	require.Equal(t, int64(20), ch.LastPostAt)
	require.Equal(t, int64(10), ch.LastRootPostAt)
	require.Equal(t, int64(30), ch2.LastPostAt)
	require.Equal(t, int64(30), ch2.LastRootPostAt)
}

func TestRemoveChannelsForTeamLocked(t *testing.T) {
	s := newChannelsTestStore(t)
	s.ReceivedChannels([]*model.Channel{{Id: "a", TeamId: "t1"}, {Id: "b", TeamId: "t2"}, {Id: "dm"}})
	s.ReceivedMyChannelMembers(model.ChannelMembers{*chMember("a", "me"), *chMember("b", "me")}, nil)
	s.ReceivedCategory(&model.SidebarCategoryWithChannels{SidebarCategory: model.SidebarCategory{Id: "c1", TeamId: "t1"}})
	s.ReceivedCategoryOrder("t1", []string{"c1"})

	s.lock.Lock()
	s.removeChannelsForTeamLocked("t1")
	s.lock.Unlock()

	require.Empty(t, s.ChannelsInTeam("t1"))
	require.Len(t, s.ChannelsInTeam("t2"), 1)
	_, ok := s.MyChannelMember("a")
	require.False(t, ok)
	_, ok = s.MyChannelMember("b")
	require.True(t, ok)
	require.Empty(t, s.CategoryIdsForTeam("t1"))
}

func TestChannelsClear(t *testing.T) {
	s := newChannelsTestStore(t)
	s.ReceivedChannels([]*model.Channel{{Id: "cur", Name: "current"}, {Id: "other"}})
	s.SelectChannel("cur")
	s.ReceivedChannelStats(&model.ChannelStats{ChannelId: "cur", MemberCount: 2})
	s.ReceivedChannelStats(&model.ChannelStats{ChannelId: "other", MemberCount: 2})
	s.ReceivedMyChannelMember(chMember("cur", "me"))
	s.ReceivedChannelMember(chMember("cur", "u1"))

	s.Clear()

	// The current channel and its stats survive; everything else is gone.
	ch, err := s.CurrentChannel()
	require.NoError(t, err)
	require.Equal(t, "current", ch.Name)
	require.Equal(t, "cur", s.CurrentChannelId())
	stats, _ := s.ChannelStats("cur")
	require.NotNil(t, stats)
	stats, _ = s.ChannelStats("other")
	require.Nil(t, stats)
	other, _ := s.Channel("other")
	require.Nil(t, other)
	require.Empty(t, s.MyChannelMembers())
	members, _ := s.ChannelMembers("cur")
	require.Empty(t, members)
	_, ok := s.ChannelMessageCount("cur")
	require.False(t, ok)
}

// TestChannelsWrapperEquivalence checks that the legacy calls and the new
// reducers leave the store in the same state, observed through the selectors.
func TestChannelsWrapperEquivalence(t *testing.T) {
	channels := []*model.Channel{
		{Id: "c1", TeamId: "t1", Name: "one", Type: model.ChannelTypeOpen, TotalMsgCount: 4},
		{Id: "c2", TeamId: "t1", Name: "two", Type: model.ChannelTypePrivate},
		{Id: "c3", TeamId: "t2", Name: "three", Type: model.ChannelTypeOpen},
	}
	members := model.ChannelMembers{
		{ChannelId: "c1", UserId: "me", MsgCount: 1},
		{ChannelId: "c1", UserId: "u1", Roles: "r"},
		{ChannelId: "c2", UserId: "u2"},
	}
	stats := &model.ChannelStats{ChannelId: "c1", MemberCount: 2}

	legacy := newChannelsTestStore(t)
	require.NoError(t, legacy.SetChannels(channels))
	require.NoError(t, legacy.SetChannelMembers(members))
	require.NoError(t, legacy.SetChannelStats("c1", stats))
	require.NoError(t, legacy.SetChannel(&model.Channel{Id: "c4", TeamId: "t1", Name: "four"}))
	require.NoError(t, legacy.SetChannelMember("c4", &model.ChannelMember{ChannelId: "c4", UserId: "u3"}))
	require.NoError(t, legacy.RemoveChannelMember("c2", "u2"))
	require.NoError(t, legacy.SetCurrentChannel(channels[0]))

	reduced := newChannelsTestStore(t)
	reduced.BatchActions(
		store.Action{Type: store.ChannelsReceivedChannels, Data: channels},
		store.Action{Type: store.ChannelsReceivedChannelMembers, Data: members},
		store.Action{Type: store.ChannelsReceivedChannelStats, Data: stats},
		store.Action{Type: store.ChannelsReceivedChannel, Data: &model.Channel{Id: "c4", TeamId: "t1", Name: "four"}},
		store.Action{Type: store.ChannelsReceivedChannelMembers, Data: model.ChannelMembers{{ChannelId: "c4", UserId: "u3"}}},
		store.Action{Type: store.ChannelsChannelMemberRemoved, Data: &model.ChannelMember{ChannelId: "c2", UserId: "u2"}},
		store.Action{Type: store.ChannelsSelectChannel, Data: "c1"},
	)
	// CHANNEL_MEMBER_REMOVED also moved the stats of c2, which has none.

	compare := func(a, b *MemStore) {
		for _, team := range []string{"t1", "t2", "t3"} {
			x, _ := a.Channels(team)
			y, _ := b.Channels(team)
			require.ElementsMatch(t, x, y, team)
		}
		for _, id := range []string{"c1", "c2", "c3", "c4"} {
			cx, _ := a.Channel(id)
			cy, _ := b.Channel(id)
			require.Equal(t, cx, cy, id)
			mx, _ := a.ChannelMembers(id)
			my, _ := b.ChannelMembers(id)
			require.ElementsMatch(t, mx, my, id)
			sx, _ := a.ChannelStats(id)
			sy, _ := b.ChannelStats(id)
			require.Equal(t, sx, sy, id)
			ux, ok1 := a.ChannelMessageCount(id)
			uy, ok2 := b.ChannelMessageCount(id)
			require.Equal(t, ok1, ok2, id)
			require.Equal(t, ux, uy, id)
		}
		require.Equal(t, a.MyChannelMembers(), b.MyChannelMembers())
		require.Equal(t, a.CurrentChannelId(), b.CurrentChannelId())
	}
	compare(legacy, reduced)

	// Leaving through the legacy calls is the same as LEAVE_CHANNEL for the
	// channel data.
	reduced.Dispatch(store.Action{Type: store.ChannelsLeaveChannel, Data: store.ChannelRemovalPayload{Id: "c3"}})
	ch, _ := reduced.Channel("c3")
	require.Nil(t, ch)
}

func TestChannelsLegacyErrors(t *testing.T) {
	s := newChannelsTestStore(t)
	require.Error(t, s.SetChannel(nil))
	require.Error(t, s.SetChannels(nil))
	require.Error(t, s.SetChannels([]*model.Channel{nil}))
	require.Error(t, s.SetCurrentChannel(nil))
	require.Error(t, s.SetChannelMembers(nil))
	require.Error(t, s.SetChannelMember("a", nil))
	require.Error(t, s.SetChannelMember("a", chMember("b", "u")))
	require.Error(t, s.SetChannelStats("", nil))
	_, err := s.ChannelStats("")
	require.Error(t, err)
	require.NoError(t, s.SetChannelStats("a", nil))
}

// TestMemoryBounds_Channels checks that the bounded members stay bounded and
// that leaving a channel releases everything held for it.
func TestMemoryBounds_Channels(t *testing.T) {
	const events = 100000
	cfg := &Config{}
	cfg.SetDefaults()
	cfg.MaxStoredChannelMembers = 30
	s, err := New(cfg)
	require.NoError(t, err)
	require.NoError(t, s.SetUser(&model.User{Id: "me"}))

	for i := 0; i < events; i++ {
		ch := fmt.Sprintf("ch%d", i%7)
		s.ReceivedChannelMember(chMember(ch, fmt.Sprintf("u%d", i)))
		s.ChannelMemberAdded(chMember(ch, fmt.Sprintf("v%d", i)))
		s.ReceivedMyChannelMember(chMember(ch, "me"))
	}

	s.lock.RLock()
	require.Equal(t, cfg.MaxStoredChannelMembers, s.channels.members.len())
	require.Len(t, s.channels.myMembers, 7)
	// The per-channel index agrees with the ring.
	var indexed int
	for _, users := range s.channels.membersByChannel {
		indexed += len(users)
	}
	require.Equal(t, cfg.MaxStoredChannelMembers, indexed)
	s.lock.RUnlock()

	// Everything held for the channels is released when leaving them.
	for i := 0; i < 1000; i++ {
		id := fmt.Sprintf("x%d", i)
		s.ReceivedChannel(&model.Channel{Id: id, TeamId: "t", TotalMsgCount: 1})
		s.ReceivedMyChannelMember(chMember(id, "me"))
		s.ReceivedChannelStats(&model.ChannelStats{ChannelId: id})
		s.ReceivedBookmark(&model.ChannelBookmarkWithFileInfo{ChannelBookmark: &model.ChannelBookmark{Id: "b" + id, ChannelId: id}})
		s.LeaveChannel(id)
	}
	s.lock.RLock()
	defer s.lock.RUnlock()
	require.Empty(t, s.channels.byId)
	require.Len(t, s.channels.myMembers, 7)
	require.Empty(t, s.channels.stats)
	require.Empty(t, s.channels.messageCounts)
	require.Empty(t, s.categoriesBookmarks.bookmarks)
	require.Equal(t, cfg.MaxStoredChannelMembers, s.channels.members.len())
}
