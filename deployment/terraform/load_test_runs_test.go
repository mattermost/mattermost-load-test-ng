// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package terraform

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRunWindows(t *testing.T) {
	cfg := setupTestDir(t)
	tf := &Terraform{id: "dp0", config: &cfg, genValues: &GeneratedValues{GrafanaAdminPassword: "secret"}}
	require.NoError(t, persistGeneratedValues(tf.id, cfg, tf.genValues))

	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	require.False(t, tf.GeneratedValues().NeedsExport())

	require.NoError(t, tf.RecordRunStart(start))
	// A stop before the start is ignored.
	require.NoError(t, tf.RecordRunStop(start.Add(-time.Minute)))
	require.NoError(t, tf.RecordRunStop(start.Add(time.Hour)))
	// A second stop does not override the first.
	require.NoError(t, tf.RecordRunStop(start.Add(2*time.Hour)))
	require.NoError(t, tf.LabelLastRun("lt0-base"))

	values, err := readGenValues(tf.id, cfg)
	require.NoError(t, err)
	require.Equal(t, "secret", values.GrafanaAdminPassword)
	require.Equal(t, []RunWindow{{Label: "lt0-base", Start: start, Stop: start.Add(time.Hour)}}, values.LoadTestRuns)
	require.True(t, values.NeedsExport())
	require.Equal(t, start, values.LastRunStart())

	require.NoError(t, tf.RecordExport(start.Add(3*time.Hour), []string{"/tmp/x"}))
	values, err = readGenValues(tf.id, cfg)
	require.NoError(t, err)
	require.False(t, values.NeedsExport())

	require.NoError(t, tf.RecordRunStart(start.Add(4*time.Hour)))
	require.True(t, tf.GeneratedValues().NeedsExport())

	// A run that never got a stop is closed when the next one starts.
	require.NoError(t, tf.RecordRunStart(start.Add(6*time.Hour)))
	values, err = readGenValues(tf.id, cfg)
	require.NoError(t, err)
	require.Len(t, values.LoadTestRuns, 3)
	require.Equal(t, RunWindow{Start: start.Add(4 * time.Hour), Stop: start.Add(6 * time.Hour)}, values.LoadTestRuns[1])
	require.True(t, values.LoadTestRuns[2].Stop.IsZero())
}

func TestPersistGeneratedValuesTruncates(t *testing.T) {
	cfg := setupTestDir(t)
	long := &GeneratedValues{GrafanaAdminPassword: "a-very-long-password-that-takes-space"}
	require.NoError(t, persistGeneratedValues("", cfg, long))
	require.NoError(t, persistGeneratedValues("", cfg, &GeneratedValues{GrafanaAdminPassword: "short"}))

	data, err := os.ReadFile(getValuesPath("", cfg))
	require.NoError(t, err)
	values, err := readGenValues("", cfg)
	require.NoError(t, err, string(data))
	require.Equal(t, "short", values.GrafanaAdminPassword)
}
