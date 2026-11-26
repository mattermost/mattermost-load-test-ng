// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package store

// MiscReader is the read side of the drafts, scheduled posts, search and typing slice. It is embedded in UserStore.
// Selectors are added here only when a consumer outside memstore needs them.
type MiscReader interface{}

// MiscWriter is the write side of the drafts, scheduled posts, search and typing slice. It is embedded in MutableUserStore.
// Reducers are added here only when a consumer outside memstore needs them.
type MiscWriter interface{}
