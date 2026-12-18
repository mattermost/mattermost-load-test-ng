// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package userentity

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/store/memstore"
	"github.com/mattermost/mattermost-load-test-ng/performance"
	"github.com/mattermost/mattermost/server/public/model"
	"github.com/stretchr/testify/require"
)

func newTestUserEntityWithMetrics(t *testing.T, wsURL string) (*UserEntity, *performance.Metrics) {
	t.Helper()
	store, err := memstore.New(nil)
	require.NoError(t, err)
	m := performance.NewMetrics()
	ue := New(Setup{
		Store:   store,
		Metrics: m.UserEntityMetrics(),
	}, Config{
		ServerURL:    "http://localhost:8065",
		WebSocketURL: wsURL,
	})
	return ue, m
}

func scrapeMetrics(t *testing.T, m *performance.Metrics) string {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	m.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	return rec.Body.String()
}

func TestWebSocketEventMetrics(t *testing.T) {
	t.Run("conn_id reset counter", func(t *testing.T) {
		ue, m := newTestUserEntityWithMetrics(t, "ws://localhost:8065")

		// Initial hello sets connID without counting as a reset.
		ev0 := model.NewWebSocketEvent(model.WebsocketEventHello, "", "", "", nil, "")
		ev0.Add("connection_id", "conn-1")
		ev0 = ev0.SetSequence(0)
		require.NoError(t, ue.wsEventHandler(ev0))
		require.Contains(t, scrapeMetrics(t, m), "loadtest_websocket_conn_id_reset_total 0")

		// Same connID on reconnect does not increment reset counter.
		ev1 := model.NewWebSocketEvent(model.WebsocketEventHello, "", "", "", nil, "")
		ev1.Add("connection_id", "conn-1")
		ev1 = ev1.SetSequence(1)
		require.NoError(t, ue.wsEventHandler(ev1))
		require.Contains(t, scrapeMetrics(t, m), "loadtest_websocket_conn_id_reset_total 0")

		// Different connID increments reset counter and resets sequence to 0.
		ev2 := model.NewWebSocketEvent(model.WebsocketEventHello, "", "", "", nil, "")
		ev2.Add("connection_id", "conn-2")
		ev2 = ev2.SetSequence(0)
		require.NoError(t, ue.wsEventHandler(ev2))
		require.Contains(t, scrapeMetrics(t, m), "loadtest_websocket_conn_id_reset_total 1")
		require.Equal(t, int64(1), ue.wsServerSeq)
	})

	t.Run("seq mismatch counter", func(t *testing.T) {
		ue, m := newTestUserEntityWithMetrics(t, "ws://localhost:8065")

		ev := model.NewWebSocketEvent(model.WebsocketEventHello, "", "", "", nil, "")
		ev = ev.SetSequence(5)
		err := ue.wsEventHandler(ev)
		require.ErrorIs(t, err, errSeqMismatch)
		require.Contains(t, scrapeMetrics(t, m), "loadtest_websocket_seq_mismatch_total 1")
	})

	t.Run("post delivery latency histogram", func(t *testing.T) {
		ue, m := newTestUserEntityWithMetrics(t, "ws://localhost:8065")

		post := &model.Post{
			Id:        model.NewId(),
			ChannelId: model.NewId(),
			CreateAt:  time.Now().Add(-50 * time.Millisecond).UnixMilli(),
			Message:   "hello",
		}
		rawPost, err := json.Marshal(post)
		require.NoError(t, err)

		ev := model.NewWebSocketEvent(model.WebsocketEventPosted, "", post.ChannelId, "", nil, "")
		ev.Add("post", string(rawPost))
		ev = ev.SetSequence(0)
		require.NoError(t, ue.wsEventHandler(ev))
		require.Contains(t, scrapeMetrics(t, m), "loadtest_websocket_post_delivery_seconds_count 1")

		// Post edited should not record post delivery latency.
		evEdit := model.NewWebSocketEvent(model.WebsocketEventPostEdited, "", post.ChannelId, "", nil, "")
		evEdit.Add("post", string(rawPost))
		evEdit = evEdit.SetSequence(1)
		require.NoError(t, ue.wsEventHandler(evEdit))
		require.Contains(t, scrapeMetrics(t, m), "loadtest_websocket_post_delivery_seconds_count 1")
	})

	t.Run("reconnect advisory event and jitter delay", func(t *testing.T) {
		ue, _ := newTestUserEntityWithMetrics(t, "ws://localhost:8065")

		ev := model.NewWebSocketEvent(wsEventReconnectAdvisory, "", "", "", nil, "")
		ev.Add("max_delay_ms", float64(40))
		ev = ev.SetSequence(0)
		err := ue.wsEventHandler(ev)
		require.ErrorIs(t, err, errReconnectAdvisory)

		delay := reconnectAdvisoryDelay(ev)
		require.GreaterOrEqual(t, delay, time.Duration(0))
		require.Less(t, delay, 40*time.Millisecond)
	})
}

func TestWebSocketListenReconnectMetrics(t *testing.T) {
	upgrader := websocket.Upgrader{
		CheckOrigin: func(r *http.Request) bool { return true },
	}

	var connCount atomic.Int32
	reconnected := make(chan struct{}, 4)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()

		n := connCount.Add(1)
		hello := model.NewWebSocketEvent(model.WebsocketEventHello, "", "", "", nil, "")
		hello.Add("connection_id", "conn-a")

		switch n {
		case 1:
			// First connection: send hello (seq 0), then reconnect_advisory (seq 1) with short jitter.
			if raw, err := hello.SetSequence(0).ToJSON(); err == nil {
				_ = c.WriteMessage(websocket.TextMessage, raw)
			}
			adv := model.NewWebSocketEvent(wsEventReconnectAdvisory, "", "", "", nil, "")
			adv.Add("max_delay_ms", float64(25))
			if raw, err := adv.SetSequence(1).ToJSON(); err == nil {
				_ = c.WriteMessage(websocket.TextMessage, raw)
			}
			time.Sleep(200 * time.Millisecond)
		case 2:
			// Second connection: send wrong sequence number to trigger seq_mismatch reconnect.
			bad := model.NewWebSocketEvent(model.WebsocketEventTyping, "", "", "", nil, "")
			if raw, err := bad.SetSequence(99).ToJSON(); err == nil {
				_ = c.WriteMessage(websocket.TextMessage, raw)
			}
			time.Sleep(200 * time.Millisecond)
		default:
			// Third connection: stay alive until client closes.
			reconnected <- struct{}{}
			for {
				if _, _, err := c.ReadMessage(); err != nil {
					return
				}
			}
		}
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	ue, m := newTestUserEntityWithMetrics(t, wsURL)
	ue.client.AuthToken = "test-token"

	errChan, err := ue.Connect()
	require.NoError(t, err)

	// Drain event & error channels while waiting for third connection.
	doneDrain := make(chan struct{})
	go func() {
		defer close(doneDrain)
		for {
			select {
			case <-ue.wsEventChan:
			case <-errChan:
			case <-reconnected:
				return
			}
		}
	}()

	select {
	case <-doneDrain:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for websocket reconnects")
	}

	require.NoError(t, ue.Disconnect())

	scraped := scrapeMetrics(t, m)
	require.Contains(t, scraped, `loadtest_websocket_reconnects_total{reason="advisory"} 1`)
	require.Contains(t, scraped, `loadtest_websocket_reconnects_total{reason="seq_mismatch"} 1`)
	require.Contains(t, scraped, "loadtest_websocket_seq_mismatch_total 1")
	require.Contains(t, scraped, "loadtest_websocket_reconnect_duration_seconds_count 2")
}

func TestWebSocketGoingAwayFastReconnect(t *testing.T) {
	t.Run("fastReconnectDelay within 100-500ms", func(t *testing.T) {
		for range 50 {
			d := fastReconnectDelay()
			require.GreaterOrEqual(t, d, 100*time.Millisecond)
			require.LessOrEqual(t, d, 500*time.Millisecond)
		}
	})

	t.Run("one fast retry on 1001 then 3s backoff", func(t *testing.T) {
		upgrader := websocket.Upgrader{
			CheckOrigin: func(r *http.Request) bool { return true },
		}

		var connCount atomic.Int32
		connTimes := make(chan time.Time, 4)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer c.Close()

			n := connCount.Add(1)
			connTimes <- time.Now()

			switch n {
			case 1:
				// Initial connection receives hello, then closes with 1001 Going Away.
				hello := model.NewWebSocketEvent(model.WebsocketEventHello, "", "", "", nil, "")
				hello.Add("connection_id", "conn-1001")
				if raw, err := hello.SetSequence(0).ToJSON(); err == nil {
					_ = c.WriteMessage(websocket.TextMessage, raw)
				}
				time.Sleep(20 * time.Millisecond)
				_ = c.WriteControl(
					websocket.CloseMessage,
					websocket.FormatCloseMessage(websocket.CloseGoingAway, "draining"),
					time.Now().Add(time.Second),
				)
				time.Sleep(50 * time.Millisecond)
			case 2:
				// Fast retry closes immediately with 1001 before hello -> should consume episode fast retry and fall back to 3s.
				_ = c.WriteControl(
					websocket.CloseMessage,
					websocket.FormatCloseMessage(websocket.CloseGoingAway, "still draining"),
					time.Now().Add(time.Second),
				)
				time.Sleep(50 * time.Millisecond)
			default:
				hello := model.NewWebSocketEvent(model.WebsocketEventHello, "", "", "", nil, "")
				hello.Add("connection_id", "conn-1001")
				if raw, err := hello.SetSequence(1).ToJSON(); err == nil {
					_ = c.WriteMessage(websocket.TextMessage, raw)
				}
				for {
					if _, _, err := c.ReadMessage(); err != nil {
						return
					}
				}
			}
		}))
		defer srv.Close()

		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
		ue, m := newTestUserEntityWithMetrics(t, wsURL)
		ue.client.AuthToken = "test-token"

		errChan, err := ue.Connect()
		require.NoError(t, err)

		stopDrain := make(chan struct{})
		go func() {
			for {
				select {
				case <-ue.wsEventChan:
				case <-errChan:
				case <-stopDrain:
					return
				}
			}
		}()

		var t1, t2, t3 time.Time
		select {
		case t1 = <-connTimes:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for conn 1")
		}
		select {
		case t2 = <-connTimes:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for fast retry conn 2")
		}
		select {
		case t3 = <-connTimes:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for 3s backoff conn 3")
		}

		close(stopDrain)
		require.NoError(t, ue.Disconnect())

		fastElapsed := t2.Sub(t1)
		require.GreaterOrEqual(t, fastElapsed, 90*time.Millisecond)
		require.Less(t, fastElapsed, 1500*time.Millisecond, "first 1001 close should fast-reconnect")

		backoffElapsed := t3.Sub(t2)
		require.GreaterOrEqual(t, backoffElapsed, 2800*time.Millisecond, "second 1001 in same episode should use 3s backoff")

		scraped := scrapeMetrics(t, m)
		require.Contains(t, scraped, "loadtest_websocket_reconnect_duration_seconds_count 2")
		require.Contains(t, scraped, "loadtest_websocket_conn_id_reset_total 0")
	})
}

func TestWebSocketReconnectResyncGate(t *testing.T) {
	newUE := func() (*UserEntity, *atomic.Int32) {
		ue, _ := newTestUserEntityWithMetrics(t, "ws://localhost:8065")
		var resyncs atomic.Int32
		ue.wsResyncFunc = func() { resyncs.Add(1) }
		return ue, &resyncs
	}

	t.Run("no resync on initial hello or same conn_id reconnect without seq gap", func(t *testing.T) {
		ue, resyncs := newUE()

		ev0 := model.NewWebSocketEvent(model.WebsocketEventHello, "", "", "", nil, "")
		ev0.Add("connection_id", "conn-1")
		require.NoError(t, ue.wsEventHandler(ev0.SetSequence(0)))
		require.Equal(t, int32(0), resyncs.Load())

		// Reconnect with same connection_id and continuous sequence -> no resync.
		ue.wsAwaitingReconnectHello = true
		ev1 := model.NewWebSocketEvent(model.WebsocketEventHello, "", "", "", nil, "")
		ev1.Add("connection_id", "conn-1")
		require.NoError(t, ue.wsEventHandler(ev1.SetSequence(1)))
		require.Equal(t, int32(0), resyncs.Load())
	})

	t.Run("resync on connection_id change", func(t *testing.T) {
		ue, resyncs := newUE()

		ev0 := model.NewWebSocketEvent(model.WebsocketEventHello, "", "", "", nil, "")
		ev0.Add("connection_id", "conn-1")
		require.NoError(t, ue.wsEventHandler(ev0.SetSequence(0)))

		ue.wsAwaitingReconnectHello = true
		ev1 := model.NewWebSocketEvent(model.WebsocketEventHello, "", "", "", nil, "")
		ev1.Add("connection_id", "conn-2")
		require.NoError(t, ue.wsEventHandler(ev1.SetSequence(0)))
		require.Equal(t, int32(1), resyncs.Load())
	})

	t.Run("resync on sequence gap even with same conn_id", func(t *testing.T) {
		ue, resyncs := newUE()

		ev0 := model.NewWebSocketEvent(model.WebsocketEventHello, "", "", "", nil, "")
		ev0.Add("connection_id", "conn-1")
		require.NoError(t, ue.wsEventHandler(ev0.SetSequence(0)))

		ue.wsAwaitingReconnectHello = true
		ue.wsMissedMessagesOnReconnect = true
		ev1 := model.NewWebSocketEvent(model.WebsocketEventHello, "", "", "", nil, "")
		ev1.Add("connection_id", "conn-1")
		require.NoError(t, ue.wsEventHandler(ev1.SetSequence(1)))
		require.Equal(t, int32(1), resyncs.Load())
	})

	t.Run("resync on reconnect with new connection (no prior conn_id)", func(t *testing.T) {
		ue, resyncs := newUE()

		ue.wsAwaitingReconnectHello = true
		ev0 := model.NewWebSocketEvent(model.WebsocketEventHello, "", "", "", nil, "")
		ev0.Add("connection_id", "conn-new")
		require.NoError(t, ue.wsEventHandler(ev0.SetSequence(0)))
		require.Equal(t, int32(1), resyncs.Load())
	})
}
