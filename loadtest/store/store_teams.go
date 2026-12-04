// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package store

import "github.com/mattermost/mattermost/server/public/model"

// TeamsReader is the read side of the teams slice. It is embedded in UserStore.
// Selectors are added here only when a consumer outside memstore needs them.
type TeamsReader interface {
	// TeamById returns a copy of the team with the given id.
	TeamById(teamId string) (model.Team, bool)
	// CurrentTeamId returns the id of the selected team, or "".
	CurrentTeamId() string
	// MyTeams returns the teams the current user is a member of.
	MyTeams() []model.Team
	// MyTeamMember returns the membership of the current user in the team.
	MyTeamMember(teamId string) (model.TeamMember, bool)
}

// TeamsWriter is the write side of the teams slice. It is embedded in MutableUserStore.
// Reducers are added here only when a consumer outside memstore needs them.
type TeamsWriter interface {
	SelectTeam(teamId string)
	ReceivedTeam(team *model.Team)
	ReceivedTeamsList(teams []*model.Team)
	ReceivedTeamDeleted(teamId string)
	ReceivedTeamUnarchived(team *model.Team)
	ReceivedMyTeamMembers(members []*model.TeamMember)
	ReceivedMyTeamMember(member *model.TeamMember)
	ReceivedTeamMembers(members []*model.TeamMember)
	ReceivedMemberInTeam(member *model.TeamMember)
	RemoveMemberFromTeam(teamId, userId string)
	LeaveTeam(teamId string)
}
