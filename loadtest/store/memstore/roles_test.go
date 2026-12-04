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

func TestReducer_RECEIVED_ROLES(t *testing.T) {
	s := newStore(t)

	s.Dispatch(store.Action{Type: store.RolesReceivedRoles, Data: []*model.Role{
		{Id: "id1", Name: "a", Permissions: []string{"p1"}},
		{Id: "id2", Name: "b", Permissions: []string{"p2"}},
	}})
	// Merge: "b" is replaced, "a" is kept, "c" added. Nil and unnamed are ignored.
	s.Dispatch(store.Action{Type: store.RolesReceivedRoles, Data: []*model.Role{
		{Id: "id2", Name: "b", Permissions: []string{"p3"}},
		{Id: "id3", Name: "c"},
		nil,
		{Id: "id4"},
	}})
	// Idempotent.
	s.Dispatch(store.Action{Type: store.RolesReceivedRoles, Data: []*model.Role{{Id: "id3", Name: "c"}}})

	roles, err := s.Roles()
	require.NoError(t, err)
	require.Len(t, roles, 3)
	require.Equal(t, []string{"a", "b", "c"}, []string{roles[0].Name, roles[1].Name, roles[2].Name})

	b, ok := s.Role("b")
	require.True(t, ok)
	require.Equal(t, []string{"p3"}, b.Permissions)
	_, ok = s.Role("id1")
	require.False(t, ok, "roles are keyed by name, not by id")

	// The store does not alias the caller's permissions, nor the returned ones.
	perms := []string{"x"}
	s.ReceivedRole(&model.Role{Name: "d", Permissions: perms})
	perms[0] = "y"
	d, _ := s.Role("d")
	require.Equal(t, []string{"x"}, d.Permissions)
	d.Permissions[0] = "z"
	d, _ = s.Role("d")
	require.Equal(t, []string{"x"}, d.Permissions)
}

func TestReducer_RECEIVED_ROLE(t *testing.T) {
	s := newStore(t)

	s.Dispatch(store.Action{Type: store.RolesReceivedRole, Data: &model.Role{Name: "a", Permissions: []string{"p1"}}})
	s.Dispatch(store.Action{Type: store.RolesReceivedRole, Data: &model.Role{Name: "b"}})
	s.Dispatch(store.Action{Type: store.RolesReceivedRole, Data: &model.Role{Name: "a", Permissions: []string{"p2"}}})
	s.Dispatch(store.Action{Type: store.RolesReceivedRole, Data: "wrong payload"})

	a, ok := s.Role("a")
	require.True(t, ok)
	require.Equal(t, []string{"p2"}, a.Permissions)
	roles, _ := s.Roles()
	require.Len(t, roles, 2)
}

func TestReducer_LOGOUT_SUCCESS_Roles(t *testing.T) {
	s := newStore(t)
	s.ReceivedRole(&model.Role{Name: "a"})
	s.Dispatch(store.Action{Type: store.UsersLogoutSuccess})
	roles, _ := s.Roles()
	require.Empty(t, roles)
}

func TestHaveIPermission(t *testing.T) {
	s := newStore(t)
	require.NoError(t, s.SetUser(&model.User{Id: "me", Roles: "system_user custom"}))
	s.ReceivedRoles([]*model.Role{
		{Name: "system_user", Permissions: []string{"sys_perm"}},
		{Name: "custom", Permissions: []string{"custom_perm"}},
		{Name: "team_user", Permissions: []string{"team_perm"}},
		{Name: "team_admin", Permissions: []string{"team_admin_perm"}},
		{Name: "channel_user", Permissions: []string{"chan_perm"}},
		{Name: "channel_admin", Permissions: []string{"chan_admin_perm"}},
	})
	require.NoError(t, s.SetTeamMember("t1", &model.TeamMember{TeamId: "t1", UserId: "me", SchemeUser: true}))
	require.NoError(t, s.SetTeamMember("t2", &model.TeamMember{TeamId: "t2", UserId: "me", Roles: "team_admin"}))
	require.NoError(t, s.SetChannelMember("c1", &model.ChannelMember{ChannelId: "c1", UserId: "me", SchemeUser: true, SchemeAdmin: true}))

	require.True(t, s.HaveISystemPermission("sys_perm"))
	require.True(t, s.HaveISystemPermission("custom_perm"))
	require.False(t, s.HaveISystemPermission("team_perm"))

	require.True(t, s.HaveITeamPermission("t1", "sys_perm"))
	require.True(t, s.HaveITeamPermission("t1", "team_perm"))
	require.False(t, s.HaveITeamPermission("t1", "team_admin_perm"))
	require.True(t, s.HaveITeamPermission("t2", "team_admin_perm"), "explicit role names count")
	require.False(t, s.HaveITeamPermission("unknown", "team_perm"))
	require.True(t, s.HaveITeamPermission("unknown", "sys_perm"))

	require.True(t, s.HaveIChannelPermission("t1", "c1", "chan_perm"))
	require.True(t, s.HaveIChannelPermission("t1", "c1", "chan_admin_perm"))
	require.True(t, s.HaveIChannelPermission("t1", "c1", "team_perm"))
	require.True(t, s.HaveIChannelPermission("t1", "c1", "sys_perm"))
	require.False(t, s.HaveIChannelPermission("t1", "other", "chan_perm"))
	require.False(t, s.HaveIChannelPermission("t1", "c1", "nope"))
}

func TestHaveIPermission_NoUser(t *testing.T) {
	s := newStore(t)
	s.ReceivedRole(&model.Role{Name: "system_user", Permissions: []string{"p"}})
	require.False(t, s.HaveISystemPermission("p"))
	require.False(t, s.HaveIChannelPermission("t", "c", "p"))
}

func TestSetRolesEquivalence(t *testing.T) {
	roles := []*model.Role{
		{Id: "1", Name: "a", Permissions: []string{"x"}},
		{Id: "2", Name: "b"},
	}
	old := newStore(t)
	require.NoError(t, old.SetRoles(roles))
	require.NoError(t, old.SetRoles(roles[:1])) // replace semantics

	neu := newStore(t)
	neu.Dispatch(store.Action{Type: store.RolesReceivedRoles, Data: roles[:1]})

	oldRoles, _ := old.Roles()
	newRoles, _ := neu.Roles()
	require.Equal(t, newRoles, oldRoles)
	require.Len(t, oldRoles, 1)
}

func TestMemoryBoundsRolesPrefs(t *testing.T) {
	s := newStore(t)
	for i := 0; i < 100000; i++ {
		s.ReceivedRoles([]*model.Role{{Name: fmt.Sprintf("role%d", i%20), Permissions: []string{"p"}}})
		s.ReceivedPreferences(model.Preferences{{Category: "c", Name: fmt.Sprintf("n%d", i%20), Value: "v"}})
	}
	s.lock.RLock()
	defer s.lock.RUnlock()
	require.Len(t, s.roles.byName, 20)
	require.Len(t, s.preferences.mine, 20)
}
