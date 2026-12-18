// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package userentity

import (
	"strconv"

	"github.com/prometheus/client_golang/prometheus"
)

func (ue *UserEntity) incWebSocketConnections() {
	if ue.metrics != nil {
		ue.metrics.WebSocketConnections.Inc()
	}
}

func (ue *UserEntity) decWebSocketConnections() {
	if ue.metrics != nil {
		ue.metrics.WebSocketConnections.Dec()
	}
}

func (ue *UserEntity) incWebSocketReconnects(reason string) {
	if ue.metrics != nil {
		ue.metrics.WebSocketReconnects.With(prometheus.Labels{
			"reason": reason,
		}).Inc()
	}
}

func (ue *UserEntity) incWebSocketSeqMismatch() {
	if ue.metrics != nil {
		ue.metrics.WebSocketSeqMismatch.Inc()
	}
}

func (ue *UserEntity) incWebSocketConnIDReset() {
	if ue.metrics != nil {
		ue.metrics.WebSocketConnIDReset.Inc()
	}
}

func (ue *UserEntity) observeWebSocketReconnectDuration(elapsed float64) {
	if ue.metrics != nil {
		ue.metrics.WebSocketReconnectDuration.Observe(elapsed)
	}
}

func (ue *UserEntity) observeWebSocketPostDelivery(elapsed float64) {
	if ue.metrics != nil {
		ue.metrics.WebSocketPostDelivery.Observe(elapsed)
	}
}

func (ue *UserEntity) incWebSocketFastReconnects() {
	if ue.metrics != nil && ue.metrics.WebSocketFastReconnects != nil {
		ue.metrics.WebSocketFastReconnects.Inc()
	}
}

func (ue *UserEntity) incWebSocketReconnectResync(skipped bool) {
	if ue.metrics != nil && ue.metrics.WebSocketReconnectResync != nil {
		ue.metrics.WebSocketReconnectResync.With(prometheus.Labels{
			"skipped": strconv.FormatBool(skipped),
		}).Inc()
	}
}

func (ue *UserEntity) incHTTPErrors(path, method string, status int) {
	if ue.metrics != nil {
		ue.metrics.HTTPErrors.With(prometheus.Labels{
			"path":        path,
			"method":      method,
			"status_code": strconv.Itoa(status),
		}).Inc()
	}
}

func (ue *UserEntity) observeHTTPRequestTimes(elapsed float64) {
	if ue.metrics != nil {
		ue.metrics.HTTPRequestTimes.Observe(elapsed)
	}
}

func (ue *UserEntity) incHTTPTimeouts(path, method string) {
	if ue.metrics != nil {
		ue.metrics.HTTPTimeouts.With(prometheus.Labels{
			"path":   path,
			"method": method,
		}).Inc()
	}
}
