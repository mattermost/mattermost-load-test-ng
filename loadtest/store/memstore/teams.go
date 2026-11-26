// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

// Mirrors W/reducers/entities/teams.ts and W/selectors/entities/teams.ts.

import (
	"errors"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"

	"github.com/mattermost/mattermost/server/public/model"
)

// teamsState holds the teams slice.
type teamsState struct {
	byId    map[string]*model.Team
	current *model.Team
	// members maps team id -> user id -> member.
	members map[string]map[string]*model.TeamMember
}

// reset empties the slice (LOGOUT_SUCCESS).
func (t *teamsState) reset() {
	t.byId = map[string]*model.Team{}
	t.current = nil
	t.members = map[string]map[string]*model.TeamMember{}
}

// myTeamMemberLocked returns the member of the current user for the given team.
// The caller holds s.lock.
func (s *MemStore) myTeamMemberLocked(teamId string) (*model.TeamMember, bool) {
	tm, ok := s.teams.members[teamId][s.currentUserIdLocked()]
	return tm, ok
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

// SetTeam stores the given team.
func (s *MemStore) SetTeam(team *model.Team) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	s.teams.byId[team.Id] = team
	return nil
}

// GetCurrentTeam returns the currently selected team for the user.
func (s *MemStore) CurrentTeam() (*model.Team, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	if s.teams.current == nil {
		return nil, nil
	}
	teamCopy := *s.teams.current
	return &teamCopy, nil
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

// SetTeams stores the given teams.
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
	return nil
}

// SetTeamMembers stores the given team members.
func (s *MemStore) SetTeamMembers(teamId string, teamMembers []*model.TeamMember) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	s.teams.members[teamId] = map[string]*model.TeamMember{}
	for _, m := range teamMembers {
		s.teams.members[teamId][m.UserId] = m
	}

	return nil
}

// IsTeamMember returns whether the user is part of the team.
func (s *MemStore) IsTeamMember(teamId, userId string) bool {
	s.lock.RLock()
	defer s.lock.RUnlock()

	_, isMember := s.teams.members[teamId][userId]
	return isMember
}

// TeamMember returns the team member for the given teamId and userId.
func (s *MemStore) TeamMember(teamId, userId string) (model.TeamMember, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	var tm model.TeamMember
	if s.teams.members[teamId][userId] != nil {
		tm = *s.teams.members[teamId][userId]
	}
	return tm, nil
}

// teamsReducers returns the reducers of the slice by action type.
func teamsReducers() map[store.ActionType]reducerFn {
	return map[store.ActionType]reducerFn{}
}
