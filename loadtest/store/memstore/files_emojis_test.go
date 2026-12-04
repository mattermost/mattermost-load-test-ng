// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

import (
	"testing"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/stretchr/testify/require"
)

func TestReducer_RECEIVED_FILES_FOR_POST(t *testing.T) {
	s := newPostsTestStore(t, 10, false)
	s.ReceivedPost(&model.Post{Id: "p", Metadata: &model.PostMetadata{Files: []*model.FileInfo{{Id: "meta"}}}})
	s.ReceivedPost(&model.Post{Id: "nometa"})

	// Without received files, the metadata is used.
	files, err := s.FileInfoForPost("p")
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Equal(t, "meta", files[0].Id)

	in := &model.FileInfo{Id: "f1", PostId: "p"}
	s.ReceivedFilesForPost("p", []*model.FileInfo{in, nil})
	// Replaces, and copies.
	in.Name = "changed"
	files, err = s.FileInfoForPost("p")
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Equal(t, "f1", files[0].Id)
	require.Empty(t, files[0].Name)

	// Files of unknown posts are not stored.
	s.ReceivedFilesForPost("unknown", []*model.FileInfo{{Id: "x"}})
	_, err = s.FileInfoForPost("unknown")
	require.ErrorIs(t, err, ErrPostNotFound)
	s.lock.RLock()
	require.Len(t, s.filesEmojis.filesByPost, 1)
	s.lock.RUnlock()

	files, err = s.FileInfoForPost("nometa")
	require.NoError(t, err)
	require.Nil(t, files)
}

func TestReducer_RECEIVED_CUSTOM_EMOJI(t *testing.T) {
	s := newPostsTestStore(t, 10, false)
	s.ReceivedCustomEmoji(&model.Emoji{Id: "1", Name: "a"})
	s.ReceivedCustomEmoji(&model.Emoji{Id: "1", Name: "renamed"})
	s.ReceivedCustomEmoji(nil)
	s.ReceivedCustomEmojis([]*model.Emoji{{Id: "1"}, {Id: "2", Name: "b"}, nil})

	s.lock.RLock()
	defer s.lock.RUnlock()
	require.Len(t, s.filesEmojis.emojis, 2)
	// Add-if-absent: the first one is kept.
	require.Equal(t, "a", s.filesEmojis.emojis[0].Name)
}

func TestReducer_RECEIVED_CUSTOM_EMOJIS_Dispatch(t *testing.T) {
	s := newPostsTestStore(t, 10, false)
	s.Dispatch(store.Action{Type: store.EmojisReceivedCustomEmojis, Data: []*model.Emoji{{Id: "1", Name: "a"}}})
	e, err := s.RandomEmoji()
	require.NoError(t, err)
	require.Equal(t, "a", e.Name)
}

func TestEmojisWrapperEquivalence(t *testing.T) {
	emojis := []*model.Emoji{{Id: "1", Name: "a"}, {Id: "2", Name: "b"}}
	old := newPostsTestStore(t, 10, false)
	require.NoError(t, old.SetEmojis(emojis))
	typed := newPostsTestStore(t, 10, false)
	typed.ReceivedCustomEmojis(emojis)

	old.lock.RLock()
	defer old.lock.RUnlock()
	typed.lock.RLock()
	defer typed.lock.RUnlock()
	require.Equal(t, old.filesEmojis.emojis, typed.filesEmojis.emojis)
	require.Equal(t, old.filesEmojis.emojiIds, typed.filesEmojis.emojiIds)

	// SetEmojis replaces, ReceivedCustomEmojis merges.
	old.lock.RUnlock()
	require.NoError(t, old.SetEmojis([]*model.Emoji{{Id: "3"}}))
	old.lock.RLock()
	require.Len(t, old.filesEmojis.emojis, 1)
}
