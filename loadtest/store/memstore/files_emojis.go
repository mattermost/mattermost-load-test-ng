// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

// Mirrors W/reducers/entities/files.ts and emojis.ts.

import (
	"errors"
	"slices"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"

	"github.com/mattermost/mattermost/server/public/model"
)

// filesEmojisState holds the files and emojis slices.
type filesEmojisState struct {
	// filesByPost holds the files received for each stored post (the webapp
	// files and fileIdsByPostId). Entries are dropped with their post, so the
	// slice is bounded by MaxStoredPosts.
	filesByPost map[string][]*model.FileInfo
	// emojis holds the custom emojis. The server limits their number, so they
	// are not bounded here.
	emojis   []*model.Emoji
	emojiIds map[string]struct{}
}

// reset empties the slices (LOGOUT_SUCCESS).
func (f *filesEmojisState) reset() {
	f.filesByPost = map[string][]*model.FileInfo{}
	f.emojis = []*model.Emoji{}
	f.emojiIds = map[string]struct{}{}
}

// removePost drops the files of the post.
func (f *filesEmojisState) removePost(postId string) {
	delete(f.filesByPost, postId)
}

// addEmoji stores the emoji if it is not stored yet.
func (f *filesEmojisState) addEmoji(e *model.Emoji) {
	if e == nil {
		return
	}
	if _, ok := f.emojiIds[e.Id]; ok {
		return
	}
	f.emojiIds[e.Id] = struct{}{}
	f.emojis = append(f.emojis, e)
}

// FileInfoForPost returns the FileInfo for the specified post, if any.
func (s *MemStore) FileInfoForPost(postId string) ([]*model.FileInfo, error) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	if postId == "" {
		return nil, errors.New("memstore: postId should not be empty")
	}
	if post, ok := s.postLocked(postId); ok {
		if files, ok := s.filesEmojis.filesByPost[postId]; ok {
			return slices.Clone(files), nil
		}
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
	s.filesEmojis.emojiIds = make(map[string]struct{}, len(emoji))
	for _, e := range emoji {
		if e != nil {
			s.filesEmojis.emojiIds[e.Id] = struct{}{}
		}
	}
	return nil
}

// receivedFilesForPostLocked handles RECEIVED_FILES_FOR_POST. Files are only
// kept for stored posts, to bound their number.
func (s *MemStore) receivedFilesForPostLocked(postId string, files []*model.FileInfo) {
	if _, ok := s.postLocked(postId); !ok {
		return
	}
	copied := make([]*model.FileInfo, 0, len(files))
	for _, f := range files {
		if f != nil {
			fi := *f
			copied = append(copied, &fi)
		}
	}
	s.filesEmojis.filesByPost[postId] = copied
}

// ReceivedFilesForPost stores the files of the post.
// Handles RECEIVED_FILES_FOR_POST.
func (s *MemStore) ReceivedFilesForPost(postId string, files []*model.FileInfo) {
	s.dispatchPostAction(store.FilesReceivedFilesForPost, &store.FilesForPostPayload{PostId: postId, Files: files})
}

// ReceivedCustomEmoji stores the emoji if it is not stored yet.
// Handles RECEIVED_CUSTOM_EMOJI.
func (s *MemStore) ReceivedCustomEmoji(emoji *model.Emoji) {
	s.dispatchPostAction(store.EmojisReceivedCustomEmoji, emoji)
}

// ReceivedCustomEmojis stores the emojis that are not stored yet.
// Handles RECEIVED_CUSTOM_EMOJIS.
func (s *MemStore) ReceivedCustomEmojis(emojis []*model.Emoji) {
	s.dispatchPostAction(store.EmojisReceivedCustomEmojis, emojis)
}

// filesEmojisReducers returns the reducers of the slice by action type.
func filesEmojisReducers() map[store.ActionType]reducerFn {
	removePost := func(s *MemStore, a store.Action) {
		if p, ok := a.Data.(*model.Post); ok && p != nil {
			s.filesEmojis.removePost(p.Id)
		}
	}
	return map[store.ActionType]reducerFn{
		store.FilesReceivedFilesForPost: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(*store.FilesForPostPayload); ok {
				s.receivedFilesForPostLocked(p.PostId, p.Files)
			}
		},
		store.EmojisReceivedCustomEmoji: func(s *MemStore, a store.Action) {
			if e, ok := a.Data.(*model.Emoji); ok {
				s.filesEmojis.addEmoji(e)
			}
		},
		store.EmojisReceivedCustomEmojis: func(s *MemStore, a store.Action) {
			if es, ok := a.Data.([]*model.Emoji); ok {
				for _, e := range es {
					s.filesEmojis.addEmoji(e)
				}
			}
		},
		store.PostsPostDeleted: removePost,
		store.PostsPostRemoved: removePost,
		store.UsersLogoutSuccess: func(s *MemStore, _ store.Action) {
			s.filesEmojis.reset()
		},
	}
}
