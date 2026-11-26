// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package store

// ThreadsReader is the read side of the threads slice. It is embedded in UserStore.
// Selectors are added here only when a consumer outside memstore needs them.
type ThreadsReader interface{}

// ThreadsWriter is the write side of the threads slice. It is embedded in MutableUserStore.
// Reducers are added here only when a consumer outside memstore needs them.
type ThreadsWriter interface{}
