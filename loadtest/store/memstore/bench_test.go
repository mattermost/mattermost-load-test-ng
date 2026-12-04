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

const (
	benchChannels        = 100
	benchPostsPerChannel = 200
	benchUsers           = 1000
)

// newSizedStore returns an empty store with limits large enough to hold every
// entity the benchmarks create, so nothing is evicted.
func newSizedStore(b *testing.B) *MemStore {
	b.Helper()
	cfg := &Config{}
	cfg.SetDefaults()
	cfg.MaxStoredPosts = benchChannels * benchPostsPerChannel * 2
	cfg.MaxStoredUsers = benchUsers * 2
	cfg.MaxStoredStatuses = benchUsers * 2
	s, err := New(cfg)
	require.NoError(b, err)
	return s
}

// newBenchStore returns a store populated with a team, a user, channels and
// posts, using only the current store API so the benchmarks can run against
// any version of the store.
func newBenchStore(b *testing.B) (*MemStore, []string) {
	b.Helper()
	s := newSizedStore(b)

	user := &model.User{Id: model.NewId()}
	require.NoError(b, s.SetUser(user))
	require.NoError(b, s.SetTeams([]*model.Team{{Id: "team"}}))

	channels := make([]*model.Channel, benchChannels)
	channelIds := make([]string, benchChannels)
	members := make(model.ChannelMembers, 0, benchChannels/2)
	for i := range channels {
		id := model.NewId()
		channelIds[i] = id
		channels[i] = &model.Channel{Id: id, TeamId: "team", Type: model.ChannelTypeOpen}
		if i%2 == 0 {
			members = append(members, model.ChannelMember{ChannelId: id, UserId: user.Id})
		}
	}
	require.NoError(b, s.SetChannels(channels))
	require.NoError(b, s.SetChannelMembers(members))

	for _, id := range channelIds {
		for j := 0; j < benchPostsPerChannel; j++ {
			require.NoError(b, s.SetPost(&model.Post{
				Id:        model.NewId(),
				ChannelId: id,
				UserId:    user.Id,
				Message:   "benchmark message",
			}))
		}
	}
	return s, channelIds
}

func BenchmarkSetPost(b *testing.B) {
	s, channelIds := newBenchStore(b)
	posts := make([]*model.Post, 1024)
	for i := range posts {
		posts[i] = &model.Post{
			Id:        model.NewId(),
			ChannelId: channelIds[i%len(channelIds)],
			Message:   "benchmark message",
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		require.NoError(b, s.SetPost(posts[i%len(posts)]))
	}
}

func BenchmarkSetUsers(b *testing.B) {
	s := newSizedStore(b)
	users := make([]*model.User, benchUsers)
	for i := range users {
		users[i] = &model.User{Id: model.NewId(), Username: fmt.Sprintf("user-%d", i)}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		require.NoError(b, s.SetUsers(users))
	}
}

// BenchmarkSetStatus simulates a status storm: many users changing status.
func BenchmarkSetStatus(b *testing.B) {
	s := newSizedStore(b)
	statuses := make([]*model.Status, benchUsers)
	for i := range statuses {
		statuses[i] = &model.Status{UserId: model.NewId(), Status: model.StatusOnline}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		st := statuses[i%len(statuses)]
		require.NoError(b, s.SetStatus(st.UserId, st))
	}
}

func BenchmarkRandomPostForChannel(b *testing.B) {
	s, channelIds := newBenchStore(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := s.RandomPostForChannel(channelIds[i%len(channelIds)])
		require.NoError(b, err)
	}
}

func BenchmarkRandomChannel(b *testing.B) {
	s, _ := newBenchStore(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := s.RandomChannel("team", store.SelectMemberOf|store.SelectNotMemberOf)
		require.NoError(b, err)
	}
}

func BenchmarkChannelPosts(b *testing.B) {
	s, channelIds := newBenchStore(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := s.ChannelPosts(channelIds[i%len(channelIds)])
		require.NoError(b, err)
	}
}

func BenchmarkChannelMembers(b *testing.B) {
	s, channelIds := newBenchStore(b)
	members := make(model.ChannelMembers, 0, 50)
	for i := 0; i < 50; i++ {
		members = append(members, model.ChannelMember{ChannelId: channelIds[0], UserId: model.NewId()})
	}
	require.NoError(b, s.SetChannelMembers(members))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := s.ChannelMembers(channelIds[0])
		require.NoError(b, err)
	}
}

func BenchmarkRandomChannelMember(b *testing.B) {
	s, channelIds := newBenchStore(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := s.RandomChannelMember(channelIds[0])
		require.NoError(b, err)
	}
}
