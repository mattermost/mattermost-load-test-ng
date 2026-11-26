// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package store

// TeamsReader is the read side of the teams slice. It is embedded in UserStore.
// Selectors are added here only when a consumer outside memstore needs them.
type TeamsReader interface{}

// TeamsWriter is the write side of the teams slice. It is embedded in MutableUserStore.
// Reducers are added here only when a consumer outside memstore needs them.
type TeamsWriter interface{}
