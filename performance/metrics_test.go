// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package performance

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

func TestNewMetricsExposesWebSocketMetrics(t *testing.T) {
	m := NewMetrics()
	ue := m.UserEntityMetrics()
	require.NotNil(t, ue)

	ue.WebSocketConnections.Inc()
	ue.WebSocketReconnects.With(prometheus.Labels{"reason": "disconnect"}).Inc()
	ue.WebSocketSeqMismatch.Inc()
	ue.WebSocketConnIDReset.Inc()
	ue.WebSocketReconnectDuration.Observe(0.25)
	ue.WebSocketPostDelivery.Observe(0.015)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	m.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	body := rec.Body.String()
	for _, metricName := range []string{
		"loadtest_websocket_connections_total",
		`loadtest_websocket_reconnects_total{reason="disconnect"} 1`,
		"loadtest_websocket_seq_mismatch_total 1",
		"loadtest_websocket_conn_id_reset_total 1",
		"loadtest_websocket_reconnect_duration_seconds_count 1",
		"loadtest_websocket_post_delivery_seconds_count 1",
	} {
		require.Contains(t, body, metricName)
	}
}
