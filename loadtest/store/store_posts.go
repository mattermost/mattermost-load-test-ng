// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package store

// PostsReader is the read side of the posts, reactions, files and emojis slice. It is embedded in UserStore.
// Selectors are added here only when a consumer outside memstore needs them.
type PostsReader interface{}

// PostsWriter is the write side of the posts, reactions, files and emojis slice. It is embedded in MutableUserStore.
// Reducers are added here only when a consumer outside memstore needs them.
type PostsWriter interface{}
