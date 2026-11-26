// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

import (
	"testing"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"
	"github.com/mattermost/mattermost/server/public/model"

	"github.com/stretchr/testify/require"
)

func TestReducer_RECEIVED_PREFERENCES(t *testing.T) {
	s := newStore(t)

	prefs, err := s.Preferences()
	require.NoError(t, err)
	require.Nil(t, prefs)

	s.Dispatch(store.Action{Type: store.PreferencesReceivedPreferences, Data: model.Preferences{
		{UserId: "me", Category: "c1", Name: "n1", Value: "v1"},
		{UserId: "me", Category: "c1", Name: "n2", Value: "v2"},
	}})
	// Merge: n1 is replaced, n2 kept, other category added.
	s.Dispatch(store.Action{Type: store.PreferencesReceivedPreferences, Data: model.Preferences{
		{UserId: "me", Category: "c1", Name: "n1", Value: "new"},
		{UserId: "me", Category: "c2", Name: "n1", Value: "other"},
	}})
	// Idempotent.
	s.Dispatch(store.Action{Type: store.PreferencesReceivedPreferences, Data: model.Preferences{
		{UserId: "me", Category: "c2", Name: "n1", Value: "other"},
	}})

	prefs, err = s.Preferences()
	require.NoError(t, err)
	require.Equal(t, model.Preferences{
		{UserId: "me", Category: "c1", Name: "n1", Value: "new"},
		{UserId: "me", Category: "c1", Name: "n2", Value: "v2"},
		{UserId: "me", Category: "c2", Name: "n1", Value: "other"},
	}, prefs)

	p, ok := s.Preference("c1", "n1")
	require.True(t, ok)
	require.Equal(t, "new", p.Value)
	_, ok = s.Preference("c1", "missing")
	require.False(t, ok)

	require.Equal(t, model.Preferences{prefs[0], prefs[1]}, s.PreferencesByCategory("c1"))
	require.Empty(t, s.PreferencesByCategory("none"))
}

func TestReducer_DELETED_PREFERENCES(t *testing.T) {
	s := newStore(t)
	s.ReceivedPreferences(model.Preferences{
		{Category: "c", Name: "a", Value: "1"},
		{Category: "c", Name: "b", Value: "2"},
	})

	s.Dispatch(store.Action{Type: store.PreferencesDeletedPreferences, Data: model.Preferences{
		{Category: "c", Name: "a"}, {Category: "c", Name: "never-existed"},
	}})
	_, ok := s.Preference("c", "a")
	require.False(t, ok)
	_, ok = s.Preference("c", "b")
	require.True(t, ok)

	// Deleting from an empty store is a no-op.
	require.NoError(t, s.SetPreferences(nil))
	s.DeletedPreferences(model.Preferences{{Category: "c", Name: "a"}})
}

func TestReducer_LOGOUT_SUCCESS_Preferences(t *testing.T) {
	s := newStore(t)
	s.ReceivedPreferences(model.Preferences{{Category: "c", Name: "a", Value: "1"}})
	s.Dispatch(store.Action{Type: store.UsersLogoutSuccess})
	prefs, _ := s.Preferences()
	require.Nil(t, prefs)
}

func TestPreferenceSelectors(t *testing.T) {
	s := newStore(t)
	s.ReceivedPreferences(model.Preferences{
		{Category: "c", Name: "off", Value: "false"},
		{Category: "c", Name: "on", Value: "true"},
		{Category: "c", Name: "other", Value: "whatever"},
		{Category: "c", Name: "int", Value: "42"},
		{Category: "c", Name: "badint", Value: "x"},
	})

	v, ok := s.PreferenceValue("c", "on")
	require.True(t, ok)
	require.Equal(t, "true", v)
	_, ok = s.PreferenceValue("c", "nope")
	require.False(t, ok)

	require.False(t, s.PreferenceBool("c", "off", true))
	require.True(t, s.PreferenceBool("c", "on", false))
	require.True(t, s.PreferenceBool("c", "other", false), "anything but false is true")
	require.True(t, s.PreferenceBool("c", "nope", true))
	require.False(t, s.PreferenceBool("c", "nope", false))

	require.Equal(t, 42, s.PreferenceInt("c", "int", 7))
	require.Equal(t, 7, s.PreferenceInt("c", "badint", 7))
	require.Equal(t, 7, s.PreferenceInt("c", "nope", 7))
}

func TestCollapsedThreadsEnabled(t *testing.T) {
	pref := func(v string) model.Preferences {
		return model.Preferences{{
			Category: model.PreferenceCategoryDisplaySettings,
			Name:     model.PreferenceNameCollapsedThreadsEnabled,
			Value:    v,
		}}
	}
	tests := []struct {
		name   string
		config string
		prefs  model.Preferences
		want   bool
	}{
		{"disabled", model.CollapsedThreadsDisabled, pref("on"), false},
		{"always on", model.CollapsedThreadsAlwaysOn, pref("off"), true},
		{"default on, no pref", model.CollapsedThreadsDefaultOn, nil, true},
		{"default on, pref off", model.CollapsedThreadsDefaultOn, pref("off"), false},
		{"default off, no pref", model.CollapsedThreadsDefaultOff, nil, false},
		{"default off, pref on", model.CollapsedThreadsDefaultOff, pref("on"), true},
		{"no config", "", nil, false},
		{"no config, pref on", "", pref("on"), true},
		{"default off, legacy pref true", model.CollapsedThreadsDefaultOff, pref("true"), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newStore(t)
			s.SetClientConfig(map[string]string{"CollapsedThreads": tt.config})
			require.NoError(t, s.SetPreferences(tt.prefs))
			require.Equal(t, tt.want, s.CollapsedThreadsEnabled())
		})
	}
}

func TestSyncedDraftsEnabled(t *testing.T) {
	syncPref := func(v string) model.Preferences {
		return model.Preferences{{Category: model.PreferenceCategoryAdvancedSettings, Name: "sync_drafts", Value: v}}
	}
	tests := []struct {
		name    string
		allowed string
		prefs   model.Preferences
		want    bool
	}{
		{"not allowed", "false", nil, false},
		{"invalid config", "", nil, false},
		{"allowed, default", "true", nil, true},
		{"allowed, pref off", "true", syncPref("false"), false},
		{"allowed, pref on", "true", syncPref("true"), true},
		{"not allowed, pref on", "false", syncPref("true"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newStore(t)
			s.SetClientConfig(map[string]string{"AllowSyncedDrafts": tt.allowed})
			require.NoError(t, s.SetPreferences(tt.prefs))
			require.Equal(t, tt.want, s.SyncedDraftsEnabled())
		})
	}
}

func TestSetPreferencesEquivalence(t *testing.T) {
	first := model.Preferences{{Category: "c", Name: "a", Value: "1"}, {Category: "c", Name: "b", Value: "2"}}
	second := model.Preferences{{Category: "c", Name: "b", Value: "3"}}

	old := newStore(t)
	require.NoError(t, old.SetPreferences(first))
	require.NoError(t, old.SetPreferences(second)) // replace

	neu := newStore(t)
	neu.Dispatch(store.Action{Type: store.PreferencesReceivedPreferences, Data: first})
	neu.Dispatch(store.Action{Type: store.PreferencesDeletedPreferences, Data: model.Preferences{first[0]}})
	neu.Dispatch(store.Action{Type: store.PreferencesReceivedPreferences, Data: second})

	oldPrefs, _ := old.Preferences()
	newPrefs, _ := neu.Preferences()
	require.Equal(t, newPrefs, oldPrefs)

	// An empty (non-nil) replacement yields an empty result, not a stale one.
	require.NoError(t, old.SetPreferences(model.Preferences{}))
	oldPrefs, _ = old.Preferences()
	require.Empty(t, oldPrefs)
}
