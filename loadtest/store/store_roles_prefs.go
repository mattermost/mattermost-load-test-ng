// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package store

// RolesPrefsReader is the read side of the roles and preferences slice. It is embedded in UserStore.
// Selectors are added here only when a consumer outside memstore needs them.
type RolesPrefsReader interface{}

// RolesPrefsWriter is the write side of the roles and preferences slice. It is embedded in MutableUserStore.
// Reducers are added here only when a consumer outside memstore needs them.
type RolesPrefsWriter interface{}
