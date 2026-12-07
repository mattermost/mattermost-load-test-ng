// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package terraform

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// runLokiMigrate runs lokiMigrateCmd locally, without sudo, systemctl or chown.
func runLokiMigrate(t *testing.T, newDir, oldDir string) string {
	t.Helper()
	cmd := fmt.Sprintf(lokiMigrateCmd, newDir, oldDir)
	cmd = strings.NewReplacer("sudo ", "", "systemctl stop loki", "true", "chown -R loki:loki", "true").Replace(cmd)
	out, err := exec.Command("bash", "-c", cmd).CombinedOutput()
	require.NoError(t, err, string(out))
	return string(out)
}

func TestLokiMigrateCmd(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}

	t.Run("moves legacy data", func(t *testing.T) {
		base := t.TempDir()
		oldDir, newDir := filepath.Join(base, "tmp-loki"), filepath.Join(base, "var-loki")
		require.NoError(t, os.MkdirAll(filepath.Join(oldDir, "chunks", "fake"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(oldDir, "chunks", "fake", "c1"), []byte("data"), 0o644))

		out := runLokiMigrate(t, newDir, oldDir)
		require.Contains(t, out, "moved the Loki data")
		data, err := os.ReadFile(filepath.Join(newDir, "chunks", "fake", "c1"))
		require.NoError(t, err)
		require.Equal(t, "data", string(data))
		require.NoDirExists(t, oldDir)
	})

	t.Run("keeps existing data", func(t *testing.T) {
		base := t.TempDir()
		oldDir, newDir := filepath.Join(base, "tmp-loki"), filepath.Join(base, "var-loki")
		require.NoError(t, os.MkdirAll(oldDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(oldDir, "old"), []byte("x"), 0o644))
		require.NoError(t, os.MkdirAll(newDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(newDir, "new"), []byte("y"), 0o644))

		require.Empty(t, runLokiMigrate(t, newDir, oldDir))
		require.FileExists(t, filepath.Join(oldDir, "old"))
		require.NoFileExists(t, filepath.Join(newDir, "old"))
	})

	t.Run("no legacy data", func(t *testing.T) {
		base := t.TempDir()
		newDir := filepath.Join(base, "var-loki")
		require.Empty(t, runLokiMigrate(t, newDir, filepath.Join(base, "missing")))
		require.DirExists(t, newDir)
	})
}
