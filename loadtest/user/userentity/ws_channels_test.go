// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package userentity

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/store/memstore"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/stretchr/testify/require"
)

// newBroadcastEvent returns an event with the given broadcast.
func newBroadcastEvent(typ model.WebsocketEventType, teamId, channelId, userId string) *model.WebSocketEvent {
	return model.NewWebSocketEvent(typ, teamId, channelId, userId, nil, "")
}

// addJSON adds the value as the JSON string the server sends.
func addJSON(t *testing.T, ev *model.WebSocketEvent, key string, v any) *model.WebSocketEvent {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	ev.Add(key, string(b))
	return ev
}

func setupChannelsEntity(t *testing.T) (*UserEntity, *memstore.MemStore) {
	t.Helper()
	ue, s := newWSTestEntity(t)
	require.NoError(t, s.SetTeam(&model.Team{Id: "t1"}))
	require.NoError(t, s.SetCurrentTeam(&model.Team{Id: "t1"}))
	s.ReceivedChannel(&model.Channel{Id: "ch1", TeamId: "t1", Type: model.ChannelTypeOpen, TotalMsgCount: 10, TotalMsgCountRoot: 8})
	s.ReceivedMyChannelMember(&model.ChannelMember{ChannelId: "ch1", UserId: "me", MsgCount: 4, MsgCountRoot: 3, MentionCount: 2})
	return ue, s
}

func TestHandleChannelUpdatedEvent(t *testing.T) {
	ue, s := setupChannelsEntity(t)

	ev := newWSEvent(t, model.WebsocketEventChannelUpdated, "channel", &model.Channel{Id: "ch1", TeamId: "t1", DisplayName: "new"}, true)
	ue.wsEventHandlerForTest(ev)
	ch, err := s.Channel("ch1")
	require.NoError(t, err)
	require.Equal(t, "new", ch.DisplayName)

	// Channels that are not stored are not added.
	ev = newWSEvent(t, model.WebsocketEventChannelUpdated, "channel", &model.Channel{Id: "other"}, true)
	ue.wsEventHandlerForTest(ev)
	ch, err = s.Channel("other")
	require.NoError(t, err)
	require.Nil(t, ch)
}

func TestHandleChannelDeletedAndRestoredEvents(t *testing.T) {
	ue, s := setupChannelsEntity(t)

	ev := newWSEvent(t, model.WebsocketEventChannelDeleted, "channel_id", "ch1", false)
	ev.Add("delete_at", float64(1234))
	ue.wsEventHandlerForTest(ev)
	ch, _ := s.Channel("ch1")
	require.EqualValues(t, 1234, ch.DeleteAt)

	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventChannelRestored, "channel_id", "ch1", false))
	ch, _ = s.Channel("ch1")
	require.Zero(t, ch.DeleteAt)
}

func TestHandleChannelMemberUpdatedEvent(t *testing.T) {
	ue, s := setupChannelsEntity(t)

	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventChannelMemberUpdated, "channelMember", &model.ChannelMember{ChannelId: "ch1", UserId: "me", Roles: "channel_admin", LastViewedAt: 5, LastUpdateAt: 5, MsgCount: 4, MentionCount: 2}, true))
	m, ok := s.MyChannelMember("ch1")
	require.True(t, ok)
	require.Equal(t, "channel_admin", m.Roles)

	// The members of other users are not mine.
	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventChannelMemberUpdated, "channelMember", &model.ChannelMember{ChannelId: "ch2", UserId: "u2"}, true))
	_, ok = s.MyChannelMember("ch2")
	require.False(t, ok)
}

func TestHandleUserAddedAndRemovedEvents(t *testing.T) {
	ue, s := setupChannelsEntity(t)
	s.ReceivedChannelStats(&model.ChannelStats{ChannelId: "ch1", MemberCount: 1})

	ev := newBroadcastEvent(model.WebsocketEventUserAdded, "", "ch1", "")
	ev.Add("user_id", "u2")
	ue.wsEventHandlerForTest(ev)
	m, err := s.ChannelMember("ch1", "u2")
	require.NoError(t, err)
	require.Equal(t, "u2", m.UserId)
	stats, err := s.ChannelStats("ch1")
	require.NoError(t, err)
	require.EqualValues(t, 2, stats.MemberCount)

	// Channels that are not stored are ignored.
	ev = newBroadcastEvent(model.WebsocketEventUserAdded, "", "ch9", "")
	ev.Add("user_id", "u2")
	ue.wsEventHandlerForTest(ev)
	m, err = s.ChannelMember("ch9", "u2")
	require.NoError(t, err)
	require.Empty(t, m.UserId)

	// Another user is removed.
	ev = newBroadcastEvent(model.WebsocketEventUserRemoved, "", "ch1", "")
	ev.Add("user_id", "u2")
	ev.Add("remover_id", "u3")
	ue.wsEventHandlerForTest(ev)
	m, err = s.ChannelMember("ch1", "u2")
	require.NoError(t, err)
	require.Empty(t, m.UserId)
	stats, _ = s.ChannelStats("ch1")
	require.EqualValues(t, 1, stats.MemberCount)

	// The current user is removed.
	ev = newBroadcastEvent(model.WebsocketEventUserRemoved, "", "", "me")
	ev.Add("channel_id", "ch1")
	ev.Add("remover_id", "u3")
	ue.wsEventHandlerForTest(ev)
	ch, _ := s.Channel("ch1")
	require.Nil(t, ch)
	_, ok := s.MyChannelMember("ch1")
	require.False(t, ok)
}

func TestHandlePostUnreadEvent(t *testing.T) {
	ue, s := setupChannelsEntity(t)

	ev := newBroadcastEvent(model.WebsocketEventPostUnread, "t1", "ch1", "me")
	ev.Add("msg_count", float64(1))
	ev.Add("msg_count_root", float64(1))
	ev.Add("mention_count", float64(3))
	ev.Add("mention_count_root", float64(2))
	ev.Add("urgent_mention_count", float64(1))
	ev.Add("last_viewed_at", float64(99))
	ue.wsEventHandlerForTest(ev)

	m, _ := s.MyChannelMember("ch1")
	require.EqualValues(t, 1, m.MsgCount)
	require.EqualValues(t, 3, m.MentionCount)
	require.EqualValues(t, 1, m.UrgentMentionCount)
	require.EqualValues(t, 99, m.LastViewedAt)
}

func TestHandleMultipleChannelsViewedEvent(t *testing.T) {
	ue, s := setupChannelsEntity(t)

	// Events for other users are ignored.
	ev := newBroadcastEvent(model.WebsocketEventMultipleChannelsViewed, "", "", "u2")
	ev.Add("channel_times", map[string]any{"ch1": float64(500)})
	ue.wsEventHandlerForTest(ev)
	m, _ := s.MyChannelMember("ch1")
	require.EqualValues(t, 2, m.MentionCount)

	ev = newBroadcastEvent(model.WebsocketEventMultipleChannelsViewed, "", "", "me")
	ev.Add("channel_times", map[string]any{"ch1": float64(500), "unknown": float64(1)})
	ue.wsEventHandlerForTest(ev)
	m, _ = s.MyChannelMember("ch1")
	require.EqualValues(t, 500, m.LastViewedAt)
	require.EqualValues(t, 0, m.MentionCount)
	require.EqualValues(t, 10, m.MsgCount)
	require.EqualValues(t, 8, m.MsgCountRoot)
}

func TestHandleSidebarCategoryEvents(t *testing.T) {
	ue, s := setupChannelsEntity(t)

	cat := &model.SidebarCategoryWithChannels{
		SidebarCategory: model.SidebarCategory{Id: "cat1", TeamId: "t1", Type: model.SidebarCategoryChannels},
		Channels:        []string{"ch1"},
	}
	ev := addJSON(t, newBroadcastEvent(model.WebsocketEventSidebarCategoryUpdated, "t1", "", "me"), "updatedCategories", []*model.SidebarCategoryWithChannels{cat})
	ue.wsEventHandlerForTest(ev)
	got, ok := s.CategoryInTeamWithChannel("t1", "ch1")
	require.True(t, ok)
	require.Equal(t, "cat1", got.Id)

	// Only the current team is handled.
	other := &model.SidebarCategoryWithChannels{SidebarCategory: model.SidebarCategory{Id: "cat2", TeamId: "t2", Type: model.SidebarCategoryChannels}}
	ev = addJSON(t, newBroadcastEvent(model.WebsocketEventSidebarCategoryUpdated, "t2", "", "me"), "updatedCategories", []*model.SidebarCategoryWithChannels{other})
	ue.wsEventHandlerForTest(ev)
	require.Empty(t, s.CategoryIdsForTeam("t2"))

	ev = newBroadcastEvent(model.WebsocketEventSidebarCategoryOrderUpdated, "t1", "", "me")
	ev.Add("order", []string{"cat1", "cat0"})
	ue.wsEventHandlerForTest(ev)
	require.Equal(t, []string{"cat1", "cat0"}, s.CategoryIdsForTeam("t1"))

	ev = newBroadcastEvent(model.WebsocketEventSidebarCategoryDeleted, "t1", "", "me")
	ev.Add("category_id", "cat1")
	ue.wsEventHandlerForTest(ev)
	_, ok = s.CategoryInTeamWithChannel("t1", "ch1")
	require.False(t, ok)

	// The created event has nothing to store.
	ev = newBroadcastEvent(model.WebsocketEventSidebarCategoryCreated, "t1", "", "me")
	ev.Add("category_id", "cat3")
	ue.wsEventHandlerForTest(ev)
}

func TestHandleChannelBookmarkEvents(t *testing.T) {
	ue, s := setupChannelsEntity(t)

	b1 := &model.ChannelBookmarkWithFileInfo{ChannelBookmark: &model.ChannelBookmark{Id: "b1", ChannelId: "ch1", DisplayName: "one"}}
	b2 := &model.ChannelBookmarkWithFileInfo{ChannelBookmark: &model.ChannelBookmark{Id: "b2", ChannelId: "ch1", DisplayName: "two", SortOrder: 1}}

	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventChannelBookmarkCreated, "bookmark", b1, true))
	require.Len(t, s.ChannelBookmarks("ch1"), 1)

	// Bookmarks of channels that are not stored are ignored.
	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventChannelBookmarkCreated, "bookmark", &model.ChannelBookmarkWithFileInfo{ChannelBookmark: &model.ChannelBookmark{Id: "b9", ChannelId: "ch9"}}, true))
	require.Empty(t, s.ChannelBookmarks("ch9"))

	updated := &model.ChannelBookmarkWithFileInfo{ChannelBookmark: &model.ChannelBookmark{Id: "b1", ChannelId: "ch1", DisplayName: "uno"}}
	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventChannelBookmarkUpdated, "bookmarks", &model.UpdateChannelBookmarkResponse{Updated: updated}, true))
	require.Equal(t, "uno", s.ChannelBookmarks("ch1")[0].DisplayName)

	ev := newBroadcastEvent(model.WebsocketEventChannelBookmarkSorted, "", "ch1", "")
	ev = addJSON(t, ev, "bookmarks", []*model.ChannelBookmarkWithFileInfo{b2, b1})
	ue.wsEventHandlerForTest(ev)
	require.Len(t, s.ChannelBookmarks("ch1"), 2)

	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventChannelBookmarkDeleted, "bookmark", b1, true))
	bookmarks := s.ChannelBookmarks("ch1")
	require.Len(t, bookmarks, 1)
	require.Equal(t, "b2", bookmarks[0].Id)
}

func TestHandleThreadEvents(t *testing.T) {
	ue, s := setupChannelsEntity(t)
	s.SetClientConfig(map[string]string{"CollapsedThreads": model.CollapsedThreadsAlwaysOn})
	s.ReceivedThreadCounts("t1", store.ThreadCounts{Total: 1, TotalUnreadThreads: 1, TotalUnreadMentions: 2})
	require.NoError(t, s.SetThread(&store.ThreadResponseWrapped{
		ThreadResponse: model.ThreadResponse{PostId: "root1", UnreadReplies: 1, UnreadMentions: 2, Post: &model.Post{Id: "root1", ChannelId: "ch1"}},
		LastUpdateAt:   77,
	}))

	// A stored thread is updated, keeping the client side last update.
	updated := &model.ThreadResponse{PostId: "root1", ReplyCount: 3, UnreadReplies: 0, UnreadMentions: 0, Post: &model.Post{Id: "root1", ChannelId: "ch1", UserId: "u2"}}
	ev := newBroadcastEvent(model.WebsocketEventThreadUpdated, "t1", "", "me")
	ev = addJSON(t, ev, "thread", updated)
	ev.Add("previous_unread_mentions", float64(2))
	ev.Add("previous_unread_replies", float64(1))
	ue.wsEventHandlerForTest(ev)
	th, err := s.Thread("root1")
	require.NoError(t, err)
	require.EqualValues(t, 3, th.ReplyCount)
	require.EqualValues(t, 77, th.LastUpdateAt)
	counts, _ := s.ThreadCounts("t1")
	require.EqualValues(t, 0, counts.TotalUnreadThreads)
	require.EqualValues(t, 0, counts.TotalUnreadMentions)

	// A thread that is not stored is not added.
	other := &model.ThreadResponse{PostId: "root2", ReplyCount: 1, Post: &model.Post{Id: "root2", ChannelId: "ch1"}}
	ev = newBroadcastEvent(model.WebsocketEventThreadUpdated, "t1", "", "me")
	ev = addJSON(t, ev, "thread", other)
	ue.wsEventHandlerForTest(ev)
	_, err = s.Thread("root2")
	require.Error(t, err)

	// Read changed: one thread.
	require.NoError(t, s.SetThread(&store.ThreadResponseWrapped{
		ThreadResponse: model.ThreadResponse{PostId: "root3", UnreadReplies: 2, UnreadMentions: 1, Post: &model.Post{Id: "root3", ChannelId: "ch1"}},
	}))
	s.ReceivedThreadCounts("t1", store.ThreadCounts{Total: 2, TotalUnreadThreads: 1, TotalUnreadMentions: 1})
	ev = newBroadcastEvent(model.WebsocketEventThreadReadChanged, "t1", "", "me")
	ev.Add("thread_id", "root3")
	ev.Add("channel_id", "ch1")
	ev.Add("timestamp", float64(1000))
	ev.Add("unread_mentions", float64(0))
	ev.Add("unread_replies", float64(0))
	ev.Add("previous_unread_mentions", float64(1))
	ev.Add("previous_unread_replies", float64(2))
	ue.wsEventHandlerForTest(ev)
	th, _ = s.Thread("root3")
	require.EqualValues(t, 0, th.UnreadReplies)
	require.EqualValues(t, 1000, th.LastViewedAt)
	counts, _ = s.ThreadCounts("t1")
	require.EqualValues(t, 0, counts.TotalUnreadThreads)

	// Read changed: all the threads of a channel, then of a team.
	require.NoError(t, s.SetThread(&store.ThreadResponseWrapped{
		ThreadResponse: model.ThreadResponse{PostId: "root4", UnreadReplies: 2, UnreadMentions: 1, Post: &model.Post{Id: "root4", ChannelId: "ch1"}},
	}))
	ev = newBroadcastEvent(model.WebsocketEventThreadReadChanged, "", "ch1", "me")
	ev.Add("timestamp", float64(2000))
	ue.wsEventHandlerForTest(ev)
	th, _ = s.Thread("root4")
	require.EqualValues(t, 0, th.UnreadReplies)
	require.EqualValues(t, 2000, th.LastViewedAt)

	require.NoError(t, s.SetThread(&store.ThreadResponseWrapped{
		ThreadResponse: model.ThreadResponse{PostId: "root5", UnreadReplies: 2, UnreadMentions: 1, Post: &model.Post{Id: "root5", ChannelId: "ch1"}},
	}))
	ue.wsEventHandlerForTest(newBroadcastEvent(model.WebsocketEventThreadReadChanged, "t1", "", "me"))
	th, _ = s.Thread("root5")
	require.EqualValues(t, 0, th.UnreadReplies)

	// Follow changed.
	s.ReceivedThreadCounts("t1", store.ThreadCounts{Total: 3})
	ev = newBroadcastEvent(model.WebsocketEventThreadFollowChanged, "t1", "", "me")
	ev.Add("thread_id", "root1")
	ev.Add("state", false)
	ev.Add("reply_count", float64(3))
	ue.wsEventHandlerForTest(ev)
	counts, _ = s.ThreadCounts("t1")
	require.EqualValues(t, 2, counts.Total)
	following, ok := s.IsFollowingThread("root1")
	require.True(t, ok)
	require.False(t, following)
}

func TestHandleThreadEventsRequireCRT(t *testing.T) {
	ue, s := setupChannelsEntity(t)
	s.ReceivedThreadCounts("t1", store.ThreadCounts{Total: 3})

	ev := newBroadcastEvent(model.WebsocketEventThreadFollowChanged, "t1", "", "me")
	ev.Add("thread_id", "root1")
	ev.Add("state", false)
	ue.wsEventHandlerForTest(ev)
	counts, _ := s.ThreadCounts("t1")
	require.EqualValues(t, 3, counts.Total)
}

func TestHandlePreferencesRolesConfigEvents(t *testing.T) {
	ue, s := setupChannelsEntity(t)

	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventPreferenceChanged, "preference", &model.Preference{UserId: "me", Category: "c", Name: "n", Value: "v"}, true))
	p, ok := s.Preference("c", "n")
	require.True(t, ok)
	require.Equal(t, "v", p.Value)

	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventPreferencesChanged, "preferences", model.Preferences{{UserId: "me", Category: "c", Name: "m", Value: "w"}}, true))
	_, ok = s.Preference("c", "m")
	require.True(t, ok)

	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventPreferencesDeleted, "preferences", model.Preferences{{UserId: "me", Category: "c", Name: "n"}}, true))
	_, ok = s.Preference("c", "n")
	require.False(t, ok)

	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventRoleUpdated, "role", &model.Role{Id: "r1", Name: "channel_user", Permissions: []string{"a"}}, true))
	role, ok := s.Role("channel_user")
	require.True(t, ok)
	require.Equal(t, []string{"a"}, role.Permissions)

	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventConfigChanged, "config", map[string]string{"SiteName": "x"}, false))
	require.Equal(t, "x", s.ClientConfig()["SiteName"])

	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventLicenseChanged, "license", map[string]string{"IsLicensed": "true"}, false))
	require.Equal(t, "true", s.License()["IsLicensed"])
}

func TestHandleTeamEvents(t *testing.T) {
	ue, s := setupChannelsEntity(t)
	s.ReceivedMyTeamMember(&model.TeamMember{TeamId: "t1", UserId: "me"})
	s.ReceivedChannelMember(&model.ChannelMember{ChannelId: "ch1", UserId: "u2"})
	s.ReceivedMemberInTeam(&model.TeamMember{TeamId: "t1", UserId: "u2"})

	// Update only stored teams.
	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventUpdateTeam, "team", &model.Team{Id: "t1", DisplayName: "new"}, true))
	team, ok := s.TeamById("t1")
	require.True(t, ok)
	require.Equal(t, "new", team.DisplayName)
	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventUpdateTeam, "team", &model.Team{Id: "t9"}, true))
	_, ok = s.TeamById("t9")
	require.False(t, ok)

	// Another user leaves: removed from the team and its channels.
	ev := newBroadcastEvent(model.WebsocketEventLeaveTeam, "t1", "", "")
	ev.Add("team_id", "t1")
	ev.Add("user_id", "u2")
	ue.wsEventHandlerForTest(ev)
	require.False(t, s.IsTeamMember("t1", "u2"))
	m, err := s.ChannelMember("ch1", "u2")
	require.NoError(t, err)
	require.Empty(t, m.UserId)
	require.True(t, s.IsTeamMember("t1", "me"))

	// The current user leaves.
	ev = newBroadcastEvent(model.WebsocketEventLeaveTeam, "", "", "me")
	ev.Add("team_id", "t1")
	ev.Add("user_id", "me")
	ue.wsEventHandlerForTest(ev)
	_, ok = s.MyTeamMember("t1")
	require.False(t, ok)
	ch, _ := s.Channel("ch1")
	require.Nil(t, ch)
}

func TestHandleDeleteAndRestoreTeamEvents(t *testing.T) {
	ue, s := setupChannelsEntity(t)
	s.ReceivedMyTeamMember(&model.TeamMember{TeamId: "t1", UserId: "me"})

	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventDeleteTeam, "team", &model.Team{Id: "t1", DeleteAt: 50}, true))
	team, ok := s.TeamById("t1")
	require.True(t, ok)
	require.EqualValues(t, 50, team.DeleteAt)
	_, ok = s.MyTeamMember("t1")
	require.False(t, ok)

	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventRestoreTeam, "team", &model.Team{Id: "t1"}, true))
	team, _ = s.TeamById("t1")
	require.Zero(t, team.DeleteAt)
}

func TestHandleEmojiEvent(t *testing.T) {
	ue, s := setupChannelsEntity(t)
	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventEmojiAdded, "emoji", &model.Emoji{Id: "e1", Name: "smile"}, true))
	_, err := s.RandomEmoji()
	require.NoError(t, err)
}

func TestHandleDraftEvents(t *testing.T) {
	ue, s := setupChannelsEntity(t)

	draft := &model.Draft{ChannelId: "ch1", UserId: "me", Message: "hi", UpdateAt: 5}
	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventDraftCreated, "draft", draft, true))
	got, ok := s.Draft("t1", "ch1", "")
	require.True(t, ok)
	require.Equal(t, "hi", got.Message)

	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventDraftUpdated, "draft", &model.Draft{ChannelId: "ch1", UserId: "me", Message: "bye", UpdateAt: 6}, true))
	got, _ = s.Draft("t1", "ch1", "")
	require.Equal(t, "bye", got.Message)

	// Drafts of channels that are not stored are ignored.
	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventDraftCreated, "draft", &model.Draft{ChannelId: "ch9", UserId: "me"}, true))
	_, ok = s.Draft("t1", "ch9", "")
	require.False(t, ok)

	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventDraftDeleted, "draft", draft, true))
	_, ok = s.Draft("t1", "ch1", "")
	require.False(t, ok)
}

func TestHandleScheduledPostEvents(t *testing.T) {
	ue, s := setupChannelsEntity(t)

	sp := &model.ScheduledPost{Id: "sp1", Draft: model.Draft{ChannelId: "ch1", UserId: "me", Message: "later"}, ScheduledAt: 100}
	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketScheduledPostCreated, "scheduledPost", sp, true))
	require.Len(t, s.ScheduledPostsInTeam("t1"), 1)

	sp.Message = "changed"
	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketScheduledPostUpdated, "scheduledPost", sp, true))
	posts := s.ScheduledPostsInTeam("t1")
	require.Len(t, posts, 1)
	require.Equal(t, "changed", posts[0].Message)

	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketScheduledPostDeleted, "scheduledPost", sp, true))
	require.Empty(t, s.ScheduledPostsInTeam("t1"))
}

func TestHandleTypingEvent(t *testing.T) {
	ue, s := setupChannelsEntity(t)

	ev := newBroadcastEvent(model.WebsocketEventTyping, "", "ch1", "")
	ev.Add("user_id", "u2")
	ev.Add("parent_id", "")
	ue.wsEventHandlerForTest(ev)
	require.Equal(t, []string{"u2"}, s.TypingUsers("ch1", time.Now().UnixMilli(), 5000))

	ev = newBroadcastEvent(model.WebsocketEventTyping, "", "ch1", "")
	ev.Add("user_id", "u3")
	ev.Add("parent_id", "root1")
	ue.wsEventHandlerForTest(ev)
	require.Equal(t, []string{"u3"}, s.TypingUsers("ch1root1", time.Now().UnixMilli(), 5000))

	// The current user is not tracked.
	ev = newBroadcastEvent(model.WebsocketEventTyping, "", "ch1", "")
	ev.Add("user_id", "me")
	ue.wsEventHandlerForTest(ev)
	require.Equal(t, []string{"u2"}, s.TypingUsers("ch1", time.Now().UnixMilli(), 5000))
}

func TestRestHandlersIgnoreMalformedEvents(t *testing.T) {
	ue, _ := setupChannelsEntity(t)
	for typ := range wsEventHandlers {
		ev := model.NewWebSocketEvent(typ, "", "", "", nil, "")
		require.NotPanics(t, func() { ue.wsEventHandlerForTest(ev) }, string(typ))
	}
}
