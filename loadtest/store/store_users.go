// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package store

// UsersReader is the read side of the users slice. It is embedded in UserStore.
// Selectors are added here only when a consumer outside memstore needs them.
type UsersReader interface{}

// UsersWriter is the write side of the users slice. It is embedded in MutableUserStore.
// Reducers are added here only when a consumer outside memstore needs them.
type UsersWriter interface{}
