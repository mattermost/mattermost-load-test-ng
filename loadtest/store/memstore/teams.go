// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

// Mirrors W/reducers/entities/teams.ts and W/selectors/entities/teams.ts.

import (
	"errors"
	"sort"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"

	"github.com/mattermost/mattermost/server/public/model"
)

// teamsState holds the teams slice.
type teamsState struct {
	byId map[string]*model.Team
	// current is the selected team. CurrentTeam resolves its id through byId, so
	// a later RECEIVED_TEAM for it is visible. It is a pointer, not an id,
	// because Clear keeps it (see retainCurrent).
	current *model.Team
	// my maps team id -> member of the current user (myMembers in the webapp).
	// Small by construction (joined teams): unbounded.
	my map[string]*model.TeamMember
	// members maps team id -> user id -> member (membersInTeam in the webapp).
	// Unbounded: it only grows with the members fetched by the controllers.
	members map[string]map[string]*model.TeamMember
}

// reset empties the slice (LOGOUT_SUCCESS).
func (t *teamsState) reset() {
	t.byId = map[string]*model.Team{}
	t.current = nil
	t.my = map[string]*model.TeamMember{}
	t.members = map[string]map[string]*model.TeamMember{}
}

// myTeamMemberLocked returns the member of the current user for the given team.
// The caller holds s.lock.
func (s *MemStore) myTeamMemberLocked(teamId string) (*model.TeamMember, bool) {
	if tm, ok := s.teams.my[teamId]; ok {
		return tm, true
	}
	tm, ok := s.teams.members[teamId][s.currentUserIdLocked()]
	return tm, ok
}

// currentTeamIdLocked returns the id of the selected team. The caller holds s.lock.
func (s *MemStore) currentTeamIdLocked() string {
	if s.teams.current == nil {
		return ""
	}
	return s.teams.current.Id
}

// Team returns the team for the given teamId.
func (s *MemStore) Team(teamId string) (*model.Team, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	if team, ok := s.teams.byId[teamId]; ok {
		return team, nil
	}
	return nil, nil
}

// TeamById returns a copy of the team with the given id.
func (s *MemStore) TeamById(teamId string) (model.Team, bool) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	team, ok := s.teams.byId[teamId]
	if !ok {
		return model.Team{}, false
	}
	return *team, true
}

// SetTeam stores the given team.
func (s *MemStore) SetTeam(team *model.Team) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	s.teams.byId[team.Id] = team
	return nil
}

// CurrentTeam returns the currently selected team for the user.
func (s *MemStore) CurrentTeam() (*model.Team, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	if s.teams.current == nil {
		return nil, nil
	}
	team := s.teams.current
	if t, ok := s.teams.byId[team.Id]; ok {
		team = t
	}
	teamCopy := *team
	return &teamCopy, nil
}

// CurrentTeamId returns the id of the currently selected team, or "".
func (s *MemStore) CurrentTeamId() string {
	s.lock.RLock()
	defer s.lock.RUnlock()
	return s.currentTeamIdLocked()
}

// SetCurrentTeam sets the currently selected team for the user.
func (s *MemStore) SetCurrentTeam(team *model.Team) error {
	s.lock.Lock()
	defer s.lock.Unlock()
	if team == nil {
		return errors.New("memstore: team should not be nil")
	}
	s.teams.current = team
	return nil
}

// Teams returns the teams a user belong to.
func (s *MemStore) Teams() ([]model.Team, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	teams := make([]model.Team, len(s.teams.byId))
	i := 0
	for _, team := range s.teams.byId {
		teams[i] = *team
		i++
	}
	return teams, nil
}

// MyTeams returns the teams the current user is a member of, sorted by display
// name and then by id.
func (s *MemStore) MyTeams() []model.Team {
	s.lock.RLock()
	defer s.lock.RUnlock()

	teams := make([]model.Team, 0, len(s.teams.my))
	for teamId := range s.teams.my {
		if team, ok := s.teams.byId[teamId]; ok {
			teams = append(teams, *team)
		}
	}
	sort.Slice(teams, func(i, j int) bool {
		if teams[i].DisplayName != teams[j].DisplayName {
			return teams[i].DisplayName < teams[j].DisplayName
		}
		return teams[i].Id < teams[j].Id
	})
	return teams
}

// SetTeams stores the given teams, replacing the previous ones.
func (s *MemStore) SetTeams(teams []*model.Team) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	s.teams.byId = make(map[string]*model.Team)
	for _, team := range teams {
		s.teams.byId[team.Id] = team
	}
	return nil
}

// RemoveTeamMember removes the team member for the specified team and user..
func (s *MemStore) RemoveTeamMember(teamId string, userId string) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	delete(s.teams.members[teamId], userId)
	if userId == s.currentUserIdLocked() {
		delete(s.teams.my, teamId)
	}
	return nil
}

// SetTeamMember stores the given team member.
func (s *MemStore) SetTeamMember(teamId string, teamMember *model.TeamMember) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	if teamMember == nil {
		return errors.New("memstore: teamMember should not be nil")
	}
	if s.teams.members[teamId] == nil {
		s.teams.members[teamId] = map[string]*model.TeamMember{}
	}
	s.teams.members[teamId][teamMember.UserId] = teamMember
	if teamMember.UserId == s.currentUserIdLocked() {
		s.teams.my[teamId] = teamMember
	}
	return nil
}

// SetTeamMembers stores the given team members, replacing the previous ones of the team.
func (s *MemStore) SetTeamMembers(teamId string, teamMembers []*model.TeamMember) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	meId := s.currentUserIdLocked()
	s.teams.members[teamId] = map[string]*model.TeamMember{}
	for _, m := range teamMembers {
		s.teams.members[teamId][m.UserId] = m
		if m.UserId == meId {
			s.teams.my[teamId] = m
		}
	}

	return nil
}

// IsTeamMember returns whether the user is part of the team.
func (s *MemStore) IsTeamMember(teamId, userId string) bool {
	s.lock.RLock()
	defer s.lock.RUnlock()

	_, isMember := s.teamMemberLocked(teamId, userId)
	return isMember
}

// TeamMember returns the team member for the given teamId and userId.
func (s *MemStore) TeamMember(teamId, userId string) (model.TeamMember, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	var tm model.TeamMember
	if m, ok := s.teamMemberLocked(teamId, userId); ok {
		tm = *m
	}
	return tm, nil
}

// teamMemberLocked looks the member up in membersInTeam, and in myMembers for
// the current user. The caller holds s.lock.
func (s *MemStore) teamMemberLocked(teamId, userId string) (*model.TeamMember, bool) {
	if m := s.teams.members[teamId][userId]; m != nil {
		return m, true
	}
	if userId == s.currentUserIdLocked() {
		m, ok := s.teams.my[teamId]
		return m, ok && m != nil
	}
	return nil, false
}

// MyTeamMember returns a copy of the member of the current user for the team.
func (s *MemStore) MyTeamMember(teamId string) (model.TeamMember, bool) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	tm, ok := s.myTeamMemberLocked(teamId)
	if !ok || tm == nil {
		return model.TeamMember{}, false
	}
	return *tm, true
}

// SelectTeam handles SELECT_TEAM.
func (s *MemStore) SelectTeam(teamId string) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.selectTeamLocked(teamId)
}

// ReceivedTeam handles RECEIVED_TEAM.
func (s *MemStore) ReceivedTeam(team *model.Team) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedTeamLocked(team)
}

// ReceivedTeamsList handles RECEIVED_TEAMS_LIST. It merges into the teams.
func (s *MemStore) ReceivedTeamsList(teams []*model.Team) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedTeamsListLocked(teams)
}

// ReceivedTeamDeleted handles RECEIVED_TEAM_DELETED.
func (s *MemStore) ReceivedTeamDeleted(teamId string) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedTeamDeletedLocked(teamId)
}

// ReceivedTeamUnarchived handles RECEIVED_TEAM_UNARCHIVED.
func (s *MemStore) ReceivedTeamUnarchived(team *model.Team) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedTeamLocked(team)
}

// ReceivedMyTeamMembers handles RECEIVED_MY_TEAM_MEMBERS. It replaces the
// members of the current user and drops the deleted ones.
func (s *MemStore) ReceivedMyTeamMembers(members []*model.TeamMember) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedMyTeamMembersLocked(members)
}

// ReceivedMyTeamMember handles RECEIVED_MY_TEAM_MEMBER.
func (s *MemStore) ReceivedMyTeamMember(member *model.TeamMember) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedMyTeamMemberLocked(member)
}

// ReceivedTeamMembers handles RECEIVED_TEAM_MEMBERS and RECEIVED_MEMBERS_IN_TEAM.
func (s *MemStore) ReceivedTeamMembers(members []*model.TeamMember) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedTeamMembersLocked(members)
}

// ReceivedMemberInTeam handles RECEIVED_MEMBER_IN_TEAM.
func (s *MemStore) ReceivedMemberInTeam(member *model.TeamMember) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedMemberInTeamLocked(member)
}

// RemoveMemberFromTeam handles REMOVE_MEMBER_FROM_TEAM.
func (s *MemStore) RemoveMemberFromTeam(teamId, userId string) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.removeMemberFromTeamLocked(teamId, userId)
}

// LeaveTeam handles LEAVE_TEAM. It dispatches the action, so that the whole
// cascade runs (see the LEAVE_TEAM reducer).
func (s *MemStore) LeaveTeam(teamId string) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.dispatchLocked(store.Action{Type: store.TeamsLeaveTeam, Data: &model.Team{Id: teamId}})
}

func (s *MemStore) selectTeamLocked(teamId string) {
	if teamId == "" {
		s.teams.current = nil
		return
	}
	if team, ok := s.teams.byId[teamId]; ok {
		s.teams.current = team
		return
	}
	s.teams.current = &model.Team{Id: teamId}
}

func (s *MemStore) receivedTeamLocked(team *model.Team) {
	if team == nil {
		return
	}
	c := *team
	s.teams.byId[team.Id] = &c
}

func (s *MemStore) receivedTeamsListLocked(teams []*model.Team) {
	for _, team := range teams {
		if team == nil {
			continue
		}
		s.receivedTeamLocked(team)
		// Like the myMembers reducer: a deleted team drops my membership.
		if team.DeleteAt > 0 {
			delete(s.teams.my, team.Id)
		}
	}
}

func (s *MemStore) receivedTeamDeletedLocked(teamId string) {
	delete(s.teams.byId, teamId)
	delete(s.teams.my, teamId)
	delete(s.teams.members, teamId)
}

func (s *MemStore) receivedMyTeamMembersLocked(members []*model.TeamMember) {
	next := make(map[string]*model.TeamMember, len(members))
	for _, m := range members {
		if m == nil || m.DeleteAt > 0 {
			continue
		}
		c := *m
		next[m.TeamId] = &c
	}
	s.teams.my = next
}

func (s *MemStore) receivedMyTeamMemberLocked(member *model.TeamMember) {
	if member == nil || member.DeleteAt > 0 {
		return
	}
	c := *member
	s.teams.my[member.TeamId] = &c
}

func (s *MemStore) receivedMemberInTeamLocked(member *model.TeamMember) {
	if member == nil {
		return
	}
	if s.teams.members[member.TeamId] == nil {
		s.teams.members[member.TeamId] = map[string]*model.TeamMember{}
	}
	c := *member
	s.teams.members[member.TeamId][member.UserId] = &c
}

func (s *MemStore) receivedTeamMembersLocked(members []*model.TeamMember) {
	for _, m := range members {
		s.receivedMemberInTeamLocked(m)
	}
}

func (s *MemStore) removeMemberFromTeamLocked(teamId, userId string) {
	delete(s.teams.members[teamId], userId)
}

func (s *MemStore) leaveTeamLocked(teamId string) {
	delete(s.teams.my, teamId)
}

// teamsReducers returns the reducers of the slice by action type. The payloads
// are: SELECT_TEAM a string (team id); RECEIVED_TEAM, RECEIVED_TEAM_UNARCHIVED,
// RECEIVED_TEAM_DELETED and LEAVE_TEAM a *model.Team (only the id is read for
// the last two); RECEIVED_TEAMS_LIST a []*model.Team; the member actions a
// *model.TeamMember or a []*model.TeamMember; REMOVE_MEMBER_FROM_TEAM a
// *model.TeamMember (team id and user id).
func teamsReducers() map[store.ActionType]reducerFn {
	return map[store.ActionType]reducerFn{
		store.TeamsSelectTeam: func(s *MemStore, a store.Action) {
			if id, ok := a.Data.(string); ok {
				s.selectTeamLocked(id)
			}
		},
		store.TeamsReceivedTeam: func(s *MemStore, a store.Action) {
			if t, ok := a.Data.(*model.Team); ok {
				s.receivedTeamLocked(t)
			}
		},
		store.TeamsReceivedTeamUnarchived: func(s *MemStore, a store.Action) {
			if t, ok := a.Data.(*model.Team); ok {
				s.receivedTeamLocked(t)
			}
		},
		store.TeamsReceivedTeamsList: func(s *MemStore, a store.Action) {
			if ts, ok := a.Data.([]*model.Team); ok {
				s.receivedTeamsListLocked(ts)
			}
		},
		store.TeamsReceivedTeamDeleted: func(s *MemStore, a store.Action) {
			if t, ok := a.Data.(*model.Team); ok && t != nil {
				s.receivedTeamDeletedLocked(t.Id)
			}
		},
		store.TeamsReceivedMyTeamMembers: func(s *MemStore, a store.Action) {
			if ms, ok := a.Data.([]*model.TeamMember); ok {
				s.receivedMyTeamMembersLocked(ms)
			}
		},
		store.TeamsReceivedMyTeamMember: func(s *MemStore, a store.Action) {
			if m, ok := a.Data.(*model.TeamMember); ok {
				s.receivedMyTeamMemberLocked(m)
			}
		},
		store.TeamsReceivedTeamMembers: func(s *MemStore, a store.Action) {
			if ms, ok := a.Data.([]*model.TeamMember); ok {
				s.receivedTeamMembersLocked(ms)
			}
		},
		store.TeamsReceivedMembersInTeam: func(s *MemStore, a store.Action) {
			if ms, ok := a.Data.([]*model.TeamMember); ok {
				s.receivedTeamMembersLocked(ms)
			}
		},
		store.TeamsReceivedMemberInTeam: func(s *MemStore, a store.Action) {
			if m, ok := a.Data.(*model.TeamMember); ok {
				s.receivedMemberInTeamLocked(m)
			}
		},
		store.TeamsRemoveMemberFromTeam: func(s *MemStore, a store.Action) {
			if m, ok := a.Data.(*model.TeamMember); ok && m != nil {
				s.removeMemberFromTeamLocked(m.TeamId, m.UserId)
			}
		},
		store.TeamsLeaveTeam: func(s *MemStore, a store.Action) {
			if t, ok := a.Data.(*model.Team); ok && t != nil {
				// The order matters: the threads resolve their team through the
				// channels, which therefore must still be stored, and the team
				// goes last. The threads slice does not listen to LEAVE_TEAM.
				s.removeThreadsForTeamLocked(t.Id)
				s.removeChannelsForTeamLocked(t.Id)
				s.leaveTeamLocked(t.Id)
			}
		},
	}
}
