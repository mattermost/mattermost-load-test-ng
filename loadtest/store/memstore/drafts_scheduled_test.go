// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

import (
	"testing"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/stretchr/testify/require"
)

func newScheduledPost(id, channelId, rootId string) *model.ScheduledPost {
	return &model.ScheduledPost{Id: id, Draft: model.Draft{ChannelId: channelId, RootId: rootId}}
}

func TestReducer_UPSERT_USER_DRAFT(t *testing.T) {
	s := newStore(t)

	s.Dispatch(store.Action{Type: store.DraftsUpsertUserDraft, Data: &store.DraftUpserted{
		TeamId: "team", Draft: &model.Draft{ChannelId: "c", Message: "v1", UpdateAt: 10},
	}})
	d, ok := s.Draft("team", "c", "")
	require.True(t, ok)
	require.Equal(t, "v1", d.Message)

	// A newer draft wins, an older one is ignored, an equal one replaces.
	s.UpsertUserDraft("team", &model.Draft{ChannelId: "c", Message: "v2", UpdateAt: 20})
	s.UpsertUserDraft("team", &model.Draft{ChannelId: "c", Message: "stale", UpdateAt: 15})
	d, _ = s.Draft("team", "c", "")
	require.Equal(t, "v2", d.Message)
	s.UpsertUserDraft("team", &model.Draft{ChannelId: "c", Message: "v3", UpdateAt: 20})
	d, _ = s.Draft("team", "c", "")
	require.Equal(t, "v3", d.Message)

	// Channel and thread drafts do not collide.
	s.UpsertUserDraft("team", &model.Draft{ChannelId: "c", RootId: "r", Message: "thread"})
	d, _ = s.Draft("team", "c", "r")
	require.Equal(t, "thread", d.Message)
	d, _ = s.Draft("team", "c", "")
	require.Equal(t, "v3", d.Message)

	// Selectors return copies.
	d.Message = "changed"
	d, _ = s.Draft("team", "c", "")
	require.Equal(t, "v3", d.Message)

	s.UpsertUserDraft("team", nil)
	s.Dispatch(store.Action{Type: store.DraftsUpsertUserDraft, Data: 1})
	require.Len(t, s.draftsScheduled.drafts["team"], 2)
}

func TestReducer_DELETE_USER_DRAFT(t *testing.T) {
	s := newStore(t)
	s.UpsertUserDraft("team", &model.Draft{ChannelId: "c"})
	s.UpsertUserDraft("team", &model.Draft{ChannelId: "c", RootId: "r"})

	s.Dispatch(store.Action{Type: store.DraftsDeleteUserDraft, Data: &store.DraftDeleted{TeamId: "team", ChannelId: "c", RootId: "r"}})
	_, ok := s.Draft("team", "c", "r")
	require.False(t, ok)
	_, ok = s.Draft("team", "c", "")
	require.True(t, ok)

	s.DeleteUserDraft("team", "c", "")
	require.Empty(t, s.draftsScheduled.drafts)
	// Deleting what is not there is fine.
	s.DeleteUserDraft("team", "c", "")
}

func TestDraftsWrapperEquivalence(t *testing.T) {
	drafts := func() []*model.Draft {
		return []*model.Draft{
			{UserId: "u", ChannelId: "c1", Message: "a"},
			{UserId: "u", ChannelId: "c2", RootId: "r", Message: "b"},
		}
	}

	old := newStore(t)
	require.NoError(t, old.SetUser(&model.User{Id: "u"}))
	require.NoError(t, old.SetDrafts("team", drafts()))
	require.NoError(t, old.SetDraft("team", "c3", &model.Draft{UserId: "u", ChannelId: "c3"}))
	require.NoError(t, old.DeleteDraft("team", "c1", ""))

	reduced := newStore(t)
	require.NoError(t, reduced.SetUser(&model.User{Id: "u"}))
	for _, d := range drafts() {
		reduced.Dispatch(store.Action{Type: store.DraftsUpsertUserDraft, Data: &store.DraftUpserted{TeamId: "team", Draft: d}})
	}
	reduced.Dispatch(store.Action{Type: store.DraftsUpsertUserDraft, Data: &store.DraftUpserted{TeamId: "team", Draft: &model.Draft{UserId: "u", ChannelId: "c3"}}})
	reduced.Dispatch(store.Action{Type: store.DraftsDeleteUserDraft, Data: &store.DraftDeleted{TeamId: "team", ChannelId: "c1"}})

	for _, ids := range [][2]string{{"c1", ""}, {"c2", "r"}, {"c3", ""}} {
		a, aok := old.Draft("team", ids[0], ids[1])
		b, bok := reduced.Draft("team", ids[0], ids[1])
		require.Equal(t, aok, bok, ids)
		require.Equal(t, a, b, ids)
	}
	_, ok := old.Draft("team", "c1", "")
	require.False(t, ok)
	_, err := reduced.RandomDraftForTeam("team")
	require.NoError(t, err)

	// SetDrafts replaces the drafts of the team.
	require.NoError(t, old.SetDrafts("team", nil))
	_, err = old.RandomDraftForTeam("team")
	require.ErrorIs(t, err, ErrDraftNotFound)
}

func TestReducer_SCHEDULED_POSTS_RECEIVED(t *testing.T) {
	s := newStore(t)

	s.Dispatch(store.Action{Type: store.ScheduledPostsScheduledPostsReceived, Data: &store.ScheduledPostsReceived{
		ScheduledPostsByTeamId: map[string][]*model.ScheduledPost{
			"team1": {newScheduledPost("a", "c1", ""), newScheduledPost("b", "c1", "r")},
			"team2": {newScheduledPost("c", "c2", "")},
		},
	}})
	require.Len(t, s.ScheduledPostsInTeam("team1"), 2)
	require.Len(t, s.ScheduledPostsInTeam("team2"), 1)
	require.Len(t, s.ScheduledPostsForChannelOrThread("r"), 1)

	// A team in the payload is replaced, the others are kept.
	s.ScheduledPostsReceived(map[string][]*model.ScheduledPost{"team1": {newScheduledPost("d", "c1", "")}}, false)
	require.Len(t, s.ScheduledPostsInTeam("team1"), 1)
	require.Equal(t, "d", s.ScheduledPostsInTeam("team1")[0].Id)
	require.Len(t, s.ScheduledPostsInTeam("team2"), 1)

	// Duplicated ids are stored once.
	s.ScheduledPostsReceived(map[string][]*model.ScheduledPost{"team1": {newScheduledPost("d", "c1", ""), newScheduledPost("d", "c1", "")}}, false)
	require.Len(t, s.ScheduledPostsInTeam("team1"), 1)

	// Prune drops the other teams.
	s.ScheduledPostsReceived(map[string][]*model.ScheduledPost{"team3": {newScheduledPost("e", "c3", "")}}, true)
	require.Empty(t, s.ScheduledPostsInTeam("team1"))
	require.Len(t, s.ScheduledPostsInTeam("team3"), 1)
}

func TestReducer_SCHEDULED_POST_RECEIVED_AND_UPDATED(t *testing.T) {
	for _, typ := range []store.ActionType{store.ScheduledPostsSingleScheduledPostReceived, store.ScheduledPostsScheduledPostUpdated} {
		t.Run(typ, func(t *testing.T) {
			s := newStore(t)
			sp := newScheduledPost("a", "c1", "")
			sp.Message = "v1"
			s.Dispatch(store.Action{Type: typ, Data: &store.ScheduledPostReceived{TeamId: "team", ScheduledPost: sp}})
			require.Len(t, s.ScheduledPostsInTeam("team"), 1)

			// Same id: replaced, not duplicated (and not a silent no-op for an unknown id).
			upd := newScheduledPost("a", "c1", "")
			upd.Message = "v2"
			s.Dispatch(store.Action{Type: typ, Data: &store.ScheduledPostReceived{TeamId: "team", ScheduledPost: upd}})
			got := s.ScheduledPostsForChannelOrThread("c1")
			require.Len(t, got, 1)
			require.Equal(t, "v2", got[0].Message)

			s.Dispatch(store.Action{Type: typ, Data: &store.ScheduledPostReceived{TeamId: "team", ScheduledPost: newScheduledPost("b", "c1", "")}})
			require.Len(t, s.ScheduledPostsForChannelOrThread("c1"), 2)

			// A post without a team is a DM/GM one.
			s.Dispatch(store.Action{Type: typ, Data: &store.ScheduledPostReceived{ScheduledPost: newScheduledPost("dm", "dmch", "")}})
			require.Len(t, s.ScheduledPostsInTeam(""), 1)
			require.Len(t, s.ScheduledPostsInTeam(directChannelsTeamId), 1)
		})
	}
}

func TestReducer_SCHEDULED_POST_DELETED(t *testing.T) {
	s := newStore(t)
	s.SingleScheduledPostReceived("team", newScheduledPost("a", "c1", ""))
	s.SingleScheduledPostReceived("team", newScheduledPost("b", "c1", ""))
	s.SingleScheduledPostReceived("team", newScheduledPost("c", "c2", "r"))

	s.Dispatch(store.Action{Type: store.ScheduledPostsScheduledPostDeleted, Data: &store.ScheduledPostDeleted{ScheduledPost: newScheduledPost("a", "c1", "")}})
	require.Len(t, s.ScheduledPostsForChannelOrThread("c1"), 1)

	// Unknown ids are ignored.
	s.ScheduledPostDeleted(newScheduledPost("zzz", "c1", ""))
	require.Len(t, s.ScheduledPostsForChannelOrThread("c1"), 1)

	s.ScheduledPostDeleted(newScheduledPost("b", "c1", ""))
	s.ScheduledPostDeleted(newScheduledPost("c", "c2", "r"))
	// Empty buckets are dropped, so the random pick has nothing left to trip on.
	require.Empty(t, s.draftsScheduled.scheduledPosts)
	_, err := s.GetRandomScheduledPost()
	require.ErrorIs(t, err, ErrScheduledPostStoreEmpty)
}

func TestScheduledPostsWrapperEquivalence(t *testing.T) {
	old := newStore(t)
	require.NoError(t, old.SetScheduledPost("team", newScheduledPost("a", "c1", "")))
	require.NoError(t, old.SetScheduledPost("team", newScheduledPost("b", "c1", "")))
	upd := newScheduledPost("a", "c1", "")
	upd.Message = "new"
	old.UpdateScheduledPost("team", upd)
	old.DeleteScheduledPost(newScheduledPost("b", "c1", ""))

	reduced := newStore(t)
	for _, p := range []*model.ScheduledPost{newScheduledPost("a", "c1", ""), newScheduledPost("b", "c1", "")} {
		reduced.Dispatch(store.Action{Type: store.ScheduledPostsSingleScheduledPostReceived, Data: &store.ScheduledPostReceived{TeamId: "team", ScheduledPost: p}})
	}
	reduced.Dispatch(store.Action{Type: store.ScheduledPostsScheduledPostUpdated, Data: &store.ScheduledPostReceived{TeamId: "team", ScheduledPost: upd}})
	reduced.Dispatch(store.Action{Type: store.ScheduledPostsScheduledPostDeleted, Data: &store.ScheduledPostDeleted{ScheduledPost: newScheduledPost("b", "c1", "")}})

	require.Equal(t, old.ScheduledPostsInTeam("team"), reduced.ScheduledPostsInTeam("team"))
	require.Len(t, old.ScheduledPostsInTeam("team"), 1)

	require.ErrorContains(t, old.SetScheduledPost("team", nil), "nil")
	p, err := old.GetRandomScheduledPost()
	require.NoError(t, err)
	require.Equal(t, "a", p.Id)
}

func TestReducer_LOGOUT_SUCCESS_DraftsScheduled(t *testing.T) {
	s := newStore(t)
	s.UpsertUserDraft("team", &model.Draft{ChannelId: "c"})
	s.SingleScheduledPostReceived("team", newScheduledPost("a", "c1", ""))
	s.Dispatch(store.Action{Type: store.UsersLogoutSuccess})
	require.Empty(t, s.draftsScheduled.drafts)
	require.Empty(t, s.draftsScheduled.scheduledPosts)
}
