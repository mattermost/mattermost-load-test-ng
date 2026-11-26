// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

import "github.com/mattermost/mattermost-load-test-ng/loadtest/store"

// Mirrors W/reducers/entities/search.ts and typing.ts.

// searchTypingState holds the search and typing slices. It is empty until the
// reducers of those slices are implemented.
type searchTypingState struct{}

// reset empties the slices (LOGOUT_SUCCESS).
func (s *searchTypingState) reset() {}

// searchTypingReducers returns the reducers of the slice by action type.
func searchTypingReducers() map[store.ActionType]reducerFn {
	return map[store.ActionType]reducerFn{}
}
