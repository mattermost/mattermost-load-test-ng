// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package terraform

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
	"github.com/stretchr/testify/require"
)

type fakeIAM struct {
	exists     bool
	attached   bool
	denyCreate bool
	denyAttach bool
	created    int
}

const fakeRoleARN = "arn:aws:iam::123:role/" + RDSMonitoringRoleName

func (f *fakeIAM) GetRole(context.Context, *iam.GetRoleInput, ...func(*iam.Options)) (*iam.GetRoleOutput, error) {
	if !f.exists {
		return nil, &iamtypes.NoSuchEntityException{}
	}
	return &iam.GetRoleOutput{Role: &iamtypes.Role{Arn: aws.String(fakeRoleARN)}}, nil
}

func (f *fakeIAM) CreateRole(context.Context, *iam.CreateRoleInput, ...func(*iam.Options)) (*iam.CreateRoleOutput, error) {
	if f.denyCreate {
		return nil, errors.New("AccessDenied")
	}
	f.exists = true
	f.created++
	return &iam.CreateRoleOutput{Role: &iamtypes.Role{Arn: aws.String(fakeRoleARN)}}, nil
}

func (f *fakeIAM) AttachRolePolicy(context.Context, *iam.AttachRolePolicyInput, ...func(*iam.Options)) (*iam.AttachRolePolicyOutput, error) {
	if f.denyAttach {
		return nil, errors.New("AccessDenied")
	}
	f.attached = true
	return &iam.AttachRolePolicyOutput{}, nil
}

func (f *fakeIAM) ListAttachedRolePolicies(context.Context, *iam.ListAttachedRolePoliciesInput, ...func(*iam.Options)) (*iam.ListAttachedRolePoliciesOutput, error) {
	out := &iam.ListAttachedRolePoliciesOutput{}
	if f.attached {
		out.AttachedPolicies = []iamtypes.AttachedPolicy{{PolicyArn: aws.String(rdsMonitoringPolicyARN)}}
	}
	return out, nil
}

func TestEnsureRole(t *testing.T) {
	ctx := context.Background()

	t.Run("creates the role", func(t *testing.T) {
		f := &fakeIAM{}
		arn, created, err := ensureRole(ctx, f)
		require.NoError(t, err)
		require.True(t, created)
		require.Equal(t, fakeRoleARN, arn)
		require.True(t, f.attached)
	})

	t.Run("reuses the role", func(t *testing.T) {
		f := &fakeIAM{exists: true, attached: true}
		arn, created, err := ensureRole(ctx, f)
		require.NoError(t, err)
		require.False(t, created)
		require.Equal(t, fakeRoleARN, arn)
		require.Zero(t, f.created)
	})

	t.Run("existing role without permission to attach", func(t *testing.T) {
		_, _, err := ensureRole(ctx, &fakeIAM{exists: true, attached: true, denyAttach: true})
		require.NoError(t, err, "the policy is already attached")

		_, _, err = ensureRole(ctx, &fakeIAM{exists: true, denyAttach: true})
		require.Error(t, err, "a role without the policy is unusable")
	})

	t.Run("no permission to create", func(t *testing.T) {
		_, _, err := ensureRole(ctx, &fakeIAM{denyCreate: true})
		require.Error(t, err)
	})
}

func TestGetParamsMonitoring(t *testing.T) {
	cfg := setupTestDir(t)
	cfg.TerraformDBSettings.InstanceEngine = "aurora-postgresql"
	cfg.TerraformDBSettings.ExportPostgresLogsToCloudWatch = true
	tf := &Terraform{config: &cfg, rdsMonitoringRoleARN: fakeRoleARN}
	params := tf.getParams()
	require.Contains(t, params, "db_monitoring_role_arn="+fakeRoleARN)
	require.Contains(t, params, "db_enable_postgres_logs_export=true")

	tf.postgresLogsExportUnavailable = true
	require.Contains(t, tf.getParams(), "db_enable_postgres_logs_export=false")
}
