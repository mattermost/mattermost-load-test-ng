// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package userentity

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/user/websocket"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/shared/mlog"
)

const (
	// Same as the webapp settings.
	minWebsocketReconnectDuration = 3 * time.Second
	maxWebsocketReconnectDuration = 5 * time.Minute
	maxWebsocketFails             = 7
)

var errSeqMismatch = errors.New("mismatch in server sequence number")

// wsEventHandlers routes the WebSocket events to their handlers, which are
// named after the ones in webapp's actions/websocket_actions.
// Handlers decode only what they need, call the store reducers and do no HTTP.
var wsEventHandlers = map[model.WebsocketEventType]func(*UserEntity, *model.WebSocketEvent){
	// Posts and reactions.
	model.WebsocketEventPosted:          (*UserEntity).handleNewPostEvent,
	model.WebsocketEventPostEdited:      (*UserEntity).handlePostEditEvent,
	model.WebsocketEventPostDeleted:     (*UserEntity).handlePostDeleteEvent,
	model.WebsocketEventReactionAdded:   (*UserEntity).handleReactionAddedEvent,
	model.WebsocketEventReactionRemoved: (*UserEntity).handleReactionRemovedEvent,

	// Users.
	model.WebsocketEventStatusChange: (*UserEntity).handleStatusChangedEvent,
	model.WebsocketEventUserUpdated:  (*UserEntity).handleUserUpdatedEvent,

	// Channels.
	model.WebsocketEventChannelUpdated:              (*UserEntity).handleChannelUpdatedEvent,
	model.WebsocketEventChannelDeleted:              (*UserEntity).handleChannelDeletedEvent,
	model.WebsocketEventChannelRestored:             (*UserEntity).handleChannelRestoredEvent,
	model.WebsocketEventChannelMemberUpdated:        (*UserEntity).handleChannelMemberUpdatedEvent,
	model.WebsocketEventUserAdded:                   (*UserEntity).handleUserAddedEvent,
	model.WebsocketEventUserRemoved:                 (*UserEntity).handleUserRemovedEvent,
	model.WebsocketEventPostUnread:                  (*UserEntity).handlePostUnreadEvent,
	model.WebsocketEventMultipleChannelsViewed:      (*UserEntity).handleMultipleChannelsViewedEvent,
	model.WebsocketEventSidebarCategoryCreated:      (*UserEntity).handleSidebarCategoryCreatedEvent,
	model.WebsocketEventSidebarCategoryUpdated:      (*UserEntity).handleSidebarCategoryUpdatedEvent,
	model.WebsocketEventSidebarCategoryDeleted:      (*UserEntity).handleSidebarCategoryDeletedEvent,
	model.WebsocketEventSidebarCategoryOrderUpdated: (*UserEntity).handleSidebarCategoryOrderUpdatedEvent,
	model.WebsocketEventChannelBookmarkCreated:      (*UserEntity).handleChannelBookmarkCreatedEvent,
	model.WebsocketEventChannelBookmarkUpdated:      (*UserEntity).handleChannelBookmarkUpdatedEvent,
	model.WebsocketEventChannelBookmarkDeleted:      (*UserEntity).handleChannelBookmarkDeletedEvent,
	model.WebsocketEventChannelBookmarkSorted:       (*UserEntity).handleChannelBookmarkSortedEvent,

	// Threads.
	model.WebsocketEventThreadUpdated:       (*UserEntity).handleThreadUpdatedEvent,
	model.WebsocketEventThreadReadChanged:   (*UserEntity).handleThreadReadChangedEvent,
	model.WebsocketEventThreadFollowChanged: (*UserEntity).handleThreadFollowChangedEvent,

	// Preferences, roles, config, teams, emojis, drafts and typing.
	model.WebsocketEventPreferenceChanged:  (*UserEntity).handlePreferenceChangedEvent,
	model.WebsocketEventPreferencesChanged: (*UserEntity).handlePreferencesChangedEvent,
	model.WebsocketEventPreferencesDeleted: (*UserEntity).handlePreferencesDeletedEvent,
	model.WebsocketEventRoleUpdated:        (*UserEntity).handleRoleUpdatedEvent,
	model.WebsocketEventConfigChanged:      (*UserEntity).handleConfigChangedEvent,
	model.WebsocketEventLicenseChanged:     (*UserEntity).handleLicenseChangedEvent,
	model.WebsocketEventUpdateTeam:         (*UserEntity).handleUpdateTeamEvent,
	model.WebsocketEventDeleteTeam:         (*UserEntity).handleDeleteTeamEvent,
	model.WebsocketEventRestoreTeam:        (*UserEntity).handleRestoreTeamEvent,
	model.WebsocketEventLeaveTeam:          (*UserEntity).handleLeaveTeamEvent,
	model.WebsocketEventAddedToTeam:        (*UserEntity).handleAddedToTeamEvent,
	model.WebsocketEventEmojiAdded:         (*UserEntity).handleAddEmojiEvent,
	model.WebsocketEventDraftCreated:       (*UserEntity).handleDraftUpsertEvent,
	model.WebsocketEventDraftUpdated:       (*UserEntity).handleDraftUpsertEvent,
	model.WebsocketEventDraftDeleted:       (*UserEntity).handleDraftDeletedEvent,
	model.WebsocketScheduledPostCreated:    (*UserEntity).handleScheduledPostCreatedEvent,
	model.WebsocketScheduledPostUpdated:    (*UserEntity).handleScheduledPostUpdatedEvent,
	model.WebsocketScheduledPostDeleted:    (*UserEntity).handleScheduledPostDeletedEvent,
	model.WebsocketEventTyping:             (*UserEntity).handleTypingEvent,
}

// decodeEventString decodes the JSON string found under key in the data of the
// event.
func decodeEventString[T any](ev *model.WebSocketEvent, key string) (*T, error) {
	el, ok := ev.GetData()[key]
	if !ok {
		return nil, fmt.Errorf("%s data is missing", key)
	}
	data, ok := el.(string)
	if !ok {
		return nil, fmt.Errorf("type of the %s data should be a string, but it is %T", key, el)
	}
	var v T
	if err := json.Unmarshal([]byte(data), &v); err != nil {
		return nil, err
	}
	return &v, nil
}

// decodeEventObject decodes the JSON object found under key in the data of the
// event.
func decodeEventObject[T any](ev *model.WebSocketEvent, key string) (*T, error) {
	el, ok := ev.GetData()[key]
	if !ok {
		return nil, fmt.Errorf("%s data is missing", key)
	}
	data, err := json.Marshal(el)
	if err != nil {
		return nil, err
	}
	var v T
	if err := json.Unmarshal(data, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

// wsEventHandler handles the given WebSocket event by calling the appropriate
// store methods to make sure the internal user state is kept updated.
// Handling the event at this layer is needed to keep the user state in
// sync with the server. Any response to the event should be made by handling
// the same event at the upper layer (controller).
func (ue *UserEntity) wsEventHandler(ev *model.WebSocketEvent) error {
	if ev.EventType() == model.WebsocketEventHello {
		if connID, ok := ev.GetData()["connection_id"].(string); ok {
			// If we already have a connectionId present, and server sends a different one,
			// that means it's either a long timeout, or server restart, or sequence number is not found.
			// Then we reset sequence number to 0.
			if ue.wsConnID != "" && ue.wsConnID != connID {
				mlog.Debug("Long timeout, or server restart, or sequence number not found")
				// In future, we can add the missed event callback here.
				ue.wsServerSeq = 0
			}
			ue.wsConnID = connID
		}
	}

	// Now we check for sequence number, and if it does not match,
	// we just disconnect and reconnect.
	if ev.GetSequence() != ue.wsServerSeq {
		mlog.Warn("Missed websocket event", mlog.Int("got", ev.GetSequence()), mlog.Int("expected", ue.wsServerSeq))
		return errSeqMismatch
	}

	ue.wsServerSeq = ev.GetSequence() + 1

	if handler, ok := wsEventHandlers[ev.EventType()]; ok {
		ue.runWSHandler(handler, ev)
	}

	return nil
}

// runWSHandler calls the handler, recovering from panics (e.g. caused by a
// malformed event) so that they do not take down the whole process.
func (ue *UserEntity) runWSHandler(handler func(*UserEntity, *model.WebSocketEvent), ev *model.WebSocketEvent) {
	defer func() {
		if r := recover(); r != nil {
			mlog.Error("userentity: panic while handling websocket event",
				mlog.String("event", string(ev.EventType())), mlog.Any("panic", r))
		}
	}()
	handler(ue, ev)
}

// listen starts to listen for messages on various channels.
// It will keep reconnecting if the connection closes.
// Only on calling Disconnect explicitly, it will return.
func (ue *UserEntity) listen(errChan chan error) {
	connectionFailCount := 0
start:
	for {
		client, err := websocket.NewClient4(&websocket.ClientParams{
			WsURL:          ue.config.WebSocketURL,
			AuthToken:      ue.client.AuthToken,
			ConnID:         ue.wsConnID,
			ServerSequence: ue.wsServerSeq,
		})
		if err != nil {
			errChan <- fmt.Errorf("userentity: websocketClient creation error: %w", err)
			connectionFailCount++
			select {
			// Draining the channel to avoid blocking the sender.
			case <-ue.dataChan:
			case <-ue.wsClosing:
				// Explicit disconnect. Return.
				close(ue.wsClosed)
				return
			case <-time.After(getWaitTime(connectionFailCount)):
			}
			// Reconnect again.
			continue
		}

		ue.incWebSocketConnections()

		var chanClosed bool
		for {
			select {
			case ev, ok := <-client.EventChannel:
				if !ok {
					chanClosed = true
					break
				}
				if err := ue.wsEventHandler(ev); err != nil {
					if err == errSeqMismatch {
						// Disconnect and reconnect.
						client.Close()
						ue.decWebSocketConnections()
						continue start
					}
					errChan <- fmt.Errorf("userentity: error in wsEventHandler: %w", err)
				}
				ue.wsEventChan <- ev
			case <-ue.wsClosing:
				client.Close()
				ue.decWebSocketConnections()
				// Explicit disconnect. Return.
				close(ue.wsClosed)
				return
			case msg, ok := <-ue.dataChan:
				if !ok {
					chanClosed = true
					break
				}
				switch v := msg.(type) {
				case userTypingMsg:
					if err := client.UserTyping(v.channelId, v.parentId); err != nil {
						errChan <- fmt.Errorf("userentity: error in client.UserTyping: %w", err)
					}
				case threadPresenceMsg:
					if err := client.UpdateActiveThread(v.channelId, v.threadView); err != nil {
						errChan <- fmt.Errorf("userentity: error in client.UpdateActiveThread: %w", err)
					}
				case channelPresenceMsg:
					if err := client.UpdateActiveChannel(v.channelId); err != nil {
						errChan <- fmt.Errorf("userentity: error in client.UpdateActiveChannel: %w", err)
					}
				case teamPresenceMsg:
					if err := client.UpdateActiveTeam(v.teamId); err != nil {
						errChan <- fmt.Errorf("userentity: error in client.UpdateActiveTeam: %w", err)
					}
				case postedAckMsg:
					if err := client.PostedAck(v.postId, v.status, v.reason, v.postedData); err != nil {
						errChan <- fmt.Errorf("userentity: error in client.PostedAck: %w", err)
					}
				}

			}
			if chanClosed {
				client.Close()
				break
			}
		}

		ue.decWebSocketConnections()

		connectionFailCount++
		select {
		// Draining the channel to avoid blocking the sender.
		case <-ue.dataChan:
		case <-ue.wsClosing:
			// Explicit disconnect. Return.
			close(ue.wsClosed)
			return
		case <-time.After(getWaitTime(connectionFailCount)):
		}
		// Reconnect again.
	}
}

// getWaitTime returns the wait time to sleep for.
// This is the same as webapp reconnection logic.
func getWaitTime(failCount int) time.Duration {
	waitTime := minWebsocketReconnectDuration
	if failCount > maxWebsocketFails {
		waitTime *= time.Duration(failCount) * time.Duration(failCount)
		if waitTime > maxWebsocketReconnectDuration {
			waitTime = maxWebsocketReconnectDuration
		}
	}
	return waitTime
}

// SendTypingEvent will push a user_typing event out to all connected users
// who are in the specified channel.
func (ue *UserEntity) SendTypingEvent(channelId, parentId string) error {
	if !ue.connected {
		return errors.New("user is not connected")
	}
	ue.dataChan <- userTypingMsg{
		channelId: channelId,
		parentId:  parentId,
	}
	return nil
}

func (ue *UserEntity) UpdateActiveChannel(channelId string) error {
	if !ue.connected {
		return errors.New("user is not connected")
	}
	ue.dataChan <- channelPresenceMsg{
		channelId: channelId,
	}
	return nil
}

func (ue *UserEntity) UpdateActiveThread(channelId string) error {
	if !ue.connected {
		return errors.New("user is not connected")
	}
	// We don't really have a notion of RHS thread vs global thread in the load test.
	// We either load a channel or load a thread. For now, we just set `is_thread_view`
	// as both true and false to set the scope.
	ue.dataChan <- threadPresenceMsg{
		channelId:  channelId,
		threadView: true,
	}
	ue.dataChan <- threadPresenceMsg{
		channelId:  channelId,
		threadView: false,
	}
	return nil
}

func (ue *UserEntity) UpdateActiveTeam(teamId string) error {
	if !ue.connected {
		return errors.New("user is not connected")
	}
	ue.dataChan <- teamPresenceMsg{
		teamId: teamId,
	}
	return nil
}

func (ue *UserEntity) PostedAck(postId string, result string, reason string, postedData string) error {
	if !ue.connected {
		return errors.New("user is not connected")
	}
	select {
	case ue.dataChan <- postedAckMsg{
		postId,
		result,
		reason,
		postedData,
	}:
	default:
		return errors.New("failed to send posted ACK")
	}

	return nil
}
