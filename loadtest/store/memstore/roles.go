// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

// Mirrors W/reducers/entities/roles.ts and W/selectors/entities/roles.ts.

import (
	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"
	"github.com/mattermost/mattermost/server/public/model"
)

// rolesState holds the roles slice.
type rolesState struct {
	byId map[string]*model.Role
}

// reset empties the slice (LOGOUT_SUCCESS).
func (r *rolesState) reset() {
	r.byId = map[string]*model.Role{}
}

// SetRoles stores the given roles.
func (s *MemStore) SetRoles(roles []*model.Role) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	s.roles.byId = make(map[string]*model.Role)
	for _, role := range roles {
		s.roles.byId[role.Id] = role
	}
	return nil
}

// Roles returns the roles of the user.
func (s *MemStore) Roles() ([]model.Role, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	roles := make([]model.Role, len(s.roles.byId))
	i := 0
	for _, role := range s.roles.byId {
		roles[i] = *role
		i++
	}
	return roles, nil
}

// rolesReducers returns the reducers of the slice by action type.
func rolesReducers() map[store.ActionType]reducerFn {
	return map[store.ActionType]reducerFn{}
}
