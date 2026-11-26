// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"
	"github.com/mattermost/mattermost/server/public/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newStore(tb testing.TB) *MemStore {
	tb.Helper()
	s, err := New(nil)
	require.NoError(tb, err)
	require.NotNil(tb, s)
	return s
}

func TestNew(t *testing.T) {
	t.Run("NewMemStore", func(t *testing.T) {
		s := newStore(t)
		require.NotNil(t, s)
	})
}

func TestUser(t *testing.T) {
	s := newStore(t)

	t.Run("NilUser", func(t *testing.T) {
		u, err := s.User()
		require.NoError(t, err)
		require.Nil(t, u)
	})

	t.Run("SetUser", func(t *testing.T) {
		err := s.SetUser(nil)
		require.Error(t, err)
		u := &model.User{}
		err = s.SetUser(u)
		require.NoError(t, err)
		uu, err := s.User()
		require.NoError(t, err)
		require.Equal(t, u, uu)
	})

	t.Run("SetUserPrivateData", func(t *testing.T) {
		authdata := "authdata"
		u := &model.User{
			Password:           "password",
			LastPasswordUpdate: 100,
			FirstName:          "firstname",
			LastName:           "lastname",
			AuthData:           &authdata,
			MfaSecret:          "mfasecret",
			Email:              "test@example.com",
			AuthService:        "authservice",
		}

		err := s.SetUser(u)
		require.NoError(t, err)
		u2, err := s.User()
		require.NoError(t, err)
		require.Equal(t, u, u2)

		err = s.SetUser(&model.User{})
		require.NoError(t, err)
		u3, err := s.User()
		require.NoError(t, err)
		require.Equal(t, u, u3)
	})

	t.Run("SetUsers", func(t *testing.T) {
		usrs := []*model.User{
			{Id: model.NewId()},
			{Id: model.NewId()},
			{Id: model.NewId()},
		}
		err := s.SetUsers(usrs)
		require.NoError(t, err)
		var uusrs []*model.User
		s.users.profiles.each(func(_ string, u *model.User) bool {
			uusrs = append(uusrs, u)
			return true
		})
		require.ElementsMatch(t, usrs, uusrs)
	})

	t.Run("SetPreferences", func(t *testing.T) {
		p := model.Preferences{
			{UserId: "user-id-1", Category: "category-1", Name: "name-1", Value: "value-1"},
			{UserId: "user-id-2", Category: "category-2", Name: "name-2", Value: "value-2"},
		}
		err := s.SetPreferences(p)
		require.NoError(t, err)
		pp, err := s.Preferences()
		require.NoError(t, err)
		require.Equal(t, p, pp)
	})

	t.Run("Post", func(t *testing.T) {
		p, err := s.Post("someid")
		require.Empty(t, p)
		require.Equal(t, ErrPostNotFound, err)

		err = s.SetPost(&model.Post{Id: "someid"})
		require.NoError(t, err)

		p, err = s.Post("someid")
		require.NoError(t, err)
		require.Equal(t, "someid", p.Id)
	})

	t.Run("SetPost", func(t *testing.T) {
		err := s.SetPost(nil)
		require.Error(t, err)
		p := &model.Post{Id: model.NewId()}
		err = s.SetPost(p)
		require.NoError(t, err)
		uu, err := s.Post(p.Id)
		require.NoError(t, err)
		require.Equal(t, p, uu)

	})

	t.Run("DeletePost", func(t *testing.T) {
		s := newStore(t)
		require.Zero(t, s.posts.byId.len())
		p := &model.Post{Id: model.NewId()}
		err := s.SetPost(p)
		require.NoError(t, err)
		require.NotZero(t, s.posts.byId.len())
		err = s.DeletePost(p.Id)
		require.NoError(t, err)
		require.Zero(t, s.posts.byId.len())
	})

	t.Run("SetPosts", func(t *testing.T) {
		err := s.SetPosts(nil)
		require.Error(t, err)
		err = s.SetPosts([]*model.Post{})
		require.Error(t, err)
		p := []*model.Post{{Id: model.NewId()}}
		err = s.SetPosts(p)
		require.NoError(t, err)
		uu, err := s.Post(p[0].Id)
		require.NoError(t, err)
		require.Equal(t, p[0], uu)
	})

	t.Run("ChannelPosts", func(t *testing.T) {
		channelId := model.NewId()
		postId := model.NewId()
		err := s.SetPosts([]*model.Post{})
		require.Error(t, err)
		channelPosts, err := s.ChannelPosts(channelId)
		require.NoError(t, err)
		require.Nil(t, channelPosts)
		p := []*model.Post{
			{Id: postId, ChannelId: channelId},
			{Id: model.NewId(), ChannelId: model.NewId()},
		}
		err = s.SetPosts(p)
		require.NoError(t, err)
		channelPosts, err = s.ChannelPosts(channelId)
		require.NoError(t, err)
		require.Equal(t, len(channelPosts), 1)
		require.Equal(t, postId, channelPosts[0].Id)
	})

	t.Run("ChannelPostsSorted", func(t *testing.T) {
		cleanStore := newStore(t)
		channelId := model.NewId()
		p := []*model.Post{
			{Id: model.NewId(), ChannelId: channelId, CreateAt: 123},
			{Id: model.NewId(), ChannelId: channelId, CreateAt: 234},
		}
		require.NoError(t, cleanStore.SetPosts(p))
		channelPosts, err := cleanStore.ChannelPostsSorted(channelId, true)
		require.NoError(t, err)
		require.Len(t, channelPosts, 2)
		require.Equal(t, p[0].Id, channelPosts[0].Id)
		require.Equal(t, p[1].Id, channelPosts[1].Id)

		channelPosts, err = cleanStore.ChannelPostsSorted(channelId, false)
		require.NoError(t, err)
		require.Len(t, channelPosts, 2)
		require.Equal(t, p[1].Id, channelPosts[0].Id)
		require.Equal(t, p[0].Id, channelPosts[1].Id)
	})

	t.Run("PostsIdsSince", func(t *testing.T) {
		posts := make([]*model.Post, 10)
		for i := 0; i < 10; i++ {
			posts[i] = &model.Post{
				Id:       model.NewId(),
				CreateAt: int64(i),
			}
		}
		postsIdsSince, err := s.PostsIdsSince(0)
		require.NoError(t, err)
		require.Empty(t, postsIdsSince)
		err = s.SetPosts(posts)
		require.NoError(t, err)
		postsIdsSince, err = s.PostsIdsSince(5)
		require.NoError(t, err)
		require.Len(t, postsIdsSince, 4)
		for i := 6; i < 10; i++ {
			require.Contains(t, postsIdsSince, posts[i].Id)
		}
	})

	t.Run("SetTeam", func(t *testing.T) {
		tm := &model.Team{Id: model.NewId()}
		err := s.SetTeam(tm)
		require.NoError(t, err)
		tt, err := s.Team(tm.Id)
		require.NoError(t, err)
		require.Equal(t, tm, tt)
	})

	t.Run("SetTeams", func(t *testing.T) {
		tms := []*model.Team{
			{Id: model.NewId()},
			{Id: model.NewId()},
			{Id: model.NewId()},
		}
		tmsV := make([]model.Team, len(tms))
		for i, tm := range tms {
			tmsV[i] = *tm
		}
		err := s.SetTeams(tms)
		require.NoError(t, err)
		ttms, err := s.Teams()
		require.NoError(t, err)
		require.ElementsMatch(t, tmsV, ttms)
	})
}

func TestStoreConsistency(t *testing.T) {
	config := &Config{}
	config.SetDefaults()
	t.Run("Posts", func(t *testing.T) {
		config.MaxStoredPosts = 3
		s, err := New(config)
		require.NotNil(t, s)
		require.NoError(t, err)

		for i := 0; i < config.MaxStoredPosts; i++ {
			err := s.SetPost(&model.Post{Id: fmt.Sprintf("%d", i+1)})
			require.NoError(t, err)
		}

		require.Len(t, s.posts.byId.queue.data, config.MaxStoredPosts)
		require.Equal(t, config.MaxStoredPosts, s.posts.byId.len())

		for i := 0; i < config.MaxStoredPosts; i++ {
			id := fmt.Sprintf("%d", i+1)
			p, ok := s.posts.byId.get(id)
			require.True(t, ok)
			require.Equal(t, id, p.Id)
		}

		s.SetPost(&model.Post{Id: "1"})
		s.SetPost(&model.Post{Id: "2"})
		s.SetPost(&model.Post{Id: "1"})
		s.DeletePost("2")
		s.SetPost(&model.Post{Id: "3"})

		require.Len(t, s.posts.byId.queue.data, config.MaxStoredPosts)
		require.Equal(t, config.MaxStoredPosts-1, s.posts.byId.len())

		p, err := s.Post("1")
		require.NoError(t, err)
		require.NotNil(t, p)
	})

	t.Run("Lengths", func(t *testing.T) {
		config.MaxStoredPosts = 100
		s, err := New(config)
		require.NotNil(t, s)
		require.NoError(t, err)

		for i := 0; i < config.MaxStoredPosts; i++ {
			err := s.SetPost(&model.Post{Id: fmt.Sprintf("%d", i+1)})
			require.NoError(t, err)
		}

		require.Equal(t, config.MaxStoredPosts, s.posts.byId.len())
		require.Len(t, s.posts.byId.queue.data, config.MaxStoredPosts)

		for i := 0; i < config.MaxStoredPosts; i++ {
			err := s.DeletePost(fmt.Sprintf("%d", i+1))
			require.NoError(t, err)
		}

		require.Equal(t, 0, s.posts.byId.len())
		require.Len(t, s.posts.byId.queue.data, config.MaxStoredPosts)
	})
}

func TestChannel(t *testing.T) {
	t.Run("Store channel", func(t *testing.T) {
		s := newStore(t)
		err := s.SetChannel(nil)
		require.Error(t, err)
		channel := &model.Channel{Id: model.NewId()}
		err = s.SetChannel(channel)
		require.NoError(t, err)
		c, err := s.Channel(channel.Id)
		require.NoError(t, err)
		require.Equal(t, channel, c)
	})

	t.Run("Store channels", func(t *testing.T) {
		s := newStore(t)
		err := s.SetChannels(nil)
		require.Error(t, err)
		channel := &model.Channel{Id: model.NewId()}
		err = s.SetChannels([]*model.Channel{channel})
		require.NoError(t, err)
		c, err := s.Channel(channel.Id)
		require.NoError(t, err)
		require.Equal(t, channel, c)
	})
}

func TestCurrentChannel(t *testing.T) {
	s := newStore(t)
	channel, err := s.CurrentChannel()
	require.Nil(t, channel)
	require.EqualError(t, err, ErrChannelNotFound.Error())
	err = s.SetCurrentChannel(nil)
	require.Error(t, err)
	c := &model.Channel{
		Id: "ch" + model.NewId(),
	}
	err = s.SetCurrentChannel(c)
	require.NoError(t, err)
	channel, err = s.CurrentChannel()
	require.Nil(t, err)
	require.Equal(t, c, channel)
	require.Condition(t, func() bool {
		return channel != c
	})
}

func TestReactions(t *testing.T) {
	t.Run("SetReaction", func(t *testing.T) {
		s := newStore(t)
		postId := model.NewId()
		userId := model.NewId()
		emojiName := "testemoji"
		reaction := &model.Reaction{
			UserId:    userId,
			PostId:    postId,
			EmojiName: emojiName,
		}
		err := s.SetReaction(reaction)
		require.NoError(t, err)
		reactions, err := s.Reactions(postId)
		require.NoError(t, err)
		require.Equal(t, []model.Reaction{*reaction}, reactions)
	})

	t.Run("DeleteReaction", func(t *testing.T) {
		s := newStore(t)
		postId := model.NewId()
		userId := model.NewId()
		emojiName := "testemoji"

		r1 := &model.Reaction{
			UserId:    userId,
			PostId:    postId,
			EmojiName: emojiName,
		}

		reactions := make([]*model.Reaction, 10)

		for i := range reactions {
			reactions[i] = &model.Reaction{
				UserId:    model.NewId(),
				PostId:    postId,
				EmojiName: emojiName,
			}

			err := s.SetReaction(reactions[i])
			require.NoError(t, err)
		}

		ok, err := s.DeleteReaction(r1)
		require.NoError(t, err)
		require.False(t, ok)

		ok, err = s.DeleteReaction(reactions[0])
		require.NoError(t, err)
		require.True(t, ok)

		storedReactions, err := s.Reactions(postId)
		require.NoError(t, err)
		require.Len(t, storedReactions, 9)
		require.NotContains(t, storedReactions, *reactions[0])
	})
}

func TestId(t *testing.T) {
	s := newStore(t)

	t.Run("EmptyId", func(t *testing.T) {
		id := s.Id()
		require.Empty(t, id)
	})

	t.Run("ExpectedId", func(t *testing.T) {
		expected := model.NewId()
		require.NoError(t, s.SetUser(&model.User{
			Id: expected,
		}))
		id := s.Id()
		require.Equal(t, expected, id)
	})
}

func TestChannelMembers(t *testing.T) {
	s := newStore(t)

	t.Run("SetChannelMembers", func(t *testing.T) {
		channelId := model.NewId()
		err := s.SetChannelMembers(nil)
		require.Error(t, err)
		userId := model.NewId()
		expected := model.ChannelMembers{
			model.ChannelMember{
				ChannelId: channelId,
				UserId:    userId,
			},
		}
		err = s.SetChannelMembers(expected)
		require.NoError(t, err)
		members, err := s.ChannelMembers(channelId)
		require.NoError(t, err)
		require.Equal(t, expected, members)
	})

	t.Run("SetChannelMember", func(t *testing.T) {
		channelId := model.NewId()
		err := s.SetChannelMember(channelId, nil)
		require.Error(t, err)
		userId := model.NewId()
		member, err := s.ChannelMember(channelId, userId)
		require.NoError(t, err)
		require.Empty(t, member.UserId)
		expected := model.ChannelMember{
			ChannelId: channelId,
			UserId:    userId,
		}
		err = s.SetChannelMember(channelId, &expected)
		require.NoError(t, err)
		member, err = s.ChannelMember(channelId, userId)
		require.NoError(t, err)
		require.Equal(t, expected, member)
	})

	t.Run("Remove channel members", func(t *testing.T) {
		s := newStore(t)
		channel := &model.Channel{Id: model.NewId()}
		err := s.SetChannel(channel)
		require.NoError(t, err)
		channelMember1 := model.ChannelMember{
			ChannelId: channel.Id,
			UserId:    model.NewId(),
		}
		channelMember2 := model.ChannelMember{
			ChannelId: channel.Id,
			UserId:    model.NewId(),
		}
		channelMembers := append(model.ChannelMembers{}, channelMember1, channelMember2)
		err = s.SetChannelMembers(channelMembers)
		require.NoError(t, err)
		require.Len(t, s.channelMembersLocked(channel.Id), 2)
		err = s.RemoveChannelMember(channel.Id, channelMember1.UserId)
		require.NoError(t, err)
		members, err := s.ChannelMembers(channel.Id)
		require.NoError(t, err)
		require.Len(t, s.channelMembersLocked(channel.Id), 1)
		require.Equal(t, channelMember2, members[0])
	})
}

func TestCurrentTeam(t *testing.T) {
	s := newStore(t)
	team, err := s.CurrentTeam()
	require.Nil(t, team)
	require.NoError(t, err)
	err = s.SetCurrentTeam(nil)
	require.Error(t, err)
	tm := &model.Team{
		Id: "tm" + model.NewId(),
	}
	err = s.SetCurrentTeam(tm)
	require.NoError(t, err)
	team, err = s.CurrentTeam()
	require.Nil(t, err)
	require.Equal(t, tm, team)
	require.Condition(t, func() bool {
		return team != tm
	})
}

func TestTeamMembers(t *testing.T) {
	s := newStore(t)

	t.Run("SetTeamMember", func(t *testing.T) {
		teamId := model.NewId()
		userId := model.NewId()
		member, err := s.TeamMember(teamId, userId)
		require.NoError(t, err)
		require.Empty(t, member.UserId)
		expected := model.TeamMember{
			TeamId: teamId,
			UserId: userId,
		}
		err = s.SetTeamMember(teamId, nil)
		require.Error(t, err)
		err = s.SetTeamMember(teamId, &expected)
		require.NoError(t, err)
		member, err = s.TeamMember(teamId, userId)
		require.NoError(t, err)
		require.Equal(t, expected, member)
	})

	t.Run("SetTeamMembers", func(t *testing.T) {
		teamId := model.NewId()
		userId := model.NewId()
		member, err := s.TeamMember(teamId, userId)
		require.NoError(t, err)
		require.Empty(t, member.UserId)
		expected := model.TeamMember{
			TeamId: teamId,
			UserId: userId,
		}
		err = s.SetTeamMembers(teamId, []*model.TeamMember{&expected})
		require.NoError(t, err)
		member, err = s.TeamMember(teamId, userId)
		require.NoError(t, err)
		require.Equal(t, expected, member)
	})
}

func TestConfig(t *testing.T) {
	s := newStore(t)

	t.Run("SetConfig", func(t *testing.T) {
		config := &model.Config{}
		s.SetConfig(config)
		require.Equal(t, s.Config(), *config)
	})
}

func TestStoreDeadlock(t *testing.T) {
	s := newStore(t)

	myId := model.NewId()
	id := model.NewId()
	id2 := model.NewId()

	err := s.SetUser(&model.User{
		Id: myId,
	})
	require.NoError(t, err)

	err = s.SetUsers([]*model.User{
		{Id: id},
		{Id: id2},
	})
	require.NoError(t, err)

	doneChan := make(chan struct{})

	go func() {
		users, err := s.RandomUsers(2)
		require.NoError(t, err)
		require.Len(t, users, 2)
		doneChan <- struct{}{}
	}()

	go func() {
		err = s.SetCurrentTeam(nil)
		require.Error(t, err)
		doneChan <- struct{}{}
	}()

	doneCount := 0
outer:
	for {
		select {
		case <-doneChan:
			doneCount++
			if doneCount == 2 {
				break outer
			}
		case <-time.After(2 * time.Second):
			require.Fail(t, "deadlock occurred")
			break outer
		}
	}
	require.Equal(t, 2, doneCount)
}

func TestChannelStats(t *testing.T) {
	s := newStore(t)

	channelId := model.NewId()
	stats := model.ChannelStats{
		ChannelId: channelId,
	}

	t.Run("Set", func(t *testing.T) {
		err := s.SetChannelStats(channelId, &stats)
		require.NoError(t, err)
	})

	t.Run("Get", func(t *testing.T) {
		storedStats, err := s.ChannelStats(channelId)
		require.NoError(t, err)
		require.Equal(t, &stats, storedStats)
	})

	t.Run("Clear", func(t *testing.T) {
		s.Clear()

		storedStats, err := s.ChannelStats(channelId)
		require.NoError(t, err)
		require.Nil(t, storedStats)

		err = s.SetCurrentChannel(&model.Channel{Id: channelId})
		require.NoError(t, err)

		err = s.SetChannelStats(channelId, &stats)
		require.NoError(t, err)

		s.Clear()

		storedStats, err = s.ChannelStats(channelId)
		require.NoError(t, err)
		require.Equal(t, &stats, storedStats)
	})
}

func TestThreads(t *testing.T) {
	t.Run("SetThreads", func(t *testing.T) {
		s := newStore(t)
		id := model.NewId()
		thread := &store.ThreadResponseWrapped{
			ThreadResponse: model.ThreadResponse{
				PostId: id,
			},
		}
		err := s.SetThreads([]*store.ThreadResponseWrapped{thread})
		require.NoError(t, err)
		th, err := s.Thread(id)
		require.NoError(t, err)
		require.Equal(t, *thread, *th)
	})

	t.Run("SetThreadLastUpdateAt", func(t *testing.T) {
		s := newStore(t)
		id := model.NewId()
		thread := &store.ThreadResponseWrapped{
			ThreadResponse: model.ThreadResponse{
				PostId: id,
			},
		}
		err := s.SetThreads([]*store.ThreadResponseWrapped{thread})
		require.NoError(t, err)
		th, err := s.Thread(id)
		require.NoError(t, err)
		require.Equal(t, *thread, *th)

		require.NoError(t, s.SetThreadLastUpdateAt(id, 1234))
		th, err = s.Thread(id)
		require.NoError(t, err)
		require.Equal(t, int64(1234), *&th.LastUpdateAt)
	})

	t.Run("MarkAllThreadsInTeamAsRead", func(t *testing.T) {
		s := newStore(t)
		now := model.GetMillis()
		teamId1 := model.NewId()
		teamId2 := model.NewId()
		channelId1 := model.NewId()
		channelId2 := model.NewId()
		channel1 := &model.Channel{Id: channelId1, TeamId: teamId1}
		channel2 := &model.Channel{Id: channelId2, TeamId: teamId2}
		err := s.SetChannels([]*model.Channel{channel1, channel2})
		require.NoError(t, err)

		threadId1 := model.NewId()
		threadId2 := model.NewId()
		threadId3 := model.NewId()

		thread1 := &store.ThreadResponseWrapped{
			ThreadResponse: model.ThreadResponse{PostId: threadId1, Post: &model.Post{ChannelId: channelId1}, UnreadReplies: 1, UnreadMentions: 1},
		}
		thread2 := &store.ThreadResponseWrapped{
			ThreadResponse: model.ThreadResponse{PostId: threadId2, Post: &model.Post{ChannelId: channelId1}, UnreadReplies: 2, UnreadMentions: 2},
		}
		thread3 := &store.ThreadResponseWrapped{
			ThreadResponse: model.ThreadResponse{PostId: threadId3, Post: &model.Post{ChannelId: channelId2}, UnreadReplies: 3, UnreadMentions: 3},
		}

		err = s.SetThreads([]*store.ThreadResponseWrapped{thread1, thread2, thread3})
		require.NoError(t, err)

		err = s.MarkAllThreadsInTeamAsRead(teamId1)
		require.NoError(t, err)

		th1, err := s.Thread(threadId1)
		require.NoError(t, err)
		require.Equal(t, int64(0), th1.UnreadMentions)
		require.Equal(t, int64(0), th1.UnreadReplies)
		require.GreaterOrEqual(t, th1.LastViewedAt, now)

		th2, err := s.Thread(threadId2)
		require.NoError(t, err)
		require.Equal(t, int64(0), th2.UnreadMentions)
		require.Equal(t, int64(0), th2.UnreadReplies)
		require.GreaterOrEqual(t, th2.LastViewedAt, now)

		th3, err := s.Thread(threadId3)
		require.NoError(t, err)
		require.Equal(t, int64(3), th3.UnreadMentions)
		require.Equal(t, int64(3), th3.UnreadReplies)
		require.Equal(t, int64(0), th3.LastViewedAt)
	})

	t.Run("ThreadsSorted", func(t *testing.T) {
		s := newStore(t)
		threadId1 := model.NewId()
		threadId2 := model.NewId()
		threadId3 := model.NewId()
		epoch := model.GetMillis()
		thread1 := &store.ThreadResponseWrapped{
			ThreadResponse: model.ThreadResponse{
				PostId:         threadId1,
				UnreadReplies:  1,
				UnreadMentions: 1,
				LastReplyAt:    epoch,
			},
		}
		thread2 := &store.ThreadResponseWrapped{
			ThreadResponse: model.ThreadResponse{
				PostId:         threadId2,
				UnreadReplies:  0,
				UnreadMentions: 0,
				LastReplyAt:    epoch + 1000,
			},
		}
		thread3 := &store.ThreadResponseWrapped{
			ThreadResponse: model.ThreadResponse{
				PostId:         threadId3,
				UnreadReplies:  3,
				UnreadMentions: 3,
				LastReplyAt:    epoch + 2000,
			},
		}

		err := s.SetThreads([]*store.ThreadResponseWrapped{thread1, thread2, thread3})
		require.NoError(t, err)

		threads, err := s.ThreadsSorted(true, false)
		require.NoError(t, err)
		require.Len(t, threads, 2)
		require.Equal(t, threads[0].PostId, threadId3)
		require.Equal(t, threads[1].PostId, threadId1)

		threads, err = s.ThreadsSorted(false, true)
		require.NoError(t, err)
		require.Len(t, threads, 3)
		require.Equal(t, threads[0].PostId, threadId1)
		require.Equal(t, threads[1].PostId, threadId2)
		require.Equal(t, threads[2].PostId, threadId3)

	})
}

func TestPostsWithAckRequests(t *testing.T) {
	s := newStore(t)
	n := 10
	ackPosts := make([]string, n)

	for i := 0; i < n; i++ {
		p := &model.Post{
			Id:      model.NewId(),
			Message: "ack post",
			Metadata: &model.PostMetadata{
				Priority: &model.PostPriority{
					Priority:     model.NewPointer(model.PostPriorityUrgent),
					RequestedAck: model.NewPointer(true),
				},
			},
		}
		err := s.SetPost(p)
		require.NoError(t, err)
		ackPosts[i] = p.Id

		err = s.SetPost(&model.Post{
			Id:      model.NewId(),
			Message: "regular post",
		})
		require.NoError(t, err)
	}

	posts, err := s.PostsWithAckRequests()
	require.NoError(t, err)
	assert.ElementsMatch(t, ackPosts, posts)
}

func TestCPAValues(t *testing.T) {
	t.Run("SetCPAFields", func(t *testing.T) {
		s := newStore(t)

		err := s.SetCPAFields(nil)
		require.NoError(t, err)

		err = s.SetCPAFields([]*model.PropertyField{})
		require.NoError(t, err)

		err = s.SetCPAFields([]*model.PropertyField{
			{ID: "an id"},
		})
		require.NoError(t, err)
	})

	t.Run("GetCPAFields", func(t *testing.T) {
		s := newStore(t)

		expected := []*model.PropertyField{
			{ID: "an id"},
		}

		err := s.SetCPAFields(expected)
		require.NoError(t, err)

		actual := s.GetCPAFields()
		require.Equal(t, expected, actual)
	})

	t.Run("SetCPAValues", func(t *testing.T) {
		s := newStore(t)
		userID := model.NewId()

		err := s.SetCPAValues(userID, nil)
		require.NoError(t, err)

		err = s.SetCPAValues(userID, map[string]json.RawMessage{})
		require.NoError(t, err)

		err = s.SetCPAValues(userID, map[string]json.RawMessage{
			"field": json.RawMessage(`"Field Value"`),
		})
		require.NoError(t, err)
	})

	t.Run("GetCPAValues", func(t *testing.T) {
		s := newStore(t)
		userID := model.NewId()
		require.NoError(t, s.SetUser(&model.User{Id: userID}))

		expected := map[string]json.RawMessage{
			"field": json.RawMessage(`"Field Value"`),
		}

		err := s.SetCPAValues(userID, expected)
		require.NoError(t, err)

		actual := s.GetCPAValues(userID)
		require.Equal(t, expected, actual)
	})
}

func TestUsersIdsForPostsIds(t *testing.T) {
	s := newStore(t)
	require.NoError(t, s.SetPost(&model.Post{Id: "p1", UserId: "u1"}))
	require.NoError(t, s.SetPost(&model.Post{Id: "p2", UserId: "u2"}))
	require.NoError(t, s.SetPost(&model.Post{Id: "p3", UserId: "u1"}))

	ids, err := s.UsersIdsForPostsIds([]string{"p1", "p2", "p3", "missing"})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"u1", "u2"}, ids)

	ids, err = s.UsersIdsForPostsIds(nil)
	require.NoError(t, err)
	require.Empty(t, ids)
}

func TestSetReusesSlotOnReSet(t *testing.T) {
	config := &Config{}
	config.SetDefaults()
	config.MaxStoredPosts = 3
	config.MaxStoredUsers = 3
	config.MaxStoredStatuses = 3
	config.MaxStoredChannelMembers = 3
	config.MaxStoredThreads = 3
	s, err := New(config)
	require.NoError(t, err)

	ids := []string{"a", "b", "a", "a", "c"}

	t.Run("posts", func(t *testing.T) {
		for _, id := range ids {
			require.NoError(t, s.SetPost(&model.Post{Id: id}))
		}
		require.Equal(t, 3, s.posts.byId.len())
	})

	t.Run("users", func(t *testing.T) {
		for _, id := range ids {
			require.NoError(t, s.SetUsers([]*model.User{{Id: id}}))
		}
		require.Equal(t, 3, s.users.profiles.len())
	})

	t.Run("statuses", func(t *testing.T) {
		for _, id := range ids {
			require.NoError(t, s.SetStatus(id, &model.Status{UserId: id}))
		}
		require.Equal(t, 3, s.users.statuses.len())
	})

	t.Run("channel member", func(t *testing.T) {
		for _, id := range ids {
			require.NoError(t, s.SetChannelMember("ch", &model.ChannelMember{ChannelId: "ch", UserId: id}))
		}
		require.Len(t, s.channelMembersLocked("ch"), 3)
	})

	t.Run("channel members", func(t *testing.T) {
		s.Clear()
		for _, id := range ids {
			require.NoError(t, s.SetChannelMembers(model.ChannelMembers{{ChannelId: "ch", UserId: id}}))
		}
		require.Len(t, s.channelMembersLocked("ch"), 3)
	})

	t.Run("threads", func(t *testing.T) {
		for _, id := range ids {
			require.NoError(t, s.SetThread(&store.ThreadResponseWrapped{ThreadResponse: model.ThreadResponse{PostId: id}}))
		}
		require.Equal(t, 3, s.threads.byId.len())
	})
}

func TestReactionsBounds(t *testing.T) {
	config := &Config{}
	config.SetDefaults()
	config.MaxStoredReactions = 3
	s, err := New(config)
	require.NoError(t, err)

	t.Run("duplicates", func(t *testing.T) {
		r := &model.Reaction{UserId: "u", PostId: "p", EmojiName: "e"}
		require.NoError(t, s.SetReaction(r))
		require.NoError(t, s.SetReaction(r))
		rs, err := s.Reactions("p")
		require.NoError(t, err)
		require.Len(t, rs, 1)
	})

	t.Run("eviction from the middle of a list", func(t *testing.T) {
		s.Clear()
		for _, e := range []string{"1", "2", "3"} {
			require.NoError(t, s.SetReaction(&model.Reaction{UserId: "u", PostId: "p", EmojiName: e}))
		}
		// The oldest slot is evicted even though it is the first of the list.
		require.NoError(t, s.SetReaction(&model.Reaction{UserId: "u", PostId: "q", EmojiName: "4"}))
		rs, err := s.Reactions("p")
		require.NoError(t, err)
		require.Len(t, rs, 2)
		for _, r := range rs {
			require.NotEqual(t, "1", r.EmojiName)
		}
		rs, err = s.Reactions("q")
		require.NoError(t, err)
		require.Len(t, rs, 1)
	})
}

func TestFileInfoForPostNilMetadata(t *testing.T) {
	s := newStore(t)
	require.NoError(t, s.SetPost(&model.Post{Id: "p"}))
	files, err := s.FileInfoForPost("p")
	require.NoError(t, err)
	require.Empty(t, files)

	_, err = s.FileInfoForPost("missing")
	require.ErrorIs(t, err, ErrPostNotFound)
}

func TestGetCPAFieldsReturnsCopy(t *testing.T) {
	s := newStore(t)
	require.NoError(t, s.SetCPAFields([]*model.PropertyField{{ID: "a"}, {ID: "b"}}))
	fields := s.GetCPAFields()
	fields[0] = &model.PropertyField{ID: "changed"}
	require.Equal(t, "a", s.GetCPAFields()[0].ID)
}

func TestConfigNil(t *testing.T) {
	s := newStore(t)
	require.NotPanics(t, func() {
		require.Equal(t, model.Config{}, s.Config())
	})
}

func TestConfigIsValidReactions(t *testing.T) {
	config := &Config{}
	config.SetDefaults()
	require.NoError(t, config.IsValid())
	config.MaxStoredReactions = 0
	require.Error(t, config.IsValid())
}

// callMethod calls the method with non-nil zero value arguments, so that it
// can be called without knowing its semantics.
func callMethod(s *MemStore, m reflect.Method) {
	mt := m.Type
	args := []reflect.Value{reflect.ValueOf(s)}
	for i := 1; i < mt.NumIn(); i++ {
		if mt.IsVariadic() && i == mt.NumIn()-1 {
			break
		}
		in := mt.In(i)
		switch in.Kind() {
		case reflect.Ptr:
			args = append(args, reflect.New(in.Elem()))
		case reflect.Map:
			args = append(args, reflect.MakeMap(in))
		case reflect.Slice:
			args = append(args, reflect.MakeSlice(in, 0, 0))
		default:
			args = append(args, reflect.Zero(in))
		}
	}
	m.Func.Call(args)
}

// exportedMethods returns every exported method of the store.
func exportedMethods(s *MemStore) []reflect.Method {
	t := reflect.TypeOf(s)
	methods := make([]reflect.Method, 0, t.NumMethod())
	for i := 0; i < t.NumMethod(); i++ {
		methods = append(methods, t.Method(i))
	}
	return methods
}

func TestStoreDeadlockAllMethods(t *testing.T) {
	s := newStore(t)
	require.NoError(t, s.SetUser(&model.User{Id: model.NewId()}))

	methods := exportedMethods(s)
	require.Greater(t, len(methods), 100)

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			id := fmt.Sprintf("%d", i)
			s.Dispatch(store.Action{Type: store.PostsReceivedPost, Data: &model.Post{Id: id, ChannelId: "ch"}})
			s.Dispatch(store.Action{Type: store.UsersReceivedProfile, Data: &model.User{Id: id}})
		}
	}()

	for _, m := range methods {
		done := make(chan struct{})
		go func() {
			defer close(done)
			callMethod(s, m)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			require.Failf(t, "deadlock occurred", "method %s did not return", m.Name)
		}
	}
	close(stop)
	wg.Wait()
}

func TestStoreRaceStress(t *testing.T) {
	cfg := &Config{
		MaxStoredPosts:          50,
		MaxStoredUsers:          40,
		MaxStoredChannelMembers: 30,
		MaxStoredStatuses:       20,
		MaxStoredThreads:        10,
		MaxStoredReactions:      15,
		TrackPostOrder:          true,
	}
	s, err := New(cfg)
	require.NoError(t, err)
	require.NoError(t, s.SetUser(&model.User{Id: model.NewId()}))

	var wg sync.WaitGroup
	// Every exported method, called with zero value arguments.
	for _, m := range exportedMethods(s) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				callMethod(s, m)
			}
		}()
	}
	// Typed calls and actions with real data, running with Clear and selectors.
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				id := fmt.Sprintf("%d-%d", w, i)
				s.Dispatch(store.Action{Type: store.PostsReceivedPost, Data: &model.Post{Id: id, ChannelId: "ch", RootId: "root"}})
				s.ReceivedProfile(&model.User{Id: id})
				s.ReceivedStatuses(map[string]string{id: model.StatusOnline})
				s.ReceivedReaction(&model.Reaction{PostId: id, UserId: id, EmojiName: "smile"})
				s.ReceivedFilesForPost(id, []*model.FileInfo{{Id: id}})
				s.BatchActions(
					store.Action{Type: store.PostsReceivedPost, Data: &model.Post{Id: id + "b", ChannelId: "ch"}},
					store.Action{Type: store.UsersReceivedProfile, Data: &model.User{Id: id + "b"}},
				)
				s.PostIdsInChannel("ch")
				s.UserIds()
				if i%100 == 0 {
					s.Clear()
				}
			}
		}()
	}
	wg.Wait()

	s.lock.RLock()
	defer s.lock.RUnlock()
	require.LessOrEqual(t, s.posts.byId.len(), cfg.MaxStoredPosts)
	require.LessOrEqual(t, s.users.profiles.len(), cfg.MaxStoredUsers)
	require.LessOrEqual(t, s.users.statuses.len(), cfg.MaxStoredStatuses)
	require.LessOrEqual(t, s.reactions.byKey.len(), cfg.MaxStoredReactions)
	require.LessOrEqual(t, s.threads.byId.len(), cfg.MaxStoredThreads)
	require.LessOrEqual(t, s.channels.members.len(), cfg.MaxStoredChannelMembers)
}

// TestMemoryBoundsEvictionCoupling checks that what hangs from a post or a
// user is dropped with it, so that the secondary maps are bounded too.
func TestMemoryBoundsEvictionCoupling(t *testing.T) {
	const events = 100000

	cfg := &Config{
		MaxStoredPosts:          50,
		MaxStoredUsers:          40,
		MaxStoredChannelMembers: 30,
		MaxStoredStatuses:       20,
		MaxStoredThreads:        10,
		MaxStoredReactions:      15,
		TrackPostOrder:          true,
	}
	s, err := New(cfg)
	require.NoError(t, err)
	require.NoError(t, s.SetUser(&model.User{Id: "me"}))

	for i := 0; i < events; i++ {
		id := fmt.Sprintf("%d", i)
		s.ReceivedNewPost(&model.Post{Id: id, ChannelId: fmt.Sprintf("ch%d", i%5)})
		s.ReceivedPost(&model.Post{Id: id + "r", ChannelId: "ch0", RootId: id})
		s.ReceivedReaction(&model.Reaction{PostId: id, UserId: "u", EmojiName: "smile"})
		s.ReceivedFilesForPost(id, []*model.FileInfo{{Id: id}})
		s.ReceivedProfile(&model.User{Id: id})
		s.ReceivedCPAValues(id, map[string]json.RawMessage{"f": json.RawMessage(`"v"`)})
		require.NoError(t, s.SetProfileImage(id, i))
	}

	s.lock.RLock()
	defer s.lock.RUnlock()

	require.Equal(t, cfg.MaxStoredPosts, s.posts.byId.len())
	require.Equal(t, cfg.MaxStoredUsers, s.users.profiles.len())

	total := func(m map[string][]string) (n int) {
		for _, v := range m {
			n += len(v)
		}
		return n
	}
	require.LessOrEqual(t, total(s.posts.inChannel), cfg.MaxStoredPosts)
	require.LessOrEqual(t, total(s.posts.inThread), cfg.MaxStoredPosts)

	// Everything keyed by post must belong to a stored post.
	for postId := range s.filesEmojis.filesByPost {
		_, ok := s.posts.byId.get(postId)
		require.True(t, ok, "files of evicted post %s", postId)
	}
	for postId := range s.reactions.byPost {
		_, ok := s.posts.byId.get(postId)
		require.True(t, ok, "reactions of evicted post %s", postId)
	}
	for _, list := range s.posts.inChannel {
		for _, postId := range list {
			_, ok := s.posts.byId.get(postId)
			require.True(t, ok, "order id of evicted post %s", postId)
		}
	}

	// Everything keyed by user must belong to a stored user.
	for userId := range s.users.cpaValues {
		_, ok := s.users.profiles.get(userId)
		require.True(t, ok, "CPA values of evicted user %s", userId)
	}
	for userId := range s.users.profileImages {
		_, ok := s.users.profiles.get(userId)
		require.True(t, ok, "profile image of evicted user %s", userId)
	}
}
