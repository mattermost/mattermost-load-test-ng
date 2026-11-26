// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package store

import "github.com/blang/semver"

// GeneralReader is the read side of the general slice. It is embedded in UserStore.
// Selectors are added here only when a consumer outside memstore needs them.
type GeneralReader interface {
	// FeatureFlagValue returns the value sent by the server for the feature flag
	// (key without the FeatureFlag prefix).
	FeatureFlagValue(key string) (string, bool)
	// License returns a copy of the client license.
	License() map[string]string
	// IsCloud returns whether the license is a cloud one.
	IsCloud() bool
	// LicenseSku returns the short name of the license SKU, or "".
	LicenseSku() string
}

// GeneralWriter is the write side of the general slice. It is embedded in MutableUserStore.
// Reducers are added here only when a consumer outside memstore needs them.
type GeneralWriter interface {
	// ClientConfigReceived merges the given settings into the client config.
	ClientConfigReceived(config map[string]string)
	// ClientLicenseReceived replaces the client license.
	ClientLicenseReceived(license map[string]string)
	// ReceivedServerVersion stores the server version.
	ReceivedServerVersion(version semver.Version)
}
