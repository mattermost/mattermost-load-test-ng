// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package terraform

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	cwltypes "github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"
	"github.com/mattermost/mattermost/server/public/shared/mlog"
)

// DBClusterIdentifier returns the identifier of the DB cluster used by the
// deployment: the external one if configured, otherwise the one created by Terraform.
func (t *Terraform) DBClusterIdentifier() string {
	if t.config.TerraformDBSettings.ClusterIdentifier != "" {
		return t.config.TerraformDBSettings.ClusterIdentifier
	}
	if t.config.ExternalDBSettings.ClusterIdentifier != "" {
		return t.config.ExternalDBSettings.ClusterIdentifier
	}
	return t.config.ClusterName + "-db"
}

// PostgresLogGroupName returns the CloudWatch Logs group where RDS publishes the
// PostgreSQL logs of the given cluster.
func PostgresLogGroupName(clusterIdentifier string) string {
	return "/aws/rds/cluster/" + clusterIdentifier + "/postgresql"
}

// ensurePostgresLogGroup creates the CloudWatch Logs group that RDS publishes the
// PostgreSQL logs to, and sets its retention. It is called before the Terraform
// apply that enables the log exports, so that RDS uses this group instead of
// creating one asynchronously without retention. The group is deliberately not
// managed by Terraform, so that the logs outlive the deployment.
//
// The export is optional: if the group cannot be prepared (typically for lack
// of CloudWatch Logs permissions), it logs a warning and the deployment is
// created without it.
func (t *Terraform) ensurePostgresLogGroup() {
	t.postgresLogsExportUnavailable = false
	if !t.config.TerraformDBSettings.PostgresLogsExportEnabled() ||
		t.config.AppInstanceCount == 0 || t.config.TerraformDBSettings.InstanceCount == 0 {
		return
	}
	if err := t.preparePostgresLogGroup(); err != nil {
		t.postgresLogsExportUnavailable = true
		mlog.Warn("The PostgreSQL logs are not published to CloudWatch Logs for this deployment: unable to prepare the log group "+
			"(it needs logs:CreateLogGroup and logs:PutRetentionPolicy); the export will download them from the DB instances instead",
			mlog.Err(err))
	}
}

// postgresLogsExport reports whether the apply enables the PostgreSQL logs
// export.
func (t *Terraform) postgresLogsExport() bool {
	return t.config.TerraformDBSettings.PostgresLogsExportEnabled() && !t.postgresLogsExportUnavailable
}

func (t *Terraform) preparePostgresLogGroup() error {
	cfg, err := t.GetAWSConfig()
	if err != nil {
		return err
	}
	client := cloudwatchlogs.NewFromConfig(cfg)

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	name := PostgresLogGroupName(t.DBClusterIdentifier())
	_, err = client.CreateLogGroup(ctx, &cloudwatchlogs.CreateLogGroupInput{
		LogGroupName: aws.String(name),
	})
	var alreadyExists *cwltypes.ResourceAlreadyExistsException
	if err != nil && !errors.As(err, &alreadyExists) {
		return fmt.Errorf("failed to create log group %q: %w", name, err)
	}

	retention := int32(t.config.TerraformDBSettings.CloudWatchLogsRetentionDays)
	if _, err := client.PutRetentionPolicy(ctx, &cloudwatchlogs.PutRetentionPolicyInput{
		LogGroupName:    aws.String(name),
		RetentionInDays: aws.Int32(retention),
	}); err != nil {
		return fmt.Errorf("failed to set retention on log group %q: %w", name, err)
	}

	mlog.Info("PostgreSQL log group ready", mlog.String("name", name), mlog.Int("retention_days", int(retention)))
	return nil
}
