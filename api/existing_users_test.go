// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package api

import (
	"testing"

	"github.com/mattermost/mattermost-load-test-ng/loadtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExistingUserCredentials(t *testing.T) {
	creds := []user{{email: "a@test.com"}, {email: "b@test.com"}}

	for id, email := range map[int]string{0: "a@test.com", 1: "a@test.com", 2: "b@test.com"} {
		cred, err := existingUserCredentials(creds, id)
		require.NoError(t, err)
		assert.Equal(t, email, cred.email, id)
	}

	_, err := existingUserCredentials(creds, 3)
	require.ErrorContains(t, err, "no user credentials left for user 3")
}

func TestLimitActiveUsers(t *testing.T) {
	cfg := loadtest.UsersConfiguration{MaxActiveUsers: 2000, InitialActiveUsers: 1500}
	limitActiveUsers(&cfg, 1000)
	assert.Equal(t, 1000, cfg.MaxActiveUsers)
	assert.Equal(t, 1000, cfg.InitialActiveUsers)

	cfg = loadtest.UsersConfiguration{MaxActiveUsers: 500, InitialActiveUsers: 10}
	limitActiveUsers(&cfg, 1000)
	assert.Equal(t, 500, cfg.MaxActiveUsers)
	assert.Equal(t, 10, cfg.InitialActiveUsers)
}
