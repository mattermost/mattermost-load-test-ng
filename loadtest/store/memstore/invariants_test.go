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

// TestMemoryBounds applies far more events than the configured limits and
// checks that every bounded container stays within its capacity.
func TestMemoryBounds(t *testing.T) {
	const events = 100000

	cfg := &Config{
		MaxStoredPosts:          50,
		MaxStoredUsers:          40,
		MaxStoredChannelMembers: 30,
		MaxStoredStatuses:       20,
		MaxStoredThreads:        10,
		MaxStoredReactions:      15,
	}
	s, err := New(cfg)
	require.NoError(t, err)

	for i := 0; i < events; i++ {
		id := fmt.Sprintf("%d", i)
		require.NoError(t, s.SetPost(&model.Post{Id: id, ChannelId: "ch"}))
		require.NoError(t, s.SetUsers([]*model.User{{Id: id}}))
		require.NoError(t, s.SetStatus(id, &model.Status{UserId: id}))
		require.NoError(t, s.SetChannelMember("ch", &model.ChannelMember{ChannelId: "ch", UserId: id}))
		require.NoError(t, s.SetThread(&store.ThreadResponseWrapped{ThreadResponse: model.ThreadResponse{PostId: id}}))
		require.NoError(t, s.SetReaction(&model.Reaction{PostId: fmt.Sprintf("%d", i%7), UserId: id, EmojiName: "smile"}))
	}

	s.lock.RLock()
	defer s.lock.RUnlock()
	require.Equal(t, cfg.MaxStoredPosts, s.posts.byId.len())
	require.Equal(t, cfg.MaxStoredUsers, s.users.profiles.len())
	require.Equal(t, cfg.MaxStoredStatuses, s.users.statuses.len())
	require.Equal(t, cfg.MaxStoredChannelMembers, s.channels.members.len())
	require.Equal(t, cfg.MaxStoredThreads, s.threads.byId.len())
	require.Equal(t, cfg.MaxStoredReactions, s.reactions.byKey.len())

	// The per-post index of reactions must agree with the ring.
	var indexed int
	for _, keys := range s.reactions.byPost {
		indexed += len(keys)
	}
	require.Equal(t, cfg.MaxStoredReactions, indexed)
}
