// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package export

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/mattermost/mattermost-load-test-ng/deployment"
	"github.com/stretchr/testify/require"
)

type memOutput struct {
	mu   sync.Mutex
	objs map[string][]byte
}

func (m *memOutput) Put(_ context.Context, name string, r io.Reader) (ObjectInfo, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return ObjectInfo{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.objs == nil {
		m.objs = map[string][]byte{}
	}
	m.objs[name] = data
	return ObjectInfo{Name: name, Size: int64(len(data))}, nil
}

func (m *memOutput) names() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var names []string
	for n := range m.objs {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// fakeCWLogs serves DescribeLogStreams and FilterLogEvents for the
// RDSOSMetrics log group. A nil streams map means the group does not exist.
func fakeCWLogs(t *testing.T, streams map[string][]string) aws.Config {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			LogStreamNamePrefix string
			LogStreamNames      []string
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&in))
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		if streams == nil {
			w.Header().Set("X-Amzn-ErrorType", "ResourceNotFoundException")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"__type":"ResourceNotFoundException","message":"The specified log group does not exist."}`))
			return
		}
		target := r.Header.Get("X-Amz-Target")
		var resp any
		switch {
		case strings.HasSuffix(target, ".DescribeLogStreams"):
			var found []map[string]string
			for name := range streams {
				if strings.HasPrefix(name, in.LogStreamNamePrefix) {
					found = append(found, map[string]string{"logStreamName": name})
				}
			}
			resp = map[string]any{"logStreams": found}
		case strings.HasSuffix(target, ".FilterLogEvents"):
			var events []map[string]any
			for _, name := range in.LogStreamNames {
				for _, msg := range streams[name] {
					events = append(events, map[string]any{"logStreamName": name, "message": msg, "timestamp": 1})
				}
			}
			resp = map[string]any{"events": events}
		default:
			t.Errorf("unexpected call %s", target)
		}
		require.NoError(t, json.NewEncoder(w).Encode(resp))
	}))
	t.Cleanup(srv.Close)
	return aws.Config{
		Region:           "us-east-1",
		Credentials:      aws.AnonymousCredentials{},
		BaseEndpoint:     aws.String(srv.URL),
		RetryMaxAttempts: 1,
	}
}

func TestExportEnhancedMonitoring(t *testing.T) {
	interval := func(v int32) *int32 { return &v }
	sample := `{"timestamp":"2026-12-01T10:00:00Z","cpuUtilization":{"total":12.5}}`
	window := Window{Start: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), End: time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)}
	newEnv := func(cfg aws.Config, dbCfg deployment.TerraformDBSettings, instances ...DBInstance) *Env {
		return &Env{AWS: cfg, Config: &deployment.Config{TerraformDBSettings: dbCfg}, Lifetime: window, Resources: Resources{DBInstances: instances}}
	}
	ctx := context.Background()

	t.Run("disabled everywhere is skipped", func(t *testing.T) {
		out := &memOutput{}
		env := newEnv(fakeCWLogs(t, nil), deployment.TerraformDBSettings{},
			DBInstance{Identifier: "db-0", DBIResourceID: "db-A", MonitoringInterval: interval(0)},
			DBInstance{Identifier: "db-1", DBIResourceID: "db-B", MonitoringInterval: interval(0)})
		err := exportEnhancedMonitoring(ctx, env, out)
		var skipped skippedError
		require.True(t, errors.As(err, &skipped), "got %v", err)
		require.Contains(t, skipped.reason, "db-0, db-1")
		require.Empty(t, out.names())
	})

	t.Run("unknown state without data is skipped, whatever the config", func(t *testing.T) {
		env := newEnv(fakeCWLogs(t, map[string][]string{}), deployment.TerraformDBSettings{EnhancedMonitoringInterval: 5, ClusterIdentifier: "existing"},
			DBInstance{Identifier: "db-0", DBIResourceID: "db-A"})
		var skipped skippedError
		require.ErrorAs(t, exportEnhancedMonitoring(ctx, env, &memOutput{}), &skipped)
	})

	t.Run("unknown state with data is exported", func(t *testing.T) {
		out := &memOutput{}
		env := newEnv(fakeCWLogs(t, map[string][]string{"db-A": {sample}}), deployment.TerraformDBSettings{},
			DBInstance{Identifier: "db-0", DBIResourceID: "db-A"})
		require.NoError(t, exportEnhancedMonitoring(ctx, env, out))
		require.Contains(t, out.names(), "aws/enhanced-monitoring/db-A.jsonl.zst")
	})

	t.Run("unknown resource IDs fail rather than pass empty", func(t *testing.T) {
		env := newEnv(fakeCWLogs(t, map[string][]string{}), deployment.TerraformDBSettings{},
			DBInstance{Identifier: "db-0"},
			DBInstance{Identifier: "db-1", DBIResourceID: "db-B", MonitoringInterval: interval(0)})
		err := exportEnhancedMonitoring(ctx, env, &memOutput{})
		require.ErrorContains(t, err, "db-0: unknown DbiResourceId")
		var skipped skippedError
		require.False(t, errors.As(err, &skipped))
		var partial partialError
		require.False(t, errors.As(err, &partial))

		env = newEnv(fakeCWLogs(t, map[string][]string{"db-B": {sample}}), deployment.TerraformDBSettings{},
			DBInstance{Identifier: "db-0"},
			DBInstance{Identifier: "db-1", DBIResourceID: "db-B", MonitoringInterval: interval(5)})
		require.ErrorAs(t, exportEnhancedMonitoring(ctx, env, &memOutput{}), &partial)
	})

	t.Run("disabled instances are skipped, enabled ones exported", func(t *testing.T) {
		out := &memOutput{}
		env := newEnv(fakeCWLogs(t, map[string][]string{"db-B": {sample}}), deployment.TerraformDBSettings{},
			DBInstance{Identifier: "db-0", DBIResourceID: "db-A", MonitoringInterval: interval(0)},
			DBInstance{Identifier: "db-1", DBIResourceID: "db-B", MonitoringInterval: interval(5)})
		require.NoError(t, exportEnhancedMonitoring(ctx, env, out))
		require.Equal(t, []string{"aws/enhanced-monitoring/db-B.jsonl.zst", "aws/openmetrics/aws-enhanced-monitoring.txt.zst"}, out.names())
	})

	t.Run("data from before it was disabled is kept", func(t *testing.T) {
		out := &memOutput{}
		env := newEnv(fakeCWLogs(t, map[string][]string{"db-A": {sample}}), deployment.TerraformDBSettings{},
			DBInstance{Identifier: "db-0", DBIResourceID: "db-A", MonitoringInterval: interval(0)})
		require.NoError(t, exportEnhancedMonitoring(ctx, env, out))
		require.Contains(t, out.names(), "aws/enhanced-monitoring/db-A.jsonl.zst")
	})

	t.Run("enabled without data still fails", func(t *testing.T) {
		env := newEnv(fakeCWLogs(t, nil), deployment.TerraformDBSettings{EnhancedMonitoringInterval: 5},
			DBInstance{Identifier: "db-0", DBIResourceID: "db-A", MonitoringInterval: interval(5)})
		err := exportEnhancedMonitoring(ctx, env, &memOutput{})
		require.Error(t, err)
		var skipped skippedError
		require.False(t, errors.As(err, &skipped))
	})
}

func TestAWSDashboardEnhancedMonitoringRow(t *testing.T) {
	from := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	hasRow := func(status string) bool {
		m := &Manifest{Components: map[string]*ComponentResult{CompAWSEnhancedMonitor: {Status: status}}}
		data, err := json.Marshal(awsDashboard("P1", m, from, from.Add(time.Hour)))
		require.NoError(t, err)
		return strings.Contains(string(data), "RDS Enhanced Monitoring (OS)")
	}
	require.True(t, hasRow(StatusOK))
	require.True(t, hasRow(StatusPartial))
	require.False(t, hasRow(StatusSkipped))
}
