// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package userentity

import (
	"encoding/json"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"
	"testing"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store/memstore"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/stretchr/testify/require"
)

func newWSTestEntity(t *testing.T) (*UserEntity, *memstore.MemStore) {
	t.Helper()
	s, err := memstore.New(nil)
	require.NoError(t, err)
	ue := New(Setup{Store: s}, Config{})
	require.NoError(t, s.SetUser(&model.User{Id: "me", UpdateAt: 10}))
	require.NoError(t, s.SetCurrentChannel(&model.Channel{Id: "ch1"}))
	return ue, s
}

func newWSEvent(t *testing.T, typ model.WebsocketEventType, key string, v any, asString bool) *model.WebSocketEvent {
	t.Helper()
	ev := model.NewWebSocketEvent(typ, "", "", "", nil, "")
	if asString {
		b, err := json.Marshal(v)
		require.NoError(t, err)
		ev.Add(key, string(b))
	} else {
		ev.Add(key, v)
	}
	return ev
}

func TestWSTableHandlesAllEvents(t *testing.T) {
	for typ, h := range wsEventHandlers {
		require.NotNil(t, h, string(typ))
	}
}

func TestHandleNewPostEvent(t *testing.T) {
	ue, s := newWSTestEntity(t)

	// Post in the current channel is stored.
	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventPosted, "post", &model.Post{Id: "p1", ChannelId: "ch1", UserId: "u2"}, true))
	_, err := s.Post("p1")
	require.NoError(t, err)

	// Post in another channel is not.
	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventPosted, "post", &model.Post{Id: "p2", ChannelId: "ch2", UserId: "u2"}, true))
	_, err = s.Post("p2")
	require.ErrorIs(t, err, memstore.ErrPostNotFound)

	// Malformed data does not panic.
	ev := model.NewWebSocketEvent(model.WebsocketEventPosted, "", "", "", nil, "")
	ue.wsEventHandlerForTest(ev)
}

func TestHandleNewPostEventSetOnline(t *testing.T) {
	ue, s := newWSTestEntity(t)

	ev := newWSEvent(t, model.WebsocketEventPosted, "post", &model.Post{Id: "p1", ChannelId: "ch2", UserId: "u2"}, true)
	ev.Add("set_online", true)
	ue.wsEventHandlerForTest(ev)
	status, ok := s.StatusForUserId("u2")
	require.True(t, ok)
	require.Equal(t, model.StatusOnline, status)

	// Manual statuses are kept.
	s.ReceivedStatuses(map[string]string{"u3": model.StatusAway})
	s.ReceivedStatusesIsManual(map[string]bool{"u3": true})
	ev = newWSEvent(t, model.WebsocketEventPosted, "post", &model.Post{Id: "p3", ChannelId: "ch1", UserId: "u3"}, true)
	ev.Add("set_online", true)
	ue.wsEventHandlerForTest(ev)
	status, _ = s.StatusForUserId("u3")
	require.Equal(t, model.StatusAway, status)
	_, err := s.Post("p3")
	require.NoError(t, err)
}

func TestHandlePostEditAndDeleteEvents(t *testing.T) {
	ue, s := newWSTestEntity(t)
	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventPosted, "post", &model.Post{Id: "p1", ChannelId: "ch1", Message: "a", UpdateAt: 1}, true))

	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventPostEdited, "post", &model.Post{Id: "p1", ChannelId: "ch1", Message: "b", UpdateAt: 2}, true))
	p, err := s.Post("p1")
	require.NoError(t, err)
	require.Equal(t, "b", p.Message)

	// Edit of an unstored post in another channel is ignored.
	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventPostEdited, "post", &model.Post{Id: "p9", ChannelId: "ch2", UpdateAt: 2}, true))
	_, err = s.Post("p9")
	require.ErrorIs(t, err, memstore.ErrPostNotFound)

	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventPostDeleted, "post", &model.Post{Id: "p1", ChannelId: "ch1"}, true))
	p, err = s.Post("p1")
	require.NoError(t, err)
	require.Empty(t, p.Message)
}

func TestHandleReactionEvents(t *testing.T) {
	ue, s := newWSTestEntity(t)
	r := &model.Reaction{UserId: "u2", PostId: "p1", EmojiName: "smile"}

	// Reaction to an unstored post: no-op and no panic.
	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventReactionAdded, "reaction", r, true))
	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventReactionRemoved, "reaction", r, true))
	_, ok := s.ReactionsForPost("p1")
	require.False(t, ok)

	// Reaction to a post of another channel that is stored.
	require.NoError(t, s.SetPost(&model.Post{Id: "p1", ChannelId: "ch2"}))
	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventReactionAdded, "reaction", r, true))
	reactions, ok := s.ReactionsForPost("p1")
	require.True(t, ok)
	require.Len(t, reactions, 1)

	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventReactionRemoved, "reaction", r, true))
	reactions, _ = s.ReactionsForPost("p1")
	require.Empty(t, reactions)
}

func TestHandleStatusChangedEvent(t *testing.T) {
	ue, s := newWSTestEntity(t)
	ev := model.NewWebSocketEvent(model.WebsocketEventStatusChange, "", "", "u2", nil, "")
	ev.Add("user_id", "u2")
	ev.Add("status", model.StatusDnd)

	// Unstored users are ignored.
	ue.wsEventHandlerForTest(ev)
	_, ok := s.StatusForUserId("u2")
	require.False(t, ok)

	require.NoError(t, s.SetUsers([]*model.User{{Id: "u2"}}))
	ue.wsEventHandlerForTest(ev)
	status, ok := s.StatusForUserId("u2")
	require.True(t, ok)
	require.Equal(t, model.StatusDnd, status)
}

func TestHandleUserUpdatedEvent(t *testing.T) {
	ue, s := newWSTestEntity(t)
	require.NoError(t, s.SetUsers([]*model.User{{Id: "u2", Username: "old"}}))

	// Stored profile is updated. The event carries the user as an object.
	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventUserUpdated, "user", &model.User{Id: "u2", Username: "new", UpdateAt: 5}, false))
	u, ok := s.UserById("u2")
	require.True(t, ok)
	require.Equal(t, "new", u.Username)

	// Unstored profile is ignored.
	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventUserUpdated, "user", &model.User{Id: "u3", Username: "x", UpdateAt: 5}, false))
	_, ok = s.UserById("u3")
	require.False(t, ok)

	// The current user is updated only if the event is newer.
	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventUserUpdated, "user", &model.User{Id: "me", Username: "stale", UpdateAt: 5}, false))
	me, err := s.User()
	require.NoError(t, err)
	require.NotEqual(t, "stale", me.Username)
	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventUserUpdated, "user", &model.User{Id: "me", Username: "fresh", UpdateAt: 20}, false))
	me, err = s.User()
	require.NoError(t, err)
	require.Equal(t, "fresh", me.Username)
}

// wsEventHandlerForTest routes the event like wsEventHandler, without the
// sequence number check.
func (ue *UserEntity) wsEventHandlerForTest(ev *model.WebSocketEvent) {
	if h, ok := wsEventHandlers[ev.EventType()]; ok {
		h(ue, ev)
	}
}

func TestHandlePostDeletedNotRandom(t *testing.T) {
	ue, s := newWSTestEntity(t)
	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventPosted, "post", &model.Post{Id: "p1", ChannelId: "ch1", UserId: "u2"}, true))
	_, err := s.RandomPostForChannel("ch1")
	require.NoError(t, err)

	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventPostDeleted, "post", &model.Post{Id: "p1", ChannelId: "ch1", DeleteAt: 5}, true))
	_, err = s.RandomPostForChannel("ch1")
	require.Error(t, err)
	_, err = s.RandomPost(store.SelectAny)
	require.Error(t, err)
}

func TestShouldStorePostRejectsEmpty(t *testing.T) {
	ue, s := newWSTestEntity(t)
	ue.config.StoreAllPostsFromWS = true
	ue.wsEventHandlerForTest(newWSEvent(t, model.WebsocketEventPosted, "post", &model.Post{}, true))
	_, err := s.RandomPost(store.SelectAny)
	require.Error(t, err)
}
