// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package export

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"time"

	"github.com/mattermost/mattermost-load-test-ng/deployment/terraform/ssh"
)

// tunnelHTTPClient returns an HTTP client whose connections are opened from
// the remote host over SSH, so that services bound to the metrics instance are
// reachable regardless of security groups or the connection type.
func tunnelHTTPClient(sshc *ssh.Client, timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext:       sshc.DialContextF(),
			DisableKeepAlives: true,
		},
	}
}

type grafanaClient struct {
	http     *http.Client
	base     string
	password string
}

func (c grafanaClient) get(ctx context.Context, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return nil, err
	}
	if c.password != "" {
		req.SetBasicAuth("admin", c.password)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: status %d: %s", path, resp.StatusCode, truncate(string(body), 300))
	}
	return body, nil
}

var safeNameRe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func safeName(s string) string {
	s = safeNameRe.ReplaceAllString(s, "_")
	if s == "" {
		return "_"
	}
	return s
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// exportGrafana exports every dashboard, the datasources and the annotations.
// It returns the Grafana version reported by /api/health.
func exportGrafana(ctx context.Context, env *Env, out Output) (string, error) {
	sshc, err := env.metricsClient()
	if err != nil {
		return "", err
	}
	defer sshc.Close()

	gc := grafanaClient{
		http:     tunnelHTTPClient(sshc, 2*time.Minute),
		base:     "http://127.0.0.1:3000",
		password: env.GenValues.GrafanaAdminPassword,
	}

	var version string
	if health, err := gc.get(ctx, "/api/health"); err == nil {
		var h struct {
			Version string `json:"version"`
		}
		if json.Unmarshal(health, &h) == nil {
			version = h.Version
		}
	}

	search, err := gc.get(ctx, "/api/search?type=dash-db&limit=5000")
	if err != nil {
		return version, fmt.Errorf("failed to list dashboards: %w", err)
	}
	var hits []struct {
		UID   string `json:"uid"`
		Title string `json:"title"`
	}
	if err := json.Unmarshal(search, &hits); err != nil {
		return version, fmt.Errorf("failed to parse dashboard list: %w", err)
	}

	var failed []string
	for _, hit := range hits {
		body, err := gc.get(ctx, "/api/dashboards/uid/"+url.PathEscape(hit.UID))
		if err != nil {
			failed = append(failed, hit.Title)
			continue
		}
		if err := putBytes(ctx, out, "grafana/dashboards/"+safeName(hit.UID)+".json", body); err != nil {
			return version, err
		}
	}

	datasources, err := gc.get(ctx, "/api/datasources")
	if err != nil {
		return version, fmt.Errorf("failed to list datasources: %w", err)
	}
	if err := putBytes(ctx, out, "grafana/datasources.json", datasources); err != nil {
		return version, err
	}

	annotations, err := gc.get(ctx, fmt.Sprintf("/api/annotations?from=%d&to=%d&limit=100000",
		env.Lifetime.Start.UnixMilli(), env.Lifetime.End.UnixMilli()))
	if err == nil {
		if err := putBytes(ctx, out, "grafana/annotations.json", annotations); err != nil {
			return version, err
		}
	} else {
		env.Warn("failed to export Grafana annotations: %s", err)
	}

	if len(failed) > 0 {
		return version, fmt.Errorf("failed to export %d dashboards: %v", len(failed), failed)
	}
	return version, nil
}
