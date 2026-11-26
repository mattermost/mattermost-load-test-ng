// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

// Mirrors W/reducers/entities/preferences.ts and W/selectors/entities/preferences.ts.

import (
	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"
	"github.com/mattermost/mattermost/server/public/model"
)

// preferencesState holds the preferences slice.
type preferencesState struct {
	mine model.Preferences
}

// reset empties the slice (LOGOUT_SUCCESS).
func (p *preferencesState) reset() {
	p.mine = nil
}

// Preferences returns the preferences for the stored user.
func (s *MemStore) Preferences() (model.Preferences, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	if s.preferences.mine == nil {
		return nil, nil
	}
	newPref := make(model.Preferences, len(s.preferences.mine))
	copy(newPref, s.preferences.mine)
	return newPref, nil
}

// Preferences stores the preferences for the stored user.
func (s *MemStore) SetPreferences(preferences model.Preferences) error {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.preferences.mine = preferences
	return nil
}

// preferencesReducers returns the reducers of the slice by action type.
func preferencesReducers() map[store.ActionType]reducerFn {
	return map[store.ActionType]reducerFn{}
}
