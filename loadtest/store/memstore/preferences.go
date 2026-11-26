// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

// Mirrors W/reducers/entities/preferences.ts and W/selectors/entities/preferences.ts.

import (
	"slices"
	"strconv"
	"strings"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"
	"github.com/mattermost/mattermost/server/public/model"
)

// preferenceNameSyncDrafts is the name of the preference enabling synced drafts.
const preferenceNameSyncDrafts = "sync_drafts"

// preferencesState holds the preferences slice: the ones of the current user,
// keyed by "category--name". It is small by construction, so it is not bounded.
type preferencesState struct {
	mine map[string]model.Preference
}

// reset empties the slice (LOGOUT_SUCCESS).
func (p *preferencesState) reset() {
	p.mine = nil
}

// preferenceKey returns the key of a preference, like getPreferenceKey in the webapp.
func preferenceKey(category, name string) string {
	return category + "--" + name
}

// receivedPreferencesLocked merges the preferences into the store.
// The caller holds s.lock.
func (s *MemStore) receivedPreferencesLocked(prefs model.Preferences) {
	if len(prefs) == 0 {
		return
	}
	if s.preferences.mine == nil {
		s.preferences.mine = make(map[string]model.Preference, len(prefs))
	}
	for _, p := range prefs {
		s.preferences.mine[preferenceKey(p.Category, p.Name)] = p
	}
}

// deletedPreferencesLocked removes the preferences from the store.
// The caller holds s.lock.
func (s *MemStore) deletedPreferencesLocked(prefs model.Preferences) {
	for _, p := range prefs {
		delete(s.preferences.mine, preferenceKey(p.Category, p.Name))
	}
}

// ReceivedPreferences merges the given preferences into the store.
// Handles RECEIVED_PREFERENCES.
func (s *MemStore) ReceivedPreferences(prefs model.Preferences) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedPreferencesLocked(prefs)
}

// DeletedPreferences removes the given preferences from the store.
// Handles DELETED_PREFERENCES.
func (s *MemStore) DeletedPreferences(prefs model.Preferences) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.deletedPreferencesLocked(prefs)
}

// Preferences returns the preferences for the stored user, sorted by category
// and name. It returns nil when there are none.
func (s *MemStore) Preferences() (model.Preferences, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	if s.preferences.mine == nil {
		return nil, nil
	}
	prefs := make(model.Preferences, 0, len(s.preferences.mine))
	for _, p := range s.preferences.mine {
		prefs = append(prefs, p)
	}
	sortPreferences(prefs)
	return prefs, nil
}

// SetPreferences replaces the preferences for the stored user.
func (s *MemStore) SetPreferences(preferences model.Preferences) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	s.preferences.reset()
	if preferences == nil {
		return nil
	}
	// Keep a non-nil (possibly empty) set, since Preferences() distinguishes it.
	s.preferences.mine = make(map[string]model.Preference, len(preferences))
	s.receivedPreferencesLocked(preferences)
	return nil
}

func sortPreferences(prefs model.Preferences) {
	slices.SortFunc(prefs, func(a, b model.Preference) int {
		if c := strings.Compare(a.Category, b.Category); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
}

// preferenceValueLocked returns the value of a preference. The caller holds s.lock.
func (s *MemStore) preferenceValueLocked(category, name string) (string, bool) {
	p, ok := s.preferences.mine[preferenceKey(category, name)]
	return p.Value, ok
}

// preferenceBoolLocked is getBool in the webapp: any value but "false" is true.
// The caller holds s.lock.
func (s *MemStore) preferenceBoolLocked(category, name string, def bool) bool {
	v, ok := s.preferenceValueLocked(category, name)
	if !ok {
		return def
	}
	return v != "false"
}

// Preference returns the preference with the given category and name.
func (s *MemStore) Preference(category, name string) (model.Preference, bool) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	p, ok := s.preferences.mine[preferenceKey(category, name)]
	return p, ok
}

// PreferenceValue returns the value of the preference with the given category and name.
func (s *MemStore) PreferenceValue(category, name string) (string, bool) {
	s.lock.RLock()
	defer s.lock.RUnlock()

	return s.preferenceValueLocked(category, name)
}

// PreferenceBool returns the preference as a boolean (anything but "false" is
// true), or def if it is not set.
func (s *MemStore) PreferenceBool(category, name string, def bool) bool {
	s.lock.RLock()
	defer s.lock.RUnlock()

	return s.preferenceBoolLocked(category, name, def)
}

// PreferenceInt returns the preference as an integer, or def if it is not set
// or not a valid integer.
func (s *MemStore) PreferenceInt(category, name string, def int) int {
	s.lock.RLock()
	defer s.lock.RUnlock()

	v, ok := s.preferenceValueLocked(category, name)
	if !ok {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

// PreferencesByCategory returns the preferences of the category, sorted by name.
func (s *MemStore) PreferencesByCategory(category string) model.Preferences {
	s.lock.RLock()
	defer s.lock.RUnlock()

	var prefs model.Preferences
	for _, p := range s.preferences.mine {
		if p.Category == category {
			prefs = append(prefs, p)
		}
	}
	sortPreferences(prefs)
	return prefs
}

// CollapsedThreadsEnabled reports whether the current user has collapsed reply
// threads enabled: the server config decides when it is forced on or off, and
// otherwise the preference of the user overrides the server default.
func (s *MemStore) CollapsedThreadsEnabled() bool {
	s.lock.RLock()
	defer s.lock.RUnlock()

	// An empty config falls through to the preference, as the load-test
	// controllers always did.
	switch s.general.clientConfig["CollapsedThreads"] {
	case model.CollapsedThreadsDisabled:
		return false
	case model.CollapsedThreadsAlwaysOn:
		return true
	}
	enabled := s.general.clientConfig["CollapsedThreads"] == model.CollapsedThreadsDefaultOn
	if v, ok := s.preferenceValueLocked(model.PreferenceCategoryDisplaySettings, model.PreferenceNameCollapsedThreadsEnabled); ok {
		// The server stores "on"/"off"; "true" is accepted for backwards compatibility.
		enabled = v == "on" || v == "true"
	}
	return enabled
}

// SyncedDraftsEnabled reports whether synced drafts are allowed by the server
// and enabled by the current user (enabled by default).
func (s *MemStore) SyncedDraftsEnabled() bool {
	s.lock.RLock()
	defer s.lock.RUnlock()

	allowed, err := strconv.ParseBool(s.general.clientConfig["AllowSyncedDrafts"])
	if err != nil || !allowed {
		return false
	}
	return s.preferenceBoolLocked(model.PreferenceCategoryAdvancedSettings, preferenceNameSyncDrafts, true)
}

// preferencesReducers returns the reducers of the slice by action type.
func preferencesReducers() map[store.ActionType]reducerFn {
	return map[store.ActionType]reducerFn{
		store.PreferencesReceivedPreferences: func(s *MemStore, a store.Action) {
			if prefs, ok := a.Data.(model.Preferences); ok {
				s.receivedPreferencesLocked(prefs)
			}
		},
		store.PreferencesDeletedPreferences: func(s *MemStore, a store.Action) {
			if prefs, ok := a.Data.(model.Preferences); ok {
				s.deletedPreferencesLocked(prefs)
			}
		},
		store.UsersLogoutSuccess: func(s *MemStore, _ store.Action) { s.preferences.reset() },
	}
}
