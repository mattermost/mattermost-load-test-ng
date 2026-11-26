// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

import (
	"fmt"
	"testing"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"

	"github.com/blang/semver"
	"github.com/stretchr/testify/require"
)

func TestReducer_CLIENT_CONFIG_RECEIVED(t *testing.T) {
	s := newStore(t)
	s.Dispatch(store.Action{Type: store.GeneralClientConfigReceived, Data: map[string]string{
		"SiteName":              "a",
		"FeatureFlagFoo":        "true",
		"FeatureFlagBar":        "false",
		"FeatureFlagNotABool":   "x",
		"UnrelatedFeatureFlagZ": "true",
	}})
	prev := s.ClientConfig()
	require.Equal(t, map[string]bool{"Foo": true, "Bar": false}, s.FeatureFlags())

	// Merge: old keys stay, new ones are added, flags are rebuilt.
	s.Dispatch(store.Action{Type: store.GeneralClientConfigReceived, Data: map[string]string{
		"SiteName":       "b",
		"FeatureFlagBar": "true",
	}})
	cfg := s.ClientConfig()
	require.Equal(t, "b", cfg["SiteName"])
	require.Equal(t, "x", cfg["FeatureFlagNotABool"])
	require.Equal(t, map[string]bool{"Foo": true, "Bar": true}, s.FeatureFlags())
	require.Equal(t, "a", prev["SiteName"], "readers holding the old map are not affected")

	v, ok := s.FeatureFlagValue("Foo")
	require.True(t, ok)
	require.Equal(t, "true", v)
	_, ok = s.FeatureFlagValue("Missing")
	require.False(t, ok)

	// Wrong payloads are ignored.
	s.Dispatch(store.Action{Type: store.GeneralClientConfigReceived, Data: 3})
	require.Equal(t, "b", s.ClientConfig()["SiteName"])
}

func TestReducer_CLIENT_LICENSE_RECEIVED(t *testing.T) {
	s := newStore(t)
	require.False(t, s.IsCloud())
	in := map[string]string{"IsLicensed": "true", "Cloud": "true", "SkuShortName": "enterprise"}
	s.Dispatch(store.Action{Type: store.GeneralClientLicenseReceived, Data: in})
	require.True(t, s.IsCloud())
	require.Equal(t, "enterprise", s.LicenseSku())

	// The store keeps its own copy, and License returns a copy.
	in["Cloud"] = "false"
	require.True(t, s.IsCloud())
	lic := s.License()
	lic["Cloud"] = "false"
	require.True(t, s.IsCloud())

	// Replace, not merge.
	s.ClientLicenseReceived(map[string]string{"IsLicensed": "false"})
	require.False(t, s.IsCloud())
	require.Equal(t, "", s.LicenseSku())
}

func TestReducer_RECEIVED_SERVER_VERSION(t *testing.T) {
	s := newStore(t)
	s.Dispatch(store.Action{Type: store.GeneralReceivedServerVersion, Data: "9.5.1"})
	require.Equal(t, semver.MustParse("9.5.1"), s.ServerVersion())
	s.Dispatch(store.Action{Type: store.GeneralReceivedServerVersion, Data: semver.MustParse("10.0.0")})
	require.Equal(t, semver.MustParse("10.0.0"), s.ServerVersion())
	s.Dispatch(store.Action{Type: store.GeneralReceivedServerVersion, Data: "garbage"})
	require.Equal(t, semver.MustParse("10.0.0"), s.ServerVersion())
	s.ReceivedServerVersion(semver.MustParse("1.2.3"))
	require.Equal(t, semver.MustParse("1.2.3"), s.ServerVersion())
}

func TestGeneralClearKeepsServerVersion(t *testing.T) {
	s := newStore(t)
	s.ReceivedServerVersion(semver.MustParse("9.5.1"))
	s.ClientConfigReceived(map[string]string{"A": "b"})
	s.Clear()
	require.Equal(t, semver.MustParse("9.5.1"), s.ServerVersion())
	require.Empty(t, s.ClientConfig())
}

func TestGeneralWrapperEquivalence(t *testing.T) {
	cfg := map[string]string{"FeatureFlagX": "true", "SiteName": "s"}
	lic := map[string]string{"Cloud": "true", "SkuShortName": "pro"}

	old := newStore(t)
	old.SetClientConfig(cfg)
	require.NoError(t, old.SetLicense(lic))
	require.NoError(t, old.SetServerVersion(semver.MustParse("9.0.0")))

	neu := newStore(t)
	neu.BatchActions(
		store.Action{Type: store.GeneralClientConfigReceived, Data: cfg},
		store.Action{Type: store.GeneralClientLicenseReceived, Data: lic},
		store.Action{Type: store.GeneralReceivedServerVersion, Data: "9.0.0"},
	)

	require.Equal(t, old.ClientConfig(), neu.ClientConfig())
	require.Equal(t, old.FeatureFlags(), neu.FeatureFlags())
	require.Equal(t, old.License(), neu.License())
	require.Equal(t, old.IsCloud(), neu.IsCloud())
	require.Equal(t, old.ServerVersion(), neu.ServerVersion())

	// SetClientConfig stays a replace.
	old.SetClientConfig(map[string]string{"Other": "1"})
	require.Equal(t, map[string]string{"Other": "1"}, old.ClientConfig())
	require.Empty(t, old.FeatureFlags())
}

// Repeating the same events never grows the general slice.
func TestMemoryBoundsGeneral(t *testing.T) {
	s := newStore(t)
	for i := 0; i < 100000; i++ {
		s.ClientConfigReceived(map[string]string{fmt.Sprintf("K%d", i%10): "v", "FeatureFlagA": "true"})
		s.ClientLicenseReceived(map[string]string{"Cloud": "true"})
	}
	s.lock.RLock()
	defer s.lock.RUnlock()
	require.Len(t, s.general.clientConfig, 11)
	require.Len(t, s.general.featureFlags, 1)
	require.Len(t, s.general.license, 1)
}
