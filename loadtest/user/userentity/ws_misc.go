// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package userentity

import (
	"time"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/shared/mlog"
)

// handlePreferenceChangedEvent handles the preference_changed event.
// Mirrors handlePreferenceChangedEvent of websocket_actions.
func (ue *UserEntity) handlePreferenceChangedEvent(ev *model.WebSocketEvent) {
	pref, err := decodeEventString[model.Preference](ev, "preference")
	if err != nil {
		mlog.Warn("userentity: failed to decode preference_changed event", mlog.Err(err))
		return
	}
	ue.store.ReceivedPreferences(model.Preferences{*pref})
}

// handlePreferencesChangedEvent handles the preferences_changed event.
// Mirrors handlePreferencesChangedEvent of websocket_actions.
func (ue *UserEntity) handlePreferencesChangedEvent(ev *model.WebSocketEvent) {
	prefs, err := decodeEventString[model.Preferences](ev, "preferences")
	if err != nil {
		mlog.Warn("userentity: failed to decode preferences_changed event", mlog.Err(err))
		return
	}
	ue.store.ReceivedPreferences(*prefs)
}

// handlePreferencesDeletedEvent handles the preferences_deleted event.
// Mirrors handlePreferencesDeletedEvent of websocket_actions.
func (ue *UserEntity) handlePreferencesDeletedEvent(ev *model.WebSocketEvent) {
	prefs, err := decodeEventString[model.Preferences](ev, "preferences")
	if err != nil {
		mlog.Warn("userentity: failed to decode preferences_deleted event", mlog.Err(err))
		return
	}
	ue.store.DeletedPreferences(*prefs)
}

// handleRoleUpdatedEvent handles the role_updated event.
// Mirrors handleRoleUpdatedEvent of websocket_actions.
func (ue *UserEntity) handleRoleUpdatedEvent(ev *model.WebSocketEvent) {
	role, err := decodeEventString[model.Role](ev, "role")
	if err != nil {
		mlog.Warn("userentity: failed to decode role_updated event", mlog.Err(err))
		return
	}
	ue.store.ReceivedRole(role)
}

// handleConfigChangedEvent handles the config_changed event.
// Mirrors handleConfigChanged of websocket_actions.
func (ue *UserEntity) handleConfigChangedEvent(ev *model.WebSocketEvent) {
	config, err := decodeEventObject[map[string]string](ev, "config")
	if err != nil {
		mlog.Warn("userentity: failed to decode config_changed event", mlog.Err(err))
		return
	}
	ue.store.ClientConfigReceived(*config)
}

// handleLicenseChangedEvent handles the license_changed event.
// Mirrors handleLicenseChanged of websocket_actions.
func (ue *UserEntity) handleLicenseChangedEvent(ev *model.WebSocketEvent) {
	license, err := decodeEventObject[map[string]string](ev, "license")
	if err != nil {
		mlog.Warn("userentity: failed to decode license_changed event", mlog.Err(err))
		return
	}
	ue.store.ClientLicenseReceived(*license)
}

// handleUpdateTeamEvent handles the update_team event, for stored teams.
// Mirrors handleUpdateTeamEvent of websocket_actions.
func (ue *UserEntity) handleUpdateTeamEvent(ev *model.WebSocketEvent) {
	team, err := decodeEventString[model.Team](ev, "team")
	if err != nil {
		mlog.Warn("userentity: failed to decode update_team event", mlog.Err(err))
		return
	}
	if _, ok := ue.store.TeamById(team.Id); ok {
		ue.store.ReceivedTeam(team)
	}
}

// handleDeleteTeamEvent handles the delete_team event, for stored teams that
// are not deleted yet. Selecting another team is left to the controllers.
// Mirrors handleDeleteTeamEvent of websocket_actions.
func (ue *UserEntity) handleDeleteTeamEvent(ev *model.WebSocketEvent) {
	team, err := decodeEventString[model.Team](ev, "team")
	if err != nil {
		mlog.Warn("userentity: failed to decode delete_team event", mlog.Err(err))
		return
	}
	if stored, ok := ue.store.TeamById(team.Id); !ok || stored.DeleteAt != 0 {
		return
	}
	ue.store.BatchActions(
		store.Action{Type: store.TeamsReceivedTeamDeleted, Data: &model.Team{Id: team.Id}},
		store.Action{Type: store.TeamsReceivedTeam, Data: team},
	)
}

// handleRestoreTeamEvent handles the restore_team event, for stored teams.
// Mirrors the unarchive of a team in websocket_actions.
func (ue *UserEntity) handleRestoreTeamEvent(ev *model.WebSocketEvent) {
	team, err := decodeEventString[model.Team](ev, "team")
	if err != nil {
		mlog.Warn("userentity: failed to decode restore_team event", mlog.Err(err))
		return
	}
	if _, ok := ue.store.TeamById(team.Id); ok {
		ue.store.ReceivedTeamUnarchived(team)
	}
}

// handleLeaveTeamEvent handles the leave_team event: the current user leaves
// the team, or another user is removed from the team and from its channels.
// Mirrors handleLeaveTeamEvent of websocket_actions.
func (ue *UserEntity) handleLeaveTeamEvent(ev *model.WebSocketEvent) {
	teamId := eventString(ev, "team_id")
	userId := eventString(ev, "user_id")
	if teamId == "" || userId == "" {
		return
	}
	if userId == ue.store.CurrentUserId() {
		ue.store.LeaveTeam(teamId)
		return
	}

	channels := ue.store.ChannelsInTeam(teamId)
	actions := make([]store.Action, 0, len(channels)+1)
	actions = append(actions, store.Action{
		Type: store.TeamsRemoveMemberFromTeam,
		Data: &model.TeamMember{TeamId: teamId, UserId: userId},
	})
	for _, ch := range channels {
		actions = append(actions, store.Action{
			Type: store.ChannelsRemoveMemberFromChannel,
			Data: store.ChannelRemovalPayload{Id: ch.Id, UserId: userId},
		})
	}
	ue.store.BatchActions(actions...)
}

// handleAddedToTeamEvent handles the added_to_team event. The event only has
// ids, and the webapp fetches the team, the member and the channels, so
// there is nothing to store: that is left to the controllers.
// Mirrors handleTeamAddedEvent of websocket_actions.
func (ue *UserEntity) handleAddedToTeamEvent(ev *model.WebSocketEvent) {}

// handleAddEmojiEvent handles the emoji_added event.
// Mirrors handleAddEmoji of websocket_actions.
func (ue *UserEntity) handleAddEmojiEvent(ev *model.WebSocketEvent) {
	emoji, err := decodeEventString[model.Emoji](ev, "emoji")
	if err != nil {
		mlog.Warn("userentity: failed to decode emoji_added event", mlog.Err(err))
		return
	}
	ue.store.ReceivedCustomEmoji(emoji)
}

// draftTeamId returns the team the draft of the channel is stored under: the
// one of the channel, or the current one for DMs and GMs (the drafts are
// fetched by team, DMs and GMs included). The channel has to be stored.
func (ue *UserEntity) draftTeamId(channelId string) (string, bool) {
	ch, ok := ue.storedChannel(channelId)
	if !ok {
		return "", false
	}
	if ch.TeamId == "" {
		return ue.store.CurrentTeamId(), true
	}
	return ch.TeamId, true
}

// handleDraftUpsertEvent handles the drafts_created and drafts_updated events,
// for stored channels.
// Mirrors handleUpsertDraftEvent of websocket_actions.
func (ue *UserEntity) handleDraftUpsertEvent(ev *model.WebSocketEvent) {
	draft, err := decodeEventString[model.Draft](ev, "draft")
	if err != nil {
		mlog.Warn("userentity: failed to decode draft event", mlog.Err(err))
		return
	}
	if teamId, ok := ue.draftTeamId(draft.ChannelId); ok {
		ue.store.Dispatch(store.Action{Type: store.DraftsUpsertUserDraft, Data: &store.DraftUpserted{TeamId: teamId, Draft: draft}})
	}
}

// handleDraftDeletedEvent handles the drafts_deleted event, for stored channels.
// Mirrors handleDeleteDraftEvent of websocket_actions.
func (ue *UserEntity) handleDraftDeletedEvent(ev *model.WebSocketEvent) {
	draft, err := decodeEventString[model.Draft](ev, "draft")
	if err != nil {
		mlog.Warn("userentity: failed to decode drafts_deleted event", mlog.Err(err))
		return
	}
	if teamId, ok := ue.draftTeamId(draft.ChannelId); ok {
		ue.store.Dispatch(store.Action{Type: store.DraftsDeleteUserDraft, Data: &store.DraftDeleted{TeamId: teamId, ChannelId: draft.ChannelId, RootId: draft.RootId}})
	}
}

// scheduledPostTeamId returns the team of the channel of the scheduled post, or
// "" (the DMs and GMs bucket) if the channel is not stored.
func (ue *UserEntity) scheduledPostTeamId(sp *model.ScheduledPost) string {
	if ch, ok := ue.storedChannel(sp.ChannelId); ok {
		return ch.TeamId
	}
	return ""
}

// handleScheduledPostEvent stores the scheduled post of the event.
func (ue *UserEntity) handleScheduledPostEvent(ev *model.WebSocketEvent, actionType store.ActionType) {
	sp, err := decodeEventString[model.ScheduledPost](ev, "scheduledPost")
	if err != nil {
		mlog.Warn("userentity: failed to decode scheduled post event", mlog.Err(err))
		return
	}
	ue.store.Dispatch(store.Action{Type: actionType, Data: &store.ScheduledPostReceived{ScheduledPost: sp, TeamId: ue.scheduledPostTeamId(sp)}})
}

// handleScheduledPostCreatedEvent handles the scheduled_post_created event.
// Mirrors handleCreateScheduledPostEvent of websocket_actions.
func (ue *UserEntity) handleScheduledPostCreatedEvent(ev *model.WebSocketEvent) {
	ue.handleScheduledPostEvent(ev, store.ScheduledPostsSingleScheduledPostReceived)
}

// handleScheduledPostUpdatedEvent handles the scheduled_post_updated event.
// Mirrors handleUpdateScheduledPostEvent of websocket_actions.
func (ue *UserEntity) handleScheduledPostUpdatedEvent(ev *model.WebSocketEvent) {
	ue.handleScheduledPostEvent(ev, store.ScheduledPostsScheduledPostUpdated)
}

// handleScheduledPostDeletedEvent handles the scheduled_post_deleted event.
// Mirrors handleDeleteScheduledPostEvent of websocket_actions.
func (ue *UserEntity) handleScheduledPostDeletedEvent(ev *model.WebSocketEvent) {
	sp, err := decodeEventString[model.ScheduledPost](ev, "scheduledPost")
	if err != nil {
		mlog.Warn("userentity: failed to decode scheduled_post_deleted event", mlog.Err(err))
		return
	}
	ue.store.Dispatch(store.Action{Type: store.ScheduledPostsScheduledPostDeleted, Data: &store.ScheduledPostDeleted{ScheduledPost: sp}})
}

// handleTypingEvent handles the typing event. Like the webapp, the typing
// bucket is the channel id followed by the root post id (if any); the users
// stopping to type expire lazily.
// Mirrors handleUserTypingEvent of websocket_actions.
func (ue *UserEntity) handleTypingEvent(ev *model.WebSocketEvent) {
	channelId := ev.GetBroadcast().ChannelId
	userId := eventString(ev, "user_id")
	if channelId == "" || userId == "" || userId == ue.store.CurrentUserId() {
		return
	}
	ue.store.Dispatch(store.Action{
		Type: store.WebSocketTyping,
		Data: &store.TypingReceived{Id: channelId + eventString(ev, "parent_id"), UserId: userId, Now: time.Now().UnixMilli()},
	})
}
