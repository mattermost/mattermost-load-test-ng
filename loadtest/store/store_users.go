// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package store

import (
	"encoding/json"

	"github.com/mattermost/mattermost/server/public/model"
)

// UsersReader is the read side of the users slice. It is embedded in UserStore.
// Selectors are named after those of the webapp, without the "get" prefix.
type UsersReader interface {
	// CurrentUserId returns the id of the current user.
	CurrentUserId() string
	// UserById returns a copy of the user with the given id.
	UserById(userId string) (model.User, bool)
	// UsersByIds returns copies of the stored users among the ids, in order.
	UsersByIds(userIds []string) []model.User
	UserByUsername(username string) (model.User, bool)
	UserByEmail(email string) (model.User, bool)
	// UserIds returns the ids of the stored users, the current user included.
	UserIds() []string
	StatusForUserId(userId string) (string, bool)
	IsManualStatusForUserId(userId string) (manual bool, ok bool)
	DndEndTimeForUserId(userId string) (int64, bool)
	LastActivityForUserId(userId string) (int64, bool)
	// ProfilesInChannel is derived from the stored members and users.
	ProfilesInChannel(channelId string) []model.User
	// ProfilesInTeam is derived from the stored members and users.
	ProfilesInTeam(teamId string) []model.User
	SearchProfilesStartingWithTerm(term string) []model.User
}

// UsersWriter is the write side of the users slice. It is embedded in MutableUserStore.
type UsersWriter interface {
	ReceivedMe(u *model.User)
	ReceivedProfile(u *model.User)
	ReceivedProfilesList(users []*model.User)
	ReceivedStatuses(statuses map[string]string)
	ReceivedDndEndTimes(times map[string]int64)
	ReceivedStatusesIsManual(manual map[string]bool)
	ReceivedLastActivities(activities map[string]int64)
	ProfileNoLongerVisible(userId string)
	ReceivedCPAValues(userId string, values map[string]json.RawMessage)
	ClearCPAValues(fieldId string)
}
