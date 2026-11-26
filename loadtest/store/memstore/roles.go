// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

// Mirrors W/reducers/entities/roles.ts and W/selectors/entities/roles.ts.

import (
	"slices"
	"strings"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"
	"github.com/mattermost/mattermost/server/public/model"
)

// rolesState holds the roles slice. Roles are keyed by name, like in the webapp.
// It is small by construction (a few dozen roles), so it is not bounded.
type rolesState struct {
	byName map[string]*model.Role
}

// reset empties the slice (LOGOUT_SUCCESS).
func (r *rolesState) reset() {
	r.byName = map[string]*model.Role{}
}

// copyRole returns a copy of the role that does not share its permissions.
func copyRole(r *model.Role) *model.Role {
	c := *r
	c.Permissions = slices.Clone(r.Permissions)
	return &c
}

// receivedRoleLocked merges the role into the store, replacing the one with the
// same name. The caller holds s.lock.
func (s *MemStore) receivedRoleLocked(role *model.Role) {
	if role == nil || role.Name == "" {
		return
	}
	if s.roles.byName == nil {
		s.roles.byName = map[string]*model.Role{}
	}
	s.roles.byName[role.Name] = copyRole(role)
}

// receivedRolesLocked merges the roles into the store. The caller holds s.lock.
func (s *MemStore) receivedRolesLocked(roles []*model.Role) {
	for _, role := range roles {
		s.receivedRoleLocked(role)
	}
}

// ReceivedRoles merges the given roles into the store.
// Handles RECEIVED_ROLES.
func (s *MemStore) ReceivedRoles(roles []*model.Role) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedRolesLocked(roles)
}

// ReceivedRole merges the given role into the store.
// Handles RECEIVED_ROLE.
func (s *MemStore) ReceivedRole(role *model.Role) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedRoleLocked(role)
}

// SetRoles replaces the stored roles with the given ones.
func (s *MemStore) SetRoles(roles []*model.Role) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	s.roles.reset()
	s.receivedRolesLocked(roles)
	return nil
}

// Roles returns the stored roles, sorted by name.
func (s *MemStore) Roles() ([]model.Role, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	roles := make([]model.Role, 0, len(s.roles.byName))
	for _, role := range s.roles.byName {
		roles = append(roles, *copyRole(role))
	}
	slices.SortFunc(roles, func(a, b model.Role) int { return strings.Compare(a.Name, b.Name) })
	return roles, nil
}

// Role returns a copy of the role with the given name.
func (s *MemStore) Role(name string) (model.Role, bool) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	role, ok := s.roles.byName[name]
	if !ok {
		return model.Role{}, false
	}
	return *copyRole(role), true
}

// hasPermissionInRolesLocked reports whether any of the named roles grants the
// permission. The caller holds s.lock.
func (s *MemStore) hasPermissionInRolesLocked(roleNames []string, permission string) bool {
	for _, name := range roleNames {
		if role, ok := s.roles.byName[name]; ok && slices.Contains(role.Permissions, permission) {
			return true
		}
	}
	return false
}

// mySystemRoleNamesLocked returns the role names of the current user.
// The caller holds s.lock.
func (s *MemStore) mySystemRoleNamesLocked() []string {
	if s.user == nil {
		return nil
	}
	return strings.Fields(s.user.Roles)
}

// myTeamRoleNamesLocked returns the role names of the current user in the team,
// including the ones implied by the scheme flags. The caller holds s.lock.
func (s *MemStore) myTeamRoleNamesLocked(teamId string) []string {
	tm, ok := s.myTeamMemberLocked(teamId)
	if !ok {
		return nil
	}
	names := strings.Fields(tm.Roles)
	if tm.SchemeAdmin {
		names = append(names, model.TeamAdminRoleId)
	}
	if tm.SchemeUser {
		names = append(names, model.TeamUserRoleId)
	}
	if tm.SchemeGuest {
		names = append(names, model.TeamGuestRoleId)
	}
	return names
}

// myChannelRoleNamesLocked returns the role names of the current user in the
// channel, including the ones implied by the scheme flags. The caller holds s.lock.
func (s *MemStore) myChannelRoleNamesLocked(channelId string) []string {
	cm, ok := s.myChannelMemberLocked(channelId)
	if !ok {
		return nil
	}
	names := strings.Fields(cm.Roles)
	if cm.SchemeAdmin {
		names = append(names, model.ChannelAdminRoleId)
	}
	if cm.SchemeUser {
		names = append(names, model.ChannelUserRoleId)
	}
	if cm.SchemeGuest {
		names = append(names, model.ChannelGuestRoleId)
	}
	return names
}

// HaveISystemPermission reports whether the current user has the permission
// through its system roles.
func (s *MemStore) HaveISystemPermission(permission string) bool {
	s.lock.RLock()
	defer s.lock.RUnlock()

	return s.hasPermissionInRolesLocked(s.mySystemRoleNamesLocked(), permission)
}

// HaveITeamPermission reports whether the current user has the permission in
// the team, through its system or team roles.
func (s *MemStore) HaveITeamPermission(teamId, permission string) bool {
	s.lock.RLock()
	defer s.lock.RUnlock()

	return s.hasPermissionInRolesLocked(s.mySystemRoleNamesLocked(), permission) ||
		s.hasPermissionInRolesLocked(s.myTeamRoleNamesLocked(teamId), permission)
}

// HaveIChannelPermission reports whether the current user has the permission in
// the channel, through its system, team or channel roles.
func (s *MemStore) HaveIChannelPermission(teamId, channelId, permission string) bool {
	s.lock.RLock()
	defer s.lock.RUnlock()

	return s.hasPermissionInRolesLocked(s.mySystemRoleNamesLocked(), permission) ||
		s.hasPermissionInRolesLocked(s.myTeamRoleNamesLocked(teamId), permission) ||
		s.hasPermissionInRolesLocked(s.myChannelRoleNamesLocked(channelId), permission)
}

// rolesReducers returns the reducers of the slice by action type.
func rolesReducers() map[store.ActionType]reducerFn {
	return map[store.ActionType]reducerFn{
		store.RolesReceivedRoles: func(s *MemStore, a store.Action) {
			if roles, ok := a.Data.([]*model.Role); ok {
				s.receivedRolesLocked(roles)
			}
		},
		store.RolesReceivedRole: func(s *MemStore, a store.Action) {
			if role, ok := a.Data.(*model.Role); ok {
				s.receivedRoleLocked(role)
			}
		},
		store.UsersLogoutSuccess: func(s *MemStore, _ store.Action) { s.roles.reset() },
	}
}
