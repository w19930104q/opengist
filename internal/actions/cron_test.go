package actions_test

import (
	"errors"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/thomiceli/opengist/internal/actions"
	"github.com/thomiceli/opengist/internal/db"
	webtest "github.com/thomiceli/opengist/internal/web/test"
	"gorm.io/gorm"
)

// TestStartCronDeletesExpiredGists - starting the scheduler deletes the gists
// that expired in the meantime right away, without waiting for the first
// scheduled run.
func TestStartCronDeletesExpiredGists(t *testing.T) {
	s := webtest.Setup(t)
	defer webtest.Teardown(t)

	s.Register(t, "thomas")
	_, expired, _, _ := s.CreateGist(t, "0")
	_, live, _, _ := s.CreateGist(t, "0")
	expired.ExpiresAt = time.Now().Add(-time.Minute).Unix()
	require.NoError(t, expired.UpdateNoTimestamps())

	stop := actions.StartCron()
	defer stop()

	require.Eventually(t, func() bool {
		_, err := db.GetGistByID(strconv.FormatUint(uint64(expired.ID), 10))
		return errors.Is(err, gorm.ErrRecordNotFound)
	}, 5*time.Second, 50*time.Millisecond, "the expired gist should be deleted at startup")

	_, err := db.GetGistByID(strconv.FormatUint(uint64(live.ID), 10))
	require.NoError(t, err)
}

// TestStartCronReapsExpiredGistsOnMinuteScale ensures the frequent expiration
// schedule deletes a gist that became expired after startup, including its
// repository directory, within the one-minute product latency target.
func TestStartCronReapsExpiredGistsOnMinuteScale(t *testing.T) {
	s := webtest.Setup(t)
	defer webtest.Teardown(t)

	repoPath, expired, _, _ := s.CreateGist(t, "0")
	stop := actions.StartCron()
	defer stop()

	// Wait for the one-shot startup run to finish before expiring the gist.
	// Otherwise that immediate run can clean it up and the test would not
	// exercise the recurring minute-scale schedule.
	require.Eventually(t, func() bool {
		return actions.IsRunning(actions.DeleteExpiredGists)
	}, 2*time.Second, 10*time.Millisecond)
	require.Eventually(t, func() bool {
		return !actions.IsRunning(actions.DeleteExpiredGists)
	}, 5*time.Second, 10*time.Millisecond)

	expired.ExpiresAt = time.Now().Add(-time.Second).Unix()
	require.NoError(t, expired.UpdateNoTimestamps())

	require.Eventually(t, func() bool {
		_, err := db.GetGistByID(strconv.FormatUint(uint64(expired.ID), 10))
		return errors.Is(err, gorm.ErrRecordNotFound)
	}, 40*time.Second, 100*time.Millisecond, "expired gist should be reaped by the frequent schedule")

	require.Eventually(t, func() bool {
		_, err := os.Stat(repoPath)
		return os.IsNotExist(err)
	}, 5*time.Second, 50*time.Millisecond, "expired gist repository should be removed with the database row")
}
