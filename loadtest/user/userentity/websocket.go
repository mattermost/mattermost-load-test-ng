// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package userentity

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"time"

	"github.com/mattermost/mattermost-load-test-ng/loadtest/store/memstore"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/user/websocket"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/shared/mlog"
)

const (
	// Same as the webapp settings.
	minWebsocketReconnectDuration = 3 * time.Second
	maxWebsocketReconnectDuration = 5 * time.Minute
	maxWebsocketFails             = 7

	fastReconnectMinDelay = 100 * time.Millisecond
	fastReconnectMaxDelay = 500 * time.Millisecond

	wsReconnectReasonDisconnect  = "disconnect"
	wsReconnectReasonSeqMismatch = "seq_mismatch"
	wsReconnectReasonDialError   = "dial_error"
	wsReconnectReasonAdvisory    = "advisory"

	wsEventReconnectAdvisory = "reconnect_advisory"
)

func envBoolDefault(key string, def bool) bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv(key)))
	if v == "" {
		return def
	}
	return v != "false" && v != "0" && v != "no"
}

func wsFastReconnect1001Enabled() bool {
	return envBoolDefault("WS_FAST_RECONNECT_1001", true)
}

func wsSkipLosslessResyncEnabled() bool {
	return envBoolDefault("WS_SKIP_LOSSLESS_RESYNC", true)
}

var (
	errSeqMismatch       = errors.New("mismatch in server sequence number")
	errReconnectAdvisory = errors.New("server requested reconnect advisory")
)

func (ue *UserEntity) handleReactionEvent(ev *model.WebSocketEvent) error {
	var data string
	if el, ok := ev.GetData()["reaction"]; !ok {
		return errors.New("reaction data is missing")
	} else if data, ok = el.(string); !ok {
		return fmt.Errorf("type of the reaction data should be a string, but it is %T", el)
	}

	var reaction *model.Reaction
	if err := json.Unmarshal([]byte(data), &reaction); err != nil {
		return err
	}

	currentChannel, err := ue.store.CurrentChannel()
	if err != nil && !errors.Is(err, memstore.ErrChannelNotFound) {
		return fmt.Errorf("failed to get current channel from store: %w", err)
	} else if currentChannel == nil {
		return nil
	}

	post, err := ue.store.Post(reaction.PostId)
	if errors.Is(err, memstore.ErrPostNotFound) || post.ChannelId != currentChannel.Id {
		return nil
	}
	if err != nil {
		return fmt.Errorf("failed to get post from store: %w", err)
	}

	switch ev.EventType() {
	case model.WebsocketEventReactionAdded:
		return ue.store.SetReaction(reaction)
	case model.WebsocketEventReactionRemoved:
		if ok, err := ue.store.DeleteReaction(reaction); err != nil {
			return err
		} else if !ok {
			return errors.New("could not find reaction in the store")
		}
	}

	return nil
}

func (ue *UserEntity) handlePostEvent(ev *model.WebSocketEvent) error {
	var data string
	if el, ok := ev.GetData()["post"]; !ok {
		return errors.New("post data is missing")
	} else if data, ok = el.(string); !ok {
		return fmt.Errorf("type of the post data should be a string, but it is %T", el)
	}

	var post *model.Post
	if err := json.Unmarshal([]byte(data), &post); err != nil {
		return err
	}

	if ev.EventType() == model.WebsocketEventPosted && post != nil && post.CreateAt > 0 {
		if lag := time.Since(time.UnixMilli(post.CreateAt)).Seconds(); lag >= 0 {
			ue.observeWebSocketPostDelivery(lag)
		}
	}

	switch ev.EventType() {
	case model.WebsocketEventPosted, model.WebsocketEventPostEdited:
		currentChannel, err := ue.store.CurrentChannel()
		if err == nil && currentChannel.Id == post.ChannelId {
			return ue.store.SetPost(post)
		} else if err != nil && !errors.Is(err, memstore.ErrChannelNotFound) {
			return fmt.Errorf("failed to get current channel from store: %w", err)
		}
	case model.WebsocketEventPostDeleted:
		return ue.store.DeletePost(post.Id)
	}

	return nil
}

// wsEventHandler handles the given WebSocket event by calling the appropriate
// store methods to make sure the internal user state is kept updated.
// Handling the event at this layer is needed to keep the user state in
// sync with the server. Any response to the event should be made by handling
// the same event at the upper layer (controller).
func (ue *UserEntity) wsEventHandler(ev *model.WebSocketEvent) error {
	if ev.EventType() == model.WebsocketEventHello {
		connID, hasConnID := ev.GetData()["connection_id"].(string)
		prevConnID := ue.wsConnID
		isNewConn := prevConnID == ""
		connIDChanged := hasConnID && prevConnID != "" && prevConnID != connID

		if hasConnID {
			if connIDChanged {
				mlog.Debug("Long timeout, or server restart, or sequence number not found")
				ue.incWebSocketConnIDReset()
				ue.wsServerSeq = 0
			}
			ue.wsConnID = connID
		}

		if ue.wsAwaitingReconnectHello {
			shouldResync := !wsSkipLosslessResyncEnabled() || isNewConn || connIDChanged || ue.wsMissedMessagesOnReconnect
			ue.wsAwaitingReconnectHello = false
			ue.wsMissedMessagesOnReconnect = false
			if shouldResync {
				ue.incWebSocketReconnectResync(false)
				ue.triggerResync()
			} else {
				ue.incWebSocketReconnectResync(true)
			}
		}
	} else if ue.wsAwaitingReconnectHello {
		// On Mattermost server, lossless resume (sequence > 0 & preserved connection_id)
		// delivers subsequent events without re-sending hello.
		ue.wsAwaitingReconnectHello = false
		if ue.wsMissedMessagesOnReconnect || !wsSkipLosslessResyncEnabled() {
			ue.wsMissedMessagesOnReconnect = false
			ue.incWebSocketReconnectResync(false)
			ue.triggerResync()
		} else {
			ue.incWebSocketReconnectResync(true)
		}
	}

	// Now we check for sequence number, and if it does not match,
	// we just disconnect and reconnect.
	if ev.GetSequence() != ue.wsServerSeq {
		mlog.Warn("Missed websocket event", mlog.Int("got", ev.GetSequence()), mlog.Int("expected", ue.wsServerSeq))
		ue.incWebSocketSeqMismatch()
		return errSeqMismatch
	}

	ue.wsServerSeq = ev.GetSequence() + 1

	switch ev.EventType() {
	case wsEventReconnectAdvisory:
		return errReconnectAdvisory
	case model.WebsocketEventReactionAdded, model.WebsocketEventReactionRemoved:
		return ue.handleReactionEvent(ev)
	case model.WebsocketEventPosted, model.WebsocketEventPostEdited, model.WebsocketEventPostDeleted:
		return ue.handlePostEvent(ev)
	}

	return nil
}

func reconnectAdvisoryDelay(ev *model.WebSocketEvent) time.Duration {
	maxDelay := minWebsocketReconnectDuration
	if ev != nil {
		data := ev.GetData()
		for _, key := range []string{"max_delay_ms", "jitter_ms"} {
			if raw, ok := data[key]; ok {
				switch v := raw.(type) {
				case float64:
					if v > 0 {
						maxDelay = time.Duration(v) * time.Millisecond
					}
				case int:
					if v > 0 {
						maxDelay = time.Duration(v) * time.Millisecond
					}
				case int64:
					if v > 0 {
						maxDelay = time.Duration(v) * time.Millisecond
					}
				}
				break
			}
		}
	}
	if maxDelay <= 0 {
		return 0
	}
	return time.Duration(rand.Int64N(int64(maxDelay)))
}

func fastReconnectDelay() time.Duration {
	spread := fastReconnectMaxDelay - fastReconnectMinDelay
	if spread <= 0 {
		return fastReconnectMinDelay
	}
	return fastReconnectMinDelay + time.Duration(rand.Int64N(int64(spread)+1))
}

func (ue *UserEntity) triggerResync() {
	if ue.wsResyncFunc != nil {
		ue.wsResyncFunc()
		return
	}
	go ue.resyncState()
}

func (ue *UserEntity) resyncState() {
	if ue.client == nil || ue.client.AuthToken == "" || ue.store == nil {
		return
	}
	if ch, err := ue.store.CurrentChannel(); err == nil && ch != nil && ch.Id != "" {
		_ = ue.GetPostsForChannel(ch.Id, 0, 60, false)
	}
	if team, err := ue.store.CurrentTeam(); err == nil && team != nil && team.Id != "" {
		if userID := ue.store.Id(); userID != "" {
			_, _ = ue.GetChannelsForTeamForUser(team.Id, userID, false)
		}
	}
}

// listen starts to listen for messages on various channels.
// It will keep reconnecting if the connection closes.
// Only on calling Disconnect explicitly, it will return.
func (ue *UserEntity) listen(errChan chan error) {
	connectionFailCount := 0
	fastRetryUsed := false
	var disconnectedAt time.Time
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
			if !disconnectedAt.IsZero() {
				ue.incWebSocketReconnects(wsReconnectReasonDialError)
			}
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

		if !disconnectedAt.IsZero() {
			ue.observeWebSocketReconnectDuration(time.Since(disconnectedAt).Seconds())
			disconnectedAt = time.Time{}
			if !wsSkipLosslessResyncEnabled() && ue.wsAwaitingReconnectHello {
				ue.wsAwaitingReconnectHello = false
				ue.wsMissedMessagesOnReconnect = false
				ue.incWebSocketReconnectResync(false)
				ue.triggerResync()
			}
		}
		connectionFailCount = 0

		ue.incWebSocketConnections()

		var chanClosed bool
		for {
			select {
			case ev, ok := <-client.EventChannel:
				if !ok {
					chanClosed = true
					break
				}
				// Any received event (hello on new/reset conn, or regular event on lossless resume)
				// confirms the connection is healthy and re-arms the single 1001 fast retry.
				fastRetryUsed = false
				if err := ue.wsEventHandler(ev); err != nil {
					if errors.Is(err, errSeqMismatch) {
						ue.incWebSocketReconnects(wsReconnectReasonSeqMismatch)
						ue.wsAwaitingReconnectHello = true
						ue.wsMissedMessagesOnReconnect = true
						disconnectedAt = time.Now()
						client.Close()
						ue.decWebSocketConnections()
						continue start
					}
					if errors.Is(err, errReconnectAdvisory) {
						ue.incWebSocketReconnects(wsReconnectReasonAdvisory)
						ue.wsAwaitingReconnectHello = true
						disconnectedAt = time.Now()
						client.Close()
						ue.decWebSocketConnections()
						delay := reconnectAdvisoryDelay(ev)
						select {
						case <-ue.wsClosing:
							close(ue.wsClosed)
							return
						case <-time.After(delay):
						}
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
		ue.incWebSocketReconnects(wsReconnectReasonDisconnect)
		ue.wsAwaitingReconnectHello = true
		disconnectedAt = time.Now()

		var waitTime time.Duration
		if wsFastReconnect1001Enabled() && client.CloseCode() == websocket.CloseGoingAway && !fastRetryUsed {
			fastRetryUsed = true
			ue.incWebSocketFastReconnects()
			waitTime = fastReconnectDelay()
		} else {
			connectionFailCount++
			waitTime = getWaitTime(connectionFailCount)
		}

		select {
		// Draining the channel to avoid blocking the sender.
		case <-ue.dataChan:
		case <-ue.wsClosing:
			// Explicit disconnect. Return.
			close(ue.wsClosed)
			return
		case <-time.After(waitTime):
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
