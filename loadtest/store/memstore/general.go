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

// Set ClientConfig stores the given  limited configuration settings.
func (s *MemStore) SetClientConfig(config map[string]string) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.general.clientConfig = config

	// Populate FF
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

// SetLicense stores the given license in the store.
func (s *MemStore) SetLicense(license map[string]string) error {
	s.lock.Lock()
	defer s.lock.Unlock()

	s.general.license = license
	return nil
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

// generalReducers returns the reducers of the slice by action type.
func generalReducers() map[store.ActionType]reducerFn {
	return map[store.ActionType]reducerFn{}
}
