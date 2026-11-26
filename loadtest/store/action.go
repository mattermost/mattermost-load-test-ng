// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package store

// ActionType identifies a store action. Its value is the webapp action type
// string (or an LT_ prefixed string for load-test-only actions).
type ActionType = string

// Action mirrors a Redux action: a type and its payload.
// Data is a pointer or a small struct, never a copied map.
type Action struct {
	Type ActionType
	Data any
}
