// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package memstore

// Mirrors W/reducers/entities/general.ts and W/selectors/entities/general.ts.

import (
	"strconv"
	"strings"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"

	"github.com/blang/semver"
	"github.com/mattermost/mattermost/server/public/model"
)

// generalState holds the general slice.
type generalState struct {
	config        *model.Config
	clientConfig  map[string]string
	featureFlags  map[string]bool
	license       map[string]string
	serverVersion semver.Version
}

// reset empties the slice (LOGOUT_SUCCESS). featureFlags is kept on purpose, as
// the old Clear() did; revisit it with the general slice in P3.
func (g *generalState) reset() {
	g.config = nil
	g.clientConfig = map[string]string{}
	g.license = map[string]string{}
}

// ClientConfig returns the limited server configuration settings for user.
func (s *MemStore) ClientConfig() map[string]string {
	s.lock.RLock()
	defer s.lock.RUnlock()
	return s.general.clientConfig
}

// FeatureFlags returns a map of the features flags stored in the client config.
func (s *MemStore) FeatureFlags() map[string]bool {
	s.lock.RLock()
	defer s.lock.RUnlock()
	return s.general.featureFlags
}

// Config returns the server configuration settings.
func (s *MemStore) Config() model.Config {
	s.lock.RLock()
	defer s.lock.RUnlock()
	if s.general.config == nil {
		return model.Config{}
	}
	return *s.general.config
}

// SetConfig stores the given configuration settings.
func (s *MemStore) SetConfig(config *model.Config) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.general.config = config
}

// SetClientConfig stores the given limited configuration settings, replacing
// the previous ones. Use ClientConfigReceived to merge.
func (s *MemStore) SetClientConfig(config map[string]string) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.general.clientConfig = config
	s.rebuildFeatureFlagsLocked()
}

// rebuildFeatureFlagsLocked derives the feature flags from the client config.
// The caller holds s.lock.
func (s *MemStore) rebuildFeatureFlagsLocked() {
	s.general.featureFlags = map[string]bool{}
	for k, v := range s.general.clientConfig {
		// We avoid an extra call to strings.HasPrefix by checking the returned length.
		// If the prefix matches then the returned string must be shorter.
		if ffKey := strings.TrimPrefix(k, "FeatureFlag"); len(ffKey) < len(k) {
			v, err := strconv.ParseBool(v)
			if err != nil {
				continue
			}
			s.general.featureFlags[ffKey] = v
		}
	}
}

// ClientConfigReceived handles CLIENT_CONFIG_RECEIVED. It merges the given
// settings into the stored ones and rebuilds the feature flags.
func (s *MemStore) ClientConfigReceived(config map[string]string) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.clientConfigReceivedLocked(config)
}

func (s *MemStore) clientConfigReceivedLocked(config map[string]string) {
	// A new map, since readers may hold the previous one.
	merged := make(map[string]string, len(s.general.clientConfig)+len(config))
	for k, v := range s.general.clientConfig {
		merged[k] = v
	}
	for k, v := range config {
		merged[k] = v
	}
	s.general.clientConfig = merged
	s.rebuildFeatureFlagsLocked()
}

// SetLicense stores the given license in the store.
func (s *MemStore) SetLicense(license map[string]string) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	s.general.license = license
	return nil
}

// ClientLicenseReceived handles CLIENT_LICENSE_RECEIVED. It replaces the license.
func (s *MemStore) ClientLicenseReceived(license map[string]string) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.clientLicenseReceivedLocked(license)
}

func (s *MemStore) clientLicenseReceivedLocked(license map[string]string) {
	c := make(map[string]string, len(license))
	for k, v := range license {
		c[k] = v
	}
	s.general.license = c
}

// License returns a copy of the client license.
func (s *MemStore) License() map[string]string {
	s.lock.RLock()
	defer s.lock.RUnlock()

	c := make(map[string]string, len(s.general.license))
	for k, v := range s.general.license {
		c[k] = v
	}
	return c
}

// IsCloud returns whether the license is a cloud one.
func (s *MemStore) IsCloud() bool {
	s.lock.RLock()
	defer s.lock.RUnlock()
	return s.general.license["Cloud"] == "true"
}

// LicenseSku returns the short name of the license SKU, or "".
func (s *MemStore) LicenseSku() string {
	s.lock.RLock()
	defer s.lock.RUnlock()
	return s.general.license["SkuShortName"]
}

// FeatureFlagValue returns the value of the feature flag with the given key
// (without the FeatureFlag prefix) as sent by the server.
func (s *MemStore) FeatureFlagValue(key string) (string, bool) {
	s.lock.RLock()
	defer s.lock.RUnlock()
	v, ok := s.general.clientConfig["FeatureFlag"+key]
	return v, ok
}

// ServerVersion returns the server version string.
func (s *MemStore) ServerVersion() semver.Version {
	s.lock.RLock()
	defer s.lock.RUnlock()
	return s.general.serverVersion
}

// SetServerVersion stores the given server version.
func (s *MemStore) SetServerVersion(version semver.Version) error {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.general.serverVersion = version
	return nil
}

// ReceivedServerVersion handles RECEIVED_SERVER_VERSION.
func (s *MemStore) ReceivedServerVersion(version semver.Version) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.general.serverVersion = version
}

// generalReducers returns the reducers of the slice by action type. The
// payloads are: CLIENT_CONFIG_RECEIVED and CLIENT_LICENSE_RECEIVED a
// map[string]string; RECEIVED_SERVER_VERSION a semver.Version or a version
// string (unparsable strings are ignored).
func generalReducers() map[store.ActionType]reducerFn {
	return map[store.ActionType]reducerFn{
		store.GeneralClientConfigReceived: func(s *MemStore, a store.Action) {
			if c, ok := a.Data.(map[string]string); ok {
				s.clientConfigReceivedLocked(c)
			}
		},
		store.GeneralClientLicenseReceived: func(s *MemStore, a store.Action) {
			if l, ok := a.Data.(map[string]string); ok {
				s.clientLicenseReceivedLocked(l)
			}
		},
		store.GeneralReceivedServerVersion: func(s *MemStore, a store.Action) {
			switch v := a.Data.(type) {
			case semver.Version:
				s.general.serverVersion = v
			case string:
				if parsed, err := semver.Parse(v); err == nil {
					s.general.serverVersion = parsed
				}
			}
		},
	}
}
