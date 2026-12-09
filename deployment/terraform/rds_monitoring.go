// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package terraform

import (
	"context"
	"errors"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
	"github.com/mattermost/mattermost/server/public/shared/mlog"
)

const (
	// RDSMonitoringRoleName is the IAM role RDS Enhanced Monitoring publishes
	// metrics with. IAM is global, so one role is shared by every deployment of
	// the account, in every region; it is not deleted on destroy.
	RDSMonitoringRoleName = "mattermost-loadtest-rds-monitoring"

	rdsMonitoringPolicyARN = "arn:aws:iam::aws:policy/service-role/AmazonRDSEnhancedMonitoringRole"
	// rdsMonitoringAssumeRolePolicy lets RDS assume the role.
	rdsMonitoringAssumeRolePolicy = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"monitoring.rds.amazonaws.com"},"Action":"sts:AssumeRole"}]}`
	// iamPropagationDelay is how long to wait after creating the role before
	// RDS accepts it.
	iamPropagationDelay = 15 * time.Second
)

// iamRoleAPI is the subset of the IAM client used to manage the role.
type iamRoleAPI interface {
	GetRole(ctx context.Context, in *iam.GetRoleInput, opts ...func(*iam.Options)) (*iam.GetRoleOutput, error)
	CreateRole(ctx context.Context, in *iam.CreateRoleInput, opts ...func(*iam.Options)) (*iam.CreateRoleOutput, error)
	AttachRolePolicy(ctx context.Context, in *iam.AttachRolePolicyInput, opts ...func(*iam.Options)) (*iam.AttachRolePolicyOutput, error)
	ListAttachedRolePolicies(ctx context.Context, in *iam.ListAttachedRolePoliciesInput, opts ...func(*iam.Options)) (*iam.ListAttachedRolePoliciesOutput, error)
}

// ensureRDSMonitoringRole sets t.rdsMonitoringRoleARN to the shared Enhanced
// Monitoring role, creating it if needed. Enhanced Monitoring is optional: if
// the role cannot be found or created (typically for lack of IAM permissions),
// it logs a warning and the deployment is created without it.
func (t *Terraform) ensureRDSMonitoringRole() {
	t.rdsMonitoringRoleARN = ""
	if t.config.TerraformDBSettings.EnhancedMonitoringInterval == 0 ||
		t.config.AppInstanceCount == 0 || t.config.TerraformDBSettings.InstanceCount == 0 ||
		t.config.TerraformDBSettings.ClusterIdentifier != "" {
		return
	}

	cfg, err := t.GetAWSConfig()
	if err != nil {
		mlog.Warn("RDS Enhanced Monitoring is disabled: unable to load the AWS config", mlog.Err(err))
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	arn, created, err := ensureRole(ctx, iam.NewFromConfig(cfg))
	if err != nil {
		mlog.Warn("RDS Enhanced Monitoring is disabled for this deployment: unable to get or create the IAM role "+RDSMonitoringRoleName+
			" (it needs iam:GetRole, iam:CreateRole, iam:AttachRolePolicy and iam:PassRole); create the role or grant the permissions to enable it",
			mlog.Err(err))
		return
	}
	if created {
		mlog.Info("Created the RDS Enhanced Monitoring IAM role; waiting for it to propagate", mlog.String("role", RDSMonitoringRoleName))
		select {
		case <-ctx.Done():
		case <-time.After(iamPropagationDelay):
		}
	}
	t.rdsMonitoringRoleARN = arn
}

// ensureRole returns the ARN of the shared role, creating it if it does not
// exist.
func ensureRole(ctx context.Context, client iamRoleAPI) (string, bool, error) {
	got, err := client.GetRole(ctx, &iam.GetRoleInput{RoleName: aws.String(RDSMonitoringRoleName)})
	if err == nil {
		if err := ensurePolicyAttached(ctx, client); err != nil {
			return "", false, err
		}
		return aws.ToString(got.Role.Arn), false, nil
	}
	var noSuchEntity *iamtypes.NoSuchEntityException
	if !errors.As(err, &noSuchEntity) {
		return "", false, err
	}

	created, err := client.CreateRole(ctx, &iam.CreateRoleInput{
		RoleName:                 aws.String(RDSMonitoringRoleName),
		AssumeRolePolicyDocument: aws.String(rdsMonitoringAssumeRolePolicy),
		Description:              aws.String("Lets RDS Enhanced Monitoring publish metrics for Mattermost load-test deployments"),
	})
	if err != nil {
		var exists *iamtypes.EntityAlreadyExistsException
		if !errors.As(err, &exists) {
			return "", false, err
		}
		// Created concurrently by another deployment.
		got, err := client.GetRole(ctx, &iam.GetRoleInput{RoleName: aws.String(RDSMonitoringRoleName)})
		if err != nil {
			return "", false, err
		}
		if err := ensurePolicyAttached(ctx, client); err != nil {
			return "", false, err
		}
		return aws.ToString(got.Role.Arn), true, nil
	}
	if _, err := client.AttachRolePolicy(ctx, &iam.AttachRolePolicyInput{
		RoleName:  aws.String(RDSMonitoringRoleName),
		PolicyArn: aws.String(rdsMonitoringPolicyARN),
	}); err != nil {
		return "", false, err
	}
	return aws.ToString(created.Role.Arn), true, nil
}

// ensurePolicyAttached attaches the Enhanced Monitoring policy to an existing
// role (a no-op if it is attached). Without the permission to attach, it
// checks that the policy is attached, since RDS rejects a role without it.
func ensurePolicyAttached(ctx context.Context, client iamRoleAPI) error {
	_, attachErr := client.AttachRolePolicy(ctx, &iam.AttachRolePolicyInput{
		RoleName:  aws.String(RDSMonitoringRoleName),
		PolicyArn: aws.String(rdsMonitoringPolicyARN),
	})
	if attachErr == nil {
		return nil
	}
	list, err := client.ListAttachedRolePolicies(ctx, &iam.ListAttachedRolePoliciesInput{RoleName: aws.String(RDSMonitoringRoleName)})
	if err != nil {
		return errors.Join(attachErr, err)
	}
	for _, p := range list.AttachedPolicies {
		if aws.ToString(p.PolicyArn) == rdsMonitoringPolicyARN {
			return nil
		}
	}
	return attachErr
}
