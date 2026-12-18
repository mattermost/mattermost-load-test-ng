// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package export

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/mattermost/mattermost-load-test-ng/deployment"
	"github.com/mattermost/mattermost-load-test-ng/deployment/terraform"
	"github.com/mattermost/mattermost-load-test-ng/deployment/terraform/ssh"
	"github.com/mattermost/mattermost-load-test-ng/version"
	"github.com/mattermost/mattermost/server/public/shared/mlog"
)

// Options configures an export.
type Options struct {
	// DeploymentID is the terraform deployment id ("" for the default deployment).
	DeploymentID string
	Config       deployment.Config
	// OutputDir and S3Bucket are the destinations; at least one is required.
	OutputDir string
	S3Bucket  string
	S3Prefix  string
	// Skip lists components (or groups: metrics-node, aws) not to export.
	Skip        []string
	ExactCounts bool
	// Resume is the root (local directory or s3:// URL) of a previous export to
	// complete instead of starting a new one.
	Resume string
}

// Result is the outcome of an export.
type Result struct {
	Manifest *Manifest
	Roots    map[string]string
	// Failed lists failed (or partial) components.
	Failed []string
	// CriticalFailed lists failed critical components.
	CriticalFailed []string
	// UploadFailed lists objects that could not be uploaded to S3.
	UploadFailed []string
	// Skipped maps the components that were not exported to the reason.
	Skipped map[string]string
}

// OK reports whether every component succeeded and every object was stored.
func (r *Result) OK() bool {
	return len(r.Failed) == 0 && len(r.UploadFailed) == 0
}

// componentFunc exports one component into out.
type componentFunc func(ctx context.Context, env *Env, out Output) error

// partialError marks a component as partially exported.
type partialError struct{ err error }

func (p partialError) Error() string { return p.err.Error() }
func (p partialError) Unwrap() error { return p.err }

// skippedError is returned by a component with nothing to export because the
// feature it reads was disabled: it is recorded as skipped, not failed.
type skippedError struct{ reason string }

func (s skippedError) Error() string { return s.reason }

// expandComponents resolves component names and groups.
func expandComponents(names []string) ([]string, error) {
	var out []string
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		if group, ok := componentGroups[n]; ok {
			out = append(out, group...)
			continue
		}
		if !slices.Contains(AllComponents, n) {
			return nil, fmt.Errorf("unknown component %q (valid: %s, metrics-node, aws)", n, strings.Join(AllComponents, ", "))
		}
		out = append(out, n)
	}
	return out, nil
}

// ExportID returns a sortable export id for t.
func ExportID(t time.Time) string {
	return t.UTC().Format("20060102T150405Z")
}

// ValidateDestinations checks the configured destinations against the deployment.
func ValidateDestinations(cfg *deployment.Config, out *terraform.Output, outputDir, s3Bucket string) error {
	if outputDir == "" && s3Bucket == "" {
		return errors.New("no export destination: set --output-dir and/or --s3-bucket (or ExportSettings in the deployer config)")
	}
	if s3Bucket != "" {
		if out != nil && out.S3Bucket.Id != "" && out.S3Bucket.Id == s3Bucket {
			return fmt.Errorf("the export bucket %q is the deployment's own bucket, which is emptied on destroy; use a different bucket", s3Bucket)
		}
		if cfg.ExternalBucketSettings.AmazonS3Bucket == s3Bucket {
			return fmt.Errorf("the export bucket %q is the Mattermost file store bucket; use a dedicated bucket", s3Bucket)
		}
	}
	return nil
}

const (
	skippedByUser    = "skipped by the user"
	noSSHAgentReason = "no SSH agent available (SSH_AUTH_SOCK)"
)

// skippedUnavailable reports whether a component was skipped by the user or
// for lack of an SSH agent: the export is then not a complete copy of the
// deployment's data.
func (r *Result) skippedUnavailable() bool {
	for _, reason := range r.Skipped {
		if reason == skippedByUser || reason == noSSHAgentReason {
			return true
		}
	}
	return false
}

// exportParentPrefix returns the S3 prefix an export was written under: the
// export's own prefix is <prefix>/<cluster>/<export id>.
func exportParentPrefix(exportPrefix, cluster, exportID string) string {
	parts := strings.Split(strings.Trim(exportPrefix, "/"), "/")
	for _, last := range []string{exportID, cluster} {
		if n := len(parts); n > 0 && parts[n-1] == last {
			parts = parts[:n-1]
		}
	}
	return strings.Join(parts, "/")
}

// Run exports the data of a deployment.
func Run(ctx context.Context, opts Options) (*Result, error) {
	t, err := terraform.New(opts.DeploymentID, opts.Config)
	if err != nil {
		return nil, fmt.Errorf("failed to create terraform engine: %w", err)
	}
	return RunWithTerraform(ctx, t, opts)
}

// RunWithTerraform is Run with an existing terraform engine.
func RunWithTerraform(ctx context.Context, t *terraform.Terraform, opts Options) (*Result, error) {
	cfg := t.Config()
	output, err := t.Output()
	if err != nil {
		return nil, fmt.Errorf("failed to read the deployment's terraform output: %w", err)
	}

	awsCfg, err := newAWSConfig(t)
	if err != nil {
		return nil, fmt.Errorf("failed to load AWS config: %w", err)
	}

	// Resume: reuse the previous export's id and destinations.
	var prev *Manifest
	if opts.Resume != "" {
		prev, err = loadManifest(ctx, awsCfg, opts.Resume)
		if err != nil {
			return nil, fmt.Errorf("failed to load the manifest to resume from %q: %w", opts.Resume, err)
		}
		if root, ok := prev.Roots[DestLocal]; ok && opts.OutputDir == "" {
			opts.OutputDir = filepath.Dir(filepath.Dir(root))
		}
		if root, ok := prev.Roots[DestS3]; ok && opts.S3Bucket == "" {
			loc, err := ParseS3URL(root)
			if err != nil {
				return nil, err
			}
			opts.S3Bucket = loc.Bucket
			opts.S3Prefix = exportParentPrefix(loc.Prefix, prev.ClusterName, prev.ExportID)
		}
	}

	if err := ValidateDestinations(cfg, output, opts.OutputDir, opts.S3Bucket); err != nil {
		return nil, err
	}

	exportID := ExportID(time.Now())
	if prev != nil {
		exportID = prev.ExportID
	}

	var (
		localRoot string
		s3Root    *S3Location
		s3Client  s3API
	)
	if opts.OutputDir != "" {
		localRoot, err = filepath.Abs(filepath.Join(opts.OutputDir, cfg.ClusterName, exportID))
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(localRoot, 0o755); err != nil {
			return nil, fmt.Errorf("failed to create %q: %w", localRoot, err)
		}
	}
	if opts.S3Bucket != "" {
		client := s3.NewFromConfig(awsCfg)
		if _, err := client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(opts.S3Bucket)}); err != nil {
			return nil, fmt.Errorf("cannot access S3 bucket %q: %w", opts.S3Bucket, err)
		}
		loc := S3Location{Bucket: opts.S3Bucket, Prefix: opts.S3Prefix}.Join(cfg.ClusterName, exportID)
		s3Root = &loc
		s3Client = client
	}
	st := newStore(localRoot, s3Root, s3Client)

	skip, err := expandComponents(opts.Skip)
	if err != nil {
		return nil, err
	}

	var extAgent *ssh.ExtAgent
	if os.Getenv("SSH_AUTH_SOCK") != "" {
		if extAgent, err = ssh.NewAgent(); err != nil {
			mlog.Warn("failed to connect to the SSH agent; components that need SSH will fail", mlog.Err(err))
		}
	}

	env := &Env{
		T:            t,
		DeploymentID: opts.DeploymentID,
		Config:       cfg,
		Output:       output,
		GenValues:    *t.GeneratedValues(),
		AWS:          awsCfg,
		SSHAgent:     extAgent,
		Runs:         t.GeneratedValues().LoadTestRuns,
		ExactCounts:  opts.ExactCounts,
	}
	env.Resources = collectResources(cfg, output, t.DBClusterIdentifier())
	env.Lifetime, err = enrichResources(ctx, awsCfg, cfg.ClusterName, &env.Resources, env.Runs)
	if err != nil {
		env.Warn("failed to look up the deployment's AWS resources: %s", err)
		env.Lifetime = fallbackLifetime(env.Runs)
	}

	results := map[string]*ComponentResult{}
	var resMut sync.Mutex

	if prev != nil {
		st.adopt(prev.Objects)
		for name, res := range prev.Components {
			// Components skipped because of the environment (e.g. no SSH
			// agent) are evaluated again; only the user's choice is kept.
			if res.Status == StatusOK || (res.Status == StatusSkipped && res.Error == skippedByUser) {
				results[name] = res
			}
		}
	}

	done := func(name string) bool {
		resMut.Lock()
		defer resMut.Unlock()
		_, ok := results[name]
		return ok
	}

	want := map[string]bool{}
	for _, comp := range AllComponents {
		if slices.Contains(skip, comp) || done(comp) {
			continue
		}
		if reason := unavailableReason(env, comp); reason != "" {
			mlog.Info("skipping component", mlog.String("component", comp), mlog.String("reason", reason))
			results[comp] = &ComponentResult{Status: StatusSkipped, Error: reason, Finished: time.Now().UTC()}
			continue
		}
		want[comp] = true
	}
	for _, comp := range skip {
		if !done(comp) {
			results[comp] = &ComponentResult{Status: StatusSkipped, Error: skippedByUser, Finished: time.Now().UTC()}
		}
	}

	versions := map[string]string{}
	var versMut sync.Mutex
	setVersion := func(k, v string) {
		if v == "" {
			return
		}
		versMut.Lock()
		versions[k] = v
		versMut.Unlock()
	}

	runComp := func(name string, critical bool, fn componentFunc) {
		if !want[name] {
			return
		}
		start := time.Now()
		rec := &recordingOutput{out: st}
		mlog.Info("exporting component", mlog.String("component", name))
		err := fn(ctx, env, rec)
		res := &ComponentResult{
			Critical: critical,
			Objects:  rec.objects(),
			Duration: time.Since(start).Round(time.Second).String(),
			Finished: time.Now().UTC(),
		}
		var partial partialError
		var skipped skippedError
		switch {
		case err == nil:
			res.Status = StatusOK
		case errors.As(err, &skipped):
			res.Status = StatusSkipped
			res.Error = skipped.reason
		case errors.As(err, &partial):
			res.Status = StatusPartial
			res.Error = err.Error()
		default:
			res.Status = StatusFailed
			res.Error = err.Error()
		}
		switch {
		case res.Status == StatusSkipped:
			mlog.Info("component skipped", mlog.String("component", name), mlog.String("reason", res.Error))
		case err != nil:
			mlog.Error("component export failed", mlog.String("component", name), mlog.String("status", res.Status), mlog.Err(err))
		default:
			mlog.Info("component exported", mlog.String("component", name), mlog.String("duration", res.Duration))
		}
		resMut.Lock()
		results[name] = res
		resMut.Unlock()
	}

	var nodeInfo metricsNodeInfo
	var wg sync.WaitGroup
	launch := func(fn func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fn()
		}()
	}

	launch(func() { runComp(CompAWSCloudWatch, false, exportCloudWatch) })
	launch(func() { runComp(CompAWSPI, true, exportPerformanceInsights) })
	launch(func() { runComp(CompAWSEnhancedMonitor, false, exportEnhancedMonitoring) })
	launch(func() {
		runComp(CompAWSRDSLogs, !cfg.TerraformDBSettings.PostgresLogsExportEnabled(), exportRDSLogs)
	})
	launch(func() { runComp(CompAWSMetadata, false, exportAWSMetadata) })
	launch(func() {
		runComp(CompMattermost, true, func(ctx context.Context, env *Env, out Output) error {
			v, err := exportMattermostSummary(ctx, env, prefixedOutput{out: out, prefix: "mattermost"})
			setVersion("mattermost", v)
			return err
		})
	})
	launch(func() { runComp(CompCollect, false, exportCollect) })
	launch(func() {
		// Grafana first: the metrics services are stopped while archiving.
		runComp(CompGrafana, false, func(ctx context.Context, env *Env, out Output) error {
			v, err := exportGrafana(ctx, env, out)
			setVersion("grafana", v)
			return err
		})
		if want[CompPrometheus] || want[CompLoki] || want[CompPyroscope] {
			info, err := exportMetricsNode(ctx, env, exportID, st, want, results, &resMut)
			if err != nil {
				for _, comp := range []string{CompPrometheus, CompLoki, CompPyroscope} {
					if want[comp] {
						resMut.Lock()
						results[comp] = &ComponentResult{Status: StatusFailed, Error: err.Error(), Critical: true, Finished: time.Now().UTC()}
						resMut.Unlock()
					}
				}
			}
			nodeInfo = info
		}
	})
	wg.Wait()

	for k, v := range nodeInfo.versions {
		if k == "grafana" && versions["grafana"] != "" {
			continue
		}
		setVersion(k, v)
	}
	if prev != nil {
		for k, v := range prev.Versions {
			if _, ok := versions[k]; !ok {
				versions[k] = v
			}
		}
	}
	tool := version.GetInfo()
	setVersion("loadtest", tool.Commit)

	// Upload local files to S3 now that the metrics services are back up.
	uploadFailed := st.Flush(ctx)

	manifest := &Manifest{
		FormatVersion:  ManifestFormatVersion,
		ExportID:       exportID,
		CreatedAt:      time.Now().UTC(),
		Tool:           tool,
		ClusterName:    cfg.ClusterName,
		DeploymentID:   opts.DeploymentID,
		Region:         cfg.AWSRegion,
		Roots:          st.roots(),
		Runs:           env.Runs,
		Lifetime:       env.Lifetime,
		DeployerConfig: sanitizedConfigJSON(cfg),
		Versions:       versions,
		Resources:      env.Resources,
		DataDirs:       nodeInfo.dataDirs,
		Components:     results,
		Objects:        st.snapshot(),
		Warnings:       env.getWarnings(),
	}
	if prev != nil && len(manifest.DataDirs) == 0 {
		manifest.DataDirs = prev.DataDirs
	}
	manifest.RunSummaries = listRunSummaries(ctx, localRootParent(localRoot), s3Root, s3Client, cfg.ClusterName, opts, env.Runs)

	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := st.writeManifest(ctx, data); err != nil {
		return nil, fmt.Errorf("failed to write the manifest: %w", err)
	}

	result := &Result{Manifest: manifest, Roots: st.roots(), UploadFailed: uploadFailed}
	names := make([]string, 0, len(results))
	for name := range results {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		res := results[name]
		if res.Status == StatusSkipped {
			if result.Skipped == nil {
				result.Skipped = map[string]string{}
			}
			result.Skipped[name] = res.Error
		}
		if res.Status == StatusFailed || res.Status == StatusPartial {
			result.Failed = append(result.Failed, name)
			if res.Critical {
				result.CriticalFailed = append(result.CriticalFailed, name)
			}
		}
	}

	// Recorded only when every destination holds a complete copy, so a later
	// destroy exports again otherwise.
	if len(result.CriticalFailed) == 0 && len(result.UploadFailed) == 0 && !result.skippedUnavailable() {
		var locations []string
		for _, root := range result.Roots {
			locations = append(locations, root)
		}
		sort.Strings(locations)
		if err := t.RecordExport(manifest.CreatedAt, locations); err != nil {
			mlog.Warn("failed to record the export in the generated values", mlog.Err(err))
		}
	}

	return result, nil
}

// unavailableReason returns why a component cannot be exported for this
// deployment, or "" if it can.
func unavailableReason(env *Env, comp string) string {
	cfg := env.Config
	out := env.Output
	switch comp {
	case CompPrometheus, CompLoki, CompPyroscope, CompGrafana:
		if !out.HasMetrics() {
			return "the deployment has no metrics instance"
		}
		if env.SSHAgent == nil {
			return noSSHAgentReason
		}
	case CompCollect:
		if env.SSHAgent == nil {
			return noSSHAgentReason
		}
	case CompAWSPI:
		if len(env.Resources.DBInstances) == 0 {
			return "the deployment has no RDS instances"
		}
		if !cfg.TerraformDBSettings.EnablePerformanceInsights && cfg.TerraformDBSettings.ClusterIdentifier == "" {
			return "Performance Insights is disabled (TerraformDBSettings.EnablePerformanceInsights)"
		}
	case CompAWSEnhancedMonitor:
		if len(env.Resources.DBInstances) == 0 {
			return "the deployment has no RDS instances"
		}
	case CompAWSRDSLogs:
		if len(env.Resources.DBInstances) == 0 && env.Resources.DBCluster == "" {
			return "the deployment has no RDS cluster"
		}
	case CompMattermost:
		if !out.HasDB() && cfg.ExternalDBSettings.DataSource == "" {
			return "the deployment has no database"
		}
		if engine := mattermostDBEngine(cfg); engine != "postgres" {
			return fmt.Sprintf("the Mattermost summary only supports PostgreSQL (engine: %s)", engine)
		}
		if env.SSHAgent == nil {
			return noSSHAgentReason
		}
	}
	return ""
}

func fallbackLifetime(runs []terraform.RunWindow) Window {
	now := time.Now().UTC()
	start := now.Add(-24 * time.Hour)
	for _, r := range runs {
		if r.Start.Before(start) {
			start = r.Start
		}
	}
	return Window{Start: start.Add(-5 * time.Minute), End: now}
}

// sanitizedConfigJSON returns the deployer config without secrets.
func sanitizedConfigJSON(cfg *deployment.Config) json.RawMessage {
	c := *cfg
	const redacted = "********"
	redact := func(s *string) {
		if *s != "" {
			*s = redacted
		}
	}
	redact(&c.AdminPassword)
	redact(&c.TerraformDBSettings.Password)
	redact(&c.ExternalDBSettings.DataSource)
	c.ExternalDBSettings.DataSourceReplicas = nil
	c.ExternalDBSettings.DataSourceSearchReplicas = nil
	redact(&c.ExternalBucketSettings.AmazonS3AccessKeyId)
	redact(&c.ExternalBucketSettings.AmazonS3SecretAccessKey)
	redact(&c.ExternalAuthProviderSettings.KeycloakAdminPassword)
	redact(&c.ExternalAuthProviderSettings.KeycloakClientSecret)
	redact(&c.ExternalAuthProviderSettings.KeycloakSAMLClientSecret)
	redact(&c.OpenLDAPSettings.BindPassword)
	data, err := json.Marshal(c)
	if err != nil {
		return nil
	}
	return data
}

func localRootParent(localRoot string) string {
	if localRoot == "" {
		return ""
	}
	// <output-dir>/<cluster>/<export-id> -> <output-dir>
	return filepath.Dir(filepath.Dir(localRoot))
}

// loadManifest reads the manifest of an export root (local dir or s3:// URL).
func loadManifest(ctx context.Context, awsCfg aws.Config, root string) (*Manifest, error) {
	var data []byte
	var err error
	if strings.HasPrefix(root, "s3://") {
		loc, perr := ParseS3URL(root)
		if perr != nil {
			return nil, perr
		}
		data, err = readObject(ctx, s3.NewFromConfig(awsCfg), loc.Bucket, loc.Key(ManifestName))
	} else {
		data, err = os.ReadFile(filepath.Join(root, ManifestName))
	}
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &m, nil
}
