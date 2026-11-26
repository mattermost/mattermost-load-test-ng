// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package store

// ChannelsReader is the read side of the channels, categories and bookmarks slice. It is embedded in UserStore.
// Selectors are added here only when a consumer outside memstore needs them.
type ChannelsReader interface{}

// ChannelsWriter is the write side of the channels, categories and bookmarks slice. It is embedded in MutableUserStore.
// Reducers are added here only when a consumer outside memstore needs them.
type ChannelsWriter interface{}
