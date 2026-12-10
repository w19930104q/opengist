package notifications_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/thomiceli/opengist/internal/config"
	"github.com/thomiceli/opengist/internal/db"
	"github.com/thomiceli/opengist/internal/git"
	"github.com/thomiceli/opengist/internal/notifications"
)

func setupNotificationTest(t *testing.T) *db.Gist {
	t.Helper()
	t.Setenv("OPENGIST_SKIP_GIT_HOOKS", "1")

	require.NoError(t, config.InitConfig("", io.Discard))
	config.C.OpengistHome = t.TempDir()
	config.C.GitDefaultBranch = "master"
	config.C.CIWebhookRetries = 1
	config.C.CIWebhookRetryBackoff = "1ms"
	require.NoError(t, os.MkdirAll(filepath.Join(config.C.OpengistHome, "repos"), 0755))
	require.NoError(t, os.MkdirAll(filepath.Join(config.C.OpengistHome, "tmp", "repos"), 0755))

	dbPath := filepath.Join(config.GetHomeDir(), "test.db")
	require.NoError(t, db.Setup("file://"+dbPath))
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	user := &db.User{Username: "thomas", CreatedAt: time.Now().Unix()}
	require.NoError(t, user.Create())

	gist := &db.Gist{
		Uuid:      "0123456789abcdef0123456789abcdef",
		Title:     "private deploy script",
		UserID:    user.ID,
		User:      *user,
		Private:   db.PrivateVisibility,
		CreatedAt: time.Now().Unix(),
		UpdatedAt: time.Now().Unix(),
	}
	require.NoError(t, git.InitRepository(user.Username, gist.Uuid))
	require.NoError(t, gist.Create())

	tmpID, err := git.CloneTmp(user.Username, gist.Uuid, "thomas@example.com", true)
	require.NoError(t, err)
	t.Cleanup(func() { _ = git.DeleteTmpRepository(tmpID) })

	require.NoError(t, git.SetFileContent(tmpID, "deploy.sh", "secret deploy body"))
	require.NoError(t, git.AddAll(tmpID))
	commitCmd := exec.Command("git", "commit", "--allow-empty", "-m", "Opengist commit", "-m", "secret body line", "--author", "Thomas <thomas@example.com>")
	commitCmd.Dir = git.TmpRepositoryPath(tmpID)
	require.NoError(t, commitCmd.Run())
	require.NoError(t, git.Push(tmpID))

	return gist
}

func TestEnqueuePushStoresOnlyPrivateCommitSummary(t *testing.T) {
	gist := setupNotificationTest(t)
	config.C.CIWebhookURL = "https://ci.invalid/hook"

	require.NoError(t, notifications.EnqueuePush(gist, "https://opengist.example/thomas/"+gist.Identifier(), "refs/heads/master", "", "HEAD"))

	records, err := db.GetPushNotificationsForGist(gist.ID, 10)
	require.NoError(t, err)
	require.Len(t, records, 1)

	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(records[0].Payload), &payload))
	require.Equal(t, true, payload["private"])
	require.Equal(t, "push", payload["event"])
	require.Equal(t, "refs/heads/master", payload["ref"])

	commits, ok := payload["commits"].([]any)
	require.True(t, ok)
	require.Len(t, commits, 1)
	commit := commits[0].(map[string]any)
	require.Equal(t, "Opengist commit", commit["subject"])

	require.NotContains(t, records[0].Payload, "secret deploy body")
	require.NotContains(t, records[0].Payload, "secret body line")
	require.NotContains(t, records[0].Payload, "deploy.sh")
}

func TestWorkerRetriesAndDeliversPushNotification(t *testing.T) {
	gist := setupNotificationTest(t)

	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))
		require.NotContains(t, string(body), "secret deploy body")

		if attempts.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("temporary CI failure"))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	config.C.CIWebhookURL = server.URL
	require.NoError(t, notifications.EnqueuePush(gist, "", "refs/heads/master", "", "HEAD"))

	ctx, cancel := context.WithCancel(context.Background())
	stop := notifications.Start(ctx)
	t.Cleanup(func() {
		cancel()
		stop()
	})

	require.Eventually(t, func() bool {
		records, err := db.GetPushNotificationsForGist(gist.ID, 10)
		require.NoError(t, err)
		return len(records) == 1 &&
			records[0].Status == db.PushNotificationSuccess &&
			records[0].Attempts == 2
	}, 5*time.Second, 10*time.Millisecond)

	require.Equal(t, int32(2), attempts.Load())
}

func TestEnqueuePushDisabled(t *testing.T) {
	gist := setupNotificationTest(t)
	config.C.CIWebhookURL = ""

	require.NoError(t, notifications.EnqueuePush(gist, "", "refs/heads/master", "", "HEAD"))

	records, err := db.GetPushNotificationsForGist(gist.ID, 10)
	require.NoError(t, err)
	require.Empty(t, records)
}

func TestEnqueuePushIgnoresReferenceDeletion(t *testing.T) {
	gist := setupNotificationTest(t)
	config.C.CIWebhookURL = "https://ci.invalid/hook"

	require.NoError(t, notifications.EnqueuePush(
		gist,
		"",
		"refs/heads/master",
		"0123456789abcdef0123456789abcdef01234567",
		strings.Repeat("0", 40),
	))

	records, err := db.GetPushNotificationsForGist(gist.ID, 10)
	require.NoError(t, err)
	require.Empty(t, records)
}

func TestWorkerFailsAfterConfiguredAttempts(t *testing.T) {
	gist := setupNotificationTest(t)

	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	config.C.CIWebhookURL = server.URL
	require.NoError(t, notifications.EnqueuePush(gist, "", "refs/heads/master", "", "HEAD"))

	ctx, cancel := context.WithCancel(context.Background())
	stop := notifications.Start(ctx)
	t.Cleanup(func() {
		cancel()
		stop()
	})

	require.Eventually(t, func() bool {
		records, err := db.GetPushNotificationsForGist(gist.ID, 10)
		require.NoError(t, err)
		return len(records) == 1 &&
			records[0].Status == db.PushNotificationFailed &&
			records[0].Attempts == 2
	}, 5*time.Second, 10*time.Millisecond)

	require.Equal(t, int32(2), attempts.Load())
}
