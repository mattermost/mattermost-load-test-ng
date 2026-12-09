// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package export

import (
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	pitypes "github.com/aws/aws-sdk-go-v2/service/pi/types"
	"github.com/stretchr/testify/require"
)

func TestMergePIMetrics(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	point := func(i int, v float64) pitypes.DataPoint {
		return pitypes.DataPoint{Timestamp: aws.Time(t0.Add(time.Duration(i) * time.Minute)), Value: aws.Float64(v)}
	}
	total := func(points ...pitypes.DataPoint) pitypes.MetricKeyDataPoints {
		return pitypes.MetricKeyDataPoints{Key: &pitypes.ResponseResourceMetricKey{Metric: aws.String("db.load.avg")}, DataPoints: points}
	}
	grouped := func(wait string, points ...pitypes.DataPoint) pitypes.MetricKeyDataPoints {
		return pitypes.MetricKeyDataPoints{Key: &pitypes.ResponseResourceMetricKey{
			Metric:     aws.String("db.load.avg"),
			Dimensions: map[string]string{"db.wait_event.name": wait},
		}, DataPoints: points}
	}

	byKey := map[string]*piSeries{}
	// Two grouped queries in one response each carry the ungrouped total.
	order := mergePIMetrics(byKey, nil, []pitypes.MetricKeyDataPoints{
		total(point(0, 1), point(1, 2)),
		grouped("CPU", point(0, 0.5)),
		total(point(0, 1), point(1, 2)),
		{Key: nil},
	}, 60)
	// The next page extends the series.
	order = mergePIMetrics(byKey, order, []pitypes.MetricKeyDataPoints{
		total(point(2, 3)),
		grouped("CPU", point(1, 0.7)),
	}, 60)

	require.Len(t, order, 2)
	tot := byKey[order[0]]
	require.Equal(t, []float64{1, 2, 3}, tot.Values)
	require.Len(t, tot.Timestamps, 3)
	require.Equal(t, []float64{0.5, 0.7}, byKey[order[1]].Values)
	require.EqualValues(t, 60, tot.Period)
}
