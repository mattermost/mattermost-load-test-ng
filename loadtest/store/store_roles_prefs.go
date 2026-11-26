// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package store

import "github.com/mattermost/mattermost/server/public/model"

// RolesPrefsReader is the read side of the roles and preferences slice. It is embedded in UserStore.
type RolesPrefsReader interface {
	// Role returns a copy of the role with the given name.
	Role(name string) (model.Role, bool)
	// HaveISystemPermission reports whether the current user has the permission through its system roles.
	HaveISystemPermission(permission string) bool
	// HaveITeamPermission reports whether the current user has the permission in the team.
	HaveITeamPermission(teamId, permission string) bool
	// HaveIChannelPermission reports whether the current user has the permission in the channel.
	HaveIChannelPermission(teamId, channelId, permission string) bool

	// Preference returns the preference with the given category and name.
	Preference(category, name string) (model.Preference, bool)
	// PreferenceValue returns the value of the preference with the given category and name.
	PreferenceValue(category, name string) (string, bool)
	// PreferenceBool returns the preference as a boolean (anything but "false" is true), or def if unset.
	PreferenceBool(category, name string, def bool) bool
	// PreferenceInt returns the preference as an integer, or def if unset or invalid.
	PreferenceInt(category, name string, def int) int
	// PreferencesByCategory returns the preferences of the category, sorted by name.
	PreferencesByCategory(category string) model.Preferences
	// CollapsedThreadsEnabled reports whether the current user has collapsed reply threads enabled.
	CollapsedThreadsEnabled() bool
	// SyncedDraftsEnabled reports whether synced drafts are allowed and enabled for the current user.
	SyncedDraftsEnabled() bool
}

// RolesPrefsWriter is the write side of the roles and preferences slice. It is embedded in MutableUserStore.
type RolesPrefsWriter interface {
	// ReceivedRoles merges the given roles (RECEIVED_ROLES).
	ReceivedRoles(roles []*model.Role)
	// ReceivedRole merges the given role (RECEIVED_ROLE).
	ReceivedRole(role *model.Role)
	// ReceivedPreferences merges the given preferences (RECEIVED_PREFERENCES).
	ReceivedPreferences(prefs model.Preferences)
	// DeletedPreferences removes the given preferences (DELETED_PREFERENCES).
	DeletedPreferences(prefs model.Preferences)
}
