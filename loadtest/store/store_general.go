// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package store

// GeneralReader is the read side of the general slice. It is embedded in UserStore.
// Selectors are added here only when a consumer outside memstore needs them.
type GeneralReader interface{}

// GeneralWriter is the write side of the general slice. It is embedded in MutableUserStore.
// Reducers are added here only when a consumer outside memstore needs them.
type GeneralWriter interface{}
