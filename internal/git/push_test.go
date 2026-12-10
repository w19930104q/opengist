package git

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSyncGistToRemoteExportsContentWithoutOriginalIdentity(t *testing.T) {
	SetupTest(t)
	defer TeardownTest(t)

	CommitToBare(t, "thomas", "gist1", map[string]string{
		"file.txt":    "hello",
		"nested/note": "world",
	})

	remote := filepath.Join(t.TempDir(), "remote.git")
	require.NoError(t, exec.Command("git", "init", "--bare", remote).Run())

	require.NoError(t, SyncGistToRemote("thomas", "gist1", "file://"+remote))

	require.Equal(t, "hello", string(gitTestOutput(t, remote, "show", "HEAD:file.txt")))
	require.Equal(t, "world", string(gitTestOutput(t, remote, "show", "HEAD:nested/note")))

	authors := strings.Split(strings.TrimSpace(string(gitTestOutput(t, remote, "log", "--format=%an <%ae>"))), "\n")
	require.Len(t, authors, 1)
	require.Equal(t, "Opengist <opengist@localhost>", authors[0])

	CommitToBare(t, "thomas", "gist1", map[string]string{
		"file.txt":    "updated",
		"nested/note": "world",
	})
	require.NoError(t, SyncGistToRemote("thomas", "gist1", "file://"+remote))
	require.Equal(t, "updated", string(gitTestOutput(t, remote, "show", "HEAD:file.txt")))

	commits := strings.TrimSpace(string(gitTestOutput(t, remote, "rev-list", "--count", "HEAD")))
	require.Equal(t, "2", commits)

	// Re-syncing an unchanged tree must not create an empty, user-visible commit.
	require.NoError(t, SyncGistToRemote("thomas", "gist1", "file://"+remote))
	commits = strings.TrimSpace(string(gitTestOutput(t, remote, "rev-list", "--count", "HEAD")))
	require.Equal(t, "2", commits)
}

func gitTestOutput(t *testing.T, dir string, args ...string) []byte {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	require.NoError(t, err)
	return out
}
