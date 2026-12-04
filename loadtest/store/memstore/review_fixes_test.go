// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

import (
	"testing"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"
	"github.com/mattermost/mattermost/server/public/model"

	"github.com/stretchr/testify/require"
)

func TestDispatchBatchAction(t *testing.T) {
	const typ store.ActionType = "TEST_BATCHED"
	var got []string
	reducerTable[typ] = []reducerFn{func(s *MemStore, a store.Action) {
		got = append(got, a.Data.(string))
	}}
	t.Cleanup(func() { delete(reducerTable, typ) })

	s := newStore(t)
	s.Dispatch(store.Action{Type: store.BatchBatchActions, Data: []store.Action{
		{Type: typ, Data: "a"},
		{Type: typ, Data: "b"},
	}})
	s.BatchActions(store.Action{Type: typ, Data: "c"})
	require.Equal(t, []string{"a", "b", "c"}, got)
}

func TestChannelMembersIndex(t *testing.T) {
	cfg := &Config{}
	cfg.SetDefaults()
	cfg.MaxStoredChannelMembers = 3
	s, err := New(cfg)
	require.NoError(t, err)

	for _, u := range []string{"u1", "u2"} {
		require.NoError(t, s.SetChannelMember("c1", &model.ChannelMember{ChannelId: "c1", UserId: u}))
	}
	require.NoError(t, s.SetChannelMember("c2", &model.ChannelMember{ChannelId: "c2", UserId: "u1"}))

	ms, err := s.ChannelMembers("c1")
	require.NoError(t, err)
	require.Len(t, ms, 2)

	// Evicts c1/u1, the oldest.
	require.NoError(t, s.SetChannelMember("c3", &model.ChannelMember{ChannelId: "c3", UserId: "u1"}))
	ms, err = s.ChannelMembers("c1")
	require.NoError(t, err)
	require.Len(t, ms, 1)
	require.Equal(t, "u2", ms[0].UserId)

	require.NoError(t, s.RemoveChannelMember("c1", "u2"))
	ms, err = s.ChannelMembers("c1")
	require.NoError(t, err)
	require.Empty(t, ms)
	_, err = s.RandomChannelMember("c1")
	require.Equal(t, ErrEmptyMap, err)
	require.Len(t, s.channels.membersByChannel, 2)

	s.Clear()
	require.Empty(t, s.channels.membersByChannel)
}

func TestThreadEvictionKeepsOwnPost(t *testing.T) {
	cfg := &Config{}
	cfg.SetDefaults()
	cfg.MaxStoredThreads = 1
	s, err := New(cfg)
	require.NoError(t, err)

	mk := func(id string, post *model.Post) *store.ThreadResponseWrapped {
		return &store.ThreadResponseWrapped{ThreadResponse: model.ThreadResponse{PostId: id, Post: post}}
	}
	require.NoError(t, s.SetThread(mk("t1", &model.Post{Id: "t1", ChannelId: "c1"})))
	// Evicts t1; the new thread has no post and must not inherit t1's.
	require.NoError(t, s.SetThread(mk("t2", nil)))
	th, ok := s.threads.byId.get("t2")
	require.True(t, ok)
	require.Nil(t, th.Post)
}

func TestLeaveChannelCascades(t *testing.T) {
	for _, typed := range []bool{false, true} {
		s := newStore(t)
		s.ReceivedChannel(&model.Channel{Id: "c1", TeamId: "team"})
		s.ReceivedThreads([]*store.ThreadResponseWrapped{newThread("t1", "c1", 1, 1, 1)})
		s.ReceivedThreadCounts("team", store.ThreadCounts{Total: 1})
		require.NoError(t, s.SetPost(&model.Post{Id: "p1", ChannelId: "c1"}))
		if typed {
			s.LeaveChannel("c1")
		} else {
			s.Dispatch(store.Action{Type: store.ChannelsLeaveChannel, Data: store.ChannelRemovalPayload{Id: "c1", TeamId: "team"}})
		}
		ch, _ := s.Channel("c1")
		require.Nil(t, ch)
		_, err := s.Post("p1")
		require.Error(t, err)
		require.Equal(t, 0, s.threads.byId.len())
		counts, _ := s.ThreadCounts("team")
		require.Zero(t, counts.Total)
	}
}

func TestLeaveTeamTypedCascades(t *testing.T) {
	s := newStore(t)
	s.ReceivedChannel(&model.Channel{Id: "c1", TeamId: "team"})
	s.ReceivedThreads([]*store.ThreadResponseWrapped{newThread("t1", "c1", 1, 0, 0)})
	s.LeaveTeam("team")
	ch, _ := s.Channel("c1")
	require.Nil(t, ch)
	require.Equal(t, 0, s.threads.byId.len())
}

func TestChannelDeletedRemovesThreads(t *testing.T) {
	s := newStore(t)
	s.ReceivedChannel(&model.Channel{Id: "c1", TeamId: "team"})
	s.ReceivedThreads([]*store.ThreadResponseWrapped{newThread("t1", "c1", 1, 0, 0)})
	s.ReceivedChannelDeleted("c1", 5)
	require.Equal(t, 0, s.threads.byId.len())
}

func TestDeletePostDropsPinned(t *testing.T) {
	s := newStore(t)
	require.NoError(t, s.SetPost(&model.Post{Id: "p1", ChannelId: "c1", IsPinned: true}))
	s.lock.Lock()
	s.searchTyping.pinned["c1"] = []string{"p1"}
	s.lock.Unlock()
	require.NoError(t, s.DeletePost("p1"))
	require.Empty(t, s.searchTyping.pinned["c1"])
}

func TestThreadOrderInCurrentTeam(t *testing.T) {
	s := newStore(t)
	require.Empty(t, s.ThreadOrderInCurrentTeam(false))
}
