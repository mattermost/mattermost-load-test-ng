// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"

	"github.com/mattermost/mattermost/server/public/model"

	"github.com/stretchr/testify/require"
)

func newUsersStore(t *testing.T, maxUsers, maxStatuses int) *MemStore {
	t.Helper()
	cfg := &Config{
		MaxStoredPosts:          10,
		MaxStoredUsers:          maxUsers,
		MaxStoredChannelMembers: 10,
		MaxStoredStatuses:       maxStatuses,
		MaxStoredThreads:        10,
		MaxStoredReactions:      10,
	}
	s, err := New(cfg)
	require.NoError(t, err)
	return s
}

func TestReducer_RECEIVED_ME(t *testing.T) {
	s := newStore(t)
	require.NoError(t, s.SetUser(&model.User{Id: "me", Email: "me@x.com", Password: "pw"}))

	// Private data missing from the received user is restored.
	s.Dispatch(store.Action{Type: store.UsersReceivedMe, Data: &model.User{Id: "me", Username: "meuser"}})

	u, err := s.User()
	require.NoError(t, err)
	require.Equal(t, "meuser", u.Username)
	require.Equal(t, "me@x.com", u.Email)
	require.Equal(t, "pw", u.Password)
	require.Equal(t, "me", s.CurrentUserId())

	// The current user is found even when it is not in the ring.
	got, ok := s.UserById("me")
	require.True(t, ok)
	require.Equal(t, "meuser", got.Username)
	legacy, err := s.GetUser("me")
	require.NoError(t, err)
	require.Equal(t, "meuser", legacy.Username)

	// A profile of the current user stored in the ring is updated too.
	require.NoError(t, s.SetUsers([]*model.User{{Id: "me", Username: "old"}}))
	s.ReceivedMe(&model.User{Id: "me", Username: "newer"})
	got, _ = s.UserById("me")
	require.Equal(t, "newer", got.Username)
	s.lock.RLock()
	ringed, _ := s.users.profiles.get("me")
	s.lock.RUnlock()
	require.Equal(t, "newer", ringed.Username)
}

func TestReducer_RECEIVED_PROFILE(t *testing.T) {
	t.Run("insert and merge", func(t *testing.T) {
		s := newStore(t)
		s.Dispatch(store.Action{Type: store.UsersReceivedProfile, Data: &model.User{
			Id: "u1", Username: "one", Email: "one@x.com", FirstName: "One",
			NotifyProps: model.StringMap{"a": "b"}, LastPasswordUpdate: 5,
		}})
		// A sanitized profile does not wipe the private data.
		s.Dispatch(store.Action{Type: store.UsersReceivedProfile, Data: &model.User{Id: "u1", Username: "uno"}})

		u, ok := s.UserById("u1")
		require.True(t, ok)
		require.Equal(t, "uno", u.Username)
		require.Equal(t, "one@x.com", u.Email)
		require.Equal(t, "One", u.FirstName)
		require.Equal(t, int64(5), u.LastPasswordUpdate)
		require.Equal(t, model.StringMap{"a": "b"}, u.NotifyProps)
	})

	t.Run("equal profile is a no-op", func(t *testing.T) {
		s := newStore(t)
		u := &model.User{Id: "u1", Username: "one", NotifyProps: model.StringMap{"a": "b"}}
		s.ReceivedProfile(u)
		s.lock.RLock()
		before, _ := s.users.profiles.get("u1")
		s.lock.RUnlock()
		snapshot := *before

		s.ReceivedProfile(&model.User{Id: "u1", Username: "one", NotifyProps: model.StringMap{"a": "b"}})
		s.lock.RLock()
		after, _ := s.users.profiles.get("u1")
		s.lock.RUnlock()
		require.Equal(t, snapshot, *after)
		require.Equal(t, 1, s.users.profiles.len())
	})

	t.Run("ignores invalid", func(t *testing.T) {
		s := newStore(t)
		s.ReceivedProfile(nil)
		s.ReceivedProfile(&model.User{})
		s.Dispatch(store.Action{Type: store.UsersReceivedProfile, Data: "nope"})
		require.Empty(t, s.UserIds())
	})
}

func TestReducer_RECEIVED_PROFILES_LIST(t *testing.T) {
	s := newStore(t)
	s.Dispatch(store.Action{Type: store.UsersReceivedProfilesList, Data: []*model.User{
		{Id: "u1", Username: "one"}, {Id: "u2", Username: "two"},
	}})
	// Merge: u3 is added and u1 is kept.
	s.ReceivedProfilesList([]*model.User{{Id: "u3", Username: "three"}, {Id: "u2", Username: "dos"}})

	require.ElementsMatch(t, []string{"u1", "u2", "u3"}, s.UserIds())
	u2, _ := s.UserById("u2")
	require.Equal(t, "dos", u2.Username)
}

func TestReducer_RECEIVED_STATUSES(t *testing.T) {
	s := newUsersStore(t, 5, 3)

	s.Dispatch(store.Action{Type: store.UsersReceivedStatuses, Data: map[string]string{"u1": "online", "u2": "away"}})
	st, ok := s.StatusForUserId("u1")
	require.True(t, ok)
	require.Equal(t, "online", st)

	// Only the status changes: the rest of the entry is kept.
	s.ReceivedStatusesIsManual(map[string]bool{"u1": true})
	s.ReceivedLastActivities(map[string]int64{"u1": 42})
	s.ReceivedStatuses(map[string]string{"u1": "dnd"})
	legacy, err := s.Status("u1")
	require.NoError(t, err)
	require.Equal(t, model.Status{UserId: "u1", Status: "dnd", Manual: true, LastActivityAt: 42}, legacy)

	// Re-setting never evicts others.
	for i := 0; i < 10; i++ {
		s.ReceivedStatuses(map[string]string{"u1": "online", "u2": "away"})
	}
	_, ok = s.StatusForUserId("u2")
	require.True(t, ok)

	// Unknown user.
	_, ok = s.StatusForUserId("nope")
	require.False(t, ok)
}

func TestReducer_RECEIVED_DND_END_TIMES(t *testing.T) {
	s := newStore(t)
	s.Dispatch(store.Action{Type: store.UsersReceivedDndEndTimes, Data: map[string]int64{"u1": 100}})
	v, ok := s.DndEndTimeForUserId("u1")
	require.True(t, ok)
	require.Equal(t, int64(100), v)
	// An entry created only for a dnd end time has no known status.
	_, ok = s.StatusForUserId("u1")
	require.False(t, ok)

	s.ReceivedDndEndTimes(map[string]int64{"u1": 200})
	v, _ = s.DndEndTimeForUserId("u1")
	require.Equal(t, int64(200), v)
	_, ok = s.DndEndTimeForUserId("u2")
	require.False(t, ok)
}

func TestReducer_RECEIVED_STATUSES_IS_MANUAL(t *testing.T) {
	s := newStore(t)
	s.Dispatch(store.Action{Type: store.UsersReceivedStatusesIsManual, Data: map[string]bool{"u1": true, "u2": false}})
	m, ok := s.IsManualStatusForUserId("u1")
	require.True(t, ok)
	require.True(t, m)
	m, ok = s.IsManualStatusForUserId("u2")
	require.True(t, ok)
	require.False(t, m)
	_, ok = s.IsManualStatusForUserId("u3")
	require.False(t, ok)
}

func TestReducer_RECEIVED_LAST_ACTIVITIES(t *testing.T) {
	s := newStore(t)
	s.Dispatch(store.Action{Type: store.UsersReceivedLastActivities, Data: map[string]int64{"u1": 7}})
	v, ok := s.LastActivityForUserId("u1")
	require.True(t, ok)
	require.Equal(t, int64(7), v)
	_, ok = s.LastActivityForUserId("u2")
	require.False(t, ok)
}

func TestReducer_PROFILE_NO_LONGER_VISIBLE(t *testing.T) {
	s := newStore(t)
	require.NoError(t, s.SetUser(&model.User{Id: "me"}))
	s.ReceivedProfilesList([]*model.User{{Id: "u1"}, {Id: "u2"}})
	s.ReceivedStatuses(map[string]string{"u1": "online", "u2": "away"})
	require.NoError(t, s.SetProfileImage("u1", 3))
	s.ReceivedCPAValues("u1", map[string]json.RawMessage{"f": json.RawMessage(`"v"`)})

	s.Dispatch(store.Action{Type: store.UsersProfileNoLongerVisible, Data: &store.ProfileNoLongerVisiblePayload{UserId: "u1"}})

	_, ok := s.UserById("u1")
	require.False(t, ok)
	_, ok = s.StatusForUserId("u1")
	require.False(t, ok)
	img, err := s.ProfileImageLastUpdated("u1")
	require.NoError(t, err)
	require.Zero(t, img)
	require.Nil(t, s.GetCPAValues("u1"))
	_, ok = s.UserById("u2")
	require.True(t, ok)

	// The current user is never dropped.
	s.ProfileNoLongerVisible("me")
	_, ok = s.UserById("me")
	require.True(t, ok)
}

func TestReducer_RECEIVED_CPA_VALUES(t *testing.T) {
	s := newStore(t)
	s.ReceivedProfile(&model.User{Id: "u1"})

	s.Dispatch(store.Action{Type: store.UsersReceivedCpaValues, Data: &store.CPAValuesPayload{
		UserId: "u1",
		Values: map[string]json.RawMessage{"a": json.RawMessage(`"1"`)},
	}})
	s.ReceivedCPAValues("u1", map[string]json.RawMessage{"b": json.RawMessage(`"2"`)})
	s.ReceivedCPAValues("u1", map[string]json.RawMessage{"a": json.RawMessage(`"3"`)})

	require.Equal(t, map[string]json.RawMessage{
		"a": json.RawMessage(`"3"`),
		"b": json.RawMessage(`"2"`),
	}, s.GetCPAValues("u1"))

	// Values of users that are not stored are ignored.
	s.ReceivedCPAValues("ghost", map[string]json.RawMessage{"a": json.RawMessage(`"1"`)})
	require.Nil(t, s.GetCPAValues("ghost"))

	// The returned map is a copy.
	s.GetCPAValues("u1")["a"] = nil
	require.Equal(t, json.RawMessage(`"3"`), s.GetCPAValues("u1")["a"])
}

func TestReducer_CLEAR_CPA_VALUES(t *testing.T) {
	s := newStore(t)
	s.ReceivedProfilesList([]*model.User{{Id: "u1"}, {Id: "u2"}})
	vals := func() map[string]json.RawMessage {
		return map[string]json.RawMessage{"a": json.RawMessage(`"1"`), "b": json.RawMessage(`"2"`)}
	}
	s.ReceivedCPAValues("u1", vals())
	s.ReceivedCPAValues("u2", vals())

	s.Dispatch(store.Action{Type: store.UsersClearCpaValues, Data: &store.ClearCPAValuesPayload{FieldId: "a"}})

	for _, id := range []string{"u1", "u2"} {
		require.Equal(t, map[string]json.RawMessage{"b": json.RawMessage(`"2"`)}, s.GetCPAValues(id))
	}
}

func TestReducer_LOGOUT_SUCCESS(t *testing.T) {
	s := newStore(t)
	require.NoError(t, s.SetUser(&model.User{Id: "me"}))
	s.ReceivedProfile(&model.User{Id: "u1"})
	s.ReceivedStatuses(map[string]string{"u1": "online"})
	require.NoError(t, s.SetProfileImage("u1", 1))
	s.ReceivedCPAValues("u1", map[string]json.RawMessage{"a": nil})

	s.Dispatch(store.Action{Type: store.UsersLogoutSuccess})

	require.Equal(t, []string{"me"}, s.UserIds())
	_, ok := s.StatusForUserId("u1")
	require.False(t, ok)
	require.Nil(t, s.GetCPAValues("u1"))
	img, _ := s.ProfileImageLastUpdated("u1")
	require.Zero(t, img)
}

func TestUserSelectors(t *testing.T) {
	s := newStore(t)
	require.NoError(t, s.SetUser(&model.User{Id: "me", Username: "me", Email: "me@x.com"}))
	s.ReceivedProfilesList([]*model.User{
		{Id: "u1", Username: "alice", Email: "alice@x.com", FirstName: "Alice", LastName: "Smith", Nickname: "Al"},
		{Id: "u2", Username: "bob", Email: "bob@x.com", FirstName: "Bob", LastName: "Jones"},
		{Id: "u3", Username: "carol", Email: "carol@x.com"},
	})

	t.Run("UserById and UsersByIds", func(t *testing.T) {
		_, ok := s.UserById("nope")
		require.False(t, ok)
		got := s.UsersByIds([]string{"u2", "nope", "u1", "me"})
		require.Len(t, got, 3)
		require.Equal(t, "bob", got[0].Username)
		require.Equal(t, "alice", got[1].Username)
		require.Equal(t, "me", got[2].Username)
	})

	t.Run("by username and email", func(t *testing.T) {
		u, ok := s.UserByUsername("bob")
		require.True(t, ok)
		require.Equal(t, "u2", u.Id)
		u, ok = s.UserByUsername("me")
		require.True(t, ok)
		require.Equal(t, "me", u.Id)
		_, ok = s.UserByUsername("nobody")
		require.False(t, ok)
		u, ok = s.UserByEmail("carol@x.com")
		require.True(t, ok)
		require.Equal(t, "u3", u.Id)
		_, ok = s.UserByEmail("nobody@x.com")
		require.False(t, ok)
	})

	t.Run("UserIds includes the current user once", func(t *testing.T) {
		require.ElementsMatch(t, []string{"me", "u1", "u2", "u3"}, s.UserIds())
		s.ReceivedProfile(&model.User{Id: "me", Username: "me"})
		require.ElementsMatch(t, []string{"me", "u1", "u2", "u3"}, s.UserIds())
	})

	t.Run("returns copies", func(t *testing.T) {
		u, _ := s.UserById("u1")
		u.Username = "changed"
		u2, _ := s.UserById("u1")
		require.Equal(t, "alice", u2.Username)
	})

	t.Run("SearchProfilesStartingWithTerm", func(t *testing.T) {
		names := func(us []model.User) []string {
			var out []string
			for _, u := range us {
				out = append(out, u.Username)
			}
			return out
		}
		require.Equal(t, []string{"alice"}, names(s.SearchProfilesStartingWithTerm("@AL")))
		require.Equal(t, []string{"alice"}, names(s.SearchProfilesStartingWithTerm("smi")))
		require.Equal(t, []string{"alice"}, names(s.SearchProfilesStartingWithTerm("alice sm")))
		require.Equal(t, []string{"bob"}, names(s.SearchProfilesStartingWithTerm("bob@")))
		require.Equal(t, []string{"alice", "bob", "carol", "me"}, names(s.SearchProfilesStartingWithTerm("")))
		require.Empty(t, s.SearchProfilesStartingWithTerm("zzz"))
	})
}

func TestProfilesInChannelAndTeam(t *testing.T) {
	s := newStore(t)
	s.ReceivedProfilesList([]*model.User{{Id: "u1", Username: "b"}, {Id: "u2", Username: "a"}})

	// u3 is a member but its profile is not stored: dangling ids are ignored.
	for _, id := range []string{"u1", "u2", "u3"} {
		require.NoError(t, s.SetChannelMember("ch", &model.ChannelMember{ChannelId: "ch", UserId: id}))
	}
	require.NoError(t, s.SetTeamMembers("team", []*model.TeamMember{
		{TeamId: "team", UserId: "u1"}, {TeamId: "team", UserId: "u3"},
	}))

	inCh := s.ProfilesInChannel("ch")
	require.Len(t, inCh, 2)
	require.Equal(t, "a", inCh[0].Username, "sorted by username")
	require.Equal(t, "b", inCh[1].Username)
	require.Empty(t, s.ProfilesInChannel("other"))

	inTeam := s.ProfilesInTeam("team")
	require.Len(t, inTeam, 1)
	require.Equal(t, "u1", inTeam[0].Id)
	require.Empty(t, s.ProfilesInTeam("other"))
}

func TestUsersEvictionCoupling(t *testing.T) {
	s := newUsersStore(t, 3, 3)
	require.NoError(t, s.SetUser(&model.User{Id: "me"}))
	s.ReceivedProfilesList([]*model.User{{Id: "me"}, {Id: "u1"}, {Id: "u2"}})
	for _, id := range []string{"me", "u1", "u2"} {
		require.NoError(t, s.SetProfileImage(id, 9))
		s.ReceivedCPAValues(id, map[string]json.RawMessage{"a": json.RawMessage(`1`)})
	}

	// Evicts "me" (the oldest) and then "u1".
	s.ReceivedProfilesList([]*model.User{{Id: "u3"}, {Id: "u4"}})

	_, ok := s.UserById("u1")
	require.False(t, ok)
	require.Nil(t, s.GetCPAValues("u1"))
	img, _ := s.ProfileImageLastUpdated("u1")
	require.Zero(t, img)

	// The current user stays pinned together with its data.
	_, ok = s.UserById("me")
	require.True(t, ok)
	require.NotNil(t, s.GetCPAValues("me"))
	img, _ = s.ProfileImageLastUpdated("me")
	require.Equal(t, 9, img)

	// The survivors keep theirs.
	require.NotNil(t, s.GetCPAValues("u2"))
}

// TestWrapperEquivalence_Users checks that the legacy API and the reducers
// leave the store with the same selector results.
func TestWrapperEquivalence_Users(t *testing.T) {
	users := []*model.User{
		{Id: "u1", Username: "one", Email: "1@x.com"},
		{Id: "u2", Username: "two", Email: "2@x.com"},
	}
	cpa := map[string]json.RawMessage{"f": json.RawMessage(`"v"`)}

	legacy := newStore(t)
	require.NoError(t, legacy.SetUsers(users))
	require.NoError(t, legacy.SetStatus("u1", &model.Status{UserId: "u1", Status: "online"}))
	require.NoError(t, legacy.SetCPAValues("u1", cpa))

	reduced := newStore(t)
	reduced.BatchActions(
		store.Action{Type: store.UsersReceivedProfilesList, Data: users},
		store.Action{Type: store.UsersReceivedStatuses, Data: map[string]string{"u1": "online"}},
		store.Action{Type: store.UsersReceivedCpaValues, Data: &store.CPAValuesPayload{UserId: "u1", Values: cpa}},
	)

	for _, s := range []*MemStore{legacy, reduced} {
		require.ElementsMatch(t, []string{"u1", "u2"}, s.UserIds())
	}
	for _, id := range []string{"u1", "u2", "nope"} {
		a, errA := legacy.GetUser(id)
		b, errB := reduced.GetUser(id)
		require.NoError(t, errA)
		require.NoError(t, errB)
		require.Equal(t, a, b)

		sa, _ := legacy.Status(id)
		sb, _ := reduced.Status(id)
		require.Equal(t, sa, sb)
		require.Equal(t, legacy.GetCPAValues(id), reduced.GetCPAValues(id))
	}
	ua, _ := legacy.Users()
	ub, _ := reduced.Users()
	require.ElementsMatch(t, ua, ub)
}

func TestMemoryBoundsUsers(t *testing.T) {
	const events = 100000
	s := newUsersStore(t, 40, 20)
	require.NoError(t, s.SetUser(&model.User{Id: "me"}))

	for i := 0; i < events; i++ {
		id := fmt.Sprintf("%d", i)
		s.ReceivedProfile(&model.User{Id: id})
		s.ReceivedStatuses(map[string]string{id: "online"})
		s.ReceivedDndEndTimes(map[string]int64{id: 1})
		s.ReceivedStatusesIsManual(map[string]bool{id: true})
		s.ReceivedLastActivities(map[string]int64{id: 1})
		s.ReceivedCPAValues(id, map[string]json.RawMessage{"a": json.RawMessage(`1`)})
		require.NoError(t, s.SetProfileImage(id, i))
	}

	s.lock.RLock()
	defer s.lock.RUnlock()
	require.Equal(t, 40, s.users.profiles.len())
	require.Equal(t, 20, s.users.statuses.len())
	// Data coupled to a user never outlives it.
	require.LessOrEqual(t, len(s.users.cpaValues), 40)
	require.LessOrEqual(t, len(s.users.profileImages), 40)
	for id := range s.users.cpaValues {
		_, ok := s.users.profiles.get(id)
		require.True(t, ok || id == "me", id)
	}
	for id := range s.users.profileImages {
		_, ok := s.users.profiles.get(id)
		require.True(t, ok || id == "me", id)
	}
}
