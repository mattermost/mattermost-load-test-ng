// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package store

import "encoding/json"

// Payloads of the actions of the users slice that are not a plain model type.
// The rest are: RECEIVED_ME, RECEIVED_PROFILE (*model.User),
// RECEIVED_PROFILES_LIST ([]*model.User), RECEIVED_STATUSES (map[string]string),
// RECEIVED_DND_END_TIMES and RECEIVED_LAST_ACTIVITIES (map[string]int64) and
// RECEIVED_STATUSES_IS_MANUAL (map[string]bool).

// CPAValuesPayload is the payload of RECEIVED_CPA_VALUES.
type CPAValuesPayload struct {
	UserId string
	Values map[string]json.RawMessage
}

// ClearCPAValuesPayload is the payload of CLEAR_CPA_VALUES.
type ClearCPAValuesPayload struct {
	FieldId string
}

// ProfileNoLongerVisiblePayload is the payload of PROFILE_NO_LONGER_VISIBLE.
type ProfileNoLongerVisiblePayload struct {
	UserId string
}
