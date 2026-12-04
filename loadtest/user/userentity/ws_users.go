// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package userentity

import (
	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/shared/mlog"
)

// handleStatusChangedEvent handles the status_change event.
// Mirrors handleStatusChangedEvent of websocket_actions.
func (ue *UserEntity) handleStatusChangedEvent(ev *model.WebSocketEvent) {
	data := ev.GetData()
	userId, _ := data["user_id"].(string)
	status, _ := data["status"].(string)
	if userId == "" || status == "" {
		return
	}
	// Only update the statuses of the users that are already stored, so that
	// the bounded statuses are not evicted by users that are not used.
	if _, ok := ue.store.UserById(userId); !ok && userId != ue.store.CurrentUserId() {
		return
	}
	ue.store.ReceivedStatuses(map[string]string{userId: status})
}

// handleUserUpdatedEvent handles the user_updated event, using only the data
// of the event.
// Mirrors handleUserUpdatedEvent of websocket_actions.
func (ue *UserEntity) handleUserUpdatedEvent(ev *model.WebSocketEvent) {
	user, err := decodeEventObject[model.User](ev, "user")
	if err != nil {
		mlog.Warn("userentity: failed to decode user_updated event", mlog.Err(err))
		return
	}
	if user.Id == "" {
		return
	}

	if user.Id == ue.store.CurrentUserId() {
		// Update the user to the unsanitized data of the event, if newer.
		if me, err := ue.store.User(); err == nil && user.UpdateAt > me.UpdateAt {
			ue.store.ReceivedMe(user)
		}
		return
	}

	// Only update the profiles that are already stored.
	if _, ok := ue.store.UserById(user.Id); ok {
		ue.store.ReceivedProfile(user)
	}
}
