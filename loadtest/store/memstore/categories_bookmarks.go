// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

// Mirrors W/reducers/entities/channel_categories.ts and channel_bookmarks.ts.

import (
	"errors"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"

	"github.com/mattermost/mattermost/server/public/model"
)

func (s *MemStore) SetCategories(teamID string, sidebarCategories *model.OrderedSidebarCategories) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	teamCat := make(map[string]*model.SidebarCategoryWithChannels)
	for _, cat := range sidebarCategories.Categories {
		teamCat[cat.SidebarCategory.Id] = cat
	}
	s.categoriesBookmarks.categories[teamID] = teamCat
	return nil
}

// categoriesBookmarksState holds the channel categories and channel bookmarks slices.
type categoriesBookmarksState struct {
	// categories maps team id -> category id -> category.
	categories map[string]map[string]*model.SidebarCategoryWithChannels
	// bookmarks maps bookmark id -> bookmark.
	bookmarks map[string]*model.ChannelBookmarkWithFileInfo
}

// reset empties the slices (LOGOUT_SUCCESS).
func (c *categoriesBookmarksState) reset() {
	c.categories = map[string]map[string]*model.SidebarCategoryWithChannels{}
	c.bookmarks = map[string]*model.ChannelBookmarkWithFileInfo{}
}

// ChannelBookmarks returns all bookmarks for the specified channel.
func (s *MemStore) ChannelBookmarks(channelId string) []*model.ChannelBookmarkWithFileInfo {
	s.lock.RLock()
	defer s.lock.RUnlock()

	var bookmarks []*model.ChannelBookmarkWithFileInfo
	for _, b := range s.categoriesBookmarks.bookmarks {
		if b.ChannelId == channelId {
			bookmarks = append(bookmarks, b)
		}
	}
	return bookmarks
}

// SetChannelBookmarks stores the given bookmarks.
func (s *MemStore) SetChannelBookmarks(bookmarks []*model.ChannelBookmarkWithFileInfo) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	for _, bookmark := range bookmarks {
		if bookmark == nil {
			return errors.New("memstore: bookmark should not be nil")
		}
		s.categoriesBookmarks.bookmarks[bookmark.Id] = bookmark
	}

	return nil
}

// AddChannelBookmark stores the bookmark.
func (s *MemStore) AddChannelBookmark(bookmark *model.ChannelBookmarkWithFileInfo) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	if bookmark == nil {
		return errors.New("memstore: bookmark should not be nil")
	}

	s.categoriesBookmarks.bookmarks[bookmark.Id] = bookmark
	return nil
}

// UpdateChannelBookmark updates a given bookmark.
func (s *MemStore) UpdateChannelBookmark(bookmark *model.ChannelBookmarkWithFileInfo) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	if bookmark == nil {
		return errors.New("memstore: bookmark should not be nil")
	}

	if s.categoriesBookmarks.bookmarks[bookmark.Id] == nil {
		return errors.New("memstore: bookmark not found")
	}

	s.categoriesBookmarks.bookmarks[bookmark.Id] = bookmark

	return nil
}

// DeleteChannelBookmark deletes a given bookmark.
func (s *MemStore) DeleteChannelBookmark(bookmarkId string) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	if bookmarkId == "" {
		return errors.New("memstore: bookmarkId should not be empty")
	}

	if s.categoriesBookmarks.bookmarks[bookmarkId] == nil {
		return errors.New("memstore: bookmark not found")
	}

	delete(s.categoriesBookmarks.bookmarks, bookmarkId)
	return nil
}

// categoriesBookmarksReducers returns the reducers of the slice by action type.
func categoriesBookmarksReducers() map[store.ActionType]reducerFn {
	return map[store.ActionType]reducerFn{}
}
