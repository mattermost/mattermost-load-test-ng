// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package userentity

import (
	"context"

	"github.com/mattermost/mattermost/server/public/model"
)

// CreateTeam creates a new team with the given information.
func (ue *UserEntity) CreateTeam(team *model.Team) (string, error) {
	team, _, err := ue.client.CreateTeam(context.Background(), team)
	if err != nil {
		return "", err
	}

	return team.Id, nil
}

// GetTeam fetches and returns the specified team.
func (ue *UserEntity) GetTeam(teamId string) error {
	team, _, err := ue.client.GetTeam(context.Background(), teamId, "")
	if err != nil {
		return err
	}
	ue.store.ReceivedTeam(team)
	return nil
}

// UpdateTeam updates and stores the given team.
func (ue *UserEntity) UpdateTeam(team *model.Team) error {
	team, _, err := ue.client.UpdateTeam(context.Background(), team)
	if err != nil {
		return err
	}
	ue.store.ReceivedTeam(team)
	return nil
}

// GetTeamsForUser fetches and stores the teams for the specified user.
// It returns a list of team ids.
func (ue *UserEntity) GetTeamsForUser(userId string) ([]string, error) {
	teams, _, err := ue.client.GetTeamsForUser(context.Background(), userId, "")
	if err != nil {
		return nil, err
	}

	ue.store.ReceivedTeamsList(teams)

	teamIds := make([]string, len(teams))
	for i, team := range teams {
		teamIds[i] = team.Id
	}

	return teamIds, nil
}

// AddTeamMember adds the specified user to the specified team.
func (ue *UserEntity) AddTeamMember(teamId, userId string) error {
	tm, _, err := ue.client.AddTeamMember(context.Background(), teamId, userId)
	if err != nil {
		return err
	}

	ue.receiveTeamMember(tm)
	return nil
}

// receiveTeamMember stores the team member as my membership if it belongs to
// the current user, or as a member of the team otherwise.
func (ue *UserEntity) receiveTeamMember(tm *model.TeamMember) {
	if tm.UserId == ue.store.Id() {
		ue.store.ReceivedMyTeamMember(tm)
		return
	}
	ue.store.ReceivedMemberInTeam(tm)
}

// RemoveTeamMember removes the specified user from the specified team.
func (ue *UserEntity) RemoveTeamMember(teamId, userId string) error {
	_, err := ue.client.RemoveTeamMember(context.Background(), teamId, userId)
	if err != nil {
		return err
	}

	if userId == ue.store.Id() {
		ue.store.LeaveTeam(teamId)
	} else {
		ue.store.RemoveMemberFromTeam(teamId, userId)
	}
	return nil
}

// GetTeamMembers fetches and stores team members for the specified team.
func (ue *UserEntity) GetTeamMembers(teamId string, page, perPage int) error {
	members, _, err := ue.client.GetTeamMembers(context.Background(), teamId, page, perPage, "")
	if err != nil {
		return err
	}
	ue.store.ReceivedTeamMembers(members)
	return nil
}

// GetTeamMember returns a team member based on the provided team and user id strings.
func (ue *UserEntity) GetTeamMember(teamId, userId string) error {
	member, _, err := ue.client.GetTeamMember(context.Background(), teamId, userId, "")
	if err != nil {
		return err
	}

	ue.receiveTeamMember(member)
	return nil
}

// GetTeamMembersForUser fetches and stores team members for the specified user.
func (ue *UserEntity) GetTeamMembersForUser(userId string) error {
	members, _, err := ue.client.GetTeamMembersForUser(context.Background(), userId, "")
	if err != nil {
		return err
	}

	if userId == ue.store.Id() {
		ue.store.ReceivedMyTeamMembers(members)
	} else {
		ue.store.ReceivedTeamMembers(members)
	}
	return nil
}

// GetTeamStats fetches statistics for the specified team.
func (ue *UserEntity) GetTeamStats(teamId string) error {
	_, _, err := ue.client.GetTeamStats(context.Background(), teamId, "")
	if err != nil {
		return err
	}

	return nil
}

// GetTeamsUnread fetches and returns information about unreads messages for
// the user in the teams it belongs to.
func (ue *UserEntity) GetTeamsUnread(teamIdToExclude string, includeCollapsedThreads bool) ([]*model.TeamUnread, error) {
	user, err := ue.getUserFromStore()
	if err != nil {
		return nil, err
	}

	unread, _, err := ue.client.GetTeamsUnreadForUser(context.Background(), user.Id, teamIdToExclude, includeCollapsedThreads)
	if err != nil {
		return nil, err
	}

	return unread, nil
}

// AddTeamMemberFromInvite adds a user to a team using the given token and
// inviteId.
func (ue *UserEntity) AddTeamMemberFromInvite(token, inviteId string) error {
	tm, _, err := ue.client.AddTeamMemberFromInvite(context.Background(), token, inviteId)
	if err != nil {
		return err
	}

	ue.receiveTeamMember(tm)
	return nil
}

// GetAllTeams returns all teams based on permissions.
// It returns a list of team ids.
func (ue *UserEntity) GetAllTeams(page, perPage int) ([]string, error) {
	teams, _, err := ue.client.GetAllTeams(context.Background(), "", page, perPage)
	if err != nil {
		return nil, err
	}

	ue.store.ReceivedTeamsList(teams)

	teamIds := make([]string, len(teams))
	for i, team := range teams {
		teamIds[i] = team.Id
	}

	return teamIds, nil
}

// SetCurrentTeam sets the given team as the current team for the user.
func (ue *UserEntity) SetCurrentTeam(team *model.Team) error {
	return ue.store.SetCurrentTeam(team)
}
