// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package export

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/mattermost/mattermost-load-test-ng/deployment/terraform"
	"github.com/mattermost/mattermost/server/public/shared/mlog"
)

// Values of deployment.ExportSettings.ExportOnDestroy.
const (
	ExportOnDestroyRequired   = "required"
	ExportOnDestroyBestEffort = "best-effort"
	ExportOnDestroyOff        = "off"
)

// BeforeDestroy exports the deployment's data before it is destroyed, as
// configured by ExportSettings. It does nothing when no load test ran since the
// last export. It returns an error only when the destroy must be aborted:
// ExportOnDestroy is "required" and the export, or a critical part of it,
// failed.
func BeforeDestroy(ctx context.Context, t *terraform.Terraform, deploymentID string) error {
	cfg := t.Config()
	es := cfg.ExportSettings
	if es.ExportOnDestroy == ExportOnDestroyOff {
		return nil
	}
	gv := t.GeneratedValues()
	if !gv.NeedsExport() {
		if len(gv.LoadTestRuns) > 0 {
			mlog.Info("No load test ran since the last export; not exporting before destroy.")
		}
		return nil
	}
	if !es.HasDestination() {
		mlog.Warn("No export destination is configured (ExportSettings.OutputDir or ExportSettings.S3Bucket): " +
			"the load-test metrics, logs, profiles, Performance Insights data and Mattermost summary will be lost when the deployment is destroyed. " +
			"Run `ltctl results export` first to keep them.")
		return nil
	}

	required := es.ExportOnDestroy == ExportOnDestroyRequired
	if required && os.Getenv("SSH_AUTH_SOCK") == "" {
		return errors.New("ExportOnDestroy is \"required\" but no SSH agent is running, so the metrics node and Mattermost data cannot be exported: " +
			"run eval \"$(ssh-agent -s)\" and ssh-add, or use --skip-export")
	}

	label := "deployment"
	if deploymentID != "" {
		label = "deployment " + deploymentID
	}
	mlog.Info("Exporting the load-test results before destroying the " + label)

	res, err := RunWithTerraform(ctx, t, Options{
		DeploymentID: deploymentID,
		Config:       *cfg,
		OutputDir:    es.OutputDir,
		S3Bucket:     es.S3Bucket,
		S3Prefix:     es.S3Prefix,
	})
	if err != nil {
		if required {
			return fmt.Errorf("the export before destroy failed, not destroying (use --skip-export to destroy anyway): %w", err)
		}
		mlog.Error("The export before destroy failed; destroying anyway", mlog.Err(err))
		return nil
	}

	LogResult(res)
	if !required {
		return nil
	}
	if len(res.CriticalFailed) > 0 {
		return fmt.Errorf("critical parts of the export failed (%s), not destroying (use --skip-export to destroy anyway)", strings.Join(res.CriticalFailed, ", "))
	}
	if len(res.UploadFailed) > 0 {
		return fmt.Errorf("%d objects failed to upload to S3, not destroying (rerun `ltctl results export --resume`, or use --skip-export to destroy anyway)", len(res.UploadFailed))
	}
	for name, reason := range res.Skipped {
		if reason == noSSHAgentReason {
			return fmt.Errorf("%s was not exported: %s, not destroying (fix the SSH agent, or use --skip-export to destroy anyway)", name, reason)
		}
	}
	return nil
}

// LogResult logs a summary of an export.
func LogResult(res *Result) {
	for dest, root := range res.Roots {
		mlog.Info("Export written", mlog.String("destination", dest), mlog.String("location", root))
	}
	skipped := make([]string, 0, len(res.Skipped))
	for name := range res.Skipped {
		skipped = append(skipped, name)
	}
	sort.Strings(skipped)
	for _, name := range skipped {
		mlog.Info("Component not exported", mlog.String("component", name), mlog.String("reason", res.Skipped[name]))
	}
	if len(res.Failed) > 0 {
		mlog.Warn("Some components failed to export", mlog.String("components", strings.Join(res.Failed, ", ")))
	}
	if len(res.UploadFailed) > 0 {
		mlog.Warn("Some objects failed to upload to S3; rerun with --resume", mlog.Int("objects", len(res.UploadFailed)))
	}
	if n := len(res.Manifest.Warnings); n > 0 {
		mlog.Info("Warnings were recorded in the manifest", mlog.Int("warnings", n))
	}
}
