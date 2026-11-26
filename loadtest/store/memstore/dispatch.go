// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

import (
	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"
)

// reducerFn is a reducer of a slice. It runs with s.lock held for writing and
// therefore must not call any exported method of MemStore.
type reducerFn func(s *MemStore, a store.Action)

// reducerTable maps an action type to the reducers listening to it, in the
// order they run. Like combineReducers in the webapp, several slices may
// listen to the same action (e.g. LEAVE_CHANNEL).
var reducerTable = buildReducerTable()

// buildReducerTable merges the reducers of every slice. The order of the slices
// below is the order in which their reducers run for a given action. It is
// explicit on purpose: init order would depend on file names.
//
// Reducers must not call Dispatch, since that would be an initialization cycle.
func buildReducerTable() map[store.ActionType][]reducerFn {
	slices := []map[store.ActionType]reducerFn{
		usersReducers(),
		teamsReducers(),
		generalReducers(),
		rolesReducers(),
		preferencesReducers(),
		channelsReducers(),
		categoriesBookmarksReducers(),
		postsReducers(),
		reactionsReducers(),
		filesEmojisReducers(),
		threadsReducers(),
		draftsScheduledReducers(),
		searchTypingReducers(),
	}

	table := map[store.ActionType][]reducerFn{}
	for _, reducers := range slices {
		for t, fn := range reducers {
			table[t] = append(table[t], fn)
		}
	}
	return table
}

// Dispatch runs the reducers listening to the type of the given action,
// holding the lock once. Actions without reducers are ignored.
func (s *MemStore) Dispatch(a store.Action) {
	s.lock.Lock()
	defer s.lock.Unlock()

	s.dispatchLocked(a)
}

// BatchActions is the equivalent of BATCH_ACTIONS (also reachable by dispatching
// an action of type store.BatchBatchActions holding a []store.Action): it runs all the given
// actions in order, holding the lock once.
func (s *MemStore) BatchActions(as ...store.Action) {
	s.lock.Lock()
	defer s.lock.Unlock()

	for _, a := range as {
		s.dispatchLocked(a)
	}
}

// dispatchLocked runs the reducers of the action. The caller holds s.lock.
func (s *MemStore) dispatchLocked(a store.Action) {
	if a.Type == store.BatchBatchActions {
		switch as := a.Data.(type) {
		case []store.Action:
			for _, sub := range as {
				s.dispatchLocked(sub)
			}
		case store.Action:
			s.dispatchLocked(as)
		}
		return
	}
	for _, fn := range reducerTable[a.Type] {
		fn(s, a)
	}
}
