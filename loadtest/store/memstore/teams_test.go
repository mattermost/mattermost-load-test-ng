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

func newTeamsStore(t *testing.T) *MemStore {
	t.Helper()
	s := newStore(t)
	require.NoError(t, s.SetUser(&model.User{Id: "me"}))
	return s
}

func TestReducer_SELECT_TEAM(t *testing.T) {
	s := newTeamsStore(t)
	s.Dispatch(store.Action{Type: store.TeamsReceivedTeam, Data: &model.Team{Id: "t1", DisplayName: "One"}})

	s.Dispatch(store.Action{Type: store.TeamsSelectTeam, Data: "t1"})
	require.Equal(t, "t1", s.CurrentTeamId())
	cur, err := s.CurrentTeam()
	require.NoError(t, err)
	require.Equal(t, "One", cur.DisplayName)

	// The current team resolves through the stored teams.
	s.ReceivedTeam(&model.Team{Id: "t1", DisplayName: "Renamed"})
	cur, _ = s.CurrentTeam()
	require.Equal(t, "Renamed", cur.DisplayName)

	// An unknown team is selected by id only.
	s.SelectTeam("unknown")
	cur, _ = s.CurrentTeam()
	require.Equal(t, "unknown", cur.Id)

	s.SelectTeam("")
	cur, _ = s.CurrentTeam()
	require.Nil(t, cur)
	require.Equal(t, "", s.CurrentTeamId())
}

func TestCurrentTeamSurvivesClear(t *testing.T) {
	s := newTeamsStore(t)
	s.ReceivedTeam(&model.Team{Id: "t1", DisplayName: "One"})
	s.SelectTeam("t1")
	s.Clear()
	cur, err := s.CurrentTeam()
	require.NoError(t, err)
	require.NotNil(t, cur)
	require.Equal(t, "t1", cur.Id)
	_, ok := s.TeamById("t1")
	require.False(t, ok)
}

func TestReducer_RECEIVED_TEAM(t *testing.T) {
	s := newTeamsStore(t)
	in := &model.Team{Id: "t1", DisplayName: "One"}
	s.Dispatch(store.Action{Type: store.TeamsReceivedTeam, Data: in})
	in.DisplayName = "mutated"
	got, ok := s.TeamById("t1")
	require.True(t, ok)
	require.Equal(t, "One", got.DisplayName, "the store keeps its own copy")

	// Idempotent.
	s.Dispatch(store.Action{Type: store.TeamsReceivedTeam, Data: &model.Team{Id: "t1", DisplayName: "One"}})
	teams, _ := s.Teams()
	require.Len(t, teams, 1)

	// Wrong payloads are ignored.
	s.Dispatch(store.Action{Type: store.TeamsReceivedTeam, Data: "nope"})
	s.Dispatch(store.Action{Type: store.TeamsReceivedTeam, Data: (*model.Team)(nil)})
	teams, _ = s.Teams()
	require.Len(t, teams, 1)
}

func TestReducer_RECEIVED_TEAMS_LIST(t *testing.T) {
	s := newTeamsStore(t)
	s.ReceivedTeamsList([]*model.Team{{Id: "t1"}, {Id: "t2"}})
	s.Dispatch(store.Action{Type: store.TeamsReceivedTeamsList, Data: []*model.Team{{Id: "t3"}, {Id: "t2", DisplayName: "Two"}}})

	teams, _ := s.Teams()
	require.Len(t, teams, 3, "merge, not replace")
	got, _ := s.TeamById("t2")
	require.Equal(t, "Two", got.DisplayName)

	// A deleted team drops my membership of it.
	s.ReceivedMyTeamMembers([]*model.TeamMember{{TeamId: "t1", UserId: "me"}, {TeamId: "t2", UserId: "me"}})
	s.ReceivedTeamsList([]*model.Team{{Id: "t1", DeleteAt: 5}})
	_, ok := s.MyTeamMember("t1")
	require.False(t, ok)
	_, ok = s.MyTeamMember("t2")
	require.True(t, ok)
}

func TestReducer_RECEIVED_TEAM_DELETED(t *testing.T) {
	s := newTeamsStore(t)
	s.ReceivedTeam(&model.Team{Id: "t1"})
	s.ReceivedMyTeamMember(&model.TeamMember{TeamId: "t1", UserId: "me"})
	s.ReceivedMemberInTeam(&model.TeamMember{TeamId: "t1", UserId: "u2"})

	s.Dispatch(store.Action{Type: store.TeamsReceivedTeamDeleted, Data: &model.Team{Id: "t1"}})
	_, ok := s.TeamById("t1")
	require.False(t, ok)
	_, ok = s.MyTeamMember("t1")
	require.False(t, ok)
	require.False(t, s.IsTeamMember("t1", "u2"))

	// Deleting an unknown team is a no-op.
	s.ReceivedTeamDeleted("nope")
}

func TestReducer_RECEIVED_TEAM_UNARCHIVED(t *testing.T) {
	s := newTeamsStore(t)
	s.ReceivedTeam(&model.Team{Id: "t1", DeleteAt: 9})
	s.Dispatch(store.Action{Type: store.TeamsReceivedTeamUnarchived, Data: &model.Team{Id: "t1"}})
	got, ok := s.TeamById("t1")
	require.True(t, ok)
	require.Zero(t, got.DeleteAt)
}

func TestReducer_RECEIVED_MY_TEAM_MEMBERS(t *testing.T) {
	s := newTeamsStore(t)
	s.Dispatch(store.Action{Type: store.TeamsReceivedMyTeamMembers, Data: []*model.TeamMember{
		{TeamId: "t1", UserId: "me", Roles: "a"},
		{TeamId: "t2", UserId: "me"},
		{TeamId: "t3", UserId: "me", DeleteAt: 3},
	}})
	_, ok := s.MyTeamMember("t1")
	require.True(t, ok)
	_, ok = s.MyTeamMember("t3")
	require.False(t, ok, "deleted members are dropped")

	// Replace, not merge.
	s.ReceivedMyTeamMembers([]*model.TeamMember{{TeamId: "t2", UserId: "me"}})
	_, ok = s.MyTeamMember("t1")
	require.False(t, ok)
	_, ok = s.MyTeamMember("t2")
	require.True(t, ok)
}

func TestReducer_RECEIVED_MY_TEAM_MEMBER(t *testing.T) {
	s := newTeamsStore(t)
	s.Dispatch(store.Action{Type: store.TeamsReceivedMyTeamMember, Data: &model.TeamMember{TeamId: "t1", UserId: "me", Roles: "r"}})
	m, ok := s.MyTeamMember("t1")
	require.True(t, ok)
	require.Equal(t, "r", m.Roles)

	// A deleted member is not stored and does not remove the existing one.
	s.ReceivedMyTeamMember(&model.TeamMember{TeamId: "t1", UserId: "me", DeleteAt: 1})
	m, ok = s.MyTeamMember("t1")
	require.True(t, ok)
	require.Equal(t, "r", m.Roles)
}

func TestReducer_RECEIVED_TEAM_MEMBERS(t *testing.T) {
	s := newTeamsStore(t)
	batch := []*model.TeamMember{{TeamId: "t1", UserId: "u1"}, {TeamId: "t2", UserId: "u2"}}
	s.Dispatch(store.Action{Type: store.TeamsReceivedTeamMembers, Data: batch})
	require.True(t, s.IsTeamMember("t1", "u1"))
	require.True(t, s.IsTeamMember("t2", "u2"))

	// RECEIVED_MEMBERS_IN_TEAM merges as well, and members are idempotent.
	s.Dispatch(store.Action{Type: store.TeamsReceivedMembersInTeam, Data: []*model.TeamMember{{TeamId: "t1", UserId: "u3"}, {TeamId: "t1", UserId: "u1", Roles: "x"}}})
	require.True(t, s.IsTeamMember("t1", "u1"))
	require.True(t, s.IsTeamMember("t1", "u3"))
	tm, err := s.TeamMember("t1", "u1")
	require.NoError(t, err)
	require.Equal(t, "x", tm.Roles)

	// The members of the team are separate from my membership.
	_, ok := s.MyTeamMember("t1")
	require.False(t, ok)
}

func TestReducer_RECEIVED_MEMBER_IN_TEAM_and_REMOVE_MEMBER_FROM_TEAM(t *testing.T) {
	s := newTeamsStore(t)
	s.Dispatch(store.Action{Type: store.TeamsReceivedMemberInTeam, Data: &model.TeamMember{TeamId: "t1", UserId: "u1"}})
	require.True(t, s.IsTeamMember("t1", "u1"))

	s.Dispatch(store.Action{Type: store.TeamsRemoveMemberFromTeam, Data: &model.TeamMember{TeamId: "t1", UserId: "u1"}})
	require.False(t, s.IsTeamMember("t1", "u1"))

	// Removing from an unknown team is a no-op.
	s.RemoveMemberFromTeam("nope", "u1")
}

func TestReducer_LEAVE_TEAM(t *testing.T) {
	s := newTeamsStore(t)
	s.ReceivedTeam(&model.Team{Id: "t1"})
	s.ReceivedMyTeamMembers([]*model.TeamMember{{TeamId: "t1", UserId: "me"}})
	s.Dispatch(store.Action{Type: store.TeamsLeaveTeam, Data: &model.Team{Id: "t1"}})

	_, ok := s.MyTeamMember("t1")
	require.False(t, ok)
	require.Empty(t, s.MyTeams())
	// The team itself is still known, like in the webapp.
	_, ok = s.TeamById("t1")
	require.True(t, ok)
}

func TestMyTeams(t *testing.T) {
	s := newTeamsStore(t)
	s.ReceivedTeamsList([]*model.Team{{Id: "b", DisplayName: "B"}, {Id: "a", DisplayName: "A"}, {Id: "c", DisplayName: "C"}})
	s.ReceivedMyTeamMembers([]*model.TeamMember{{TeamId: "b", UserId: "me"}, {TeamId: "a", UserId: "me"}})
	teams := s.MyTeams()
	require.Len(t, teams, 2)
	require.Equal(t, "a", teams[0].Id)
	require.Equal(t, "b", teams[1].Id)
}

func TestMyTeamMemberLegacyFallback(t *testing.T) {
	s := newTeamsStore(t)
	// The legacy setter of my own membership is visible in the new selector...
	require.NoError(t, s.SetTeamMember("t1", &model.TeamMember{TeamId: "t1", UserId: "me"}))
	_, ok := s.MyTeamMember("t1")
	require.True(t, ok)
	// ...and the new reducer in the legacy getters.
	s.ReceivedMyTeamMember(&model.TeamMember{TeamId: "t2", UserId: "me"})
	require.True(t, s.IsTeamMember("t2", "me"))
	tm, err := s.TeamMember("t2", "me")
	require.NoError(t, err)
	require.Equal(t, "t2", tm.TeamId)

	require.NoError(t, s.RemoveTeamMember("t1", "me"))
	_, ok = s.MyTeamMember("t1")
	require.False(t, ok)
}

// The old API call sequence and the reducer sequence give identical selector results.
func TestTeamsWrapperEquivalence(t *testing.T) {
	teams := []*model.Team{{Id: "t1", DisplayName: "One"}, {Id: "t2", DisplayName: "Two"}}
	members := []*model.TeamMember{{TeamId: "t1", UserId: "me", Roles: "r"}, {TeamId: "t1", UserId: "u2"}}

	old := newTeamsStore(t)
	require.NoError(t, old.SetTeams(teams))
	require.NoError(t, old.SetTeamMembers("t1", members))
	require.NoError(t, old.SetCurrentTeam(teams[0]))

	neu := newTeamsStore(t)
	neu.BatchActions(
		store.Action{Type: store.TeamsReceivedTeamsList, Data: teams},
		store.Action{Type: store.TeamsReceivedMyTeamMembers, Data: members[:1]},
		store.Action{Type: store.TeamsReceivedMembersInTeam, Data: members},
		store.Action{Type: store.TeamsSelectTeam, Data: "t1"},
	)

	oTeams, _ := old.Teams()
	nTeams, _ := neu.Teams()
	require.ElementsMatch(t, oTeams, nTeams)
	oc, _ := old.CurrentTeam()
	nc, _ := neu.CurrentTeam()
	require.Equal(t, oc, nc)
	require.Equal(t, old.IsTeamMember("t1", "u2"), neu.IsTeamMember("t1", "u2"))
	require.Equal(t, old.IsTeamMember("t1", "me"), neu.IsTeamMember("t1", "me"))
	otm, _ := old.TeamMember("t1", "me")
	ntm, _ := neu.TeamMember("t1", "me")
	require.Equal(t, otm, ntm)
	require.Equal(t, old.MyTeams(), neu.MyTeams())
}

// Repeating the same events never grows the teams slice.
func TestMemoryBoundsTeams(t *testing.T) {
	s := newTeamsStore(t)
	for i := 0; i < 100000; i++ {
		tid := fmt.Sprintf("t%d", i%5)
		s.ReceivedTeam(&model.Team{Id: tid})
		s.ReceivedMyTeamMember(&model.TeamMember{TeamId: tid, UserId: "me"})
		s.ReceivedMemberInTeam(&model.TeamMember{TeamId: tid, UserId: fmt.Sprintf("u%d", i%50)})
	}
	s.lock.RLock()
	defer s.lock.RUnlock()
	require.Len(t, s.teams.byId, 5)
	require.Len(t, s.teams.my, 5)
	for _, m := range s.teams.members {
		require.LessOrEqual(t, len(m), 50)
	}
}
