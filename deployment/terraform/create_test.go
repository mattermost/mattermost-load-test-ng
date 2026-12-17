// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package terraform

import (
	"testing"

	"github.com/mattermost/mattermost-load-test-ng/defaults"
	"github.com/mattermost/mattermost-load-test-ng/deployment"
	"github.com/stretchr/testify/require"
)

func TestCreateRejectsSampleAdminPassword(t *testing.T) {
	// With no SSH agent the pre-flight check fails before touching any
	// tooling or AWS, so reaching it means the password check let Create through.
	t.Setenv("SSH_AUTH_SOCK", "")
	const preFlightErr = "ssh agent not running"

	var defaultCfg deployment.Config
	require.NoError(t, defaults.Set(&defaultCfg))
	require.Equal(t, deployment.SampleAdminPassword, defaultCfg.AdminPassword)

	testCases := []struct {
		name             string
		appInstanceCount int
		adminPassword    string
		expectedErr      string
	}{
		{
			name:             "sample password with app nodes",
			appInstanceCount: 1,
			adminPassword:    deployment.SampleAdminPassword,
			expectedErr:      "AdminPassword is set to the sample password",
		},
		{
			name:             "custom password with app nodes",
			appInstanceCount: 1,
			adminPassword:    "a-password-of-my-own",
			expectedErr:      preFlightErr,
		},
		{
			name:             "sample password without app nodes",
			appInstanceCount: 0,
			adminPassword:    deployment.SampleAdminPassword,
			expectedErr:      preFlightErr,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := defaultCfg
			cfg.AppInstanceCount = tc.appInstanceCount
			cfg.AdminPassword = tc.adminPassword
			tf := &Terraform{config: &cfg}

			err := tf.Create(nil, false)
			require.ErrorContains(t, err, tc.expectedErr)
		})
	}
}
