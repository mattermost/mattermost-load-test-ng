// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

// Mirrors W/reducers/entities/files.ts and emojis.ts.

import (
	"errors"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"

	"github.com/mattermost/mattermost/server/public/model"
)

// filesEmojisState holds the files and emojis slices.
type filesEmojisState struct {
	emojis []*model.Emoji
}

// reset empties the slices (LOGOUT_SUCCESS).
func (f *filesEmojisState) reset() {
	f.emojis = []*model.Emoji{}
}

// FileInfoForPost returns the FileInfo for the specified post, if any.
func (s *MemStore) FileInfoForPost(postId string) ([]*model.FileInfo, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	if postId == "" {
		return nil, errors.New("memstore: postId should not be empty")
	}
	if post, ok := s.postLocked(postId); ok {
		if post.Metadata == nil {
			return nil, nil
		}
		return post.Metadata.Files, nil
	}
	return nil, ErrPostNotFound
}

// SetEmojis stores the given emojis.
func (s *MemStore) SetEmojis(emoji []*model.Emoji) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	s.filesEmojis.emojis = emoji
	return nil
}

// filesEmojisReducers returns the reducers of the slice by action type.
func filesEmojisReducers() map[store.ActionType]reducerFn {
	return map[store.ActionType]reducerFn{}
}
