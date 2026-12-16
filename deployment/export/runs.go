// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package export

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/mattermost/mattermost-load-test-ng/deployment/terraform"
	"github.com/mattermost/mattermost-load-test-ng/deployment/terraform/ssh"
	"github.com/mattermost/mattermost/server/public/shared/mlog"
)

const (
	// RunsDir is the directory, next to the exports of a cluster, holding the
	// per-run Mattermost summaries.
	RunsDir = "runs"
	// RunManifestName is the manifest of a per-run summary.
	RunManifestName = "run.json"
	// runSummaryTimeout bounds a per-run summary.
	runSummaryTimeout = 30 * time.Minute
)

// RunManifest describes a per-run summary.
type RunManifest struct {
	FormatVersion int                    `json:"format_version"`
	ClusterName   string                 `json:"cluster_name"`
	Run           terraform.RunWindow    `json:"run"`
	CreatedAt     time.Time              `json:"created_at"`
	Version       string                 `json:"mattermost_version,omitempty"`
	Status        string                 `json:"status"`
	Error         string                 `json:"error,omitempty"`
	Objects       map[string]*ObjectInfo `json:"objects"`
}

// RunDirName is the directory name of a run's summary: its UTC start time and
// label, so repeated labels never collide.
func RunDirName(run terraform.RunWindow) string {
	label := "run"
	if run.Label != "" {
		label = safeName(run.Label)
	}
	return run.Start.UTC().Format("20060102T150405Z") + "-" + label
}

// RunSummary writes a Mattermost summary of the deployment's current state
// for its last recorded load-test run to
// <dest>/<cluster>/runs/<start>-<label>/. It is meant to be called right after
// a run, before the database is reset; it does not record an export.
func RunSummary(ctx context.Context, t *terraform.Terraform, opts Options) error {
	if opts.OutputDir == "" && opts.S3Bucket == "" {
		return errors.New("no export destination configured")
	}
	runs := t.GeneratedValues().LoadTestRuns
	if len(runs) == 0 {
		return errors.New("no load-test run recorded")
	}
	run := runs[len(runs)-1]

	ctx, cancel := context.WithTimeout(ctx, runSummaryTimeout)
	defer cancel()

	cfg := t.Config()
	if engine := mattermostDBEngine(cfg); engine != "postgres" {
		return fmt.Errorf("the Mattermost summary only supports PostgreSQL (engine: %s)", engine)
	}
	output, err := t.Output()
	if err != nil {
		return fmt.Errorf("failed to read the deployment's terraform output: %w", err)
	}
	if err := ValidateDestinations(cfg, output, opts.OutputDir, opts.S3Bucket); err != nil {
		return err
	}
	if os.Getenv("SSH_AUTH_SOCK") == "" {
		return errors.New("no SSH agent available (SSH_AUTH_SOCK)")
	}
	extAgent, err := ssh.NewAgent()
	if err != nil {
		return fmt.Errorf("failed to connect to the SSH agent: %w", err)
	}

	dir := RunDirName(run)
	var (
		localRoot string
		s3Root    *S3Location
		client    s3API
	)
	if opts.OutputDir != "" {
		localRoot, err = filepath.Abs(filepath.Join(opts.OutputDir, cfg.ClusterName, RunsDir, dir))
		if err != nil {
			return err
		}
		if err := os.MkdirAll(localRoot, 0o755); err != nil {
			return err
		}
	}
	if opts.S3Bucket != "" {
		awsCfg, err := newAWSConfig(t)
		if err != nil {
			return fmt.Errorf("failed to load AWS config: %w", err)
		}
		loc := S3Location{Bucket: opts.S3Bucket, Prefix: opts.S3Prefix}.Join(cfg.ClusterName, RunsDir, dir)
		s3Root = &loc
		client = s3.NewFromConfig(awsCfg)
	}
	st := newStore(localRoot, s3Root, client)

	env := &Env{
		T:            t,
		DeploymentID: opts.DeploymentID,
		Config:       cfg,
		Output:       output,
		SSHAgent:     extAgent,
		ExactCounts:  opts.ExactCounts,
	}
	version, sumErr := exportMattermostSummary(ctx, env, prefixedOutput{out: st, prefix: "mattermost"})
	failed := st.Flush(ctx)

	m := RunManifest{
		FormatVersion: ManifestFormatVersion,
		ClusterName:   cfg.ClusterName,
		Run:           run,
		CreatedAt:     time.Now().UTC(),
		Version:       version,
		Status:        StatusOK,
		Objects:       st.snapshot(),
	}
	var partial partialError
	switch {
	case sumErr == nil:
	case errors.As(sumErr, &partial):
		m.Status, m.Error = StatusPartial, sumErr.Error()
	default:
		m.Status, m.Error = StatusFailed, sumErr.Error()
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := st.writeNamed(ctx, RunManifestName, data); err != nil {
		return fmt.Errorf("failed to write the run manifest: %w", err)
	}
	for _, root := range st.roots() {
		mlog.Info("Mattermost run summary written", mlog.String("location", root), mlog.String("status", m.Status))
	}
	if sumErr != nil {
		return sumErr
	}
	if len(failed) > 0 {
		return fmt.Errorf("failed to upload %d objects to S3", len(failed))
	}
	return nil
}

// listRunSummaries returns the objects of the per-run summaries of runs found
// next to the export, named relative to the cluster directory
// (runs/<dir>/...).
func listRunSummaries(ctx context.Context, localParent string, s3Root *S3Location, client s3API, clusterName string, _ Options, runs []terraform.RunWindow) []ObjectInfo {
	var objs []ObjectInfo
	for _, run := range runs {
		dir := RunDirName(run)
		var (
			data []byte
			err  error
			dest string
		)
		if localParent != "" {
			data, err = os.ReadFile(filepath.Join(localParent, clusterName, RunsDir, dir, RunManifestName))
			dest = DestLocal
		}
		if (localParent == "" || err != nil) && s3Root != nil && client != nil {
			// <prefix>/<cluster>/<export-id> -> <prefix>/<cluster>/runs/<dir>
			loc := S3Location{Bucket: s3Root.Bucket, Prefix: path.Dir(s3Root.Prefix)}.Join(RunsDir, dir)
			data, err = readObject(ctx, client, loc.Bucket, loc.Key(RunManifestName))
			dest = DestS3
		}
		if err != nil || data == nil {
			continue
		}
		var m RunManifest
		if err := json.Unmarshal(data, &m); err != nil {
			mlog.Warn("invalid run manifest", mlog.String("run", dir), mlog.Err(err))
			continue
		}
		names := make([]string, 0, len(m.Objects))
		for name := range m.Objects {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			obj := *m.Objects[name]
			obj.Name = path.Join(RunsDir, dir, name)
			if obj.Destinations == nil {
				obj.Destinations = map[string]string{dest: StatusOK}
			}
			objs = append(objs, obj)
		}
	}
	return objs
}
