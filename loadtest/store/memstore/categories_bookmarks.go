// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

// Mirrors W/reducers/entities/channel_categories.ts and channel_bookmarks.ts,
// and the matching selectors.

import (
	"errors"
	"slices"
	"sort"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"

	"github.com/mattermost/mattermost/server/public/model"
)

// categoriesBookmarksState holds the channel categories and channel bookmarks slices.
type categoriesBookmarksState struct {
	// categories maps team id -> category id -> category (byId in the webapp,
	// grouped by team).
	categories map[string]map[string]*model.SidebarCategoryWithChannels
	// orderByTeam maps team id -> ordered category ids.
	orderByTeam map[string][]string
	// bookmarks maps channel id -> bookmark id -> bookmark.
	bookmarks map[string]map[string]*model.ChannelBookmarkWithFileInfo
}

// reset empties the slices (LOGOUT_SUCCESS).
func (c *categoriesBookmarksState) reset() {
	c.categories = map[string]map[string]*model.SidebarCategoryWithChannels{}
	c.orderByTeam = map[string][]string{}
	c.bookmarks = map[string]map[string]*model.ChannelBookmarkWithFileInfo{}
}

// copyCategory returns a copy of the category that shares nothing with it.
func copyCategory(c *model.SidebarCategoryWithChannels) *model.SidebarCategoryWithChannels {
	cp := *c
	cp.Channels = slices.Clone(c.Channels)
	return &cp
}

// copyBookmark returns a copy of the bookmark that shares nothing with it.
func copyBookmark(b *model.ChannelBookmarkWithFileInfo) *model.ChannelBookmarkWithFileInfo {
	cp := &model.ChannelBookmarkWithFileInfo{}
	if b.ChannelBookmark != nil {
		bm := *b.ChannelBookmark
		cp.ChannelBookmark = &bm
	}
	if b.FileInfo != nil {
		fi := *b.FileInfo
		cp.FileInfo = &fi
	}
	return cp
}

// ---------------------------------------------------------------------------
// Categories reducers. The callers hold s.lock.
// ---------------------------------------------------------------------------

// setCategoryLocked stores a copy of the category in the given team.
// If keepCollapsed is set, the collapsed state of the stored category is kept.
func (s *MemStore) setCategoryLocked(teamId string, category *model.SidebarCategoryWithChannels, keepCollapsed bool) {
	teamCat := s.categoriesBookmarks.categories[teamId]
	if teamCat == nil {
		teamCat = map[string]*model.SidebarCategoryWithChannels{}
		s.categoriesBookmarks.categories[teamId] = teamCat
	}
	c := copyCategory(category)
	if existing, ok := teamCat[category.Id]; ok && keepCollapsed {
		c.Collapsed = existing.Collapsed
	}
	teamCat[category.Id] = c
}

// receivedCategoriesLocked handles RECEIVED_CATEGORIES.
func (s *MemStore) receivedCategoriesLocked(categories []*model.SidebarCategoryWithChannels, isWebSocket bool) {
	for _, category := range categories {
		if category != nil {
			s.setCategoryLocked(category.TeamId, category, isWebSocket)
		}
	}
}

// receivedCategoryLocked handles RECEIVED_CATEGORY.
func (s *MemStore) receivedCategoryLocked(category *model.SidebarCategoryWithChannels) {
	if category != nil {
		s.setCategoryLocked(category.TeamId, category, false)
	}
}

// receivedCategoryOrderLocked handles RECEIVED_CATEGORY_ORDER.
func (s *MemStore) receivedCategoryOrderLocked(teamId string, order []string) {
	s.categoriesBookmarks.orderByTeam[teamId] = slices.Clone(order)
}

// categoryDeletedLocked handles CATEGORY_DELETED.
func (s *MemStore) categoryDeletedLocked(categoryId string) {
	for teamId, teamCat := range s.categoriesBookmarks.categories {
		delete(teamCat, categoryId)
		if len(teamCat) == 0 {
			delete(s.categoriesBookmarks.categories, teamId)
		}
	}
	for teamId, order := range s.categoriesBookmarks.orderByTeam {
		s.categoriesBookmarks.orderByTeam[teamId] = slices.DeleteFunc(order, func(id string) bool { return id == categoryId })
	}
}

// removeChannelFromCategoriesLocked is the categories part of LEAVE_CHANNEL.
func (s *MemStore) removeChannelFromCategoriesLocked(channelId string) {
	for _, teamCat := range s.categoriesBookmarks.categories {
		for _, category := range teamCat {
			category.Channels = slices.DeleteFunc(category.Channels, func(id string) bool { return id == channelId })
		}
	}
}

// categoriesLeaveTeamLocked is the categories part of LEAVE_TEAM.
func (s *MemStore) categoriesLeaveTeamLocked(teamId string) {
	delete(s.categoriesBookmarks.categories, teamId)
	delete(s.categoriesBookmarks.orderByTeam, teamId)
}

// ---------------------------------------------------------------------------
// Bookmarks reducers. The callers hold s.lock.
// ---------------------------------------------------------------------------

// setBookmarkLocked stores a copy of the bookmark in the given channel.
func (s *MemStore) setBookmarkLocked(channelId string, bookmark *model.ChannelBookmarkWithFileInfo) {
	byId := s.categoriesBookmarks.bookmarks[channelId]
	if byId == nil {
		byId = map[string]*model.ChannelBookmarkWithFileInfo{}
		s.categoriesBookmarks.bookmarks[channelId] = byId
	}
	byId[bookmark.Id] = copyBookmark(bookmark)
}

// receivedBookmarksLocked handles RECEIVED_BOOKMARKS.
func (s *MemStore) receivedBookmarksLocked(channelId string, bookmarks []*model.ChannelBookmarkWithFileInfo) {
	for _, bookmark := range bookmarks {
		if bookmark != nil && bookmark.ChannelBookmark != nil {
			s.setBookmarkLocked(channelId, bookmark)
		}
	}
}

// receivedBookmarkLocked handles RECEIVED_BOOKMARK.
func (s *MemStore) receivedBookmarkLocked(bookmark *model.ChannelBookmarkWithFileInfo) {
	if bookmark != nil && bookmark.ChannelBookmark != nil {
		s.setBookmarkLocked(bookmark.ChannelId, bookmark)
	}
}

// bookmarkDeletedLocked handles BOOKMARK_DELETED. It reports whether the
// bookmark was stored.
func (s *MemStore) bookmarkDeletedLocked(channelId, bookmarkId string) bool {
	byId := s.categoriesBookmarks.bookmarks[channelId]
	if _, ok := byId[bookmarkId]; !ok {
		return false
	}
	delete(byId, bookmarkId)
	if len(byId) == 0 {
		delete(s.categoriesBookmarks.bookmarks, channelId)
	}
	return true
}

// findBookmarkChannelLocked returns the id of the channel holding the bookmark.
func (s *MemStore) findBookmarkChannelLocked(bookmarkId string) (string, bool) {
	for channelId, byId := range s.categoriesBookmarks.bookmarks {
		if _, ok := byId[bookmarkId]; ok {
			return channelId, true
		}
	}
	return "", false
}

// ---------------------------------------------------------------------------
// Typed reducers.
// ---------------------------------------------------------------------------

// ReceivedCategories merges the categories, each in the team it belongs to.
// Handles RECEIVED_CATEGORIES.
func (s *MemStore) ReceivedCategories(categories []*model.SidebarCategoryWithChannels, isWebSocket bool) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedCategoriesLocked(categories, isWebSocket)
}

// ReceivedCategory stores a category.
// Handles RECEIVED_CATEGORY.
func (s *MemStore) ReceivedCategory(category *model.SidebarCategoryWithChannels) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedCategoryLocked(category)
}

// ReceivedCategoryOrder stores the order of the categories of a team.
// Handles RECEIVED_CATEGORY_ORDER.
func (s *MemStore) ReceivedCategoryOrder(teamId string, order []string) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedCategoryOrderLocked(teamId, order)
}

// CategoryDeleted removes a category and its place in the order.
// Handles CATEGORY_DELETED.
func (s *MemStore) CategoryDeleted(categoryId string) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.categoryDeletedLocked(categoryId)
}

// ReceivedBookmarks merges the bookmarks of a channel.
// Handles RECEIVED_BOOKMARKS.
func (s *MemStore) ReceivedBookmarks(channelId string, bookmarks []*model.ChannelBookmarkWithFileInfo) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedBookmarksLocked(channelId, bookmarks)
}

// ReceivedBookmark stores a bookmark.
// Handles RECEIVED_BOOKMARK.
func (s *MemStore) ReceivedBookmark(bookmark *model.ChannelBookmarkWithFileInfo) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.receivedBookmarkLocked(bookmark)
}

// BookmarkDeleted removes a bookmark.
// Handles BOOKMARK_DELETED.
func (s *MemStore) BookmarkDeleted(channelId, bookmarkId string) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.bookmarkDeletedLocked(channelId, bookmarkId)
}

// ---------------------------------------------------------------------------
// Legacy API, kept as wrappers over the reducers.
// ---------------------------------------------------------------------------

// SetCategories replaces the categories and their order for the given team.
func (s *MemStore) SetCategories(teamID string, sidebarCategories *model.OrderedSidebarCategories) error {
	if sidebarCategories == nil {
		return errors.New("memstore: sidebarCategories should not be nil")
	}

	s.lock.Lock()
	defer s.lock.Unlock()

	delete(s.categoriesBookmarks.categories, teamID)
	for _, cat := range sidebarCategories.Categories {
		s.setCategoryLocked(teamID, cat, false)
	}
	s.receivedCategoryOrderLocked(teamID, sidebarCategories.Order)
	return nil
}

// ChannelBookmarks returns all bookmarks for the specified channel, sorted by
// their sort order.
func (s *MemStore) ChannelBookmarks(channelId string) []*model.ChannelBookmarkWithFileInfo {
	s.lock.RLock()
	defer s.lock.RUnlock()

	var bookmarks []*model.ChannelBookmarkWithFileInfo
	for _, b := range s.categoriesBookmarks.bookmarks[channelId] {
		bookmarks = append(bookmarks, copyBookmark(b))
	}
	sort.Slice(bookmarks, func(i, j int) bool {
		if bookmarks[i].SortOrder != bookmarks[j].SortOrder {
			return bookmarks[i].SortOrder < bookmarks[j].SortOrder
		}
		return bookmarks[i].Id < bookmarks[j].Id
	})
	return bookmarks
}

// SetChannelBookmarks stores the given bookmarks.
func (s *MemStore) SetChannelBookmarks(bookmarks []*model.ChannelBookmarkWithFileInfo) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	for _, bookmark := range bookmarks {
		if bookmark == nil || bookmark.ChannelBookmark == nil {
			return errors.New("memstore: bookmark should not be nil")
		}
		s.receivedBookmarkLocked(bookmark)
	}

	return nil
}

// AddChannelBookmark stores the bookmark.
func (s *MemStore) AddChannelBookmark(bookmark *model.ChannelBookmarkWithFileInfo) error {
	if bookmark == nil || bookmark.ChannelBookmark == nil {
		return errors.New("memstore: bookmark should not be nil")
	}

	s.ReceivedBookmark(bookmark)
	return nil
}

// UpdateChannelBookmark updates a given bookmark.
func (s *MemStore) UpdateChannelBookmark(bookmark *model.ChannelBookmarkWithFileInfo) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	if bookmark == nil || bookmark.ChannelBookmark == nil {
		return errors.New("memstore: bookmark should not be nil")
	}

	channelId, ok := s.findBookmarkChannelLocked(bookmark.Id)
	if !ok {
		return errors.New("memstore: bookmark not found")
	}

	// The bookmark may have moved to another channel.
	s.bookmarkDeletedLocked(channelId, bookmark.Id)
	s.receivedBookmarkLocked(bookmark)

	return nil
}

// DeleteChannelBookmark deletes a given bookmark.
func (s *MemStore) DeleteChannelBookmark(bookmarkId string) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	if bookmarkId == "" {
		return errors.New("memstore: bookmarkId should not be empty")
	}

	channelId, ok := s.findBookmarkChannelLocked(bookmarkId)
	if !ok {
		return errors.New("memstore: bookmark not found")
	}

	s.bookmarkDeletedLocked(channelId, bookmarkId)
	return nil
}

// ---------------------------------------------------------------------------
// Selectors.
// ---------------------------------------------------------------------------

// CategoryIdsForTeam returns the ordered ids of the categories of the team.
func (s *MemStore) CategoryIdsForTeam(teamId string) []string {
	s.lock.RLock()
	defer s.lock.RUnlock()
	return slices.Clone(s.categoriesBookmarks.orderByTeam[teamId])
}

// CategoryInTeamByType returns the first category of the given type in the team.
func (s *MemStore) CategoryInTeamByType(teamId string, categoryType model.SidebarCategoryType) (model.SidebarCategoryWithChannels, bool) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	for _, category := range s.categoriesBookmarks.categories[teamId] {
		if category.Type == categoryType {
			return *copyCategory(category), true
		}
	}
	return model.SidebarCategoryWithChannels{}, false
}

// CategoryInTeamWithChannel returns the category of the team holding the channel.
func (s *MemStore) CategoryInTeamWithChannel(teamId, channelId string) (model.SidebarCategoryWithChannels, bool) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	for _, category := range s.categoriesBookmarks.categories[teamId] {
		if slices.Contains(category.Channels, channelId) {
			return *copyCategory(category), true
		}
	}
	return model.SidebarCategoryWithChannels{}, false
}

// categoriesBookmarksReducers returns the reducers of the slice by action type.
func categoriesBookmarksReducers() map[store.ActionType]reducerFn {
	return map[store.ActionType]reducerFn{
		store.CategoriesReceivedCategories: func(s *MemStore, a store.Action) {
			switch p := a.Data.(type) {
			case store.CategoriesPayload:
				s.receivedCategoriesLocked(p.Categories, p.IsWebSocket)
			case []*model.SidebarCategoryWithChannels:
				s.receivedCategoriesLocked(p, false)
			}
		},
		store.CategoriesReceivedCategory: func(s *MemStore, a store.Action) {
			if c, ok := a.Data.(*model.SidebarCategoryWithChannels); ok {
				s.receivedCategoryLocked(c)
			}
		},
		store.CategoriesReceivedCategoryOrder: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(store.CategoryOrderPayload); ok {
				s.receivedCategoryOrderLocked(p.TeamId, p.Order)
			}
		},
		store.CategoriesCategoryDeleted: func(s *MemStore, a store.Action) {
			if id, ok := a.Data.(string); ok {
				s.categoryDeletedLocked(id)
			}
		},
		store.BookmarksReceivedBookmarks: func(s *MemStore, a store.Action) {
			if p, ok := a.Data.(store.BookmarksPayload); ok {
				s.receivedBookmarksLocked(p.ChannelId, p.Bookmarks)
			}
		},
		store.BookmarksReceivedBookmark: func(s *MemStore, a store.Action) {
			if b, ok := a.Data.(*model.ChannelBookmarkWithFileInfo); ok {
				s.receivedBookmarkLocked(b)
			}
		},
		store.BookmarksBookmarkDeleted: func(s *MemStore, a store.Action) {
			if b, ok := a.Data.(*model.ChannelBookmarkWithFileInfo); ok && b != nil && b.ChannelBookmark != nil {
				s.bookmarkDeletedLocked(b.ChannelId, b.Id)
			}
		},
	}
}
