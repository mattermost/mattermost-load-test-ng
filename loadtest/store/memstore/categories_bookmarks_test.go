// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

import (
	"fmt"
	"testing"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"

	"github.com/mattermost/mattermost/server/public/model"

	"github.com/stretchr/testify/require"
)

func chCategory(id, teamId string, typ model.SidebarCategoryType, channels ...string) *model.SidebarCategoryWithChannels {
	return &model.SidebarCategoryWithChannels{
		SidebarCategory: model.SidebarCategory{Id: id, TeamId: teamId, Type: typ, DisplayName: id},
		Channels:        channels,
	}
}

func chBookmark(id, channelId string, sortOrder int64) *model.ChannelBookmarkWithFileInfo {
	return &model.ChannelBookmarkWithFileInfo{ChannelBookmark: &model.ChannelBookmark{Id: id, ChannelId: channelId, SortOrder: sortOrder, DisplayName: id}}
}

func bookmarkIds(bs []*model.ChannelBookmarkWithFileInfo) []string {
	var ids []string
	for _, b := range bs {
		ids = append(ids, b.Id)
	}
	return ids
}

func TestReducer_RECEIVED_CATEGORIES(t *testing.T) {
	s := newStore(t)
	s.Dispatch(store.Action{Type: store.CategoriesReceivedCategories, Data: store.CategoriesPayload{
		Categories: []*model.SidebarCategoryWithChannels{
			chCategory("fav", "t1", model.SidebarCategoryFavorites, "a"),
			chCategory("chs", "t1", model.SidebarCategoryChannels, "b"),
			chCategory("chs2", "t2", model.SidebarCategoryChannels, "c"),
		},
	}})

	cat, ok := s.CategoryInTeamByType("t1", model.SidebarCategoryFavorites)
	require.True(t, ok)
	require.Equal(t, "fav", cat.Id)
	cat, ok = s.CategoryInTeamByType("t2", model.SidebarCategoryChannels)
	require.True(t, ok)
	require.Equal(t, "chs2", cat.Id)
	_, ok = s.CategoryInTeamByType("t2", model.SidebarCategoryFavorites)
	require.False(t, ok)

	t.Run("merges", func(t *testing.T) {
		s.ReceivedCategories([]*model.SidebarCategoryWithChannels{chCategory("fav", "t1", model.SidebarCategoryFavorites, "a", "z")}, false)
		cat, _ := s.CategoryInTeamByType("t1", model.SidebarCategoryFavorites)
		require.Equal(t, []string{"a", "z"}, cat.Channels)
		_, ok := s.CategoryInTeamByType("t1", model.SidebarCategoryChannels)
		require.True(t, ok, "the other categories stay")
	})

	t.Run("web socket keeps the collapsed state", func(t *testing.T) {
		c := chCategory("fav", "t1", model.SidebarCategoryFavorites, "a")
		c.Collapsed = true
		s.ReceivedCategories([]*model.SidebarCategoryWithChannels{c}, false)

		c2 := chCategory("fav", "t1", model.SidebarCategoryFavorites, "a")
		c2.Collapsed = false
		s.ReceivedCategories([]*model.SidebarCategoryWithChannels{c2}, true)
		cat, _ := s.CategoryInTeamByType("t1", model.SidebarCategoryFavorites)
		require.True(t, cat.Collapsed)

		s.ReceivedCategories([]*model.SidebarCategoryWithChannels{c2}, false)
		cat, _ = s.CategoryInTeamByType("t1", model.SidebarCategoryFavorites)
		require.False(t, cat.Collapsed)
	})

	t.Run("does not alias the caller", func(t *testing.T) {
		in := chCategory("x", "t3", model.SidebarCategoryCustom, "a")
		s.ReceivedCategory(in)
		in.Channels[0] = "mutated"
		cat, ok := s.CategoryInTeamWithChannel("t3", "a")
		require.True(t, ok)
		cat.Channels[0] = "mutated"
		_, ok = s.CategoryInTeamWithChannel("t3", "a")
		require.True(t, ok)
	})
}

func TestReducer_RECEIVED_CATEGORY(t *testing.T) {
	s := newStore(t)
	s.Dispatch(store.Action{Type: store.CategoriesReceivedCategory, Data: chCategory("c", "t1", model.SidebarCategoryCustom, "a")})
	s.Dispatch(store.Action{Type: store.CategoriesReceivedCategory, Data: chCategory("c", "t1", model.SidebarCategoryCustom, "b")})
	cat, ok := s.CategoryInTeamWithChannel("t1", "b")
	require.True(t, ok)
	require.Equal(t, "c", cat.Id)
	_, ok = s.CategoryInTeamWithChannel("t1", "a")
	require.False(t, ok)
	_, ok = s.CategoryInTeamWithChannel("t2", "b")
	require.False(t, ok, "other teams do not see it")
}

func TestReducer_RECEIVED_CATEGORY_ORDER(t *testing.T) {
	s := newStore(t)
	order := []string{"a", "b"}
	s.Dispatch(store.Action{Type: store.CategoriesReceivedCategoryOrder, Data: store.CategoryOrderPayload{TeamId: "t1", Order: order}})
	order[0] = "mutated"
	require.Equal(t, []string{"a", "b"}, s.CategoryIdsForTeam("t1"))
	require.Empty(t, s.CategoryIdsForTeam("t2"))

	// Replace.
	s.ReceivedCategoryOrder("t1", []string{"b"})
	require.Equal(t, []string{"b"}, s.CategoryIdsForTeam("t1"))
}

func TestReducer_CATEGORY_DELETED(t *testing.T) {
	s := newStore(t)
	s.ReceivedCategories([]*model.SidebarCategoryWithChannels{
		chCategory("a", "t1", model.SidebarCategoryCustom, "x"),
		chCategory("b", "t1", model.SidebarCategoryCustom, "y"),
	}, false)
	s.ReceivedCategoryOrder("t1", []string{"a", "b"})
	s.ReceivedCategoryOrder("t2", []string{"c"})

	s.Dispatch(store.Action{Type: store.CategoriesCategoryDeleted, Data: "a"})
	_, ok := s.CategoryInTeamWithChannel("t1", "x")
	require.False(t, ok)
	_, ok = s.CategoryInTeamWithChannel("t1", "y")
	require.True(t, ok)
	require.Equal(t, []string{"b"}, s.CategoryIdsForTeam("t1"))
	require.Equal(t, []string{"c"}, s.CategoryIdsForTeam("t2"))

	// Deleting the last category of a team drops the team entry.
	s.CategoryDeleted("b")
	s.lock.RLock()
	require.Empty(t, s.categoriesBookmarks.categories)
	s.lock.RUnlock()
	s.CategoryDeleted("unknown")
}

func TestReducer_RECEIVED_BOOKMARKS(t *testing.T) {
	s := newStore(t)
	s.Dispatch(store.Action{Type: store.BookmarksReceivedBookmarks, Data: store.BookmarksPayload{
		ChannelId: "ch",
		Bookmarks: []*model.ChannelBookmarkWithFileInfo{chBookmark("b3", "ch", 3), chBookmark("b1", "ch", 1), chBookmark("b2", "ch", 2)},
	}})
	require.Equal(t, []string{"b1", "b2", "b3"}, bookmarkIds(s.ChannelBookmarks("ch")))
	require.Empty(t, s.ChannelBookmarks("other"))

	// Merge: absent bookmarks stay, present ones are replaced.
	updated := chBookmark("b1", "ch", 10)
	updated.DisplayName = "new"
	s.ReceivedBookmarks("ch", []*model.ChannelBookmarkWithFileInfo{updated, nil})
	got := s.ChannelBookmarks("ch")
	require.Equal(t, []string{"b2", "b3", "b1"}, bookmarkIds(got))
	require.Equal(t, "new", got[2].DisplayName)

	// Selectors return copies, and the store keeps no pointer of the input.
	got[0].DisplayName = "mutated"
	updated.DisplayName = "mutated"
	require.Equal(t, "b2", s.ChannelBookmarks("ch")[0].DisplayName)
	require.Equal(t, "new", s.ChannelBookmarks("ch")[2].DisplayName)

	// Ties are sorted by id.
	s.ReceivedBookmarks("ch2", []*model.ChannelBookmarkWithFileInfo{chBookmark("y", "ch2", 1), chBookmark("x", "ch2", 1)})
	require.Equal(t, []string{"x", "y"}, bookmarkIds(s.ChannelBookmarks("ch2")))
}

func TestReducer_RECEIVED_BOOKMARK_and_BOOKMARK_DELETED(t *testing.T) {
	s := newStore(t)
	s.Dispatch(store.Action{Type: store.BookmarksReceivedBookmark, Data: chBookmark("b1", "ch", 1)})
	s.Dispatch(store.Action{Type: store.BookmarksReceivedBookmark, Data: chBookmark("b1", "ch", 5)})
	got := s.ChannelBookmarks("ch")
	require.Len(t, got, 1)
	require.Equal(t, int64(5), got[0].SortOrder)

	s.Dispatch(store.Action{Type: store.BookmarksBookmarkDeleted, Data: chBookmark("b1", "ch", 0)})
	require.Empty(t, s.ChannelBookmarks("ch"))
	s.lock.RLock()
	require.Empty(t, s.categoriesBookmarks.bookmarks, "empty channels are dropped")
	s.lock.RUnlock()

	// Deleting an unknown bookmark is a no-op.
	s.BookmarkDeleted("ch", "nope")
	s.BookmarkDeleted("nope", "nope")
}

func TestCategoriesBookmarksLegacy(t *testing.T) {
	s := newStore(t)

	require.Error(t, s.SetCategories("t1", nil))
	require.NoError(t, s.SetCategories("t1", &model.OrderedSidebarCategories{
		Categories: model.SidebarCategoriesWithChannels{chCategory("a", "t1", model.SidebarCategoryCustom, "x")},
		Order:      model.SidebarCategoryOrder{"a"},
	}))
	// Replace: the old categories go away, and the order is stored.
	require.NoError(t, s.SetCategories("t1", &model.OrderedSidebarCategories{
		Categories: model.SidebarCategoriesWithChannels{chCategory("b", "t1", model.SidebarCategoryCustom, "y")},
		Order:      model.SidebarCategoryOrder{"b"},
	}))
	_, ok := s.CategoryInTeamWithChannel("t1", "x")
	require.False(t, ok)
	_, ok = s.CategoryInTeamWithChannel("t1", "y")
	require.True(t, ok)
	require.Equal(t, []string{"b"}, s.CategoryIdsForTeam("t1"))
	rc, err := s.RandomCategory("t1")
	require.NoError(t, err)
	require.Equal(t, "b", rc.Id)

	t.Run("bookmarks", func(t *testing.T) {
		require.Error(t, s.AddChannelBookmark(nil))
		require.Error(t, s.UpdateChannelBookmark(nil))
		require.Error(t, s.SetChannelBookmarks([]*model.ChannelBookmarkWithFileInfo{nil}))
		require.Error(t, s.DeleteChannelBookmark(""))
		require.Error(t, s.DeleteChannelBookmark("nope"))
		require.Error(t, s.UpdateChannelBookmark(chBookmark("nope", "ch", 1)))

		require.NoError(t, s.SetChannelBookmarks([]*model.ChannelBookmarkWithFileInfo{chBookmark("b1", "ch", 2), chBookmark("b2", "ch2", 1)}))
		require.NoError(t, s.AddChannelBookmark(chBookmark("b3", "ch", 1)))
		require.Equal(t, []string{"b3", "b1"}, bookmarkIds(s.ChannelBookmarks("ch")))

		// An update may move the bookmark to another channel.
		require.NoError(t, s.UpdateChannelBookmark(chBookmark("b1", "ch2", 7)))
		require.Equal(t, []string{"b3"}, bookmarkIds(s.ChannelBookmarks("ch")))
		require.Equal(t, []string{"b2", "b1"}, bookmarkIds(s.ChannelBookmarks("ch2")))

		require.NoError(t, s.DeleteChannelBookmark("b2"))
		require.Equal(t, []string{"b1"}, bookmarkIds(s.ChannelBookmarks("ch2")))
	})
}

// TestCategoriesBookmarksWrapperEquivalence checks that the legacy calls and
// the new reducers leave the store in the same state.
func TestCategoriesBookmarksWrapperEquivalence(t *testing.T) {
	cats := []*model.SidebarCategoryWithChannels{
		chCategory("fav", "t1", model.SidebarCategoryFavorites, "a"),
		chCategory("chs", "t1", model.SidebarCategoryChannels, "b", "c"),
	}
	order := []string{"chs", "fav"}
	bookmarks := []*model.ChannelBookmarkWithFileInfo{chBookmark("b1", "ch", 2), chBookmark("b2", "ch", 1), chBookmark("b3", "ch2", 1)}

	legacy := newStore(t)
	require.NoError(t, legacy.SetCategories("t1", &model.OrderedSidebarCategories{Categories: cats, Order: order}))
	require.NoError(t, legacy.SetChannelBookmarks(bookmarks))
	require.NoError(t, legacy.DeleteChannelBookmark("b3"))

	reduced := newStore(t)
	reduced.BatchActions(
		store.Action{Type: store.CategoriesReceivedCategories, Data: store.CategoriesPayload{Categories: cats}},
		store.Action{Type: store.CategoriesReceivedCategoryOrder, Data: store.CategoryOrderPayload{TeamId: "t1", Order: order}},
		store.Action{Type: store.BookmarksReceivedBookmarks, Data: store.BookmarksPayload{ChannelId: "ch", Bookmarks: bookmarks[:2]}},
		store.Action{Type: store.BookmarksReceivedBookmark, Data: bookmarks[2]},
		store.Action{Type: store.BookmarksBookmarkDeleted, Data: bookmarks[2]},
	)

	require.Equal(t, legacy.CategoryIdsForTeam("t1"), reduced.CategoryIdsForTeam("t1"))
	for _, typ := range []model.SidebarCategoryType{model.SidebarCategoryFavorites, model.SidebarCategoryChannels, model.SidebarCategoryDirectMessages} {
		x, okx := legacy.CategoryInTeamByType("t1", typ)
		y, oky := reduced.CategoryInTeamByType("t1", typ)
		require.Equal(t, okx, oky)
		require.Equal(t, x, y)
	}
	for _, ch := range []string{"a", "b", "c", "d"} {
		x, okx := legacy.CategoryInTeamWithChannel("t1", ch)
		y, oky := reduced.CategoryInTeamWithChannel("t1", ch)
		require.Equal(t, okx, oky)
		require.Equal(t, x, y)
	}
	for _, ch := range []string{"ch", "ch2"} {
		require.Equal(t, legacy.ChannelBookmarks(ch), reduced.ChannelBookmarks(ch))
	}
}

// TestMemoryBounds_CategoriesBookmarks checks that the data held for channels
// and teams is released when leaving them.
func TestMemoryBounds_CategoriesBookmarks(t *testing.T) {
	s := newStore(t)
	for i := 0; i < 20000; i++ {
		ch := fmt.Sprintf("ch%d", i)
		team := fmt.Sprintf("t%d", i%5)
		s.ReceivedChannel(&model.Channel{Id: ch, TeamId: team})
		s.ReceivedBookmark(chBookmark("b"+ch, ch, 1))
		s.ReceivedCategory(chCategory("cat"+team, team, model.SidebarCategoryChannels, ch))
		s.LeaveChannel(ch)
	}
	s.lock.RLock()
	defer s.lock.RUnlock()
	require.Empty(t, s.categoriesBookmarks.bookmarks)
	require.Len(t, s.categoriesBookmarks.categories, 5)
	for _, teamCat := range s.categoriesBookmarks.categories {
		for _, c := range teamCat {
			require.Empty(t, c.Channels)
		}
	}

	s.lock.RUnlock()
	s.lock.Lock()
	for i := 0; i < 5; i++ {
		s.categoriesLeaveTeamLocked(fmt.Sprintf("t%d", i))
	}
	s.lock.Unlock()
	s.lock.RLock()
	require.Empty(t, s.categoriesBookmarks.categories)
	require.Empty(t, s.categoriesBookmarks.orderByTeam)
}
