// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/blang/semver"
	"github.com/mattermost/mattermost-load-test-ng/loadtest/control/simulcontroller"
	"github.com/stretchr/testify/require"
)

func TestPrintActions(t *testing.T) {
	var out bytes.Buffer
	require.NoError(t, printActions(&out, []simulcontroller.ActionInfo{
		{Name: "core:A", Weight: 3, Share: 75, MinServerVersion: semver.MustParse("5.0.0"), Supported: true},
		{Name: "core:B", Weight: 1, Share: 25, MinServerVersion: semver.MustParse("5.0.0"), Supported: true},
		{Name: "plug:Off", MinServerVersion: semver.MustParse("5.0.0"), Supported: true},
		{Name: "core:New", MinServerVersion: semver.MustParse("99.0.0")},
	}))

	require.Contains(t, out.String(), "core:A")
	require.Regexp(t, `core:A\s+3\s+75.0000%\s+5.0.0`, out.String())
	require.Regexp(t, `plug:Off\s+0\s+-\s+5.0.0\s+off`, out.String())
	require.Regexp(t, `core:New\s+0\s+-\s+99.0.0\s+needs a newer server`, out.String())
	require.Contains(t, out.String(), "2 actions on, 2 off")
}

func TestActionsListCommand(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "simulcontroller.json")
	require.NoError(t, os.WriteFile(cfg, []byte(`{"Only": ["core:CreatePost", "core:UnreadCheck"], "Weights": {"core:CreatePost": 3}}`), 0o600))

	cmd := newActionsListCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	require.NoError(t, cmd.Flags().Set("controller-config", cfg))
	require.NoError(t, cmd.RunE(cmd, nil))

	require.Regexp(t, `core:CreatePost\s+3\s+75.0000%`, out.String())
	require.Regexp(t, `core:UnreadCheck\s+1\s+25.0000%`, out.String())
	require.Regexp(t, `core:FullReload\s+0\s+-\s+\S+\s+off`, out.String())
	require.Contains(t, out.String(), "2 actions on")

	t.Run("a wrong selection is an error", func(t *testing.T) {
		bad := filepath.Join(t.TempDir(), "bad.json")
		require.NoError(t, os.WriteFile(bad, []byte(`{"Enable": ["nothing:*"]}`), 0o600))

		cmd := newActionsListCmd()
		cmd.SetOut(&bytes.Buffer{})
		require.NoError(t, cmd.Flags().Set("controller-config", bad))
		require.ErrorContains(t, cmd.RunE(cmd, nil), `invalid Enable: "nothing:*" does not match any action`)
	})

	t.Run("the server version leaves out newer actions", func(t *testing.T) {
		cmd := newActionsListCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set("server-version", "10.11.0"))
		require.NoError(t, cmd.RunE(cmd, nil))
		require.Regexp(t, `needs a newer server`, out.String())
	})
}
