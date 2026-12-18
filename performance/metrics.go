// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package performance

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

const (
	metricsNamespace     = "loadtest"
	metricsSubSystemHTTP = "http"
	metricsSubSystemWS   = "websocket"
)

type UserEntityMetrics struct {
	HTTPRequestTimes           prometheus.Histogram
	HTTPErrors                 *prometheus.CounterVec
	HTTPTimeouts               *prometheus.CounterVec
	WebSocketConnections       prometheus.Gauge
	WebSocketReconnects        *prometheus.CounterVec
	WebSocketSeqMismatch       prometheus.Counter
	WebSocketConnIDReset       prometheus.Counter
	WebSocketReconnectDuration prometheus.Histogram
	WebSocketPostDelivery      prometheus.Histogram
	WebSocketFastReconnects    prometheus.Counter
	WebSocketReconnectResync   *prometheus.CounterVec
}

type Metrics struct {
	registry  *prometheus.Registry
	ueMetrics UserEntityMetrics
}

func NewMetrics() *Metrics {
	var m Metrics
	m.registry = prometheus.NewRegistry()

	m.ueMetrics.HTTPRequestTimes = prometheus.NewHistogram(prometheus.HistogramOpts{
		Namespace: metricsNamespace,
		Subsystem: metricsSubSystemHTTP,
		Name:      "request_time",
		Help:      "The time taken to execute client requests.",
	})
	m.registry.MustRegister(m.ueMetrics.HTTPRequestTimes)

	m.ueMetrics.HTTPErrors = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: metricsNamespace,
		Subsystem: metricsSubSystemHTTP,
		Name:      "errors_total",
		Help:      "The total number of HTTP client errors.",
	},
		[]string{"path", "method", "status_code"})
	m.registry.MustRegister(m.ueMetrics.HTTPErrors)

	m.ueMetrics.HTTPTimeouts = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: metricsNamespace,
		Subsystem: metricsSubSystemHTTP,
		Name:      "timeouts_total",
		Help:      "The total number of HTTP client timeouts.",
	},
		[]string{"path", "method"})
	m.registry.MustRegister(m.ueMetrics.HTTPTimeouts)

	m.ueMetrics.WebSocketConnections = prometheus.NewGauge(prometheus.GaugeOpts{
		Namespace: metricsNamespace,
		Subsystem: metricsSubSystemWS,
		Name:      "connections_total",
		Help:      "The total number of active WebSocket connections.",
	})
	m.registry.MustRegister(m.ueMetrics.WebSocketConnections)

	m.ueMetrics.WebSocketReconnects = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: metricsNamespace,
		Subsystem: metricsSubSystemWS,
		Name:      "reconnects_total",
		Help:      "The total number of WebSocket reconnect attempts.",
	},
		[]string{"reason"})
	m.registry.MustRegister(m.ueMetrics.WebSocketReconnects)

	m.ueMetrics.WebSocketSeqMismatch = prometheus.NewCounter(prometheus.CounterOpts{
		Namespace: metricsNamespace,
		Subsystem: metricsSubSystemWS,
		Name:      "seq_mismatch_total",
		Help:      "The total number of WebSocket sequence number mismatches.",
	})
	m.registry.MustRegister(m.ueMetrics.WebSocketSeqMismatch)

	m.ueMetrics.WebSocketConnIDReset = prometheus.NewCounter(prometheus.CounterOpts{
		Namespace: metricsNamespace,
		Subsystem: metricsSubSystemWS,
		Name:      "conn_id_reset_total",
		Help:      "The total number of WebSocket connection_id resets.",
	})
	m.registry.MustRegister(m.ueMetrics.WebSocketConnIDReset)

	m.ueMetrics.WebSocketReconnectDuration = prometheus.NewHistogram(prometheus.HistogramOpts{
		Namespace: metricsNamespace,
		Subsystem: metricsSubSystemWS,
		Name:      "reconnect_duration_seconds",
		Help:      "The time taken from WebSocket disconnect to successful reconnection.",
		Buckets:   []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 20, 30, 60},
	})
	m.registry.MustRegister(m.ueMetrics.WebSocketReconnectDuration)

	m.ueMetrics.WebSocketPostDelivery = prometheus.NewHistogram(prometheus.HistogramOpts{
		Namespace: metricsNamespace,
		Subsystem: metricsSubSystemWS,
		Name:      "post_delivery_seconds",
		Help:      "The elapsed time from post creation to WebSocket posted event receipt.",
		Buckets:   []float64{0.005, 0.01, 0.02, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
	})
	m.registry.MustRegister(m.ueMetrics.WebSocketPostDelivery)

	m.ueMetrics.WebSocketFastReconnects = prometheus.NewCounter(prometheus.CounterOpts{
		Namespace: metricsNamespace,
		Subsystem: metricsSubSystemWS,
		Name:      "fast_reconnects_total",
		Help:      "The total number of WebSocket reconnects using the 1001 GoingAway fast-reconnect path.",
	})
	m.registry.MustRegister(m.ueMetrics.WebSocketFastReconnects)

	m.ueMetrics.WebSocketReconnectResync = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: metricsNamespace,
		Subsystem: metricsSubSystemWS,
		Name:      "reconnect_resync_total",
		Help:      "The total number of WebSocket reconnects that executed or skipped REST state resync.",
	},
		[]string{"skipped"})
	m.registry.MustRegister(m.ueMetrics.WebSocketReconnectResync)

	return &m
}

func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}

func (m *Metrics) UserEntityMetrics() *UserEntityMetrics {
	return &m.ueMetrics
}
